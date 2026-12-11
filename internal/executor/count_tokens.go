package executor

import (
	"encoding/json"
	"strings"
	"unicode"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/freepi-cliproxy/internal/wire"
)

type tokenEstimate struct {
	TotalTokens int64 `json:"total_tokens"`
	Usage       struct {
		PromptTokens int64 `json:"prompt_tokens"`
	} `json:"usage"`
}

// CountTokens estimates prompt size locally. freepi exposes no token-count
// endpoint, and a count_tokens failure should not cool the credential.
func CountTokens(raw []byte) ([]byte, error) {
	var req pluginapi.ExecutorRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	input := req.Payload
	if len(input) == 0 {
		input = req.OriginalRequest
	}
	var chat struct {
		Messages []struct {
			Content any `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(input, &chat)
	var cjk, other int64
	for _, m := range chat.Messages {
		switch v := m.Content.(type) {
		case string:
			countText(v, &cjk, &other)
		case []any:
			for _, part := range v {
				if obj, ok := part.(map[string]any); ok {
					if text, ok := obj["text"].(string); ok {
						countText(text, &cjk, &other)
					}
				}
			}
		}
	}
	tokens := cjk + (other+3)/4
	response := tokenEstimate{TotalTokens: tokens}
	response.Usage.PromptTokens = tokens
	payload, err := json.Marshal(response)
	if err != nil {
		return nil, err
	}
	return wire.OKEnvelope(pluginapi.ExecutorResponse{Payload: payload})
}

func countText(text string, cjk, other *int64) {
	for _, r := range strings.TrimSpace(text) {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			*cjk++
		} else {
			*other++
		}
	}
}
