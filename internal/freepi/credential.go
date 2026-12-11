package freepi

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Credential is the persisted auth payload for one freepi account.
//
// freepi issues a 90-day JWT and no refresh token, so access_token is the whole
// credential. expires_at is derived from the JWT at import time.
type Credential struct {
	AccessToken    string `json:"access_token"`
	SessionID      string `json:"session_id,omitempty"`
	Handle         string `json:"handle,omitempty"`
	Label          string `json:"label,omitempty"`
	ExpiresAt      int64  `json:"expires_at,omitempty"`
	ConsentVersion string `json:"consent_version,omitempty"`
	ProxyURL       string `json:"proxy_url,omitempty"`
}

// ParseCredential accepts the import shapes the management UI and hand-edited
// auth files produce: a flat credential object, {"token": …}, {"key": …}, the
// oauth shape {"access": …, "refresh": …}, or a raw JWT in any token field.
func ParseCredential(raw []byte) (*Credential, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, errors.New("empty credential")
	}
	var flat map[string]any
	if err := json.Unmarshal(raw, &flat); err != nil {
		// A bare JWT string is not JSON; accept it as the token itself.
		if token := CleanToken(string(raw)); JWTHint(token) == "" {
			return credentialFromToken(token)
		}
		return nil, fmt.Errorf("credential is neither JSON nor a JWT: %w", err)
	}
	token := firstString(flat,
		"access_token", "token", "key", "access", "refresh", "api_key", "jwt")
	token = CleanToken(token)
	if token == "" {
		return nil, errors.New("credential has no token (expected access_token)")
	}
	if hint := JWTHint(token); hint != "" {
		return nil, fmt.Errorf("invalid token: %s", hint)
	}
	c := &Credential{
		AccessToken:    token,
		SessionID:      firstString(flat, "session_id", "sessionId"),
		Handle:         firstString(flat, "handle", "username", "login"),
		Label:          firstString(flat, "label", "name", "email"),
		ConsentVersion: firstString(flat, "consent_version", "consentVersion"),
		ProxyURL:       firstString(flat, "proxy_url", "proxyURL"),
	}
	if claims, ok := DecodeJWT(token); ok {
		if c.ExpiresAt == 0 {
			c.ExpiresAt = claims.Expiry
		}
		if c.Handle == "" && claims.Subject != "" {
			c.Handle = claims.Subject
		}
	}
	if c.Label == "" {
		c.Label = c.Handle
	}
	return c, nil
}

func credentialFromToken(token string) (*Credential, error) {
	c := &Credential{AccessToken: token}
	if claims, ok := DecodeJWT(token); ok {
		c.ExpiresAt = claims.Expiry
		c.Handle = claims.Subject
		c.Label = claims.Subject
	}
	return c, nil
}

func firstString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// AuthFileName is the file name the host persists for this credential. It uses
// the GitHub handle when known because the management panel shows it, and falls
// back to the uid from the JWT subject.
func AuthFileName(c *Credential) string {
	const prefix = "freepi-"
	if c != nil {
		if label := sanitizeFileName(c.Label); label != "" {
			return prefix + label + ".json"
		}
		if handle := sanitizeFileName(c.Handle); handle != "" {
			return prefix + handle + ".json"
		}
	}
	return prefix + "account.json"
}

// AuthID is the stable host auth identifier. It is keyed on the JWT subject so
// re-importing the same account updates the existing record instead of
// duplicating it.
func AuthID(c *Credential) string {
	if c != nil && strings.TrimSpace(c.Handle) != "" {
		return ProviderName + "-" + c.Handle
	}
	return ProviderName + "-account"
}

func sanitizeFileName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteByte('_')
		case unicode.IsControl(r):
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), " .")
	if out == "" || strings.Contains(out, "..") {
		// A label that still carries a traversal sequence is not a safe single
		// path component; fall back to the caller's next choice.
		return ""
	}
	switch strings.ToLower(out) {
	case "con", "prn", "aux", "nul":
		return ""
	}
	return out
}
