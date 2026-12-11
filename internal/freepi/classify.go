package freepi

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/zljsdsa123/freepi-cliproxy/internal/wire"
)

// Error classification for api.freepi.ai.
//
// The free tier reports its gates as OpenAI-shaped error bodies with a
// machine-readable "code":
//
//	ads_required       403  ad impression missing (also shows up as a fake 200)
//	concurrent         429  one request at a time per account
//	concurrent_session 409/429  all four CLI session slots are held
//	hourly_ceiling     429  hourly cap; only another account clears it
//	daily_cap/global_cap/rolling_cap 429
//	credits_exhausted  402/429
//	unauthorized       401  token dead
//	account_review     403  "this account is under review"
//
// The rules are ordered so a 403 with a specific code is never mistaken for the
// generic ads gate.

const (
	cooldownAds        = 2 * time.Second
	cooldownConcurrent = 1500 * time.Millisecond
	cooldownSession    = 2 * time.Second
	cooldownHourly     = 5 * time.Minute
	cooldownDaily      = time.Hour
	cooldownCredits    = 6 * time.Hour
	cooldownServer     = 8 * time.Second
)

// Classified describes what to do with one upstream failure.
type Classified struct {
	Status          int
	Code            string
	Reason          string
	Retryable       bool
	Cooldown        time.Duration
	Disable         bool
	Warm            bool // re-run the ad warm-up before retrying
	CredentialScope bool
}

// Classify maps an upstream HTTP status and body onto the host error model.
func Classify(status int, body string) Classified {
	code := extractCode(body)
	lower := strings.ToLower(body)

	// Account review is an account-level state and must be checked before the
	// generic 403 ads gate.
	if code == "account_review" || code == "account_under_review" || strings.Contains(lower, "account is under review") {
		return Classified{Status: http.StatusForbidden, Code: "account_review", Reason: "account is under review", Cooldown: 24 * time.Hour, Disable: true}
	}
	if status == http.StatusUnauthorized || code == "unauthorized" || code == "invalid_token" {
		return Classified{Status: http.StatusUnauthorized, Code: firstNonEmpty(code, "unauthorized"), Reason: "token invalid; sign in again", Disable: true}
	}
	if code == "credits_exhausted" || code == "guest_allowance" {
		return Classified{Status: http.StatusTooManyRequests, Code: code, Reason: "credits exhausted", Cooldown: cooldownCredits, CredentialScope: true}
	}
	if code == "model_requires_credits" || (status == http.StatusPaymentRequired && code == "") {
		return Classified{Status: http.StatusPaymentRequired, Code: firstNonEmpty(code, "model_requires_credits"), Reason: "model needs premium credits"}
	}
	if code == "model_not_found" || code == "invalid_model" || code == "unknown_model" {
		return Classified{Status: http.StatusBadRequest, Code: firstNonEmpty(code, "model_not_found"), Reason: "upstream does not know this model"}
	}
	if code == "context_length_exceeded" || code == "context_too_long" || status == http.StatusRequestEntityTooLarge {
		return Classified{Status: http.StatusBadRequest, Code: firstNonEmpty(code, "context_too_long"), Reason: "context exceeds the model limit"}
	}
	if code == "ads_required" || code == "ads_paused" || (status == http.StatusForbidden && code == "") {
		return Classified{Status: http.StatusForbidden, Code: "ads_required", Reason: "ad impression missing", Cooldown: cooldownAds, Retryable: true, Warm: true}
	}
	if code == "concurrent_session" {
		return Classified{Status: http.StatusTooManyRequests, Code: code, Reason: "CLI session slots held", Cooldown: cooldownSession, Retryable: true}
	}
	if code == "concurrent" {
		return Classified{Status: http.StatusTooManyRequests, Code: code, Reason: "account is busy", Cooldown: cooldownConcurrent, Retryable: true}
	}
	if code == "hourly_ceiling" || code == "queue_wait" {
		return Classified{Status: http.StatusTooManyRequests, Code: code, Reason: "hourly ceiling", Cooldown: cooldownHourly, Retryable: true, CredentialScope: true}
	}
	if code == "daily_cap" || code == "global_cap" || code == "rolling_cap" {
		return Classified{Status: http.StatusTooManyRequests, Code: code, Reason: "quota cap", Cooldown: cooldownDaily, Retryable: true, CredentialScope: true}
	}
	if code == "consent_required" {
		return Classified{Status: http.StatusForbidden, Code: code, Reason: "consent required", Retryable: true}
	}
	if status == http.StatusTooManyRequests {
		return Classified{Status: http.StatusTooManyRequests, Code: firstNonEmpty(code, "rate_limited"), Reason: "upstream rate limit", Cooldown: cooldownHourly, Retryable: true}
	}
	if status >= 500 {
		return Classified{Status: status, Code: firstNonEmpty(code, "upstream_error"), Reason: "upstream server error", Cooldown: cooldownServer, Retryable: true}
	}
	if status >= 400 {
		// Remaining 4xx are request-shaped: retrying on another account is pointless.
		return Classified{Status: status, Code: firstNonEmpty(code, "invalid_request"), Reason: truncate(body, 300)}
	}
	return Classified{Status: http.StatusBadGateway, Code: "upstream_error", Reason: "unexpected upstream answer"}
}

// ToUpstreamError renders a classification for the plugin envelope.
func (c Classified) ToUpstreamError() *wire.UpstreamError {
	err := wire.NewUpstreamError(c.Status, c.Code, "freepi: "+c.Reason)
	if c.Retryable {
		err = err.WithRetryable(true).WithRetryAfter(int(c.Cooldown.Seconds()))
	}
	if c.CredentialScope {
		err = err.WithCredentialScoped(true)
	}
	return err
}

// extractCode pulls the machine-readable code out of an upstream body. It
// accepts {"code":"ads_required", ...}, {"error":{"code":…}}, and nested
// string bodies such as {"code":"403","message":"{\"code\":\"112\"}"}.
func extractCode(body string) string {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return ""
	}
	var top struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if json.Unmarshal([]byte(trimmed), &top) != nil {
		return ""
	}
	if code := normalizeCode(top.Code); code != "" && !isEnvelopeCode(code) {
		return code
	}
	if len(top.Error) > 0 && string(top.Error) != "null" {
		if nested := extractCode(string(top.Error)); nested != "" {
			return nested
		}
	}
	if nested := extractCode(top.Message); nested != "" {
		return nested
	}
	if code := normalizeCode(top.Code); code != "" {
		return code
	}
	return ""
}

// isEnvelopeCode reports codes that describe the HTTP envelope rather than a
// business gate, so a nested business code wins over them.
func isEnvelopeCode(code string) bool {
	switch strings.ToLower(code) {
	case "http", "internal", "internal_server_error", "bad_request", "forbidden", "not_found",
		"200", "400", "401", "403", "404", "429", "500", "502", "503":
		return true
	}
	return false
}

func normalizeCode(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var asString string
	if json.Unmarshal(raw, &asString) == nil {
		return strings.TrimSpace(asString)
	}
	var asNumber json.Number
	if json.Unmarshal(raw, &asNumber) == nil {
		return asNumber.String()
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
