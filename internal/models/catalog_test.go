package models

import (
	"context"
	"testing"

	"github.com/zljsdsa123/freepi-cliproxy/internal/freepi"
)

func TestStaticCatalogHonoursPolicy(t *testing.T) {
	Invalidate()
	t.Cleanup(func() {
		freepi.SetSettings(freepi.Settings{})
		Invalidate()
	})
	// No live endpoint: point at a closed port so the static list is used.
	freepi.SetSettings(freepi.Settings{BaseURL: "http://127.0.0.1:1"})
	entries := List(context.Background())
	if len(entries) == 0 {
		t.Fatal("static catalog is empty")
	}
	for _, entry := range entries {
		if !entry.Free {
			t.Fatalf("free_only exposed a non-free model: %+v", entry)
		}
	}
}

func TestStaticCatalogOnlyExposesWhitelistedModels(t *testing.T) {
	Invalidate()
	t.Cleanup(func() {
		freepi.SetSettings(freepi.Settings{})
		Invalidate()
	})
	freepi.SetSettings(freepi.Settings{BaseURL: "http://127.0.0.1:1", ModelPolicy: "all"})
	want := map[string]bool{"particle": true, "glm-5.3-flash": true, "deepseek-v4.1-flash": true}
	entries := List(context.Background())
	if len(entries) != len(want) {
		t.Fatalf("catalog = %+v, want exactly %d entries", entries, len(want))
	}
	for _, entry := range entries {
		if !want[entry.ID] {
			t.Fatalf("unexpected model exposed: %s", entry.ID)
		}
	}
}

func TestResolveStripsProviderPrefix(t *testing.T) {
	for _, input := range []string{"freepi/particle", "FREEPI:particle", " particle "} {
		if got := Resolve(input); got != "particle" {
			t.Fatalf("Resolve(%q) = %q", input, got)
		}
	}
}

func TestInfoCarriesUsageMultiplier(t *testing.T) {
	info := Info(Entry{ID: "glm-5.3-flash", Name: "GLM 5.3 Flash", Free: true, UsageX: 1.5})
	if info.DisplayName != "GLM 5.3 Flash · ~1.5x" {
		t.Fatalf("display name = %q", info.DisplayName)
	}
	if info.ContextLength != 128000 || info.MaxCompletionTokens != 16384 {
		t.Fatalf("limits = %d/%d", info.ContextLength, info.MaxCompletionTokens)
	}
}

func TestAllowedRejectsUnknownUnlessConfigured(t *testing.T) {
	Invalidate()
	t.Cleanup(func() {
		freepi.SetSettings(freepi.Settings{})
		Invalidate()
	})
	freepi.SetSettings(freepi.Settings{BaseURL: "http://127.0.0.1:1"})
	if _, ok := Allowed(context.Background(), "particle"); !ok {
		t.Fatal("particle should be allowed")
	}
	if _, ok := Allowed(context.Background(), "gpt-6.1-terra"); ok {
		t.Fatal("an unknown model must be rejected by default")
	}
	freepi.SetSettings(freepi.Settings{BaseURL: "http://127.0.0.1:1", AllowUnknown: true})
	Invalidate()
	if id, ok := Allowed(context.Background(), "freepi/gpt-6.1-terra"); !ok || id != "gpt-6.1-terra" {
		t.Fatalf("allow_unknown_models should pass the id through, got %q %v", id, ok)
	}
}
