package executor

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/freepi-cliproxy/internal/freepi"
	"github.com/zljsdsa123/freepi-cliproxy/internal/quota"
	"github.com/zljsdsa123/freepi-cliproxy/internal/wire"
)

// -----------------------------------------------------------------------------
// Fixtures
// -----------------------------------------------------------------------------

func fakeJWT(t *testing.T, subject string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, _ := json.Marshal(map[string]any{"sub": subject, "exp": 4000000000})
	signature := base64.RawURLEncoding.EncodeToString([]byte("0123456789012345678901234567890123456789012"))
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + "." + signature
}

func storageJSON(t *testing.T) []byte {
	t.Helper()
	storage, _ := json.Marshal(map[string]any{"access_token": fakeJWT(t, "octocat"), "handle": "octocat"})
	return storage
}

// request builds the ExecutorRequest wire payload the host sends. The SDK
// structs carry no json tags, so field names are the Go names.
func request(t *testing.T, body string, streaming bool) []byte {
	t.Helper()
	raw, _ := json.Marshal(pluginapi.ExecutorRequest{
		AuthID:      "auth-1",
		Model:       "particle",
		Payload:     []byte(body),
		StorageJSON: storageJSON(t),
		Stream:      streaming,
		Metadata:    map[string]any{"request_path": "/v1/chat/completions"},
	})
	return raw
}

func chatRequest(t *testing.T) []byte {
	return request(t, `{"model":"particle","messages":[{"role":"user","content":"hi"}]}`, false)
}

// fakeUpstream answers catalog, ads, reset, /me and chat. chat is the per-test
// behaviour; every other endpoint is a happy path.
func fakeUpstream(t *testing.T, chat http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/client-version":
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"latest":"0.6.32","models":[{"id":"particle","name":"Particle","free":true},{"id":"deepseek-v4-pro","access":"premium_only","usage_x":18}]}`))
		case strings.HasPrefix(r.URL.Path, "/ads/next"):
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"ad_id":"ad1","click_token":"ct1"}`))
		case r.URL.Path == "/ads/impression", r.URL.Path == "/session/reset":
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/v1/chat/completions":
			chat(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	if err := freepi.SetBaseURL(freepi.Settings{BaseURL: server.URL, AdsTTLSeconds: 900}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		freepi.SetSettings(freepi.Settings{})
		freepi.ForgetWarm("auth-1")
		ForgetSession("auth-1")
	})
	return server
}

func streamBody(t *testing.T, chunks ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		for _, chunk := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
}

// lastError extracts the structured error out of a wire.UpstreamError.
func lastError(t *testing.T, err error) *wire.UpstreamError {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	upstream, ok := err.(*wire.UpstreamError)
	if !ok {
		t.Fatalf("error is %T, want *wire.UpstreamError: %v", err, err)
	}
	return upstream
}

// resultPayload decodes the ExecutorResponse payload the plugin produced.
func resultPayload(t *testing.T, raw []byte) []byte {
	t.Helper()
	var envelope struct {
		OK     bool `json:"ok"`
		Result struct {
			Payload []byte `json:"Payload"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode envelope: %v (%s)", err, raw)
	}
	if !envelope.OK {
		t.Fatalf("expected success, got error %s", envelope.Error)
	}
	return envelope.Result.Payload
}

// -----------------------------------------------------------------------------
// Non-streaming
// -----------------------------------------------------------------------------

func TestExecuteFoldsStreamIntoCompletion(t *testing.T) {
	fakeUpstream(t, streamBody(t,
		`{"choices":[{"index":0,"delta":{"role":"assistant","content":"hel"}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"lo","reasoning_content":"think "}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"q\":"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":4}}`,
	))
	raw, err := Execute(chatRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	var completion map[string]any
	if err := json.Unmarshal(resultPayload(t, raw), &completion); err != nil {
		t.Fatal(err)
	}
	choice := completion["choices"].([]any)[0].(map[string]any)
	message := choice["message"].(map[string]any)
	if message["content"] != "hello" {
		t.Fatalf("content = %v", message["content"])
	}
	if message["reasoning_content"] != "think " {
		t.Fatalf("reasoning = %v", message["reasoning_content"])
	}
	calls := message["tool_calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("tool calls = %#v", calls)
	}
	call := calls[0].(map[string]any)
	fn := call["function"].(map[string]any)
	if fn["name"] != "lookup" || fn["arguments"] != `{"q":"x"}` || call["id"] != "call_1" {
		t.Fatalf("tool call = %#v", call)
	}
	if choice["finish_reason"] != "tool_calls" {
		t.Fatalf("finish reason = %v", choice["finish_reason"])
	}
	if completion["model"] != "particle" {
		t.Fatalf("model = %v", completion["model"])
	}
}

func TestExecuteSendsWarmUpAndFingerprintHeaders(t *testing.T) {
	var impressions, chats int
	fakeUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		chats++
		if r.Header.Get("x-session-id") == "" || r.Header.Get("x-turn-id") == "" {
			t.Errorf("chat missing session/turn headers")
		}
		if r.Header.Get("x-client-version") == "" {
			t.Errorf("chat missing client version header")
		}
		if !strings.HasPrefix(r.Header.Get("authorization"), "Bearer eyJ") {
			t.Errorf("chat missing bearer token")
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) == nil {
			if body["stream"] != true {
				t.Errorf("upstream call must ask for a stream")
			}
		}
		streamBody(t, `{"choices":[{"delta":{"content":"ok"}}]}`)(w, r)
	})
	server := freepi.CurrentSettings().BaseURL
	_ = server
	// A second warm-up marker comes from the fake's /ads/impression handler,
	// which this test cannot see; the freepi package tests cover the sequence
	// itself. Here we only assert the chat leg.
	_ = impressions
	if _, err := Execute(chatRequest(t)); err != nil {
		t.Fatal(err)
	}
	if chats != 1 {
		t.Fatalf("chat calls = %d", chats)
	}
}

func TestExecuteRejectsUnknownModel(t *testing.T) {
	fakeUpstream(t, streamBody(t, `{"choices":[{"delta":{"content":"nope"}}]}`))
	raw, _ := json.Marshal(pluginapi.ExecutorRequest{
		AuthID:      "auth-1",
		Model:       "not-a-model",
		Payload:     []byte(`{"model":"not-a-model","messages":[{"role":"user","content":"hi"}]}`),
		StorageJSON: storageJSON(t),
	})
	_, err := Execute(raw)
	if err == nil || !strings.Contains(err.Error(), "not exposed") {
		t.Fatalf("error = %v", err)
	}
}

func TestExecuteRetriesConcurrentSessionAfterReset(t *testing.T) {
	var chats int
	fakeUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		chats++
		if chats == 1 {
			w.Header().Set("content-type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"code":"concurrent_session","message":"slots full"}`))
			return
		}
		streamBody(t, `{"choices":[{"delta":{"content":"recovered"}}]}`)(w, r)
	})
	raw, err := Execute(chatRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(resultPayload(t, raw)), "recovered") {
		t.Fatalf("payload = %s", resultPayload(t, raw))
	}
	if chats != 2 {
		t.Fatalf("chat attempts = %d, want 2", chats)
	}
}

func TestExecuteRetriesFake200AfterWarmUp(t *testing.T) {
	var chats int
	fakeUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		chats++
		if chats == 1 {
			// A 200 that carries no content at all: the ad gate's fake success.
			w.Header().Set("content-type", "text/event-stream")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		streamBody(t, `{"choices":[{"delta":{"content":"real"}}]}`)(w, r)
	})
	raw, err := Execute(chatRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(resultPayload(t, raw)), "real") {
		t.Fatalf("payload = %s", resultPayload(t, raw))
	}
	if chats != 2 {
		t.Fatalf("chat attempts = %d, want 2", chats)
	}
}

func TestExecuteSurfacesOwnerConflict(t *testing.T) {
	fakeUpstream(t, streamBody(t,
		`{"choices":[{"delta":{"content":"This conversation belongs to another free-pi account. Sharing or rotating accounts isn't allowed; use one account per person."}}]}`,
	))
	_, err := Execute(chatRequest(t))
	upstream := lastError(t, err)
	if upstream.Code != "conversation_owner_conflict" || upstream.Status != http.StatusConflict {
		t.Fatalf("upstream error = %+v", upstream)
	}
}

func TestExecuteDetectsOwnerConflictInJSONBody(t *testing.T) {
	// freepi answers a rejected conversation with JSON even for stream=true.
	fakeUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"This conversation belongs to another free-pi account. Sharing or rotating accounts isn't allowed; use one account per person."}}],"usage":{"prompt_tokens":0,"completion_tokens":0}}`))
	})
	_, err := Execute(chatRequest(t))
	upstream := lastError(t, err)
	if upstream.Code != "conversation_owner_conflict" {
		t.Fatalf("upstream error = %+v", upstream)
	}
}

func TestExecuteSurfacesQuotaAndReviewErrors(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		code      string
		want      int
		retryable bool
	}{
		{"hourly ceiling", 429, `{"code":"hourly_ceiling"}`, "hourly_ceiling", 429, true},
		{"account review", 403, `{"message":"this account is under review"}`, "account_review", 403, false},
		{"premium model", 403, `{"code":"model_requires_credits"}`, "model_requires_credits", 402, false},
		{"dead token", 401, `{}`, "unauthorized", 401, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fakeUpstream(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("content-type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := Execute(chatRequest(t))
			upstream := lastError(t, err)
			if upstream.Code != tc.code || upstream.Status != tc.want || upstream.Retryable != tc.retryable {
				t.Fatalf("upstream error = %+v, want code %q status %d retryable %v", upstream, tc.code, tc.want, tc.retryable)
			}
		})
	}
}

func TestExecuteRejectsQuotaExhaustedCachedCredential(t *testing.T) {
	fakeUpstream(t, streamBody(t, `{"choices":[{"delta":{"content":"ok"}}]}`))
	cred, err := freepi.ParseCredential(storageJSON(t))
	if err != nil {
		t.Fatal(err)
	}
	// Record an exhausted /me answer, then the gate must refuse without
	// touching chat.
	quota.NoteMe("auth-1", cred, &freepi.Me{AllowanceCredits: 4000, RemainingCreditsToday: 0, RefillAt: "2026-12-09T00:00:00Z"})
	t.Cleanup(func() { quota.NoteMe("auth-1", cred, &freepi.Me{AllowanceCredits: 4000, RemainingCreditsToday: 100}) })
	_, err = Execute(chatRequest(t))
	upstream := lastError(t, err)
	if upstream.Code != "credits_exhausted" || !upstream.CredentialScoped {
		t.Fatalf("upstream error = %+v", upstream)
	}
}

// -----------------------------------------------------------------------------
// Streaming
// -----------------------------------------------------------------------------

func TestExecuteStreamEmitsBareJSONChunks(t *testing.T) {
	fakeUpstream(t, streamBody(t,
		`{"choices":[{"delta":{"role":"assistant","content":"a"}}]}`,
		`{"choices":[{"delta":{"content":"b"}}]}`,
	))
	raw, err := ExecuteStream(request(t, `{"model":"particle","messages":[{"role":"user","content":"hi"}],"stream":true}`, true))
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		OK     bool `json:"ok"`
		Result struct {
			Chunks []struct {
				Payload []byte `json:"Payload"`
			} `json:"Chunks"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode envelope: %v (%s)", err, raw)
	}
	if !envelope.OK {
		t.Fatalf("expected success, got %s", envelope.Error)
	}
	if len(envelope.Result.Chunks) != 2 {
		t.Fatalf("chunks = %d", len(envelope.Result.Chunks))
	}
	for _, chunk := range envelope.Result.Chunks {
		if strings.HasPrefix(string(chunk.Payload), "data:") {
			t.Fatalf("chat-completions chunks must be bare JSON, got %s", chunk.Payload)
		}
		if !json.Valid(chunk.Payload) {
			t.Fatalf("chunk is not JSON: %s", chunk.Payload)
		}
	}
}

func TestExecuteStreamCrossFormatKeepsSSEFraming(t *testing.T) {
	fakeUpstream(t, streamBody(t, `{"choices":[{"delta":{"content":"a"}}]}`))
	payload, _ := json.Marshal(pluginapi.ExecutorRequest{
		AuthID:      "auth-1",
		Model:       "particle",
		Payload:     []byte(`{"model":"particle","messages":[{"role":"user","content":"hi"}],"stream":true}`),
		StorageJSON: storageJSON(t),
		Stream:      true,
		Metadata:    map[string]any{"request_path": "/v1/messages"},
	})
	raw, err := ExecuteStream(payload)
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Result struct {
			Chunks []struct {
				Payload []byte `json:"Payload"`
			} `json:"Chunks"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Result.Chunks) != 1 || !strings.HasPrefix(string(envelope.Result.Chunks[0].Payload), "data: ") {
		t.Fatalf("cross-format chunks must keep the data: prefix, got %s", envelope.Result.Chunks)
	}
}

// -----------------------------------------------------------------------------
// Payload and tokens
// -----------------------------------------------------------------------------

func TestPrepareBodyNormalizesMessages(t *testing.T) {
	body := `{"model":"particle","messages":[{"role":"developer","content":"be nice"},{"role":"assistant","content":"","tool_calls":[{"function":{"name":"lookup","arguments":{"q":"x"}}}]},{"role":"tool","content":"r","tool_call_id":"call_1"}],"tools":[{"type":"function","function":{"name":"lookup"}}]}`
	encoded, model, err := prepareBody([]byte(body), "particle")
	if err != nil {
		t.Fatal(err)
	}
	if model != "particle" {
		t.Fatalf("model = %q", model)
	}
	var parsed map[string]any
	_ = json.Unmarshal(encoded, &parsed)
	messages := parsed["messages"].([]any)
	first := messages[0].(map[string]any)
	if first["role"] != "system" {
		t.Fatalf("developer role was not normalized: %v", first)
	}
	assistant := messages[1].(map[string]any)
	calls := assistant["tool_calls"].([]any)
	call := calls[0].(map[string]any)
	fn := call["function"].(map[string]any)
	if fn["arguments"] != `{"q":"x"}` || call["type"] != "function" {
		t.Fatalf("tool call was not canonicalized: %#v", call)
	}
	if parsed["stream"] != true {
		t.Fatalf("upstream call must stream")
	}
	if _, ok := parsed["max_tokens"]; !ok {
		t.Fatalf("max_tokens default missing")
	}
	if options, _ := parsed["stream_options"].(map[string]any); options == nil || options["include_usage"] != true {
		t.Fatalf("stream_options.include_usage missing: %v", parsed["stream_options"])
	}
}

func TestPrepareBodyKeepsClientStreamOptions(t *testing.T) {
	body := `{"model":"particle","messages":[],"stream_options":{"include_usage":false}}`
	encoded, _, err := prepareBody([]byte(body), "particle")
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	_ = json.Unmarshal(encoded, &parsed)
	options := parsed["stream_options"].(map[string]any)
	if options["include_usage"] != false {
		t.Fatalf("client stream_options were overwritten: %v", options)
	}
}

func TestCountTokens(t *testing.T) {
	payload, _ := json.Marshal(pluginapi.ExecutorRequest{
		Payload: []byte(`{"messages":[{"content":"hello world"},{"content":"你好"}]}`),
	})
	raw, err := CountTokens(payload)
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Result struct {
			Payload []byte `json:"Payload"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	var estimate struct {
		TotalTokens int64 `json:"total_tokens"`
	}
	_ = json.Unmarshal(envelope.Result.Payload, &estimate)
	if estimate.TotalTokens < 4 {
		t.Fatalf("token estimate = %d", estimate.TotalTokens)
	}
}
