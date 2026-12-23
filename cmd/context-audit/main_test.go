package main

import (
	"flag"
	"reflect"
	"testing"
)

func TestCLIValidation(t *testing.T) {
	if code := runScan("startup", []string{"--help"}); code != 0 {
		t.Fatalf("expected 0 on --help, got %d", code)
	}
	if code := runScan("runtime", []string{}); code != 2 {
		t.Fatalf("expected 2 on runtime with no files, got %d", code)
	}
	if code := runScan("runtime", []string{"--harness", "unknown", "a.jsonl"}); code != 2 {
		t.Fatalf("expected 2 on invalid harness, got %d", code)
	}
	if code := runCompare([]string{"only-one.json"}); code != 2 {
		t.Fatalf("expected 2 on compare with 1 arg, got %d", code)
	}
}

func TestPermuteFlagsDoubleDash(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		wantHarness string
		wantPos     []string
	}{
		{
			name:    "positional around double dash",
			args:    []string{"a.jsonl", "--", "b.jsonl"},
			wantPos: []string{"a.jsonl", "b.jsonl"},
		},
		{
			name:        "flag after positional and dash-prefixed file after double dash",
			args:        []string{"a.jsonl", "--harness", "claude", "--", "-b.jsonl"},
			wantHarness: "claude",
			wantPos:     []string{"a.jsonl", "-b.jsonl"},
		},
		{
			name:        "flags only",
			args:        []string{"--harness", "codex"},
			wantHarness: "codex",
			wantPos:     []string{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("runtime", flag.ContinueOnError)
			harness := fs.String("harness", "", "")
			if err := fs.Parse(permuteFlags(fs, tc.args)); err != nil {
				t.Fatalf("unexpected parse error: %v", err)
			}
			if *harness != tc.wantHarness {
				t.Fatalf("harness = %q, want %q", *harness, tc.wantHarness)
			}
			if !reflect.DeepEqual(fs.Args(), tc.wantPos) {
				t.Fatalf("fs.Args() = %v, want %v", fs.Args(), tc.wantPos)
			}
		})
	}
}
