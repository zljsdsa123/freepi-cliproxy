package freepi

import (
	"encoding/json"
	"strings"
)

// Conversation-ownership placeholder.
//
// freepi pins a conversation to the account that first served it. Replaying the
// same history on another account returns HTTP 200 with this sentence as the
// assistant content and an all-zero usage block. Passing it through would look
// like the model answered with an English policy line, so the executor detects
// it and treats it as a retryable account conflict instead of a completion.

const ownerConflictText = "This conversation belongs to another free-pi account"

// IsOwnerConflictText reports whether s is the ownership placeholder.
func IsOwnerConflictText(s string) bool {
	lower := strings.ToLower(s)
	return strings.Contains(lower, "belongs to another free-pi account") ||
		strings.Contains(lower, "sharing or rotating accounts isn't allowed")
}

// MayBeOwnerConflict reports whether s could still grow into the placeholder.
// Streaming forwards chunks as they arrive, so the caller uses this to hold a
// stream whose opening text might be the placeholder rather than answering
// first and retracting later.
func MayBeOwnerConflict(s string) bool {
	text := strings.ToLower(strings.TrimSpace(s))
	if text == "" {
		return true
	}
	if IsOwnerConflictText(text) {
		return true
	}
	marker := strings.ToLower(ownerConflictText)
	head := text
	if len(head) > len(marker) {
		head = head[:len(marker)]
	}
	return strings.HasPrefix(marker, head)
}

// OwnerConflictIn inspects a non-streaming chat body for the placeholder.
func OwnerConflictIn(jsonBody []byte) bool {
	var parsed struct {
		Choices []struct {
			Message struct {
				Content any `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error   map[string]any `json:"error"`
		Message string         `json:"message"`
	}
	if json.Unmarshal(jsonBody, &parsed) != nil {
		return false
	}
	for _, choice := range parsed.Choices {
		if IsOwnerConflictText(contentText(choice.Message.Content)) {
			return true
		}
	}
	if msg, ok := parsed.Error["message"].(string); ok && IsOwnerConflictText(msg) {
		return true
	}
	return IsOwnerConflictText(parsed.Message)
}

func contentText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var b strings.Builder
		for _, part := range v {
			if m, ok := part.(map[string]any); ok {
				if text, ok := m["text"].(string); ok {
					b.WriteString(text)
				}
			}
		}
		return b.String()
	}
	return ""
}

// LooksFake200 reports the empty-success shape freepi returns when the ad gate
// intercepts a request: HTTP 200, empty content, and zero prompt tokens.
func LooksFake200(body []byte) bool {
	var parsed struct {
		Choices []struct {
			Message struct {
				Content          any    `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     *float64 `json:"prompt_tokens"`
			CompletionTokens *float64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return false
	}
	if len(parsed.Choices) == 0 {
		return false
	}
	msg := parsed.Choices[0].Message
	if strings.TrimSpace(contentText(msg.Content)) != "" || strings.TrimSpace(msg.ReasoningContent) != "" {
		return false
	}
	usage := parsed.Usage
	if usage.PromptTokens == nil || usage.CompletionTokens == nil {
		// No usage block at all: an empty completion is still suspicious, but
		// streaming frames legitimately omit usage until the end. Only the
		// non-streaming caller reaches here, where a missing usage block with
		// no content means the upstream answered nothing.
		return true
	}
	return *usage.PromptTokens == 0 && *usage.CompletionTokens == 0
}
