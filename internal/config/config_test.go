package config

import (
	"strings"
	"testing"
	"time"
)

func TestParse_AllProvidersAndDefaults(t *testing.T) {
	t.Setenv("TEST_TG_TOKEN", "123:abc")
	t.Setenv("TEST_GEMINI_KEY", "g-key")
	t.Setenv("TEST_GCP_PROJECT", "proj-1")
	t.Setenv("TEST_OR_KEY", "or-key")

	yamlCfg := `
telegram:
  token: "${TEST_TG_TOKEN}"
ai:
  default_provider: aistudio
  allow_group_provider_override: true
  providers:
    aistudio:
      type: aistudio
      api_key: "${TEST_GEMINI_KEY}"
    gcp:
      type: gcp_agent_platform
      project_id: "${TEST_GCP_PROJECT}"
    openrouter:
      type: openrouter
      api_key: "${TEST_OR_KEY}"
`
	cfg, err := Parse([]byte(yamlCfg))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if cfg.Telegram.Mode != "polling" {
		t.Fatalf("expected polling mode, got %q", cfg.Telegram.Mode)
	}
	if cfg.AI.Providers["aistudio"].Model != DefaultGoogleModel {
		t.Fatalf("unexpected aistudio model: %q", cfg.AI.Providers["aistudio"].Model)
	}
	if cfg.AI.Providers["gcp"].Location != DefaultGCPLocation {
		t.Fatalf("unexpected gcp location: %q", cfg.AI.Providers["gcp"].Location)
	}
	if cfg.AI.Providers["openrouter"].Model != DefaultOpenRouterModel {
		t.Fatalf("unexpected openrouter model: %q", cfg.AI.Providers["openrouter"].Model)
	}
	if cfg.Cache.DefaultTTL != time.Hour || cfg.Cache.KeyMode != CacheKeyUserGroup {
		t.Fatalf("unexpected cache defaults: %+v", cfg.Cache)
	}
	gd := cfg.GroupDefaults()
	if gd.BorderlineAction != "pending" || gd.ErrorPolicy != "pending" {
		t.Fatalf("expected pending defaults, got borderline=%s error=%s", gd.BorderlineAction, gd.ErrorPolicy)
	}
}

func TestParse_ValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "missing token",
			yaml: `
ai:
  default_provider: p
  providers:
    p: { type: aistudio, api_key: k }
`,
			want: "telegram.token is required",
		},
		{
			name: "unknown default provider",
			yaml: `
telegram: { token: "t" }
ai:
  default_provider: missing
  providers:
    p: { type: aistudio, api_key: k }
`,
			want: "not found in ai.providers",
		},
		{
			name: "gcp missing project and base_url",
			yaml: `
telegram: { token: "t" }
ai:
  default_provider: gcp
  providers:
    gcp: { type: gcp_agent_platform }
`,
			want: "project_id or base_url is required",
		},
		{
			name: "openrouter missing api key",
			yaml: `
telegram: { token: "t" }
ai:
  default_provider: or
  providers:
    or: { type: openrouter }
`,
			want: "api_key is required",
		},
		{
			name: "invalid cache key mode",
			yaml: `
telegram: { token: "t" }
ai:
  default_provider: p
  providers:
    p: { type: aistudio, api_key: k }
cache:
  key_mode: bad
`,
			want: "cache.key_mode",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %q", tc.want, err.Error())
			}
		})
	}
}
