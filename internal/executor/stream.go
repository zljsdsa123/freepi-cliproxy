package executor

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// SSE handling for the freepi chat endpoint.
//
// The upstream emits standard "data: {chunk}" frames terminated by
// "data: [DONE]". The host expects the plugin to hand it bare JSON chunk
// payloads: the chat-completions handler adds the "data: " prefix itself, so a
// framed payload would come out doubled.

const doneMarker = "[DONE]"

// scanChunks reads an SSE stream, invoking emit for every decoded JSON chunk.
// It returns whether the stream produced any content or tool calls. An
// OpenAI-shaped error frame is returned as *streamError so the caller can
// classify it instead of forwarding it as content.
func scanChunks(r io.Reader, emit func([]byte) error) (bool, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 8<<20)
	sawChunk := false
	sawContent := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == doneMarker {
			sawChunk = true
			break
		}
		if !json.Valid([]byte(data)) {
			continue
		}
		sawChunk = true
		if business := decodeBusinessError([]byte(data)); business != nil {
			return sawContent, business
		}
		if chunkHasContent([]byte(data)) {
			sawContent = true
		}
		if emit != nil {
			if err := emit([]byte(data)); err != nil {
				return sawContent, err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return sawContent, err
	}
	if !sawChunk {
		return false, fmt.Errorf("freepi stream ended without any chunk or [DONE]")
	}
	return sawContent, nil
}

// chunkHasContent reports whether a delta carries text, reasoning or a tool
// call. A role-only or finish-only frame does not count.
func chunkHasContent(payload []byte) bool {
	var event struct {
		Choices []struct {
			Delta struct {
				Content          *string         `json:"content"`
				ReasoningContent *string         `json:"reasoning_content"`
				ToolCalls        json.RawMessage `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if json.Unmarshal(payload, &event) != nil {
		return false
	}
	for _, choice := range event.Choices {
		delta := choice.Delta
		if delta.Content != nil && *delta.Content != "" {
			return true
		}
		if delta.ReasoningContent != nil && *delta.ReasoningContent != "" {
			return true
		}
		if len(delta.ToolCalls) > 0 && string(delta.ToolCalls) != "null" && string(delta.ToolCalls) != "[]" {
			return true
		}
	}
	return false
}

// streamError carries an upstream error frame that arrived with HTTP 200.
type streamError struct {
	Code    string
	Message string
}

func (e *streamError) Error() string {
	if e.Code == "" {
		return e.Message
	}
	return e.Code + ": " + e.Message
}

// decodeBusinessError recognizes an OpenAI-shaped error frame.
func decodeBusinessError(payload []byte) *streamError {
	var wrapped struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(payload, &wrapped) == nil && len(wrapped.Error) > 0 && string(wrapped.Error) != "null" {
		if inner := parseErrorObject(wrapped.Error); inner != nil {
			return inner
		}
	}
	return parseErrorObject(payload)
}

func parseErrorObject(payload []byte) *streamError {
	var parsed struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
	}
	if json.Unmarshal(payload, &parsed) != nil {
		return nil
	}
	code := strings.Trim(strings.TrimSpace(string(parsed.Code)), `"`)
	if code == "" || code == "null" || code == "0" {
		return nil
	}
	return &streamError{Code: code, Message: parsed.Message}
}

// frameChunk applies the client-facing framing: chat-completions handlers add
// the "data: " prefix themselves, cross-format translators expect it.
func frameChunk(chunk []byte, needsSSEFrame bool) []byte {
	if !needsSSEFrame {
		return chunk
	}
	return append(append([]byte("data: "), chunk...), '\n', '\n')
}
