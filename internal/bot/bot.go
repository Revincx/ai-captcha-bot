package bot

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"
	tu "github.com/mymmrac/telego/telegoutil"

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

	chatCacheMu        sync.RWMutex
	chatCache          map[int64]chatMetaEntry
	pendingLocks       sync.Map
	joinMsgTracker     postJoinMsgTracker
	joinServiceMsgWait time.Duration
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
	chatType    string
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

// SetFallbackHandler replaces the active FallbackHandler (typically called during startup assembly).
func (s *Service) SetFallbackHandler(h FallbackHandler) {
	if h == nil {
		s.fallback = NewKeepPendingFallbackHandler()
		return
	}
	s.fallback = h
}

// BotUsername returns the authenticated bot username (populated during Run).
func (s *Service) BotUsername() string {
	return s.botUsername
}

// isAIEnabled reports whether AI evaluation is active. When false, incoming verifications
// bypass AI scoring and route directly to the Web Captcha fallback handler.
func (s *Service) isAIEnabled() bool {
	if s.evaluator == nil {
		return false
	}
	if s.cfg != nil {
		return s.cfg.AI.IsEnabled()
	}
	return true
}

func (s *Service) isWebCaptchaEnabled() bool {
	return s.cfg != nil && s.cfg.WebCaptcha.Enabled
}

// shouldUseAI reports whether a group's incoming join should be evaluated by AI.
// Returns false when AI is disabled globally or when the group enables ForceCaptcha
// while Web Captcha is configured on the server.
func (s *Service) shouldUseAI(groupCfg domain.GroupConfig) bool {
	if !s.isAIEnabled() {
		return false
	}
	if s.isWebCaptchaEnabled() && groupCfg.ForceCaptcha {
		return false
	}
	return true
}

// GetGroupTitle returns a cached best-effort title for chatID.
func (s *Service) GetGroupTitle(ctx context.Context, chatID int64) string {
	if s.bot == nil {
		return ""
	}
	title, _ := s.getChatMeta(ctx, chatID)
	return title
}

// GetChatType returns the best-effort Telegram chat type (e.g. "channel", "supergroup", "group") for chatID.
func (s *Service) GetChatType(ctx context.Context, chatID int64) string {
	if s.store != nil && s.store.Groups != nil {
		if cfg, found, err := s.store.Groups.Get(ctx, chatID); err == nil && found && strings.TrimSpace(cfg.ChatType) != "" {
			return strings.TrimSpace(cfg.ChatType)
		}
	}
	_, _, chatType := s.getChatMetaFull(ctx, chatID)
	return chatType
}

func (s *Service) isChannelChat(ctx context.Context, chatID int64) bool {
	return strings.EqualFold(strings.TrimSpace(s.GetChatType(ctx, chatID)), domain.ChatTypeChannel)
}

// GetGroupBotLanguage returns the configured Bot UI display language for chatID.
func (s *Service) GetGroupBotLanguage(ctx context.Context, chatID int64) string {
	if s.store != nil && s.store.Groups != nil {
		if cfg, err := s.getGroupConfig(ctx, chatID); err == nil {
			return cfg.BotLanguage
		}
	}
	if s.cfg != nil {
		return s.cfg.Defaults.BotLanguage
	}
	return i18n.BotLangAuto
}

func (s *Service) lockPending(id string) *sync.Mutex {
	v, _ := s.pendingLocks.LoadOrStore(id, &sync.Mutex{})
	return v.(*sync.Mutex)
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

	if s.cfg != nil && s.cfg.WebCaptcha.Enabled {
		go s.StartPendingExpirySweeper(ctx)
	}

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
	bh.HandleMessage(s.handleNewChatMembersMessage, func(_ context.Context, update telego.Update) bool {
		return update.Message != nil && len(update.Message.NewChatMembers) > 0
	})
	bh.HandleMessage(s.handleLeftChatMemberMessage, func(_ context.Context, update telego.Update) bool {
		return update.Message != nil && update.Message.LeftChatMember != nil
	})

	bh.HandleMessage(s.handleStartCommand, th.CommandEqual("start"))
	bh.HandleMessage(s.handleHelpCommand, th.CommandEqual("help"))
	bh.HandleMessage(s.handleSettingsCommand, th.Or(th.CommandEqual("settings"), th.CommandEqual("config")))
	bh.HandleMessage(s.handleModeCommand, th.CommandEqual("mode"))
	bh.HandleMessage(s.handleForceCaptchaCommand, th.CommandEqual("forcecaptcha"))
	bh.HandleMessage(s.handleStatusCommand, th.CommandEqual("status"))
	bh.HandleMessage(s.handleCheckCommand, th.CommandEqual("check"))
	bh.HandleMessage(s.handleCacheCommand, th.CommandEqual("cache"))
	bh.HandleMessage(s.handleSetLangCommand, th.CommandEqual("setlang"))
	bh.HandleMessage(s.handleSetRulesCommand, th.CommandEqual("setrules"))

	bh.HandleCallbackQuery(s.handleMenuCallback, th.CallbackDataPrefix("m:"))
}

func (s *Service) registerCommands(ctx context.Context) {
	enCmds := []telego.BotCommand{
		{Command: "settings", Description: "Open settings panel (DM: /settings <chat_id> to connect)"},
		{Command: "mode", Description: "Switch mode (off/join_request/post_join; channels: off/join_request)"},
	}
	if s.isWebCaptchaEnabled() {
		enCmds = append(enCmds, telego.BotCommand{Command: "forcecaptcha", Description: "Force Web Captcha for all joins (on/off)"})
	}
	enCmds = append(enCmds,
		telego.BotCommand{Command: "status", Description: "View chat settings and stats"},
		telego.BotCommand{Command: "check", Description: "Dry-run user risk evaluation"},
		telego.BotCommand{Command: "cache", Description: "View or clear evaluation cache"},
		telego.BotCommand{Command: "setlang", Description: "Set bot display language (auto/zh-hans/zh-hant/en)"},
		telego.BotCommand{Command: "setrules", Description: "Set custom review rules (highest priority)"},
		telego.BotCommand{Command: "help", Description: "Show help and permissions"},
	)
	if err := s.bot.SetMyCommands(ctx, &telego.SetMyCommandsParams{Commands: enCmds}); err != nil {
		s.logger.Warn("setMyCommands (default/en) failed", "err", err)
	} else {
		s.logger.Info("bot commands registered", "lang", "default", "count", len(enCmds))
	}

	zhCmds := []telego.BotCommand{
		{Command: "settings", Description: "打开设置面板（私聊可带 chat_id 连接群组/频道）"},
		{Command: "mode", Description: "切换验证方式"},
	}
	if s.isWebCaptchaEnabled() {
		zhCmds = append(zhCmds, telego.BotCommand{Command: "forcecaptcha", Description: "开关强制网页人机验证"})
	}
	zhCmds = append(zhCmds,
		telego.BotCommand{Command: "status", Description: "查看当前设置和统计"},
		telego.BotCommand{Command: "check", Description: "测试某个用户的风险评分"},
		telego.BotCommand{Command: "cache", Description: "查看或清空缓存"},
		telego.BotCommand{Command: "setlang", Description: "设置界面语言"},
		telego.BotCommand{Command: "setrules", Description: "设置自定义审核规则"},
		telego.BotCommand{Command: "help", Description: "查看使用说明"},
	)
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
	if newStatus == telego.MemberStatusLeft || newStatus == telego.MemberStatusBanned {
		s.chatCacheMu.Lock()
		delete(s.chatCache, update.Chat.ID)
		s.chatCacheMu.Unlock()
		s.adminCacheMu.Lock()
		for k := range s.adminCache {
			if k.chatID == update.Chat.ID {
				delete(s.adminCache, k)
			}
		}
		s.adminCacheMu.Unlock()
	} else {
		s.cacheChatInfo(update.Chat.ID, update.Chat.Title, "", update.Chat.Type)
	}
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

// getChatConfig loads the stored config (or defaults), resolves ChatType from
// knownChatType -> stored ChatType -> cached/live getChat, and ensures channels
// never operate in post_join mode.
func (s *Service) getChatConfig(ctx context.Context, chatID int64, knownChatType string) (domain.GroupConfig, error) {
	var (
		cfg   domain.GroupConfig
		found bool
		err   error
	)
	if s.store != nil && s.store.Groups != nil {
		cfg, found, err = s.store.Groups.Get(ctx, chatID)
		if err != nil {
			return domain.GroupConfig{}, err
		}
	}
	if !found {
		var defaults domain.GroupDefaults
		if s.cfg != nil {
			defaults = s.cfg.GroupDefaults()
		}
		cfg = domain.DefaultGroupConfig(chatID, defaults)
	}
	origChatType := cfg.ChatType
	origMode := cfg.Mode

	chatType := strings.TrimSpace(knownChatType)
	if chatType == "" {
		chatType = strings.TrimSpace(cfg.ChatType)
	}
	if chatType == "" {
		_, _, chatType = s.getChatMetaFull(ctx, chatID)
	}
	if chatType != "" {
		cfg.ChatType = chatType
	}
	if cfg.IsChannel() && cfg.Mode == domain.ModePostJoin {
		cfg.Mode = domain.ModeOff
	}
	if found && s.store != nil && s.store.Groups != nil && (origChatType != cfg.ChatType || origMode != cfg.Mode) {
		if saveErr := s.store.Groups.Save(ctx, cfg); saveErr != nil {
			s.logger.DebugContext(ctx, "sync normalized chat config failed", "chat_id", chatID, "err", saveErr)
		}
	}
	return cfg, nil
}

// ResolvePending finalizes a held pending verification (for example after a Mini App CAPTCHA passes or fails).
func (s *Service) ResolvePending(ctx context.Context, chatID, userID int64, approve bool, externalRef string) error {
	pending, found, err := s.store.Pending.GetActive(ctx, chatID, userID)
	if err != nil {
		return fmt.Errorf("load active pending %d/%d: %w", chatID, userID, err)
	}
	if !found {
		return fmt.Errorf("no active pending verification for chat %d user %d", chatID, userID)
	}

	mu := s.lockPending(pending.ID)
	mu.Lock()
	defer mu.Unlock()

	// Re-check inside lock to avoid races with expiry sweeper or duplicate submissions.
	pending, found, err = s.store.Pending.GetActive(ctx, chatID, userID)
	if err != nil {
		return fmt.Errorf("reload active pending %d/%d: %w", chatID, userID, err)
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
			if pending.QueryID != "" {
				if err := s.bot.AnswerChatJoinRequestQuery(ctx, &telego.AnswerChatJoinRequestQueryParams{
					ChatJoinRequestQueryID: pending.QueryID,
					Result:                 "approve",
				}); err != nil {
					return err
				}
				action = "guard_approve_pending"
			} else {
				if err := s.bot.ApproveChatJoinRequest(ctx, &telego.ApproveChatJoinRequestParams{
					ChatID: telego.ChatID{ID: chatID},
					UserID: userID,
				}); err != nil {
					return err
				}
				action = "approve_pending"
			}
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
			if pending.QueryID != "" {
				if err := s.bot.AnswerChatJoinRequestQuery(ctx, &telego.AnswerChatJoinRequestQueryParams{
					ChatJoinRequestQueryID: pending.QueryID,
					Result:                 "decline",
				}); err != nil {
					return err
				}
				action = "guard_decline_pending"
			} else {
				if err := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
					ChatID: telego.ChatID{ID: chatID},
					UserID: userID,
				}); err != nil {
					return err
				}
				action = "decline_pending"
			}
		case domain.ModePostJoin:
			if groupCfg.FailAction != domain.FailActionMute {
				s.joinMsgTracker.RecordRejection(chatID, userID)
			}
			act, err := s.applyPostJoinFailAction(ctx, chatID, userID, groupCfg.FailAction)
			if err != nil {
				return err
			}
			action = act + "_pending"
		default:
			return fmt.Errorf("unsupported pending mode %q", pending.Mode)
		}
	}

	transitioned, err := s.store.Pending.TransitionStatus(ctx, pending.ID, store.PendingStatusActive, status, externalRef)
	if err != nil {
		s.logger.Warn("update pending status failed", "id", pending.ID, "err", err)
	} else if !transitioned {
		s.logger.Warn("pending status already transitioned", "id", pending.ID, "target", status)
	}

	s.cleanupPromptMessage(ctx, *pending, groupCfg, status, !approve)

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

// StartPendingExpirySweeper periodically enforces Web Captcha challenge timeouts until ctx is cancelled.
func (s *Service) StartPendingExpirySweeper(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			expired, err := s.store.Pending.ListExpiredActive(ctx, now, 100)
			if err != nil {
				s.logger.WarnContext(ctx, "list expired pending verifications failed", "err", err)
				continue
			}
			for _, p := range expired {
				if err := s.ExpirePending(ctx, p); err != nil {
					s.logger.WarnContext(ctx, "expire pending verification failed", "id", p.ID, "err", err)
				}
			}
		}
	}
}

// ExpirePending handles a single timed-out verification record according to web_captcha.on_timeout.
// When on_timeout is "reject" (default), join requests are declined and post_join members are kicked
// (never permanently banned).
func (s *Service) ExpirePending(ctx context.Context, p store.PendingVerification) error {
	mu := s.lockPending(p.ID)
	mu.Lock()
	defer mu.Unlock()

	cur, found, err := s.store.Pending.GetByExternalRef(ctx, p.ExternalRef)
	if err != nil {
		return err
	}
	if !found && p.Status == store.PendingStatusActive {
		cur, found, err = s.store.Pending.GetActive(ctx, p.ChatID, p.UserID)
		if err != nil {
			return err
		}
	}
	if !found {
		return nil
	}
	if cur.Status != store.PendingStatusActive && cur.Status != store.PendingStatusEvaluating {
		return nil
	}

	onTimeout := config.DefaultWebCaptchaOnTimeout
	if s.cfg != nil && s.cfg.WebCaptcha.OnTimeout != "" {
		onTimeout = s.cfg.WebCaptcha.OnTimeout
	}

	groupCfg, err := s.getGroupConfig(ctx, cur.ChatID)
	if err != nil {
		s.logger.WarnContext(ctx, "load group config during expiry failed", "chat_id", cur.ChatID, "err", err)
	}

	var action string
	switch onTimeout {
	case config.WebCaptchaOnTimeoutKeepPending:
		action = "timeout_keep_pending"
		if cur.Mode == domain.ModeJoinRequest && cur.QueryID != "" {
			if err := s.bot.AnswerChatJoinRequestQuery(ctx, &telego.AnswerChatJoinRequestQueryParams{
				ChatJoinRequestQueryID: cur.QueryID,
				Result:                 "queue",
			}); err != nil {
				s.logger.WarnContext(ctx, "guard bot queue on timeout failed", "id", cur.ID, "err", err)
			}
		}
	default: // reject (never permanently ban)
		switch cur.Mode {
		case domain.ModeJoinRequest:
			if cur.QueryID != "" {
				if err := s.bot.AnswerChatJoinRequestQuery(ctx, &telego.AnswerChatJoinRequestQueryParams{
					ChatJoinRequestQueryID: cur.QueryID,
					Result:                 "decline",
				}); err != nil {
					s.logger.WarnContext(ctx, "guard bot decline on timeout failed", "id", cur.ID, "err", err)
				}
				action = "timeout_guard_decline"
			} else {
				if err := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
					ChatID: telego.ChatID{ID: cur.ChatID},
					UserID: cur.UserID,
				}); err != nil {
					s.logger.WarnContext(ctx, "decline join_request on timeout failed", "id", cur.ID, "err", err)
				}
				action = "timeout_decline"
			}
		case domain.ModePostJoin:
			// Always kick on captcha timeout — never permanently ban even if group fail_action is ban.
			s.joinMsgTracker.RecordRejection(cur.ChatID, cur.UserID)
			if _, err := s.applyPostJoinFailAction(ctx, cur.ChatID, cur.UserID, domain.FailActionKick); err != nil {
				s.logger.WarnContext(ctx, "kick post_join member on timeout failed", "id", cur.ID, "err", err)
			}
			action = "timeout_kick"
		default:
			action = "timeout_expired"
		}
	}

	// Always transition out of active/evaluating so expired entries never retry infinitely.
	transitioned, err := s.store.Pending.TransitionStatus(ctx, cur.ID, cur.Status, store.PendingStatusExpired, cur.ExternalRef)
	if err != nil {
		return err
	}
	if !transitioned {
		return nil
	}

	s.cleanupPromptMessage(ctx, *cur, groupCfg, store.PendingStatusExpired, onTimeout != config.WebCaptchaOnTimeoutKeepPending)

	_ = s.store.Audit.Insert(ctx, store.AuditEntry{
		ChatID:    cur.ChatID,
		UserID:    cur.UserID,
		Mode:      cur.Mode,
		Verdict:   "timeout",
		Action:    action,
		Result:    cur.Result,
		CreatedAt: time.Now().UTC(),
	})
	s.logger.InfoContext(ctx, "pending verification expired",
		"chat_id", cur.ChatID,
		"user_id", cur.UserID,
		"pending_id", cur.ID,
		"mode", string(cur.Mode),
		"on_timeout", onTimeout,
		"action", action,
		"external_ref", cur.ExternalRef,
	)
	return nil
}

func (s *Service) cleanupPromptMessage(ctx context.Context, p store.PendingVerification, groupCfg domain.GroupConfig, finalStatus string, deleteServiceMsg bool) {
	if s.bot == nil {
		return
	}
	switch p.Mode {
	case domain.ModePostJoin:
		if p.MessageID > 0 {
			s.deleteGroupMessage(ctx, p.ChatID, p.MessageID, "pending_prompt")
		}
		if deleteServiceMsg {
			serviceMsgID := p.ServiceMessageID
			if serviceMsgID <= 0 {
				serviceMsgID = s.joinMsgTracker.ConsumeJoin(p.ChatID, p.UserID)
			}
			if serviceMsgID > 0 {
				s.deleteGroupMessage(ctx, p.ChatID, serviceMsgID, "join_service_message")
			}
		}
	case domain.ModeJoinRequest:
		if p.MessageID <= 0 || p.UserChatID == 0 {
			return
		}
		loc := i18n.ResolveLocale(groupCfg.BotLanguage, "")
		title := s.GetGroupTitle(ctx, p.ChatID)
		if title == "" {
			title = fmt.Sprintf("%d", p.ChatID)
		}
		isChannel := groupCfg.IsChannel() || s.isChannelChat(ctx, p.ChatID)
		var key i18n.Key
		switch finalStatus {
		case store.PendingStatusApproved:
			if isChannel {
				key = i18n.KeyFallbackDMApprovedChannel
			} else {
				key = i18n.KeyFallbackDMApproved
			}
		case store.PendingStatusRejected:
			if isChannel {
				key = i18n.KeyFallbackDMRejectedChannel
			} else {
				key = i18n.KeyFallbackDMRejected
			}
		default:
			if isChannel {
				key = i18n.KeyFallbackDMExpiredChannel
			} else {
				key = i18n.KeyFallbackDMExpired
			}
		}
		_, _ = s.bot.EditMessageText(ctx, &telego.EditMessageTextParams{
			ChatID:    tu.ID(p.UserChatID),
			MessageID: p.MessageID,
			Text:      i18n.T(loc, key, html.EscapeString(title)),
			ParseMode: telego.ModeHTML,
		})
	}
}

func (s *Service) recordPendingAndInvokeFallback(ctx context.Context, req FallbackRequest) error {
	pending := store.PendingVerification{
		ID:               req.PendingID,
		ChatID:           req.ChatID,
		UserID:           req.UserID,
		UserChatID:       req.UserChatID,
		Mode:             req.Mode,
		Reason:           string(req.Reason),
		Status:           store.PendingStatusActive,
		MessageID:        req.PromptMessageID,
		ServiceMessageID: req.ServiceMessageID,
		Result:           req.Evaluation,
	}
	outcome, fbErr := s.fallback.Handle(ctx, req)
	if fbErr != nil {
		s.logger.WarnContext(ctx, "fallback handler failed; keeping pending", "chat_id", req.ChatID, "user_id", req.UserID, "reason", req.Reason, "err", fbErr)
		// Preserve pre-persisted external_ref/expires_at if the fallback handler generated them before failing.
		if outcome.MessageID > 0 {
			pending.MessageID = outcome.MessageID
		}
		if outcome.ExternalRef != "" {
			pending.ExternalRef = outcome.ExternalRef
		}
		if !outcome.ExpiresAt.IsZero() {
			pending.ExpiresAt = outcome.ExpiresAt
		}
	} else {
		if outcome.MessageID > 0 {
			pending.MessageID = outcome.MessageID
		}
		pending.ExternalRef = outcome.ExternalRef
		pending.ExpiresAt = outcome.ExpiresAt
	}
	if req.Mode == domain.ModePostJoin && req.PromptMessageID > 0 && !outcome.Handled && s.bot != nil {
		loc := i18n.ResolveLocale(req.GroupConfig.BotLanguage, req.Profile.LanguageCode)
		mention := formatUserMention(req.UserID, req.Profile.DisplayName())
		if _, editErr := s.bot.EditMessageText(ctx, &telego.EditMessageTextParams{
			ChatID:    tu.ID(req.ChatID),
			MessageID: req.PromptMessageID,
			Text:      i18n.T(loc, i18n.KeyPostJoinPendingNotice, mention),
			ParseMode: telego.ModeHTML,
		}); editErr != nil {
			s.logger.DebugContext(ctx, "edit post_join pending notice failed",
				"chat_id", req.ChatID,
				"user_id", req.UserID,
				"message_id", req.PromptMessageID,
				"err", editErr,
			)
		}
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
