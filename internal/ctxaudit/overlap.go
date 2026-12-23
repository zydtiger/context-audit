package ctxaudit

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

var headerRe = regexp.MustCompile(
	`^Script (?:completed|failed|running)[^\n]*\n(?:Wall time .*\n)?(?:Output:\n)?(?:Warning: truncated output .*\n(?:Total output lines: .*\n)?)?`,
)

// Fingerprint hashes a label/session identity to 16 hex chars without exposing raw strings.
func Fingerprint(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])[:16]
}

type shingleKey [3]string

type indexedLine struct {
	lines []string
	start int
}

// Overlap tracks repeated full tool outputs or >=3-line, >=100-token runs within one compaction window.
type Overlap struct {
	count TokenCounter
	full  map[string]bool
	index map[shingleKey][]indexedLine
}

func NewOverlap(count TokenCounter) *Overlap {
	return &Overlap{
		count: count,
		full:  map[string]bool{},
		index: map[shingleKey][]indexedLine{},
	}
}

func splitPythonLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

func (o *Overlap) Add(value string, rawSize int) int {
	body := strings.TrimSpace(headerRe.ReplaceAllString(value, ""))
	size := rawSize
	if body != value {
		size = o.count(body)
	}
	if size < 100 {
		return 0
	}
	digest := Fingerprint(body)
	if o.full[digest] {
		return size
	}
	o.full[digest] = true

	lines := splitPythonLines(body)
	if len(lines) < 3 {
		return 0
	}

	keys := make([]shingleKey, 0, len(lines)-2)
	for i := 0; i+2 < len(lines); i++ {
		keys = append(keys, shingleKey{lines[i], lines[i+1], lines[i+2]})
	}

	matched := 0
	end := 0
	for i, key := range keys {
		if i < end {
			continue
		}
		candidates, ok := o.index[key]
		if !ok {
			continue
		}
		longest := 3
		for _, cand := range candidates {
			limit := len(lines) - i
			if rem := len(cand.lines) - cand.start; rem < limit {
				limit = rem
			}
			if limit <= longest || lines[i+longest] != cand.lines[cand.start+longest] {
				continue
			}
			n := 3
			for n < limit && lines[i+n] == cand.lines[cand.start+n] {
				n++
			}
			if n > longest {
				longest = n
			}
			if i+longest == len(lines) {
				break
			}
		}
		tokens := o.count(strings.Join(lines[i:i+longest], "\n"))
		if tokens >= 100 {
			matched += tokens
			end = i + longest
		}
	}

	// Index after matching so a result can never overlap with itself.
	for i, key := range keys {
		o.index[key] = append(o.index[key], indexedLine{lines: lines, start: i})
	}
	if matched > size {
		return size
	}
	return matched
}
