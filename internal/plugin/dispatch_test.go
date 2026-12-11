package plugin

import (
	"encoding/json"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"

	"github.com/zljsdsa123/freepi-cliproxy/internal/freepi"
	"github.com/zljsdsa123/freepi-cliproxy/internal/models"
)

type envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func call(t *testing.T, method string, request string) envelope {
	t.Helper()
	raw, err := HandleMethod(method, []byte(request))
	if err != nil {
		t.Fatalf("%s returned %v", method, err)
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("%s envelope: %v (%s)", method, err, raw)
	}
	return env
}

func TestRegisterPublishesCapabilities(t *testing.T) {
	env := call(t, pluginabi.MethodPluginRegister, `{}`)
	if !env.OK {
		t.Fatalf("register failed: %+v", env.Error)
	}
	var registration struct {
		SchemaVersion uint32 `json:"schema_version"`
		Metadata      struct {
			Name    string `json:"Name"`
			Version string `json:"Version"`
		} `json:"metadata"`
		Capabilities struct {
			ModelProvider bool     `json:"model_provider"`
			AuthProvider  bool     `json:"auth_provider"`
			Executor      bool     `json:"executor"`
			QuotaProvider bool     `json:"quota_provider"`
			InputFormats  []string `json:"executor_input_formats"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(env.Result, &registration); err != nil {
		t.Fatal(err)
	}
	if registration.SchemaVersion != pluginabi.SchemaVersion {
		t.Fatalf("schema version = %d", registration.SchemaVersion)
	}
	if registration.Metadata.Name != "freepi" {
		t.Fatalf("metadata name = %q", registration.Metadata.Name)
	}
	caps := registration.Capabilities
	if !caps.ModelProvider || !caps.AuthProvider || !caps.Executor || !caps.QuotaProvider {
		t.Fatalf("capabilities = %+v", caps)
	}
	if len(caps.InputFormats) != 1 || caps.InputFormats[0] != "chat-completions" {
		t.Fatalf("input formats = %v", caps.InputFormats)
	}
}

func lifecycle(t *testing.T, configYAML string) envelope {
	t.Helper()
	request, _ := json.Marshal(map[string]any{"config_yaml": []byte(configYAML)})
	return call(t, pluginabi.MethodPluginReconfigure, string(request))
}

func TestReconfigureAppliesHostConfigSubtree(t *testing.T) {
	t.Cleanup(func() { freepi.SetSettings(freepi.Settings{}) })
	// This is the shape the host sends: the plugin's own config subtree with
	// the host-owned enabled/priority keys merged in.
	if env := lifecycle(t, "base_url: \"https://example.test\"\nmodel_policy: all\nads_ttl_seconds: 60\nads_warmup: false\nenabled: true\npriority: 100\n"); !env.OK {
		t.Fatalf("reconfigure failed: %+v", env.Error)
	}
	settings := freepi.CurrentSettings()
	if settings.BaseURL != "https://example.test" {
		t.Fatalf("base_url = %q", settings.BaseURL)
	}
	if settings.ModelPolicy != "all" {
		t.Fatalf("model_policy = %q", settings.ModelPolicy)
	}
	if settings.AdsTTLSeconds != 60 {
		t.Fatalf("ads_ttl_seconds = %d", settings.AdsTTLSeconds)
	}
	if settings.AdsWarmup == nil || *settings.AdsWarmup {
		t.Fatalf("ads_warmup = %v", settings.AdsWarmup)
	}
}

func TestReconfigureAlsoAcceptsNestedMap(t *testing.T) {
	t.Cleanup(func() { freepi.SetSettings(freepi.Settings{}) })
	if env := lifecycle(t, "freepi:\n  base_url: \"https://nested.test\"\n  timezone: \"UTC\"\n"); !env.OK {
		t.Fatalf("reconfigure failed: %+v", env.Error)
	}
	settings := freepi.CurrentSettings()
	if settings.BaseURL != "https://nested.test" || settings.Timezone != "UTC" {
		t.Fatalf("settings = %+v", settings)
	}
}

func TestReconfigureWithOnlyHostKeysKeepsDefaults(t *testing.T) {
	t.Cleanup(func() { freepi.SetSettings(freepi.Settings{}) })
	if env := lifecycle(t, "enabled: true\npriority: 100\n"); !env.OK {
		t.Fatalf("reconfigure failed: %+v", env.Error)
	}
	settings := freepi.CurrentSettings()
	if settings.BaseURL != freepi.DefaultBaseURL || settings.ModelPolicy != "free_only" {
		t.Fatalf("defaults were not filled in: %+v", settings)
	}
}

func TestRegistrationPublishesConfigFields(t *testing.T) {
	env := call(t, pluginabi.MethodPluginRegister, `{}`)
	var registration struct {
		Metadata struct {
			ConfigFields []struct {
				Name string `json:"Name"`
			} `json:"ConfigFields"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(env.Result, &registration); err != nil {
		t.Fatal(err)
	}
	if len(registration.Metadata.ConfigFields) == 0 {
		t.Fatal("registration published no config fields")
	}
}

func TestModelsListFreeTierOnly(t *testing.T) {
	// Keep the catalog hermetic: an unreachable upstream means the static list
	// is served, which is what this test asserts about.
	freepi.SetSettings(freepi.Settings{BaseURL: "http://127.0.0.1:1"})
	models.Invalidate()
	t.Cleanup(func() {
		freepi.SetSettings(freepi.Settings{})
		models.Invalidate()
	})
	env := call(t, pluginabi.MethodModelStatic, `{}`)
	if !env.OK {
		t.Fatalf("model.static failed: %+v", env.Error)
	}
	var response struct {
		Provider string `json:"Provider"`
		Models   []struct {
			ID   string `json:"ID"`
			Name string `json:"Name"`
		} `json:"Models"`
	}
	if err := json.Unmarshal(env.Result, &response); err != nil {
		t.Fatal(err)
	}
	if response.Provider != "freepi" || len(response.Models) == 0 {
		t.Fatalf("response = %+v", response)
	}
	for _, model := range response.Models {
		if model.ID == "deepseek-v4-pro" {
			t.Fatal("premium model must not be visible under free_only")
		}
	}
}

func TestQuotaDescribeAndReset(t *testing.T) {
	env := call(t, pluginabi.MethodQuotaDescribe, `{}`)
	if !env.OK {
		t.Fatalf("quota.describe failed: %+v", env.Error)
	}
	var describe struct {
		SupportedProviders []string `json:"supported_providers"`
		SupportsReset      bool     `json:"supports_reset"`
	}
	if err := json.Unmarshal(env.Result, &describe); err != nil {
		t.Fatal(err)
	}
	if len(describe.SupportedProviders) != 1 || describe.SupportedProviders[0] != "freepi" {
		t.Fatalf("providers = %v", describe.SupportedProviders)
	}
	if describe.SupportsReset {
		t.Fatal("freepi has no reset API")
	}
	reset := call(t, pluginabi.MethodQuotaReset, `{}`)
	if !reset.OK {
		t.Fatalf("quota.reset failed: %+v", reset.Error)
	}
	var resetResponse struct {
		Success bool   `json:"Success"`
		Message string `json:"Message"`
	}
	_ = json.Unmarshal(reset.Result, &resetResponse)
	if resetResponse.Success {
		t.Fatal("quota.reset must report the capability as unsupported")
	}
}

func TestUnknownMethod(t *testing.T) {
	env := call(t, "nope.nope", `{}`)
	if env.OK || env.Error == nil || env.Error.Code != "unknown_method" {
		t.Fatalf("envelope = %+v", env)
	}
}
