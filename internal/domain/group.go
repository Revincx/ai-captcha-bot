package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// VerificationMode defines the mutually exclusive verification mode for a group or channel.
type VerificationMode string

const (
	ChatTypeGroup      = "group"
	ChatTypeSupergroup = "supergroup"
	ChatTypeChannel    = "channel"
)

const (
	ModeOff         VerificationMode = "off"
	ModeJoinRequest VerificationMode = "join_request"
	ModePostJoin    VerificationMode = "post_join"
)

func (m VerificationMode) Valid() bool {
	switch m {
	case ModeOff, ModeJoinRequest, ModePostJoin:
		return true
	default:
		return false
	}
}

func (m VerificationMode) Label() string {
	switch m {
	case ModeOff:
		return "关闭 (off)"
	case ModeJoinRequest:
		return "入群申请审批 (join_request)"
	case ModePostJoin:
		return "加入后验证 (post_join)"
	default:
		return string(m)
	}
}

// FailAction defines how rejected users are handled:
// in post_join mode it applies kick/ban/mute; in join_request mode, FailActionBan
// additionally bans the user after declining the join request (never on error/timeout).
type FailAction string

const (
	FailActionKick FailAction = "kick"
	FailActionBan  FailAction = "ban"
	FailActionMute FailAction = "mute"
)

func (a FailAction) Valid() bool {
	switch a {
	case FailActionKick, FailActionBan, FailActionMute:
		return true
	default:
		return false
	}
}

// BorderlineAction defines how uncertain users are handled.
type BorderlineAction string

const (
	BorderlinePending BorderlineAction = "pending"
	BorderlineReject  BorderlineAction = "reject"
	BorderlineApprove BorderlineAction = "approve"
)

func (a BorderlineAction) Valid() bool {
	switch a {
	case BorderlinePending, BorderlineReject, BorderlineApprove:
		return true
	default:
		return false
	}
}

// ErrorPolicy defines how AI API errors or timeouts are handled.
type ErrorPolicy string

const (
	ErrorPolicyPending    ErrorPolicy = "pending"
	ErrorPolicyFailOpen   ErrorPolicy = "fail_open"
	ErrorPolicyFailClosed ErrorPolicy = "fail_closed"

	MinChallengeTTLSec     = 30
	MaxChallengeTTLSec     = 86400
	DefaultChallengeTTLSec = 300
)

func (p ErrorPolicy) Valid() bool {
	switch p {
	case ErrorPolicyPending, ErrorPolicyFailOpen, ErrorPolicyFailClosed:
		return true
	default:
		return false
	}
}

// GroupConfig holds all per-group verification settings.
// Mode is strictly mutually exclusive: a group can only use one mode at a time.
type GroupConfig struct {
	ChatID       int64            `json:"chat_id"`
	ChatType     string           `json:"chat_type,omitempty"`
	Mode            VerificationMode `json:"mode"`
	ForceCaptcha    bool             `json:"force_captcha,omitempty"`
	ChallengeTTLSec int              `json:"challenge_ttl_sec,omitempty"`
	ProviderName    string           `json:"provider_name,omitempty"`

	EnableSpam         bool `json:"enable_spam"`
	EnableCrawlingBot  bool `json:"enable_crawling_bot"`
	EnableLanguage     bool `json:"enable_language"`
	EnableAuthenticity bool `json:"enable_authenticity"`
	EnableAvatarImage  bool `json:"enable_avatar_image"`

	WeightSpam         float64 `json:"weight_spam"`
	WeightCrawlingBot  float64 `json:"weight_crawling_bot"`
	WeightLanguage     float64 `json:"weight_language"`
	WeightAuthenticity float64 `json:"weight_authenticity"`

	SpamRejectThreshold        float64 `json:"spam_reject_threshold"`
	CrawlingBotRejectThreshold float64 `json:"crawling_bot_reject_threshold"`
	LanguageMismatchThreshold  float64 `json:"language_mismatch_threshold"`
	CompositeRejectThreshold   float64 `json:"composite_reject_threshold"`
	BorderlineThreshold        float64 `json:"borderline_threshold"`

	FailAction       FailAction       `json:"fail_action"`
	BorderlineAction BorderlineAction `json:"borderline_action"`
	ErrorPolicy      ErrorPolicy      `json:"error_policy"`

	AllowedLanguages []string `json:"allowed_languages,omitempty"`
	BotLanguage      string   `json:"bot_language,omitempty"`
	GroupDescription string   `json:"group_description,omitempty"`
	CustomRules      string   `json:"custom_rules,omitempty"`

	CacheEnabled     bool  `json:"cache_enabled"`
	CacheTTLSec      int   `json:"cache_ttl_sec"`
	RateLimitEnabled *bool `json:"rate_limit_enabled,omitempty"`

	AuditLogChatID       int64  `json:"audit_log_chat_id,omitempty"`
	AuditLogChatUsername string `json:"audit_log_chat_username,omitempty"`
	AuditLogChatTitle    string `json:"audit_log_chat_title,omitempty"`

	UpdatedAt time.Time `json:"updated_at"`
}

var auditLogUsernameRe = regexp.MustCompile(`^@[A-Za-z0-9_]{4,32}$`)

// ParseAuditLogChatTarget parses a /setlogchannel argument accepting either a
// negative Telegram chat_id or a public @username.
func ParseAuditLogChatTarget(raw string) (chatID int64, username string, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, "", false
	}
	if strings.HasPrefix(s, "@") {
		if auditLogUsernameRe.MatchString(s) {
			return 0, s, true
		}
		return 0, "", false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id >= 0 {
		return 0, "", false
	}
	return id, "", true
}

// IsRateLimitEnabled reports whether per-user rate limiting is enabled for this chat.
// Legacy persisted records without the field default to true.
func (g GroupConfig) IsRateLimitEnabled() bool {
	if g.RateLimitEnabled == nil {
		return true
	}
	return *g.RateLimitEnabled
}

// SetRateLimitEnabled sets the per-group rate limiting toggle.
func (g *GroupConfig) SetRateLimitEnabled(v bool) {
	g.RateLimitEnabled = &v
}

// IsChannel reports whether this configuration belongs to a Telegram channel.
func (g GroupConfig) IsChannel() bool {
	return strings.EqualFold(strings.TrimSpace(g.ChatType), ChatTypeChannel)
}

// SupportsMode reports whether m is a valid verification mode for this chat type.
// Channels only support off and join_request (never post_join).
func (g GroupConfig) SupportsMode(m VerificationMode) bool {
	if !m.Valid() {
		return false
	}
	if g.IsChannel() {
		return m == ModeOff || m == ModeJoinRequest
	}
	return true
}

// GroupDefaults provides default field values for newly initialized group configs.
type GroupDefaults struct {
	Mode                       VerificationMode
	ForceCaptcha               bool
	ChallengeTTLSec            int
	EnableSpam                 bool
	EnableCrawlingBot          bool
	EnableLanguage             bool
	EnableAuthenticity         bool
	EnableAvatarImage          bool
	WeightSpam                 float64
	WeightCrawlingBot          float64
	WeightLanguage             float64
	WeightAuthenticity         float64
	SpamRejectThreshold        float64
	CrawlingBotRejectThreshold float64
	LanguageMismatchThreshold  float64
	CompositeRejectThreshold   float64
	BorderlineThreshold        float64
	FailAction                 FailAction
	BorderlineAction           BorderlineAction
	ErrorPolicy                ErrorPolicy
	AllowedLanguages           []string
	BotLanguage                string
	CacheEnabled               bool
	CacheTTLSec                int
	RateLimitEnabled           *bool
}

// DefaultGroupConfig constructs a GroupConfig initialized from GroupDefaults.
func DefaultGroupConfig(chatID int64, d GroupDefaults) GroupConfig {
	langs := NormalizeLanguages(d.AllowedLanguages)
	rlEnabled := true
	if d.RateLimitEnabled != nil {
		rlEnabled = *d.RateLimitEnabled
	}
	return GroupConfig{
		ChatID:                     chatID,
		Mode:                       d.Mode,
		ForceCaptcha:               d.ForceCaptcha,
		ChallengeTTLSec:            d.ChallengeTTLSec,
		EnableSpam:                 d.EnableSpam,
		EnableCrawlingBot:          d.EnableCrawlingBot,
		EnableLanguage:             d.EnableLanguage,
		EnableAuthenticity:         d.EnableAuthenticity,
		EnableAvatarImage:          d.EnableAvatarImage,
		WeightSpam:                 d.WeightSpam,
		WeightCrawlingBot:          d.WeightCrawlingBot,
		WeightLanguage:             d.WeightLanguage,
		WeightAuthenticity:         d.WeightAuthenticity,
		SpamRejectThreshold:        d.SpamRejectThreshold,
		CrawlingBotRejectThreshold: d.CrawlingBotRejectThreshold,
		LanguageMismatchThreshold:  d.LanguageMismatchThreshold,
		CompositeRejectThreshold:   d.CompositeRejectThreshold,
		BorderlineThreshold:        d.BorderlineThreshold,
		FailAction:                 d.FailAction,
		BorderlineAction:           d.BorderlineAction,
		ErrorPolicy:                d.ErrorPolicy,
		AllowedLanguages:           langs,
		BotLanguage:                d.BotLanguage,
		CacheEnabled:               d.CacheEnabled,
		CacheTTLSec:                d.CacheTTLSec,
		RateLimitEnabled:           &rlEnabled,
		UpdatedAt:                  time.Now().UTC(),
	}
}

// ApplyPreset updates risk thresholds to one of: relaxed, balanced, strict.
func (g *GroupConfig) ApplyPreset(preset string) error {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "relaxed":
		g.SpamRejectThreshold = 0.85
		g.CrawlingBotRejectThreshold = 0.85
		g.LanguageMismatchThreshold = 0.92
		g.CompositeRejectThreshold = 0.80
		g.BorderlineThreshold = 0.60
	case "balanced":
		g.SpamRejectThreshold = 0.75
		g.CrawlingBotRejectThreshold = 0.75
		g.LanguageMismatchThreshold = 0.85
		g.CompositeRejectThreshold = 0.70
		g.BorderlineThreshold = 0.45
	case "strict":
		g.SpamRejectThreshold = 0.60
		g.CrawlingBotRejectThreshold = 0.60
		g.LanguageMismatchThreshold = 0.75
		g.CompositeRejectThreshold = 0.55
		g.BorderlineThreshold = 0.35
	default:
		return fmt.Errorf("unknown preset %q (expected relaxed, balanced, or strict)", preset)
	}
	return nil
}

// PolicyFingerprint returns a stable SHA-256 hex digest of prompt-affecting policy fields.
// Threshold adjustments alone do not invalidate cached AI scores since scores are re-evaluated
// deterministically against current thresholds.
func (g GroupConfig) PolicyFingerprint() string {
	langs := NormalizeLanguages(g.AllowedLanguages)

	payload := struct {
		EnableSpam         bool     `json:"es"`
		EnableCrawlingBot  bool     `json:"eb"`
		EnableLanguage     bool     `json:"el"`
		EnableAuthenticity bool     `json:"ea"`
		EnableAvatarImage  bool     `json:"ev"`
		AllowedLanguages   []string `json:"langs"`
		GroupDescription   string   `json:"gd"`
		CustomRules        string   `json:"cr"`
	}{
		EnableSpam:         g.EnableSpam,
		EnableCrawlingBot:  g.EnableCrawlingBot,
		EnableLanguage:     g.EnableLanguage,
		EnableAuthenticity: g.EnableAuthenticity,
		EnableAvatarImage:  g.EnableAvatarImage,
		AllowedLanguages:   langs,
		GroupDescription:   strings.TrimSpace(g.GroupDescription),
		CustomRules:        strings.TrimSpace(g.CustomRules),
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ClampThreshold keeps a threshold strictly inside [0.05, 0.99].
func ClampThreshold(v float64) float64 {
	if v < 0.05 {
		return 0.05
	}
	if v > 0.99 {
		return 0.99
	}
	return float64(int(v*100+0.5)) / 100
}
