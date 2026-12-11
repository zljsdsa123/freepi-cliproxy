package freepi

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDeviceFlow(t *testing.T) {
	newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/github/device":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read device request: %v", err)
			}
			if strings.TrimSpace(string(body)) != "{}" {
				t.Errorf("device request body = %s, want {}", body)
			}
			writeJSON(t, w, 200, map[string]any{
				"session_id": "s1", "user_code": "ABCD-1234",
				"verification_uri":          "https://github.com/login/device",
				"verification_uri_complete": "https://github.com/login/device?user_code=ABCD-1234",
				"interval":                  5, "expires_in": 900,
			})
		case "/auth/consent":
			writeJSON(t, w, 200, map[string]any{"ok": true})
		case "/auth/token":
			writeJSON(t, w, 200, map[string]any{"token": "jwt-token"})
		default:
			http.NotFound(w, r)
		}
	})
	client := NewClient("")
	device, err := client.StartDevice(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if device.UserCode != "ABCD-1234" || device.VerificationURIComplete == "" {
		t.Fatalf("device session = %+v", device)
	}
	token, pending, err := client.PollToken(context.Background(), device.SessionID)
	if err != nil || pending || token != "jwt-token" {
		t.Fatalf("poll = (%q, %v, %v)", token, pending, err)
	}
}

func TestPollTokenSubmitsConsentWhenAsked(t *testing.T) {
	consented := false
	newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/token":
			if !consented {
				writeJSON(t, w, 403, map[string]any{"code": "consent_required"})
				return
			}
			writeJSON(t, w, 200, map[string]any{"token": "jwt-token"})
		case "/auth/consent":
			consented = true
			writeJSON(t, w, 200, map[string]any{})
		}
	})
	client := NewClient("")
	token, pending, err := client.PollToken(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if !pending || token != "" {
		t.Fatalf("first poll = (%q, %v), want pending", token, pending)
	}
	token, pending, err = client.PollToken(context.Background(), "s1")
	if err != nil || pending || token != "jwt-token" {
		t.Fatalf("second poll = (%q, %v, %v)", token, pending, err)
	}
}

func TestWarmAdsRecordsImpression(t *testing.T) {
	ForgetWarm("acct")
	var impression bool
	newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/ads/next"):
			if r.Header.Get("x-session-id") == "" || r.Header.Get("x-turn-id") == "" {
				t.Errorf("ad request missing session/turn headers")
			}
			writeJSON(t, w, 200, map[string]any{"ad_id": "ad1", "click_token": "ct1"})
		case r.URL.Path == "/ads/impression":
			body, _ := io.ReadAll(r.Body)
			impression = strings.Contains(string(body), `"ad_id":"ad1"`)
			writeJSON(t, w, 200, map[string]any{})
		default:
			http.NotFound(w, r)
		}
	})
	client := NewClient("")
	if !WarmAds(context.Background(), client, "acct", "token", "session", "turn") {
		t.Fatal("warm-up failed")
	}
	if !impression {
		t.Fatal("impression was not posted")
	}
	if NeedWarm("acct") {
		t.Fatal("account should be warm after a successful impression")
	}
}

func TestWarmAdsWithoutAdSlotStillCountsAsWarm(t *testing.T) {
	ForgetWarm("acct2")
	newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	client := NewClient("")
	if !WarmAds(context.Background(), client, "acct2", "token", "session", "turn") {
		t.Fatal("an empty slot still means the ad path is healthy")
	}
	if NeedWarm("acct2") {
		t.Fatal("account should be warm")
	}
}

func TestFireImpURLIsHostAllowlisted(t *testing.T) {
	var reached bool
	newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		reached = true
	})
	client := NewClient("")
	// https is required and the host is not trygravity: nothing is fetched.
	if client.FireImpURL(context.Background(), "http://127.0.0.1/track") {
		t.Fatal("an http impression URL must not be fetched")
	}
	if reached {
		t.Fatal("the fake upstream should not have been called")
	}
}

func TestFetchMeAndCatalog(t *testing.T) {
	newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/me":
			if r.Header.Get("authorization") != "Bearer tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			writeJSON(t, w, 200, map[string]any{"handle": "octocat", "allowance_credits": 4000, "remaining_credits_today": 2500, "refill_at": "2026-12-09T00:00:00Z", "tier": "new"})
		case "/client-version":
			writeJSON(t, w, 200, map[string]any{"latest": "0.6.32", "models": []map[string]any{
				{"id": "particle", "free": true},
				{"id": "deepseek-v4-pro", "access": "premium_only", "usage_x": 18},
			}})
		}
	})
	client := NewClient("")
	me, err := client.FetchMe(context.Background(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	if me.Handle != "octocat" || me.RemainingCreditsToday != 2500 {
		t.Fatalf("me = %+v", me)
	}
	if _, err := client.FetchMe(context.Background(), "bad"); err == nil {
		t.Fatal("expected a 401 to fail the call")
	}
	cat, err := client.FetchCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cat.Latest != "0.6.32" || len(cat.Models) != 2 {
		t.Fatalf("catalog = %+v", cat)
	}
}
