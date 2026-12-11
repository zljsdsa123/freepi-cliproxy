package freepi

import (
	"net/http"
	"testing"
)

func TestClassifyGates(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		body        string
		wantCode    string
		wantStatus  int
		wantWarm    bool
		wantScope   bool
		wantDisable bool
	}{
		{"ads gate", 403, `{"code":"ads_required","message":"serve an ad first"}`, "ads_required", 403, true, false, false},
		{"bare 403 is the ads gate", 403, `{"message":"nope"}`, "ads_required", 403, true, false, false},
		{"one request at a time", 429, `{"code":"concurrent"}`, "concurrent", 429, false, false, false},
		{"session slots", 409, `{"code":"concurrent_session"}`, "concurrent_session", 429, false, false, false},
		{"hourly ceiling", 429, `{"code":"hourly_ceiling"}`, "hourly_ceiling", 429, false, true, false},
		{"daily cap", 429, `{"code":"daily_cap"}`, "daily_cap", 429, false, true, false},
		{"credits", 402, `{"code":"credits_exhausted"}`, "credits_exhausted", 429, false, true, false},
		{"dead token", 401, `{}`, "unauthorized", 401, false, false, true},
		{"premium model", 403, `{"code":"model_requires_credits"}`, "model_requires_credits", 402, false, false, false},
		{"context", 400, `{"code":"context_length_exceeded"}`, "context_length_exceeded", 400, false, false, false},
		{"unknown model", 400, `{"code":"model_not_found"}`, "model_not_found", 400, false, false, false},
		{"server", 503, `{"code":"boom"}`, "boom", 503, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Classify(tc.status, tc.body)
			if got.Code != tc.wantCode {
				t.Fatalf("code = %q, want %q", got.Code, tc.wantCode)
			}
			if got.Status != tc.wantStatus {
				t.Fatalf("status = %d, want %d", got.Status, tc.wantStatus)
			}
			if got.Warm != tc.wantWarm {
				t.Fatalf("warm = %v, want %v", got.Warm, tc.wantWarm)
			}
			if got.CredentialScope != tc.wantScope {
				t.Fatalf("credential scoped = %v, want %v", got.CredentialScope, tc.wantScope)
			}
			if got.Disable != tc.wantDisable {
				t.Fatalf("disable = %v, want %v", got.Disable, tc.wantDisable)
			}
		})
	}
}

func TestAccountReviewBeatsBareAdsGate(t *testing.T) {
	got := Classify(http.StatusForbidden, `{"message":"this account is under review; contact support"}`)
	if got.Code != "account_review" || !got.Disable {
		t.Fatalf("classified as %+v, want a disabled account_review", got)
	}
}

func TestExtractCodeFindsNestedBusinessCode(t *testing.T) {
	body := `{"code":"403","message":"{\"code\":\"concurrent_session\",\"message\":\"slots full\"}"}`
	if got := extractCode(body); got != "concurrent_session" {
		t.Fatalf("extractCode = %q", got)
	}
}

func TestUpstreamErrorCarriesRoutingHints(t *testing.T) {
	err := Classify(429, `{"code":"hourly_ceiling"}`).ToUpstreamError()
	if err.Status != 429 || !err.Retryable || !err.CredentialScoped || err.RetryAfterSeconds <= 0 {
		t.Fatalf("upstream error = %+v", err)
	}
}
