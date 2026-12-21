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
)

func (s *Service) handleStartCommand(ctx *th.Context, msg telego.Message) error {
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) > 0 && strings.HasPrefix(args[0], "cfg_") && msg.Chat.Type == telego.ChatTypePrivate {
		targetID, err := strconv.ParseInt(strings.TrimPrefix(args[0], "cfg_"), 10, 64)
		if err == nil && msg.From != nil {
			cfg, err := s.getGroupConfig(ctx, targetID)
			if err != nil {
				loc := s.resolvePrivateOrChatLocale(ctx, msg.Chat.ID, msg.From)
				s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
				return nil
			}
			loc := s.resolveLocale(cfg, msg.From)
			if !s.isGroupAdmin(ctx, targetID, msg.From.ID, 0) {
				s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyAuthAdminOnlyDM))
				return nil
			}
			text, kb := s.renderMenuPage(ctx, cfg, "home", false, loc)
			_, _ = s.bot.SendMessage(ctx, tu.Message(tu.ID(msg.Chat.ID), text).WithParseMode(telego.ModeHTML).WithReplyMarkup(kb))
			s.logger.InfoContext(ctx, "admin opened private settings via deep link", "chat_id", targetID, "actor_id", msg.From.ID)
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
	}
	s.replyHTML(ctx, msg, text)
	return nil
}

func (s *Service) handleSettingsCommand(ctx *th.Context, msg telego.Message) error {
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, err := s.getGroupConfig(ctx, msg.Chat.ID)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	isGroup := msg.Chat.Type != telego.ChatTypePrivate
	text, kb := s.renderMenuPage(ctx, cfg, "home", isGroup, loc)
	_, _ = s.bot.SendMessage(ctx, tu.Message(tu.ID(msg.Chat.ID), text).WithParseMode(telego.ModeHTML).WithReplyMarkup(kb))
	s.logger.InfoContext(ctx, "admin opened settings menu", "chat_id", msg.Chat.ID, "actor_id", msgActorID(msg))
	return nil
}

func (s *Service) handleModeCommand(ctx *th.Context, msg telego.Message) error {
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, err := s.getGroupConfig(ctx, msg.Chat.ID)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 {
		warnings := s.checkBotPermissions(ctx, msg.Chat.ID, cfg.Mode, loc)
		var sb strings.Builder
		fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyCmdModeCurrent), formatModeShort(loc, cfg.Mode))
		if len(warnings) > 0 {
			fmt.Fprintf(&sb, "\n\n<b>%s</b>\n", i18n.T(loc, i18n.KeyPermHeader))
			for _, w := range warnings {
				fmt.Fprintf(&sb, "- %s\n", html.EscapeString(w))
			}
		}
		s.replyHTML(ctx, msg, sb.String())
		return nil
	}

	target := domain.VerificationMode(strings.ToLower(strings.TrimSpace(args[0])))
	if !target.Valid() {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdModeInvalid))
		return nil
	}
	oldMode := cfg.Mode
	cfg, err = s.store.Groups.SetMode(ctx, cfg, target)
	if err != nil {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdModeSwitchFail))
		return nil
	}
	warnings := s.checkBotPermissions(ctx, msg.Chat.ID, cfg.Mode, loc)
	s.logger.InfoContext(ctx, "group mode changed via command",
		"chat_id", msg.Chat.ID,
		"actor_id", msgActorID(msg),
		"old_mode", string(oldMode),
		"new_mode", string(cfg.Mode),
		"perm_warnings", len(warnings),
	)
	var sb strings.Builder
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
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, err := s.getGroupConfig(ctx, msg.Chat.ID)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	if !s.isWebCaptchaEnabled() {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdForceCaptchaUnavailable))
		return nil
	}
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdForceCaptchaCurrent, formatBool(loc, cfg.ForceCaptcha)))
		return nil
	}

	val, ok := parseOnOff(args[0])
	if !ok {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdForceCaptchaInvalid))
		return nil
	}
	cfg.ForceCaptcha = val
	if err := s.store.Groups.Save(ctx, cfg); err != nil {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonSaveErr))
		return nil
	}
	s.logger.InfoContext(ctx, "group force_captcha updated via command",
		"chat_id", msg.Chat.ID,
		"actor_id", msgActorID(msg),
		"force_captcha", cfg.ForceCaptcha,
	)
	s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdForceCaptchaUpdated, formatBool(loc, cfg.ForceCaptcha)))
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

func (s *Service) handleStatusCommand(ctx *th.Context, msg telego.Message) error {
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, err := s.getGroupConfig(ctx, msg.Chat.ID)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	cacheCount := 0
	if s.cache != nil {
		cacheCount, _ = s.cache.GroupEntryCount(ctx, msg.Chat.ID)
	}
	pendingCount, _ := s.store.Pending.CountActiveByGroup(ctx, msg.Chat.ID)
	stats, _ := s.store.Audit.StatsSince(ctx, msg.Chat.ID, time.Now().UTC().Add(-24*time.Hour))
	warnings := s.checkBotPermissions(ctx, msg.Chat.ID, cfg.Mode, loc)

	s.logger.InfoContext(ctx, "admin checked group status", "chat_id", msg.Chat.ID, "actor_id", msgActorID(msg))
	s.replyHTML(ctx, msg, FormatStatusReportWithFallback(loc, cfg, cacheCount, pendingCount, stats, warnings, s.isWebCaptchaEnabled()))
	return nil
}

func (s *Service) handleCheckCommand(ctx *th.Context, msg telego.Message) error {
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, err := s.getGroupConfig(ctx, msg.Chat.ID)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	if !s.isAIEnabled() {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdCheckAIDisabled))
		return nil
	}

	_, _, args := tu.ParseCommand(msg.Text)
	targetUser, errKey := s.resolveCheckTarget(ctx, msg.Chat.ID, msg, args)
	if errKey != "" {
		s.replyHTML(ctx, msg, i18n.T(loc, errKey))
		return nil
	}

	profile := s.collectUserProfile(ctx, msg.Chat.ID, targetUser, nil, "manual_check", cfg.EnableAvatarImage)
	res, err := s.evaluator.Evaluate(ctx, cfg, profile, false)
	if err != nil {
		s.logger.WarnContext(ctx, "manual user check failed",
			"chat_id", msg.Chat.ID,
			"actor_id", msgActorID(msg),
			"target_user_id", targetUser.ID,
			"err", err,
		)
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdCheckFailed))
		return nil
	}
	s.logger.InfoContext(ctx, "admin ran manual user check",
		"chat_id", msg.Chat.ID,
		"actor_id", msgActorID(msg),
		"target_user_id", targetUser.ID,
		"verdict", string(res.Verdict),
		"composite_risk", res.CompositeRisk,
		"from_cache", res.FromCache,
	)
	s.replyHTML(ctx, msg, FormatEvaluationReportWithFallback(loc, profile, res, s.isWebCaptchaEnabled()))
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
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, _ := s.getGroupConfig(ctx, msg.Chat.ID)
	loc := s.resolveLocale(cfg, msg.From)
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 || strings.EqualFold(args[0], "stats") {
		count := 0
		if s.cache != nil {
			count, _ = s.cache.GroupEntryCount(ctx, msg.Chat.ID)
		}
		keyMode := ""
		if s.cache != nil {
			keyMode = s.cache.KeyMode()
		}
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdCacheStats,
			formatBool(loc, cfg.CacheEnabled), formatTTL(loc, cfg.CacheTTLSec), html.EscapeString(formatCacheKeyMode(loc, keyMode)), count,
		))
		return nil
	}
	if strings.EqualFold(args[0], "clear") {
		if s.cache == nil {
			s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdCacheDisabled))
			return nil
		}
		if len(args) >= 2 {
			uid, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdCacheBadUserID))
				return nil
			}
			n, err := s.cache.InvalidateUser(ctx, msg.Chat.ID, uid)
			if err != nil {
				s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdCacheClearFail))
				return nil
			}
			s.logger.InfoContext(ctx, "admin cleared cache",
				"chat_id", msg.Chat.ID,
				"actor_id", msgActorID(msg),
				"target_user_id", uid,
				"removed", n,
			)
			s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdCacheClearedUsr, uid, n))
			return nil
		}
		n, err := s.cache.InvalidateGroup(ctx, msg.Chat.ID)
		if err != nil {
			s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdCacheClearFail))
			return nil
		}
		s.logger.InfoContext(ctx, "admin cleared cache",
			"chat_id", msg.Chat.ID,
			"actor_id", msgActorID(msg),
			"target_user_id", 0,
			"removed", n,
		)
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdCacheClearedGrp, n))
		return nil
	}
	s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdCacheUsage))
	return nil
}

// handleSetLangCommand configures the Bot UI display language (auto / zh-hans / zh-hant / en).
// It works in private chats for the user themselves and in groups for administrators.
func (s *Service) handleSetLangCommand(ctx *th.Context, msg telego.Message) error {
	if msg.Chat.Type != telego.ChatTypePrivate && !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, err := s.getGroupConfig(ctx, msg.Chat.ID)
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
		_, _ = s.bot.SendMessage(ctx, tu.Message(tu.ID(msg.Chat.ID), text).WithParseMode(telego.ModeHTML).WithReplyMarkup(kb))
		return nil
	}

	raw := strings.TrimSpace(strings.Join(args, " "))
	setting, ok := i18n.ParseBotLanguageSetting(raw)
	if !ok {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdSetLangInvalid))
		return nil
	}
	cfg.BotLanguage = setting
	if err := s.store.Groups.Save(ctx, cfg); err != nil {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonSaveErr))
		return nil
	}
	newLoc := s.resolveLocale(cfg, msg.From)
	s.logger.InfoContext(ctx, "bot ui language updated",
		"chat_id", msg.Chat.ID,
		"actor_id", msgActorID(msg),
		"bot_language", cfg.BotLanguage,
		"effective_locale", string(newLoc),
	)
	s.replyHTML(ctx, msg, i18n.T(newLoc, i18n.KeyCmdSetLangUpdated, formatBotLangSetting(newLoc, cfg.BotLanguage, newLoc)))
	return nil
}

func (s *Service) handleSetRulesCommand(ctx *th.Context, msg telego.Message) error {
	if !s.requireGroupAdmin(ctx, msg) {
		return nil
	}
	cfg, err := s.getGroupConfig(ctx, msg.Chat.ID)
	if err != nil {
		loc := i18n.DetectLocale(userLangCode(msg.From))
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonReadErr))
		return nil
	}
	loc := s.resolveLocale(cfg, msg.From)
	_, _, args := tu.ParseCommand(msg.Text)
	if len(args) == 0 {
		cur := i18n.T(loc, i18n.KeyCommonNotSet)
		if cfg.CustomRules != "" {
			cur = html.EscapeString(cfg.CustomRules)
		}
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdSetRulesCur, cur))
		return nil
	}
	text := strings.TrimSpace(strings.Join(args, " "))
	if strings.EqualFold(text, "clear") || strings.EqualFold(text, "off") {
		cfg.CustomRules = ""
	} else {
		if len([]rune(text)) > 600 {
			s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdSetRulesTooLng))
			return nil
		}
		cfg.CustomRules = text
	}
	if err := s.store.Groups.Save(ctx, cfg); err != nil {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCommonSaveErr))
		return nil
	}
	s.logger.InfoContext(ctx, "group custom rules updated",
		"chat_id", msg.Chat.ID,
		"actor_id", msgActorID(msg),
		"rules_len", len([]rune(cfg.CustomRules)),
	)
	if cfg.CustomRules == "" {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdSetRulesClr))
	} else {
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyCmdSetRulesSet, html.EscapeString(cfg.CustomRules)))
	}
	return nil
}

func (s *Service) requireGroupAdmin(ctx context.Context, msg telego.Message) bool {
	if msg.Chat.Type == telego.ChatTypePrivate {
		loc := s.resolvePrivateOrChatLocale(ctx, msg.Chat.ID, msg.From)
		s.replyHTML(ctx, msg, i18n.T(loc, i18n.KeyAuthGroupOnly))
		return false
	}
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
		return false
	}
	return true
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
