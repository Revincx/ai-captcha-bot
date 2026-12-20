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

func TestParse_WebCaptchaDefaultsAndEnv(t *testing.T) {
	t.Setenv("BOT_WEB_CAPTCHA_PUBLIC_URL", "https://cap.example.com/")
	t.Setenv("BOT_TURNSTILE_SITE_KEY", "site-key-env")
	t.Setenv("BOT_TURNSTILE_SECRET_KEY", "secret-key-env")

	yamlCfg := `
telegram: { token: "t" }
ai:
  default_provider: p
  providers:
    p: { type: aistudio, api_key: k }
web_captcha:
  enabled: true
  guard_bot_mode: true
  miniapp_short_name: "verify_app"
`
	cfg, err := Parse([]byte(yamlCfg))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if cfg.WebCaptcha.ListenAddr != ":8081" {
		t.Fatalf("unexpected listen_addr: %q", cfg.WebCaptcha.ListenAddr)
	}
	if cfg.WebCaptcha.PublicURL != "https://cap.example.com" {
		t.Fatalf("expected trimmed public_url, got %q", cfg.WebCaptcha.PublicURL)
	}
	if cfg.WebCaptcha.Turnstile.ExpectedHostname != "cap.example.com" {
		t.Fatalf("expected derived hostname cap.example.com, got %q", cfg.WebCaptcha.Turnstile.ExpectedHostname)
	}
	if cfg.WebCaptcha.Turnstile.SiteKey != "site-key-env" || cfg.WebCaptcha.Turnstile.SecretKey != "secret-key-env" {
		t.Fatalf("env overrides not applied: %+v", cfg.WebCaptcha.Turnstile)
	}
	if cfg.WebCaptcha.OnTimeout != WebCaptchaOnTimeoutReject || cfg.WebCaptcha.MaxAttempts != 5 {
		t.Fatalf("unexpected timeout/attempts defaults: %+v", cfg.WebCaptcha)
	}
	if cfg.WebCaptcha.ChallengeTTL != 5*time.Minute || cfg.WebCaptcha.InitDataMaxAge != 5*time.Minute {
		t.Fatalf("unexpected TTL defaults: %+v", cfg.WebCaptcha)
	}
}

func TestParse_WebCaptchaValidationErrors(t *testing.T) {
	base := `
telegram: { token: "t" }
ai:
  default_provider: p
  providers:
    p: { type: aistudio, api_key: k }
`
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "guard bot without enabled",
			yaml: base + `
web_captcha:
  enabled: false
  guard_bot_mode: true
`,
			want: "guard_bot_mode requires web_captcha.enabled",
		},
		{
			name: "http public_url rejected",
			yaml: base + `
web_captcha:
  enabled: true
  public_url: "http://example.com"
  turnstile: { site_key: s, secret_key: k }
`,
			want: "https://",
		},
		{
			name: "missing turnstile keys",
			yaml: base + `
web_captcha:
  enabled: true
  public_url: "https://example.com"
`,
			want: "site_key is required",
		},
		{
			name: "tls enabled missing files",
			yaml: base + `
web_captcha:
  enabled: true
  public_url: "https://example.com"
  tls: { enabled: true }
  turnstile: { site_key: s, secret_key: k }
`,
			want: "cert_file and web_captcha.tls.key_file",
		},
		{
			name: "webhook port conflict",
			yaml: `
telegram: { token: "t", mode: webhook, webhook_url: "https://tg.example.com/wh", listen_addr: ":8081" }
ai:
  default_provider: p
  providers:
    p: { type: aistudio, api_key: k }
web_captcha:
  enabled: true
  listen_addr: ":8081"
  public_url: "https://cap.example.com"
  turnstile: { site_key: s, secret_key: k }
`,
			want: "conflicts with telegram.listen_addr",
		},
		{
			name: "invalid on_timeout",
			yaml: base + `
web_captcha:
  enabled: true
  public_url: "https://example.com"
  on_timeout: "ban"
  turnstile: { site_key: s, secret_key: k }
`,
			want: "on_timeout",
		},
		{
			name: "invalid miniapp_short_name",
			yaml: base + `
web_captcha:
  enabled: true
  public_url: "https://example.com"
  miniapp_short_name: "a!"
  turnstile: { site_key: s, secret_key: k }
`,
			want: "miniapp_short_name",
		},
		{
			name: "too short challenge_ttl",
			yaml: base + `
web_captcha:
  enabled: true
  public_url: "https://example.com"
  challenge_ttl: 5s
  turnstile: { site_key: s, secret_key: k }
`,
			want: "challenge_ttl",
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

func TestParse_AIDisabledAndMutualRequirement(t *testing.T) {
	// 1. Default ai.enabled is true when omitted.
	cfgDefault, err := Parse([]byte(`
telegram: { token: "t" }
ai:
  default_provider: p
  providers:
    p: { type: aistudio, api_key: k }
`))
	if err != nil {
		t.Fatalf("Parse default ai.enabled: %v", err)
	}
	if !cfgDefault.AI.IsEnabled() {
		t.Fatal("expected ai.enabled default to be true")
	}

	// 2. Both ai.enabled=false and web_captcha.enabled=false must fail.
	_, err = Parse([]byte(`
telegram: { token: "t" }
ai:
  enabled: false
web_captcha:
  enabled: false
`))
	if err == nil || !strings.Contains(err.Error(), "at least one of ai.enabled or web_captcha.enabled") {
		t.Fatalf("expected mutual requirement error, got %v", err)
	}

	// 3. ai.enabled=false with web_captcha.enabled=true succeeds with zero AI providers configured.
	cfgWebOnly, err := Parse([]byte(`
telegram: { token: "t" }
ai:
  enabled: false
web_captcha:
  enabled: true
  public_url: "https://cap.example.com"
  turnstile:
    site_key: "site-k"
    secret_key: "sec-k"
`))
	if err != nil {
		t.Fatalf("Parse web-captcha-only config failed: %v", err)
	}
	if cfgWebOnly.AI.IsEnabled() || !cfgWebOnly.WebCaptcha.Enabled {
		t.Fatalf("unexpected flags: ai=%v web=%v", cfgWebOnly.AI.IsEnabled(), cfgWebOnly.WebCaptcha.Enabled)
	}
}

func TestParse_TelegramAPIURL(t *testing.T) {
	baseAI := `
ai:
  default_provider: p
  providers:
    p: { type: aistudio, api_key: k }
`

	// 1. Omitted api_url defaults to empty string.
	cfgEmpty, err := Parse([]byte(`telegram: { token: "t" }` + baseAI))
	if err != nil {
		t.Fatalf("Parse empty api_url: %v", err)
	}
	if cfgEmpty.Telegram.APIURL != "" {
		t.Fatalf("expected empty api_url, got %q", cfgEmpty.Telegram.APIURL)
	}

	// 2. Valid http and https URLs have trailing slashes trimmed.
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{raw: "http://127.0.0.1:8081/", want: "http://127.0.0.1:8081"},
		{raw: "https://bot-api.example.com/tg///", want: "https://bot-api.example.com/tg"},
	} {
		cfg, err := Parse([]byte(`telegram: { token: "t", api_url: "` + tc.raw + `" }` + baseAI))
		if err != nil {
			t.Fatalf("Parse(%q) failed: %v", tc.raw, err)
		}
		if cfg.Telegram.APIURL != tc.want {
			t.Fatalf("Parse(%q): expected %q, got %q", tc.raw, tc.want, cfg.Telegram.APIURL)
		}
	}

	// 3. Env override BOT_TELEGRAM_API_URL takes precedence and trims trailing slash.
	t.Run("env_override", func(t *testing.T) {
		t.Setenv("BOT_TELEGRAM_API_URL", "http://telegram-bot-api:8081/")
		cfg, err := Parse([]byte(`telegram: { token: "t", api_url: "https://ignored.example.com" }` + baseAI))
		if err != nil {
			t.Fatalf("Parse with env override: %v", err)
		}
		if cfg.Telegram.APIURL != "http://telegram-bot-api:8081" {
			t.Fatalf("expected env override api_url, got %q", cfg.Telegram.APIURL)
		}
	})

	// 4. Invalid URLs are rejected.
	invalidCases := []struct {
		name string
		raw  string
	}{
		{name: "missing scheme", raw: "127.0.0.1:8081"},
		{name: "unsupported scheme", raw: "ftp://bot-api.example.com"},
		{name: "missing host", raw: "https://"},
		{name: "contains query", raw: "http://127.0.0.1:8081?foo=bar"},
		{name: "contains fragment", raw: "https://bot-api.example.com#frag"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(`telegram: { token: "t", api_url: "` + tc.raw + `" }` + baseAI))
			if err == nil || !strings.Contains(err.Error(), "telegram.api_url") {
				t.Fatalf("expected telegram.api_url validation error for %q, got %v", tc.raw, err)
			}
		})
	}
}
