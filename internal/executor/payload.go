package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zljsdsa123/freepi-cliproxy/internal/freepi"
	"github.com/zljsdsa123/freepi-cliproxy/internal/models"
)

const defaultMaxTokens = 8192

// prepareBody rebuilds the client request into the shape freepi accepts.
//
// The upstream is OpenAI-compatible, so this is mostly a cleanup pass: pin the
// model (aliases are resolved by the host before the executor sees them), fill
// in a sane max_tokens, normalize message shapes, and ask for usage on streams.
func prepareBody(payload []byte, model string) ([]byte, string, error) {
	var body map[string]any
	if err := json.Unmarshal(payload, &body); err != nil {
		return nil, "", fmt.Errorf("decode chat request: %w", err)
	}
	if model == "" {
		model, _ = body["model"].(string)
	}
	if strings.TrimSpace(model) == "" {
		model = "particle"
	}
	body["model"] = model

	// max_completion_tokens is the newer spelling; keep whichever the client
	// sent and drop the duplicate the upstream may reject.
	if _, ok := body["max_completion_tokens"]; ok {
		delete(body, "max_tokens")
	} else if maxTokens, ok := numberValue(body["max_tokens"]); !ok || maxTokens <= 0 {
		body["max_tokens"] = defaultMaxTokens
	}

	// Model visibility is enforced here too: the upstream silently falls back to
	// particle for unknown ids, so passing one through would show the client a
	// model it did not ask for.
	if _, allowed := models.Allowed(context.Background(), model); !allowed {
		return nil, "", fmt.Errorf("model %q is not exposed by this plugin", model)
	}

	toolsEnabled := false
	if tools, ok := body["tools"].([]any); ok && len(tools) > 0 {
		toolsEnabled = true
	}
	if messages, ok := body["messages"].([]any); ok {
		// Apply the prompt-template rewrites before normalizing roles/content.
		// This matches the Qoder provider behavior: identity openers only change
		// in system/developer messages, while exact blocked phrases are sanitized
		// in text across all messages.
		rewriteIncomingMessages(messages)
		out := make([]any, 0, len(messages))
		for _, raw := range messages {
			message, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			out = append(out, normalizeMessage(message, toolsEnabled))
		}
		body["messages"] = out
	}

	// The upstream is always called in streaming mode: the plugin folds the
	// stream back into one completion when the client asked for a non-streaming
	// answer, and pass-through framing is decided per chunk.
	body["stream"] = true
	s := freepi.CurrentSettings()
	if s.CaptureStream != nil && *s.CaptureStream {
		setStreamUsage(body)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, "", err
	}
	return encoded, model, nil
}

// setStreamUsage asks the upstream for a final usage frame without clobbering a
// stream_options object the client already sent.
func setStreamUsage(body map[string]any) {
	options, _ := body["stream_options"].(map[string]any)
	if options == nil {
		options = map[string]any{}
	}
	if _, ok := options["include_usage"]; !ok {
		options["include_usage"] = true
	}
	body["stream_options"] = options
}

func numberValue(raw any) (float64, bool) {
	switch v := raw.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false
}

// rewriteModel pins the response's "model" field to the model the client asked
// for: the upstream reports its own routing name otherwise.
func rewriteModel(payload []byte, model string) []byte {
	model = strings.TrimSpace(model)
	if model == "" {
		return payload
	}
	var parsed map[string]any
	if json.Unmarshal(payload, &parsed) != nil {
		return payload
	}
	current, _ := parsed["model"].(string)
	if current == model {
		return payload
	}
	parsed["model"] = model
	rewritten, err := json.Marshal(parsed)
	if err != nil {
		return payload
	}
	return rewritten
}
