package bot

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"time"

	"github.com/mymmrac/telego"
	tu "github.com/mymmrac/telego/telegoutil"

	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/store"
	"github.com/revincx/ai-captcha-bot/internal/webcaptcha"
)

// WebCaptchaFallbackHandler sends a Telegram Mini App Cloudflare Turnstile challenge
// when AI evaluation is uncertain, errored, or timed out (policy == pending).
//
// Entry strategies:
//   - join_request: sends a DM WebApp button directly to req.UserChatID.
//   - post_join:    sends a group message with a t.me startapp direct link
//     (configured in BotFather) since Telegram prohibits web_app buttons in groups.
type WebCaptchaFallbackHandler struct {
	bot           *telego.Bot
	pending       *store.PendingRepo
	cfg           config.WebCaptchaConfig
	botUsernameFn func() string
	logger        *slog.Logger
}

// NewWebCaptchaFallbackHandler constructs a WebCaptchaFallbackHandler.
func NewWebCaptchaFallbackHandler(
	tgBot *telego.Bot,
	pending *store.PendingRepo,
	cfg config.WebCaptchaConfig,
	botUsernameFn func() string,
	logger *slog.Logger,
) *WebCaptchaFallbackHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &WebCaptchaFallbackHandler{
		bot:           tgBot,
		pending:       pending,
		cfg:           cfg,
		botUsernameFn: botUsernameFn,
		logger:        logger,
	}
}

func (h *WebCaptchaFallbackHandler) effectiveChallengeTTL(groupCfg domain.GroupConfig) time.Duration {
	if groupCfg.ChallengeTTLSec >= domain.MinChallengeTTLSec {
		return time.Duration(groupCfg.ChallengeTTLSec) * time.Second
	}
	if h.cfg.ChallengeTTL >= time.Duration(domain.MinChallengeTTLSec)*time.Second {
		return h.cfg.ChallengeTTL
	}
	return config.DefaultWebCaptchaChallengeTTL
}

func (h *WebCaptchaFallbackHandler) Handle(ctx context.Context, req FallbackRequest) (FallbackOutcome, error) {
	rawToken, externalRef, err := webcaptcha.GenerateToken()
	if err != nil {
		return FallbackOutcome{}, err
	}
	challengeTTL := h.effectiveChallengeTTL(req.GroupConfig)
	expiresAt := time.Now().UTC().Add(challengeTTL)

	// Persist BEFORE sending the Telegram message so a fast click never races ahead of SQLite.
	if h.pending != nil {
		if err := h.pending.Upsert(ctx, store.PendingVerification{
			ID:               req.PendingID,
			ChatID:           req.ChatID,
			UserID:           req.UserID,
			UserChatID:       req.UserChatID,
			Username:         req.Profile.Username,
			DisplayName:      req.Profile.DisplayName(),
			Mode:             req.Mode,
			Reason:           string(req.Reason),
			Status:           store.PendingStatusActive,
			ExternalRef:      externalRef,
			MessageID:        req.PromptMessageID,
			ServiceMessageID: req.ServiceMessageID,
			Result:           req.Evaluation,
			ExpiresAt:        expiresAt,
		}); err != nil {
			return FallbackOutcome{}, fmt.Errorf("pre-upsert pending verification: %w", err)
		}
	}

	loc := i18n.ResolveLocale(req.GroupConfig.BotLanguage, req.Profile.LanguageCode)
	ttlText := formatTTL(loc, int(challengeTTL/time.Second))

	switch req.Mode {
	case domain.ModeJoinRequest:
		if req.UserChatID == 0 {
			h.logger.WarnContext(ctx, "cannot send join_request web captcha DM: missing user_chat_id",
				"chat_id", req.ChatID,
				"user_id", req.UserID,
			)
			return FallbackOutcome{Handled: false, ExternalRef: externalRef, ExpiresAt: expiresAt}, nil
		}
		groupTitle := req.Profile.ChatTitle
		if groupTitle == "" {
			groupTitle = fmt.Sprintf("%d", req.ChatID)
		}
		verifyURL := webcaptcha.BuildVerifyURL(h.cfg.PublicURL, rawToken)
		promptKey := i18n.KeyFallbackDMJoinPrompt
		if req.GroupConfig.IsChannel() {
			promptKey = i18n.KeyFallbackDMJoinPromptChannel
		}
		text := i18n.T(loc, promptKey, html.EscapeString(groupTitle), ttlText)
		kb := tu.InlineKeyboard(
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyFallbackBtnVerify)).WithWebApp(&telego.WebAppInfo{URL: verifyURL}),
			),
		)
		msg, err := h.bot.SendMessage(ctx, tu.Message(tu.ID(req.UserChatID), text).WithParseMode(telego.ModeHTML).WithReplyMarkup(kb))
		if err != nil {
			return FallbackOutcome{Handled: false, ExternalRef: externalRef, ExpiresAt: expiresAt}, fmt.Errorf("send join_request web captcha DM: %w", err)
		}
		return FallbackOutcome{
			Handled:     true,
			MessageID:   msg.MessageID,
			ExternalRef: externalRef,
			ExpiresAt:   expiresAt,
		}, nil

	case domain.ModePostJoin:
		username := ""
		if h.botUsernameFn != nil {
			username = h.botUsernameFn()
		}
		if username == "" {
			h.logger.WarnContext(ctx, "cannot send post_join startapp link: bot username is empty",
				"chat_id", req.ChatID,
				"user_id", req.UserID,
			)
			return FallbackOutcome{Handled: false, MessageID: req.PromptMessageID, ExternalRef: externalRef, ExpiresAt: expiresAt}, nil
		}
		startAppURL := webcaptcha.BuildStartAppURL(username, h.cfg.MiniAppShortName, rawToken)
		mention := formatUserMention(req.UserID, req.Profile.DisplayName())
		text := i18n.T(loc, i18n.KeyFallbackGroupPostJoinPrompt, mention, ttlText)
		kb := tu.InlineKeyboard(
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton(i18n.T(loc, i18n.KeyFallbackBtnVerify)).WithURL(startAppURL),
			),
		)
		if req.PromptMessageID > 0 {
			_, editErr := h.bot.EditMessageText(ctx, &telego.EditMessageTextParams{
				ChatID:      tu.ID(req.ChatID),
				MessageID:   req.PromptMessageID,
				Text:        text,
				ParseMode:   telego.ModeHTML,
				ReplyMarkup: kb,
			})
			if editErr == nil {
				return FallbackOutcome{
					Handled:     true,
					MessageID:   req.PromptMessageID,
					ExternalRef: externalRef,
					ExpiresAt:   expiresAt,
				}, nil
			}
			h.logger.WarnContext(ctx, "edit post_join verifying message failed; falling back to sendMessage",
				"chat_id", req.ChatID,
				"user_id", req.UserID,
				"message_id", req.PromptMessageID,
				"err", editErr,
			)
		}
		params := tu.Message(tu.ID(req.ChatID), text).WithParseMode(telego.ModeHTML).WithReplyMarkup(kb)
		if req.ServiceMessageID > 0 {
			params = params.WithReplyParameters(&telego.ReplyParameters{
				MessageID:                req.ServiceMessageID,
				AllowSendingWithoutReply: true,
			})
		}
		msg, err := h.bot.SendMessage(ctx, params)
		if err != nil {
			return FallbackOutcome{Handled: false, MessageID: req.PromptMessageID, ExternalRef: externalRef, ExpiresAt: expiresAt}, fmt.Errorf("send post_join web captcha group message: %w", err)
		}
		return FallbackOutcome{
			Handled:     true,
			MessageID:   msg.MessageID,
			ExternalRef: externalRef,
			ExpiresAt:   expiresAt,
		}, nil

	default:
		return FallbackOutcome{Handled: false, ExternalRef: externalRef, ExpiresAt: expiresAt}, nil
	}
}
