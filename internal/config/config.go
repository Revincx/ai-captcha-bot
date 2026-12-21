package config

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
)

const (
	ProviderAIStudio         = "aistudio"
	ProviderGCPAgentPlatform = "gcp_agent_platform"
	ProviderOpenRouter       = "openrouter"

	CacheKeyUserGroup    = "user_group"
	CacheKeyProfileAware = "profile_aware"

	DefaultGoogleModel     = "gemini-decision-2"
	DefaultOpenRouterModel = "google/gemini-decision-2"
	DefaultGCPLocation     = "global"

	DefaultWebCaptchaListenAddr    = ":8081"
	DefaultWebCaptchaChallengeTTL  = 5 * time.Minute
	DefaultWebCaptchaInitDataAge   = 5 * time.Minute
	DefaultWebCaptchaOnTimeout     = "reject"
	DefaultWebCaptchaMaxAttempts   = 5
	DefaultTurnstileVerifyURL      = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
	DefaultTurnstileVerifyTimeout  = 10 * time.Second
	WebCaptchaOnTimeoutReject      = "reject"
	WebCaptchaOnTimeoutKeepPending = "keep_pending"
)

var miniAppShortNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{3,32}$`)

type Config struct {
	Telegram   TelegramConfig   `yaml:"telegram"`
	AI         AIConfig         `yaml:"ai"`
	Storage    StorageConfig    `yaml:"storage"`
	Cache      CacheConfig      `yaml:"cache"`
	WebCaptcha WebCaptchaConfig `yaml:"web_captcha"`
	Defaults   DefaultsConfig   `yaml:"defaults"`
	Log        LogConfig        `yaml:"log"`
}

type WebCaptchaConfig struct {
	Enabled           bool            `yaml:"enabled"`
	ListenAddr        string          `yaml:"listen_addr"`
	PublicURL         string          `yaml:"public_url"`
	MiniAppShortName  string          `yaml:"miniapp_short_name"`
	GuardBotMode      bool            `yaml:"guard_bot_mode"`
	ChallengeTTL      time.Duration   `yaml:"challenge_ttl"`
	InitDataMaxAge    time.Duration   `yaml:"init_data_max_age"`
	OnTimeout         string          `yaml:"on_timeout"`
	MaxAttempts       int             `yaml:"max_attempts"`
	TrustProxyHeaders bool            `yaml:"trust_proxy_headers"`
	TLS               WebTLSConfig    `yaml:"tls"`
	Turnstile         TurnstileConfig `yaml:"turnstile"`
}

type WebTLSConfig struct {
	Enabled  bool   `yaml:"enabled"`
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
}

type TurnstileConfig struct {
	SiteKey           string        `yaml:"site_key"`
	SecretKey         string        `yaml:"secret_key"`
	VerifyURL         string        `yaml:"verify_url"`
	Timeout           time.Duration `yaml:"timeout"`
	ExpectedHostname  string        `yaml:"expected_hostname"`
	SkipHostnameCheck bool          `yaml:"skip_hostname_check"`
}

type TelegramConfig struct {
	Token           string        `yaml:"token"`
	APIURL          string        `yaml:"api_url"`
	Mode            string        `yaml:"mode"`
	WebhookURL      string        `yaml:"webhook_url"`
	WebhookSecret   string        `yaml:"webhook_secret"`
	ListenAddr      string        `yaml:"listen_addr"`
	DownloadTimeout time.Duration `yaml:"download_timeout"`
	MaxAvatarBytes  int64         `yaml:"max_avatar_bytes"`
	BotOwnerIDs     []int64       `yaml:"bot_owner_ids"`
}

type AIConfig struct {
	Enabled                    *bool                     `yaml:"enabled"`
	DefaultProvider            string                    `yaml:"default_provider"`
	AllowGroupProviderOverride bool                      `yaml:"allow_group_provider_override"`
	Timeout                    time.Duration             `yaml:"timeout"`
	MaxRetries                 int                       `yaml:"max_retries"`
	Providers                  map[string]ProviderConfig `yaml:"providers"`
}

// IsEnabled reports whether AI evaluation is enabled (defaults to true when omitted).
func (a AIConfig) IsEnabled() bool {
	if a.Enabled == nil {
		return true
	}
	return *a.Enabled
}

type ProviderConfig struct {
	Type            string `yaml:"type"`
	Model           string `yaml:"model"`
	BaseURL         string `yaml:"base_url"`
	APIKey          string `yaml:"api_key"`
	ProjectID       string `yaml:"project_id"`
	Location        string `yaml:"location"`
	CredentialsFile string `yaml:"credentials_file"`
	CredentialsJSON string `yaml:"credentials_json"`
	AccessToken     string `yaml:"access_token"`
	HTTPReferer     string `yaml:"http_referer"`
	AppTitle        string `yaml:"app_title"`
}

type StorageConfig struct {
	SQLitePath string `yaml:"sqlite_path"`
}

type CacheConfig struct {
	DefaultTTL       time.Duration `yaml:"default_ttl"`
	MemoryMaxEntries int           `yaml:"memory_max_entries"`
	CleanupInterval  time.Duration `yaml:"cleanup_interval"`
	KeyMode          string        `yaml:"key_mode"`
}

type DefaultsConfig struct {
	Mode                       string   `yaml:"mode"`
	ForceCaptcha               *bool    `yaml:"force_captcha"`
	EnableSpam                 *bool    `yaml:"enable_spam"`
	EnableCrawlingBot          *bool    `yaml:"enable_crawling_bot"`
	EnableLanguage             *bool    `json:"enable_language" yaml:"enable_language"`
	EnableAuthenticity         *bool    `yaml:"enable_authenticity"`
	EnableAvatarImage          *bool    `yaml:"enable_avatar_image"`
	WeightSpam                 *float64 `yaml:"weight_spam"`
	WeightCrawlingBot          *float64 `yaml:"weight_crawling_bot"`
	WeightLanguage             *float64 `yaml:"weight_language"`
	WeightAuthenticity         *float64 `yaml:"weight_authenticity"`
	SpamRejectThreshold        *float64 `yaml:"spam_reject_threshold"`
	CrawlingBotRejectThreshold *float64 `yaml:"crawling_bot_reject_threshold"`
	LanguageMismatchThreshold  *float64 `yaml:"language_mismatch_threshold"`
	CustomRulesRejectThreshold *float64 `yaml:"custom_rules_reject_threshold"`
	CompositeRejectThreshold   *float64 `yaml:"composite_reject_threshold"`
	BorderlineThreshold        *float64 `yaml:"borderline_threshold"`
	FailAction                 string   `yaml:"fail_action"`
	BorderlineAction           string   `yaml:"borderline_action"`
	ErrorPolicy                string   `yaml:"error_policy"`
	AllowedLanguages           []string `yaml:"allowed_languages"`
	BotLanguage                string   `yaml:"bot_language"`
	CacheEnabled               *bool    `yaml:"cache_enabled"`
	CacheTTLSec                *int     `yaml:"cache_ttl_sec"`
}

type LogConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// Load reads, expands environment variables, applies defaults/overrides, and validates config.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	return Parse(raw)
}

// Parse decodes YAML bytes with ${ENV} expansion and validates the resulting Config.
func Parse(raw []byte) (*Config, error) {
	expanded := os.ExpandEnv(string(raw))
	var cfg Config
	if err := yaml.Unmarshal([]byte(expanded), &cfg); err != nil {
		return nil, fmt.Errorf("parse config yaml: %w", err)
	}
	cfg.applyEnvOverrides()
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) applyEnvOverrides() {
	if v := strings.TrimSpace(os.Getenv("BOT_TELEGRAM_TOKEN")); v != "" {
		c.Telegram.Token = v
	}
	if v := strings.TrimSpace(os.Getenv("BOT_TELEGRAM_API_URL")); v != "" {
		c.Telegram.APIURL = v
	}
	if v := strings.TrimSpace(os.Getenv("BOT_AI_DEFAULT_PROVIDER")); v != "" {
		c.AI.DefaultProvider = v
	}
	if v := strings.TrimSpace(os.Getenv("BOT_SQLITE_PATH")); v != "" {
		c.Storage.SQLitePath = v
	}
	if v := strings.TrimSpace(os.Getenv("BOT_WEB_CAPTCHA_PUBLIC_URL")); v != "" {
		c.WebCaptcha.PublicURL = v
	}
	if v := strings.TrimSpace(os.Getenv("BOT_TURNSTILE_SITE_KEY")); v != "" {
		c.WebCaptcha.Turnstile.SiteKey = v
	}
	if v := strings.TrimSpace(os.Getenv("BOT_TURNSTILE_SECRET_KEY")); v != "" {
		c.WebCaptcha.Turnstile.SecretKey = v
	}
}

func (c *Config) applyDefaults() {
	c.Telegram.APIURL = strings.TrimRight(strings.TrimSpace(c.Telegram.APIURL), "/")
	if c.Telegram.Mode == "" {
		c.Telegram.Mode = "polling"
	}
	if c.Telegram.ListenAddr == "" {
		c.Telegram.ListenAddr = ":8080"
	}
	if c.Telegram.DownloadTimeout <= 0 {
		c.Telegram.DownloadTimeout = 10 * time.Second
	}
	if c.Telegram.MaxAvatarBytes <= 0 {
		c.Telegram.MaxAvatarBytes = 2 * 1024 * 1024
	}

	if c.AI.Enabled == nil {
		tr := true
		c.AI.Enabled = &tr
	}
	if c.AI.Timeout <= 0 {
		c.AI.Timeout = 15 * time.Second
	}
	if c.AI.MaxRetries < 0 {
		c.AI.MaxRetries = 0
	}
	for name, p := range c.AI.Providers {
		p.Type = strings.ToLower(strings.TrimSpace(p.Type))
		switch p.Type {
		case ProviderAIStudio:
			if p.Model == "" {
				p.Model = DefaultGoogleModel
			}
		case ProviderGCPAgentPlatform:
			if p.Model == "" {
				p.Model = DefaultGoogleModel
			}
			if p.Location == "" {
				p.Location = DefaultGCPLocation
			}
		case ProviderOpenRouter:
			if p.Model == "" {
				p.Model = DefaultOpenRouterModel
			}
		}
		c.AI.Providers[name] = p
	}

	if c.Storage.SQLitePath == "" {
		c.Storage.SQLitePath = "./data/bot.db"
	}

	if c.Cache.DefaultTTL <= 0 {
		c.Cache.DefaultTTL = time.Hour
	}
	if c.Cache.MemoryMaxEntries <= 0 {
		c.Cache.MemoryMaxEntries = 4096
	}
	if c.Cache.CleanupInterval <= 0 {
		c.Cache.CleanupInterval = 10 * time.Minute
	}
	if c.Cache.KeyMode == "" {
		c.Cache.KeyMode = CacheKeyUserGroup
	}

	c.WebCaptcha.PublicURL = strings.TrimRight(strings.TrimSpace(c.WebCaptcha.PublicURL), "/")
	c.WebCaptcha.ListenAddr = strings.TrimSpace(c.WebCaptcha.ListenAddr)
	c.WebCaptcha.MiniAppShortName = strings.TrimSpace(c.WebCaptcha.MiniAppShortName)
	if c.WebCaptcha.ListenAddr == "" {
		c.WebCaptcha.ListenAddr = DefaultWebCaptchaListenAddr
	}
	if c.WebCaptcha.ChallengeTTL <= 0 {
		c.WebCaptcha.ChallengeTTL = DefaultWebCaptchaChallengeTTL
	}
	if c.WebCaptcha.InitDataMaxAge <= 0 {
		c.WebCaptcha.InitDataMaxAge = DefaultWebCaptchaInitDataAge
	}
	c.WebCaptcha.OnTimeout = strings.ToLower(strings.TrimSpace(c.WebCaptcha.OnTimeout))
	if c.WebCaptcha.OnTimeout == "" {
		c.WebCaptcha.OnTimeout = DefaultWebCaptchaOnTimeout
	}
	if c.WebCaptcha.MaxAttempts <= 0 {
		c.WebCaptcha.MaxAttempts = DefaultWebCaptchaMaxAttempts
	}
	c.WebCaptcha.Turnstile.SiteKey = strings.TrimSpace(c.WebCaptcha.Turnstile.SiteKey)
	c.WebCaptcha.Turnstile.SecretKey = strings.TrimSpace(c.WebCaptcha.Turnstile.SecretKey)
	c.WebCaptcha.Turnstile.VerifyURL = strings.TrimSpace(c.WebCaptcha.Turnstile.VerifyURL)
	if c.WebCaptcha.Turnstile.VerifyURL == "" {
		c.WebCaptcha.Turnstile.VerifyURL = DefaultTurnstileVerifyURL
	}
	if c.WebCaptcha.Turnstile.Timeout <= 0 {
		c.WebCaptcha.Turnstile.Timeout = DefaultTurnstileVerifyTimeout
	}
	c.WebCaptcha.Turnstile.ExpectedHostname = strings.TrimSpace(c.WebCaptcha.Turnstile.ExpectedHostname)
	if c.WebCaptcha.Turnstile.ExpectedHostname == "" && !c.WebCaptcha.Turnstile.SkipHostnameCheck && c.WebCaptcha.PublicURL != "" {
		if u, err := url.Parse(c.WebCaptcha.PublicURL); err == nil && u.Hostname() != "" {
			c.WebCaptcha.Turnstile.ExpectedHostname = u.Hostname()
		}
	}

	if c.Defaults.Mode == "" {
		c.Defaults.Mode = string(domain.ModeOff)
	}
	if c.Defaults.FailAction == "" {
		c.Defaults.FailAction = string(domain.FailActionKick)
	}
	if c.Defaults.BorderlineAction == "" {
		c.Defaults.BorderlineAction = string(domain.BorderlinePending)
	}
	if c.Defaults.ErrorPolicy == "" {
		c.Defaults.ErrorPolicy = string(domain.ErrorPolicyPending)
	}
	c.Defaults.AllowedLanguages = domain.NormalizeLanguages(c.Defaults.AllowedLanguages)
	if strings.TrimSpace(c.Defaults.BotLanguage) == "" {
		c.Defaults.BotLanguage = i18n.BotLangAuto
	} else if parsed, ok := i18n.ParseBotLanguageSetting(c.Defaults.BotLanguage); ok {
		c.Defaults.BotLanguage = parsed
	}

	if c.Log.Level == "" {
		c.Log.Level = "info"
	}
	if c.Log.Format == "" {
		c.Log.Format = "text"
	}
}

// Validate checks required settings and provider definitions.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Telegram.Token) == "" {
		return fmt.Errorf("telegram.token is required")
	}
	if c.Telegram.APIURL != "" {
		u, err := url.Parse(c.Telegram.APIURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("telegram.api_url %q must be a valid http:// or https:// base URL", c.Telegram.APIURL)
		}
	}
	switch c.Telegram.Mode {
	case "polling":
	case "webhook":
		if strings.TrimSpace(c.Telegram.WebhookURL) == "" {
			return fmt.Errorf("telegram.webhook_url is required when mode is webhook")
		}
	default:
		return fmt.Errorf("telegram.mode %q must be polling or webhook", c.Telegram.Mode)
	}

	if !c.AI.IsEnabled() && !c.WebCaptcha.Enabled {
		return fmt.Errorf("at least one of ai.enabled or web_captcha.enabled must be true")
	}

	if c.AI.IsEnabled() {
		if len(c.AI.Providers) == 0 {
			return fmt.Errorf("ai.providers must contain at least one provider")
		}
		if strings.TrimSpace(c.AI.DefaultProvider) == "" {
			return fmt.Errorf("ai.default_provider is required")
		}
		if _, ok := c.AI.Providers[c.AI.DefaultProvider]; !ok {
			return fmt.Errorf("ai.default_provider %q not found in ai.providers", c.AI.DefaultProvider)
		}

		for name, p := range c.AI.Providers {
			if err := validateProvider(name, p); err != nil {
				return err
			}
		}
	}

	switch c.Cache.KeyMode {
	case CacheKeyUserGroup, CacheKeyProfileAware:
	default:
		return fmt.Errorf("cache.key_mode %q must be %q or %q", c.Cache.KeyMode, CacheKeyUserGroup, CacheKeyProfileAware)
	}

	if !domain.VerificationMode(c.Defaults.Mode).Valid() {
		return fmt.Errorf("defaults.mode %q is invalid", c.Defaults.Mode)
	}
	if !domain.FailAction(c.Defaults.FailAction).Valid() {
		return fmt.Errorf("defaults.fail_action %q is invalid", c.Defaults.FailAction)
	}
	if !domain.BorderlineAction(c.Defaults.BorderlineAction).Valid() {
		return fmt.Errorf("defaults.borderline_action %q is invalid", c.Defaults.BorderlineAction)
	}
	if !domain.ErrorPolicy(c.Defaults.ErrorPolicy).Valid() {
		return fmt.Errorf("defaults.error_policy %q is invalid", c.Defaults.ErrorPolicy)
	}
	if _, ok := i18n.ParseBotLanguageSetting(c.Defaults.BotLanguage); !ok {
		return fmt.Errorf("defaults.bot_language %q is invalid (expected auto, zh-hans, zh-hant, or en)", c.Defaults.BotLanguage)
	}

	if err := c.validateWebCaptcha(); err != nil {
		return err
	}
	return nil
}

func (c *Config) validateWebCaptcha() error {
	wc := c.WebCaptcha
	if wc.GuardBotMode && !wc.Enabled {
		return fmt.Errorf("web_captcha.guard_bot_mode requires web_captcha.enabled to be true")
	}
	if !wc.Enabled {
		return nil
	}
	if wc.PublicURL == "" {
		return fmt.Errorf("web_captcha.public_url is required when web_captcha.enabled is true")
	}
	u, err := url.Parse(wc.PublicURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return fmt.Errorf("web_captcha.public_url %q must be a valid https:// URL", wc.PublicURL)
	}
	if wc.ListenAddr == "" {
		return fmt.Errorf("web_captcha.listen_addr is required when web_captcha.enabled is true")
	}
	if c.Telegram.Mode == "webhook" && wc.ListenAddr == c.Telegram.ListenAddr {
		return fmt.Errorf("web_captcha.listen_addr %q conflicts with telegram.listen_addr", wc.ListenAddr)
	}
	if wc.Turnstile.SiteKey == "" {
		return fmt.Errorf("web_captcha.turnstile.site_key is required when web_captcha.enabled is true")
	}
	if wc.Turnstile.SecretKey == "" {
		return fmt.Errorf("web_captcha.turnstile.secret_key is required when web_captcha.enabled is true")
	}
	if wc.TLS.Enabled {
		if strings.TrimSpace(wc.TLS.CertFile) == "" || strings.TrimSpace(wc.TLS.KeyFile) == "" {
			return fmt.Errorf("web_captcha.tls.cert_file and web_captcha.tls.key_file are required when tls.enabled is true")
		}
	}
	switch wc.OnTimeout {
	case WebCaptchaOnTimeoutReject, WebCaptchaOnTimeoutKeepPending:
	default:
		return fmt.Errorf("web_captcha.on_timeout %q must be %q or %q", wc.OnTimeout, WebCaptchaOnTimeoutReject, WebCaptchaOnTimeoutKeepPending)
	}
	if wc.ChallengeTTL < 30*time.Second {
		return fmt.Errorf("web_captcha.challenge_ttl must be at least 30s")
	}
	if wc.InitDataMaxAge < 30*time.Second {
		return fmt.Errorf("web_captcha.init_data_max_age must be at least 30s")
	}
	if wc.MaxAttempts < 1 {
		return fmt.Errorf("web_captcha.max_attempts must be at least 1")
	}
	if wc.MiniAppShortName != "" && !miniAppShortNameRe.MatchString(wc.MiniAppShortName) {
		return fmt.Errorf("web_captcha.miniapp_short_name %q is invalid (expected 3-32 chars of letters, digits, _ or -)", wc.MiniAppShortName)
	}
	return nil
}

func validateProvider(name string, p ProviderConfig) error {
	switch p.Type {
	case ProviderAIStudio:
		if strings.TrimSpace(p.APIKey) == "" {
			return fmt.Errorf("ai.providers.%s (aistudio): api_key is required", name)
		}
	case ProviderGCPAgentPlatform:
		if strings.TrimSpace(p.BaseURL) == "" && strings.TrimSpace(p.ProjectID) == "" {
			return fmt.Errorf("ai.providers.%s (gcp_agent_platform): project_id or base_url is required", name)
		}
	case ProviderOpenRouter:
		if strings.TrimSpace(p.APIKey) == "" {
			return fmt.Errorf("ai.providers.%s (openrouter): api_key is required", name)
		}
	default:
		return fmt.Errorf("ai.providers.%s: unsupported type %q (expected aistudio, gcp_agent_platform, or openrouter)", name, p.Type)
	}
	return nil
}

// GroupDefaults converts YAML defaults into domain.GroupDefaults.
func (c *Config) GroupDefaults() domain.GroupDefaults {
	ttlSec := int(c.Cache.DefaultTTL.Seconds())
	if c.Defaults.CacheTTLSec != nil && *c.Defaults.CacheTTLSec > 0 {
		ttlSec = *c.Defaults.CacheTTLSec
	}
	return domain.GroupDefaults{
		Mode:                       domain.VerificationMode(c.Defaults.Mode),
		ForceCaptcha:               boolOr(c.Defaults.ForceCaptcha, false),
		EnableSpam:                 boolOr(c.Defaults.EnableSpam, true),
		EnableCrawlingBot:          boolOr(c.Defaults.EnableCrawlingBot, true),
		EnableLanguage:             boolOr(c.Defaults.EnableLanguage, true),
		EnableAuthenticity:         boolOr(c.Defaults.EnableAuthenticity, true),
		EnableAvatarImage:          boolOr(c.Defaults.EnableAvatarImage, true),
		WeightSpam:                 floatOr(c.Defaults.WeightSpam, 0.45),
		WeightCrawlingBot:          floatOr(c.Defaults.WeightCrawlingBot, 0.35),
		WeightLanguage:             floatOr(c.Defaults.WeightLanguage, 0.10),
		WeightAuthenticity:         floatOr(c.Defaults.WeightAuthenticity, 0.10),
		SpamRejectThreshold:        floatOr(c.Defaults.SpamRejectThreshold, 0.75),
		CrawlingBotRejectThreshold: floatOr(c.Defaults.CrawlingBotRejectThreshold, 0.75),
		LanguageMismatchThreshold:  floatOr(c.Defaults.LanguageMismatchThreshold, 0.85),
		CustomRulesRejectThreshold: floatOr(c.Defaults.CustomRulesRejectThreshold, domain.DefaultCustomRulesRejectThreshold),
		CompositeRejectThreshold:   floatOr(c.Defaults.CompositeRejectThreshold, 0.70),
		BorderlineThreshold:        floatOr(c.Defaults.BorderlineThreshold, 0.45),
		FailAction:                 domain.FailAction(c.Defaults.FailAction),
		BorderlineAction:           domain.BorderlineAction(c.Defaults.BorderlineAction),
		ErrorPolicy:                domain.ErrorPolicy(c.Defaults.ErrorPolicy),
		AllowedLanguages:           c.Defaults.AllowedLanguages,
		BotLanguage:                c.Defaults.BotLanguage,
		CacheEnabled:               boolOr(c.Defaults.CacheEnabled, true),
		CacheTTLSec:                ttlSec,
	}
}

func boolOr(p *bool, fallback bool) bool {
	if p == nil {
		return fallback
	}
	return *p
}

func floatOr(p *float64, fallback float64) float64 {
	if p == nil {
		return fallback
	}
	return *p
}
