package executor

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// bytesAccumulator folds streamed OpenAI deltas into one chat.completion, used
// by the non-streaming path and by hosts that ask for a stream but cannot take
// one.
type bytesAccumulator struct {
	content   strings.Builder
	reasoning strings.Builder
	toolCalls []map[string]any
	finish    string
	usage     json.RawMessage
	role      string
}

func (f *bytesAccumulator) absorb(payload []byte) {
	var event struct {
		Choices []struct {
			Delta struct {
				Role             string          `json:"role"`
				Content          *string         `json:"content"`
				ReasoningContent *string         `json:"reasoning_content"`
				ToolCalls        json.RawMessage `json:"tool_calls"`
			} `json:"delta"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(payload, &event) != nil {
		return
	}
	if len(event.Usage) > 0 && string(event.Usage) != "null" {
		f.usage = event.Usage
	}
	for _, choice := range event.Choices {
		if choice.FinishReason != "" {
			f.finish = choice.FinishReason
		}
		delta := choice.Delta
		if delta.Role != "" {
			f.role = delta.Role
		}
		if delta.Content != nil && *delta.Content != "" {
			f.content.WriteString(*delta.Content)
		}
		if delta.ReasoningContent != nil && *delta.ReasoningContent != "" {
			f.reasoning.WriteString(*delta.ReasoningContent)
		}
		f.absorbToolCalls(delta.ToolCalls)
	}
}

// absorbToolCalls keeps the longest argument string per index. Upstreams either
// resend cumulative snapshots or stream fragments; both collapse to the same
// rule.
func (f *bytesAccumulator) absorbToolCalls(raw json.RawMessage) {
	if len(raw) == 0 || string(raw) == "null" {
		return
	}
	var calls []map[string]any
	if json.Unmarshal(raw, &calls) != nil {
		return
	}
	for i, call := range calls {
		index := i
		if n, ok := numberValue(call["index"]); ok {
			index = int(n)
		}
		entry := f.ensureTool(index)
		if id, ok := call["id"].(string); ok && id != "" {
			entry["id"] = id
		}
		if callType, ok := call["type"].(string); ok && callType != "" {
			entry["type"] = callType
		}
		fn, _ := call["function"].(map[string]any)
		if fn == nil {
			continue
		}
		if name, ok := fn["name"].(string); ok && name != "" {
			entry["name"] = name
		}
		args, _ := fn["arguments"].(string)
		if args == "" {
			continue
		}
		current, _ := entry["arguments"].(string)
		switch {
		case current == "":
			entry["arguments"] = args
		case args == current:
		case strings.HasPrefix(args, current):
			entry["arguments"] = args
		default:
			entry["arguments"] = current + args
		}
	}
}

func (f *bytesAccumulator) ensureTool(index int) map[string]any {
	for len(f.toolCalls) <= index {
		f.toolCalls = append(f.toolCalls, map[string]any{"index": len(f.toolCalls)})
	}
	return f.toolCalls[index]
}

// completion renders the folded chat.completion body.
func (f *bytesAccumulator) completion(model string) []byte {
	message := map[string]any{"role": "assistant", "content": f.content.String()}
	if f.reasoning.Len() > 0 {
		message["reasoning_content"] = f.reasoning.String()
	}
	if calls := f.toolCallList(); len(calls) > 0 {
		message["tool_calls"] = calls
	}
	finish := f.finish
	if finish == "" {
		if len(f.toolCalls) > 0 {
			finish = "tool_calls"
		} else {
			finish = "stop"
		}
	}
	completion := map[string]any{
		"object": "chat.completion",
		"model":  model,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       message,
			"finish_reason": finish,
		}},
	}
	if len(f.usage) > 0 {
		completion["usage"] = f.usage
	}
	payload, err := json.Marshal(completion)
	if err != nil {
		return []byte(fmt.Sprintf(`{"object":"chat.completion","model":%q,"choices":[]}`, model))
	}
	return payload
}

func (f *bytesAccumulator) toolCallList() []any {
	if len(f.toolCalls) == 0 {
		return nil
	}
	calls := make([]any, 0, len(f.toolCalls))
	for _, entry := range f.toolCalls {
		name, _ := entry["name"].(string)
		if name == "" {
			continue
		}
		args, _ := entry["arguments"].(string)
		call := map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":      name,
				"arguments": args,
			},
		}
		if id, ok := entry["id"].(string); ok && id != "" {
			call["id"] = id
		}
		if callType, ok := entry["type"].(string); ok && callType != "" {
			call["type"] = callType
		}
		calls = append(calls, call)
	}
	if len(calls) == 0 {
		return nil
	}
	return calls
}

// deltaText returns the text carried by one chunk, used to detect the
// conversation-ownership placeholder as it streams.
func deltaText(payload []byte) string {
	var event struct {
		Choices []struct {
			Delta struct {
				Content string `json:"content"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if json.Unmarshal(payload, &event) != nil {
		return ""
	}
	for _, choice := range event.Choices {
		if choice.Delta.Content != "" {
			return choice.Delta.Content
		}
	}
	return ""
}

func businessJSON(e *streamError) string {
	encoded, _ := json.Marshal(map[string]any{"code": e.Code, "message": e.Message})
	return string(encoded)
}

func asOwnerConflict(err error, target **ownerConflictError) bool {
	return errors.As(err, target)
}

func asStreamError(err error, target **streamError) bool {
	return errors.As(err, target)
}
