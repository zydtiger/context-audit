package ctxaudit

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ReplayFields lists the four replay exposure metrics.
var ReplayFields = []string{"exposure", "overlap_exposure", "excess_2000", "excess_4000"}

// UsageMap tracks request counts and token totals with null propagation for unknown fields.
type UsageMap map[string]*int

func intPtr(v int) *int { return &v }

// parseNonNegInt strictly parses a JSON integer >= 0 (rejecting floats, strings, bools, negatives).
func parseNonNegInt(v any) (*int, bool, error) {
	if v == nil {
		return nil, false, nil
	}
	switch n := v.(type) {
	case json.Number:
		s := n.String()
		if strings.ContainsAny(s, ".eE") {
			return nil, false, fmt.Errorf("invalid token count")
		}
		iv, err := strconv.Atoi(s)
		if err != nil || iv < 0 {
			return nil, false, fmt.Errorf("invalid token count")
		}
		return &iv, true, nil
	case int:
		if n < 0 {
			return nil, false, fmt.Errorf("invalid token count")
		}
		return &n, true, nil
	case int64:
		if n < 0 {
			return nil, false, fmt.Errorf("invalid token count")
		}
		iv := int(n)
		return &iv, true, nil
	default:
		return nil, false, fmt.Errorf("invalid token count")
	}
}

// AddUsage accumulates one request's token usage into total, keeping unknown fields nil.
func AddUsage(total UsageMap, row map[string]any, additive bool) error {
	inPtr, _, err := parseNonNegInt(row["input_tokens"])
	if err != nil {
		return err
	}
	cacheKey := "cached_input_tokens"
	if additive {
		cacheKey = "cache_read_tokens"
	}
	cachedPtr, _, err := parseNonNegInt(row[cacheKey])
	if err != nil {
		return err
	}
	outPtr, _, err := parseNonNegInt(row["output_tokens"])
	if err != nil {
		return err
	}
	reasonPtr, _, err := parseNonNegInt(row["reasoning_output_tokens"])
	if err != nil {
		return err
	}

	var inputVal, uncachedVal *int
	if additive {
		uncachedVal = inPtr
		if inPtr != nil && cachedPtr != nil {
			inputVal = intPtr(*inPtr + *cachedPtr)
		}
	} else {
		inputVal = inPtr
		if inPtr != nil && cachedPtr != nil {
			if *cachedPtr > *inPtr {
				return fmt.Errorf("cached input exceeds total input")
			}
			uncachedVal = intPtr(*inPtr - *cachedPtr)
		}
	}

	AddCounts(total, UsageMap{
		"requests":  intPtr(1),
		"input":     inputVal,
		"cached":    cachedPtr,
		"uncached":  uncachedVal,
		"output":    outPtr,
		"reasoning": reasonPtr,
	})
	return nil
}

// AddCounts merges values into total; any nil value makes the aggregate nil.
func AddCounts(total, values UsageMap) {
	for k, n := range values {
		prior, exists := total[k]
		if !exists {
			if n == nil {
				total[k] = nil
			} else {
				total[k] = intPtr(*n)
			}
			continue
		}
		if n == nil || prior == nil {
			total[k] = nil
		} else {
			total[k] = intPtr(*prior + *n)
		}
	}
}

func sizeBand(size int) string {
	switch {
	case size < 2000:
		return "<2k"
	case size < 4000:
		return "2k-4k"
	case size < 10000:
		return "4k-10k"
	default:
		return "10k+"
	}
}

type pendingResult struct {
	record  int
	label   string
	size    int
	overlap int
	start   int
}

// ReplayHighestEntry records one top replay-exposure tool output.
type ReplayHighestEntry struct {
	Record        int    `json:"record"`
	Tool          string `json:"tool"`
	Text          int    `json:"text"`
	LaterRequests int    `json:"later_requests"`
	Exposure      int    `json:"exposure"`
}

// ReplayReport is the per-sample replay block in JSON output.
type ReplayReport struct {
	Exposure        int                       `json:"exposure"`
	OverlapExposure int                       `json:"overlap_exposure"`
	Excess2000      int                       `json:"excess_2000"`
	Excess4000      int                       `json:"excess_4000"`
	ByTool          map[string]map[string]int `json:"by_tool"`
	BySize          map[string]map[string]int `json:"by_size"`
	Highest         []ReplayHighestEntry      `json:"highest"`
}

// GroupReplayReport is the per-group replay block in JSON output (without Highest).
type GroupReplayReport struct {
	Exposure        int                       `json:"exposure"`
	OverlapExposure int                       `json:"overlap_exposure"`
	Excess2000      int                       `json:"excess_2000"`
	Excess4000      int                       `json:"excess_4000"`
	ByTool          map[string]map[string]int `json:"by_tool"`
	BySize          map[string]map[string]int `json:"by_size"`
}

// Replay counts later measured requests in each recorded compaction window.
type Replay struct {
	Usage       UsageMap
	Checkpoints UsageMap
	pending     []pendingResult
	totals      map[string]int
	byTool      map[string]map[string]int
	bySize      map[string]map[string]int
	top         []ReplayHighestEntry
}

func NewReplay() *Replay {
	return &Replay{
		Usage:       UsageMap{},
		Checkpoints: UsageMap{},
		totals: map[string]int{
			"exposure":         0,
			"overlap_exposure": 0,
			"excess_2000":      0,
			"excess_4000":      0,
		},
		byTool: map[string]map[string]int{},
		bySize: map[string]map[string]int{},
	}
}

func (r *Replay) currentRequests() int {
	if p, ok := r.Usage["requests"]; ok && p != nil {
		return *p
	}
	return 0
}

func (r *Replay) Result(record int, label string, size, overlap int) {
	r.pending = append(r.pending, pendingResult{
		record:  record,
		label:   label,
		size:    size,
		overlap: overlap,
		start:   r.currentRequests(),
	})
}

func (r *Replay) Flush() {
	cur := r.currentRequests()
	for _, p := range r.pending {
		later := cur - p.start
		exposure := p.size * later
		overlapExp := p.overlap * later
		ex2k := max(0, p.size-2000) * later
		ex4k := max(0, p.size-4000) * later

		r.totals["exposure"] += exposure
		r.totals["overlap_exposure"] += overlapExp
		r.totals["excess_2000"] += ex2k
		r.totals["excess_4000"] += ex4k

		tb := r.byTool[p.label]
		if tb == nil {
			tb = map[string]int{}
			r.byTool[p.label] = tb
		}
		tb["outputs"]++
		tb["text"] += p.size
		tb["exposure"] += exposure
		tb["overlap_exposure"] += overlapExp
		tb["excess_2000"] += ex2k
		tb["excess_4000"] += ex4k

		band := sizeBand(p.size)
		sb := r.bySize[band]
		if sb == nil {
			sb = map[string]int{}
			r.bySize[band] = sb
		}
		sb["outputs"]++
		sb["text"] += p.size
		sb["exposure"] += exposure

		if exposure > 0 {
			r.top = append(r.top, ReplayHighestEntry{
				Record:        p.record,
				Tool:          p.label,
				Text:          p.size,
				LaterRequests: later,
				Exposure:      exposure,
			})
			sort.Slice(r.top, func(i, j int) bool {
				if r.top[i].Exposure != r.top[j].Exposure {
					return r.top[i].Exposure > r.top[j].Exposure
				}
				if r.top[i].Record != r.top[j].Record {
					return r.top[i].Record > r.top[j].Record
				}
				if r.top[i].Tool != r.top[j].Tool {
					return r.top[i].Tool > r.top[j].Tool
				}
				return r.top[i].Text > r.top[j].Text
			})
			if len(r.top) > 5 {
				r.top = r.top[:5]
			}
		}
	}
	r.pending = r.pending[:0]
}

func (r *Replay) Report() *ReplayReport {
	r.Flush()
	if len(r.Usage) == 0 {
		return nil
	}
	highest := r.top
	if highest == nil {
		highest = []ReplayHighestEntry{}
	}
	return &ReplayReport{
		Exposure:        r.totals["exposure"],
		OverlapExposure: r.totals["overlap_exposure"],
		Excess2000:      r.totals["excess_2000"],
		Excess4000:      r.totals["excess_4000"],
		ByTool:          r.byTool,
		BySize:          r.bySize,
		Highest:         highest,
	}
}

// GroupSummary aggregates runtime samples by (harness, role, fork).
type GroupSummary struct {
	Harness            string             `json:"harness"`
	Role               string             `json:"role"`
	Fork               bool               `json:"fork"`
	Sessions           int                `json:"sessions"`
	Measured           int                `json:"measured"`
	Flags              map[string]int     `json:"flags"`
	Usage              UsageMap           `json:"usage"`
	CheckpointUsage    UsageMap           `json:"checkpoint_usage"`
	Replay             *GroupReplayReport `json:"replay"`
	Outputs            int                `json:"outputs"`
	Text               int                `json:"text"`
	Large              int                `json:"large"`
	LargeText          int                `json:"large_text"`
	Truncated          int                `json:"truncated"`
	Overlap            int                `json:"overlap"`
	Nontext            int                `json:"nontext"`
	Compactions        int                `json:"compactions"`
	UnreportedRequests int                `json:"unreported_requests"`
}

func BuildGroups(samples []SampleReport) []GroupSummary {
	type gKey struct {
		harness string
		role    string
		fork    bool
	}
	buckets := map[gKey][]SampleReport{}
	for _, s := range samples {
		k := gKey{harness: s.Harness, role: s.Role, fork: s.Fork}
		buckets[k] = append(buckets[k], s)
	}
	keys := make([]gKey, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].harness != keys[j].harness {
			return keys[i].harness < keys[j].harness
		}
		if keys[i].role != keys[j].role {
			return keys[i].role < keys[j].role
		}
		return !keys[i].fork && keys[j].fork
	})

	out := make([]GroupSummary, 0, len(keys))
	for _, k := range keys {
		rows := buckets[k]
		usage := UsageMap{}
		checkpoints := UsageMap{}
		flags := map[string]int{}
		tools := map[string]map[string]int{}
		sizes := map[string]map[string]int{}
		repTotals := map[string]int{}
		measured := 0

		g := GroupSummary{
			Harness:  k.harness,
			Role:     k.role,
			Fork:     k.fork,
			Sessions: len(rows),
			Flags:    flags,
		}

		for _, row := range rows {
			for _, fl := range row.Flags {
				flags[fl]++
			}
			g.Outputs += row.Outputs
			g.Text += row.Text
			g.Large += row.Large
			g.LargeText += row.LargeText
			g.Truncated += row.Truncated
			g.Overlap += row.Overlap
			g.Nontext += row.Nontext
			g.Compactions += row.Compactions
			g.UnreportedRequests += row.UnreportedRequests

			if len(row.CheckpointUsage) > 0 {
				AddCounts(checkpoints, row.CheckpointUsage)
			}
			if len(row.Usage) == 0 {
				continue
			}
			measured++
			AddCounts(usage, row.Usage)
			if row.Replay != nil {
				repTotals["exposure"] += row.Replay.Exposure
				repTotals["overlap_exposure"] += row.Replay.OverlapExposure
				repTotals["excess_2000"] += row.Replay.Excess2000
				repTotals["excess_4000"] += row.Replay.Excess4000
				for label, counts := range row.Replay.ByTool {
					dst := tools[label]
					if dst == nil {
						dst = map[string]int{}
						tools[label] = dst
					}
					for mk, mv := range counts {
						dst[mk] += mv
					}
				}
				for band, counts := range row.Replay.BySize {
					dst := sizes[band]
					if dst == nil {
						dst = map[string]int{}
						sizes[band] = dst
					}
					for mk, mv := range counts {
						dst[mk] += mv
					}
				}
			}
		}

		g.Measured = measured
		if len(usage) > 0 {
			g.Usage = usage
			g.Replay = &GroupReplayReport{
				Exposure:        repTotals["exposure"],
				OverlapExposure: repTotals["overlap_exposure"],
				Excess2000:      repTotals["excess_2000"],
				Excess4000:      repTotals["excess_4000"],
				ByTool:          tools,
				BySize:          sizes,
			}
		}
		if len(checkpoints) > 0 {
			g.CheckpointUsage = checkpoints
		}
		out = append(out, g)
	}
	return out
}
