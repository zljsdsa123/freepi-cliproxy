// Package auth implements the freepi sign-in flows exposed through the host:
// Browser-assisted connect (default) and GitHub device code flows.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/freepi-cliproxy/internal/freepi"
	"github.com/zljsdsa123/freepi-cliproxy/internal/wire"
)

type flow struct {
	kind        string // device | connect
	sessionID   string
	pollSecret  string
	interval    time.Duration
	expiresAt   time.Time
	consentSent bool
}

var flows sync.Map

// StartLogin mints a sign-in session and returns the URL the user must open.
func StartLogin(raw []byte) ([]byte, error) {
	var req pluginapi.AuthLoginStartRequest
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
	}
	freepi.CacheSystemProxy(req.Host.ProxyURL)
	client := freepi.NewClient(freepi.EffectiveProxy(nil, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	s := freepi.CurrentSettings()
	if s.LoginMode == "connect" {
		session, err := client.StartConnect(ctx)
		if err != nil {
			return nil, err
		}
		state := freepi.NewID()
		flows.Store(state, flow{
			kind:       "connect",
			sessionID:  session.SessionID,
			pollSecret: session.PollSecret,
			interval:   time.Duration(maxInt(session.Interval, 2)) * time.Second,
			expiresAt:  time.Now().Add(expires(session.ExpiresIn)),
		})
		return json.Marshal(pluginapi.AuthLoginStartResponse{
			Provider:  freepi.ProviderName,
			URL:       session.ConnectURL,
			State:     state,
			ExpiresAt: time.Now().Add(expires(session.ExpiresIn)),
			Metadata:  map[string]any{"confirm_code": session.ConfirmCode, "mode": "connect"},
		})
	}

	session, err := client.StartDevice(ctx)
	if err != nil {
		return nil, err
	}
	state := freepi.NewID()
	url := session.VerificationURIComplete
	if url == "" {
		url = session.VerificationURI
	}
	flows.Store(state, flow{
		kind:      "device",
		sessionID: session.SessionID,
		interval:  time.Duration(maxInt(session.Interval, 3)) * time.Second,
		expiresAt: time.Now().Add(expires(session.ExpiresIn)),
	})
	return json.Marshal(pluginapi.AuthLoginStartResponse{
		Provider:  freepi.ProviderName,
		URL:       url,
		State:     state,
		ExpiresAt: time.Now().Add(expires(session.ExpiresIn)),
		Metadata:  map[string]any{"user_code": session.UserCode, "mode": "device"},
	})
}

// PollLogin polls the sign-in session once. Pending is the normal answer until
// the user finishes on GitHub.
func PollLogin(raw []byte) ([]byte, error) {
	var req pluginapi.AuthLoginPollRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	v, ok := flows.Load(strings.TrimSpace(req.State))
	if !ok {
		return nil, fmt.Errorf("unknown or expired freepi login state")
	}
	f := v.(flow)
	if time.Now().After(f.expiresAt) {
		flows.Delete(req.State)
		return nil, fmt.Errorf("the freepi sign-in expired; start again")
	}
	freepi.CacheSystemProxy(req.Host.ProxyURL)
	client := freepi.NewClient(freepi.EffectiveProxy(req.Metadata, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var token string
	var pending bool
	var err error
	if f.kind == "connect" {
		token, pending, err = client.PollConnect(ctx, f.sessionID, f.pollSecret)
	} else {
		token, pending, err = client.PollToken(ctx, f.sessionID)
	}
	if err != nil {
		flows.Delete(req.State)
		return nil, err
	}
	if pending || token == "" {
		return json.Marshal(pluginapi.AuthLoginPollResponse{
			Status:  pluginapi.AuthLoginStatusPending,
			Message: "waiting for the freepi authorization",
		})
	}
	cred := credentialFromToken(token)
	// Validate on the spot and name the account after the GitHub handle so the
	// auth directory and the management row read correctly.
	if me, errMe := client.FetchMe(ctx, token); errMe == nil {
		if me.Handle != "" {
			cred.Handle = me.Handle
			cred.Label = me.Handle
		}
	} else {
		var statusErr *freepi.StatusError
		if errors.As(errMe, &statusErr) && statusErr.Status == 401 {
			flows.Delete(req.State)
			return nil, fmt.Errorf("freepi rejected the new token (HTTP 401); sign in again")
		}
	}
	flows.Delete(req.State)
	return json.Marshal(pluginapi.AuthLoginPollResponse{
		Status: pluginapi.AuthLoginStatusSuccess,
		Auth:   ToAuthData(cred),
	})
}

func credentialFromToken(token string) *freepi.Credential {
	c := &freepi.Credential{AccessToken: token}
	if claims, ok := freepi.DecodeJWT(token); ok {
		c.ExpiresAt = claims.Expiry
		c.Handle = claims.Subject
		c.Label = claims.Subject
	}
	return c
}

// ToAuthData converts a credential into the AuthData the host persists.
//
// ID stays keyed on the handle so re-signing-in updates the existing record
// instead of creating a duplicate; FileName is derived by freepi.AuthFileName.
func ToAuthData(cred *freepi.Credential) pluginapi.AuthData {
	storage, _ := json.Marshal(cred)
	metadata := map[string]any{
		"type":            freepi.ProviderName,
		"access_token":    cred.AccessToken,
		"expires_at":      cred.ExpiresAt,
		"session_id":      cred.SessionID,
		"consent_version": freepi.CurrentSettings().ConsentVersion,
	}
	if cred.ProxyURL != "" {
		metadata["proxy_url"] = cred.ProxyURL
	}
	return pluginapi.AuthData{
		Provider:         freepi.ProviderName,
		ID:               freepi.AuthID(cred),
		FileName:         freepi.AuthFileName(cred),
		Label:            cred.Label,
		StorageJSON:      storage,
		Metadata:         metadata,
		NextRefreshAfter: nextRefresh(cred.ExpiresAt),
	}
}

// ParseAuth recognizes an imported credential file.
func ParseAuth(raw []byte) (pluginapi.AuthParseResponse, error) {
	var req pluginapi.AuthParseRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return pluginapi.AuthParseResponse{}, err
	}
	if req.Provider != "" && req.Provider != freepi.ProviderName {
		return pluginapi.AuthParseResponse{Handled: false}, nil
	}
	cred, err := freepi.ParseCredential(req.RawJSON)
	if err != nil {
		return pluginapi.AuthParseResponse{Handled: false}, nil
	}
	// Validate against /me so a expired or mangled token is rejected at import
	// rather than failing every request later.
	client := freepi.NewClient(freepi.EffectiveProxy(nil, cred))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if me, errMe := client.FetchMe(ctx, cred.AccessToken); errMe == nil {
		if cred.Handle == "" && me.Handle != "" {
			cred.Handle = me.Handle
		}
		if cred.Label == "" {
			cred.Label = me.Handle
		}
	} else {
		var statusErr *freepi.StatusError
		if errors.As(errMe, &statusErr) && statusErr.Status == 401 {
			return pluginapi.AuthParseResponse{Handled: false}, nil
		}
		// Network failures fail open: the token shape is valid, and the host
		// may be importing offline.
	}
	return pluginapi.AuthParseResponse{Handled: true, Auth: ToAuthData(cred)}, nil
}

// RefreshAuth re-validates the credential. freepi issues no refresh token, so
// this only updates the expiry and the label.
func RefreshAuth(raw []byte) ([]byte, error) {
	var req pluginapi.AuthRefreshRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	cred, err := freepi.ParseCredential(req.StorageJSON)
	if err != nil {
		return nil, err
	}
	freepi.CacheSystemProxy(req.Host.ProxyURL)
	client := freepi.NewClient(freepi.EffectiveProxy(req.Metadata, cred))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	me, errMe := client.FetchMe(ctx, cred.AccessToken)
	if errMe != nil {
		var statusErr *freepi.StatusError
		if errors.As(errMe, &statusErr) {
			// Carry the upstream status through: 401/403 is what marks the
			// credential as needing a fresh sign-in.
			return nil, wire.NewUpstreamError(statusErr.Status, "",
				"freepi token check: "+statusErr.Error()).
				WithRetryable(statusErr.Status == 429 || statusErr.Status >= 500)
		}
		return nil, errMe
	}
	if me.Handle != "" {
		cred.Handle = me.Handle
	}
	if cred.Label == "" {
		cred.Label = me.Handle
	}
	auth := ToAuthData(cred)
	return wire.OKEnvelope(pluginapi.AuthRefreshResponse{Auth: auth, NextRefreshAfter: nextRefresh(cred.ExpiresAt)})
}

func nextRefresh(expiresAt int64) time.Time {
	if expiresAt <= 0 {
		return time.Now().Add(30 * 24 * time.Hour)
	}
	refresh := time.Unix(expiresAt-3600, 0)
	if refresh.Before(time.Now()) {
		return time.Now().Add(time.Hour)
	}
	return refresh
}

func expires(seconds int) time.Duration {
	if seconds <= 0 {
		return 15 * time.Minute
	}
	return time.Duration(seconds) * time.Second
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
