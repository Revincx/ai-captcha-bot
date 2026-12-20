package bot

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"

	"github.com/revincx/ai-captcha-bot/internal/cache"
	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/evaluator"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/provider"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

// Service orchestrates Telegram updates, user profile collection, AI evaluation,
// mutually exclusive verification modes, fallback hooks, and admin controls.
type Service struct {
	bot        *telego.Bot
	cfg        *config.Config
	store      *store.SQLiteStore
	cache      *cache.DecisionCache
	registry   *provider.Registry
	evaluator  *evaluator.Evaluator
	fallback   FallbackHandler
	httpClient *http.Client
	logger     *slog.Logger

	botID       int64
	botUsername string
	owners      map[int64]struct{}

	adminCacheMu sync.RWMutex
	adminCache   map[adminCacheKey]adminCacheEntry

	chatCacheMu sync.RWMutex
	chatCache   map[int64]chatMetaEntry
}

type adminCacheKey struct {
	chatID int64
	userID int64
}

type adminCacheEntry struct {
	isAdmin   bool
	expiresAt time.Time
}

type chatMetaEntry struct {
	title       string
	description string
	expiresAt   time.Time
}

// NewService constructs the bot Service using an initialized Telego Bot client.
func NewService(
	bot *telego.Bot,
	cfg *config.Config,
	st *store.SQLiteStore,
	decCache *cache.DecisionCache,
	registry *provider.Registry,
	eval *evaluator.Evaluator,
	fallback FallbackHandler,
	logger *slog.Logger,
) *Service {
	if fallback == nil {
		fallback = NewKeepPendingFallbackHandler()
	}
	if logger == nil {
		logger = slog.Default()
	}
	owners := make(map[int64]struct{}, len(cfg.Telegram.BotOwnerIDs))
	for _, id := range cfg.Telegram.BotOwnerIDs {
		owners[id] = struct{}{}
	}
	return &Service{
		bot:        bot,
		cfg:        cfg,
		store:      st,
		cache:      decCache,
		registry:   registry,
		evaluator:  eval,
		fallback:   fallback,
		httpClient: &http.Client{Timeout: cfg.Telegram.DownloadTimeout},
		logger:     logger,
		owners:     owners,
		adminCache: make(map[adminCacheKey]adminCacheEntry),
		chatCache:  make(map[int64]chatMetaEntry),
	}
}

// Run starts receiving Telegram updates (long polling or webhook) and blocks until ctx is cancelled.
func (s *Service) Run(ctx context.Context) error {
	me, err := s.bot.GetMe(ctx)
	if err != nil {
		return fmt.Errorf("telegram getMe: %w", err)
	}
	s.botID = me.ID
	s.botUsername = me.Username
	s.logger.Info("telegram bot authenticated", "id", me.ID, "username", me.Username)

	s.registerCommands(ctx)

	allowedUpdates := []string{
		telego.MessageUpdates,
		telego.CallbackQueryUpdates,
		telego.ChatJoinRequestUpdates,
		telego.ChatMemberUpdates,
		telego.MyChatMemberUpdates,
	}

	var updates <-chan telego.Update
	switch s.cfg.Telegram.Mode {
	case "polling":
		updates, err = s.bot.UpdatesViaLongPolling(ctx, &telego.GetUpdatesParams{
			Timeout:        30,
			AllowedUpdates: allowedUpdates,
		})
		if err != nil {
			return fmt.Errorf("start long polling: %w", err)
		}
	case "webhook":
		if err := s.bot.SetWebhook(ctx, &telego.SetWebhookParams{
			URL:            s.cfg.Telegram.WebhookURL,
			SecretToken:    s.cfg.Telegram.WebhookSecret,
			AllowedUpdates: allowedUpdates,
		}); err != nil {
			return fmt.Errorf("set webhook: %w", err)
		}
		mux := http.NewServeMux()
		updates, err = s.bot.UpdatesViaWebhook(ctx, telego.WebhookHTTPServeMux(mux, "/webhook", s.cfg.Telegram.WebhookSecret))
		if err != nil {
			return fmt.Errorf("start webhook handler: %w", err)
		}
		srv := &http.Server{
			Addr:              s.cfg.Telegram.ListenAddr,
			Handler:           mux,
			ReadHeaderTimeout: 10 * time.Second,
		}
		go func() {
			<-ctx.Done()
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutdownCtx)
		}()
		go func() {
			s.logger.Info("webhook http server starting", "addr", s.cfg.Telegram.ListenAddr)
			if serveErr := srv.ListenAndServe(); serveErr != nil && serveErr != http.ErrServerClosed {
				s.logger.Error("webhook http server failed", "err", serveErr)
			}
		}()
	default:
		return fmt.Errorf("unsupported telegram.mode %q", s.cfg.Telegram.Mode)
	}

	bh, err := th.NewBotHandler(s.bot, updates)
	if err != nil {
		return fmt.Errorf("create bot handler: %w", err)
	}
	s.registerHandlers(bh)

	s.logger.Info("bot handler started", "mode", s.cfg.Telegram.Mode)

	errCh := make(chan error, 1)
	go func() {
		errCh <- bh.Start()
	}()

	select {
	case <-ctx.Done():
		s.logger.Info("shutdown signal received, stopping bot handler")
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := bh.StopWithContext(stopCtx); err != nil {
			s.logger.Warn("bot handler stop error", "err", err)
		}
		return nil
	case err := <-errCh:
		return err
	}
}

func (s *Service) registerHandlers(bh *th.BotHandler) {
	bh.HandleChatJoinRequest(s.handleChatJoinRequest)
	bh.HandleChatMember(s.handleChatMember)
	bh.HandleMyChatMember(s.handleMyChatMember)

	bh.HandleMessage(s.handleStartCommand, th.CommandEqual("start"))
	bh.HandleMessage(s.handleHelpCommand, th.CommandEqual("help"))
	bh.HandleMessage(s.handleSettingsCommand, th.Or(th.CommandEqual("settings"), th.CommandEqual("config")))
	bh.HandleMessage(s.handleModeCommand, th.CommandEqual("mode"))
	bh.HandleMessage(s.handleStatusCommand, th.CommandEqual("status"))
	bh.HandleMessage(s.handleCheckCommand, th.CommandEqual("check"))
	bh.HandleMessage(s.handleCacheCommand, th.CommandEqual("cache"))
	bh.HandleMessage(s.handleSetLangCommand, th.CommandEqual("setlang"))
	bh.HandleMessage(s.handleSetPromptCommand, th.CommandEqual("setprompt"))

	bh.HandleCallbackQuery(s.handleMenuCallback, th.CallbackDataPrefix("m:"))
}

func (s *Service) registerCommands(ctx context.Context) {
	enCmds := []telego.BotCommand{
		{Command: "settings", Description: "Open interactive settings panel"},
		{Command: "mode", Description: "Switch mode (off/join_request/post_join)"},
		{Command: "status", Description: "View group settings and stats"},
		{Command: "check", Description: "Dry-run user risk evaluation"},
		{Command: "cache", Description: "View or clear evaluation cache"},
		{Command: "setlang", Description: "Set bot display language (auto/zh-hans/zh-hant/en)"},
		{Command: "setprompt", Description: "Set custom group evaluation rules"},
		{Command: "help", Description: "Show help and permissions"},
	}
	if err := s.bot.SetMyCommands(ctx, &telego.SetMyCommandsParams{Commands: enCmds}); err != nil {
		s.logger.Warn("setMyCommands (default/en) failed", "err", err)
	} else {
		s.logger.Info("bot commands registered", "lang", "default", "count", len(enCmds))
	}

	zhCmds := []telego.BotCommand{
		{Command: "settings", Description: "打开设置面板"},
		{Command: "mode", Description: "切换验证方式"},
		{Command: "status", Description: "查看本群状态和统计"},
		{Command: "check", Description: "测试某个用户的风险评分"},
		{Command: "cache", Description: "查看或清空缓存"},
		{Command: "setlang", Description: "设置界面语言"},
		{Command: "setprompt", Description: "设置本群补充规则"},
		{Command: "help", Description: "查看使用说明"},
	}
	if err := s.bot.SetMyCommands(ctx, &telego.SetMyCommandsParams{
		Commands:     zhCmds,
		LanguageCode: "zh",
	}); err != nil {
		s.logger.Warn("setMyCommands (zh) failed", "err", err)
	} else {
		s.logger.Info("bot commands registered", "lang", "zh", "count", len(zhCmds))
	}
}

func (s *Service) resolveLocale(cfg domain.GroupConfig, user *telego.User) i18n.Locale {
	tgLang := ""
	if user != nil {
		tgLang = user.LanguageCode
	}
	return i18n.ResolveLocale(cfg.BotLanguage, tgLang)
}

func (s *Service) resolvePrivateOrChatLocale(ctx context.Context, chatID int64, user *telego.User) i18n.Locale {
	if s.store != nil && s.store.Groups != nil {
		if cfg, err := s.getGroupConfig(ctx, chatID); err == nil {
			return s.resolveLocale(cfg, user)
		}
	}
	tgLang := ""
	if user != nil {
		tgLang = user.LanguageCode
	}
	defaultBotLang := ""
	if s.cfg != nil {
		defaultBotLang = s.cfg.Defaults.BotLanguage
	}
	return i18n.ResolveLocale(defaultBotLang, tgLang)
}

func (s *Service) handleMyChatMember(ctx *th.Context, update telego.ChatMemberUpdated) error {
	oldStatus := ""
	if update.OldChatMember != nil {
		oldStatus = update.OldChatMember.MemberStatus()
	}
	newStatus := ""
	if update.NewChatMember != nil {
		newStatus = update.NewChatMember.MemberStatus()
	}
	s.logger.InfoContext(ctx, "bot chat membership changed",
		"chat_id", update.Chat.ID,
		"chat_title", update.Chat.Title,
		"chat_type", update.Chat.Type,
		"actor_id", update.From.ID,
		"actor_username", update.From.Username,
		"old_status", oldStatus,
		"new_status", newStatus,
	)
	return nil
}

func (s *Service) getGroupConfig(ctx context.Context, chatID int64) (domain.GroupConfig, error) {
	cfg, found, err := s.store.Groups.Get(ctx, chatID)
	if err != nil {
		return domain.GroupConfig{}, err
	}
	if !found {
		return domain.DefaultGroupConfig(chatID, s.cfg.GroupDefaults()), nil
	}
	return cfg, nil
}

// ResolvePending finalizes a held pending verification (for example after a future Mini App CAPTCHA passes or fails).
func (s *Service) ResolvePending(ctx context.Context, chatID, userID int64, approve bool, externalRef string) error {
	pending, found, err := s.store.Pending.GetActive(ctx, chatID, userID)
	if err != nil {
		return fmt.Errorf("load active pending %d/%d: %w", chatID, userID, err)
	}
	if !found {
		return fmt.Errorf("no active pending verification for chat %d user %d", chatID, userID)
	}

	groupCfg, err := s.getGroupConfig(ctx, chatID)
	if err != nil {
		return err
	}

	var action string
	var status string
	if approve {
		status = store.PendingStatusApproved
		switch pending.Mode {
		case domain.ModeJoinRequest:
			if err := s.bot.ApproveChatJoinRequest(ctx, &telego.ApproveChatJoinRequestParams{
				ChatID: telego.ChatID{ID: chatID},
				UserID: userID,
			}); err != nil {
				return err
			}
			action = "approve_pending"
		case domain.ModePostJoin:
			if err := s.restoreMemberPermissions(ctx, chatID, userID); err != nil {
				return err
			}
			action = "unrestrict_pending"
		default:
			return fmt.Errorf("unsupported pending mode %q", pending.Mode)
		}
	} else {
		status = store.PendingStatusRejected
		switch pending.Mode {
		case domain.ModeJoinRequest:
			if err := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
				ChatID: telego.ChatID{ID: chatID},
				UserID: userID,
			}); err != nil {
				return err
			}
			action = "decline_pending"
		case domain.ModePostJoin:
			act, err := s.applyPostJoinFailAction(ctx, chatID, userID, groupCfg.FailAction)
			if err != nil {
				return err
			}
			action = act + "_pending"
		default:
			return fmt.Errorf("unsupported pending mode %q", pending.Mode)
		}
	}

	if err := s.store.Pending.UpdateStatus(ctx, pending.ID, status, externalRef); err != nil {
		s.logger.Warn("update pending status failed", "id", pending.ID, "err", err)
	}
	_ = s.store.Audit.Insert(ctx, store.AuditEntry{
		ChatID: chatID,
		UserID: userID,
		Mode:   pending.Mode,
		Verdict: func() string {
			if approve {
				return string(domain.VerdictApprove)
			}
			return string(domain.VerdictReject)
		}(),
		Action:    action,
		Result:    pending.Result,
		CreatedAt: time.Now().UTC(),
	})
	s.logger.InfoContext(ctx, "pending verification resolved",
		"chat_id", chatID,
		"user_id", userID,
		"pending_id", pending.ID,
		"mode", string(pending.Mode),
		"approve", approve,
		"action", action,
		"external_ref", externalRef,
	)
	return nil
}

func (s *Service) recordPendingAndInvokeFallback(ctx context.Context, req FallbackRequest) error {
	pending := store.PendingVerification{
		ID:         req.PendingID,
		ChatID:     req.ChatID,
		UserID:     req.UserID,
		UserChatID: req.UserChatID,
		Mode:       req.Mode,
		Reason:     string(req.Reason),
		Status:     store.PendingStatusActive,
		Result:     req.Evaluation,
	}
	outcome, fbErr := s.fallback.Handle(ctx, req)
	if fbErr != nil {
		s.logger.WarnContext(ctx, "fallback handler failed; keeping pending", "chat_id", req.ChatID, "user_id", req.UserID, "reason", req.Reason, "err", fbErr)
	} else {
		pending.MessageID = outcome.MessageID
		pending.ExternalRef = outcome.ExternalRef
		pending.ExpiresAt = outcome.ExpiresAt
	}
	err := s.store.Pending.Upsert(ctx, pending)
	if err == nil {
		s.logger.InfoContext(ctx, "verification held pending",
			"chat_id", req.ChatID,
			"user_id", req.UserID,
			"user_chat_id", req.UserChatID,
			"pending_id", req.PendingID,
			"mode", string(req.Mode),
			"reason", string(req.Reason),
			"fallback_handled", outcome.Handled,
			"external_ref", pending.ExternalRef,
		)
	}
	return err
}

func makePendingID(chatID, userID int64, mode domain.VerificationMode) string {
	return fmt.Sprintf("%d:%d:%s", chatID, userID, mode)
}
