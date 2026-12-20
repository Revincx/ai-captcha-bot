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
	cmds := []telego.BotCommand{
		{Command: "settings", Description: "打开交互式配置面板"},
		{Command: "mode", Description: "切换验证模式 (off/join_request/post_join)"},
		{Command: "status", Description: "查看群配置与统计"},
		{Command: "check", Description: "手动测试用户多维度评分"},
		{Command: "cache", Description: "查看或清理 AI 评估缓存"},
		{Command: "setlang", Description: "设置允许语言 (如 zh,en 或 off)"},
		{Command: "setprompt", Description: "设置本群自定义评估规则"},
		{Command: "help", Description: "查看使用帮助"},
	}
	if err := s.bot.SetMyCommands(ctx, &telego.SetMyCommandsParams{Commands: cmds}); err != nil {
		s.logger.Warn("setMyCommands failed", "err", err)
	}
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
		s.logger.Warn("fallback handler failed; keeping pending", "chat_id", req.ChatID, "user_id", req.UserID, "reason", req.Reason, "err", fbErr)
	} else {
		pending.MessageID = outcome.MessageID
		pending.ExternalRef = outcome.ExternalRef
		pending.ExpiresAt = outcome.ExpiresAt
	}
	return s.store.Pending.Upsert(ctx, pending)
}

func makePendingID(chatID, userID int64, mode domain.VerificationMode) string {
	return fmt.Sprintf("%d:%d:%s", chatID, userID, mode)
}
