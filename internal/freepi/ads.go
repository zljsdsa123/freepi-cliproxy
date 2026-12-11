package freepi

import (
	"context"
	"sync"
	"time"
)

// Ads warm-up.
//
// free-pi gates the free tier behind an ad impression per CLI session. The
// plugin fires the same three-step sequence the CLI does — GET /ads/next,
// optionally the gravity impression pixel, POST /ads/impression — and keeps a
// per-credential timestamp so a chat burst does not re-run it for every turn.
//
// A failed warm-up is not fatal: the chat path re-warms when the upstream
// answers 403 ads_required (or the fake-200 equivalent).

type adsState struct {
	at         time.Time
	sessionID  string
	lastTurnID string
}

var (
	adsMu    sync.Mutex
	adsCache = map[string]adsState{}
)

// NeedWarm reports whether the account's impression is older than its TTL.
func NeedWarm(key string) bool {
	s := CurrentSettings()
	ttl := time.Duration(s.AdsTTLSeconds) * time.Second
	adsMu.Lock()
	defer adsMu.Unlock()
	st, ok := adsCache[key]
	if !ok {
		return true
	}
	return time.Since(st.at) >= ttl
}

// MarkWarm records a successful impression for the account.
func MarkWarm(key, sessionID, turnID string) {
	adsMu.Lock()
	adsCache[key] = adsState{at: time.Now(), sessionID: sessionID, lastTurnID: turnID}
	adsMu.Unlock()
}

// ForgetWarm drops the cached impression (after a forced re-warm or a reset).
func ForgetWarm(key string) {
	adsMu.Lock()
	delete(adsCache, key)
	adsMu.Unlock()
}

// WarmAds fires one impression pair. It returns true when an impression was
// recorded (or when the upstream reported an empty ad slot, which still means
// the ad path is healthy).
func WarmAds(ctx context.Context, c *Client, key, token, sessionID, turnID string) bool {
	s := CurrentSettings()
	if s.AdsWarmup != nil && !*s.AdsWarmup {
		return true
	}
	ad, err := c.AdsNext(ctx, token, sessionID, turnID)
	if err != nil {
		return false
	}
	if ad == nil {
		MarkWarm(key, sessionID, turnID)
		return true
	}
	fired := c.FireImpURL(ctx, ad.ImpURL)
	if err := c.PostImpression(ctx, token, sessionID, ad, fired); err != nil {
		return false
	}
	MarkWarm(key, sessionID, turnID)
	return true
}
