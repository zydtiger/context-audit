package ctxaudit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	buildTestRe = regexp.MustCompile(`\b(pytest|cargo test|nix build|nix flake check|prek run|npm test|pnpm test)\b`)
	shellReadRe = regexp.MustCompile(`\b(rg|grep|sed|cat|head|tail|awk|find|ls|fd|wc)\b`)
	gitRe       = regexp.MustCompile(`\bgit `)
)

// ParseInstant parses a zoned ISO-8601 timestamp string or numeric epoch (seconds or ms).
func ParseInstant(v any) (time.Time, error) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return time.Time{}, fmt.Errorf("invalid timestamp")
		}
		return epochToTime(f), nil
	case float64:
		return epochToTime(x), nil
	case int64:
		return epochToTime(float64(x)), nil
	case int:
		return epochToTime(float64(x)), nil
	case string:
		return ParseISOInstant(x)
	default:
		return time.Time{}, fmt.Errorf("invalid timestamp")
	}
}

func epochToTime(f float64) time.Time {
	if f > 1e11 {
		f = f / 1000.0
	}
	sec := int64(f)
	nsec := int64((f - float64(sec)) * 1e9)
	return time.Unix(sec, nsec).UTC()
}

// ParseISOInstant parses an ISO-8601 string requiring an explicit timezone offset or Z.
func ParseISOInstant(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, fmt.Errorf("timezone required")
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999999-0700",
		"2006-01-02T15:04:05-0700",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05Z07:00",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("timezone required")
}

// ExtractBlocks returns visible text and count of unmeasured media blocks.
func ExtractBlocks(value any) (string, int) {
	switch x := value.(type) {
	case string:
		return x, 0
	case []any:
		var texts []string
		media := 0
		for _, block := range x {
			switch b := block.(type) {
			case string:
				texts = append(texts, b)
			case map[string]any:
				kind := strField(b, "type")
				if kind == "" {
					kind = "text"
				}
				switch kind {
				case "text", "input_text", "output_text", "tool_result":
					inner := b["text"]
					if inner == nil {
						inner = b["content"]
					}
					text, count := ExtractBlocks(inner)
					if text != "" {
						texts = append(texts, text)
					}
					media += count
				case "image", "input_image", "image_url", "audio", "video", "document", "tool_reference":
					media++
				}
			}
		}
		return strings.Join(texts, "\n"), media
	default:
		return "", 0
	}
}

// ClassifyToolFamily maps a tool call name and arguments into bounded categories.
func ClassifyToolFamily(name string, args any) string {
	detail := stringifyArgs(args)
	lower := strings.ToLower(name)
	if strings.Contains(lower, "bash") || strings.Contains(lower, "shell") ||
		strings.Contains(lower, "exec") || strings.Contains(lower, "command") {
		if strings.Contains(detail, "web__run") {
			return "web"
		}
		if strings.Contains(detail, "references/") || strings.Contains(detail, "SKILL.md") {
			return "guide_batch"
		}
		if buildTestRe.MatchString(detail) {
			return "build_test"
		}
		if shellReadRe.MatchString(detail) {
			return "shell_read"
		}
		if gitRe.MatchString(detail) {
			return "git"
		}
		return "shell"
	}
	if strings.Contains(detail, "references/") {
		return "reference"
	}
	if strings.Contains(detail, "SKILL.md") {
		return "skill"
	}
	if lower == "read_file" {
		if m, ok := args.(map[string]any); ok {
			_, hasStart := m["StartLine"]
			_, hasEnd := m["EndLine"]
			if hasStart || hasEnd {
				return "read_range"
			}
			return "read_file"
		}
	}
	if lower == "search_web" {
		return "web"
	}
	if strings.Contains(lower, "read") || strings.Contains(lower, "view") || strings.Contains(lower, "open") {
		return "read"
	}
	if strings.Contains(lower, "search") || strings.Contains(lower, "grep") || strings.Contains(lower, "find") {
		return "search"
	}
	return "other"
}

func stringifyArgs(args any) string {
	if args == nil {
		return ""
	}
	if s, ok := args.(string); ok {
		return s
	}
	b, err := json.Marshal(args)
	if err != nil {
		return fmt.Sprintf("%v", args)
	}
	return string(b)
}

func DetectHarness(row map[string]any) string {
	kind := strField(row, "type")
	if _, ok := row["messages"]; ok {
		return "generic"
	}
	switch kind {
	case "session_meta", "response_item", "turn_context", "event_msg", "token_usage_record":
		return "codex"
	}
	if _, ok := row["step_index"]; ok {
		return "agy"
	}
	if ev := strField(row, "event"); ev == "step_update" || ev == "result" {
		return "agy"
	}
	if (kind == "session" && hasKey(row, "version")) || hasKey(row, "parentId") {
		return "pi"
	}
	if hasKey(row, "sessionId") || hasKey(row, "parentUuid") || kind == "api-request-shape" {
		return "claude"
	}
	return "generic"
}

type recordItem struct {
	number int
	row    map[string]any
}

func decodeJSONValue(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	// Ensure no trailing non-whitespace tokens in this single JSON value.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("trailing data")
	}
	return v, nil
}

// readRecords streams JSONL or a single JSON object/array from path without 64KB line limits.
func readRecords(path string, emit func(number int, row map[string]any) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	reader := bufio.NewReaderSize(f, 256*1024)
	first := true
	lineNum := 0

	for {
		line, rerr := reader.ReadBytes('\n')
		if rerr != nil && rerr != io.EOF {
			return rerr
		}
		if len(line) == 0 && rerr == io.EOF {
			break
		}
		lineNum++
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			if rerr == io.EOF {
				break
			}
			continue
		}

		val, derr := decodeJSONValue(trimmed)
		if derr != nil && first {
			// Try reading entire rest of file as a single multi-line JSON object or array.
			rest, readAllErr := io.ReadAll(reader)
			if readAllErr != nil {
				return fmt.Errorf("invalid JSON event at line %d", lineNum)
			}
			full := append(line, rest...)
			val, derr = decodeJSONValue(bytes.TrimSpace(full))
			if derr != nil {
				return fmt.Errorf("invalid JSON event at line %d", lineNum)
			}
			switch x := val.(type) {
			case []any:
				for i, entry := range x {
					m, ok := entry.(map[string]any)
					if !ok {
						return fmt.Errorf("invalid JSON event at line %d", i+1)
					}
					if err := emit(i+1, m); err != nil {
						return err
					}
				}
				return nil
			case map[string]any:
				return emit(lineNum, x)
			default:
				return fmt.Errorf("invalid JSON event at line %d", lineNum)
			}
		}
		if derr != nil {
			return fmt.Errorf("invalid JSON event at line %d", lineNum)
		}

		if first {
			if arr, ok := val.([]any); ok {
				for i, entry := range arr {
					m, ok := entry.(map[string]any)
					if !ok {
						return fmt.Errorf("invalid JSON event at line %d", i+1)
					}
					if err := emit(i+1, m); err != nil {
						return err
					}
				}
				rest, _ := io.ReadAll(reader)
				if len(bytes.TrimSpace(rest)) > 0 {
					return fmt.Errorf("invalid JSON event at line %d", lineNum)
				}
				return nil
			}
		}

		m, ok := val.(map[string]any)
		if !ok {
			return fmt.Errorf("invalid JSON event at line %d", lineNum)
		}
		if err := emit(lineNum, m); err != nil {
			return err
		}
		first = false
		if rerr == io.EOF {
			break
		}
	}
	return nil
}

type transcriptReader struct {
	audit *sessionAudit
	path  string
	calls map[string]string
	queue []string
	seen  map[string]bool
}

func newTranscriptReader(a *sessionAudit, path string) *transcriptReader {
	return &transcriptReader{
		audit: a,
		path:  path,
		calls: map[string]string{},
		seen:  map[string]bool{},
	}
}

func (tr *transcriptReader) once(key any) bool {
	if key == nil {
		return true
	}
	s := fmt.Sprintf("%T:%v", key, key)
	if tr.seen[s] {
		return false
	}
	tr.seen[s] = true
	return true
}

func (tr *transcriptReader) read(requested string) error {
	a := tr.audit
	err := readRecords(tr.path, func(num int, row map[string]any) error {
		a.line = num
		if a.harness == "" {
			if requested != "" {
				a.harness = requested
			} else {
				a.harness = DetectHarness(row)
			}
			if a.harness == "agy" {
				if isAGYReducedOrChunk(tr.path) {
					return fmt.Errorf("select the full AGY transcript once")
				}
				if sid := agyPathSessionID(tr.path); sid != "" {
					a.sessionID = sid
				}
			}
		}

		ts := row["timestamp"]
		if ts == nil {
			ts = row["created_at"]
		}
		if err := a.applyTime(ts); err != nil {
			return fmt.Errorf("invalid %s event at record %d", a.harness, a.line)
		}
		if a.cwd == "" {
			if cwd := strField(row, "cwd"); cwd != "" {
				a.cwd = cwd
			}
		}
		if model := strField(row, "model"); model != "" {
			a.models[model] = true
		}

		var herr error
		switch a.harness {
		case "codex":
			herr = tr.handleCodex(row)
		case "pi":
			herr = tr.handlePi(row)
		case "claude":
			herr = tr.handleClaude(row)
		case "agy":
			herr = tr.handleAGY(row)
		case "generic":
			herr = tr.handleGeneric(row)
		default:
			herr = fmt.Errorf("unsupported harness %q", a.harness)
		}
		if herr != nil {
			return fmt.Errorf("invalid %s event at record %d", a.harness, a.line)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if a.harness == "" || !a.recognized {
		return fmt.Errorf("no supported events in input")
	}
	if len(tr.queue) > 0 || len(tr.calls) > 0 {
		a.flags["unmatched_tools"] = true
	}
	return nil
}

func isAGYReducedOrChunk(path string) bool {
	parts := strings.Split(filepath.ToSlash(path), "/")
	for _, p := range parts {
		if p == "chunks" {
			return true
		}
	}
	if filepath.Base(path) == "transcript.jsonl" {
		full := filepath.Join(filepath.Dir(path), "transcript_full.jsonl")
		if _, err := os.Stat(full); err == nil {
			return true
		}
	}
	return false
}

func agyPathSessionID(path string) string {
	dir := filepath.Dir(path)
	if filepath.Base(dir) != "logs" {
		return ""
	}
	sysGen := filepath.Dir(dir)
	if filepath.Base(sysGen) != ".system_generated" {
		return ""
	}
	return filepath.Base(filepath.Dir(sysGen))
}

func (tr *transcriptReader) handleCodex(row map[string]any) error {
	a := tr.audit
	kind := strField(row, "type")
	p, _ := row["payload"].(map[string]any)

	switch kind {
	case "session_meta":
		if p == nil {
			p = map[string]any{}
		}
		if id := strField(p, "id"); id != "" {
			a.sessionID = id
		}
		if cwd := strField(p, "cwd"); cwd != "" {
			a.cwd = cwd
		}
		if src, ok := p["source"].(map[string]any); ok {
			if _, hasSub := src["subagent"]; hasSub {
				a.worker = true
			}
		}
		if strField(p, "forked_from_id") != "" {
			a.fork = true
		}
		if base, ok := p["base_instructions"].(map[string]any); ok {
			a.recordSource("system", base["text"])
		} else if p["base_instructions"] != nil {
			a.recordSource("system", p["base_instructions"])
		}
	case "turn_context":
		if m := strField(p, "model"); m != "" {
			a.models[m] = true
		}
	case "compacted":
		a.compact()
	case "token_usage_record":
		if p == nil || !tr.once(p["response_id"]) {
			return nil
		}
		data, _ := p["usage"].(map[string]any)
		if data == nil {
			data = map[string]any{}
		}
		if m := strField(p, "model"); m != "" {
			a.models[m] = true
		}
		if err := a.recordRequest(data, false, false); err != nil {
			return err
		}
		return a.recordStartupUsage(data, "input_tokens", "cached_input_tokens", "", false, false)
	case "event_msg":
		if p != nil && strField(p, "type") == "token_count" {
			info, _ := p["info"].(map[string]any)
			if info != nil {
				last, _ := info["last_token_usage"].(map[string]any)
				if last != nil {
					return a.recordStartupUsage(last, "input_tokens", "cached_input_tokens", "", false, false)
				}
			}
		}
	case "response_item":
		if p != nil {
			return tr.handleGeneric(p)
		}
	case "message", "function_call_output", "function_call":
		return tr.handleGeneric(row)
	}
	return nil
}

func (tr *transcriptReader) handlePi(row map[string]any) error {
	a := tr.audit
	kind := strField(row, "type")
	m, _ := row["message"].(map[string]any)

	switch kind {
	case "session":
		if id := strField(row, "id"); id != "" {
			a.sessionID = id
		}
		if strField(row, "parentSession") != "" {
			a.fork = true
		}
	case "compaction":
		a.compact()
	case "context_edit":
		a.flags["context_edited"] = true
	case "message":
		if !tr.once(row["id"]) || m == nil {
			return nil
		}
		role := strField(m, "role")
		if role == "system" {
			if sections, ok := m["sections"].(map[string]any); ok && len(sections) > 0 {
				for k, v := range sections {
					label := "system"
					switch k {
					case "project_context":
						label = "instructions"
					case "skills":
						label = "catalog"
					case "tools":
						label = "tools"
					}
					a.recordSource(label, v)
				}
				return nil
			}
		}
		if role == "assistant" {
			if u, ok := m["usage"].(map[string]any); ok {
				if err := a.recordStartupUsage(u, "input", "cacheRead", "cacheWrite", false, false); err != nil {
					return err
				}
			}
		}
		tr.handleMessage(m)
	}
	return nil
}

func (tr *transcriptReader) handleClaude(row map[string]any) error {
	a := tr.audit
	sid := strField(row, "sessionId")
	if sid != "" && a.sessionID == "" {
		a.sessionID = sid
	}
	isSide, _ := row["isSidechain"].(bool)
	agentID := strField(row, "agentId")
	if isSide || agentID != "" || filepath.Base(filepath.Dir(tr.path)) == "subagents" {
		a.worker = true
		if sid != "" {
			a.sessionID = sid
		}
		if agentID != "" {
			a.sessionSub = agentID
		} else if a.sessionSub == "" {
			a.sessionSub = strings.TrimSuffix(filepath.Base(tr.path), filepath.Ext(tr.path))
		}
	}
	kind := strField(row, "type")
	if !tr.once(row["uuid"]) {
		return nil
	}
	switch {
	case kind == "system" && strField(row, "subtype") == "compact_boundary":
		a.compact()
	case kind == "api-request-shape" && !a.started:
		shape, _ := row["shape"].(map[string]any)
		if shape != nil {
			a.recordSource("system", shape["system"])
			if tools := shape["tools"]; tools != nil {
				b, err := json.Marshal(tools)
				if err == nil {
					a.recordSource("tools", string(b))
				}
			}
		}
	case kind == "attachment" && !a.started:
		att, _ := row["attachment"].(map[string]any)
		if att != nil {
			switch strField(att, "type") {
			case "skill_listing":
				c := att["content"]
				if c == nil {
					c = row["rendered"]
				}
				a.recordSource("catalog", c)
			case "instructions":
				if files, ok := att["files"].([]any); ok {
					for _, f := range files {
						if fm, ok := f.(map[string]any); ok {
							a.recordSource("instructions", fm["content"])
						}
					}
				}
			}
		}
	case kind == "assistant" || kind == "user":
		m, _ := row["message"].(map[string]any)
		if m == nil {
			m = row
		}
		if kind == "assistant" {
			if u, ok := m["usage"].(map[string]any); ok {
				if err := a.recordStartupUsage(u, "input_tokens", "cache_read_input_tokens", "cache_creation_input_tokens", false, false); err != nil {
					return err
				}
			}
		}
		tr.handleMessage(m)
	}
	return nil
}

func (tr *transcriptReader) handleAGY(row map[string]any) error {
	a := tr.audit
	kind := strField(row, "type")
	if !tr.once(row["step_index"]) {
		return nil
	}
	switch {
	case kind == "PLANNER_RESPONSE":
		if err := a.recordRequest(row, true, false); err != nil {
			return err
		}
		if err := a.recordStartupUsage(row, "input_tokens", "cache_read_tokens", "", true, false); err != nil {
			return err
		}
		if calls, ok := row["tool_calls"].([]any); ok {
			for _, c := range calls {
				if cm, ok := c.(map[string]any); ok {
					tr.queue = append(tr.queue, ClassifyToolFamily(strField(cm, "name"), cm["args"]))
				}
			}
		}
		a.started = true
	case kind == "GENERIC":
		label := "unattributed"
		if len(tr.queue) > 0 {
			label = tr.queue[0]
			tr.queue = tr.queue[1:]
		}
		mediaCnt := 0
		if media, ok := row["media"].([]any); ok {
			mediaCnt = len(media)
		}
		a.recordResult(label, row["content"], mediaCnt)
	case kind == "CHECKPOINT":
		if err := a.recordRequest(row, true, true); err != nil {
			return err
		}
		a.compact()
	case kind == "SYSTEM_MESSAGE":
		a.recordSource("system", row["content"])
	case kind == "USER_INPUT":
		a.recognized = true
	case strField(row, "event") == "result":
		a.recognized = true
		a.flags["aggregate_usage_only"] = true
		resObj, ok := row["result"].(map[string]any)
		if !ok {
			return fmt.Errorf("missing result object")
		}
		u, _ := resObj["usage"].(map[string]any)
		if u == nil {
			u = map[string]any{}
		}
		return a.recordStartupUsage(u, "input_tokens", "cache_read_tokens", "", true, true)
	case strField(row, "event") == "step_update":
		step, ok := row["step_update"].(map[string]any)
		if !ok {
			return fmt.Errorf("missing step_update object")
		}
		if strField(step, "step_type") == "tool" {
			if out, exists := step["output"]; exists {
				a.recordResult(ClassifyToolFamily(strField(step, "tool_name"), step["args"]), out, 0)
			} else {
				a.flags["missing_tool_content"] = true
				a.recognized = true
			}
		}
	}
	return nil
}

func (tr *transcriptReader) handleMessage(m map[string]any) {
	a := tr.audit
	role := strField(m, "role")
	content := m["content"]
	if model := strField(m, "model"); model != "" {
		a.models[model] = true
	}

	switch role {
	case "system", "developer", "user":
		var parts []any
		if list, ok := content.([]any); ok {
			parts = list
		} else {
			parts = []any{content}
		}
		for _, part := range parts {
			if pm, ok := part.(map[string]any); ok && strField(pm, "type") == "tool_result" {
				tr.recordOutput(strField(pm, "tool_use_id"), pm["content"], "")
				continue
			}
			val, _ := ExtractBlocks([]any{part})
			if strings.HasPrefix(val, "<skills_instructions>") {
				a.recordSource("catalog", val)
			} else if strings.HasPrefix(val, "# AGENTS.md instructions") {
				a.recordSource("instructions", val)
			} else if role != "user" {
				a.recordSource("system", val)
			}
		}
		a.recognized = true
	case "assistant":
		a.started = true
		a.recognized = true
		if list, ok := content.([]any); ok {
			for _, item := range list {
				cm, ok := item.(map[string]any)
				if !ok {
					continue
				}
				t := strField(cm, "type")
				if t == "tool_use" || t == "toolCall" {
					args := cm["input"]
					if args == nil {
						args = cm["arguments"]
					}
					tr.calls[strField(cm, "id")] = ClassifyToolFamily(strField(cm, "name"), args)
				}
			}
		}
		if tcs, ok := m["tool_calls"].([]any); ok {
			for _, item := range tcs {
				cm, ok := item.(map[string]any)
				if !ok {
					continue
				}
				fn, _ := cm["function"].(map[string]any)
				if fn == nil {
					fn = cm
				}
				tr.calls[strField(cm, "id")] = ClassifyToolFamily(strField(fn, "name"), fn["arguments"])
			}
		}
	case "tool", "toolResult":
		callID := strField(m, "toolCallId")
		if callID == "" {
			callID = strField(m, "tool_call_id")
		}
		tName := strField(m, "toolName")
		if tName == "" {
			tName = strField(m, "name")
		}
		tr.recordOutput(callID, content, tName)
	}
}

func (tr *transcriptReader) recordOutput(key string, content any, fallbackName string) {
	label := ""
	if key != "" {
		if found, ok := tr.calls[key]; ok {
			label = found
			delete(tr.calls, key)
		}
	}
	if label == "" {
		label = ClassifyToolFamily(fallbackName, "")
	}
	tr.audit.recordResult(label, content, 0)
}

func (tr *transcriptReader) handleGeneric(row map[string]any) error {
	a := tr.audit
	kind := strField(row, "type")

	switch {
	case hasKey(row, "messages"):
		msgs, ok := row["messages"].([]any)
		if !ok {
			return fmt.Errorf("invalid messages list")
		}
		sid := strField(row, "session_id")
		if sid == "" {
			sid = strField(row, "id")
		}
		if sid != "" {
			a.sessionID = sid
		}
		outerLine := a.line
		for i, item := range msgs {
			a.line = i + 1
			mm, ok := item.(map[string]any)
			if !ok {
				return fmt.Errorf("invalid message")
			}
			ts := mm["timestamp"]
			if ts == nil {
				ts = mm["created_at"]
			}
			if err := a.applyTime(ts); err != nil {
				return err
			}
			if err := tr.handleGeneric(mm); err != nil {
				return err
			}
		}
		a.line = outerLine
	case kind == "session":
		if id := strField(row, "id"); id != "" {
			a.sessionID = id
		}
		if w, ok := row["worker"].(bool); ok {
			a.worker = w
		}
		if fk, ok := row["fork"].(bool); ok {
			a.fork = fk
		}
	case kind == "compaction" || kind == "compacted":
		a.compact()
	case kind == "instructions" || kind == "catalog" || kind == "system":
		a.recordSource(kind, row["content"])
	case kind == "function_call" || kind == "custom_tool_call":
		args := row["arguments"]
		if args == nil {
			args = row["input"]
		}
		tr.calls[strField(row, "call_id")] = ClassifyToolFamily(strField(row, "name"), args)
	case strings.HasSuffix(kind, "_call_output"):
		tr.recordOutput(strField(row, "call_id"), row["output"], "")
	case kind == "tool_result":
		tr.recordOutput(strField(row, "tool_call_id"), row["content"], strField(row, "tool"))
	case hasKey(row, "role") || kind == "message":
		m, _ := row["message"].(map[string]any)
		if m == nil {
			m = row
		}
		tr.handleMessage(m)
	}

	isReq := a.harness == "generic" && strField(row, "role") == "assistant"
	if hasKey(row, "usage") || isReq {
		var u map[string]any
		if rawUsage := row["usage"]; rawUsage != nil {
			var ok bool
			u, ok = rawUsage.(map[string]any)
			if !ok {
				return fmt.Errorf("invalid usage object")
			}
		}
		if u == nil {
			u = map[string]any{}
		}
		if hasKey(u, "prompt_tokens") {
			normalized := make(map[string]any, len(u)+3)
			for k, v := range u {
				normalized[k] = v
			}
			normalized["input_tokens"] = u["prompt_tokens"]
			normalized["output_tokens"] = u["completion_tokens"]
			if details, ok := u["prompt_tokens_details"].(map[string]any); ok {
				normalized["cached_input_tokens"] = details["cached_tokens"]
			}
			u = normalized
		}
		if isReq {
			if err := a.recordRequest(u, false, false); err != nil {
				return err
			}
		}
		if err := a.recordStartupUsage(u, "input_tokens", "cached_input_tokens", "", false, false); err != nil {
			return err
		}
	}
	return nil
}

func strField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return s
	case json.Number:
		return s.String()
	default:
		return strconv.FormatInt(0, 10)[0:0] // empty for non-string/number
	}
}

func hasKey(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	_, ok := m[key]
	return ok
}
