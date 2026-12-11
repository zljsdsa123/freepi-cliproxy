package freepi

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func fakeJWT(t *testing.T, subject string, exp int64) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, _ := json.Marshal(map[string]any{"sub": subject, "exp": exp, "iat": exp - 90*24*3600})
	signature := base64.RawURLEncoding.EncodeToString([]byte("0123456789012345678901234567890123456789012"))
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + "." + signature
}

func TestParseCredentialFromFlatObject(t *testing.T) {
	token := fakeJWT(t, "octocat", 4000000000)
	raw, _ := json.Marshal(map[string]any{"access_token": token, "handle": "octocat"})
	cred, err := ParseCredential(raw)
	if err != nil {
		t.Fatal(err)
	}
	if cred.AccessToken != token || cred.Handle != "octocat" || cred.ExpiresAt != 4000000000 {
		t.Fatalf("credential = %+v", cred)
	}
	if got := AuthFileName(cred); got != "freepi-octocat.json" {
		t.Fatalf("file name = %q", got)
	}
	if got := AuthID(cred); got != "freepi-octocat" {
		t.Fatalf("auth id = %q", got)
	}
}

func TestParseCredentialAcceptsOAuthStorageShape(t *testing.T) {
	token := fakeJWT(t, "someone", 4000000000)
	raw, _ := json.Marshal(map[string]any{"access": token, "refresh": token, "accountId": "someone"})
	cred, err := ParseCredential(raw)
	if err != nil {
		t.Fatal(err)
	}
	if cred.AccessToken != token {
		t.Fatalf("token = %q", cred.AccessToken)
	}
}

func TestParseCredentialStripsEnvLineAndQuotes(t *testing.T) {
	token := fakeJWT(t, "octocat", 4000000000)
	pasted := `export FREEPI_TOKEN="` + token + `"` + "\n"
	cred, err := ParseCredential([]byte(pasted))
	if err != nil {
		t.Fatal(err)
	}
	if cred.AccessToken != token {
		t.Fatalf("token = %q", cred.AccessToken)
	}
}

func TestParseCredentialRejectsBrokenToken(t *testing.T) {
	if _, err := ParseCredential([]byte(`{"access_token":"not-a-jwt"}`)); err == nil {
		t.Fatal("expected a rejection for a non-JWT token")
	}
	mangled := strings.Replace(fakeJWT(t, "x", 4000000000), ".", "。", 1)
	if _, err := ParseCredential([]byte(`{"access_token":"` + mangled + `"}`)); err == nil {
		t.Fatal("expected a rejection for a non-ASCII token")
	}
}

func TestAuthFileNameIsSafe(t *testing.T) {
	cred := &Credential{Label: "../../etc/passwd"}
	if got := AuthFileName(cred); strings.Contains(got, "/") || strings.Contains(got, "..") {
		t.Fatalf("unsafe file name %q", got)
	}
}
