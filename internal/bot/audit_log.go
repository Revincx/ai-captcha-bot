package bot

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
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

	actionText := formatAuditActionText(loc, entry, meta, webCaptcha)
	if entry.FromCache && entry.EventType == store.AuditEventVerification {
		actionText += i18n.T(loc, i18n.KeyAuditSuffixCached)
	}
	if entry.Result != nil && entry.Result.ContentBlocked {
		actionText += i18n.T(loc, i18n.KeyAuditSuffixContentBlock)
	}
	if meta.ActionFailed {
		actionText += i18n.T(loc, i18n.KeyAuditSuffixFailed)
	}
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyAuditFieldAction), html.EscapeString(actionText))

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
