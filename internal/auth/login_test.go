package auth

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/freepi-cliproxy/internal/freepi"
)

func fakeJWT(t *testing.T, subject string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, _ := json.Marshal(map[string]any{"sub": subject, "exp": 4000000000})
	signature := base64.RawURLEncoding.EncodeToString([]byte("0123456789012345678901234567890123456789012"))
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + "." + signature
}

func fakeUpstream(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	freepi.SetSettings(freepi.Settings{BaseURL: server.URL, LoginMode: "device"})
	t.Cleanup(func() { freepi.SetSettings(freepi.Settings{}) })
}

func TestStartLoginDevice(t *testing.T) {
	fakeUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/github/device" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"session_id":"s1","user_code":"ABCD-1234","verification_uri":"https://github.com/login/device","verification_uri_complete":"https://github.com/login/device?user_code=ABCD-1234","interval":5,"expires_in":900}`))
	})
	raw, err := StartLogin(nil)
	if err != nil {
		t.Fatal(err)
	}
	var response pluginapi.AuthLoginStartResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		t.Fatal(err)
	}
	if response.Provider != "freepi" || response.URL != "https://github.com/login/device?user_code=ABCD-1234" {
		t.Fatalf("response = %+v", response)
	}
	if response.State == "" || response.Metadata["user_code"] != "ABCD-1234" {
		t.Fatalf("state/metadata = %q %v", response.State, response.Metadata)
	}
}

func TestPollLoginMintsAuthData(t *testing.T) {
	token := fakeJWT(t, "octocat")
	fakeUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/github/device":
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"session_id":"s1","user_code":"ABCD-1234","verification_uri":"https://github.com/login/device","interval":5,"expires_in":900}`))
		case "/auth/token":
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"token":"` + token + `"}`))
		case "/me":
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"handle":"octocat","allowance_credits":4000,"remaining_credits_today":4000}`))
		default:
			http.NotFound(w, r)
		}
	})
	startRaw, err := StartLogin(nil)
	if err != nil {
		t.Fatal(err)
	}
	var start pluginapi.AuthLoginStartResponse
	_ = json.Unmarshal(startRaw, &start)

	pollRequest, _ := json.Marshal(pluginapi.AuthLoginPollRequest{Provider: "freepi", State: start.State})
	pollRaw, err := PollLogin(pollRequest)
	if err != nil {
		t.Fatal(err)
	}
	var poll pluginapi.AuthLoginPollResponse
	if err := json.Unmarshal(pollRaw, &poll); err != nil {
		t.Fatal(err)
	}
	if poll.Status != pluginapi.AuthLoginStatusSuccess {
		t.Fatalf("status = %q (%s)", poll.Status, poll.Message)
	}
	if poll.Auth.Provider != "freepi" || poll.Auth.ID != "freepi-octocat" {
		t.Fatalf("auth = %+v", poll.Auth)
	}
	if poll.Auth.FileName != "freepi-octocat.json" {
		t.Fatalf("file name = %q", poll.Auth.FileName)
	}
	// The state is single-use.
	if _, err := PollLogin(pollRequest); err == nil {
		t.Fatal("replaying a completed state must fail")
	}
}

func TestPollLoginRejectsDeadToken(t *testing.T) {
	token := fakeJWT(t, "octocat")
	fakeUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/github/device":
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"session_id":"s1","user_code":"A","verification_uri":"https://github.com/login/device","interval":1,"expires_in":60}`))
		case "/auth/token":
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"token":"` + token + `"}`))
		case "/me":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	})
	startRaw, _ := StartLogin(nil)
	var start pluginapi.AuthLoginStartResponse
	_ = json.Unmarshal(startRaw, &start)
	pollRequest, _ := json.Marshal(pluginapi.AuthLoginPollRequest{Provider: "freepi", State: start.State})
	if _, err := PollLogin(pollRequest); err == nil {
		t.Fatal("a 401 from /me must fail the sign-in")
	}
}

func TestParseAuthValidatesToken(t *testing.T) {
	token := fakeJWT(t, "octocat")
	fakeUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/me" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"handle":"octocat"}`))
	})
	storage, _ := json.Marshal(map[string]any{"access_token": token})
	parseRequest, _ := json.Marshal(pluginapi.AuthParseRequest{Provider: "freepi", RawJSON: storage})
	response, err := ParseAuth(parseRequest)
	if err != nil {
		t.Fatal(err)
	}
	if !response.Handled || response.Auth.ID != "freepi-octocat" {
		t.Fatalf("parse response = %+v", response)
	}

	rejected, _ := json.Marshal(map[string]any{"access_token": fakeJWT(t, "other")})
	badRequest, _ := json.Marshal(pluginapi.AuthParseRequest{Provider: "freepi", RawJSON: rejected})
	response, err = ParseAuth(badRequest)
	if err != nil {
		t.Fatal(err)
	}
	if response.Handled {
		t.Fatal("a 401-rejected token must not be imported")
	}
}

func TestParseAuthIgnoresOtherProviders(t *testing.T) {
	request, _ := json.Marshal(pluginapi.AuthParseRequest{Provider: "qoder", RawJSON: []byte(`{"access_token":"x"}`)})
	response, err := ParseAuth(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.Handled {
		t.Fatal("another provider's auth must be left alone")
	}
}

func TestRefreshAuthCarriesStatus(t *testing.T) {
	fakeUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	storage, _ := json.Marshal(map[string]any{"access_token": fakeJWT(t, "octocat")})
	request, _ := json.Marshal(pluginapi.AuthRefreshRequest{StorageJSON: storage})
	_, err := RefreshAuth(request)
	if err == nil {
		t.Fatal("expected a refresh failure")
	}
	if got := err.Error(); got == "" {
		t.Fatal("empty error")
	}
}
