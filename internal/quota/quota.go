// Package quota surfaces the freepi account allowance to the management panel
// and implements the request gate the host consults before dispatch.
package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/freepi-cliproxy/internal/freepi"
	"github.com/zljsdsa123/freepi-cliproxy/internal/wire"
)

const (
	exhaustedCooldown = 30 * time.Minute
	quotaTTL          = 5 * time.Minute
)

type cached struct {
	me *freepi.Me
	at time.Time
}

var (
	mu    sync.Mutex
	cache = map[string]cached{}
)

// key prefers the host auth id, falling back to the handle.
func key(authID string, c *freepi.Credential) string {
	if strings.TrimSpace(authID) != "" {
		return authID
	}
	if c != nil && c.Handle != "" {
		return "handle:" + c.Handle
	}
	return ""
}

func cachedMe(k string) (*freepi.Me, bool) {
	if k == "" {
		return nil, false
	}
	mu.Lock()
	defer mu.Unlock()
	entry, ok := cache[k]
	if !ok || time.Since(entry.at) > quotaTTL {
		return nil, false
	}
	return entry.me, true
}

func storeMe(k string, me *freepi.Me) {
	if k == "" || me == nil {
		return
	}
	mu.Lock()
	cache[k] = cached{me: me, at: time.Now()}
	mu.Unlock()
}

// Gate rejects a request when the cached allowance is already exhausted. Probe
// failures fail open: an unreachable billing endpoint must not stop traffic.
func Gate(c *freepi.Credential, authID, proxy string) error {
	if c == nil {
		return nil
	}
	k := key(authID, c)
	me, ok := cachedMe(k)
	if !ok {
		return nil
	}
	if me.AllowanceCredits > 0 && me.RemainingCreditsToday <= 0 {
		return wire.NewUpstreamError(http.StatusTooManyRequests, "credits_exhausted",
			"freepi: daily credits exhausted; refills at "+me.RefillAt).
			WithRetryable(true).
			WithRetryAfter(int(exhaustedCooldown.Seconds())).
			WithCredentialScoped(true)
	}
	return nil
}

// NoteMe records a fresh /me answer so the next gate check sees it.
func NoteMe(authID string, c *freepi.Credential, me *freepi.Me) {
	storeMe(key(authID, c), me)
}

// DescribeQuota reports the provider key handled by this quota provider.
func DescribeQuota([]byte) ([]byte, error) {
	return wire.OKEnvelope(pluginapi.QuotaDescribeResponse{
		SupportedProviders: []string{freepi.ProviderName},
		DisplayName:        "FreePI",
		SupportsReset:      false,
	})
}

// FetchQuota always probes upstream so the panel shows the live allowance.
func FetchQuota(raw []byte) ([]byte, error) {
	var req pluginapi.QuotaFetchRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, fmt.Errorf("quota fetch: %w", err)
	}
	cred, err := freepi.ParseCredential(req.StorageJSON)
	if err != nil {
		return nil, fmt.Errorf("quota fetch: %w", err)
	}
	proxy := freepi.EffectiveProxy(req.Metadata, cred)
	client := freepi.NewClient(proxy)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	me, errMe := client.FetchMe(ctx, cred.AccessToken)
	if errMe != nil {
		return nil, errMe
	}
	NoteMe(req.AuthID, cred, me)
	return wire.OKEnvelope(quotaResponse(me))
}

// ResetQuota answers quota.reset. freepi exposes no reset API.
func ResetQuota([]byte) ([]byte, error) {
	return wire.OKEnvelope(pluginapi.QuotaResetResponse{
		Success: false,
		Message: "FreePI 不支持重置额度（额度按 UTC 零点自动刷新）",
	})
}

func quotaResponse(me *freepi.Me) pluginapi.QuotaFetchResponse {
	summary := []pluginapi.QuotaMetric{
		{Key: "remaining_credits", Label: "今日剩余额度", Value: me.RemainingCreditsToday, Unit: "credits", Format: "number"},
		{Key: "daily_allowance", Label: "每日额度", Value: me.AllowanceCredits, Unit: "credits", Format: "number"},
	}
	if me.CapUSDToday > 0 {
		summary = append(summary, pluginapi.QuotaMetric{Key: "daily_cap_usd", Label: "每日上限", Value: me.CapUSDToday, Unit: "USD", Format: "currency", Currency: "USD"})
	}
	response := pluginapi.QuotaFetchResponse{Summary: summary}
	if me.Tier != "" {
		response.Subscription = &pluginapi.QuotaSubscription{Plan: "FreePI", TierName: me.Tier}
	}
	if me.AllowanceCredits > 0 {
		response.Groups = []pluginapi.QuotaGroup{{
			DisplayName: "每日额度",
			Buckets: []pluginapi.QuotaBucket{{
				Window:            "daily",
				RemainingFraction: clamp(me.RemainingCreditsToday / me.AllowanceCredits),
				ResetTime:         me.RefillAt,
				Description:       "剩余 / 每日额度（UTC 零点刷新）",
			}},
		}}
	}
	return response
}

func clamp(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	default:
		return v
	}
}
