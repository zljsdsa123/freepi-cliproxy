// Package freepi implements the upstream protocol for api.freepi.ai: the
// OpenAI-compatible chat endpoint plus the auth, quota, catalog and ad-gate
// endpoints the free tier requires.
package freepi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/proxyutil"
)

const (
	chatHeaderTimeout = 120 * time.Second
	jsonTimeout       = 60 * time.Second
)

// Client performs upstream calls for one configured base URL.
type Client struct {
	baseURL string
	proxy   string
}

// NewClient builds a client for the current settings and an outbound proxy.
func NewClient(proxy string) *Client {
	return &Client{baseURL: strings.TrimRight(CurrentSettings().BaseURL, "/"), proxy: proxy}
}

func (c *Client) origin() string { return c.baseURL }

func (c *Client) v1(path string) string { return c.baseURL + "/v1" + path }

// -----------------------------------------------------------------------------
// Proxy handling
// -----------------------------------------------------------------------------

var (
	systemProxyMu sync.RWMutex
	systemProxy   string
)

// CacheSystemProxy records the proxy the host advertises on Host-bearing
// requests (login/parse/refresh), which executor calls can fall back to.
func CacheSystemProxy(p string) {
	systemProxyMu.Lock()
	systemProxy = strings.TrimSpace(p)
	systemProxyMu.Unlock()
}

// SystemProxy returns the last host-advertised proxy.
func SystemProxy() string {
	systemProxyMu.RLock()
	defer systemProxyMu.RUnlock()
	return systemProxy
}

// EffectiveProxy resolves the proxy for one call: host metadata ->
// credential file -> cached host proxy. "direct"/"none" bypasses.
func EffectiveProxy(meta map[string]any, c *Credential) string {
	if meta != nil {
		if v, ok := meta["proxy_url"].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	if c != nil && strings.TrimSpace(c.ProxyURL) != "" {
		return strings.TrimSpace(c.ProxyURL)
	}
	return SystemProxy()
}

var (
	transportMu     sync.Mutex
	transports      = map[string]http.RoundTripper{}
	defaultMu       sync.Mutex
	defaultOverride http.RoundTripper
)

func transportFor(proxy string) http.RoundTripper {
	proxy = strings.TrimSpace(proxy)
	if proxy == "" {
		defaultMu.Lock()
		defer defaultMu.Unlock()
		return defaultOverride // nil means http.DefaultTransport
	}
	transportMu.Lock()
	defer transportMu.Unlock()
	if tr, ok := transports[proxy]; ok {
		return tr
	}
	tr, _, err := proxyutil.BuildHTTPTransport(proxy)
	if err != nil || tr == nil {
		// A bad proxy must not take every request down.
		return nil
	}
	transports[proxy] = tr
	return tr
}

// clientFor returns the shared client for a proxy. Chat uses no total timeout
// (long generations are never cut); JSON calls are bounded.
func clientFor(proxy string, chat bool) *http.Client {
	tr := transportFor(proxy)
	if chat {
		if tr == nil {
			// No proxy and no injected transport: keep the connection pool but
			// bound only the first byte, so long generations are never cut.
			if base, ok := http.DefaultTransport.(*http.Transport); ok {
				cloned := base.Clone()
				cloned.ResponseHeaderTimeout = chatHeaderTimeout
				tr = cloned
			}
		}
		return &http.Client{Transport: tr}
	}
	return &http.Client{Timeout: jsonTimeout, Transport: tr}
}

// -----------------------------------------------------------------------------
// Fingerprint headers
// -----------------------------------------------------------------------------

// fingerprintHeaders mimic the free-pi CLI on ad and chat requests. os/arch
// come from the actual runtime rather than a hardcoded value.
func fingerprintHeaders() map[string]string {
	osName := "linux"
	switch runtime.GOOS {
	case "darwin":
		osName = "darwin"
	case "windows":
		osName = "win32"
	}
	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "arm64"
	}
	s := CurrentSettings()
	return map[string]string{
		"x-client-os":       osName,
		"x-client-arch":     arch,
		"x-client-locale":   s.Locale,
		"x-client-timezone": s.Timezone,
		"x-client-version":  s.ClientVersion,
	}
}

// -----------------------------------------------------------------------------
// Auth endpoints
// -----------------------------------------------------------------------------

// DeviceSession is POST /auth/github/device.
type DeviceSession struct {
	SessionID               string `json:"session_id"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	Interval                int    `json:"interval"`
	ExpiresIn               int    `json:"expires_in"`
}

// StartDevice begins a GitHub device sign-in.
func (c *Client) StartDevice(ctx context.Context) (*DeviceSession, error) {
	var out DeviceSession
	if err := c.postJSON(ctx, "/auth/github/device", map[string]any{}, nil, &out); err != nil {
		return nil, err
	}
	if out.SessionID == "" || out.UserCode == "" {
		return nil, fmt.Errorf("freepi device sign-in: incomplete response")
	}
	return &out, nil
}

// SubmitConsent records the free-pi consent form for a login session.
func (c *Client) SubmitConsent(ctx context.Context, sessionID string) error {
	s := CurrentSettings()
	body := map[string]any{
		"session_id":      sessionID,
		"consent_version": consentVersion(s),
		"timezone":        s.Timezone,
		"locale":          s.Locale,
	}
	return c.postJSON(ctx, "/auth/consent", body, nil, nil)
}

// PollToken polls POST /auth/token. It returns ("", true, nil) while pending.
func (c *Client) PollToken(ctx context.Context, sessionID string) (string, bool, error) {
	s := CurrentSettings()
	body := map[string]any{
		"session_id": sessionID,
		"timezone":   s.Timezone,
		"locale":     s.Locale,
	}
	var out struct {
		Token  string `json:"token"`
		Status string `json:"status"`
		Code   string `json:"code"`
		Error  string `json:"error"`
	}
	status, raw, err := c.postRaw(ctx, "/auth/token", body, nil)
	if err != nil {
		return "", false, err
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if out.Token != "" {
		return out.Token, false, nil
	}
	if out.Code == "consent_required" {
		if errConsent := c.SubmitConsent(ctx, sessionID); errConsent != nil {
			return "", false, errConsent
		}
		return "", true, nil
	}
	if status == http.StatusAccepted || status == http.StatusTooManyRequests || out.Status == "pending" ||
		out.Code == "authorization_pending" || out.Error == "authorization_pending" || out.Code == "slow_down" {
		return "", true, nil
	}
	if status >= 200 && status < 300 {
		return "", true, nil
	}
	return "", false, fmt.Errorf("freepi token poll: HTTP %d: %s", status, truncate(string(raw), 300))
}

// ConnectSession is POST /auth/connect/start.
type ConnectSession struct {
	SessionID   string `json:"session_id"`
	PollSecret  string `json:"poll_secret"`
	ConfirmCode string `json:"confirm_code"`
	ConnectURL  string `json:"connect_url"`
	ExpiresIn   int    `json:"expires_in"`
	Interval    int    `json:"interval"`
}

// StartConnect begins a browser-assisted sign-in.
func (c *Client) StartConnect(ctx context.Context) (*ConnectSession, error) {
	s := CurrentSettings()
	body := map[string]any{
		"consent_version": consentVersion(s),
		"client":          map[string]any{"os": "linux", "cli_version": s.ClientVersion},
	}
	var out ConnectSession
	if err := c.postJSON(ctx, "/auth/connect/start", body, nil, &out); err != nil {
		return nil, err
	}
	if out.SessionID == "" || out.PollSecret == "" || out.ConnectURL == "" {
		return nil, fmt.Errorf("freepi connect sign-in: incomplete response")
	}
	return &out, nil
}

// PollConnect polls POST /auth/connect/poll. Returns ("", true, nil) while pending.
func (c *Client) PollConnect(ctx context.Context, sessionID, pollSecret string) (string, bool, error) {
	body := map[string]any{"session_id": sessionID, "poll_secret": pollSecret}
	var out struct {
		Token  string `json:"token"`
		Status string `json:"status"`
		Code   string `json:"code"`
	}
	status, raw, err := c.postRaw(ctx, "/auth/connect/poll", body, nil)
	if err != nil {
		return "", false, err
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if out.Token != "" {
		return out.Token, false, nil
	}
	if out.Code == "consent_required" {
		if errConsent := c.SubmitConsent(ctx, sessionID); errConsent != nil {
			return "", false, errConsent
		}
		return "", true, nil
	}
	if out.Status == "pending" || status == http.StatusAccepted {
		return "", true, nil
	}
	if out.Code == "denied" || status == http.StatusForbidden {
		return "", false, fmt.Errorf("the browser declined this sign-in")
	}
	if out.Code == "expired" || status == http.StatusGone {
		return "", false, fmt.Errorf("the sign-in expired; start again")
	}
	if out.Code == "already_used" || status == http.StatusConflict {
		return "", false, fmt.Errorf("this sign-in was already used; start again")
	}
	if status >= 200 && status < 300 {
		return "", true, nil
	}
	return "", false, fmt.Errorf("freepi connect poll: HTTP %d: %s", status, truncate(string(raw), 300))
}

// Me is GET /me.
type Me struct {
	Handle                string  `json:"handle"`
	AllowanceCredits      float64 `json:"allowance_credits"`
	RemainingCreditsToday float64 `json:"remaining_credits_today"`
	CapUSDToday           float64 `json:"cap_usd_today"`
	RemainingUSDToday     float64 `json:"remaining_usd_today"`
	RefillAt              string  `json:"refill_at"`
	Tier                  string  `json:"tier"`
	Guest                 bool    `json:"guest"`
	ConsentVersion        string  `json:"consent_version"`
}

// FetchMe reads the account record; it also validates a pasted token.
func (c *Client) FetchMe(ctx context.Context, token string) (*Me, error) {
	status, raw, err := c.getRaw(ctx, "/me", authHeaders(token))
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, &StatusError{Status: status, Message: truncate(string(raw), 300)}
	}
	var me Me
	if err := json.Unmarshal(raw, &me); err != nil {
		return nil, fmt.Errorf("freepi /me: decode response: %w", err)
	}
	return &me, nil
}

// StatusError carries an upstream HTTP status out of a non-chat call.
type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("freepi: upstream HTTP %d", e.Status)
	}
	return fmt.Sprintf("freepi: upstream HTTP %d: %s", e.Status, e.Message)
}

// -----------------------------------------------------------------------------
// Catalog
// -----------------------------------------------------------------------------

// CatalogModel is one entry of GET /client-version.
type CatalogModel struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Free        bool    `json:"free"`
	Access      string  `json:"access"`
	UsageX      float64 `json:"usage_x"`
	Section     string  `json:"section"`
	StatsID     string  `json:"stats_id"`
	Unavailable bool    `json:"unavailable"`
}

// Catalog is GET /client-version.
type Catalog struct {
	Min     string         `json:"min"`
	Latest  string         `json:"latest"`
	Models  []CatalogModel `json:"models"`
	Default string         `json:"default_model"`
}

// FetchCatalog reads the live model catalog. The endpoint needs no auth.
func (c *Client) FetchCatalog(ctx context.Context) (*Catalog, error) {
	status, raw, err := c.getRaw(ctx, "/client-version", nil)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, &StatusError{Status: status, Message: truncate(string(raw), 300)}
	}
	var cat Catalog
	if err := json.Unmarshal(raw, &cat); err != nil {
		return nil, fmt.Errorf("freepi /client-version: decode response: %w", err)
	}
	return &cat, nil
}

// -----------------------------------------------------------------------------
// Ads
// -----------------------------------------------------------------------------

// Ad is GET /ads/next?slot=banner.
type Ad struct {
	AdID       string `json:"ad_id"`
	ClickToken string `json:"click_token"`
	ImpURL     string `json:"imp_url"`
}

// AdsNext returns the next banner ad, or nil when the slot is empty.
func (c *Client) AdsNext(ctx context.Context, token, sessionID, turnID string) (*Ad, error) {
	headers := authHeaders(token)
	for k, v := range fingerprintHeaders() {
		headers[k] = v
	}
	headers["x-session-id"] = sessionID
	headers["x-turn-id"] = turnID
	headers["x-ad-layout"] = "2"
	status, raw, err := c.getRaw(ctx, "/ads/next?slot=banner", headers)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNoContent {
		return nil, nil
	}
	if status < 200 || status >= 300 {
		return nil, &StatusError{Status: status, Message: truncate(string(raw), 300)}
	}
	var ad Ad
	if json.Unmarshal(raw, &ad) != nil || ad.AdID == "" || ad.ClickToken == "" {
		return nil, nil
	}
	return &ad, nil
}

// PostImpression records that an ad was served.
func (c *Client) PostImpression(ctx context.Context, token, sessionID string, ad *Ad, impFired bool) error {
	headers := authHeaders(token)
	headers["x-session-id"] = sessionID
	headers["content-type"] = "application/json"
	body := map[string]any{"ad_id": ad.AdID, "click_token": ad.ClickToken}
	if impFired {
		body["imp_fired"] = true
	}
	status, raw, err := c.postRaw(ctx, "/ads/impression", body, headers)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return &StatusError{Status: status, Message: truncate(string(raw), 200)}
	}
	return nil
}

// FireImpURL requests the impression pixel. Only gravity hosts are fetched,
// matching the CLI's allowlist.
func (c *Client) FireImpURL(ctx context.Context, rawURL string) bool {
	if !allowedImpressionHost(rawURL) {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return false
	}
	ctxShort, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp, err := clientFor(c.proxy, false).Do(req.WithContext(ctxShort))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return true
}

// ResetSession frees the account's stuck CLI session slots.
func (c *Client) ResetSession(ctx context.Context, token string) error {
	headers := authHeaders(token)
	headers["content-type"] = "application/json"
	status, raw, err := c.postRaw(ctx, "/session/reset", map[string]any{}, headers)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return &StatusError{Status: status, Message: truncate(string(raw), 200)}
	}
	return nil
}

// -----------------------------------------------------------------------------
// Chat
// -----------------------------------------------------------------------------

// PostChat sends one OpenAI-compatible chat request. The caller owns closing
// the response body.
func (c *Client) PostChat(ctx context.Context, token, sessionID, turnID string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.v1("/chat/completions"), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("authorization", "Bearer "+token)
	req.Header.Set("x-session-id", sessionID)
	req.Header.Set("x-turn-id", turnID)
	req.Header.Set("x-client-version", CurrentSettings().ClientVersion)
	req.Header.Set("accept", "text/event-stream")
	req.Header.Set("cache-control", "no-cache")
	return clientFor(c.proxy, true).Do(req)
}

// -----------------------------------------------------------------------------
// Low-level helpers
// -----------------------------------------------------------------------------

func (c *Client) getRaw(ctx context.Context, path string, headers map[string]string) (int, []byte, error) {
	return c.do(ctx, http.MethodGet, path, nil, headers)
}

func (c *Client) postJSON(ctx context.Context, path string, body any, headers map[string]string, out any) error {
	status, raw, err := c.postRaw(ctx, path, body, headers)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return &StatusError{Status: status, Message: truncate(string(raw), 300)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("freepi %s: decode response: %w", path, err)
	}
	return nil
}

func (c *Client) postRaw(ctx context.Context, path string, body any, headers map[string]string) (int, []byte, error) {
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
	}
	if headers == nil {
		headers = map[string]string{}
	}
	if _, ok := headers["content-type"]; !ok {
		headers["content-type"] = "application/json"
	}
	return c.do(ctx, http.MethodPost, path, encoded, headers)
}

func (c *Client) do(ctx context.Context, method, path string, body []byte, headers map[string]string) (int, []byte, error) {
	url := c.origin() + path
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := clientFor(c.proxy, false).Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("freepi %s: %w", path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("freepi %s: read response: %w", path, err)
	}
	return resp.StatusCode, raw, nil
}

func authHeaders(token string) map[string]string {
	return map[string]string{"authorization": "Bearer " + token, "accept": "application/json"}
}

func consentVersion(s Settings) string {
	if strings.TrimSpace(s.ConsentVersion) != "" {
		return s.ConsentVersion
	}
	return DefaultConsent
}

func allowedImpressionHost(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	if u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.HasSuffix(host, ".trygravity.ai") || strings.HasSuffix(host, ".trygravity.com")
}

func truncate(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
