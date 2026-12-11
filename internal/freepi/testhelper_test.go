package freepi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// newUpstream starts a fake api.freepi.ai and points the client at it.
func newUpstream(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	SetSettings(Settings{BaseURL: server.URL})
	t.Cleanup(func() { SetSettings(Settings{}) })
	return server
}

func writeJSON(t *testing.T, w http.ResponseWriter, status int, body any) {
	t.Helper()
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(status)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}
