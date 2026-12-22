package bot

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"
	tu "github.com/mymmrac/telego/telegoutil"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

type adminTarget struct {
	ChatID    int64
	ChatType  string
	ChatTitle string
	InPrivate bool
}

func (t adminTarget) isChannel() bool {
	return strings.EqualFold(strings.TrimSpace(t.ChatType), domain.ChatTypeChannel)
}

func (s *Service) handleStartCommand(ctx *th.Context, msg telego.Message) error {
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) > 0 && strings.HasPrefix(args[0], "cfg_") && msg.Chat.Type == telego.ChatTypePrivate {
		targetID, err := strconv.ParseInt(strings.TrimPrefix(args[0], "cfg_"), 10, 64)
		if err == nil && targetID < 0 && msg.From != nil {
			s.connectDMTarget(ctx, msg, telego.ChatID{ID: targetID})
			return nil
		}
	}

	loc := s.resolvePrivateOrChatLocale(ctx, msg.Chat.ID, msg.From)
	s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdStartWelcome))
	return nil
}

func (s *Service) handleHelpCommand(ctx *th.Context, msg telego.Message) error {
	loc := s.resolvePrivateOrChatLocale(ctx, msg.Chat.ID, msg.From)
	text := i18n.T(loc, i18n.KeyCmdHelp)
	if s.isWebCaptchaEnabled() {
		text += i18n.T(loc, i18n.KeyCmdHelpForceCaptcha)
		text += i18n.T(loc, i18n.KeyCmdHelpSetTTL)
	}
	s.replyHTML(ctx, msg, text)
	return nil
}

func (s *Service) handleSettingsCommand(ctx *th.Context, msg telego.Message) error {
	_, _, args := tu.ParseCommand(msg.Text)
	if msg.Chat.Type == telego.ChatTypePrivate {
		if len(args) > 0 {
			arg := strings.TrimSpace(args[0])
			if strings.EqualFold(arg, "disconnect") || strings.EqualFold(arg, "unlink") {
				s.disconnectDMTarget(ctx, msg)
				return nil
			}
			if strings.HasPrefix(arg, "@") && len(arg) > 1 {
				s.connectDMTarget(ctx, msg, telego.ChatID{Username: arg})
				return nil
			}
			id, err := strconv.ParseInt(arg, 10, 64)
			if err != nil || id >= 0 {
				loc := s.resolvePrivateOrChatLocale(ctx, msg.Chat.ID, msg.From)
				s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdConnectUsage))
				return nil
			}
			s.connectDMTarget(ctx, msg, telego.ChatID{ID: id})
			return nil
		}
		target, ok := s.resolveAdminTarget(ctx, msg)
		if !ok {
			return nil
		}
		cfg, err := s.getChatConfig(ctx, target.ChatID, target.ChatType)
		if err != nil {
			loc := i18n.DetectLocale(userLangCode(msg.From))
			s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
			return nil
		}
		loc := s.resolveLocale(cfg, msg.From)
		text, kb := s.renderMenuPage(ctx, cfg, "home", false, loc)
		_, _ = s.bot.SendMessage(ctx, tu.Message(tu.ID(msg.Chat.ID), text).WithParseMode(telego.ModeHTML).WithReplyMarkup(kb))
		s.logger.InfoContext(ctx, "admin opened connected settings menu in DM", "chat_id", target.ChatID, "chat_type", cfg.ChatType, "actor_id", msgActorID(msg))
		return nil
	}

	target, ok := s.resolveAdminTarget(ctx, msg)
	if !ok {
		return nil
	}
	cfg, err := s.getChatConfig(ctx, target.ChatID, target.ChatType)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	if len(args) > 0 {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdConnectDMOnly))
		return nil
	}
	text, kb := s.renderMenuPage(ctx, cfg, "home", true, loc)
	_, _ = s.bot.SendMessage(ctx, tu.Message(tu.ID(msg.Chat.ID), text).WithParseMode(telego.ModeHTML).WithReplyMarkup(kb))
	s.logger.InfoContext(ctx, "admin opened settings menu", "chat_id", target.ChatID, "chat_type", cfg.ChatType, "actor_id", msgActorID(msg))
	return nil
}

func (s *Service) connectDMTarget(ctx context.Context, msg telego.Message, targetChat telego.ChatID) {
	if msg.From == nil {
		return
	}
	fallbackLoc := s.resolvePrivateOrChatLocale(ctx, msg.Chat.ID, msg.From)
	if s.bot == nil {
		s.replyHTML(ctx, msg, i18n.T(fallbackLoc, i18n.KeyCmdConnectNotFound))
		return
	}
	chatInfo, err := s.bot.GetChat(ctx, &telego.GetChatParams{ChatID: targetChat})
	if err != nil || chatInfo == nil {
		s.logger.DebugContext(ctx, "connect DM target getChat failed", "target_id", targetChat.ID, "target_username", targetChat.Username, "actor_id", msg.From.ID, "err", err)
		s.replyHTML(ctx, msg, i18n.T(fallbackLoc, i18n.KeyCmdConnectNotFound))
		return
	}
	switch chatInfo.Type {
	case telego.ChatTypeGroup, telego.ChatTypeSupergroup, telego.ChatTypeChannel:
	default:
		s.replyHTML(ctx, msg, i18n.T(fallbackLoc, i18n.KeyCmdConnectInvalidType))
		return
	}
	s.cacheChatInfo(chatInfo.ID, chatInfo.Title, chatInfo.Description, chatInfo.Type)

	if !s.isGroupAdmin(ctx, chatInfo.ID, msg.From.ID, 0) {
		s.logger.WarnContext(ctx, "unauthorized DM connect rejected", "chat_id", chatInfo.ID, "chat_type", chatInfo.Type, "actor_id", msg.From.ID)
		s.replyHTML(ctx, msg, i18n.T(fallbackLoc, i18n.KeyAuthAdminOnlyDM))
		return
	}

	cfg, err := s.getChatConfig(ctx, chatInfo.ID, chatInfo.Type)
	if err != nil {
		s.replyHTML(ctx, msg, i18n.T(fallbackLoc, i18n.KeyCommonReadErr))
		return
	}
	if s.store != nil && s.store.Connections != nil {
		if err := s.store.Connections.Set(ctx, store.AdminConnection{
			UserID:      msg.From.ID,
			ChatID:      chatInfo.ID,
			ChatType:    chatInfo.Type,
			ChatTitle:   chatInfo.Title,
			ConnectedAt: time.Now().UTC(),
		}); err != nil {
			s.logger.WarnContext(ctx, "save admin DM connection failed", "chat_id", chatInfo.ID, "actor_id", msg.From.ID, "err", err)
			s.replyHTML(ctx, msg, i18n.T(fallbackLoc, i18n.KeyCommonSaveErr))
			return
		}
	}

	loc := s.resolveLocale(cfg, msg.From)
	text, kb := s.renderMenuPage(ctx, cfg, "home", false, loc)
	_, _ = s.bot.SendMessage(ctx, tu.Message(tu.ID(msg.Chat.ID), text).WithParseMode(telego.ModeHTML).WithReplyMarkup(kb))
	s.logger.InfoContext(ctx, "admin connected DM to chat",
		"chat_id", chatInfo.ID,
		"chat_type", chatInfo.Type,
		"chat_title", chatInfo.Title,
		"actor_id", msg.From.ID,
	)
}

func (s *Service) disconnectDMTarget(ctx context.Context, msg telego.Message) {
	loc := s.resolvePrivateOrChatLocale(ctx, msg.Chat.ID, msg.From)
	removed := false
	if msg.From != nil && s.store != nil && s.store.Connections != nil {
		var err error
		removed, err = s.store.Connections.Delete(ctx, msg.From.ID)
		if err != nil {
			s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonSaveErr))
			return
		}
	}
	if removed {
		s.logger.InfoContext(ctx, "admin disconnected DM chat session", "actor_id", msgActorID(msg))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdDisconnected))
		return
	}
	s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdNotConnected))
}

func (s *Service) handleModeCommand(ctx *th.Context, msg telego.Message) error {
	target, ok := s.resolveAdminTarget(ctx, msg)
	if !ok {
		return nil
	}
	cfg, err := s.getChatConfig(ctx, target.ChatID, target.ChatType)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	prefix := ""
	if target.InPrivate {
		prefix = formatDMTargetPrefix(loc, target)
	}
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 {
		warnings := s.checkBotPermissionsForChat(ctx, target.ChatID, cfg.IsChannel(), cfg.Mode, loc)
		var sb strings.Builder
		sb.WriteString(prefix)
		if cfg.IsChannel() {
			fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyCmdModeCurrentChannel), formatModeShort(loc, cfg.Mode))
		} else {
			fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyCmdModeCurrent), formatModeShort(loc, cfg.Mode))
		}
		if len(warnings) > 0 {
			fmt.Fprintf(&sb, "\n\n<b>%s</b>\n", i18n.T(loc, i18n.KeyPermHeader))
			for _, w := range warnings {
				fmt.Fprintf(&sb, "- %s\n", html.EscapeString(w))
			}
		}
		s.replyHTML(ctx, msg, sb.String())
		return nil
	}

	nextMode := domain.VerificationMode(strings.ToLower(strings.TrimSpace(args[0])))
	if cfg.IsChannel() && nextMode == domain.ModePostJoin {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdModeChannelNoPJ))
		return nil
	}
	if !nextMode.Valid() {
		if cfg.IsChannel() {
			s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdModeInvalidChannel))
		} else {
			s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdModeInvalid))
		}
		return nil
	}
	oldMode := cfg.Mode
	cfg, err = s.store.Groups.SetMode(ctx, cfg, nextMode)
	if err != nil {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdModeSwitchFail))
		return nil
	}
	warnings := s.checkBotPermissionsForChat(ctx, target.ChatID, cfg.IsChannel(), cfg.Mode, loc)
	s.logger.InfoContext(ctx, "chat mode changed via command",
		"chat_id", target.ChatID,
		"chat_type", cfg.ChatType,
		"actor_id", msgActorID(msg),
		"old_mode", string(oldMode),
		"new_mode", string(cfg.Mode),
		"perm_warnings", len(warnings),
	)
	var sb strings.Builder
	sb.WriteString(prefix)
	fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyCmdModeSwitched), formatModeShort(loc, cfg.Mode))
	if len(warnings) > 0 {
		fmt.Fprintf(&sb, "\n<b>%s</b>\n", i18n.T(loc, i18n.KeyPermHeader))
		for _, w := range warnings {
			fmt.Fprintf(&sb, "- %s\n", html.EscapeString(w))
		}
	}
	s.replyHTML(ctx, msg, sb.String())
	return nil
}

func (s *Service) handleForceCaptchaCommand(ctx *th.Context, msg telego.Message) error {
	target, ok := s.resolveAdminTarget(ctx, msg)
	if !ok {
		return nil
	}
	cfg, err := s.getChatConfig(ctx, target.ChatID, target.ChatType)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	prefix := ""
	if target.InPrivate {
		prefix = formatDMTargetPrefix(loc, target)
	}
	if !s.isWebCaptchaEnabled() {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdForceCaptchaUnavailable))
		return nil
	}
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdForceCaptchaCurrent, formatBool(loc, cfg.ForceCaptcha)))
		return nil
	}

	val, ok := parseOnOff(args[0])
	if !ok {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdForceCaptchaInvalid))
		return nil
	}
	cfg.ForceCaptcha = val
	if err := s.store.Groups.Save(ctx, cfg); err != nil {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCommonSaveErr))
		return nil
	}
	s.logger.InfoContext(ctx, "chat force_captcha updated via command",
		"chat_id", target.ChatID,
		"chat_type", cfg.ChatType,
		"actor_id", msgActorID(msg),
		"force_captcha", cfg.ForceCaptcha,
	)
	s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdForceCaptchaUpdated, formatBool(loc, cfg.ForceCaptcha)))
	return nil
}

func parseOnOff(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "true", "1", "yes", "enable", "enabled", "开启", "開啟":
		return true, true
	case "off", "false", "0", "no", "disable", "disabled", "关闭", "關閉":
		return false, true
	default:
		return false, false
	}
}

func (s *Service) handleSetTTLCommand(ctx *th.Context, msg telego.Message) error {
	target, ok := s.resolveAdminTarget(ctx, msg)
	if !ok {
		return nil
	}
	cfg, err := s.getChatConfig(ctx, target.ChatID, target.ChatType)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	prefix := ""
	if target.InPrivate {
		prefix = formatDMTargetPrefix(loc, target)
	}
	if !s.isWebCaptchaEnabled() {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetTTLUnavailable))
		return nil
	}

	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 {
		isGroup := msg.Chat.Type != telego.ChatTypePrivate
		text, kb := s.renderMenuPage(ctx, cfg, "sttl", isGroup, loc)
		if target.InPrivate {
			text = prefix + text
		}
		_, _ = s.bot.SendMessage(ctx, tu.Message(tu.ID(msg.Chat.ID), text).WithParseMode(telego.ModeHTML).WithReplyMarkup(kb))
		return nil
	}

	raw := strings.TrimSpace(strings.Join(args, " "))
	sec, isReset, status := domain.ParseChallengeTTL(raw)
	switch status {
	case domain.TTLParseInvalid:
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetTTLInvalid))
		return nil
	case domain.TTLParseOutOfRange:
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetTTLRange,
			formatTTL(loc, domain.MinChallengeTTLSec),
			formatTTL(loc, domain.MaxChallengeTTLSec),
		))
		return nil
	}

	if isReset {
		cfg.ChallengeTTLSec = 0
	} else {
		cfg.ChallengeTTLSec = sec
	}
	if err := s.store.Groups.Save(ctx, cfg); err != nil {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCommonSaveErr))
		return nil
	}
	effectiveSec := s.effectiveChallengeTTLSec(cfg)
	s.logger.InfoContext(ctx, "chat challenge_ttl updated via command",
		"chat_id", target.ChatID,
		"chat_type", cfg.ChatType,
		"actor_id", msgActorID(msg),
		"challenge_ttl_sec", cfg.ChallengeTTLSec,
		"effective_ttl_sec", effectiveSec,
	)
	if isReset {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetTTLReset, formatTTL(loc, effectiveSec)))
	} else {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetTTLUpdated, formatTTL(loc, effectiveSec)))
	}
	return nil
}

func (s *Service) handleStatusCommand(ctx *th.Context, msg telego.Message) error {
	target, ok := s.resolveAdminTarget(ctx, msg)
	if !ok {
		return nil
	}
	cfg, err := s.getChatConfig(ctx, target.ChatID, target.ChatType)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	cacheCount := 0
	if s.cache != nil {
		cacheCount, _ = s.cache.GroupEntryCount(ctx, target.ChatID)
	}
	pendingCount, _ := s.store.Pending.CountActiveByGroup(ctx, target.ChatID)
	stats, _ := s.store.Audit.StatsSince(ctx, target.ChatID, time.Now().UTC().Add(-24*time.Hour))
	warnings := s.checkBotPermissionsForChat(ctx, target.ChatID, cfg.IsChannel(), cfg.Mode, loc)

	statusCfg := cfg
	statusCfg.ChallengeTTLSec = s.effectiveChallengeTTLSec(cfg)
	s.logger.InfoContext(ctx, "admin checked chat status", "chat_id", target.ChatID, "chat_type", cfg.ChatType, "actor_id", msgActorID(msg))
	s.replyHTML(ctx, msg, FormatStatusReportWithTitleAndFallback(loc, statusCfg, target.ChatTitle, cacheCount, pendingCount, stats, warnings, s.isWebCaptchaEnabled()))
	return nil
}

func (s *Service) handleCheckCommand(ctx *th.Context, msg telego.Message) error {
	target, ok := s.resolveAdminTarget(ctx, msg)
	if !ok {
		return nil
	}
	cfg, err := s.getChatConfig(ctx, target.ChatID, target.ChatType)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	prefix := ""
	if target.InPrivate {
		prefix = formatDMTargetPrefix(loc, target)
	}
	if !s.isAIEnabled() {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdCheckAIDisabled))
		return nil
	}

	_, _, args := tu.ParseCommand(msg.Text)
	targetUser, errKey := s.resolveCheckTarget(ctx, target.ChatID, msg, args)
	if errKey != "" {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, errKey))
		return nil
	}

	profile := s.collectUserProfile(ctx, target.ChatID, targetUser, nil, "manual_check", cfg.EnableAvatarImage)
	res, err := s.evaluator.Evaluate(ctx, cfg, profile, false)
	if err != nil {
		s.logger.WarnContext(ctx, "manual user check failed",
			"chat_id", target.ChatID,
			"actor_id", msgActorID(msg),
			"target_user_id", targetUser.ID,
			"err", err,
		)
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdCheckFailed))
		return nil
	}
	s.logger.InfoContext(ctx, "admin ran manual user check",
		"chat_id", target.ChatID,
		"actor_id", msgActorID(msg),
		"target_user_id", targetUser.ID,
		"verdict", string(res.Verdict),
		"composite_risk", res.CompositeRisk,
		"from_cache", res.FromCache,
	)
	s.replyHTML(ctx, msg, prefix+FormatEvaluationReportWithFallback(loc, profile, res, s.isWebCaptchaEnabled()))
	return nil
}

// isTelegramSystemUser reports synthetic Telegram placeholder accounts used for channel posts
// and anonymous group admins (Telegram=777000, GroupAnonymousBot=1087968824, Channel_Bot=136817688).
func isTelegramSystemUser(userID int64) bool {
	switch userID {
	case 777000, 1087968824, 136817688:
		return true
	default:
		return false
	}
}

func hasResolvableUserIdentity(firstName, username string) bool {
	return strings.TrimSpace(firstName) != "" || strings.TrimSpace(username) != ""
}

// resolveCheckTarget validates and resolves the target Telegram user for /check.
// It rejects bots, channels/groups (including anonymous/linked-channel messages and negative chat IDs),
// and numeric IDs that the bot cannot resolve (e.g., unseen or non-existent users).
func (s *Service) resolveCheckTarget(ctx context.Context, chatID int64, msg telego.Message, args []string) (telego.User, i18n.Key) {
	if len(args) > 0 {
		uid, parseErr := strconv.ParseInt(args[0], 10, 64)
		if parseErr != nil {
			return telego.User{}, i18n.KeyCmdCheckUsage
		}
		if uid <= 0 || isTelegramSystemUser(uid) {
			return telego.User{}, i18n.KeyCmdCheckNotUser
		}
		if member, err := s.bot.GetChatMember(ctx, &telego.GetChatMemberParams{
			ChatID: telego.ChatID{ID: chatID},
			UserID: uid,
		}); err == nil && member != nil {
			u := member.MemberUser()
			if u.IsBot || isTelegramSystemUser(u.ID) {
				return telego.User{}, i18n.KeyCmdCheckNotUser
			}
			if u.ID > 0 && hasResolvableUserIdentity(u.FirstName, u.Username) {
				return u, ""
			}
		}
		if fullInfo, err := s.bot.GetChat(ctx, &telego.GetChatParams{
			ChatID: telego.ChatID{ID: uid},
		}); err == nil && fullInfo != nil {
			if fullInfo.Type != telego.ChatTypePrivate {
				return telego.User{}, i18n.KeyCmdCheckNotUser
			}
			if hasResolvableUserIdentity(fullInfo.FirstName, fullInfo.Username) {
				return telego.User{
					ID:        uid,
					FirstName: fullInfo.FirstName,
					LastName:  fullInfo.LastName,
					Username:  fullInfo.Username,
				}, ""
			}
		}
		return telego.User{}, i18n.KeyCmdCheckNotFound
	}

	if msg.ReplyToMessage != nil {
		reply := msg.ReplyToMessage
		if reply.SenderChat != nil || reply.From == nil {
			return telego.User{}, i18n.KeyCmdCheckNotUser
		}
		if reply.From.IsBot || isTelegramSystemUser(reply.From.ID) {
			return telego.User{}, i18n.KeyCmdCheckNotUser
		}
		if reply.From.ID <= 0 || !hasResolvableUserIdentity(reply.From.FirstName, reply.From.Username) {
			return telego.User{}, i18n.KeyCmdCheckNotFound
		}
		return *reply.From, ""
	}

	return telego.User{}, i18n.KeyCmdCheckUsage
}

func (s *Service) handleCacheCommand(ctx *th.Context, msg telego.Message) error {
	target, ok := s.resolveAdminTarget(ctx, msg)
	if !ok {
		return nil
	}
	cfg, _ := s.getChatConfig(ctx, target.ChatID, target.ChatType)
	loc := s.resolveLocale(cfg, msg.From)
	prefix := ""
	if target.InPrivate {
		prefix = formatDMTargetPrefix(loc, target)
	}
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 || strings.EqualFold(args[0], "stats") {
		count := 0
		if s.cache != nil {
			count, _ = s.cache.GroupEntryCount(ctx, target.ChatID)
		}
		keyMode := ""
		if s.cache != nil {
			keyMode = s.cache.KeyMode()
		}
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdCacheStats,
			formatBool(loc, cfg.CacheEnabled), formatTTL(loc, cfg.CacheTTLSec), html.EscapeString(formatCacheKeyMode(loc, keyMode)), count,
		))
		return nil
	}
	if strings.EqualFold(args[0], "clear") {
		if s.cache == nil {
			s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdCacheDisabled))
			return nil
		}
		if len(args) >= 2 {
			uid, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdCacheBadUserID))
				return nil
			}
			n, err := s.cache.InvalidateUser(ctx, target.ChatID, uid)
			if err != nil {
				s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdCacheClearFail))
				return nil
			}
			s.logger.InfoContext(ctx, "admin cleared cache",
				"chat_id", target.ChatID,
				"actor_id", msgActorID(msg),
				"target_user_id", uid,
				"removed", n,
			)
			s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdCacheClearedUsr, uid, n))
			return nil
		}
		n, err := s.cache.InvalidateGroup(ctx, target.ChatID)
		if err != nil {
			s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdCacheClearFail))
			return nil
		}
		s.logger.InfoContext(ctx, "admin cleared cache",
			"chat_id", target.ChatID,
			"actor_id", msgActorID(msg),
			"target_user_id", 0,
			"removed", n,
		)
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdCacheClearedGrp, n))
		return nil
	}
	s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdCacheUsage))
	return nil
}

// handleSetLangCommand configures the Bot UI display language (auto / zh-hans / zh-hant / en).
// In private DM: if connected to a group/channel, updates the connected chat (after verifying admin);
// otherwise updates the user's own private DM language.
func (s *Service) handleSetLangCommand(ctx *th.Context, msg telego.Message) error {
	targetChatID := msg.Chat.ID
	targetChatType := msg.Chat.Type
	var dmTarget adminTarget
	hasDMTarget := false

	if msg.Chat.Type == telego.ChatTypePrivate {
		if msg.From != nil && s.store != nil && s.store.Connections != nil {
			conn, found, err := s.store.Connections.Get(ctx, msg.From.ID)
			if err != nil {
				loc := i18n.DetectLocale(userLangCode(msg.From))
				s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
				return nil
			}
			if found {
				if !s.isGroupAdmin(ctx, conn.ChatID, msg.From.ID, 0) {
					loc := s.resolvePrivateOrChatLocale(ctx, conn.ChatID, msg.From)
					s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyAuthAdminOnlyDM))
					return nil
				}
				title, _, ct := s.getChatMetaFull(ctx, conn.ChatID)
				if title == "" {
					title = conn.ChatTitle
				}
				if ct == "" {
					ct = conn.ChatType
				}
				dmTarget = adminTarget{
					ChatID:    conn.ChatID,
					ChatType:  ct,
					ChatTitle: title,
					InPrivate: true,
				}
				hasDMTarget = true
				targetChatID = conn.ChatID
				targetChatType = ct
			}
		}
	} else {
		target, ok := s.resolveAdminTarget(ctx, msg)
		if !ok {
			return nil
		}
		targetChatID = target.ChatID
		targetChatType = target.ChatType
	}

	var cfg domain.GroupConfig
	var err error
	if targetChatType == telego.ChatTypePrivate {
		cfg, err = s.getGroupConfig(ctx, targetChatID)
	} else {
		cfg, err = s.getChatConfig(ctx, targetChatID, targetChatType)
	}
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 {
		isGroup := msg.Chat.Type != telego.ChatTypePrivate
		text, kb := s.renderMenuPage(ctx, cfg, "slang", isGroup, loc)
		if hasDMTarget {
			text = formatDMTargetPrefix(loc, dmTarget) + text
		}
		_, _ = s.bot.SendMessage(ctx, tu.Message(tu.ID(msg.Chat.ID), text).WithParseMode(telego.ModeHTML).WithReplyMarkup(kb))
		return nil
	}

	raw := strings.TrimSpace(strings.Join(args, " "))
	setting, ok := i18n.ParseBotLanguageSetting(raw)
	if !ok {
		prefix := ""
		if hasDMTarget {
			prefix = formatDMTargetPrefix(loc, dmTarget)
		}
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetLangInvalid))
		return nil
	}
	cfg.BotLanguage = setting
	if err := s.store.Groups.Save(ctx, cfg); err != nil {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonSaveErr))
		return nil
	}
	newLoc := s.resolveLocale(cfg, msg.From)
	prefix := ""
	if hasDMTarget {
		prefix = formatDMTargetPrefix(newLoc, dmTarget)
	}
	s.logger.InfoContext(ctx, "bot ui language updated",
		"chat_id", targetChatID,
		"actor_id", msgActorID(msg),
		"bot_language", cfg.BotLanguage,
		"effective_locale", string(newLoc),
	)
	s.replyHTML(ctx, msg, prefix+i18n.T(newLoc, i18n.KeyCmdSetLangUpdated, formatBotLangSetting(newLoc, cfg.BotLanguage, newLoc)))
	return nil
}

func (s *Service) handleSetRulesCommand(ctx *th.Context, msg telego.Message) error {
	target, ok := s.resolveAdminTarget(ctx, msg)
	if !ok {
		return nil
	}
	cfg, err := s.getChatConfig(ctx, target.ChatID, target.ChatType)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	prefix := ""
	if target.InPrivate {
		prefix = formatDMTargetPrefix(loc, target)
	}
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 {
		cur := i18n.T(loc, i18n.KeyCommonNotSet)
		if cfg.CustomRules != "" {
			cur = html.EscapeString(cfg.CustomRules)
		}
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetRulesCur, cur))
		return nil
	}
	text := strings.TrimSpace(strings.Join(args, " "))
	if strings.EqualFold(text, "clear") || strings.EqualFold(text, "off") {
		cfg.CustomRules = ""
	} else {
		if len([]rune(text)) > 600 {
			s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetRulesTooLng))
			return nil
		}
		cfg.CustomRules = text
	}
	if err := s.store.Groups.Save(ctx, cfg); err != nil {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCommonSaveErr))
		return nil
	}
	s.logger.InfoContext(ctx, "chat custom rules updated",
		"chat_id", target.ChatID,
		"chat_type", cfg.ChatType,
		"actor_id", msgActorID(msg),
		"rules_len", len([]rune(cfg.CustomRules)),
	)
	if cfg.CustomRules == "" {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetRulesClr))
	} else {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetRulesSet, html.EscapeString(cfg.CustomRules)))
	}
	return nil
}

func (s *Service) handleSetLogChannelCommand(ctx *th.Context, msg telego.Message) error {
	target, ok := s.resolveAdminTarget(ctx, msg)
	if !ok {
		return nil
	}
	cfg, err := s.getChatConfig(ctx, target.ChatID, target.ChatType)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	prefix := ""
	if target.InPrivate {
		prefix = formatDMTargetPrefix(loc, target)
	}

	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 {
		cur := formatAuditTargetSummary(cfg)
		if cur == "" {
			cur = i18n.T(loc, i18n.KeyCommonNotSet)
		}
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetLogCurrent, cur))
		return nil
	}

	raw := strings.TrimSpace(args[0])
	switch strings.ToLower(raw) {
	case "clear", "off", "none", "unset", "remove":
		oldChatID := cfg.AuditLogChatID
		cfg.AuditLogChatID = 0
		cfg.AuditLogChatUsername = ""
		cfg.AuditLogChatTitle = ""
		if err := s.store.Groups.Save(ctx, cfg); err != nil {
			s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCommonSaveErr))
			return nil
		}
		if oldChatID != 0 && s.bot != nil {
			srcTitle := strings.TrimSpace(target.ChatTitle)
			if srcTitle == "" {
				srcTitle = s.GetGroupTitle(ctx, target.ChatID)
			}
			if srcTitle == "" {
				srcTitle = fmt.Sprintf("%d", target.ChatID)
			}
			notice := i18n.T(i18n.ResolveLocale(cfg.BotLanguage, ""), i18n.KeyAuditLogUnboundNotice, html.EscapeString(srcTitle), target.ChatID)
			if _, sendErr := s.bot.SendMessage(ctx, tu.Message(tu.ID(oldChatID), notice).
				WithParseMode(telego.ModeHTML).
				WithLinkPreviewOptions(&telego.LinkPreviewOptions{IsDisabled: true})); sendErr != nil {
				s.logger.DebugContext(ctx, "send audit log unbound notice failed", "old_target_chat_id", oldChatID, "chat_id", target.ChatID, "err", sendErr)
			}
		}
		s.logger.InfoContext(ctx, "audit log chat cleared",
			"chat_id", target.ChatID,
			"actor_id", msgActorID(msg),
			"old_audit_log_chat_id", oldChatID,
		)
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetLogCleared))
		return nil
	}

	logChatID, logUsername, ok := domain.ParseAuditLogChatTarget(raw)
	if !ok {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetLogUsage))
		return nil
	}

	// Require a real non-anonymous user identity so we can verify admin rights in the target chat.
	if (msg.SenderChat != nil && msg.SenderChat.ID == msg.Chat.ID) || msg.From == nil || isTelegramSystemUser(msg.From.ID) {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetLogAnonAdmin))
		return nil
	}

	if s.bot == nil {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetLogNotFound))
		return nil
	}
	chatInfo, err := s.bot.GetChat(ctx, &telego.GetChatParams{
		ChatID: telego.ChatID{ID: logChatID, Username: logUsername},
	})
	if err != nil || chatInfo == nil {
		s.logger.DebugContext(ctx, "setlogchannel getChat failed",
			"chat_id", target.ChatID,
			"target_id", logChatID,
			"target_username", logUsername,
			"actor_id", msg.From.ID,
			"err", err,
		)
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetLogNotFound))
		return nil
	}
	switch chatInfo.Type {
	case telego.ChatTypeGroup, telego.ChatTypeSupergroup, telego.ChatTypeChannel:
	default:
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetLogBadType))
		return nil
	}
	if chatInfo.ID == target.ChatID {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetLogSameChat))
		return nil
	}
	if !s.isGroupAdmin(ctx, chatInfo.ID, msg.From.ID, 0) {
		s.logger.WarnContext(ctx, "unauthorized setlogchannel rejected: caller not admin of target chat",
			"chat_id", target.ChatID,
			"target_chat_id", chatInfo.ID,
			"actor_id", msg.From.ID,
		)
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetLogNotAdmin))
		return nil
	}

	srcTitle := strings.TrimSpace(target.ChatTitle)
	if srcTitle == "" {
		srcTitle = s.GetGroupTitle(ctx, target.ChatID)
	}
	if srcTitle == "" {
		srcTitle = fmt.Sprintf("%d", target.ChatID)
	}
	auditLoc := i18n.ResolveLocale(cfg.BotLanguage, "")
	boundNotice := i18n.T(auditLoc, i18n.KeyAuditLogBoundNotice, html.EscapeString(srcTitle), target.ChatID)
	if _, sendErr := s.bot.SendMessage(ctx, tu.Message(tu.ID(chatInfo.ID), boundNotice).
		WithParseMode(telego.ModeHTML).
		WithLinkPreviewOptions(&telego.LinkPreviewOptions{IsDisabled: true})); sendErr != nil {
		s.logger.WarnContext(ctx, "setlogchannel probe send failed",
			"chat_id", target.ChatID,
			"target_chat_id", chatInfo.ID,
			"actor_id", msg.From.ID,
			"err", sendErr,
		)
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetLogSendFail))
		return nil
	}

	oldChatID := cfg.AuditLogChatID
	cfg.AuditLogChatID = chatInfo.ID
	cfg.AuditLogChatUsername = chatInfo.Username
	cfg.AuditLogChatTitle = chatInfo.Title
	if err := s.store.Groups.Save(ctx, cfg); err != nil {
		s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCommonSaveErr))
		return nil
	}
	if oldChatID != 0 && oldChatID != chatInfo.ID {
		unboundNotice := i18n.T(auditLoc, i18n.KeyAuditLogUnboundNotice, html.EscapeString(srcTitle), target.ChatID)
		if _, sendErr := s.bot.SendMessage(ctx, tu.Message(tu.ID(oldChatID), unboundNotice).
			WithParseMode(telego.ModeHTML).
			WithLinkPreviewOptions(&telego.LinkPreviewOptions{IsDisabled: true})); sendErr != nil {
			s.logger.DebugContext(ctx, "send audit log unbound notice on rebind failed", "old_target_chat_id", oldChatID, "chat_id", target.ChatID, "err", sendErr)
		}
	}
	s.logger.InfoContext(ctx, "audit log chat updated",
		"chat_id", target.ChatID,
		"actor_id", msg.From.ID,
		"old_audit_log_chat_id", oldChatID,
		"new_audit_log_chat_id", chatInfo.ID,
		"new_audit_log_username", chatInfo.Username,
	)
	s.replyHTML(ctx, msg, prefix+i18n.T(loc, i18n.KeyCmdSetLogUpdated, formatAuditTargetSummary(cfg)))
	return nil
}

func (s *Service) resolveAdminTarget(ctx context.Context, msg telego.Message) (adminTarget, bool) {
	switch msg.Chat.Type {
	case telego.ChatTypeGroup, telego.ChatTypeSupergroup:
		var userID int64
		if msg.From != nil {
			userID = msg.From.ID
		}
		var senderChatID int64
		if msg.SenderChat != nil {
			senderChatID = msg.SenderChat.ID
		}
		if !s.isGroupAdmin(ctx, msg.Chat.ID, userID, senderChatID) {
			loc := s.resolvePrivateOrChatLocale(ctx, msg.Chat.ID, msg.From)
			s.logger.WarnContext(ctx, "unauthorized admin command rejected",
				"chat_id", msg.Chat.ID,
				"user_id", userID,
				"text", msg.Text,
			)
			s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyAuthAdminOnly))
			return adminTarget{}, false
		}
		s.cacheChatInfo(msg.Chat.ID, msg.Chat.Title, "", msg.Chat.Type)
		return adminTarget{
			ChatID:    msg.Chat.ID,
			ChatType:  msg.Chat.Type,
			ChatTitle: msg.Chat.Title,
			InPrivate: false,
		}, true

	case telego.ChatTypePrivate:
		fallbackLoc := s.resolvePrivateOrChatLocale(ctx, msg.Chat.ID, msg.From)
		if msg.From == nil || s.store == nil || s.store.Connections == nil {
			s.replyHTML(ctx, msg, i18n.T(fallbackLoc, i18n.KeyAuthGroupOrConnect))
			return adminTarget{}, false
		}
		conn, found, err := s.store.Connections.Get(ctx, msg.From.ID)
		if err != nil {
			s.replyHTML(ctx, msg, i18n.T(fallbackLoc, i18n.KeyCommonReadErr))
			return adminTarget{}, false
		}
		if !found {
			s.replyHTML(ctx, msg, i18n.T(fallbackLoc, i18n.KeyAuthGroupOrConnect))
			return adminTarget{}, false
		}
		if !s.isGroupAdmin(ctx, conn.ChatID, msg.From.ID, 0) {
			loc := s.resolvePrivateOrChatLocale(ctx, conn.ChatID, msg.From)
			s.logger.WarnContext(ctx, "unauthorized connected DM command rejected",
				"chat_id", conn.ChatID,
				"user_id", msg.From.ID,
				"text", msg.Text,
			)
			s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyAuthAdminOnlyDM))
			return adminTarget{}, false
		}
		title, _, chatType := s.getChatMetaFull(ctx, conn.ChatID)
		if title == "" {
			title = conn.ChatTitle
		}
		if chatType == "" {
			chatType = conn.ChatType
		}
		return adminTarget{
			ChatID:    conn.ChatID,
			ChatType:  chatType,
			ChatTitle: title,
			InPrivate: true,
		}, true

	default:
		return adminTarget{}, false
	}
}

func msgActorID(msg telego.Message) int64 {
	if msg.From != nil {
		return msg.From.ID
	}
	return 0
}

func userLangCode(u *telego.User) string {
	if u != nil {
		return u.LanguageCode
	}
	return ""
}

func (s *Service) replyHTML(ctx context.Context, msg telego.Message, text string) {
	_, _ = s.bot.SendMessage(ctx,
		tu.Message(tu.ID(msg.Chat.ID), text).
			WithParseMode(telego.ModeHTML).
			WithReplyParameters(&telego.ReplyParameters{MessageID: msg.MessageID}),
	)
}
