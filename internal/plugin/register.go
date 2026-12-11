package plugin

import (
	"encoding/json"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	"gopkg.in/yaml.v3"

	"github.com/zljsdsa123/freepi-cliproxy/internal/freepi"
)

const pluginVersion = "0.1.0"

type registration struct {
	SchemaVersion uint32             `json:"schema_version"`
	Metadata      pluginapi.Metadata `json:"metadata"`
	Capabilities  struct {
		ModelProvider         bool                         `json:"model_provider"`
		AuthProvider          bool                         `json:"auth_provider"`
		Executor              bool                         `json:"executor"`
		ExecutorModelScope    pluginapi.ExecutorModelScope `json:"executor_model_scope"`
		ExecutorInputFormats  []string                     `json:"executor_input_formats,omitempty"`
		ExecutorOutputFormats []string                     `json:"executor_output_formats,omitempty"`
		QuotaProvider         bool                         `json:"quota_provider"`
	} `json:"capabilities"`
}

// lifecycleRequest is the payload of plugin.register / plugin.reconfigure.
type lifecycleRequest struct {
	ConfigYAML    []byte `json:"config_yaml"`
	SchemaVersion uint32 `json:"schema_version"`
}

func newRegistration() registration {
	r := registration{SchemaVersion: pluginabi.SchemaVersion, Metadata: pluginapi.Metadata{
		Name:             freepi.ProviderName,
		Version:          pluginVersion,
		Author:           "zljsdsa123",
		GitHubRepository: "https://github.com/zljsdsa123/freepi-cliproxy",
		ConfigFields: []pluginapi.ConfigField{
			{Name: "base_url", Type: pluginapi.ConfigFieldTypeString, Default: freepi.DefaultBaseURL, Description: "freepi API origin (api.freepi.ai)"},
			{Name: "login_mode", Type: pluginapi.ConfigFieldTypeEnum, Default: "connect", EnumValues: []string{"device", "connect"}, Description: "browser-assisted connect, or GitHub device code"},
			{Name: "client_version", Type: pluginapi.ConfigFieldTypeString, Default: freepi.DefaultClientVersion, Description: "x-client-version sent upstream"},
			{Name: "ads_ttl_seconds", Type: pluginapi.ConfigFieldTypeInteger, Default: freepi.DefaultAdsTTLSeconds, Description: "re-run the ad impression pair after this many seconds"},
			{Name: "ads_warmup", Type: pluginapi.ConfigFieldTypeBoolean, Default: true, Description: "send the ad impression pair before chat (free tier requires it)"},
			{Name: "model_policy", Type: pluginapi.ConfigFieldTypeEnum, Default: "free_only", EnumValues: []string{"free_only", "all"}, Description: "which catalog models are exposed"},
			{Name: "allow_unknown_models", Type: pluginapi.ConfigFieldTypeBoolean, Default: false, Description: "pass through model ids missing from the catalog (upstream silently falls back to particle)"},
			{Name: "capture_stream_usage", Type: pluginapi.ConfigFieldTypeBoolean, Default: true, Description: "ask the upstream for usage on streams"},
			{Name: "session_reset_retries", Type: pluginapi.ConfigFieldTypeInteger, Default: 3, Description: "how many times concurrent_session triggers a session reset"},
			{Name: "account_wait_seconds", Type: pluginapi.ConfigFieldTypeInteger, Default: freepi.DefaultTimeoutSec, Description: "how long one request may wait out the per-account one-request cap"},
			{Name: "timezone", Type: pluginapi.ConfigFieldTypeString, Default: "Asia/Shanghai", Description: "fingerprint timezone"},
			{Name: "locale", Type: pluginapi.ConfigFieldTypeString, Default: "zh-CN", Description: "fingerprint locale"},
			{Name: "consent_version", Type: pluginapi.ConfigFieldTypeString, Default: freepi.DefaultConsent, Description: "free-pi consent form version"},
		},
	}}
	r.Capabilities.ModelProvider = true
	r.Capabilities.AuthProvider = true
	r.Capabilities.Executor = true
	r.Capabilities.ExecutorModelScope = pluginapi.ExecutorModelScopeBoth
	r.Capabilities.ExecutorInputFormats = []string{"chat-completions"}
	r.Capabilities.ExecutorOutputFormats = []string{"chat-completions"}
	r.Capabilities.QuotaProvider = true
	return r
}

// applyConfig parses plugins.configs.freepi from the lifecycle payload and
// installs it. A parse failure leaves the previous settings in place.
func applyConfig(request []byte) {
	if len(request) == 0 {
		return
	}
	var req lifecycleRequest
	if json.Unmarshal(request, &req) != nil || len(req.ConfigYAML) == 0 {
		return
	}
	// The host sends this plugin's own config subtree with the host-owned
	// enabled/priority keys merged in. A nested map keyed by the plugin id is
	// also accepted so a hand-written config block works too.
	var generic map[string]any
	if yaml.Unmarshal(req.ConfigYAML, &generic) != nil {
		return
	}
	if nested, ok := generic[freepi.ProviderName].(map[string]any); ok {
		generic = nested
	}
	raw, err := yaml.Marshal(generic)
	if err != nil {
		return
	}
	var settings freepi.Settings
	if err := yaml.Unmarshal(raw, &settings); err != nil {
		return
	}
	// Unmarshal leaves unset keys at zero, and SetSettings fills them with
	// protocol defaults. Host-only keys (enabled/priority) are ignored.
	freepi.SetSettings(settings)
}
