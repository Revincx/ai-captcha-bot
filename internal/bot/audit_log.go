package bot

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoapi"
	tu "github.com/mymmrac/telego/telegoutil"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

const (
	auditQueueCap       = 256
	auditSendTimeout    = 10 * time.Second
	auditMaxRetryAfter  = 5 * time.Second
)

type auditPushTask struct {
	targetChatID int64
	text         string
}

type auditDispatcher struct {
	bot    *telego.Bot
	logger *slog.Logger

	mu       sync.Mutex
	closed   bool
	ch       chan auditPushTask
	inFlight sync.WaitGroup
	done     chan struct{}
}

func newAuditDispatcher(bot *telego.Bot, logger *slog.Logger) *auditDispatcher {
	if logger == nil {
		logger = slog.Default()
	}
	d := &auditDispatcher{
		bot:    bot,
		logger: logger,
		ch:     make(chan auditPushTask, auditQueueCap),
		done:   make(chan struct{}),
	}
	go d.run()
	return d
}

func (d *auditDispatcher) run() {
	defer close(d.done)
	for task := range d.ch {
		d.send(task)
		d.inFlight.Done()
	}
}

func (d *auditDispatcher) send(task auditPushTask) {
	if d.bot == nil || task.targetChatID == 0 || task.text == "" {
		return
	}
	params := tu.Message(tu.ID(task.targetChatID), task.text).
		WithParseMode(telego.ModeHTML).
		WithLinkPreviewOptions(&telego.LinkPreviewOptions{IsDisabled: true})

	for attempt := 0; attempt < 2; attempt++ {
		sendCtx, cancel := context.WithTimeout(context.Background(), auditSendTimeout)
		_, err := d.bot.SendMessage(sendCtx, params)
		cancel()
		if err == nil {
			return
		}
		if attempt == 0 {
			var tgErr *telegoapi.Error
			if errors.As(err, &tgErr) && tgErr != nil && tgErr.ErrorCode == 429 && tgErr.Parameters != nil && tgErr.Parameters.RetryAfter > 0 {
				delay := time.Duration(tgErr.Parameters.RetryAfter) * time.Second
				if delay > auditMaxRetryAfter {
					delay = auditMaxRetryAfter
				}
				time.Sleep(delay)
				continue
			}
		}
		d.logger.Warn("audit log send failed",
			"target_chat_id", task.targetChatID,
			"err", err,
		)
		return
	}
}

func (d *auditDispatcher) Enqueue(targetChatID int64, text string) {
	if d == nil || d.bot == nil || targetChatID == 0 || text == "" {
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.inFlight.Add(1)
	select {
	case d.ch <- auditPushTask{targetChatID: targetChatID, text: text}:
		d.mu.Unlock()
	default:
		d.inFlight.Done()
		d.mu.Unlock()
		d.logger.Warn("audit log queue full; dropping message", "target_chat_id", targetChatID)
	}
}

func (d *auditDispatcher) Stop(ctx context.Context) {
	if d == nil {
		return
	}
	d.mu.Lock()
	if !d.closed {
		d.closed = true
		close(d.ch)
	}
	d.mu.Unlock()

	select {
	case <-d.done:
	case <-ctx.Done():
	}
}

func (d *auditDispatcher) waitIdle() {
	if d == nil {
		return
	}
	d.inFlight.Wait()
}

func (s *Service) ensureAuditDispatcher() *auditDispatcher {
	if s.bot == nil {
		return nil
	}
	s.auditDispOnce.Do(func() {
		s.auditDisp = newAuditDispatcher(s.bot, s.logger)
	})
	return s.auditDisp
}

func (s *Service) waitAuditIdle() {
	if s.auditDisp != nil {
		s.auditDisp.waitIdle()
	}
}

// auditEventMeta carries display-only fields for rendering pushed audit messages
// without storing extra personal data or technical details in audit_logs.
type auditEventMeta struct {
	ChatTitle        string
	UserDisplayName  string
	ActorDisplayName string
	ActionFailed     bool
	RateLimitBanSec  int
	SkipPush         bool
}

// recordAudit persists an audit entry (always generating a UUIDv7 event_id) and,
// when the chat has an audit log target configured and SkipPush is false, enqueues
// a concise HTML notification for asynchronous delivery.
func (s *Service) recordAudit(ctx context.Context, groupCfg domain.GroupConfig, entry store.AuditEntry, meta auditEventMeta) string {
	if entry.EventID == "" {
		entry.EventID = store.NewAuditEventID()
	}
	if entry.EventType == "" {
		entry.EventType = store.AuditEventVerification
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	if s.store != nil && s.store.Audit != nil {
		eventID, err := s.store.Audit.Insert(ctx, entry)
		if err != nil {
			s.logger.WarnContext(ctx, "insert audit log failed",
				"chat_id", entry.ChatID,
				"user_id", entry.UserID,
				"event_type", entry.EventType,
				"action", entry.Action,
				"err", err,
			)
		} else if eventID != "" {
			entry.EventID = eventID
		}
	}

	if meta.SkipPush || s.bot == nil || groupCfg.AuditLogChatID == 0 || groupCfg.AuditLogChatID == groupCfg.ChatID {
		return entry.EventID
	}

	if strings.TrimSpace(meta.ChatTitle) == "" {
		meta.ChatTitle = s.GetGroupTitle(ctx, groupCfg.ChatID)
	}
	loc := i18n.ResolveLocale(groupCfg.BotLanguage, "")
	text := FormatAuditLogMessage(loc, entry, meta, s.isWebCaptchaEnabled())
	if disp := s.ensureAuditDispatcher(); disp != nil {
		disp.Enqueue(groupCfg.AuditLogChatID, text)
	}
	return entry.EventID
}

// FormatAuditLogMessage renders a concise localized HTML audit log message.
// AI risk scores (when present and not content-blocked) are folded inside a
// Telegram <blockquote expandable> block. Database numeric IDs, AI providers,
// model names, latency, and token counts are never included.
func FormatAuditLogMessage(loc i18n.Locale, entry store.AuditEntry, meta auditEventMeta, webCaptcha bool) string {
	var sb strings.Builder

	title := auditEventTitle(loc, entry)
	chatTitle := strings.TrimSpace(meta.ChatTitle)
	if chatTitle != "" {
		fmt.Fprintf(&sb, "%s · <b>%s</b>（<code>%d</code>）\n", title, html.EscapeString(chatTitle), entry.ChatID)
	} else {
		fmt.Fprintf(&sb, "%s · <code>%d</code>\n", title, entry.ChatID)
	}

	if entry.EventType == store.AuditEventAdminManual && (entry.ActorID != 0 || strings.TrimSpace(meta.ActorDisplayName) != "" || strings.TrimSpace(entry.ActorUsername) != "") {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyAuditFieldActor), formatAuditParty(entry.ActorID, meta.ActorDisplayName, entry.ActorUsername))
	}

	if entry.UserID != 0 || strings.TrimSpace(meta.UserDisplayName) != "" || strings.TrimSpace(entry.Username) != "" {
		fieldKey := i18n.KeyAuditFieldUser
		if entry.EventType == store.AuditEventAdminManual {
			fieldKey = i18n.KeyAuditFieldTargetUser
		}
		fmt.Fprintf(&sb, i18n.T(loc, fieldKey), formatAuditParty(entry.UserID, meta.UserDisplayName, entry.Username))
	}

	reasonText := formatAuditRejectionReason(loc, entry)

	actionText := formatAuditActionText(loc, entry, meta, webCaptcha)
	if entry.FromCache && (entry.EventType == "" || entry.EventType == store.AuditEventVerification) {
		actionText += i18n.T(loc, i18n.KeyAuditSuffixCached)
	}
	if entry.Result != nil && entry.Result.ContentBlocked && reasonText == "" {
		actionText += i18n.T(loc, i18n.KeyAuditSuffixContentBlock)
	}
	if meta.ActionFailed {
		actionText += i18n.T(loc, i18n.KeyAuditSuffixFailed)
	}
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyAuditFieldAction), html.EscapeString(actionText))
	if reasonText != "" {
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyAuditFieldReason), html.EscapeString(reasonText))
	}

	if entry.Result != nil && !entry.Result.ContentBlocked {
		if scoreBlock := formatAuditScoreBlock(loc, entry.Result); scoreBlock != "" {
			fmt.Fprintf(&sb, "<blockquote expandable>%s</blockquote>\n", scoreBlock)
		}
	}

	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyAuditFieldEventID), html.EscapeString(entry.EventID))
	return sb.String()
}

func auditEventTitle(loc i18n.Locale, entry store.AuditEntry) string {
	switch entry.EventType {
	case store.AuditEventRateLimit:
		return i18n.T(loc, i18n.KeyAuditTitleRateLimit)
	case store.AuditEventAdminManual:
		return i18n.T(loc, i18n.KeyAuditTitleAdminManual)
	case store.AuditEventPendingResolved:
		switch entry.Verdict {
		case string(domain.VerdictApprove):
			return i18n.T(loc, i18n.KeyAuditTitleCaptchaApproved)
		case "timeout":
			return i18n.T(loc, i18n.KeyAuditTitleTimeout)
		case "closed":
			return i18n.T(loc, i18n.KeyAuditTitleUserLeft)
		default:
			return i18n.T(loc, i18n.KeyAuditTitleCaptchaRejected)
		}
	default:
		switch entry.Verdict {
		case string(domain.VerdictApprove):
			return i18n.T(loc, i18n.KeyAuditTitleApproved)
		case string(domain.VerdictReject):
			return i18n.T(loc, i18n.KeyAuditTitleRejected)
		case string(domain.VerdictBorderline):
			return i18n.T(loc, i18n.KeyAuditTitleBorderline)
		case "rate_limited":
			return i18n.T(loc, i18n.KeyAuditTitleRateLimit)
		default:
			return i18n.T(loc, i18n.KeyAuditTitleError)
		}
	}
}

func formatAuditParty(userID int64, displayName, username string) string {
	name := strings.TrimSpace(displayName)
	uname := strings.TrimPrefix(strings.TrimSpace(username), "@")
	if name == "" {
		if uname != "" {
			name = "@" + uname
		} else if userID != 0 {
			name = fmt.Sprintf("%d", userID)
		} else {
			name = "-"
		}
	}
	var label string
	if userID > 0 {
		label = formatUserMention(userID, name)
	} else {
		label = html.EscapeString(name)
	}
	if uname != "" && userID > 0 {
		return fmt.Sprintf("%s (@%s · <code>%d</code>)", label, html.EscapeString(uname), userID)
	}
	if userID > 0 {
		return fmt.Sprintf("%s（<code>%d</code>）", label, userID)
	}
	return label
}

func formatAuditActionText(loc i18n.Locale, entry store.AuditEntry, meta auditEventMeta, webCaptcha bool) string {
	switch entry.Action {
	case "approve", "guard_approve", "approve_pending", "approve_pending_fallback", "guard_approve_pending":
		return i18n.T(loc, i18n.KeyAuditActApproveJR)
	case "decline", "guard_decline", "decline_pending", "guard_decline_pending":
		return i18n.T(loc, i18n.KeyAuditActDeclineJR)
	case "decline_ban", "guard_decline_ban", "decline_ban_pending", "guard_decline_ban_pending":
		return i18n.T(loc, i18n.KeyAuditActDeclineBanJR)
	case "unrestrict", "unrestrict_pending":
		return i18n.T(loc, i18n.KeyAuditActUnrestrict)
	case "kick", "kick_pending":
		return i18n.T(loc, i18n.KeyAuditActKick)
	case "ban", "ban_pending":
		return i18n.T(loc, i18n.KeyAuditActBan)
	case "mute", "mute_pending":
		return i18n.T(loc, i18n.KeyAuditActMute)
	case "web_captcha", "guard_web_captcha", "guard_fallback_dm_captcha":
		return i18n.T(loc, i18n.KeyAuditActWebCaptcha)
	case "keep_pending":
		if webCaptcha {
			return i18n.T(loc, i18n.KeyAuditActWebCaptcha)
		}
		return i18n.T(loc, i18n.KeyAuditActKeepPending)
	case "keep_pending_muted":
		if webCaptcha {
			return i18n.T(loc, i18n.KeyAuditActWebCaptcha)
		}
		return i18n.T(loc, i18n.KeyAuditActKeepPendingMuted)
	case "fail_open_approve", "guard_fail_open_approve":
		return i18n.T(loc, i18n.KeyAuditActFailOpenApprove)
	case "fail_closed_decline", "guard_fail_closed_decline":
		return i18n.T(loc, i18n.KeyAuditActFailClosedDecline)
	case "fail_open_unrestrict":
		return i18n.T(loc, i18n.KeyAuditActFailOpenUnrest)
	case "fail_closed_kick":
		return i18n.T(loc, i18n.KeyAuditActFailClosedKick)
	case "fail_closed_ban":
		return i18n.T(loc, i18n.KeyAuditActFailClosedBan)
	case "fail_closed_mute":
		return i18n.T(loc, i18n.KeyAuditActFailClosedMute)
	case "timeout_decline", "timeout_guard_decline":
		return i18n.T(loc, i18n.KeyAuditActTimeoutDecline)
	case "timeout_kick":
		return i18n.T(loc, i18n.KeyAuditActTimeoutKick)
	case "timeout_keep_pending":
		return i18n.T(loc, i18n.KeyAuditActTimeoutKeep)
	case "temp_ban":
		if meta.RateLimitBanSec > 0 {
			return i18n.T(loc, i18n.KeyAuditActTempBanDur, formatTTL(loc, meta.RateLimitBanSec))
		}
		return i18n.T(loc, i18n.KeyAuditActTempBan)
	case "rate_limit_decline":
		return i18n.T(loc, i18n.KeyAuditActRLDecline)
	case "rate_limit_kick":
		return i18n.T(loc, i18n.KeyAuditActRLKick)
	case "rate_limit_block":
		return i18n.T(loc, i18n.KeyAuditActRLBlock)
	case "ai_cap_web_captcha", "guard_ai_cap_web_captcha":
		return i18n.T(loc, i18n.KeyAuditActAICapCaptcha)
	case "ai_cap_decline":
		return i18n.T(loc, i18n.KeyAuditActAICapDecline)
	case "ai_cap_kick":
		return i18n.T(loc, i18n.KeyAuditActAICapKick)
	case "admin_btn_approve", "admin_manual_unrestrict":
		return i18n.T(loc, i18n.KeyAuditActAdminUnrestrict)
	case "admin_manual_approve":
		return i18n.T(loc, i18n.KeyAuditActAdminApprove)
	case "admin_manual_reject":
		return i18n.T(loc, i18n.KeyAuditActAdminReject)
	case "admin_btn_kick":
		return i18n.T(loc, i18n.KeyAuditActAdminKick)
	case "admin_btn_ban", "admin_manual_ban":
		return i18n.T(loc, i18n.KeyAuditActAdminBan)
	case "admin_btn_mute":
		return i18n.T(loc, i18n.KeyAuditActAdminMute)
	case "admin_invite_bypass":
		return i18n.T(loc, i18n.KeyAuditActAdminInviteBypass)
	case "member_left_pending", "timeout_already_left", "admin_btn_user_left", "user_not_in_chat":
		return i18n.T(loc, i18n.KeyAuditActUserLeft)
	case "already_unrestricted_approved", "already_banned_rejected", "already_participant_approved",
		"already_approved_reconciled", "already_rejected_reconciled", "request_already_handled",
		"already_admin_approved", "admin_btn_already_approved", "admin_btn_already_banned",
		"timeout_already_approved", "timeout_already_banned":
		return i18n.T(loc, i18n.KeyAuditActAlreadyHandled)
	default:
		return entry.Action
	}
}

func formatAuditScoreBlock(loc i18n.Locale, res *domain.EvaluationResult) string {
	var lines []string
	lines = append(lines, i18n.T(loc, i18n.KeyAuditScoreComposite, res.CompositeRisk))
	if res.Spam.Enabled {
		lines = append(lines, i18n.T(loc, i18n.KeyAuditScoreSpam, res.Spam.Score))
	}
	if res.CrawlingBot.Enabled {
		lines = append(lines, i18n.T(loc, i18n.KeyAuditScoreBot, res.CrawlingBot.Score))
	}
	if res.LanguageMatch.Enabled {
		if res.DetectedLanguage != "" {
			lines = append(lines, i18n.T(loc, i18n.KeyAuditScoreLangWithDetect, res.LanguageMatch.Score, html.EscapeString(i18n.LanguageDisplayName(loc, res.DetectedLanguage))))
		} else {
			lines = append(lines, i18n.T(loc, i18n.KeyAuditScoreLang, res.LanguageMatch.Score))
		}
	}
	if res.ProfileAuthenticity.Enabled {
		lines = append(lines, i18n.T(loc, i18n.KeyAuditScoreAuth, res.ProfileAuthenticity.Score))
	}
	if res.AvatarRisk != nil && res.AvatarRisk.Enabled {
		lines = append(lines, i18n.T(loc, i18n.KeyAuditScoreAvatar, res.AvatarRisk.Score))
	}
	if res.CustomRules != nil && res.CustomRules.Enabled {
		lines = append(lines, i18n.T(loc, i18n.KeyAuditScoreCustomRules, html.EscapeString(formatCustomRulesChoice(loc, res.CustomRules.Choice))))
	}
	return strings.Join(lines, "\n")
}

func isAuditVerificationRejection(entry store.AuditEntry) bool {
	if entry.EventType != "" && entry.EventType != store.AuditEventVerification {
		return false
	}
	switch entry.Verdict {
	case string(domain.VerdictReject):
		return true
	case string(domain.VerdictBorderline):
		switch entry.Action {
		case "decline", "guard_decline", "decline_ban", "guard_decline_ban", "kick", "ban", "mute":
			return true
		}
	case string(FallbackReasonTimeout), string(FallbackReasonAPIError):
		switch entry.Action {
		case "fail_closed_decline", "guard_fail_closed_decline",
			"fail_closed_kick", "fail_closed_ban", "fail_closed_mute":
			return true
		}
	}
	return false
}

// formatAuditRejectionReason formats the direct localized rejection reason(s) for
// rejected verification events so admins can see which metric triggered rejection
// without expanding the collapsed score block or exposing raw internal reason keys.
func formatAuditRejectionReason(loc i18n.Locale, entry store.AuditEntry) string {
	if !isAuditVerificationRejection(entry) {
		return ""
	}
	switch entry.Verdict {
	case string(FallbackReasonTimeout):
		return i18n.T(loc, i18n.KeyAuditReasonTimeout)
	case string(FallbackReasonAPIError):
		return i18n.T(loc, i18n.KeyAuditReasonAPIError)
	}
	res := entry.Result
	if res == nil {
		return ""
	}
	if res.ContentBlocked {
		return i18n.T(loc, i18n.KeyAuditReasonContentBlock)
	}

	parts := make([]string, 0, len(res.Reasons)+1)
	seen := make(map[string]struct{}, len(res.Reasons)+1)
	addPart := func(s string) {
		if s == "" {
			return
		}
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		parts = append(parts, s)
	}

	hasBorderlineReason := false
	for _, raw := range res.Reasons {
		formatted, isBorderline := formatSingleAuditReason(loc, strings.TrimSpace(raw), res)
		if formatted != "" {
			addPart(formatted)
			if isBorderline {
				hasBorderlineReason = true
			}
		}
	}

	if entry.Verdict == string(domain.VerdictBorderline) && !hasBorderlineReason {
		if res.OverallRiskChoice == "suspicious" {
			addPart(i18n.T(loc, i18n.KeyAuditReasonSuspicious))
		} else {
			addPart(i18n.T(loc, i18n.KeyAuditReasonBorderPolicy))
		}
	}

	if len(parts) == 0 && res.CustomRules != nil && res.CustomRules.Enabled &&
		domain.NormalizeCustomRulesChoice(string(res.CustomRules.Choice)) == domain.CustomRulesReject {
		addPart(i18n.T(loc, i18n.KeyAuditReasonCustomRules))
	}

	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, i18n.T(loc, i18n.KeyAuditReasonSep))
}

func formatSingleAuditReason(loc i18n.Locale, raw string, res *domain.EvaluationResult) (string, bool) {
	if raw == "" {
		return "", false
	}
	switch {
	case strings.HasPrefix(raw, "input_blocked_by_safety_filter="):
		return i18n.T(loc, i18n.KeyAuditReasonContentBlock), false
	case strings.HasPrefix(raw, "custom_rules=reject"):
		return i18n.T(loc, i18n.KeyAuditReasonCustomRules), false
	case strings.HasPrefix(raw, "spam_score"):
		score, hasScore, thr, ok := parseAuditScoreThreshold("spam_score", raw)
		if !ok {
			return "", false
		}
		if !hasScore && res != nil && res.Spam.Enabled {
			score, hasScore = res.Spam.Score, true
		}
		if hasScore {
			return i18n.T(loc, i18n.KeyAuditReasonSpam, score, thr), false
		}
		return i18n.T(loc, i18n.KeyAuditReasonSpamThr, thr), false
	case strings.HasPrefix(raw, "crawling_bot_score"):
		score, hasScore, thr, ok := parseAuditScoreThreshold("crawling_bot_score", raw)
		if !ok {
			return "", false
		}
		if !hasScore && res != nil && res.CrawlingBot.Enabled {
			score, hasScore = res.CrawlingBot.Score, true
		}
		if hasScore {
			return i18n.T(loc, i18n.KeyAuditReasonBot, score, thr), false
		}
		return i18n.T(loc, i18n.KeyAuditReasonBotThr, thr), false
	case strings.HasPrefix(raw, "language_mismatch"):
		mainPart, metaPart := splitAuditReasonMeta(raw)
		score, hasScore, thr, ok := parseAuditScoreThreshold("language_mismatch", mainPart)
		if !ok {
			return "", false
		}
		if !hasScore && res != nil && res.LanguageMatch.Enabled {
			score = 1.0 - res.LanguageMatch.Score
			if score < 0 {
				score = 0
			} else if score > 1 {
				score = 1
			}
			hasScore = true
		}
		if !hasScore {
			return "", false
		}
		detected, allowed := parseAuditLanguageMeta(metaPart)
		if detected == "" && res != nil {
			detected = strings.TrimSpace(res.DetectedLanguage)
		}
		var detectedLabel string
		if detected != "" {
			detectedLabel = i18n.LanguageDisplayName(loc, detected)
		}
		var allowedLabels []string
		for _, code := range allowed {
			allowedLabels = append(allowedLabels, i18n.LanguageDisplayName(loc, code))
		}
		allowedText := strings.Join(allowedLabels, "/")
		switch {
		case detectedLabel != "" && allowedText != "":
			return i18n.T(loc, i18n.KeyAuditReasonLangFull, detectedLabel, allowedText, score, thr), false
		case detectedLabel != "":
			return i18n.T(loc, i18n.KeyAuditReasonLangDetected, detectedLabel, score, thr), false
		default:
			return i18n.T(loc, i18n.KeyAuditReasonLang, score, thr), false
		}
	case strings.HasPrefix(raw, "avatar_risk="):
		mainPart, metaPart := splitAuditReasonMeta(raw)
		valStr := strings.TrimSpace(strings.TrimPrefix(mainPart, "avatar_risk="))
		score, ok := parseFiniteFloat(valStr)
		if !ok {
			return "", false
		}
		if strings.EqualFold(strings.TrimSpace(metaPart), "high") {
			return i18n.T(loc, i18n.KeyAuditReasonAvatarHigh, score), false
		}
		return i18n.T(loc, i18n.KeyAuditReasonAvatarElev, score), false
	case strings.HasPrefix(raw, "composite_risk"):
		score, hasScore, thr, ok := parseAuditScoreThreshold("composite_risk", raw)
		if !ok {
			return "", false
		}
		if !hasScore && res != nil {
			score, hasScore = res.CompositeRisk, true
		}
		if hasScore {
			return i18n.T(loc, i18n.KeyAuditReasonComposite, score, thr), false
		}
		return i18n.T(loc, i18n.KeyAuditReasonCompositeThr, thr), false
	case strings.HasPrefix(raw, "borderline_risk"):
		score, hasScore, thr, ok := parseAuditScoreThreshold("borderline_risk", raw)
		if !ok {
			return "", false
		}
		if !hasScore && res != nil {
			score, hasScore = res.CompositeRisk, true
		}
		if hasScore && score < thr && res != nil && res.OverallRiskChoice == "suspicious" {
			return i18n.T(loc, i18n.KeyAuditReasonSuspicious), true
		}
		if hasScore {
			return i18n.T(loc, i18n.KeyAuditReasonBorderline, score, thr), true
		}
		return i18n.T(loc, i18n.KeyAuditReasonBorderPolicy), true
	default:
		return "", false
	}
}

func splitAuditReasonMeta(raw string) (mainPart, metaPart string) {
	idx := strings.Index(raw, "(")
	if idx < 0 {
		return strings.TrimSpace(raw), ""
	}
	mainPart = strings.TrimSpace(raw[:idx])
	metaPart = strings.TrimSpace(raw[idx+1:])
	metaPart = strings.TrimSuffix(metaPart, ")")
	return mainPart, strings.TrimSpace(metaPart)
}

func parseAuditScoreThreshold(prefix, raw string) (score float64, hasScore bool, threshold float64, ok bool) {
	rest := strings.TrimSpace(strings.TrimPrefix(raw, prefix))
	left, right, found := strings.Cut(rest, ">=")
	if !found {
		return 0, false, 0, false
	}
	thr, validThr := parseFiniteFloat(strings.TrimSpace(right))
	if !validThr {
		return 0, false, 0, false
	}
	left = strings.TrimSpace(left)
	if left == "" {
		return 0, false, thr, true
	}
	if !strings.HasPrefix(left, "=") {
		return 0, false, 0, false
	}
	val, validVal := parseFiniteFloat(strings.TrimSpace(strings.TrimPrefix(left, "=")))
	if !validVal {
		return 0, false, 0, false
	}
	return val, true, thr, true
}

func parseAuditLanguageMeta(meta string) (detected string, allowed []string) {
	if meta == "" {
		return "", nil
	}
	work := meta
	if idx := strings.Index(work, "allowed="); idx >= 0 {
		allowedPart := strings.TrimSpace(work[idx+len("allowed="):])
		work = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(work[:idx]), ","))
		for _, item := range strings.Split(allowedPart, ",") {
			code := strings.TrimSpace(item)
			if code != "" {
				allowed = append(allowed, code)
			}
		}
	}
	if idx := strings.Index(work, "detected="); idx >= 0 {
		detected = strings.TrimSpace(work[idx+len("detected="):])
		detected = strings.TrimSuffix(detected, ",")
		detected = strings.TrimSpace(detected)
	}
	return detected, allowed
}

func parseFiniteFloat(s string) (float64, bool) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func formatAuditTargetSummary(cfg domain.GroupConfig) string {
	if cfg.AuditLogChatID == 0 {
		return ""
	}
	title := strings.TrimSpace(cfg.AuditLogChatTitle)
	uname := strings.TrimPrefix(strings.TrimSpace(cfg.AuditLogChatUsername), "@")
	switch {
	case title != "" && uname != "":
		return fmt.Sprintf("%s (@%s · %d)", html.EscapeString(title), html.EscapeString(uname), cfg.AuditLogChatID)
	case title != "":
		return fmt.Sprintf("%s (%d)", html.EscapeString(title), cfg.AuditLogChatID)
	case uname != "":
		return fmt.Sprintf("@%s (%d)", html.EscapeString(uname), cfg.AuditLogChatID)
	default:
		return fmt.Sprintf("%d", cfg.AuditLogChatID)
	}
}
