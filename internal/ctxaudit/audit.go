package ctxaudit

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const LargeThreshold = 2000

var cutRe = regexp.MustCompile(
	`(?i)Warning: truncated output|output (?:has been |was )?truncated|\[[^\]\n]{0,100}truncated[^\]\n]{0,100}\]|<output_truncated>|<persisted-output>`,
)

// Metrics lists the 9 visible runtime metrics.
var Metrics = []string{
	"outputs",
	"text",
	"large",
	"large_text",
	"truncated",
	"overlap",
	"nontext",
	"compactions",
	"unreported_requests",
}

// ScanOptions configures `context-audit startup` and `context-audit runtime`.
type ScanOptions struct {
	Mode         string // "startup" | "runtime"
	Files        []string
	Harness      string
	Cwd          string
	Exclude      []string
	Phase        string
	Since        *time.Time
	Until        *time.Time
	GlobalFiles  []string
	ProjectFiles []string
	CatalogFiles []string
	Count        TokenCounter
	EnvLookup    func(string) string
}

// RepeatedEntry records one top repeated-overlap tool output.
type RepeatedEntry struct {
	Record  int `json:"record"`
	Overlap int `json:"overlap"`
}

// LargestEntry records one top-5 largest tool output.
type LargestEntry struct {
	Record    int    `json:"record"`
	Text      int    `json:"text"`
	Tool      string `json:"tool"`
	Truncated bool   `json:"truncated"`
}

// SampleReport represents one audited transcript in `startup` or `runtime` output.
type SampleReport struct {
	Source  int      `json:"source"`
	Harness string   `json:"harness"`
	Sample  string   `json:"sample"`
	Role    string   `json:"role"`
	Fork    bool     `json:"fork"`
	Models  []string `json:"models"`
	Flags   []string `json:"flags"`

	// Startup fields
	Visible            map[string]int  `json:"visible,omitempty"`
	FirstReportedInput *int            `json:"first_reported_input,omitempty"`
	CachedRead         *int            `json:"cached_read,omitempty"`
	Matches            map[string]*int `json:"matches,omitempty"`
	AggregateInput     *int            `json:"aggregate_input,omitempty"`

	// Runtime fields
	Outputs            int             `json:"outputs,omitempty"`
	Text               int             `json:"text,omitempty"`
	Large              int             `json:"large,omitempty"`
	LargeText          int             `json:"large_text,omitempty"`
	Truncated          int             `json:"truncated,omitempty"`
	Overlap            int             `json:"overlap,omitempty"`
	Nontext            int             `json:"nontext,omitempty"`
	Compactions        int             `json:"compactions,omitempty"`
	UnreportedRequests int             `json:"unreported_requests,omitempty"`
	Usage              UsageMap        `json:"usage,omitempty"`
	CheckpointUsage    UsageMap        `json:"checkpoint_usage,omitempty"`
	Replay             *ReplayReport   `json:"replay,omitempty"`
	ToolText           map[string]int  `json:"tool_text,omitempty"`
	Repeated           []RepeatedEntry `json:"repeated,omitempty"`
	Largest            []LargestEntry  `json:"largest,omitempty"`
}

// ScanReport is the top-level JSON report for `startup` and `runtime`.
// We use map[string]any for exact JSON null/zero parity with the Python report format (including compare).
type ScanReport map[string]any

type sessionAudit struct {
	opts        ScanOptions
	count       TokenCounter
	sources     map[string]string
	harness     string
	cwd         string
	sessionID   string
	sessionSub  string
	worker      bool
	fork        bool
	recognized  bool
	started     bool
	first       *int
	cached      *int
	aggregate   *int
	models      map[string]bool
	flags       map[string]bool
	sections    map[string]int
	hits        map[string]int
	stats       map[string]int
	byTool      map[string]int
	replay      *Replay
	top         []LargestEntry
	repeated    []RepeatedEntry
	history     *Overlap
	inWindow    bool
	missingTime bool
	line        int
}

func newSessionAudit(opts ScanOptions, count TokenCounter, sources map[string]string) *sessionAudit {
	stats := make(map[string]int, len(Metrics))
	for _, m := range Metrics {
		stats[m] = 0
	}
	return &sessionAudit{
		opts:     opts,
		count:    count,
		sources:  sources,
		models:   map[string]bool{},
		flags:    map[string]bool{},
		sections: map[string]int{},
		hits:     map[string]int{},
		stats:    stats,
		byTool:   map[string]int{},
		replay:   NewReplay(),
		history:  NewOverlap(count),
		inWindow: true,
	}
}

func (a *sessionAudit) applyTime(stamp any) error {
	a.missingTime = stamp == nil
	if a.opts.Since == nil && a.opts.Until == nil {
		return nil
	}
	if stamp == nil {
		a.inWindow = false
		return nil
	}
	t, err := ParseInstant(stamp)
	if err != nil {
		return err
	}
	afterStart := a.opts.Since == nil || !t.Before(*a.opts.Since)
	beforeEnd := a.opts.Until == nil || t.Before(*a.opts.Until)
	a.inWindow = afterStart && beforeEnd
	if a.opts.Until != nil && !t.Before(*a.opts.Until) {
		a.flags["continues"] = true
	}
	if a.opts.Since != nil && t.Before(*a.opts.Since) {
		a.flags["resumed"] = true
	}
	return nil
}

func (a *sessionAudit) recordSource(kind string, content any) {
	if a.started {
		return
	}
	val, _ := ExtractBlocks(content)
	if val == "" {
		return
	}
	a.recognized = true
	if a.opts.Mode != "startup" {
		return
	}
	a.sections[kind] += a.count(val)
	for label, body := range a.sources {
		a.hits[label] += strings.Count(val, body)
	}
}

func (a *sessionAudit) recordStartupUsage(data map[string]any, inputKey, cacheKey, writeKey string, additive, aggregate bool) error {
	if (!aggregate && a.first != nil) || data[inputKey] == nil {
		return nil
	}
	totPtr, _, err := parseNonNegInt(data[inputKey])
	if err != nil {
		return fmt.Errorf("invalid usage")
	}
	cachedPtr, _, err := parseNonNegInt(data[cacheKey])
	if err != nil {
		return fmt.Errorf("invalid usage")
	}
	var writePtr *int
	if writeKey != "" {
		writePtr, _, err = parseNonNegInt(data[writeKey])
		if err != nil {
			return fmt.Errorf("invalid usage")
		}
	}
	total := *totPtr
	if additive || writeKey != "" {
		if cachedPtr != nil {
			total += *cachedPtr
		}
		if writePtr != nil {
			total += *writePtr
		}
	}
	if aggregate {
		a.aggregate = intPtr(total)
		return nil
	}
	// Failed or synthetic native replies can carry empty counters.
	if total == 0 && (a.harness == "pi" || a.harness == "claude") {
		out1, _, _ := parseNonNegInt(data["output"])
		out2, _, _ := parseNonNegInt(data["output_tokens"])
		if (out1 == nil || *out1 == 0) && (out2 == nil || *out2 == 0) {
			a.flags["empty_usage_skipped"] = true
			return nil
		}
	}
	a.first = intPtr(total)
	a.cached = cachedPtr
	a.recognized = true
	a.started = true
	return nil
}

func (a *sessionAudit) recordRequest(data map[string]any, additive, checkpoint bool) error {
	if a.opts.Mode != "runtime" {
		return nil
	}
	a.recognized = true
	if !a.inWindow {
		if a.missingTime {
			a.flags["untimed_usage_skipped"] = true
		}
		return nil
	}
	if data["input_tokens"] == nil {
		if checkpoint {
			a.flags["missing_checkpoint_usage"] = true
		} else {
			a.flags["missing_usage"] = true
			a.stats["unreported_requests"]++
		}
		return nil
	}
	target := a.replay.Usage
	if checkpoint {
		target = a.replay.Checkpoints
	}
	return AddUsage(target, data, additive)
}

func (a *sessionAudit) compact() {
	a.replay.Flush()
	a.history = NewOverlap(a.count)
	if a.inWindow {
		a.stats["compactions"]++
	}
}

func (a *sessionAudit) recordResult(label string, content any, media int) {
	a.recognized = true
	a.started = true
	if a.opts.Mode != "runtime" {
		return
	}
	if !a.inWindow {
		if a.missingTime {
			a.flags["untimed_results_skipped"] = true
		}
		return
	}
	val, images := ExtractBlocks(content)
	if val == "" && images == 0 && media == 0 {
		if s, isStr := content.(string); !isStr || s != "" {
			a.flags["missing_tool_content"] = true
		}
	}
	size := a.count(val)
	a.stats["outputs"]++
	a.stats["nontext"] += images + media
	a.stats["text"] += size
	overlap := a.history.Add(val, size)
	if overlap > size {
		overlap = size
	}
	a.replay.Result(a.line, label, size, overlap)
	a.stats["overlap"] += overlap
	if overlap > 0 {
		a.repeated = append(a.repeated, RepeatedEntry{Record: a.line, Overlap: overlap})
		sort.Slice(a.repeated, func(i, j int) bool {
			if a.repeated[i].Overlap != a.repeated[j].Overlap {
				return a.repeated[i].Overlap > a.repeated[j].Overlap
			}
			return a.repeated[i].Record > a.repeated[j].Record
		})
		if len(a.repeated) > 3 {
			a.repeated = a.repeated[:3]
		}
	}
	a.byTool[label] += size
	cut := cutRe.MatchString(val)
	if cut {
		a.stats["truncated"]++
	}
	if size >= LargeThreshold {
		a.stats["large"]++
		a.stats["large_text"] += size
	}
	a.top = append(a.top, LargestEntry{Record: a.line, Text: size, Tool: label, Truncated: cut})
	sort.Slice(a.top, func(i, j int) bool {
		if a.top[i].Text != a.top[j].Text {
			return a.top[i].Text > a.top[j].Text
		}
		return a.top[i].Record > a.top[j].Record
	})
	if len(a.top) > 5 {
		a.top = a.top[:5]
	}
}

func (a *sessionAudit) buildReport(index int, sampleKey string) (SampleReport, map[string]any) {
	role := "main"
	if a.worker {
		role = "worker"
	}
	models := make([]string, 0, len(a.models))
	for m := range a.models {
		models = append(models, Fingerprint(m))
	}
	sort.Strings(models)

	if a.opts.Mode == "startup" {
		if len(a.sections) == 0 {
			a.flags["prompt_unavailable"] = true
		}
		if a.first == nil {
			a.flags["first_usage_unavailable"] = true
		}
	} else if a.stats["outputs"] == 0 {
		a.flags["no_observed_results"] = true
	}

	flags := make([]string, 0, len(a.flags))
	for fl := range a.flags {
		flags = append(flags, fl)
	}
	sort.Strings(flags)

	sr := SampleReport{
		Source:  index,
		Harness: a.harness,
		Sample:  Fingerprint(sampleKey),
		Role:    role,
		Fork:    a.fork,
		Models:  models,
		Flags:   flags,
	}

	m := map[string]any{
		"source":  sr.Source,
		"harness": sr.Harness,
		"sample":  sr.Sample,
		"role":    sr.Role,
		"fork":    sr.Fork,
		"models":  sr.Models,
		"flags":   sr.Flags,
	}

	if a.opts.Mode == "startup" {
		matches := make(map[string]any, len(a.sources))
		for k := range a.sources {
			if len(a.sections) > 0 {
				matches[k] = a.hits[k]
			} else {
				matches[k] = nil
			}
		}
		m["visible"] = a.sections
		m["first_reported_input"] = a.first
		m["cached_read"] = a.cached
		m["matches"] = matches
		if a.aggregate != nil {
			m["aggregate_input"] = *a.aggregate
		}
	} else {
		rep := a.replay.Report()
		var usage any
		if len(a.replay.Usage) > 0 {
			usage = a.replay.Usage
			sr.Usage = a.replay.Usage
		}
		var cpUsage any
		if len(a.replay.Checkpoints) > 0 {
			cpUsage = a.replay.Checkpoints
			sr.CheckpointUsage = a.replay.Checkpoints
		}
		sr.Replay = rep
		sr.Outputs = a.stats["outputs"]
		sr.Text = a.stats["text"]
		sr.Large = a.stats["large"]
		sr.LargeText = a.stats["large_text"]
		sr.Truncated = a.stats["truncated"]
		sr.Overlap = a.stats["overlap"]
		sr.Nontext = a.stats["nontext"]
		sr.Compactions = a.stats["compactions"]
		sr.UnreportedRequests = a.stats["unreported_requests"]

		repeated := a.repeated
		if repeated == nil {
			repeated = []RepeatedEntry{}
		}
		largest := a.top
		if largest == nil {
			largest = []LargestEntry{}
		}
		for _, k := range Metrics {
			m[k] = a.stats[k]
		}
		m["usage"] = usage
		m["checkpoint_usage"] = cpUsage
		m["replay"] = rep
		m["tool_text"] = a.byTool
		m["repeated"] = repeated
		m["largest"] = largest
	}

	return sr, m
}

// Scan executes `startup` or `runtime` analysis across the given files.
func Scan(opts ScanOptions) (ScanReport, error) {
	if opts.Since != nil && opts.Until != nil && !opts.Since.Before(*opts.Until) {
		return nil, fmt.Errorf("empty or reversed time range")
	}
	count := opts.Count
	if count == nil {
		var err error
		count, err = NewO200KCounter()
		if err != nil {
			return nil, err
		}
	}
	envLookup := opts.EnvLookup
	if envLookup == nil {
		envLookup = os.Getenv
	}

	sources := map[string]string{}
	roleFiles := []struct {
		role  string
		paths []string
	}{
		{"global", opts.GlobalFiles},
		{"project", opts.ProjectFiles},
		{"catalog", opts.CatalogFiles},
	}
	for _, rf := range roleFiles {
		for i, p := range rf.paths {
			data, err := os.ReadFile(p)
			if err != nil {
				return nil, fmt.Errorf("cannot read %s source", rf.role)
			}
			text := strings.TrimSpace(string(data))
			if text == "" {
				return nil, fmt.Errorf("empty %s source", rf.role)
			}
			sources[fmt.Sprintf("%s_%d", rf.role, i+1)] = text
		}
	}
	if len(sources) == 0 && len(opts.Files) == 0 {
		return nil, fmt.Errorf("supply a transcript or startup source files")
	}

	sourceCounts := make(map[string]int, len(sources))
	for k, v := range sources {
		sourceCounts[k] = count(v)
	}

	skipped := map[string]int{}
	samplesJSON := []map[string]any{}
	samplesStruct := []SampleReport{}

	excluded := map[string]bool{}
	for _, envKey := range []string{"CODEX_THREAD_ID", "CLAUDE_CODE_SESSION_ID", "PI_SESSION_ID", "AGY_SESSION_ID"} {
		if v := envLookup(envKey); v != "" {
			excluded[v] = true
		}
	}
	for _, id := range opts.Exclude {
		if id != "" {
			excluded[id] = true
		}
	}

	var resolvedCwd string
	if opts.Cwd != "" {
		if abs, err := filepath.Abs(opts.Cwd); err == nil {
			if real, err := filepath.EvalSymlinks(abs); err == nil {
				resolvedCwd = real
			} else {
				resolvedCwd = abs
			}
		}
	}

	seen := map[string]bool{}
	for idx, path := range opts.Files {
		index := idx + 1
		if pathExcluded(path, excluded) {
			skipped["excluded"]++
			continue
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("input %d must be a regular file", index)
		}
		mtimeBefore := info.ModTime().UnixNano()

		sa := newSessionAudit(opts, count, sources)
		if err := newTranscriptReader(sa, path).read(opts.Harness); err != nil {
			return nil, fmt.Errorf("input %d: %w", index, err)
		}
		if infoAfter, serr := os.Stat(path); serr == nil && infoAfter.ModTime().UnixNano() != mtimeBefore {
			sa.flags["changed_during_scan"] = true
		}

		absPath, _ := filepath.Abs(path)
		if realPath, err := filepath.EvalSymlinks(absPath); err == nil {
			absPath = realPath
		}

		sampleKey := sa.harness + ":"
		if sa.sessionID != "" {
			if sa.sessionSub != "" {
				sampleKey += sa.sessionID + ":" + sa.sessionSub
			} else {
				sampleKey += sa.sessionID
			}
		} else if sa.sessionSub != "" {
			sampleKey += absPath + ":" + sa.sessionSub
		} else {
			sampleKey += absPath
		}

		if sa.sessionID != "" && excluded[sa.sessionID] {
			skipped["excluded"]++
			continue
		}
		if resolvedCwd != "" {
			recCwd := ""
			if sa.cwd != "" {
				if abs, err := filepath.Abs(sa.cwd); err == nil {
					if real, err := filepath.EvalSymlinks(abs); err == nil {
						recCwd = real
					} else {
						recCwd = abs
					}
				}
			}
			if recCwd == "" || recCwd != resolvedCwd {
				skipped["cwd_mismatch_or_missing"]++
				continue
			}
		}
		if seen[sampleKey] {
			skipped["duplicate"]++
			continue
		}
		seen[sampleKey] = true
		sr, sm := sa.buildReport(index, sampleKey)
		samplesStruct = append(samplesStruct, sr)
		samplesJSON = append(samplesJSON, sm)
	}

	var phaseVal any
	if opts.Phase != "" {
		phaseVal = opts.Phase
	}

	report := ScanReport{
		"mode":     opts.Mode,
		"phase":    phaseVal,
		"encoding": "o200k_base",
		"sources":  sourceCounts,
		"samples":  samplesJSON,
		"skipped":  skipped,
	}
	if opts.Since != nil || opts.Until != nil {
		var sStr, uStr any
		if opts.Since != nil {
			sStr = opts.Since.Format(time.RFC3339)
		}
		if opts.Until != nil {
			uStr = opts.Until.Format(time.RFC3339)
		}
		report["window"] = []any{sStr, uStr}
	}
	if opts.Mode == "runtime" {
		report["groups"] = BuildGroups(samplesStruct)
	}
	return report, nil
}

func pathExcluded(path string, excluded map[string]bool) bool {
	if len(excluded) == 0 {
		return false
	}
	parts := strings.Split(filepath.ToSlash(path), "/")
	base := filepath.Base(path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	for s := range excluded {
		for _, p := range parts {
			if p == s {
				return true
			}
		}
		if stem == s || strings.HasSuffix(stem, "-"+s) {
			return true
		}
	}
	return false
}

// Compare compares two disjoint startup or runtime JSON reports from the same phase.
func Compare(left, right map[string]any) map[string]any {
	result := map[string]any{"mode": "compare"}

	leftPhase := strField(left, "phase")
	rightPhase := strField(right, "phase")
	if leftPhase == "" || leftPhase != rightPhase {
		result["reason"] = "missing_or_different_phase"
		return result
	}

	leftMode := strField(left, "mode")
	rightMode := strField(right, "mode")
	if (leftMode != "startup" && leftMode != "runtime") || leftMode != rightMode || strField(left, "encoding") != strField(right, "encoding") {
		result["reason"] = "different_measurements"
		return result
	}

	leftSamples := asMapSlice(left["samples"])
	rightSamples := asMapSlice(right["samples"])

	if leftMode == "startup" && len(leftSamples) == 0 && len(rightSamples) == 0 {
		ls, _ := left["sources"].(map[string]any)
		rs, _ := right["sources"].(map[string]any)
		if len(ls) == 0 || !sameKeys(ls, rs) {
			result["reason"] = "different_source_sets"
			return result
		}
		delta := map[string]float64{}
		for k, lv := range ls {
			ln, _ := asFloat(lv)
			rn, _ := asFloat(rs[k])
			delta[k] = rn - ln
		}
		result["source_delta"] = delta
		return result
	}

	result["samples"] = []int{len(leftSamples), len(rightSamples)}
	if len(leftSamples) == 0 || len(rightSamples) == 0 {
		result["reason"] = "empty_cohort"
		return result
	}

	allSamples := append(append([]map[string]any{}, leftSamples...), rightSamples...)
	seenSample := map[string]bool{}
	for _, s := range allSamples {
		id := strField(s, "sample")
		if seenSample[id] {
			result["reason"] = "overlapping_sessions"
			return result
		}
		seenSample[id] = true
	}

	var cohortKey string
	for i, s := range allSamples {
		fork, _ := s["fork"].(bool)
		models := asStringSlice(s["models"])
		if fork || len(models) != 1 {
			result["reason"] = "mixed_or_unknown_cohort"
			return result
		}
		k := strField(s, "harness") + "|" + strField(s, "role") + "|" + models[0]
		if i == 0 {
			cohortKey = k
		} else if k != cohortKey {
			result["reason"] = "mixed_or_unknown_cohort"
			return result
		}
	}

	var windows [][]any
	for _, r := range []map[string]any{left, right} {
		if w, ok := r["window"].([]any); ok {
			windows = append(windows, w)
		}
	}
	if len(windows) > 0 {
		if len(windows) != 2 || len(windows[0]) != 2 || len(windows[1]) != 2 ||
			windows[0][0] == nil || windows[0][1] == nil || windows[1][0] == nil || windows[1][1] == nil {
			result["reason"] = "incomplete_or_mixed_windows"
			return result
		}
	}

	incomplete := map[string]bool{
		"changed_during_scan":     true,
		"untimed_results_skipped": true,
		"missing_tool_content":    true,
		"unmatched_tools":         true,
		"no_observed_results":     true,
	}
	if len(windows) > 0 {
		result["scope"] = "bounded_windows"
	} else {
		incomplete["resumed"] = true
		incomplete["continues"] = true
	}
	for _, s := range allSamples {
		for _, fl := range asStringSlice(s["flags"]) {
			if incomplete[fl] {
				result["reason"] = "incomplete_window_or_results"
				return result
			}
		}
	}

	medians := map[string]any{}
	summarize := func(fields []string, g1, g2 []map[string]any, prefix string) {
		for _, key := range fields {
			v1, ok1 := collectNumbers(g1, key)
			v2, ok2 := collectNumbers(g2, key)
			if !ok1 || !ok2 {
				continue
			}
			b := median(v1)
			a := median(v2)
			medians[prefix+key] = map[string]float64{
				"before": b,
				"after":  a,
				"delta":  a - b,
			}
		}
	}

	if leftMode == "runtime" {
		summarize(Metrics, leftSamples, rightSamples, "")
		skipUsage := false
		for _, s := range allSamples {
			u, _ := s["usage"].(map[string]any)
			if len(u) == 0 {
				skipUsage = true
				break
			}
			for _, fl := range asStringSlice(s["flags"]) {
				if fl == "missing_usage" || fl == "untimed_usage_skipped" {
					skipUsage = true
					break
				}
			}
		}
		if skipUsage {
			result["usage_skipped"] = "incomplete_request_usage"
		} else {
			u1 := extractSubMaps(leftSamples, "usage")
			u2 := extractSubMaps(rightSamples, "usage")
			summarize([]string{"requests", "input", "cached", "uncached", "output", "reasoning"}, u1, u2, "usage_")
			r1 := extractSubMaps(leftSamples, "replay")
			r2 := extractSubMaps(rightSamples, "replay")
			summarize(ReplayFields, r1, r2, "")
		}
		result["medians"] = medians
		return result
	}

	summarize([]string{"first_reported_input", "cached_read"}, leftSamples, rightSamples, "")
	v1 := extractSubMaps(leftSamples, "visible")
	v2 := extractSubMaps(rightSamples, "visible")
	summarize([]string{"system", "instructions", "catalog", "tools"}, v1, v2, "visible_")
	result["medians"] = medians
	if _, ok := medians["first_reported_input"]; !ok {
		result["reason"] = "missing_usage"
	}
	return result
}

func asMapSlice(v any) []map[string]any {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func asStringSlice(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func sameKeys(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func asFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	default:
		if num, ok := v.(interface{ Float64() (float64, error) }); ok {
			f, err := num.Float64()
			return f, err == nil
		}
		return 0, false
	}
}

func collectNumbers(group []map[string]any, key string) ([]float64, bool) {
	out := make([]float64, 0, len(group))
	for _, m := range group {
		v, ok := m[key]
		if !ok || v == nil {
			return nil, false
		}
		f, ok := asFloat(v)
		if !ok {
			return nil, false
		}
		out = append(out, f)
	}
	return out, len(out) > 0
}

func extractSubMaps(group []map[string]any, key string) []map[string]any {
	out := make([]map[string]any, 0, len(group))
	for _, m := range group {
		sub, _ := m[key].(map[string]any)
		if sub == nil {
			sub = map[string]any{}
		}
		out = append(out, sub)
	}
	return out
}

func median(vals []float64) float64 {
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	n := len(cp)
	if n%2 == 1 {
		return cp[n/2]
	}
	return (cp[n/2-1] + cp[n/2]) / 2.0
}
