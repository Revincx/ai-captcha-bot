package config

import (
	"strings"
	"testing"
	"time"
)

func TestParse_AllProvidersAndDefaults(t *testing.T) {
	t.Setenv("TEST_TG_TOKEN", "123:abc")
	t.Setenv("TEST_GEMINI_KEY", "g-key")
	t.Setenv("TEST_OPENAI_KEY", "oa-key")
	t.Setenv("TEST_JEV_KEY", "jev-key")

	yamlCfg := `
telegram:
  token: "${TEST_TG_TOKEN}"
ai:
  default_provider: gemini_main
  allow_group_provider_override: true
  providers:
    gemini_main:
      type: gemini
      model: gemini-decision-2
      api_key: "${TEST_GEMINI_KEY}"
    openai_main:
      type: openai
      model: gpt-6-luna
      base_url: "https://proxy.example.com/v1/decisions/"
      api_key: "${TEST_OPENAI_KEY}"
    jev_main:
      type: jev
      model: jev-1.16.0
      api_key: "${TEST_JEV_KEY}"
`
	cfg, err := Parse([]byte(yamlCfg))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if cfg.Telegram.Mode != "polling" {
		t.Fatalf("expected polling mode, got %q", cfg.Telegram.Mode)
	}
	if cfg.AI.Providers["gemini_main"].Model != "gemini-decision-2" {
		t.Fatalf("unexpected gemini model: %q", cfg.AI.Providers["gemini_main"].Model)
	}
	if cfg.AI.Providers["openai_main"].BaseURL != "https://proxy.example.com/v1/decisions" {
		t.Fatalf("expected trimmed base_url, got %q", cfg.AI.Providers["openai_main"].BaseURL)
	}
	if cfg.AI.Providers["jev_main"].Model != "jev-1.16.0" {
		t.Fatalf("unexpected jev model: %q", cfg.AI.Providers["jev_main"].Model)
	}
	if cfg.Cache.DefaultTTL != time.Hour || cfg.Cache.KeyMode != CacheKeyUserGroup {
		t.Fatalf("unexpected cache defaults: %+v", cfg.Cache)
	}
	gd := cfg.GroupDefaults()
	if gd.BorderlineAction != "pending" || gd.ErrorPolicy != "pending" {
		t.Fatalf("expected pending defaults, got borderline=%s error=%s", gd.BorderlineAction, gd.ErrorPolicy)
	}
}

func TestParse_JevAllowsArbitraryModelName(t *testing.T) {
	yamlCfg := `
telegram: { token: "t" }
ai:
  default_provider: j
  providers:
    j:
      type: jev
      model: typesafe/jev-1.13
      base_url: "https://openrouter.ai/api/v1/decisions"
      api_key: "k"
`
	cfg, err := Parse([]byte(yamlCfg))
	if err != nil {
		t.Fatalf("expected no version validation error for jev model, got %v", err)
	}
	if cfg.AI.Providers["j"].Model != "typesafe/jev-1.13" {
		t.Fatalf("unexpected model: %q", cfg.AI.Providers["j"].Model)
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
    p: { type: gemini, model: gemini-decision-2, api_key: k }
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
    p: { type: gemini, model: gemini-decision-2, api_key: k }
`,
			want: "not found in ai.providers",
		},
		{
			name: "missing model",
			yaml: `
telegram: { token: "t" }
ai:
  default_provider: p
  providers:
    p: { type: gemini, api_key: k }
`,
			want: "model is required",
		},
		{
			name: "openai missing api key",
			yaml: `
telegram: { token: "t" }
ai:
  default_provider: oa
  providers:
    oa: { type: openai, model: gpt-6-luna }
`,
			want: "api_key is required",
		},
		{
			name: "jev missing model",
			yaml: `
telegram: { token: "t" }
ai:
  default_provider: j
  providers:
    j: { type: jev, api_key: k }
`,
			want: "model is required",
		},
		{
			name: "legacy aistudio rejected",
			yaml: `
telegram: { token: "t" }
ai:
  default_provider: p
  providers:
    p: { type: aistudio, model: gemini-decision-2, api_key: k }
`,
			want: "unsupported type",
		},
		{
			name: "legacy gcp_agent_platform rejected",
			yaml: `
telegram: { token: "t" }
ai:
  default_provider: p
  providers:
    p: { type: gcp_agent_platform, model: gemini-decision-2, api_key: k }
`,
			want: "unsupported type",
		},
		{
			name: "legacy openrouter rejected",
			yaml: `
telegram: { token: "t" }
ai:
  default_provider: p
  providers:
    p: { type: openrouter, model: google/gemini-decision-2, api_key: k }
`,
			want: "unsupported type",
		},
		{
			name: "invalid base_url",
			yaml: `
telegram: { token: "t" }
ai:
  default_provider: p
  providers:
    p: { type: openai, model: gpt-6-luna, api_key: k, base_url: "ftp://bad.example.com" }
`,
			want: "base_url",
		},
		{
			name: "invalid cache key mode",
			yaml: `
telegram: { token: "t" }
ai:
  default_provider: p
  providers:
    p: { type: gemini, model: gemini-decision-2, api_key: k }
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
    p: { type: gemini, model: gemini-decision-2, api_key: k }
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
    p: { type: gemini, model: gemini-decision-2, api_key: k }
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
    p: { type: gemini, model: gemini-decision-2, api_key: k }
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
    p: { type: gemini, model: gemini-decision-2, api_key: k }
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
    p: { type: gemini, model: gemini-decision-2, api_key: k }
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

	// 5. Optional telegram.local_file_dir cleans path and supports BOT_TELEGRAM_LOCAL_FILE_DIR override.
	t.Run("local_file_dir_and_env_override", func(t *testing.T) {
		cfg, err := Parse([]byte(`telegram: { token: "t", api_url: "http://telegram-bot-api:8081", local_file_dir: "/var/lib/telegram-bot-api/" }` + baseAI))
		if err != nil {
			t.Fatalf("Parse local_file_dir: %v", err)
		}
		if cfg.Telegram.LocalFileDir != "/var/lib/telegram-bot-api" {
			t.Fatalf("expected cleaned local_file_dir, got %q", cfg.Telegram.LocalFileDir)
		}

		t.Setenv("BOT_TELEGRAM_LOCAL_FILE_DIR", "/mnt/tg-api-data/")
		cfgEnv, err := Parse([]byte(`telegram: { token: "t", local_file_dir: "/ignored" }` + baseAI))
		if err != nil {
			t.Fatalf("Parse local_file_dir env override: %v", err)
		}
		if cfgEnv.Telegram.LocalFileDir != "/mnt/tg-api-data" {
			t.Fatalf("expected env override local_file_dir, got %q", cfgEnv.Telegram.LocalFileDir)
		}
	})
}

func TestParse_RateLimitDefaultsAndValidation(t *testing.T) {
	base := `
telegram: { token: "t" }
ai:
  default_provider: p
  providers:
    p: { type: gemini, model: gemini-decision-2, api_key: k }
`
	// 1. Omitted rate_limit receives defaults (enabled=true).
	cfg, err := Parse([]byte(base))
	if err != nil {
		t.Fatalf("Parse defaults failed: %v", err)
	}
	if !cfg.RateLimit.IsEnabled() {
		t.Fatal("expected rate_limit enabled by default")
	}
	if cfg.RateLimit.Window != DefaultRateLimitWindow ||
		cfg.RateLimit.EffectiveMaxAttempts() != DefaultRateLimitMaxAttempts ||
		cfg.RateLimit.EffectiveCooldown() != DefaultRateLimitCooldown ||
		cfg.RateLimit.EffectiveRejectCooldown() != DefaultRateLimitRejectCooldown ||
		cfg.RateLimit.EffectiveBanDuration() != DefaultRateLimitBanDuration ||
		cfg.RateLimit.EffectiveMaxAIEvaluations() != DefaultRateLimitMaxAIEvaluations {
		t.Fatalf("unexpected rate_limit defaults: %+v", cfg.RateLimit)
	}
	if gd := cfg.GroupDefaults(); gd.RateLimitEnabled == nil || !*gd.RateLimitEnabled {
		t.Fatalf("expected defaults.rate_limit_enabled=true, got %v", gd.RateLimitEnabled)
	}
	cfgDefaultRLOff, err := Parse([]byte(base + "\ndefaults:\n  rate_limit_enabled: false\n"))
	if err != nil {
		t.Fatalf("Parse defaults.rate_limit_enabled=false failed: %v", err)
	}
	if gd := cfgDefaultRLOff.GroupDefaults(); gd.RateLimitEnabled == nil || *gd.RateLimitEnabled {
		t.Fatalf("expected defaults.rate_limit_enabled=false, got %v", gd.RateLimitEnabled)
	}

	// 2. Explicit ban_duration: 0s disables Telegram temp-ban without falling back to 1h.
	cfgNoBan, err := Parse([]byte(base + "\nrate_limit:\n  ban_duration: 0s\n"))
	if err != nil {
		t.Fatalf("Parse ban_duration=0s failed: %v", err)
	}
	if cfgNoBan.RateLimit.EffectiveBanDuration() != 0 {
		t.Fatalf("expected ban_duration=0, got %s", cfgNoBan.RateLimit.EffectiveBanDuration())
	}

	// 3. Explicit enabled: false skips range validation.
	if _, err := Parse([]byte(base + "\nrate_limit:\n  enabled: false\n  ban_duration: 10s\n")); err != nil {
		t.Fatalf("expected disabled rate_limit to skip validation, got %v", err)
	}

	// 4. Invalid values rejected when enabled.
	invalid := []struct {
		name string
		yaml string
		want string
	}{
		{"window too short", "\nrate_limit:\n  window: 5s\n", "rate_limit.window"},
		{"max_attempts zero", "\nrate_limit:\n  max_attempts: 0\n", "rate_limit.max_attempts"},
		{"cooldown negative", "\nrate_limit:\n  cooldown: -1s\n", "rate_limit.cooldown"},
		{"reject_cooldown negative", "\nrate_limit:\n  reject_cooldown: -1s\n", "rate_limit.reject_cooldown"},
		{"ban_duration 20s", "\nrate_limit:\n  ban_duration: 20s\n", "rate_limit.ban_duration"},
		{"ban_duration 30s", "\nrate_limit:\n  ban_duration: 30s\n", "rate_limit.ban_duration"},
		{"ban_duration 366d", "\nrate_limit:\n  ban_duration: 8784h\n", "rate_limit.ban_duration"},
		{"ban_duration negative", "\nrate_limit:\n  ban_duration: -1m\n", "rate_limit.ban_duration"},
		{"max_ai_evaluations negative", "\nrate_limit:\n  max_ai_evaluations: -1\n", "rate_limit.max_ai_evaluations"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(base + tc.yaml))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}
