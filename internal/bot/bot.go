package bot

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoapi"
	th "github.com/mymmrac/telego/telegohandler"
	tu "github.com/mymmrac/telego/telegoutil"

	"github.com/revincx/ai-captcha-bot/internal/cache"
	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/evaluator"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/provider"
	"github.com/revincx/ai-captcha-bot/internal/store"
	"github.com/revincx/ai-captcha-bot/internal/webcaptcha"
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
	pendingLocks       keyedMutex[string]
	joinGate           inFlightGate[chatUserKey]
	rateLimiter        *userRateLimiter
	joinMsgTracker     postJoinMsgTracker
	joinServiceMsgWait time.Duration

	auditDispOnce sync.Once
	auditDisp     *auditDispatcher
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
	var rlCfg config.RateLimitConfig
	if cfg != nil {
		rlCfg = cfg.RateLimit
	}
	return &Service{
		bot:         bot,
		cfg:         cfg,
		store:       st,
		cache:       decCache,
		registry:    registry,
		evaluator:   eval,
		fallback:    fallback,
		httpClient:  &http.Client{Timeout: cfg.Telegram.DownloadTimeout},
		logger:      logger,
		owners:      owners,
		adminCache:  make(map[adminCacheKey]adminCacheEntry),
		chatCache:   make(map[int64]chatMetaEntry),
		rateLimiter: newUserRateLimiter(rlCfg),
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

func (s *Service) defaultChallengeTTL() time.Duration {
	if s.cfg != nil && s.cfg.WebCaptcha.ChallengeTTL >= time.Duration(domain.MinChallengeTTLSec)*time.Second {
		return s.cfg.WebCaptcha.ChallengeTTL
	}
	return config.DefaultWebCaptchaChallengeTTL
}

func (s *Service) effectiveChallengeTTL(cfg domain.GroupConfig) time.Duration {
	if cfg.ChallengeTTLSec >= domain.MinChallengeTTLSec {
		return time.Duration(cfg.ChallengeTTLSec) * time.Second
	}
	return s.defaultChallengeTTL()
}

func (s *Service) effectiveChallengeTTLSec(cfg domain.GroupConfig) int {
	return int(s.effectiveChallengeTTL(cfg) / time.Second)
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

func (s *Service) lockPending(id string) func() {
	return s.pendingLocks.Lock(id)
}

func (s *Service) isRateLimitGloballyEnabled() bool {
	return s.rateLimiter != nil && s.rateLimiter.Enabled()
}

func (s *Service) isRateLimitEnabled(groupCfg domain.GroupConfig) bool {
	return s.isRateLimitGloballyEnabled() && groupCfg.IsRateLimitEnabled()
}

// RecordCaptchaExhausted implements webcaptcha.CaptchaExhaustionObserver so repeated
// Turnstile failures extend the user's rejection cooldown across retries.
func (s *Service) RecordCaptchaExhausted(chatID, userID int64) {
	if !s.isRateLimitGloballyEnabled() {
		return
	}
	if s.store != nil && s.store.Groups != nil {
		if groupCfg, err := s.getGroupConfig(context.Background(), chatID); err == nil && !groupCfg.IsRateLimitEnabled() {
			return
		}
	}
	s.rateLimiter.RecordRejection(chatID, userID)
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
		if s.auditDisp != nil {
			s.auditDisp.Stop(stopCtx)
		}
		return nil
	case err := <-errCh:
		if s.auditDisp != nil {
			drainCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.auditDisp.Stop(drainCtx)
			cancel()
		}
		return err
	}
}

func (s *Service) registerHandlers(bh *th.BotHandler) {
	bh.HandleChatJoinRequest(s.handleChatJoinRequest)
	bh.HandleChatMember(s.handleChatMember)
	bh.HandleMyChatMember(s.handleMyChatMember)
	bh.HandleMessage(s.handleNewChatMembersMessage, func(_ context.Context, update telego.Update) bool {
		return update.Message != nil && isJoinServiceMessage(*update.Message)
	})
	bh.HandleMessage(s.handleLeftChatMemberMessage, func(_ context.Context, update telego.Update) bool {
		return update.Message != nil && update.Message.LeftChatMember != nil
	})

	bh.HandleMessage(s.handleStartCommand, th.CommandEqual("start"))
	bh.HandleMessage(s.handleHelpCommand, th.CommandEqual("help"))
	bh.HandleMessage(s.handleSettingsCommand, th.Or(th.CommandEqual("settings"), th.CommandEqual("config")))
	bh.HandleMessage(s.handleModeCommand, th.CommandEqual("mode"))
	bh.HandleMessage(s.handleForceCaptchaCommand, th.CommandEqual("forcecaptcha"))
	bh.HandleMessage(s.handleSetTTLCommand, th.CommandEqual("setttl"))
	bh.HandleMessage(s.handleStatusCommand, th.CommandEqual("status"))
	bh.HandleMessage(s.handleCheckCommand, th.CommandEqual("check"))
	bh.HandleMessage(s.handleCacheCommand, th.CommandEqual("cache"))
	bh.HandleMessage(s.handleSetLangCommand, th.CommandEqual("setlang"))
	bh.HandleMessage(s.handleSetRulesCommand, th.CommandEqual("setrules"))
	bh.HandleMessage(s.handleSetLogChannelCommand, th.CommandEqual("setlogchannel"))

	bh.HandleCallbackQuery(s.handleMenuCallback, th.CallbackDataPrefix("m:"))
	bh.HandleCallbackQuery(s.handlePostJoinAdminCallback, th.CallbackDataPrefix("pj:"))
}

func (s *Service) registerCommands(ctx context.Context) {
	enCmds := []telego.BotCommand{
		{Command: "settings", Description: "Open settings panel"},
		{Command: "mode", Description: "Switch verification mode"},
	}
	if s.isWebCaptchaEnabled() {
		enCmds = append(enCmds,
			telego.BotCommand{Command: "forcecaptcha", Description: "Toggle Force Web Captcha"},
			telego.BotCommand{Command: "setttl", Description: "Set verification timeout"},
		)
	}
	enCmds = append(enCmds,
		telego.BotCommand{Command: "status", Description: "View chat settings and stats"},
		telego.BotCommand{Command: "check", Description: "Dry-run user risk evaluation"},
		telego.BotCommand{Command: "cache", Description: "View or clear evaluation cache"},
		telego.BotCommand{Command: "setlang", Description: "Set bot display language"},
		telego.BotCommand{Command: "setrules", Description: "Set custom rules"},
		telego.BotCommand{Command: "setlogchannel", Description: "Set or clear audit log chat"},
		telego.BotCommand{Command: "help", Description: "Show help and permissions"},
	)
	if err := s.bot.SetMyCommands(ctx, &telego.SetMyCommandsParams{Commands: enCmds}); err != nil {
		s.logger.Warn("setMyCommands (default/en) failed", "err", err)
	} else {
		s.logger.Info("bot commands registered", "lang", "default", "count", len(enCmds))
	}

	zhCmds := []telego.BotCommand{
		{Command: "settings", Description: "打开设置面板"},
		{Command: "mode", Description: "切换验证方式"},
	}
	if s.isWebCaptchaEnabled() {
		zhCmds = append(zhCmds,
			telego.BotCommand{Command: "forcecaptcha", Description: "开关强制网页人机验证"},
			telego.BotCommand{Command: "setttl", Description: "设置验证超时时间"},
		)
	}
	zhCmds = append(zhCmds,
		telego.BotCommand{Command: "status", Description: "查看当前设置和统计"},
		telego.BotCommand{Command: "check", Description: "测试用户风险评分"},
		telego.BotCommand{Command: "cache", Description: "查看或清空缓存"},
		telego.BotCommand{Command: "setlang", Description: "设置界面语言"},
		telego.BotCommand{Command: "setrules", Description: "设置自定义审核规则"},
		telego.BotCommand{Command: "setlogchannel", Description: "设置或清空审计日志目标"},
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

	unlock := s.lockPending(pending.ID)
	defer unlock()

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
	actionFailed := false
	verdict := string(domain.VerdictReject)
	if approve {
		verdict = string(domain.VerdictApprove)
		status = store.PendingStatusApproved
		switch pending.Mode {
		case domain.ModeJoinRequest:
			if pending.QueryID != "" {
				if err := s.bot.AnswerChatJoinRequestQuery(ctx, &telego.AnswerChatJoinRequestQueryParams{
					ChatJoinRequestQueryID: pending.QueryID,
					Result:                 "approve",
				}); err != nil {
					if isQueryIDInvalidError(err) {
						if fbErr := s.bot.ApproveChatJoinRequest(ctx, &telego.ApproveChatJoinRequestParams{
							ChatID: telego.ChatID{ID: chatID},
							UserID: userID,
						}); fbErr == nil {
							action = "approve_pending_fallback"
							break
						} else {
							return s.classifyTelegramResolveError(ctx, pending, groupCfg, true, externalRef, fbErr)
						}
					}
					return s.classifyTelegramResolveError(ctx, pending, groupCfg, true, externalRef, err)
				}
				action = "guard_approve_pending"
			} else {
				if err := s.bot.ApproveChatJoinRequest(ctx, &telego.ApproveChatJoinRequestParams{
					ChatID: telego.ChatID{ID: chatID},
					UserID: userID,
				}); err != nil {
					return s.classifyTelegramResolveError(ctx, pending, groupCfg, true, externalRef, err)
				}
				action = "approve_pending"
			}
		case domain.ModePostJoin:
			if member, ok := s.getChatMemberBestEffort(ctx, chatID, userID); ok {
				if isUnrestrictedChatMember(member) {
					s.finalizePendingRecord(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusApproved, string(domain.VerdictApprove), "already_unrestricted_approved", externalRef, false)
					return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeAlreadyApproved, State: "approved", Terminal: true}
				}
				if member.MemberStatus() == telego.MemberStatusBanned {
					s.joinMsgTracker.RecordRejection(chatID, userID)
					s.finalizePendingRecord(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusRejected, string(domain.VerdictReject), "already_banned_rejected", externalRef, true)
					return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeAlreadyRejected, State: "rejected", Terminal: true}
				}
				if member.MemberStatus() == telego.MemberStatusLeft {
					s.joinMsgTracker.RecordRejection(chatID, userID)
					s.finalizePendingRecord(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusClosed, "closed", "user_not_in_chat", externalRef, true)
					return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeUserNotInChat, State: "handled", Terminal: true}
				}
			}
			if err := s.restoreMemberPermissions(ctx, chatID, userID); err != nil {
				return s.classifyTelegramResolveError(ctx, pending, groupCfg, true, externalRef, err)
			}
			action = "unrestrict_pending"
		default:
			return fmt.Errorf("unsupported pending mode %q", pending.Mode)
		}
	} else {
		status = store.PendingStatusRejected
		switch pending.Mode {
		case domain.ModeJoinRequest:
			shouldBan := s.shouldBanOnJoinRequestReject(groupCfg) &&
				pending.Reason != string(FallbackReasonAPIError) &&
				pending.Reason != string(FallbackReasonTimeout)
			if pending.QueryID != "" {
				if err := s.bot.AnswerChatJoinRequestQuery(ctx, &telego.AnswerChatJoinRequestQueryParams{
					ChatJoinRequestQueryID: pending.QueryID,
					Result:                 "decline",
				}); err != nil {
					return s.classifyTelegramResolveError(ctx, pending, groupCfg, false, externalRef, err)
				}
				action = "guard_decline_pending"
				if shouldBan {
					action = "guard_decline_ban_pending"
					actionFailed = s.banJoinRequestUser(ctx, chatID, userID, action)
				}
			} else {
				if err := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
					ChatID: telego.ChatID{ID: chatID},
					UserID: userID,
				}); err != nil {
					return s.classifyTelegramResolveError(ctx, pending, groupCfg, false, externalRef, err)
				}
				action = "decline_pending"
				if shouldBan {
					action = "decline_ban_pending"
					actionFailed = s.banJoinRequestUser(ctx, chatID, userID, action)
				}
			}
		case domain.ModePostJoin:
			if member, ok := s.getChatMemberBestEffort(ctx, chatID, userID); ok {
				if member.MemberStatus() == telego.MemberStatusBanned {
					s.joinMsgTracker.RecordRejection(chatID, userID)
					s.finalizePendingRecord(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusRejected, string(domain.VerdictReject), "already_banned_rejected", externalRef, true)
					return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeAlreadyRejected, State: "rejected", Terminal: true}
				}
				if member.MemberStatus() == telego.MemberStatusLeft {
					s.joinMsgTracker.RecordRejection(chatID, userID)
					s.finalizePendingRecord(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusClosed, "closed", "user_not_in_chat", externalRef, true)
					return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeUserNotInChat, State: "handled", Terminal: true}
				}
			}
			if groupCfg.FailAction != domain.FailActionMute {
				s.joinMsgTracker.RecordRejection(chatID, userID)
			}
			act, err := s.applyPostJoinFailAction(ctx, chatID, userID, groupCfg.FailAction)
			if err != nil {
				return s.classifyTelegramResolveError(ctx, pending, groupCfg, false, externalRef, err)
			}
			action = act + "_pending"
		default:
			return fmt.Errorf("unsupported pending mode %q", pending.Mode)
		}
	}

	s.finalizePendingRecordWithAudit(ctx, pending, groupCfg, store.PendingStatusActive, status, verdict, action, externalRef, !approve, store.AuditEventPendingResolved, nil, "", "", actionFailed)
	return nil
}

func (s *Service) finalizePendingRecord(
	ctx context.Context,
	pending *store.PendingVerification,
	groupCfg domain.GroupConfig,
	fromStatus, targetStatus, verdict, action, externalRef string,
	deleteServiceMsg bool,
) {
	s.finalizePendingRecordWithAudit(ctx, pending, groupCfg, fromStatus, targetStatus, verdict, action, externalRef, deleteServiceMsg, store.AuditEventPendingResolved, nil, "", "", false)
}

func (s *Service) finalizePendingRecordWithAudit(
	ctx context.Context,
	pending *store.PendingVerification,
	groupCfg domain.GroupConfig,
	fromStatus, targetStatus, verdict, action, externalRef string,
	deleteServiceMsg bool,
	eventType string,
	actor *telego.User,
	targetUsername, targetDisplayName string,
	actionFailed bool,
) {
	transitioned, err := s.store.Pending.TransitionStatus(ctx, pending.ID, fromStatus, targetStatus, externalRef)
	if err != nil {
		s.logger.WarnContext(ctx, "update pending status failed", "id", pending.ID, "target", targetStatus, "err", err)
	} else if !transitioned {
		s.logger.WarnContext(ctx, "pending status already transitioned", "id", pending.ID, "from", fromStatus, "target", targetStatus)
	}

	s.cleanupPromptMessage(ctx, *pending, groupCfg, targetStatus, deleteServiceMsg)

	if eventType == "" {
		eventType = store.AuditEventPendingResolved
	}
	if strings.TrimSpace(targetUsername) == "" {
		targetUsername = pending.Username
	}
	if strings.TrimSpace(targetDisplayName) == "" {
		targetDisplayName = pending.DisplayName
	}
	var actorID int64
	var actorUsername, actorDisplayName string
	if actor != nil {
		actorID = actor.ID
		actorUsername = actor.Username
		actorDisplayName = userDisplayName(*actor)
	}
	s.recordAudit(ctx, groupCfg, store.AuditEntry{
		EventType:     eventType,
		ChatID:        pending.ChatID,
		UserID:        pending.UserID,
		Username:      targetUsername,
		ActorID:       actorID,
		ActorUsername: actorUsername,
		Mode:          pending.Mode,
		Verdict:       verdict,
		Action:        action,
		Result:        pending.Result,
		CreatedAt:     time.Now().UTC(),
	}, auditEventMeta{
		UserDisplayName:  targetDisplayName,
		ActorDisplayName: actorDisplayName,
		ActionFailed:     actionFailed,
	})
	s.logger.InfoContext(ctx, "pending verification resolved",
		"chat_id", pending.ChatID,
		"user_id", pending.UserID,
		"pending_id", pending.ID,
		"mode", string(pending.Mode),
		"target_status", targetStatus,
		"verdict", verdict,
		"action", action,
		"external_ref", externalRef,
	)
}

func telegramErrInfo(err error) (code int, upperDesc string, isTelegramAPI bool) {
	if err == nil {
		return 0, "", false
	}
	var tgErr *telegoapi.Error
	if errors.As(err, &tgErr) && tgErr != nil {
		return tgErr.ErrorCode, strings.ToUpper(tgErr.Description), true
	}
	return 0, strings.ToUpper(err.Error()), false
}

func isQueryIDInvalidError(err error) bool {
	_, upperDesc, _ := telegramErrInfo(err)
	return strings.Contains(upperDesc, "QUERY_ID_INVALID")
}

func isActiveChatMember(m telego.ChatMember) bool {
	if m == nil {
		return false
	}
	switch m.MemberStatus() {
	case telego.MemberStatusMember, telego.MemberStatusAdministrator, telego.MemberStatusCreator:
		return true
	case telego.MemberStatusRestricted:
		if r, ok := m.(*telego.ChatMemberRestricted); ok {
			return r.IsMember
		}
	}
	return false
}

func isUnrestrictedChatMember(m telego.ChatMember) bool {
	if m == nil {
		return false
	}
	switch m.MemberStatus() {
	case telego.MemberStatusMember, telego.MemberStatusAdministrator, telego.MemberStatusCreator:
		return true
	case telego.MemberStatusRestricted:
		if r, ok := m.(*telego.ChatMemberRestricted); ok {
			return r.IsMember && r.CanSendMessages
		}
	}
	return false
}

func (s *Service) getChatMemberBestEffort(ctx context.Context, chatID, userID int64) (telego.ChatMember, bool) {
	if s.bot == nil {
		return nil, false
	}
	member, err := s.bot.GetChatMember(ctx, &telego.GetChatMemberParams{
		ChatID: telego.ChatID{ID: chatID},
		UserID: userID,
	})
	if err != nil || member == nil {
		return nil, false
	}
	return member, true
}

func (s *Service) classifyTelegramResolveError(
	ctx context.Context,
	pending *store.PendingVerification,
	groupCfg domain.GroupConfig,
	approve bool,
	externalRef string,
	apiCallErr error,
) error {
	errCode, upperDesc, isTG := telegramErrInfo(apiCallErr)

	// 1. User is already in the group/channel.
	if strings.Contains(upperDesc, "USER_ALREADY_PARTICIPANT") {
		s.finalizePendingRecord(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusApproved, string(domain.VerdictApprove), "already_participant_approved", externalRef, false)
		return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeAlreadyApproved, State: "approved", Terminal: true, Err: apiCallErr}
	}

	// 2. Join request or Guard query no longer exists (handled by admin or withdrawn by user).
	if strings.Contains(upperDesc, "HIDE_REQUESTER_MISSING") || strings.Contains(upperDesc, "QUERY_ID_INVALID") {
		if member, ok := s.getChatMemberBestEffort(ctx, pending.ChatID, pending.UserID); ok {
			if isActiveChatMember(member) {
				s.finalizePendingRecord(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusApproved, string(domain.VerdictApprove), "already_approved_reconciled", externalRef, false)
				return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeAlreadyApproved, State: "approved", Terminal: true, Err: apiCallErr}
			}
			if member.MemberStatus() == telego.MemberStatusBanned {
				s.finalizePendingRecord(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusRejected, string(domain.VerdictReject), "already_rejected_reconciled", externalRef, false)
				return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeAlreadyRejected, State: "rejected", Terminal: true, Err: apiCallErr}
			}
		}
		s.finalizePendingRecord(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusClosed, "closed", "request_already_handled", externalRef, false)
		return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeRequestAlreadyHandled, State: "handled", Terminal: true, Err: apiCallErr}
	}

	// 3. User is no longer a participant in post_join mode.
	if strings.Contains(upperDesc, "USER_NOT_PARTICIPANT") {
		if pending.Mode == domain.ModePostJoin {
			s.joinMsgTracker.RecordRejection(pending.ChatID, pending.UserID)
		}
		s.finalizePendingRecord(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusClosed, "closed", "user_not_in_chat", externalRef, pending.Mode == domain.ModePostJoin)
		return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeUserNotInChat, State: "handled", Terminal: true, Err: apiCallErr}
	}

	// 4. Target user is already an admin/owner.
	if strings.Contains(upperDesc, "USER_IS_ADMINISTRATOR") ||
		strings.Contains(upperDesc, "CAN'T RESTRICT CHAT OWNER") ||
		strings.Contains(upperDesc, "CAN'T REMOVE CHAT OWNER") {
		if approve {
			s.finalizePendingRecord(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusApproved, string(domain.VerdictApprove), "already_admin_approved", externalRef, false)
			return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeAlreadyApproved, State: "approved", Terminal: true, Err: apiCallErr}
		}
		s.finalizePendingRecord(ctx, pending, groupCfg, store.PendingStatusActive, store.PendingStatusClosed, "closed", "target_is_admin", externalRef, false)
		return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeBotPermissionDenied, State: "resolve_error", Terminal: true, Err: apiCallErr}
	}

	// 5. Bot lacks admin rights or was kicked/removed.
	if (isTG && errCode == http.StatusForbidden) ||
		strings.Contains(upperDesc, "CHAT_ADMIN_REQUIRED") ||
		strings.Contains(upperDesc, "NOT ENOUGH RIGHTS") ||
		strings.Contains(upperDesc, "HAVE NO RIGHTS") ||
		strings.Contains(upperDesc, "BOT WAS KICKED") ||
		strings.Contains(upperDesc, "BOT IS NOT A MEMBER") ||
		strings.Contains(upperDesc, "CHAT_WRITE_FORBIDDEN") ||
		strings.Contains(upperDesc, "METHOD IS AVAILABLE ONLY FOR SUPERGROUPS") {
		return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeBotPermissionDenied, State: "resolve_error", Terminal: true, Err: apiCallErr}
	}

	// 6. Telegram user/chat capacity limits.
	if strings.Contains(upperDesc, "USER_CHANNELS_TOO_MUCH") ||
		strings.Contains(upperDesc, "CHANNELS_TOO_MUCH") ||
		strings.Contains(upperDesc, "USERS_TOO_MUCH") {
		return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeTelegramLimit, State: "resolve_error", Terminal: true, Err: apiCallErr}
	}

	// 7. Transient network / timeout / rate-limit / server errors.
	if errors.Is(apiCallErr, context.DeadlineExceeded) || !isTG || errCode == http.StatusTooManyRequests || errCode >= http.StatusInternalServerError {
		return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeTransient, State: "resolve_error", Terminal: false, Err: apiCallErr}
	}

	// 8. Other non-retryable 4xx Telegram API errors.
	return &webcaptcha.ResolveError{Code: webcaptcha.ResolveCodeFailed, State: "resolve_error", Terminal: true, Err: apiCallErr}
}

// StartPendingExpirySweeper periodically enforces Web Captcha challenge timeouts until ctx is cancelled.
func (s *Service) StartPendingExpirySweeper(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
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
	unlock := s.lockPending(p.ID)
	defer unlock()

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
	var actionFailed bool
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
		} else if cur.Mode == domain.ModePostJoin {
			if member, ok := s.getChatMemberBestEffort(ctx, cur.ChatID, cur.UserID); ok {
				if isUnrestrictedChatMember(member) {
					s.finalizePendingRecord(ctx, cur, groupCfg, cur.Status, store.PendingStatusApproved, string(domain.VerdictApprove), "timeout_already_approved", cur.ExternalRef, false)
					return nil
				}
				if member.MemberStatus() == telego.MemberStatusBanned {
					s.joinMsgTracker.RecordRejection(cur.ChatID, cur.UserID)
					s.finalizePendingRecord(ctx, cur, groupCfg, cur.Status, store.PendingStatusRejected, string(domain.VerdictReject), "timeout_already_banned", cur.ExternalRef, true)
					return nil
				}
				if member.MemberStatus() == telego.MemberStatusLeft {
					s.joinMsgTracker.RecordRejection(cur.ChatID, cur.UserID)
					s.finalizePendingRecord(ctx, cur, groupCfg, cur.Status, store.PendingStatusClosed, "closed", "timeout_already_left", cur.ExternalRef, true)
					return nil
				}
			}
		}
	default: // reject (never permanently ban)
		if s.isRateLimitEnabled(groupCfg) {
			s.rateLimiter.RecordRejection(cur.ChatID, cur.UserID)
		}
		switch cur.Mode {
		case domain.ModeJoinRequest:
			if cur.QueryID != "" {
				if err := s.bot.AnswerChatJoinRequestQuery(ctx, &telego.AnswerChatJoinRequestQueryParams{
					ChatJoinRequestQueryID: cur.QueryID,
					Result:                 "decline",
				}); err != nil {
					actionFailed = true
					s.logger.WarnContext(ctx, "guard bot decline on timeout failed", "id", cur.ID, "err", err)
				}
				action = "timeout_guard_decline"
			} else {
				if err := s.bot.DeclineChatJoinRequest(ctx, &telego.DeclineChatJoinRequestParams{
					ChatID: telego.ChatID{ID: cur.ChatID},
					UserID: cur.UserID,
				}); err != nil {
					actionFailed = true
					s.logger.WarnContext(ctx, "decline join_request on timeout failed", "id", cur.ID, "err", err)
				}
				action = "timeout_decline"
			}
		case domain.ModePostJoin:
			if member, ok := s.getChatMemberBestEffort(ctx, cur.ChatID, cur.UserID); ok {
				if isUnrestrictedChatMember(member) {
					s.finalizePendingRecord(ctx, cur, groupCfg, cur.Status, store.PendingStatusApproved, string(domain.VerdictApprove), "timeout_already_approved", cur.ExternalRef, false)
					return nil
				}
				if member.MemberStatus() == telego.MemberStatusBanned {
					s.joinMsgTracker.RecordRejection(cur.ChatID, cur.UserID)
					s.finalizePendingRecord(ctx, cur, groupCfg, cur.Status, store.PendingStatusRejected, string(domain.VerdictReject), "timeout_already_banned", cur.ExternalRef, true)
					return nil
				}
				if member.MemberStatus() == telego.MemberStatusLeft {
					s.joinMsgTracker.RecordRejection(cur.ChatID, cur.UserID)
					s.finalizePendingRecord(ctx, cur, groupCfg, cur.Status, store.PendingStatusClosed, "closed", "timeout_already_left", cur.ExternalRef, true)
					return nil
				}
			}
			// Always kick on captcha timeout — never permanently ban even if group fail_action is ban.
			s.joinMsgTracker.RecordRejection(cur.ChatID, cur.UserID)
			if _, err := s.applyPostJoinFailAction(ctx, cur.ChatID, cur.UserID, domain.FailActionKick); err != nil {
				actionFailed = true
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

	// For post_join, any non-approved timeout (including keep_pending) cleans up residual service messages.
	s.cleanupPromptMessage(ctx, *cur, groupCfg, store.PendingStatusExpired, cur.Mode == domain.ModePostJoin)

	s.recordAudit(ctx, groupCfg, store.AuditEntry{
		EventType: store.AuditEventPendingResolved,
		ChatID:    cur.ChatID,
		UserID:    cur.UserID,
		Username:  cur.Username,
		Mode:      cur.Mode,
		Verdict:   "timeout",
		Action:    action,
		Result:    cur.Result,
		CreatedAt: time.Now().UTC(),
	}, auditEventMeta{
		UserDisplayName: cur.DisplayName,
		ActionFailed:    actionFailed,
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
			joinRefUnix := int64(0)
			if !p.CreatedAt.IsZero() {
				joinRefUnix = p.CreatedAt.Unix()
			}
			if p.ServiceMessageID > 0 {
				s.deleteGroupMessage(ctx, p.ChatID, p.ServiceMessageID, "join_service_message")
				if extra := s.joinMsgTracker.ConsumeJoin(p.ChatID, p.UserID); extra > 0 && extra != p.ServiceMessageID {
					s.deleteGroupMessage(ctx, p.ChatID, extra, "join_service_message")
				}
			} else if serviceMsgID := s.joinMsgTracker.ConsumeJoinOrExpectLateDelete(p.ChatID, p.UserID, joinRefUnix); serviceMsgID > 0 {
				s.deleteGroupMessage(ctx, p.ChatID, serviceMsgID, "join_service_message")
			}
		} else if finalStatus == store.PendingStatusApproved {
			s.joinMsgTracker.ClearOnApproval(p.ChatID, p.UserID)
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
		case store.PendingStatusClosed:
			if isChannel {
				key = i18n.KeyFallbackDMClosedChannel
			} else {
				key = i18n.KeyFallbackDMClosed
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
	unlock := s.lockPending(req.PendingID)
	defer unlock()
	return s.recordPendingAndInvokeFallbackLocked(ctx, req)
}

// recordPendingAndInvokeFallbackLocked requires the caller to hold s.lockPending(req.PendingID).
func (s *Service) recordPendingAndInvokeFallbackLocked(ctx context.Context, req FallbackRequest) error {
	if req.Mode == domain.ModeJoinRequest && s.store != nil && s.store.Pending != nil {
		if existing, found, err := s.store.Pending.GetActive(ctx, req.ChatID, req.UserID); err == nil && found &&
			existing.Mode == domain.ModeJoinRequest && existing.MessageID > 0 && existing.UserChatID != 0 {
			s.cleanupPromptMessage(ctx, *existing, req.GroupConfig, store.PendingStatusClosed, false)
		}
	}
	pending := store.PendingVerification{
		ID:               req.PendingID,
		ChatID:           req.ChatID,
		UserID:           req.UserID,
		UserChatID:       req.UserChatID,
		Username:         req.Profile.Username,
		DisplayName:      req.Profile.DisplayName(),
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
	if req.Mode == domain.ModePostJoin && !outcome.Handled && s.bot != nil {
		loc := i18n.ResolveLocale(req.GroupConfig.BotLanguage, req.Profile.LanguageCode)
		mention := formatUserMention(req.UserID, req.Profile.DisplayName())
		text := i18n.T(loc, i18n.KeyPostJoinPendingNotice, mention)
		kb := postJoinAdminKeyboard(loc, req.ChatID, req.UserID)
		edited := false
		if req.PromptMessageID > 0 {
			if _, editErr := s.bot.EditMessageText(ctx, &telego.EditMessageTextParams{
				ChatID:      tu.ID(req.ChatID),
				MessageID:   req.PromptMessageID,
				Text:        text,
				ParseMode:   telego.ModeHTML,
				ReplyMarkup: kb,
			}); editErr == nil {
				edited = true
			} else {
				s.logger.DebugContext(ctx, "edit post_join pending notice failed; falling back to sendMessage",
					"chat_id", req.ChatID,
					"user_id", req.UserID,
					"message_id", req.PromptMessageID,
					"err", editErr,
				)
			}
		}
		if !edited {
			params := tu.Message(tu.ID(req.ChatID), text).WithParseMode(telego.ModeHTML).WithReplyMarkup(kb)
			if req.ServiceMessageID > 0 {
				params = params.WithReplyParameters(&telego.ReplyParameters{
					MessageID:                req.ServiceMessageID,
					AllowSendingWithoutReply: true,
				})
			}
			if msg, sendErr := s.bot.SendMessage(ctx, params); sendErr == nil && msg != nil {
				pending.MessageID = msg.MessageID
			} else if sendErr != nil {
				s.logger.DebugContext(ctx, "send post_join pending notice failed",
					"chat_id", req.ChatID,
					"user_id", req.UserID,
					"err", sendErr,
				)
			}
		}
	}
	if req.Mode == domain.ModePostJoin && pending.ServiceMessageID <= 0 {
		if lateID := s.joinMsgTracker.PeekJoin(req.ChatID, req.UserID); lateID > 0 {
			pending.ServiceMessageID = lateID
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

func clampTempBanUntil(now, until time.Time) time.Time {
	minUntil := now.Add(config.MinRateLimitBanDuration)
	maxUntil := now.Add(config.MaxRateLimitBanDuration)
	if until.Before(minUntil) {
		return minUntil
	}
	if until.After(maxUntil) {
		return maxUntil
	}
	return until
}

func (s *Service) tempBanRateLimitedUser(
	ctx context.Context,
	groupCfg domain.GroupConfig,
	chatID, userID int64,
	username, displayName, chatType, queryID string,
	mode domain.VerificationMode,
	serviceMsgID int,
	decision rateLimitDecision,
) {
	now := time.Now().UTC()
	until := clampTempBanUntil(now, decision.Until)
	effectiveChatType := strings.TrimSpace(chatType)
	if effectiveChatType == "" {
		effectiveChatType = strings.TrimSpace(groupCfg.ChatType)
	}
	// Never call BanChatMember with UntilDate on basic groups (Telegram ignores until_date and permanently bans).
	canTempBan := s.bot != nil && s.rateLimiter != nil && s.rateLimiter.BanDuration() > 0 &&
		!strings.EqualFold(effectiveChatType, domain.ChatTypeGroup)

	var action string
	banDurSec := 0
	switch mode {
	case domain.ModeJoinRequest:
		s.declineJoinRequestFast(ctx, chatID, userID, queryID)
		if canTempBan {
			if err := s.bot.BanChatMember(ctx, &telego.BanChatMemberParams{
				ChatID:    telego.ChatID{ID: chatID},
				UserID:    userID,
				UntilDate: until.Unix(),
			}); err != nil {
				s.logger.WarnContext(ctx, "rate limit temp ban failed for join_request; falling back to local block window",
					"chat_id", chatID,
					"user_id", userID,
					"chat_type", effectiveChatType,
					"until", until.Format(time.RFC3339),
					"err", err,
				)
				action = "rate_limit_decline"
			} else {
				action = "temp_ban"
				banDurSec = int(s.rateLimiter.BanDuration() / time.Second)
			}
		} else {
			action = "rate_limit_decline"
		}
	case domain.ModePostJoin:
		inFlightPrompt, inFlightServiceMsgID, joinDate, _ := s.joinMsgTracker.ResolveInFlight(chatID, userID)
		if serviceMsgID <= 0 {
			serviceMsgID = inFlightServiceMsgID
		}
		s.joinMsgTracker.RecordRejection(chatID, userID)
		if canTempBan {
			if err := s.bot.BanChatMember(ctx, &telego.BanChatMemberParams{
				ChatID:    telego.ChatID{ID: chatID},
				UserID:    userID,
				UntilDate: until.Unix(),
			}); err != nil {
				s.logger.WarnContext(ctx, "rate limit temp ban failed for post_join; falling back to kick",
					"chat_id", chatID,
					"user_id", userID,
					"chat_type", effectiveChatType,
					"until", until.Format(time.RFC3339),
					"err", err,
				)
				if s.bot != nil {
					_, _ = s.applyPostJoinFailAction(ctx, chatID, userID, domain.FailActionKick)
				}
				action = "rate_limit_kick"
			} else {
				action = "temp_ban"
				banDurSec = int(s.rateLimiter.BanDuration() / time.Second)
			}
		} else {
			if s.bot != nil {
				_, _ = s.applyPostJoinFailAction(ctx, chatID, userID, domain.FailActionKick)
			}
			action = "rate_limit_kick"
		}
		s.cleanupPostJoinRejectionMessagesAt(ctx, chatID, userID, inFlightPrompt, serviceMsgID, joinDate)
	default:
		action = "rate_limit_block"
	}

	s.cancelPendingOnRateLimit(ctx, groupCfg, chatID, userID)

	detail := fmt.Sprintf("attempts=%d", decision.Attempts)
	if banDurSec > 0 {
		detail = fmt.Sprintf("ban_sec=%d;attempts=%d", banDurSec, decision.Attempts)
	}
	s.recordAudit(ctx, groupCfg, store.AuditEntry{
		EventType: store.AuditEventRateLimit,
		ChatID:    chatID,
		UserID:    userID,
		Username:  username,
		Mode:      mode,
		Verdict:   "rate_limited",
		Action:    action,
		Detail:    detail,
		CreatedAt: now,
	}, auditEventMeta{
		UserDisplayName: displayName,
		RateLimitBanSec: banDurSec,
	})
	s.logger.InfoContext(ctx, "user rate limited",
		"chat_id", chatID,
		"user_id", userID,
		"username", username,
		"chat_type", effectiveChatType,
		"mode", string(mode),
		"action", action,
		"reason", decision.Reason,
		"attempts", decision.Attempts,
		"until", until.Format(time.RFC3339),
	)
}

func (s *Service) cancelPendingOnRateLimit(ctx context.Context, groupCfg domain.GroupConfig, chatID, userID int64) {
	if s.store == nil || s.store.Pending == nil {
		return
	}
	pending, found, err := s.store.Pending.GetActiveOrEvaluating(ctx, chatID, userID)
	if err != nil || !found {
		return
	}
	unlock := s.lockPending(pending.ID)
	defer unlock()

	cur, found, err := s.store.Pending.GetActiveOrEvaluating(ctx, chatID, userID)
	if err != nil || !found {
		return
	}
	if transitioned, err := s.store.Pending.TransitionStatus(ctx, cur.ID, cur.Status, store.PendingStatusRejected, cur.ExternalRef); err == nil && transitioned {
		s.cleanupPromptMessage(ctx, *cur, groupCfg, store.PendingStatusRejected, true)
	}
}

func makePendingID(chatID, userID int64, mode domain.VerificationMode) string {
	return fmt.Sprintf("%d:%d:%s", chatID, userID, mode)
}
