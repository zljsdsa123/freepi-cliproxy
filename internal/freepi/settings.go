package freepi

import (
	"fmt"
	"sync"
)

// ProviderName is the provider key this plugin registers with the host.
const ProviderName = "freepi"

// Defaults mirror the free-pi CLI protocol. api.freepi.ai is the OpenAI-
// compatible origin; /v1 hangs off it.
const (
	DefaultBaseURL       = "https://api.freepi.ai"
	DefaultClientVersion = "0.6.32"
	DefaultConsent       = "4"
	DefaultAdsTTLSeconds = 900
	DefaultTimeoutSec    = 25
)

// Settings is the plugin-owned configuration subtree under
// plugins.configs.freepi in the host config file.
type Settings struct {
	BaseURL         string `yaml:"base_url"`
	LoginMode       string `yaml:"login_mode"` // device | connect
	ClientVersion   string `yaml:"client_version"`
	AdsTTLSeconds   int    `yaml:"ads_ttl_seconds"`
	AdsWarmup       *bool  `yaml:"ads_warmup"`
	ModelPolicy     string `yaml:"model_policy"` // free_only | all
	AllowUnknown    bool   `yaml:"allow_unknown_models"`
	CaptureStream   *bool  `yaml:"capture_stream_usage"`
	SessionRetries  int    `yaml:"session_reset_retries"`
	AccountWaitSecs int    `yaml:"account_wait_seconds"`
	Timezone        string `yaml:"timezone"`
	Locale          string `yaml:"locale"`
	ConsentVersion  string `yaml:"consent_version"`
}

func defaultSettings() Settings {
	yes := true
	return Settings{
		BaseURL:         DefaultBaseURL,
		LoginMode:       "connect",
		ClientVersion:   DefaultClientVersion,
		AdsTTLSeconds:   DefaultAdsTTLSeconds,
		AdsWarmup:       &yes,
		ModelPolicy:     "free_only",
		CaptureStream:   &yes,
		SessionRetries:  3,
		AccountWaitSecs: DefaultTimeoutSec,
		Timezone:        "Asia/Shanghai",
		Locale:          "zh-CN",
	}
}

var (
	settingsMu sync.RWMutex
	settings   = defaultSettings()
)

// SetBaseURL is SetSettings with a base-URL sanity check, used by tests that
// point the client at a local server.
func SetBaseURL(next Settings) error {
	if next.BaseURL == "" {
		return fmt.Errorf("base URL is required")
	}
	SetSettings(next)
	return nil
}

// SetSettings replaces the active configuration, filling unset fields with the
// protocol defaults. Called on plugin.register and plugin.reconfigure.
func SetSettings(next Settings) {
	def := defaultSettings()
	if next.BaseURL == "" {
		next.BaseURL = def.BaseURL
	}
	if next.LoginMode != "connect" && next.LoginMode != "device" {
		next.LoginMode = def.LoginMode
	}
	if next.ClientVersion == "" {
		next.ClientVersion = def.ClientVersion
	}
	if next.AdsTTLSeconds <= 0 {
		next.AdsTTLSeconds = def.AdsTTLSeconds
	}
	if next.AdsWarmup == nil {
		next.AdsWarmup = def.AdsWarmup
	}
	if next.ModelPolicy != "all" {
		next.ModelPolicy = "free_only"
	}
	if next.CaptureStream == nil {
		next.CaptureStream = def.CaptureStream
	}
	if next.SessionRetries < 0 {
		next.SessionRetries = 0
	}
	if next.SessionRetries == 0 {
		next.SessionRetries = def.SessionRetries
	}
	if next.AccountWaitSecs <= 0 {
		next.AccountWaitSecs = def.AccountWaitSecs
	}
	if next.Timezone == "" {
		next.Timezone = def.Timezone
	}
	if next.Locale == "" {
		next.Locale = def.Locale
	}
	settingsMu.Lock()
	settings = next
	settingsMu.Unlock()
}

// CurrentSettings returns a copy of the active configuration.
func CurrentSettings() Settings {
	settingsMu.RLock()
	defer settingsMu.RUnlock()
	return settings
}
