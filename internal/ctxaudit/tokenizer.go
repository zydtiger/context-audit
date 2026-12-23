package ctxaudit

import (
	"fmt"

	"github.com/tiktoken-go/tokenizer"
)

// TokenCounter counts tokens in a plain string (ordinary text, no special token parsing).
type TokenCounter func(string) int

// NewO200KCounter returns an offline o200k_base BPE token counter.
func NewO200KCounter() (TokenCounter, error) {
	codec, err := tokenizer.Get(tokenizer.O200kBase)
	if err != nil {
		return nil, fmt.Errorf("load o200k_base tokenizer: %w", err)
	}
	return func(text string) int {
		if text == "" {
			return 0
		}
		ids, _, err := codec.Encode(text)
		if err != nil {
			return 0
		}
		return len(ids)
	}, nil
}
