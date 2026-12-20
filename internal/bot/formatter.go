package bot

import (
	"fmt"
	"html"
	"strings"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

func formatModeShort(m domain.VerificationMode) string {
	switch m {
	case domain.ModeOff:
		return "关闭"
	case domain.ModeJoinRequest:
		return "入群申请审批"
	case domain.ModePostJoin:
		return "加入后验证"
	default:
		return string(m)
	}
}

func formatFailAction(a domain.FailAction) string {
	switch a {
	case domain.FailActionKick:
		return "踢出 (kick)"
	case domain.FailActionBan:
		return "封禁 (ban)"
	case domain.FailActionMute:
		return "禁言 (mute)"
	default:
		return string(a)
	}
}

func formatBorderlineAction(a domain.BorderlineAction) string {
	switch a {
	case domain.BorderlinePending:
		return "保持待审 (pending)"
	case domain.BorderlineReject:
		return "直接拒绝 (reject)"
	case domain.BorderlineApprove:
		return "直接放行 (approve)"
	default:
		return string(a)
	}
}

func formatErrorPolicy(p domain.ErrorPolicy) string {
	switch p {
	case domain.ErrorPolicyPending:
		return "保持待审 (pending)"
	case domain.ErrorPolicyFailOpen:
		return "故障放行 (fail_open)"
	case domain.ErrorPolicyFailClosed:
		return "故障拦截 (fail_closed)"
	default:
		return string(p)
	}
}

func formatTTL(sec int) string {
	switch {
	case sec >= 86400 && sec%86400 == 0:
		return fmt.Sprintf("%dd", sec/86400)
	case sec >= 3600 && sec%3600 == 0:
		return fmt.Sprintf("%dh", sec/3600)
	case sec >= 60 && sec%60 == 0:
		return fmt.Sprintf("%dm", sec/60)
	default:
		return fmt.Sprintf("%ds", sec)
	}
}

func formatLangs(langs []string) string {
	norm := domain.NormalizeLanguages(langs)
	if len(norm) == 0 {
		return "不限"
	}
	labels := make([]string, 0, len(norm))
	for _, code := range norm {
		labels = append(labels, domain.LanguageLabel(code))
	}
	return html.EscapeString(strings.Join(labels, ", "))
}

func formatVerdictBadge(v domain.Verdict) string {
	switch v {
	case domain.VerdictApprove:
		return "✅ 放行 (approve)"
	case domain.VerdictBorderline:
		return "🟡 待审 (borderline)"
	case domain.VerdictReject:
		return "🚫 拒绝 (reject)"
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

func FormatEvaluationReport(profile domain.UserProfile, res *domain.EvaluationResult) string {
	var sb strings.Builder
	sb.WriteString("<b>🔍 Gemini Decision 2 评估报告</b>\n")
	fmt.Fprintf(&sb, "用户: <b>%s</b> (<code>%d</code>)\n", html.EscapeString(profile.DisplayName()), profile.UserID)
	if profile.Username != "" {
		fmt.Fprintf(&sb, "用户名: @%s\n", html.EscapeString(profile.Username))
	}
	if profile.Bio != "" {
		bio := profile.Bio
		if len([]rune(bio)) > 120 {
			bio = string([]rune(bio)[:120]) + "…"
		}
		fmt.Fprintf(&sb, "简介: <i>%s</i>\n", html.EscapeString(bio))
	}
	fmt.Fprintf(&sb, "头像数量: %d", profile.ProfilePhotoCount)
	if profile.Avatar != nil && len(profile.Avatar.Bytes) > 0 {
		fmt.Fprintf(&sb, " (已送检 %s)", html.EscapeString(profile.Avatar.MIMEType))
	}
	sb.WriteString("\n\n")

	fmt.Fprintf(&sb, "结论: <b>%s</b>\n", formatVerdictBadge(res.Verdict))
	fmt.Fprintf(&sb, "综合风险: <code>%s</code> <b>%.2f</b>\n\n", scoreBar(res.CompositeRisk), res.CompositeRisk)

	if res.Spam.Enabled {
		fmt.Fprintf(&sb, "• Spam 风险: <code>%s</code> %.2f (conf %.2f)\n", scoreBar(res.Spam.Score), res.Spam.Score, res.Spam.Confidence)
	}
	if res.CrawlingBot.Enabled {
		fmt.Fprintf(&sb, "• 爬虫/Bot 风险: <code>%s</code> %.2f (conf %.2f)\n", scoreBar(res.CrawlingBot.Score), res.CrawlingBot.Score, res.CrawlingBot.Confidence)
	}
	if res.LanguageMatch.Enabled {
		fmt.Fprintf(&sb, "• 语言匹配度: <code>%s</code> %.2f (conf %.2f)\n", scoreBar(res.LanguageMatch.Score), res.LanguageMatch.Score, res.LanguageMatch.Confidence)
	}
	if res.DetectedLanguage != "" {
		fmt.Fprintf(&sb, "• 识别语言: <code>%s</code> (conf %.2f)\n", html.EscapeString(res.DetectedLanguage), res.DetectedLanguageConfidence)
	}
	if res.ProfileAuthenticity.Enabled {
		fmt.Fprintf(&sb, "• 资料真实度: <code>%s</code> %.2f (conf %.2f)\n", scoreBar(res.ProfileAuthenticity.Score), res.ProfileAuthenticity.Score, res.ProfileAuthenticity.Confidence)
	}
	if res.AvatarRisk != nil && res.AvatarRisk.Enabled {
		fmt.Fprintf(&sb, "• 头像异常概率: <code>%s</code> %.2f (conf %.2f)\n", scoreBar(res.AvatarRisk.Score), res.AvatarRisk.Score, res.AvatarRisk.Confidence)
	}
	if res.OverallRiskChoice != "" {
		fmt.Fprintf(&sb, "• 综合档位: <code>%s</code> (conf %.2f)\n", html.EscapeString(res.OverallRiskChoice), res.OverallRiskConfidence)
	}
	if len(res.Reasons) > 0 {
		sb.WriteString("\n触发原因:\n")
		for _, r := range res.Reasons {
			fmt.Fprintf(&sb, "- <code>%s</code>\n", html.EscapeString(r))
		}
	}

	cacheLabel := "实时请求"
	if res.FromCache {
		cacheLabel = "命中缓存"
	}
	fmt.Fprintf(&sb, "\nProvider: <code>%s</code> / <code>%s</code>\n", html.EscapeString(res.ProviderName), html.EscapeString(res.Model))
	fmt.Fprintf(&sb, "来源: %s | 耗时: %dms | Tokens: in=%d out=%d", cacheLabel, res.LatencyMs, res.InputTokens, res.OutputTokens)
	return sb.String()
}

func FormatStatusReport(cfg domain.GroupConfig, providerName, providerModel string, cacheCount, pendingCount int, stats store.AuditStats, permWarnings []string) string {
	var sb strings.Builder
	sb.WriteString("<b>📊 群验证状态总览</b>\n")
	fmt.Fprintf(&sb, "Chat ID: <code>%d</code>\n", cfg.ChatID)
	fmt.Fprintf(&sb, "验证模式: <b>%s</b>\n", formatModeShort(cfg.Mode))
	fmt.Fprintf(&sb, "Provider: <code>%s</code> (<code>%s</code>)\n", html.EscapeString(providerName), html.EscapeString(providerModel))
	fmt.Fprintf(&sb, "允许语言: %s\n", formatLangs(cfg.AllowedLanguages))
	fmt.Fprintf(&sb, "缓存: %v (TTL %s, 活跃 %d 条)\n", boolCN(cfg.CacheEnabled), formatTTL(cfg.CacheTTLSec), cacheCount)
	fmt.Fprintf(&sb, "待审记录: %d 条\n", pendingCount)
	fmt.Fprintf(&sb, "灰区策略: %s | API异常: %s\n", formatBorderlineAction(cfg.BorderlineAction), formatErrorPolicy(cfg.ErrorPolicy))
	fmt.Fprintf(&sb, "post_join 拒绝动作: %s\n", formatFailAction(cfg.FailAction))
	fmt.Fprintf(&sb, "阈值: spam=%.2f | bot=%.2f | lang_mismatch=%.2f | composite=%.2f | borderline=%.2f\n",
		cfg.SpamRejectThreshold, cfg.CrawlingBotRejectThreshold, cfg.LanguageMismatchThreshold,
		cfg.CompositeRejectThreshold, cfg.BorderlineThreshold)

	if cfg.CustomRules != "" {
		fmt.Fprintf(&sb, "自定义规则: <i>%s</i>\n", html.EscapeString(cfg.CustomRules))
	}

	sb.WriteString("\n<b>近 24 小时统计</b>\n")
	hitRate := 0.0
	if stats.Total > 0 {
		hitRate = float64(stats.CacheHits) * 100 / float64(stats.Total)
	}
	fmt.Fprintf(&sb, "总计: %d | ✅ %d | 🚫 %d | 🟡 %d | ⚠️ %d\n",
		stats.Total, stats.Approved, stats.Rejected, stats.Borderline, stats.Errors)
	fmt.Fprintf(&sb, "缓存命中率: %.1f%% (%d/%d)\n", hitRate, stats.CacheHits, stats.Total)

	if len(permWarnings) > 0 {
		sb.WriteString("\n<b>⚠️ 权限提醒</b>\n")
		for _, w := range permWarnings {
			fmt.Fprintf(&sb, "- %s\n", html.EscapeString(w))
		}
	}
	return sb.String()
}

func boolCN(b bool) string {
	if b {
		return "开启"
	}
	return "关闭"
}
