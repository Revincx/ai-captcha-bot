package bot

import (
	"fmt"
	"html"
	"strings"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

func formatModeShort(loc i18n.Locale, m domain.VerificationMode) string {
	switch m {
	case domain.ModeOff:
		return i18n.T(loc, i18n.KeyModeOff)
	case domain.ModeJoinRequest:
		return i18n.T(loc, i18n.KeyModeJoinRequest)
	case domain.ModePostJoin:
		return i18n.T(loc, i18n.KeyModePostJoin)
	default:
		return string(m)
	}
}

func formatFailAction(loc i18n.Locale, a domain.FailAction) string {
	switch a {
	case domain.FailActionKick:
		return i18n.T(loc, i18n.KeyFailKick)
	case domain.FailActionBan:
		return i18n.T(loc, i18n.KeyFailBan)
	case domain.FailActionMute:
		return i18n.T(loc, i18n.KeyFailMute)
	default:
		return string(a)
	}
}

func formatBorderlineAction(loc i18n.Locale, a domain.BorderlineAction, webCaptcha bool) string {
	switch a {
	case domain.BorderlinePending:
		if webCaptcha {
			return i18n.T(loc, i18n.KeyBorderlinePendingWebCaptcha)
		}
		return i18n.T(loc, i18n.KeyBorderlinePending)
	case domain.BorderlineReject:
		return i18n.T(loc, i18n.KeyBorderlineReject)
	case domain.BorderlineApprove:
		return i18n.T(loc, i18n.KeyBorderlineApprove)
	default:
		return string(a)
	}
}

func formatErrorPolicy(loc i18n.Locale, p domain.ErrorPolicy, webCaptcha bool) string {
	switch p {
	case domain.ErrorPolicyPending:
		if webCaptcha {
			return i18n.T(loc, i18n.KeyErrorPendingWebCaptcha)
		}
		return i18n.T(loc, i18n.KeyErrorPending)
	case domain.ErrorPolicyFailOpen:
		return i18n.T(loc, i18n.KeyErrorFailOpen)
	case domain.ErrorPolicyFailClosed:
		return i18n.T(loc, i18n.KeyErrorFailClosed)
	default:
		return string(p)
	}
}

func formatBotLangSetting(loc i18n.Locale, setting string, effective i18n.Locale) string {
	parsed, ok := i18n.ParseBotLanguageSetting(setting)
	if !ok || parsed == i18n.BotLangAuto {
		return i18n.T(loc, i18n.KeyCommonAutoFmt, i18n.LocaleNativeName(effective))
	}
	return i18n.LocaleNativeName(i18n.Locale(parsed))
}

func formatTTL(loc i18n.Locale, sec int) string {
	if sec <= 0 {
		return i18n.T(loc, i18n.KeyDurationSeconds, 0)
	}
	var parts []string
	if days := sec / 86400; days > 0 {
		parts = append(parts, i18n.T(loc, i18n.KeyDurationDays, days))
		sec %= 86400
	}
	if hours := sec / 3600; hours > 0 {
		parts = append(parts, i18n.T(loc, i18n.KeyDurationHours, hours))
		sec %= 3600
	}
	if mins := sec / 60; mins > 0 {
		parts = append(parts, i18n.T(loc, i18n.KeyDurationMinutes, mins))
		sec %= 60
	}
	if sec > 0 || len(parts) == 0 {
		parts = append(parts, i18n.T(loc, i18n.KeyDurationSeconds, sec))
	}
	return strings.Join(parts, "")
}

func formatOverallRisk(loc i18n.Locale, choice string) string {
	switch strings.ToLower(strings.TrimSpace(choice)) {
	case "safe", "low":
		return i18n.T(loc, i18n.KeyRiskSafe)
	case "suspicious", "medium", "borderline":
		return i18n.T(loc, i18n.KeyRiskSuspicious)
	case "high", "high_risk", "malicious", "spam":
		return i18n.T(loc, i18n.KeyRiskHigh)
	default:
		return choice
	}
}

func formatCustomRulesChoice(loc i18n.Locale, c domain.CustomRulesChoice) string {
	switch domain.NormalizeCustomRulesChoice(string(c)) {
	case domain.CustomRulesApprove:
		return i18n.T(loc, i18n.KeyCustomRuleApprove)
	case domain.CustomRulesReject:
		return i18n.T(loc, i18n.KeyCustomRuleReject)
	default:
		return i18n.T(loc, i18n.KeyCustomRuleNoMatch)
	}
}

func formatCacheKeyMode(loc i18n.Locale, mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "user_group":
		return i18n.T(loc, i18n.KeyCacheKeyUserGroup)
	case "profile_aware":
		return i18n.T(loc, i18n.KeyCacheKeyProfileAware)
	default:
		return mode
	}
}

func formatLangs(loc i18n.Locale, langs []string) string {
	norm := domain.NormalizeLanguages(langs)
	if len(norm) == 0 {
		return i18n.T(loc, i18n.KeyCommonUnlimited)
	}
	labels := make([]string, 0, len(norm))
	for _, code := range norm {
		labels = append(labels, i18n.LanguageLabel(loc, code))
	}
	sep := ", "
	if loc == i18n.LocaleZhHans || loc == i18n.LocaleZhHant {
		sep = "、"
	}
	return html.EscapeString(strings.Join(labels, sep))
}

func formatVerdictBadge(loc i18n.Locale, v domain.Verdict, webCaptcha bool) string {
	switch v {
	case domain.VerdictApprove:
		return i18n.T(loc, i18n.KeyVerdictApprove)
	case domain.VerdictBorderline:
		if webCaptcha {
			return i18n.T(loc, i18n.KeyVerdictBorderlineWebCaptcha)
		}
		return i18n.T(loc, i18n.KeyVerdictBorderline)
	case domain.VerdictReject:
		return i18n.T(loc, i18n.KeyVerdictReject)
	default:
		return html.EscapeString(string(v))
	}
}

func scoreBar(v float64) string {
	if v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	filled := int(v*10 + 0.5)
	if filled > 10 {
		filled = 10
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", 10-filled)
}

// FormatEvaluationReport renders a localized evaluation report without exposing AI provider or model details.
func FormatEvaluationReport(loc i18n.Locale, profile domain.UserProfile, res *domain.EvaluationResult) string {
	return FormatEvaluationReportWithFallback(loc, profile, res, false)
}

// FormatEvaluationReportWithFallback renders a localized evaluation report reflecting whether Web Captcha fallback is enabled.
func FormatEvaluationReportWithFallback(loc i18n.Locale, profile domain.UserProfile, res *domain.EvaluationResult, webCaptcha bool) string {
	var sb strings.Builder
	sb.WriteString(i18n.T(loc, i18n.KeyReportEvalTitle))
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalUser), html.EscapeString(profile.DisplayName()), profile.UserID)
	if profile.Username != "" {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalUsername), html.EscapeString(profile.Username))
	}
	if profile.Bio != "" {
		bio := profile.Bio
		if len([]rune(bio)) > 120 {
			bio = string([]rune(bio)[:120]) + "…"
		}
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalBio), html.EscapeString(bio))
	}
	if profile.PersonalChat != nil {
		ch := strings.TrimSpace(profile.PersonalChat.Title)
		if profile.PersonalChat.Username != "" {
			if ch != "" {
				ch += " @" + profile.PersonalChat.Username
			} else {
				ch = "@" + profile.PersonalChat.Username
			}
		} else if ch == "" {
			ch = fmt.Sprintf("%d", profile.PersonalChat.ID)
		}
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalPersonalChat), html.EscapeString(ch))
	}
	if profile.ProfileAudioCount > 0 {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalAudios), profile.ProfileAudioCount)
	}
	if profile.ProfileGiftCount > 0 {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalGifts), profile.ProfileGiftCount)
	}
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalAvatar), profile.ProfilePhotoCount)
	if profile.Avatar != nil && len(profile.Avatar.Bytes) > 0 {
		sb.WriteString(i18n.T(loc, i18n.KeyReportEvalAvatarIn))
	}
	sb.WriteString("\n\n")

	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalVerdict), formatVerdictBadge(loc, res.Verdict, webCaptcha))
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalComp), scoreBar(res.CompositeRisk), res.CompositeRisk)

	if res.CustomRules != nil && res.CustomRules.Enabled {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalCustomR), html.EscapeString(formatCustomRulesChoice(loc, res.CustomRules.Choice)), res.CustomRules.Confidence)
	}
	if res.Spam.Enabled {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalSpam), scoreBar(res.Spam.Score), res.Spam.Score, res.Spam.Confidence)
	}
	if res.CrawlingBot.Enabled {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalBot), scoreBar(res.CrawlingBot.Score), res.CrawlingBot.Score, res.CrawlingBot.Confidence)
	}
	if res.LanguageMatch.Enabled {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalLangMat), scoreBar(res.LanguageMatch.Score), res.LanguageMatch.Score, res.LanguageMatch.Confidence)
	}
	if res.DetectedLanguage != "" {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalLangDet), html.EscapeString(i18n.LanguageDisplayName(loc, res.DetectedLanguage)), res.DetectedLanguageConfidence)
	}
	if res.ProfileAuthenticity.Enabled {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalAuth), scoreBar(res.ProfileAuthenticity.Score), res.ProfileAuthenticity.Score, res.ProfileAuthenticity.Confidence)
	}
	if res.AvatarRisk != nil && res.AvatarRisk.Enabled {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalAvatarR), scoreBar(res.AvatarRisk.Score), res.AvatarRisk.Score, res.AvatarRisk.Confidence)
	}
	if res.OverallRiskChoice != "" {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalOverall), html.EscapeString(formatOverallRisk(loc, res.OverallRiskChoice)), res.OverallRiskConfidence)
	}
	if len(res.Reasons) > 0 {
		sb.WriteString(i18n.T(loc, i18n.KeyReportEvalReasons))
		for _, r := range res.Reasons {
			fmt.Fprintf(&sb, "- <code>%s</code>\n", html.EscapeString(r))
		}
	}

	sourceLabel := i18n.T(loc, i18n.KeyReportEvalLive)
	if res.FromCache {
		sourceLabel = i18n.T(loc, i18n.KeyReportEvalCached)
	}
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportEvalMeta), sourceLabel, res.LatencyMs)
	return sb.String()
}

// FormatStatusReport renders a localized group status summary without exposing AI provider or model details.
func FormatStatusReport(loc i18n.Locale, cfg domain.GroupConfig, cacheCount, pendingCount int, stats store.AuditStats, permWarnings []string) string {
	return FormatStatusReportWithFallback(loc, cfg, cacheCount, pendingCount, stats, permWarnings, false)
}

// FormatStatusReportWithFallback renders a localized group/channel status summary reflecting whether Web Captcha fallback is enabled.
func FormatStatusReportWithFallback(loc i18n.Locale, cfg domain.GroupConfig, cacheCount, pendingCount int, stats store.AuditStats, permWarnings []string, webCaptcha bool) string {
	return FormatStatusReportWithTitleAndFallback(loc, cfg, "", cacheCount, pendingCount, stats, permWarnings, webCaptcha)
}

// FormatStatusReportWithTitleAndFallback renders a localized group/channel status summary with an optional chat title.
func FormatStatusReportWithTitleAndFallback(loc i18n.Locale, cfg domain.GroupConfig, chatTitle string, cacheCount, pendingCount int, stats store.AuditStats, permWarnings []string, webCaptcha bool) string {
	isChannel := cfg.IsChannel()
	var sb strings.Builder
	if isChannel {
		sb.WriteString(i18n.T(loc, i18n.KeyReportStatusTitleChannel))
	} else {
		sb.WriteString(i18n.T(loc, i18n.KeyReportStatusTitle))
	}
	if strings.TrimSpace(chatTitle) != "" {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusTitleLine), html.EscapeString(strings.TrimSpace(chatTitle)))
	}
	if isChannel {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusChannelID), cfg.ChatID)
	} else {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusChatID), cfg.ChatID)
	}
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusMode), formatModeShort(loc, cfg.Mode))
	if webCaptcha {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusForceCaptcha), formatBool(loc, cfg.ForceCaptcha))
		ttlSec := cfg.ChallengeTTLSec
		if ttlSec < domain.MinChallengeTTLSec {
			ttlSec = domain.DefaultChallengeTTLSec
		}
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusChallengeTTL), formatTTL(loc, ttlSec))
	}
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusRateLimit), formatBool(loc, cfg.IsRateLimitEnabled()))
	auditLogLabel := formatAuditTargetSummary(cfg)
	if auditLogLabel == "" {
		auditLogLabel = i18n.T(loc, i18n.KeyCommonNotSet)
	}
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusAuditLog), auditLogLabel)
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusBotLn), formatBotLangSetting(loc, cfg.BotLanguage, loc))
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusUsrLn), formatLangs(loc, cfg.AllowedLanguages))
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusCache), formatBool(loc, cfg.CacheEnabled), formatTTL(loc, cfg.CacheTTLSec), cacheCount)
	if webCaptcha {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusPendWebCaptcha), pendingCount)
	} else {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusPend), pendingCount)
	}
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusPolicy), formatBorderlineAction(loc, cfg.BorderlineAction, webCaptcha), formatErrorPolicy(loc, cfg.ErrorPolicy, webCaptcha))
	if !isChannel {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusFailA), formatFailAction(loc, cfg.FailAction))
	}
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusThresh),
		cfg.SpamRejectThreshold, cfg.CrawlingBotRejectThreshold, cfg.LanguageMismatchThreshold,
		cfg.CompositeRejectThreshold, cfg.BorderlineThreshold)

	if cfg.CustomRules != "" {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusRules), html.EscapeString(cfg.CustomRules))
	}

	sb.WriteString(i18n.T(loc, i18n.KeyReportStatus24h))
	hitRate := 0.0
	if stats.Total > 0 {
		hitRate = float64(stats.CacheHits) * 100 / float64(stats.Total)
	}
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusTotal),
		stats.Total, stats.Approved, stats.Rejected, stats.Borderline, stats.Errors)
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyReportStatusHit), hitRate, stats.CacheHits, stats.Total)

	if len(permWarnings) > 0 {
		fmt.Fprintf(&sb, "\n<b>%s</b>\n", i18n.T(loc, i18n.KeyPermHeader))
		for _, w := range permWarnings {
			fmt.Fprintf(&sb, "- %s\n", html.EscapeString(w))
		}
	}
	return sb.String()
}

func formatBool(loc i18n.Locale, b bool) string {
	if b {
		return i18n.T(loc, i18n.KeyCommonOn)
	}
	return i18n.T(loc, i18n.KeyCommonOff)
}

func formatDMTargetPrefix(loc i18n.Locale, target adminTarget) string {
	typeLabel := i18n.T(loc, i18n.KeyChatTypeGroup)
	if target.isChannel() {
		typeLabel = i18n.T(loc, i18n.KeyChatTypeChannel)
	}
	title := strings.TrimSpace(target.ChatTitle)
	if title == "" {
		title = fmt.Sprintf("%d", target.ChatID)
	}
	return i18n.T(loc, i18n.KeyDMConnectedHint, typeLabel, html.EscapeString(title), target.ChatID)
}
