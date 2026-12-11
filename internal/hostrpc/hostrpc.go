// Package hostrpc bridges plugin code to the cliproxy host's RPC surface.
//
// The transport itself cannot live here: reaching the host means calling through
// the C function-pointer table handed to the plugin at init, which is cgo
// territory and therefore confined to package main. So main injects its
// cgo-backed transport once at startup and everything else talks to the host
// through the typed helpers below, without knowing cgo exists.
package hostrpc

import (
	"encoding/json"
	"fmt"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"

	"github.com/zljsdsa123/freepi-cliproxy/internal/wire"
)

// Transport sends one host RPC and returns the raw response bytes.
type Transport func(method string, request []byte) ([]byte, error)

// transport is written once by cliproxy_plugin_init, before the host is able to
// issue any RPC, and only read afterwards.
var transport Transport

// SetTransport installs the cgo-backed host transport. Called from
// cliproxy_plugin_init while the host table is still being negotiated.
func SetTransport(fn Transport) { transport = fn }

// Call invokes a host RPC method through the injected transport.
func Call(method string, request []byte) ([]byte, error) {
	if transport == nil {
		return nil, fmt.Errorf("host API unavailable")
	}
	return transport(method, request)
}

// Log forwards a structured message to the host logger. Best effort: a logging
// failure must never affect request handling.
func Log(level, message string, fields map[string]any) {
	payload := map[string]any{"level": level, "message": message}
	if len(fields) > 0 {
		payload["fields"] = fields
	}
	body, errMarshal := json.Marshal(payload)
	if errMarshal != nil {
		return
	}
	_, _ = Call(pluginabi.MethodHostLog, body)
}

// StreamEmit pushes one chunk payload to the host stream. Returns an error if
// the host rejected it (e.g. the client already disconnected and the stream was
// closed), which the pump uses to stop reading a dead upstream.
func StreamEmit(streamID string, payload []byte) error {
	if streamID == "" {
		return fmt.Errorf("no stream id")
	}
	body, _ := json.Marshal(map[string]any{"stream_id": streamID, "payload": payload})
	_, err := Call(pluginabi.MethodHostStreamEmit, body)
	return err
}

// StreamEmitError pushes an OpenAI-shaped error object into the stream. Kept
// for compatibility with hosts that only look at the payload.
func StreamEmitError(streamID, message string) {
	if streamID == "" {
		return
	}
	errJSON, _ := json.Marshal(map[string]any{"error": map[string]any{"message": message}})
	_ = StreamEmit(streamID, errJSON)
}

// StreamEmitErrorDetail pushes the structured upstream error into the stream so
// the host can classify it (status, retry-after, credential scope) even though
// the RPC already returned OK.
func StreamEmitErrorDetail(streamID string, upstream *wire.UpstreamError) {
	if streamID == "" || upstream == nil {
		return
	}
	detail := map[string]any{
		"code":        upstream.Code,
		"message":     upstream.Error(),
		"retryable":   upstream.Retryable,
		"http_status": upstream.Status,
	}
	if upstream.RetryAfterSeconds > 0 {
		detail["retry_after_seconds"] = upstream.RetryAfterSeconds
	}
	if upstream.CredentialScoped {
		detail["credential_scoped"] = true
	}
	body, _ := json.Marshal(map[string]any{"stream_id": streamID, "error_detail": detail})
	_, _ = Call(pluginabi.MethodHostStreamEmit, body)
}

// StreamClose signals the host that the stream is finished.
func StreamClose(streamID string) {
	if streamID == "" {
		return
	}
	body, _ := json.Marshal(map[string]any{"stream_id": streamID})
	_, _ = Call(pluginabi.MethodHostStreamClose, body)
}

// AuthSave writes a credential file through the host, which also upserts the
// in-memory record so the management panel reflects the change without waiting
// for the next refresh cycle.
func AuthSave(name string, storage json.RawMessage) error {
	body, errBody := json.Marshal(map[string]any{"name": name, "json": storage})
	if errBody != nil {
		return errBody
	}
	_, errSave := Call(pluginabi.MethodHostAuthSave, body)
	return errSave
}
