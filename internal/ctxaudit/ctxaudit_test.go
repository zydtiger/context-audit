package ctxaudit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeJSONL(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wordCounter(s string) int {
	return len(strings.Fields(s))
}

func TestCodexStartupAndReplayRuntime(t *testing.T) {
	tmp := t.TempDir()
	globalFile := filepath.Join(tmp, "global.md")
	_ = os.WriteFile(globalFile, []byte("Global rule text"), 0o644)

	rollout := filepath.Join(tmp, "codex.jsonl")
	writeJSONL(t, rollout, []string{
		`{"type":"session_meta","payload":{"id":"sess-1","cwd":"/repo","base_instructions":{"text":"Base system prompt"}}}`,
		`{"type":"turn_context","payload":{"model":"gpt-5.4"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions\nGlobal rule text\nGlobal rule text"}]}}`,
		`{"type":"token_usage_record","payload":{"response_id":"r1","model":"gpt-5.4","usage":{"input_tokens":1000,"cached_input_tokens":400,"output_tokens":50,"reasoning_output_tokens":10}}}`,
		`{"type":"response_item","payload":{"type":"function_call","call_id":"c1","name":"shell_command","arguments":"rg foo"}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"one two three four five"}}`,
		`{"type":"token_usage_record","payload":{"response_id":"r2","model":"gpt-5.4","usage":{"input_tokens":1200,"cached_input_tokens":900,"output_tokens":30,"reasoning_output_tokens":5}}}`,
		// Duplicate response_id must be ignored
		`{"type":"token_usage_record","payload":{"response_id":"r2","model":"gpt-5.4","usage":{"input_tokens":1200,"cached_input_tokens":900,"output_tokens":30,"reasoning_output_tokens":5}}}`,
	})

	// 1. Startup
	sRep, err := Scan(ScanOptions{
		Mode:        "startup",
		Files:       []string{rollout},
		GlobalFiles: []string{globalFile},
		Phase:       "p1",
		Count:       wordCounter,
		EnvLookup:   func(string) string { return "" },
	})
	if err != nil {
		t.Fatal(err)
	}
	samples := sRep["samples"].([]map[string]any)
	if len(samples) != 1 {
		t.Fatalf("expected 1 startup sample, got %d", len(samples))
	}
	matches := samples[0]["matches"].(map[string]any)
	if matches["global_1"] != 2 {
		t.Fatalf("expected global_1 match count 2, got %v", matches["global_1"])
	}
	if first := samples[0]["first_reported_input"].(*int); first == nil || *first != 1000 {
		t.Fatalf("expected first_reported_input=1000, got %v", first)
	}

	// 2. Runtime
	rRep, err := Scan(ScanOptions{
		Mode:      "runtime",
		Files:     []string{rollout},
		Phase:     "p1",
		Count:     wordCounter,
		EnvLookup: func(string) string { return "" },
	})
	if err != nil {
		t.Fatal(err)
	}
	rs := rRep["samples"].([]map[string]any)[0]
	usage := rs["usage"].(UsageMap)
	if *usage["requests"] != 2 || *usage["input"] != 2200 || *usage["cached"] != 1300 || *usage["uncached"] != 900 {
		t.Fatalf("unexpected usage: %+v", usage)
	}
	replay := rs["replay"].(*ReplayReport)
	// Tool output of 5 words followed by 1 later request (r2) => exposure=5
	if replay.Exposure != 5 || replay.ByTool["shell_read"]["outputs"] != 1 {
		t.Fatalf("unexpected replay: %+v", replay)
	}
}

func TestAGYCheckpointsReducedGuardAndPrivacy(t *testing.T) {
	tmp := t.TempDir()
	logsDir := filepath.Join(tmp, "conv-42", ".system_generated", "logs")
	full := filepath.Join(logsDir, "transcript_full.jsonl")
	reduced := filepath.Join(logsDir, "transcript.jsonl")

	writeJSONL(t, full, []string{
		`{"step_index":1,"type":"SYSTEM_MESSAGE","content":"sys"}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","model":"gemini","input_tokens":100,"cache_read_tokens":200,"output_tokens":20,"tool_calls":[{"name":"read_file","args":{"StartLine":1}}]}`,
		`{"step_index":3,"type":"GENERIC","content":"Warning: truncated output\nhello world"}`,
		`{"step_index":4,"type":"CHECKPOINT","input_tokens":50,"cache_read_tokens":100}`,
		`{"step_index":5,"type":"PLANNER_RESPONSE","model":"gemini"}`,
	})
	writeJSONL(t, reduced, []string{`{"step_index":1,"type":"USER_INPUT"}`})

	// Reduced transcript alongside transcript_full.jsonl must be rejected.
	if _, err := Scan(ScanOptions{Mode: "runtime", Files: []string{reduced}, Count: wordCounter, EnvLookup: func(string) string { return "" }}); err == nil || !strings.Contains(err.Error(), "select the full AGY transcript once") {
		t.Fatalf("expected AGY reduced transcript error, got %v", err)
	}

	rep, err := Scan(ScanOptions{Mode: "runtime", Files: []string{full}, Count: wordCounter, EnvLookup: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	s := rep["samples"].([]map[string]any)[0]
	if s["truncated"] != 1 || s["compactions"] != 1 || s["unreported_requests"] != 1 {
		t.Fatalf("unexpected agy metrics: %+v", s)
	}
	cp := s["checkpoint_usage"].(UsageMap)
	if *cp["input"] != 150 {
		t.Fatalf("expected checkpoint input=150, got %+v", cp)
	}
}

func TestOverlapAndTimeWindowAndCompare(t *testing.T) {
	// Test continuous overlap (>= 3 lines, >= 100 tokens)
	ov := NewOverlap(wordCounter)
	bigLine := strings.TrimSpace(strings.Repeat("word ", 40))
	block := strings.Join([]string{bigLine, bigLine, bigLine}, "\n")
	if got := ov.Add(block, wordCounter(block)); got != 0 {
		t.Fatalf("first add should have 0 overlap, got %d", got)
	}
	block2 := "prefix line\n" + block + "\nsuffix line"
	if got := ov.Add(block2, wordCounter(block2)); got < 100 {
		t.Fatalf("expected overlap >= 100, got %d", got)
	}

	// Test Compare phase/cohort/delta
	tmp := t.TempDir()
	f1 := filepath.Join(tmp, "s1.jsonl")
	f2 := filepath.Join(tmp, "s2.jsonl")
	writeJSONL(t, f1, []string{
		`{"type":"session","id":"s1","model":"m1"}`,
		`{"timestamp":"2026-11-01T10:00:00Z","role":"assistant","usage":{"input_tokens":1000,"cached_input_tokens":200,"output_tokens":50}}`,
		`{"timestamp":"2026-11-01T10:01:00Z","type":"tool_result","tool":"read","content":"alpha beta gamma"}`,
		`{"timestamp":"2026-11-01T10:02:00Z","role":"assistant","usage":{"input_tokens":1100,"cached_input_tokens":500,"output_tokens":40}}`,
	})
	writeJSONL(t, f2, []string{
		`{"type":"session","id":"s2","model":"m1"}`,
		`{"timestamp":"2026-11-02T10:00:00Z","role":"assistant","usage":{"input_tokens":800,"cached_input_tokens":200,"output_tokens":40}}`,
		`{"timestamp":"2026-11-02T10:01:00Z","type":"tool_result","tool":"read","content":"alpha"}`,
		`{"timestamp":"2026-11-02T10:02:00Z","role":"assistant","usage":{"input_tokens":850,"cached_input_tokens":400,"output_tokens":30}}`,
	})

	since1, _ := time.Parse(time.RFC3339, "2026-11-01T09:00:00Z")
	until1, _ := time.Parse(time.RFC3339, "2026-11-01T11:00:00Z")
	since2, _ := time.Parse(time.RFC3339, "2026-11-02T09:00:00Z")
	until2, _ := time.Parse(time.RFC3339, "2026-11-02T11:00:00Z")

	r1, err := Scan(ScanOptions{Mode: "runtime", Files: []string{f1}, Phase: "verify", Since: &since1, Until: &until1, Count: wordCounter, EnvLookup: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := Scan(ScanOptions{Mode: "runtime", Files: []string{f2}, Phase: "verify", Since: &since2, Until: &until2, Count: wordCounter, EnvLookup: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}

	// Round-trip through JSON just like CLI compare does.
	b1, _ := json.Marshal(r1)
	b2, _ := json.Marshal(r2)
	var m1, m2 map[string]any
	_ = json.Unmarshal(b1, &m1)
	_ = json.Unmarshal(b2, &m2)

	cmp := Compare(m1, m2)
	if cmp["scope"] != "bounded_windows" {
		t.Fatalf("expected bounded_windows scope, got %+v", cmp)
	}
	medians := cmp["medians"].(map[string]any)
	expDelta := medians["exposure"].(map[string]float64)["delta"]
	if expDelta != -2 {
		t.Fatalf("expected exposure delta -2 (1 - 3), got %v", expDelta)
	}
}

func TestO200KTokenizerWorksOffline(t *testing.T) {
	counter, err := NewO200KCounter()
	if err != nil {
		t.Fatal(err)
	}
	n := counter("Hello, world! This is an offline o200k_base BPE check.")
	if n <= 0 {
		t.Fatalf("expected positive token count, got %d", n)
	}
}

func TestClaudeSubagentSessionIDAndSampleKey(t *testing.T) {
	tmp := t.TempDir()
	subDir := filepath.Join(tmp, "claude-sess-1", "subagents")
	workerA := filepath.Join(subDir, "worker-a.jsonl")
	workerB := filepath.Join(subDir, "worker-b.jsonl")

	writeJSONL(t, workerA, []string{
		`{"type":"assistant","uuid":"u1","sessionId":"claude-sess-1","agentId":"agent-a","isSidechain":true,"message":{"role":"assistant","model":"claude-sonnet-4-5","usage":{"input_tokens":100,"cache_read_input_tokens":50,"output_tokens":20}}}`,
		`{"type":"api-request-shape","uuid":"u2","shape":{"system":"sys"}}`,
		`{"type":"system","uuid":"u3","subtype":"turn_end"}`,
	})
	writeJSONL(t, workerB, []string{
		`{"type":"assistant","uuid":"u4","sessionId":"claude-sess-1","agentId":"agent-b","isSidechain":true,"message":{"role":"assistant","model":"claude-sonnet-4-5","usage":{"input_tokens":120,"cache_read_input_tokens":60,"output_tokens":25}}}`,
		`{"type":"system","uuid":"u5","subtype":"turn_end"}`,
	})

	rep, err := Scan(ScanOptions{
		Mode:      "runtime",
		Files:     []string{workerA, workerB},
		Count:     wordCounter,
		EnvLookup: func(string) string { return "" },
	})
	if err != nil {
		t.Fatal(err)
	}
	samples := rep["samples"].([]map[string]any)
	if len(samples) != 2 {
		t.Fatalf("expected 2 subagent samples, got %d (skipped=%v)", len(samples), rep["skipped"])
	}
	for i, s := range samples {
		if s["role"] != "worker" {
			t.Fatalf("sample %d: expected role=worker, got %v", i, s["role"])
		}
	}
	if samples[0]["sample"] == samples[1]["sample"] {
		t.Fatalf("expected distinct sample fingerprints for two subagents under same sessionId, both got %v", samples[0]["sample"])
	}

	// CLAUDE_CODE_SESSION_ID exclusion must still skip worker-a even though trailing rows lack sessionId.
	exclRep, err := Scan(ScanOptions{
		Mode:  "runtime",
		Files: []string{workerA},
		Count: wordCounter,
		EnvLookup: func(k string) string {
			if k == "CLAUDE_CODE_SESSION_ID" {
				return "claude-sess-1"
			}
			return ""
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(exclRep["samples"].([]map[string]any)); got != 0 {
		t.Fatalf("expected 0 samples when CLAUDE_CODE_SESSION_ID matches, got %d", got)
	}
	skipped := exclRep["skipped"].(map[string]int)
	if skipped["excluded"] != 1 {
		t.Fatalf("expected skipped[excluded]=1, got %v", skipped)
	}
}

func TestReplayReportHighestJSONSerialization(t *testing.T) {
	tmp := t.TempDir()
	f := filepath.Join(tmp, "zero-exposure.jsonl")
	writeJSONL(t, f, []string{
		`{"type":"session","id":"s-zero","model":"m1"}`,
		`{"timestamp":"2026-11-01T10:00:00Z","role":"assistant","usage":{"input_tokens":500,"cached_input_tokens":100,"output_tokens":20}}`,
		`{"timestamp":"2026-11-01T10:01:00Z","type":"tool_result","tool":"read","content":"alpha beta"}`,
	})

	rep, err := Scan(ScanOptions{
		Mode:      "runtime",
		Files:     []string{f},
		Count:     wordCounter,
		EnvLookup: func(string) string { return "" },
	})
	if err != nil {
		t.Fatal(err)
	}

	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}

	sampleReplay := decoded["samples"].([]any)[0].(map[string]any)["replay"].(map[string]any)
	highest, ok := sampleReplay["highest"]
	if !ok {
		t.Fatalf("expected sample replay to include \"highest\" key when empty, got %v", sampleReplay)
	}
	if arr, ok := highest.([]any); !ok || len(arr) != 0 {
		t.Fatalf("expected sample replay \"highest\" to be empty JSON array, got %#v", highest)
	}

	groupReplay := decoded["groups"].([]any)[0].(map[string]any)["replay"].(map[string]any)
	if _, exists := groupReplay["highest"]; exists {
		t.Fatalf("expected group replay to omit \"highest\", got %v", groupReplay)
	}
}

func TestGenericMessagesContainerTopLevelUsageAndValidation(t *testing.T) {
	tmp := t.TempDir()
	valid := filepath.Join(tmp, "chat-export.json")
	if err := os.WriteFile(valid, []byte(`{
		"id": "chat-1",
		"model": "gpt-5.4",
		"messages": [
			{"role": "system", "content": "system rule one"},
			{"role": "user", "content": "hello"}
		],
		"usage": {
			"prompt_tokens": 120,
			"completion_tokens": 15,
			"prompt_tokens_details": {"cached_tokens": 40}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := Scan(ScanOptions{
		Mode:      "startup",
		Files:     []string{valid},
		Count:     wordCounter,
		EnvLookup: func(string) string { return "" },
	})
	if err != nil {
		t.Fatalf("Scan valid messages container failed: %v", err)
	}
	sample := rep["samples"].([]map[string]any)[0]
	first, _ := sample["first_reported_input"].(*int)
	cached, _ := sample["cached_read"].(*int)
	if first == nil || *first != 120 || cached == nil || *cached != 40 {
		t.Fatalf("expected first_reported_input=120 cached_read=40, got first=%v cached=%v flags=%v", first, cached, sample["flags"])
	}

	corrupt := filepath.Join(tmp, "bad-messages.json")
	if err := os.WriteFile(corrupt, []byte(`{"id":"bad","messages":"not-an-array"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Scan(ScanOptions{
		Mode:      "startup",
		Files:     []string{corrupt},
		Count:     wordCounter,
		EnvLookup: func(string) string { return "" },
	}); err == nil || !strings.Contains(err.Error(), "invalid generic event") {
		t.Fatalf("expected invalid generic event error for non-array messages, got %v", err)
	}
}
