// Package models owns the freepi model catalog: the static fallback, the live
// /client-version read, and the free-tier visibility policy.
package models

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/freepi-cliproxy/internal/freepi"
)

const (
	liveTTL       = 10 * time.Minute
	contextLength = 128000
	maxCompletion = 16384
)

// Entry is one model the plugin publishes.
type Entry struct {
	ID     string
	Name   string
	Free   bool
	UsageX float64
}

// staticEntries mirrors the free tier served on 2026-12-03 and is used when
// /client-version is unreachable.
var staticEntries = []Entry{
	{"particle", "Particle", true, 1},
	{"glm-5.3-flash", "GLM 5.3 Flash", true, 1.5},
	{"deepseek-v4.1-flash", "DeepSeek V4.1 Flash", true, 3},
}

// allowedIDs is the whitelist of models this build exposes, applied on top of
// the live catalog and the model_policy filter.
var allowedIDs = map[string]struct{}{
	"particle":            {},
	"glm-5.3-flash":       {},
	"deepseek-v4.1-flash": {},
}

const fetchTimeout = 8 * time.Second

var (
	mu         sync.Mutex
	cached     []Entry
	cachedAt   time.Time
	haveLive   bool
	refreshing bool
)

// List returns the models visible under the current policy. A cache hit is
// returned immediately; a stale cache is returned while a background refresh
// runs; only a cold cache blocks, and then no longer than fetchTimeout.
func List(ctx context.Context) []Entry {
	mu.Lock()
	if !cachedAt.IsZero() && time.Since(cachedAt) < liveTTL {
		out := cached
		mu.Unlock()
		return out
	}
	if len(cached) > 0 {
		stale := cached
		if !refreshing {
			refreshing = true
			go refresh(context.Background())
		}
		mu.Unlock()
		return stale
	}
	mu.Unlock()

	// Cold cache: one bounded synchronous fetch so the first caller gets the
	// live catalog instead of the static fallback when the network is healthy.
	fetchCtx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	entries, live := fetch(fetchCtx)
	mu.Lock()
	defer mu.Unlock()
	if live {
		cached = entries
		haveLive = true
	} else {
		cached = filterStatic(staticEntries)
	}
	cachedAt = time.Now()
	return cached
}

// refresh updates the cache in the background and releases the guard.
func refresh(ctx context.Context) {
	fetchCtx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	entries, live := fetch(fetchCtx)
	mu.Lock()
	defer mu.Unlock()
	if live {
		cached = entries
		haveLive = true
		cachedAt = time.Now()
	}
	refreshing = false
}

// fetch reads /client-version and reports whether the live list was obtained.
func fetch(ctx context.Context) ([]Entry, bool) {
	client := freepi.NewClient(freepi.EffectiveProxy(nil, nil))
	live, err := client.FetchCatalog(ctx)
	if err != nil || len(live.Models) == 0 {
		return nil, false
	}
	return filterLive(live.Models), true
}

// Allowed reports whether a requested model may be served. Unknown ids are
// rejected unless allow_unknown_models is set, because the upstream silently
// falls back to particle, which would make the client believe it is running a
// different model.
func Allowed(ctx context.Context, id string) (string, bool) {
	id = Resolve(id)
	for _, entry := range List(ctx) {
		if entry.ID == id {
			return id, true
		}
	}
	if freepi.CurrentSettings().AllowUnknown {
		return id, true
	}
	return id, false
}

// Resolve strips the provider prefix a client may have used.
func Resolve(id string) string {
	id = strings.TrimSpace(id)
	for _, prefix := range []string{"freepi/", "freepi:"} {
		if len(id) > len(prefix) && strings.EqualFold(id[:len(prefix)], prefix) {
			return id[len(prefix):]
		}
	}
	return id
}

// Infos renders the catalog as the host's ModelInfo shape.
func Infos(ctx context.Context) []pluginapi.ModelInfo {
	entries := List(ctx)
	out := make([]pluginapi.ModelInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, Info(e))
	}
	return out
}

// Info renders one entry.
func Info(e Entry) pluginapi.ModelInfo {
	display := e.Name
	if display == "" {
		display = e.ID
	}
	if e.UsageX > 0 {
		display = display + " · ~" + strconv.FormatFloat(e.UsageX, 'f', -1, 64) + "x"
	}
	return pluginapi.ModelInfo{
		ID:                         e.ID,
		Object:                     "model",
		OwnedBy:                    freepi.ProviderName,
		DisplayName:                display,
		Name:                       e.ID,
		SupportedGenerationMethods: []string{"chat"},
		ContextLength:              contextLength,
		MaxCompletionTokens:        maxCompletion,
		UserDefined:                true,
	}
}

// Invalidate drops the cache; used by tests and after a config change.
func Invalidate() {
	mu.Lock()
	cached = nil
	cachedAt = time.Time{}
	haveLive = false
	mu.Unlock()
}

func filterLive(models []freepi.CatalogModel) []Entry {
	policy := freepi.CurrentSettings().ModelPolicy
	out := make([]Entry, 0, len(models))
	for _, m := range models {
		if m.Unavailable || strings.TrimSpace(m.ID) == "" {
			continue
		}
		if _, ok := allowedIDs[m.ID]; !ok {
			continue
		}
		free := m.Free || m.Access == "free" || m.Access == "free_unlimited" ||
			(m.Access == "" && !strings.EqualFold(m.Access, "premium_only") && m.UsageX <= 1)
		if policy == "free_only" && !free {
			continue
		}
		out = append(out, Entry{ID: m.ID, Name: m.Name, Free: free, UsageX: m.UsageX})
	}
	if len(out) == 0 {
		return filterStatic(staticEntries)
	}
	return out
}

func filterStatic(entries []Entry) []Entry {
	policy := freepi.CurrentSettings().ModelPolicy
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if _, ok := allowedIDs[e.ID]; !ok {
			continue
		}
		if policy == "all" || e.Free {
			out = append(out, e)
		}
	}
	return out
}
