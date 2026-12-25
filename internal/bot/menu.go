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

// encodeMenuCB formats a compact callback data string strictly <= 64 bytes: m:<chatID>:<page>:<op>.
func encodeMenuCB(chatID int64, page, op string) string {
	return fmt.Sprintf("m:%d:%s:%s", chatID, page, op)
}

func parseMenuCB(data string) (chatID int64, page, op string, ok bool) {
	parts := strings.SplitN(data, ":", 4)
	if len(parts) != 4 || parts[0] != "m" {
		return 0, "", "", false
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return 0, "", "", false
	}
	return id, parts[2], parts[3], true
}

func (s *Service) handleMenuCallback(ctx *th.Context, query telego.CallbackQuery) error {
	chatID, page, op, ok := parseMenuCB(query.Data)
	if !ok {
		loc := i18n.DetectLocale(query.From.LanguageCode)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyCommonInvalidOp)))
		return nil
	}

	// Allow private DM users to disconnect their own active chat session even if demoted.
	if page == "conn" && op == "disc" {
		msg := query.Message.Message()
		if msg == nil || msg.Chat.Type == telego.ChatTypePrivate {
			loc := s.resolvePrivateOrChatLocale(ctx, query.From.ID, &query.From)
			if s.store != nil && s.store.Connections != nil {
				_, _ = s.store.Connections.Delete(ctx, query.From.ID)
			}
			_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyToastDisconnected)))
			if msg != nil {
				_, _ = s.bot.EditMessageText(ctx, &telego.EditMessageTextParams{
					ChatID:    tu.ID(msg.Chat.ID),
					MessageID: msg.MessageID,
					Text:      i18n.T(loc, i18n.KeyCmdDisconnected),
					ParseMode: telego.ModeHTML,
				})
			}
			s.logger.InfoContext(ctx, "admin disconnected DM chat session via menu", "chat_id", chatID, "actor_id", query.From.ID)
			return nil
		}
	}

	// Allow private DM users to manage their own /setlang picker or close their own panel.
	isOwnPrivate := chatID == query.From.ID && (page == "slang" || page == "close")
	if !isOwnPrivate && !s.isGroupAdmin(ctx, chatID, query.From.ID, 0) {
		loc := s.resolvePrivateOrChatLocale(ctx, chatID, &query.From)
		s.logger.WarnContext(ctx, "unauthorized menu callback rejected",
			"chat_id", chatID,
			"user_id", query.From.ID,
			"page", page,
			"op", op,
		)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyAuthAdminOnlyCB)).WithShowAlert())
		return nil
	}

	if page == "close" {
		loc := s.resolvePrivateOrChatLocale(ctx, chatID, &query.From)
		closedText := i18n.T(loc, i18n.KeyCommonClosed)
		s.logger.DebugContext(ctx, "menu callback handled",
			"chat_id", chatID,
			"actor_id", query.From.ID,
			"page", page,
			"op", op,
			"toast", closedText,
		)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(closedText))
		if msg := query.Message.Message(); msg != nil {
			_ = s.bot.DeleteMessage(ctx, &telego.DeleteMessageParams{
				ChatID:    tu.ID(msg.Chat.ID),
				MessageID: msg.MessageID,
			})
		}
		return nil
	}

	cfg, err := s.getChatConfig(ctx, chatID, "")
	if err != nil {
		loc := i18n.DetectLocale(query.From.LanguageCode)
		_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyCommonReadErr)).WithShowAlert())
		return nil
	}

	loc := s.resolveLocale(cfg, &query.From)
	toast, changed := s.applyMenuOp(ctx, &cfg, page, op, loc, query.From.LanguageCode)
	// Recompute effective locale so BotLanguage changes immediately reflect in the re-rendered menu.
	loc = s.resolveLocale(cfg, &query.From)

	if changed {
		if err := s.store.Groups.Save(ctx, cfg); err != nil {
			_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(i18n.T(loc, i18n.KeyCommonSaveErr)).WithShowAlert())
			return nil
		}
		s.logger.InfoContext(ctx, "group config updated via menu",
			"chat_id", chatID,
			"actor_id", query.From.ID,
			"page", page,
			"op", op,
			"toast", toast,
			"mode", string(cfg.Mode),
			"bot_language", cfg.BotLanguage,
		)
	} else {
		s.logger.DebugContext(ctx, "menu callback handled",
			"chat_id", chatID,
			"actor_id", query.From.ID,
			"page", page,
			"op", op,
			"toast", toast,
		)
	}

	msg := query.Message.Message()
	isGroup := msg != nil && msg.Chat.Type != telego.ChatTypePrivate
	nextPage := page
	if page == "nav" {
		nextPage = op
	}
	if (nextPage == "ttl" || nextPage == "sttl") && !s.isWebCaptchaEnabled() {
		nextPage = "home"
		if toast == "" {
			toast = i18n.T(loc, i18n.KeyCmdSetTTLUnavailable)
		}
	}
	text, kb := s.renderMenuPage(ctx, cfg, nextPage, isGroup, loc)

	if msg != nil {
		_, _ = s.bot.EditMessageText(ctx, &telego.EditMessageTextParams{
			ChatID:      tu.ID(msg.Chat.ID),
			MessageID:   msg.MessageID,
			Text:        text,
			ParseMode:   telego.ModeHTML,
			ReplyMarkup: kb,
		})
	}
	_ = s.bot.AnswerCallbackQuery(ctx, tu.CallbackQuery(query.ID).WithText(toast))
	return nil
}

func (s *Service) applyMenuOp(ctx context.Context, cfg *domain.GroupConfig, page, op string, loc i18n.Locale, tgLangCode string) (toast string, changed bool) {
	switch page {
	case "mode":
		switch op {
		case "off":
			cfg.Mode = domain.ModeOff
			return i18n.T(loc, i18n.KeyToastModeOff), true
		case "jr":
			cfg.Mode = domain.ModeJoinRequest
			return i18n.T(loc, i18n.KeyToastModeJR), true
		case "pj":
			if cfg.IsChannel() {
				return i18n.T(loc, i18n.KeyToastChannelNoPostJoin), false
			}
			cfg.Mode = domain.ModePostJoin
			return i18n.T(loc, i18n.KeyToastModePJ), true
		case "fc":
			if !s.isWebCaptchaEnabled() {
				return i18n.T(loc, i18n.KeyCmdForceCaptchaUnavailable), false
			}
			cfg.ForceCaptcha = !cfg.ForceCaptcha
			if cfg.ForceCaptcha {
				return i18n.T(loc, i18n.KeyToastForceCaptchaOn), true
			}
			return i18n.T(loc, i18n.KeyToastForceCaptchaOff), true
		}
	case "thresh":
		switch op {
		case "p_rel":
			_ = cfg.ApplyPreset("relaxed")
			return i18n.T(loc, i18n.KeyToastPresetRelaxed), true
		case "p_bal":
			_ = cfg.ApplyPreset("balanced")
			return i18n.T(loc, i18n.KeyToastPresetBal), true
		case "p_str":
			_ = cfg.ApplyPreset("strict")
			return i18n.T(loc, i18n.KeyToastPresetStrict), true
		case "sp-":
			cfg.SpamRejectThreshold = domain.ClampThreshold(cfg.SpamRejectThreshold - 0.05)
			return i18n.T(loc, i18n.KeyToastThreshSpam, cfg.SpamRejectThreshold), true
		case "sp+":
			cfg.SpamRejectThreshold = domain.ClampThreshold(cfg.SpamRejectThreshold + 0.05)
			return i18n.T(loc, i18n.KeyToastThreshSpam, cfg.SpamRejectThreshold), true
		case "bt-":
			cfg.CrawlingBotRejectThreshold = domain.ClampThreshold(cfg.CrawlingBotRejectThreshold - 0.05)
			return i18n.T(loc, i18n.KeyToastThreshBot, cfg.CrawlingBotRejectThreshold), true
		case "bt+":
			cfg.CrawlingBotRejectThreshold = domain.ClampThreshold(cfg.CrawlingBotRejectThreshold + 0.05)
			return i18n.T(loc, i18n.KeyToastThreshBot, cfg.CrawlingBotRejectThreshold), true
		case "cp-":
			cfg.CompositeRejectThreshold = domain.ClampThreshold(cfg.CompositeRejectThreshold - 0.05)
			return i18n.T(loc, i18n.KeyToastThreshComp, cfg.CompositeRejectThreshold), true
		case "cp+":
			cfg.CompositeRejectThreshold = domain.ClampThreshold(cfg.CompositeRejectThreshold + 0.05)
			return i18n.T(loc, i18n.KeyToastThreshComp, cfg.CompositeRejectThreshold), true
		case "bl-":
			cfg.BorderlineThreshold = domain.ClampThreshold(cfg.BorderlineThreshold - 0.05)
			return i18n.T(loc, i18n.KeyToastThreshBorder, cfg.BorderlineThreshold), true
		case "bl+":
			cfg.BorderlineThreshold = domain.ClampThreshold(cfg.BorderlineThreshold + 0.05)
			return i18n.T(loc, i18n.KeyToastThreshBorder, cfg.BorderlineThreshold), true
		case "lg-":
			cfg.LanguageMismatchThreshold = domain.ClampThreshold(cfg.LanguageMismatchThreshold - 0.05)
			return i18n.T(loc, i18n.KeyToastThreshLang, cfg.LanguageMismatchThreshold), true
		case "lg+":
			cfg.LanguageMismatchThreshold = domain.ClampThreshold(cfg.LanguageMismatchThreshold + 0.05)
			return i18n.T(loc, i18n.KeyToastThreshLang, cfg.LanguageMismatchThreshold), true
		}
	case "dims":
		switch op {
		case "sp":
			cfg.EnableSpam = !cfg.EnableSpam
			return i18n.T(loc, i18n.KeyToastDimSpam), true
		case "bt":
			cfg.EnableCrawlingBot = !cfg.EnableCrawlingBot
			return i18n.T(loc, i18n.KeyToastDimBot), true
		case "lg":
			cfg.EnableLanguage = !cfg.EnableLanguage
			return i18n.T(loc, i18n.KeyToastDimLang), true
		case "au":
			cfg.EnableAuthenticity = !cfg.EnableAuthenticity
			return i18n.T(loc, i18n.KeyToastDimAuth), true
		case "av":
			cfg.EnableAvatarImage = !cfg.EnableAvatarImage
			return i18n.T(loc, i18n.KeyToastDimAvatar), true
		}
	case "act":
		switch op {
		case "fk":
			if cfg.IsChannel() {
				return i18n.T(loc, i18n.KeyToastChannelNoPostJoin), false
			}
			cfg.FailAction = domain.FailActionKick
			return i18n.T(loc, i18n.KeyToastFailAction, formatFailAction(loc, cfg.FailAction)), true
		case "fb":
			if cfg.IsChannel() {
				return i18n.T(loc, i18n.KeyToastChannelNoPostJoin), false
			}
			cfg.FailAction = domain.FailActionBan
			return i18n.T(loc, i18n.KeyToastFailAction, formatFailAction(loc, cfg.FailAction)), true
		case "fm":
			if cfg.IsChannel() {
				return i18n.T(loc, i18n.KeyToastChannelNoPostJoin), false
			}
			cfg.FailAction = domain.FailActionMute
			return i18n.T(loc, i18n.KeyToastFailAction, formatFailAction(loc, cfg.FailAction)), true
		case "bp":
			cfg.BorderlineAction = domain.BorderlinePending
			return i18n.T(loc, i18n.KeyToastBorderline, formatBorderlineAction(loc, cfg.BorderlineAction, s.isWebCaptchaEnabled())), true
		case "br":
			cfg.BorderlineAction = domain.BorderlineReject
			return i18n.T(loc, i18n.KeyToastBorderline, formatBorderlineAction(loc, cfg.BorderlineAction, s.isWebCaptchaEnabled())), true
		case "ba":
			cfg.BorderlineAction = domain.BorderlineApprove
			return i18n.T(loc, i18n.KeyToastBorderline, formatBorderlineAction(loc, cfg.BorderlineAction, s.isWebCaptchaEnabled())), true
		case "ep":
			cfg.ErrorPolicy = domain.ErrorPolicyPending
			return i18n.T(loc, i18n.KeyToastErrorPolicy, formatErrorPolicy(loc, cfg.ErrorPolicy, s.isWebCaptchaEnabled())), true
		case "eo":
			cfg.ErrorPolicy = domain.ErrorPolicyFailOpen
			return i18n.T(loc, i18n.KeyToastErrorPolicy, formatErrorPolicy(loc, cfg.ErrorPolicy, s.isWebCaptchaEnabled())), true
		case "ec":
			cfg.ErrorPolicy = domain.ErrorPolicyFailClosed
			return i18n.T(loc, i18n.KeyToastErrorPolicy, formatErrorPolicy(loc, cfg.ErrorPolicy, s.isWebCaptchaEnabled())), true
		}
	case "lang":
		if strings.HasPrefix(op, "t_") {
			code := strings.TrimPrefix(op, "t_")
			if norm := domain.NormalizeLanguageCode(code); norm != "" {
				updated, added := domain.ToggleAllowedLanguage(cfg.AllowedLanguages, norm)
				cfg.AllowedLanguages = updated
				if added {
					return i18n.T(loc, i18n.KeyToastLangAdded, i18n.LanguageLabel(loc, norm)), true
				}
				return i18n.T(loc, i18n.KeyToastLangRemoved, i18n.LanguageLabel(loc, norm)), true
			}
			return i18n.T(loc, i18n.KeyToastLangInvalid), false
		}
		if op == "l_off" {
			cfg.AllowedLanguages = nil
			return i18n.T(loc, i18n.KeyToastLangUnlimited), true
		}
	case "cache":
		switch op {
		case "ct":
			cfg.CacheEnabled = !cfg.CacheEnabled
			return i18n.T(loc, i18n.KeyToastCacheToggled), true
		case "ttl":
			ttls := []int{600, 3600, 21600, 86400, 604800}
			next := ttls[0]
			for i, v := range ttls {
				if v == cfg.CacheTTLSec && i+1 < len(ttls) {
					next = ttls[i+1]
					break
				}
			}
			cfg.CacheTTLSec = next
			return i18n.T(loc, i18n.KeyToastCacheTTL, formatTTL(loc, next)), true
		case "clr":
			if s.cache != nil {
				n, _ := s.cache.InvalidateGroup(ctx, cfg.ChatID)
				return i18n.T(loc, i18n.KeyToastCacheCleared, n), false
			}
			return i18n.T(loc, i18n.KeyToastCacheDisabled), false
		}
	case "ttl", "sttl":
		if !s.isWebCaptchaEnabled() {
			return i18n.T(loc, i18n.KeyCmdSetTTLUnavailable), false
		}
		if op == "def" {
			cfg.ChallengeTTLSec = 0
			return i18n.T(loc, i18n.KeyToastChallengeTTLReset, formatTTL(loc, s.effectiveChallengeTTLSec(*cfg))), true
		}
		sec, err := strconv.Atoi(op)
		if err != nil || sec < domain.MinChallengeTTLSec || sec > domain.MaxChallengeTTLSec {
			return i18n.T(loc, i18n.KeyCommonInvalidOp), false
		}
		cfg.ChallengeTTLSec = sec
		return i18n.T(loc, i18n.KeyToastChallengeTTL, formatTTL(loc, sec)), true
	case "rl":
		switch op {
		case "on":
			cfg.SetRateLimitEnabled(true)
			return i18n.T(loc, i18n.KeyToastRateLimitOn), true
		case "off":
			cfg.SetRateLimitEnabled(false)
			s.rateLimiter.ResetChat(cfg.ChatID)
			return i18n.T(loc, i18n.KeyToastRateLimitOff), true
		}
		return i18n.T(loc, i18n.KeyCommonInvalidOp), false
	case "blang", "slang":
		if setting, ok := i18n.ParseBotLanguageSetting(op); ok {
			cfg.BotLanguage = setting
			newLoc := i18n.ResolveLocale(setting, tgLangCode)
			return i18n.T(newLoc, i18n.KeyToastBotLangSet, formatBotLangSetting(newLoc, setting, newLoc)), true
		}
		return i18n.T(loc, i18n.KeyCommonInvalidOp), false
	}
	return "", false
}

func (s *Service) renderMenuPage(ctx context.Context, cfg domain.GroupConfig, page string, isGroup bool, loc i18n.Locale) (string, *telego.InlineKeyboardMarkup) {
	id := cfg.ChatID
	backRow := tu.InlineKeyboardRow(
		tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyCommonBack)).WithCallbackData(encodeMenuCB(id, "nav", "home")),
		tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyCommonClose)).WithCallbackData(encodeMenuCB(id, "close", "x")),
	)

	switch page {
	case "mode":
		isChannel := cfg.IsChannel()
		warnings := s.checkBotPermissionsForConfig(ctx, cfg, loc)
		var sb strings.Builder
		if isChannel {
			fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyMenuModeTextChannel), formatModeShort(loc, cfg.Mode))
		} else {
			fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyMenuModeText), formatModeShort(loc, cfg.Mode))
		}
		if s.isWebCaptchaEnabled() {
			fmt.Fprintf(&sb, i18n.T(loc, i18n.KeyMenuModeForceCaptchaLn), formatBool(loc, cfg.ForceCaptcha))
		}
		if len(warnings) > 0 {
			fmt.Fprintf(&sb, "\n<b>%s</b>\n", i18n.T(loc, i18n.KeyPermHeader))
			for _, w := range warnings {
				fmt.Fprintf(&sb, "- %s\n", html.EscapeString(w))
			}
		}
		rows := [][]telego.InlineKeyboardButton{
			tu.InlineKeyboardRow(tu.InlineKeyboardButton(radio(cfg.Mode == domain.ModeOff, i18n.T(loc, i18n.KeyMenuModeBtnOff))).WithCallbackData(encodeMenuCB(id, "mode", "off"))),
			tu.InlineKeyboardRow(tu.InlineKeyboardButton(radio(cfg.Mode == domain.ModeJoinRequest, i18n.T(loc, i18n.KeyMenuModeBtnJR))).WithCallbackData(encodeMenuCB(id, "mode", "jr"))),
		}
		if !isChannel {
			rows = append(rows, tu.InlineKeyboardRow(tu.InlineKeyboardButton(radio(cfg.Mode == domain.ModePostJoin, i18n.T(loc, i18n.KeyMenuModeBtnPJ))).WithCallbackData(encodeMenuCB(id, "mode", "pj"))))
		}
		if s.isWebCaptchaEnabled() {
			rows = append(rows, tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(toggle(cfg.ForceCaptcha, i18n.T(loc, i18n.KeyMenuModeBtnForceCaptcha))).WithCallbackData(encodeMenuCB(id, "mode", "fc")),
			))
		}
		rows = append(rows, backRow)
		return sb.String(), &telego.InlineKeyboardMarkup{InlineKeyboard: rows}

	case "thresh":
		text := i18n.T(loc, i18n.KeyMenuThreshText,
			cfg.SpamRejectThreshold, cfg.CrawlingBotRejectThreshold,
			cfg.CompositeRejectThreshold, cfg.BorderlineThreshold, cfg.LanguageMismatchThreshold,
		)
		kb := tu.InlineKeyboard(
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuPresetRelaxed)).WithCallbackData(encodeMenuCB(id, "thresh", "p_rel")),
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuPresetBalanced)).WithCallbackData(encodeMenuCB(id, "thresh", "p_bal")),
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuPresetStrict)).WithCallbackData(encodeMenuCB(id, "thresh", "p_str")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnSpamMinus)).WithCallbackData(encodeMenuCB(id, "thresh", "sp-")),
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnSpamPlus)).WithCallbackData(encodeMenuCB(id, "thresh", "sp+")),
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnBotMinus)).WithCallbackData(encodeMenuCB(id, "thresh", "bt-")),
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnBotPlus)).WithCallbackData(encodeMenuCB(id, "thresh", "bt+")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnCompMinus)).WithCallbackData(encodeMenuCB(id, "thresh", "cp-")),
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnCompPlus)).WithCallbackData(encodeMenuCB(id, "thresh", "cp+")),
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnBorderMinus)).WithCallbackData(encodeMenuCB(id, "thresh", "bl-")),
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnBorderPlus)).WithCallbackData(encodeMenuCB(id, "thresh", "bl+")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnLangMinus)).WithCallbackData(encodeMenuCB(id, "thresh", "lg-")),
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnLangPlus)).WithCallbackData(encodeMenuCB(id, "thresh", "lg+")),
			),
			backRow,
		)
		return text, kb

	case "dims":
		text := i18n.T(loc, i18n.KeyMenuDimsText)
		kb := tu.InlineKeyboard(
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(toggle(cfg.EnableSpam, i18n.T(loc, i18n.KeyMenuDimSpam))).WithCallbackData(encodeMenuCB(id, "dims", "sp")),
				tu.InlineKeyboardButton(toggle(cfg.EnableCrawlingBot, i18n.T(loc, i18n.KeyMenuDimBot))).WithCallbackData(encodeMenuCB(id, "dims", "bt")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(toggle(cfg.EnableLanguage, i18n.T(loc, i18n.KeyMenuDimLang))).WithCallbackData(encodeMenuCB(id, "dims", "lg")),
				tu.InlineKeyboardButton(toggle(cfg.EnableAuthenticity, i18n.T(loc, i18n.KeyMenuDimAuth))).WithCallbackData(encodeMenuCB(id, "dims", "au")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(toggle(cfg.EnableAvatarImage, i18n.T(loc, i18n.KeyMenuDimAvatar))).WithCallbackData(encodeMenuCB(id, "dims", "av")),
			),
			backRow,
		)
		return text, kb

	case "act":
		isChannel := cfg.IsChannel()
		webCap := s.isWebCaptchaEnabled()
		noteKey := i18n.KeyMenuActNotePending
		bPendKey := i18n.KeyMenuActBPend
		ePendKey := i18n.KeyMenuActEPend
		if webCap {
			noteKey = i18n.KeyMenuActNoteWebCaptcha
			bPendKey = i18n.KeyMenuActBPendWebCaptcha
			ePendKey = i18n.KeyMenuActEPendWebCaptcha
		}
		var text string
		rows := make([][]telego.InlineKeyboardButton, 0, 4)
		if isChannel {
			text = i18n.T(loc, i18n.KeyMenuActTextChannel,
				formatBorderlineAction(loc, cfg.BorderlineAction, webCap),
				formatErrorPolicy(loc, cfg.ErrorPolicy, webCap),
				i18n.T(loc, noteKey),
			)
		} else {
			text = i18n.T(loc, i18n.KeyMenuActText,
				formatFailAction(loc, cfg.FailAction),
				formatBorderlineAction(loc, cfg.BorderlineAction, webCap),
				formatErrorPolicy(loc, cfg.ErrorPolicy, webCap),
				i18n.T(loc, noteKey),
			)
			if cfg.Mode == domain.ModeJoinRequest && cfg.FailAction == domain.FailActionBan {
				if warnings := s.checkBotPermissionsForConfig(ctx, cfg, loc); len(warnings) > 0 {
					var sb strings.Builder
					sb.WriteString(text)
					fmt.Fprintf(&sb, "\n\n<b>%s</b>\n", i18n.T(loc, i18n.KeyPermHeader))
					for _, w := range warnings {
						fmt.Fprintf(&sb, "- %s\n", html.EscapeString(w))
					}
					text = sb.String()
				}
			}
			rows = append(rows, tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(radio(cfg.FailAction == domain.FailActionKick, i18n.T(loc, i18n.KeyMenuActFailKick))).WithCallbackData(encodeMenuCB(id, "act", "fk")),
				tu.InlineKeyboardButton(radio(cfg.FailAction == domain.FailActionBan, i18n.T(loc, i18n.KeyMenuActFailBan))).WithCallbackData(encodeMenuCB(id, "act", "fb")),
				tu.InlineKeyboardButton(radio(cfg.FailAction == domain.FailActionMute, i18n.T(loc, i18n.KeyMenuActFailMute))).WithCallbackData(encodeMenuCB(id, "act", "fm")),
			))
		}
		rows = append(rows,
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(radio(cfg.BorderlineAction == domain.BorderlinePending, i18n.T(loc, bPendKey))).WithCallbackData(encodeMenuCB(id, "act", "bp")),
				tu.InlineKeyboardButton(radio(cfg.BorderlineAction == domain.BorderlineReject, i18n.T(loc, i18n.KeyMenuActBRej))).WithCallbackData(encodeMenuCB(id, "act", "br")),
				tu.InlineKeyboardButton(radio(cfg.BorderlineAction == domain.BorderlineApprove, i18n.T(loc, i18n.KeyMenuActBApp))).WithCallbackData(encodeMenuCB(id, "act", "ba")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(radio(cfg.ErrorPolicy == domain.ErrorPolicyPending, i18n.T(loc, ePendKey))).WithCallbackData(encodeMenuCB(id, "act", "ep")),
				tu.InlineKeyboardButton(radio(cfg.ErrorPolicy == domain.ErrorPolicyFailOpen, i18n.T(loc, i18n.KeyMenuActEOpen))).WithCallbackData(encodeMenuCB(id, "act", "eo")),
				tu.InlineKeyboardButton(radio(cfg.ErrorPolicy == domain.ErrorPolicyFailClosed, i18n.T(loc, i18n.KeyMenuActEClose))).WithCallbackData(encodeMenuCB(id, "act", "ec")),
			),
			backRow,
		)
		return text, &telego.InlineKeyboardMarkup{InlineKeyboard: rows}

	case "lang":
		langHint := ""
		if len(cfg.AllowedLanguages) > 0 && !cfg.EnableLanguage {
			langHint = i18n.T(loc, i18n.KeyMenuLangOffHint)
		}
		text := i18n.T(loc, i18n.KeyMenuLangText,
			formatLangs(loc, cfg.AllowedLanguages), formatBool(loc, cfg.EnableLanguage), langHint,
		)
		rows := make([][]telego.InlineKeyboardButton, 0, 5)
		for i := 0; i < len(domain.CommonLanguages); i += 4 {
			end := i + 4
			if end > len(domain.CommonLanguages) {
				end = len(domain.CommonLanguages)
			}
			row := make([]telego.InlineKeyboardButton, 0, end-i)
			for _, lang := range domain.CommonLanguages[i:end] {
				active := domain.HasAllowedLanguage(cfg.AllowedLanguages, lang.Code)
				label := i18n.LanguageDisplayName(loc, lang.Code)
				row = append(row, tu.InlineKeyboardButton(toggle(active, label)).WithCallbackData(encodeMenuCB(id, "lang", "t_"+lang.Code)))
			}
			rows = append(rows, row)
		}
		rows = append(rows,
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnLangClr)).WithCallbackData(encodeMenuCB(id, "lang", "l_off")),
			),
			backRow,
		)
		return text, &telego.InlineKeyboardMarkup{InlineKeyboard: rows}

	case "cache":
		cacheCount := 0
		if s.cache != nil {
			cacheCount, _ = s.cache.GroupEntryCount(ctx, id)
		}
		text := i18n.T(loc, i18n.KeyMenuCacheText,
			formatBool(loc, cfg.CacheEnabled), formatTTL(loc, cfg.CacheTTLSec), cacheCount,
		)
		kb := tu.InlineKeyboard(
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(toggle(cfg.CacheEnabled, i18n.T(loc, i18n.KeyMenuBtnCacheOn))).WithCallbackData(encodeMenuCB(id, "cache", "ct")),
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnCacheTTL, formatTTL(loc, cfg.CacheTTLSec))).WithCallbackData(encodeMenuCB(id, "cache", "ttl")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnCacheClr)).WithCallbackData(encodeMenuCB(id, "cache", "clr")),
			),
			backRow,
		)
		return text, kb

	case "ttl", "sttl":
		curSec := s.effectiveChallengeTTLSec(cfg)
		defSec := int(s.defaultChallengeTTL() / time.Second)
		text := i18n.T(loc, i18n.KeyMenuTTLText,
			formatTTL(loc, curSec),
			formatTTL(loc, domain.MinChallengeTTLSec),
			formatTTL(loc, domain.MaxChallengeTTLSec),
		)
		presetRows := [][]int{
			{30, 60, 120, 180},
			{300, 600, 900, 1800},
		}
		rows := make([][]telego.InlineKeyboardButton, 0, 5)
		for _, grp := range presetRows {
			row := make([]telego.InlineKeyboardButton, 0, len(grp))
			for _, sec := range grp {
				row = append(row, tu.InlineKeyboardButton(radio(curSec == sec, formatTTL(loc, sec))).WithCallbackData(encodeMenuCB(id, page, strconv.Itoa(sec))))
			}
			rows = append(rows, row)
		}
		rows = append(rows, tu.InlineKeyboardRow(
			tu.InlineKeyboardButton(radio(curSec == 3600, formatTTL(loc, 3600))).WithCallbackData(encodeMenuCB(id, page, "3600")),
			tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnTTLReset, formatTTL(loc, defSec))).WithCallbackData(encodeMenuCB(id, page, "def")),
		))
		if page == "sttl" {
			rows = append(rows, tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyCommonClose)).WithCallbackData(encodeMenuCB(id, "close", "x")),
			))
		} else {
			rows = append(rows, backRow)
		}
		return text, &telego.InlineKeyboardMarkup{InlineKeyboard: rows}

	case "rl":
		rlOn := cfg.IsRateLimitEnabled()
		globalHint := ""
		if !s.isRateLimitGloballyEnabled() {
			globalHint = i18n.T(loc, i18n.KeyMenuRLGlobalOffHint)
		}
		text := i18n.T(loc, i18n.KeyMenuRLText, formatBool(loc, rlOn), globalHint)
		kb := tu.InlineKeyboard(
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(radio(rlOn, i18n.T(loc, i18n.KeyMenuRLBtnOn))).WithCallbackData(encodeMenuCB(id, "rl", "on")),
				tu.InlineKeyboardButton(radio(!rlOn, i18n.T(loc, i18n.KeyMenuRLBtnOff))).WithCallbackData(encodeMenuCB(id, "rl", "off")),
			),
			backRow,
		)
		return text, kb

	case "blang", "slang":
		cur := cfg.BotLanguage
		if cur == "" {
			cur = i18n.BotLangAuto
		}
		textKey := i18n.KeyMenuBLangText
		if page == "slang" {
			textKey = i18n.KeyMenuSLangText
		}
		text := i18n.T(loc, textKey, formatBotLangSetting(loc, cfg.BotLanguage, loc))
		rows := [][]telego.InlineKeyboardButton{
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(radio(cur == i18n.BotLangAuto, i18n.T(loc, i18n.KeyMenuBLangAuto))).WithCallbackData(encodeMenuCB(id, page, i18n.BotLangAuto)),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(radio(cur == string(i18n.LocaleZhHans), "简体中文")).WithCallbackData(encodeMenuCB(id, page, string(i18n.LocaleZhHans))),
				tu.InlineKeyboardButton(radio(cur == string(i18n.LocaleZhHant), "繁體中文")).WithCallbackData(encodeMenuCB(id, page, string(i18n.LocaleZhHant))),
				tu.InlineKeyboardButton(radio(cur == string(i18n.LocaleEN), "English")).WithCallbackData(encodeMenuCB(id, page, string(i18n.LocaleEN))),
			),
		}
		if page == "slang" {
			rows = append(rows, tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyCommonClose)).WithCallbackData(encodeMenuCB(id, "close", "x")),
			))
		} else {
			rows = append(rows, backRow)
		}
		return text, &telego.InlineKeyboardMarkup{InlineKeyboard: rows}

	default: // home
		webCap := s.isWebCaptchaEnabled()
		homeKey := i18n.KeyMenuHomeText
		if cfg.IsChannel() {
			homeKey = i18n.KeyMenuHomeTextChannel
		}
		text := i18n.T(loc, homeKey,
			id,
			formatModeShort(loc, cfg.Mode),
			formatBotLangSetting(loc, cfg.BotLanguage, loc),
			formatLangs(loc, cfg.AllowedLanguages),
			formatBool(loc, cfg.CacheEnabled), formatTTL(loc, cfg.CacheTTLSec),
			formatBorderlineAction(loc, cfg.BorderlineAction, webCap),
			formatErrorPolicy(loc, cfg.ErrorPolicy, webCap),
		)
		if title := strings.TrimSpace(s.GetGroupTitle(ctx, id)); title != "" {
			titleLine := i18n.T(loc, i18n.KeyMenuHomeTitleLine, html.EscapeString(title))
			if nl := strings.IndexByte(text, '\n'); nl >= 0 {
				text = text[:nl+1] + titleLine + text[nl+1:]
			}
		}
		if webCap {
			text += i18n.T(loc, i18n.KeyMenuHomeForceCaptchaLine, formatBool(loc, cfg.ForceCaptcha))
			text += i18n.T(loc, i18n.KeyMenuHomeChallengeTTLLine, formatTTL(loc, s.effectiveChallengeTTLSec(cfg)))
		}
		text += i18n.T(loc, i18n.KeyMenuHomeRateLimitLine, formatBool(loc, cfg.IsRateLimitEnabled()))
		if !isGroup {
			text += i18n.T(loc, i18n.KeyMenuHomeDMHint)
		}
		lastRow := []telego.InlineKeyboardButton{
			tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnBotLang)).WithCallbackData(encodeMenuCB(id, "nav", "blang")),
		}
		if isGroup && s.botUsername != "" {
			deepLink := fmt.Sprintf("https://t.me/%s?start=cfg_%d", s.botUsername, id)
			lastRow = append(lastRow, tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnDM)).WithURL(deepLink))
		} else if !isGroup {
			lastRow = append(lastRow, tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnDisconnect)).WithCallbackData(encodeMenuCB(id, "conn", "disc")))
		}
		lastRow = append(lastRow, tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyCommonClose)).WithCallbackData(encodeMenuCB(id, "close", "x")))

		rows := [][]telego.InlineKeyboardButton{
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnMode)).WithCallbackData(encodeMenuCB(id, "nav", "mode")),
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnThresh)).WithCallbackData(encodeMenuCB(id, "nav", "thresh")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnDims)).WithCallbackData(encodeMenuCB(id, "nav", "dims")),
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnAct)).WithCallbackData(encodeMenuCB(id, "nav", "act")),
			),
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnLang)).WithCallbackData(encodeMenuCB(id, "nav", "lang")),
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnCache)).WithCallbackData(encodeMenuCB(id, "nav", "cache")),
			),
		}
		extraRow := make([]telego.InlineKeyboardButton, 0, 2)
		if webCap {
			extraRow = append(extraRow, tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnChallengeTTL, formatTTL(loc, s.effectiveChallengeTTLSec(cfg)))).WithCallbackData(encodeMenuCB(id, "nav", "ttl")))
		}
		extraRow = append(extraRow, tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyMenuBtnRateLimit, formatBool(loc, cfg.IsRateLimitEnabled()))).WithCallbackData(encodeMenuCB(id, "nav", "rl")))
		rows = append(rows, extraRow)
		rows = append(rows, lastRow)
		return text, &telego.InlineKeyboardMarkup{InlineKeyboard: rows}
	}
}

func radio(active bool, label string) string {
	if active {
		return "🔘 " + label
	}
	return "⚪ " + label
}

func toggle(on bool, label string) string {
	if on {
		return "✅ " + label
	}
	return "▫️ " + label
}
