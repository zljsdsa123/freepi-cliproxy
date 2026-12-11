package freepi

import (
	"encoding/base64"
	"encoding/json"
	"strings"
)

// TokenClaims is the subset of the freepi JWT payload the plugin reads.
type TokenClaims struct {
	Subject string `json:"sub"`
	Expiry  int64  `json:"exp"`
	Issued  int64  `json:"iat"`
	Issuer  string `json:"iss"`
}

// DecodeJWT parses the payload segment of a compact JWT. It does not verify the
// signature: the plugin never holds the signing key, and the host treats the
// token as an opaque credential.
func DecodeJWT(token string) (*TokenClaims, bool) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return nil, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, false
	}
	var claims TokenClaims
	if json.Unmarshal(payload, &claims) != nil {
		return nil, false
	}
	return &claims, true
}

// CleanToken takes a pasted sign-in apart: a whole env line (FREEPI_TOKEN=…),
// quotes, a "Bearer " prefix and stray whitespace are stripped so the JWT
// itself is what reaches the API.
func CleanToken(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	if lines := strings.Split(text, "\n"); len(lines) > 1 {
		for _, line := range lines {
			if strings.TrimSpace(line) != "" {
				text = strings.TrimSpace(line)
				break
			}
		}
	}
	text = strings.TrimPrefix(text, "export ")
	text = strings.TrimSpace(text)
	if i := strings.Index(text, "="); i > 0 && !strings.Contains(text[:i], ".") && !strings.ContainsAny(text[:i], " \t") {
		text = strings.TrimSpace(text[i+1:])
	}
	if len(text) >= 7 && strings.EqualFold(text[:7], "Bearer ") {
		text = strings.TrimSpace(text[7:])
	}
	text = strings.Trim(text, `"'`+"`")
	text = strings.TrimSpace(text)
	if strings.ContainsAny(text, " \t\r\n") {
		text = strings.Join(strings.Fields(text), "")
	}
	return text
}

// JWTHint describes why a pasted token cannot be used, or "" when the shape is
// plausible. Saying what is wrong beats letting the API answer 401.
func JWTHint(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "this is not a JWT: it has " + itoa(len(parts)) + " parts, a token has 3"
	}
	for _, r := range token {
		if r < 0x21 || r > 0x7e {
			return "the token contains a non-ASCII character; copy it again straight from the CLI output"
		}
	}
	if parts[2] == "" {
		return "the token signature is empty; copy it again straight from the CLI output"
	}
	return ""
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
