package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/freepi-cliproxy/internal/freepi"
	"github.com/zljsdsa123/freepi-cliproxy/internal/hostrpc"
	"github.com/zljsdsa123/freepi-cliproxy/internal/quota"
	"github.com/zljsdsa123/freepi-cliproxy/internal/wire"
)

// maxAttempts bounds the account-level fixes one request may try: ad re-warm,
// concurrent_session reset, and blocking "concurrent" waits.
const maxAttempts = 5

// ownerConflictHoldChunks is how many leading chunks may be buffered while the
// stream could still turn out to be the conversation-ownership placeholder.
const ownerConflictHoldChunks = 8

type streamResponse struct {
	Headers http.Header                     `json:"headers,omitempty"`
	Chunks  []pluginapi.ExecutorStreamChunk `json:"chunks,omitempty"`
}

func Execute(raw []byte) ([]byte, error)       { return run(raw, false) }
func ExecuteStream(raw []byte) ([]byte, error) { return run(raw, true) }

// run implements both executor methods. The upstream is always called in
// streaming mode (the ad gate and the free tier behave more consistently on the
// SSE path), so a non-streaming client gets the folded completion.
func run(raw []byte, streaming bool) ([]byte, error) {
	var req pluginapi.ExecutorRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	cred, err := freepi.ParseCredential(req.StorageJSON)
	if err != nil {
		return nil, err
	}
	input := req.Payload
	if len(input) == 0 {
		input = req.OriginalRequest
	}
	body, model, err := prepareBody(input, req.Model)
	if err != nil {
		return nil, err
	}

	proxy := freepi.EffectiveProxy(req.AuthMetadata, cred)
	if errGate := quota.Gate(cred, req.AuthID, proxy); errGate != nil {
		return nil, errGate
	}
	client := freepi.NewClient(proxy)
	key := keyFor(&req, cred)

	streamID := ""
	if streaming {
		var ext struct {
			StreamID string `json:"stream_id"`
		}
		_ = json.Unmarshal(raw, &ext)
		streamID = ext.StreamID
	}
	needsSSEFrame := clientNeedsSSEFrame(req.Metadata)

	ctx := context.Background()
	s := freepi.CurrentSettings()
	sessionID := SessionFor(key, cred.SessionID)
	deadline := time.Now().Add(time.Duration(s.AccountWaitSecs) * time.Second)
	resets := 0

	for attempt := 0; attempt < maxAttempts; attempt++ {
		turnID := NewTurnID()
		if freepi.NeedWarm(key) {
			freepi.WarmAds(ctx, client, key, cred.AccessToken, sessionID, turnID)
		}
		resp, errOpen := client.PostChat(ctx, cred.AccessToken, sessionID, turnID, body)
		if errOpen != nil {
			return nil, fmt.Errorf("freepi chat: %w", errOpen)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
			cls := freepi.Classify(resp.StatusCode, string(rawBody))
			switch {
			case cls.Disable || cls.Status == http.StatusUnauthorized:
				return nil, cls.ToUpstreamError()
			case cls.Warm:
				freepi.ForgetWarm(key)
				continue
			case cls.Code == "concurrent_session" && resets < s.SessionRetries:
				resets++
				_ = client.ResetSession(ctx, cred.AccessToken)
				sessionID = RotateSession(key)
				freepi.ForgetWarm(key)
				if errWait := sleepUntil(deadline, cls.Cooldown); errWait != nil {
					return nil, cls.ToUpstreamError()
				}
				continue
			case cls.Code == "concurrent" && time.Now().Add(cls.Cooldown).Before(deadline):
				if errWait := sleepUntil(deadline, cls.Cooldown); errWait != nil {
					return nil, cls.ToUpstreamError()
				}
				continue
			default:
				return nil, cls.ToUpstreamError()
			}
		}

		// The host runs an async pump when it handed us a stream id and the
		// client asked for streaming; otherwise we drain the stream here.
		if streaming && streamID != "" {
			go pumpStream(streamID, resp, model, needsSSEFrame)
			return wire.OKEnvelope(streamResponse{Headers: sseHeaders()})
		}
		// Streaming to a host that passed no stream id, or a non-streaming
		// client: drain here and answer in one response.

		// freepi answers a rejected conversation with a plain JSON body even
		// when the request asked for a stream. Read it as JSON so the
		// ownership placeholder and the fake 200 are still recognised.
		//
		// The async (stream-id) path cannot inspect the body without stealing
		// bytes from the pump, so a JSON-typed answer there is forwarded as a
		// single chunk and ends the stream; the host then folds or rejects it.
		if streaming && streamID != "" {
			if ctype := resp.Header.Get("content-type"); ctype != "" && !strings.Contains(ctype, "text/event-stream") {
				go pumpSingleResponse(streamID, resp, model, needsSSEFrame)
				return wire.OKEnvelope(streamResponse{Headers: sseHeaders()})
			}
		}
		if !strings.Contains(resp.Header.Get("content-type"), "text/event-stream") {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
			_ = resp.Body.Close()
			if freepi.OwnerConflictIn(body) {
				freepi.ForgetWarm(key)
				return nil, ownerConflictUpstreamError()
			}
			if freepi.LooksFake200(body) {
				freepi.ForgetWarm(key)
				continue
			}
			if !json.Valid(body) {
				return nil, wire.NewUpstreamError(http.StatusBadGateway, "invalid_response",
					"freepi: upstream returned a non-JSON body")
			}
			if streaming {
				return wire.OKEnvelope(streamResponse{Headers: sseHeaders(),
					Chunks: []pluginapi.ExecutorStreamChunk{{Payload: rewriteModel(body, model)}}})
			}
			return wire.OKEnvelope(pluginapi.ExecutorResponse{Payload: rewriteModel(body, model)})
		}

		sawContent, chunks, folded, errDrain := drain(resp, model, needsSSEFrame)
		if errDrain != nil {
			var conflict *ownerConflictError
			if asOwnerConflict(errDrain, &conflict) {
				freepi.ForgetWarm(key)
				return nil, ownerConflictUpstreamError()
			}
			var business *streamError
			if asStreamError(errDrain, &business) {
				cls := freepi.Classify(http.StatusOK, businessJSON(business))
				if cls.Warm {
					freepi.ForgetWarm(key)
					continue
				}
				return nil, cls.ToUpstreamError()
			}
			return nil, wire.NewUpstreamError(http.StatusBadGateway, "stream_error", "freepi: "+errDrain.Error())
		}
		if !sawContent {
			// The ad gate's fake success: 200 with nothing in it.
			freepi.ForgetWarm(key)
			continue
		}
		if streaming {
			return wire.OKEnvelope(streamResponse{Headers: sseHeaders(), Chunks: chunks})
		}
		return wire.OKEnvelope(pluginapi.ExecutorResponse{Payload: folded.completion(model)})
	}
	return nil, wire.NewUpstreamError(http.StatusTooManyRequests, "retry_exhausted",
		"freepi: the account kept refusing the request")
}

// ownerConflictError marks the conversation-ownership placeholder.
type ownerConflictError struct{}

func (e *ownerConflictError) Error() string {
	return "freepi: this conversation belongs to another account"
}

func ownerConflictUpstreamError() *wire.UpstreamError {
	return wire.NewUpstreamError(http.StatusConflict, "conversation_owner_conflict",
		"freepi: the upstream says this conversation belongs to another account; start a new conversation")
}

// drain reads the whole stream, folding it and detecting the ownership
// placeholder as content arrives.
func drain(resp *http.Response, model string, needsSSEFrame bool) (bool, []pluginapi.ExecutorStreamChunk, *bytesAccumulator, error) {
	defer resp.Body.Close()
	var folded bytesAccumulator
	var chunks []pluginapi.ExecutorStreamChunk
	var seen strings.Builder
	sawContent, err := scanChunks(resp.Body, func(chunk []byte) error {
		if seen.Len() < 512 {
			if text := deltaText(chunk); text != "" {
				seen.WriteString(text)
				if freepi.IsOwnerConflictText(seen.String()) {
					return &ownerConflictError{}
				}
			}
		}
		folded.absorb(chunk)
		chunks = append(chunks, pluginapi.ExecutorStreamChunk{Payload: frameChunk(rewriteModel(chunk, model), needsSSEFrame)})
		return nil
	})
	return sawContent, chunks, &folded, err
}

// pumpStream forwards an async stream to the host.
//
// The first content-bearing chunks are held back briefly so the ownership
// placeholder and an empty ad-gated stream are recognised before anything is
// committed downstream: once a chunk is emitted the host cannot change the
// status code any more.
func pumpStream(streamID string, resp *http.Response, model string, needsSSEFrame bool) {
	defer resp.Body.Close()
	var seen strings.Builder
	committed := false
	var held [][]byte
	sawContent, err := scanChunks(resp.Body, func(chunk []byte) error {
		if committed {
			return hostrpc.StreamEmit(streamID, frameChunk(rewriteModel(chunk, model), needsSSEFrame))
		}
		held = append(held, chunk)
		if seen.Len() < 512 {
			if text := deltaText(chunk); text != "" {
				seen.WriteString(text)
				if freepi.IsOwnerConflictText(seen.String()) {
					return &ownerConflictError{}
				}
			}
		}
		if !chunkHasContent(chunk) {
			return nil
		}
		// Still a possible prefix of the ownership placeholder: keep holding,
		// bounded so a legitimate answer that merely starts with "This..." is
		// released after the window.
		if len(held) < ownerConflictHoldChunks && freepi.MayBeOwnerConflict(seen.String()) {
			return nil
		}
		committed = true
		for _, pending := range held {
			if errEmit := hostrpc.StreamEmit(streamID, frameChunk(rewriteModel(pending, model), needsSSEFrame)); errEmit != nil {
				return errEmit
			}
		}
		held = nil
		return nil
	})
	if err != nil {
		hostrpc.StreamEmitErrorDetail(streamID, streamFailureFrom(err))
		hostrpc.StreamClose(streamID)
		return
	}
	if !sawContent {
		hostrpc.StreamEmitErrorDetail(streamID, wire.NewUpstreamError(http.StatusBadGateway, "ads_required",
			"freepi: the upstream returned an empty stream (ad impression likely rejected)"))
		hostrpc.StreamClose(streamID)
		return
	}
	hostrpc.StreamClose(streamID)
}

// pumpSingleResponse handles a non-SSE answer on the async path: the ownership
// placeholder and the fake 200 collapse into one chunk or one stream error.
func pumpSingleResponse(streamID string, resp *http.Response, model string, needsSSEFrame bool) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		hostrpc.StreamEmitErrorDetail(streamID, wire.NewUpstreamError(http.StatusBadGateway, "stream_error", "freepi: "+err.Error()))
		hostrpc.StreamClose(streamID)
		return
	}
	if freepi.OwnerConflictIn(body) {
		hostrpc.StreamEmitErrorDetail(streamID, ownerConflictUpstreamError())
		hostrpc.StreamClose(streamID)
		return
	}
	if freepi.LooksFake200(body) {
		hostrpc.StreamEmitErrorDetail(streamID, wire.NewUpstreamError(http.StatusBadGateway, "ads_required",
			"freepi: the upstream returned an empty completion (ad impression likely rejected)"))
		hostrpc.StreamClose(streamID)
		return
	}
	if !json.Valid(body) {
		hostrpc.StreamEmitErrorDetail(streamID, wire.NewUpstreamError(http.StatusBadGateway, "invalid_response",
			"freepi: upstream returned a non-JSON body"))
		hostrpc.StreamClose(streamID)
		return
	}
	_ = hostrpc.StreamEmit(streamID, frameChunk(rewriteModel(body, model), needsSSEFrame))
	hostrpc.StreamClose(streamID)
}

// streamFailureFrom maps a mid-stream error onto the host error envelope.
func streamFailureFrom(err error) *wire.UpstreamError {
	var conflict *ownerConflictError
	if asOwnerConflict(err, &conflict) {
		return ownerConflictUpstreamError()
	}
	var business *streamError
	if asStreamError(err, &business) {
		return freepi.Classify(http.StatusOK, businessJSON(business)).ToUpstreamError()
	}
	return wire.NewUpstreamError(http.StatusBadGateway, "stream_error", "freepi: "+err.Error())
}

// sseHeaders is the header set every streaming reply carries.
func sseHeaders() http.Header {
	return http.Header{"Content-Type": []string{"text/event-stream"}}
}

func clientNeedsSSEFrame(metadata map[string]any) bool {
	if metadata == nil {
		return true
	}
	path, _ := metadata["request_path"].(string)
	switch strings.ToLower(strings.TrimSpace(path)) {
	case "/v1/chat/completions", "/v1/completions":
		return false
	}
	return true
}

func keyFor(req *pluginapi.ExecutorRequest, cred *freepi.Credential) string {
	if req != nil && strings.TrimSpace(req.AuthID) != "" {
		return req.AuthID
	}
	if cred != nil && strings.TrimSpace(cred.Handle) != "" {
		return "handle:" + cred.Handle
	}
	return "anon"
}

func sleepUntil(deadline time.Time, wait time.Duration) error {
	if wait <= 0 {
		wait = 500 * time.Millisecond
	}
	if time.Now().Add(wait).After(deadline) {
		return fmt.Errorf("wait budget exhausted")
	}
	time.Sleep(wait)
	return nil
}
