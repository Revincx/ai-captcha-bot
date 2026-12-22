package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/mymmrac/telego"

	"github.com/revincx/ai-captcha-bot/internal/bot"
	"github.com/revincx/ai-captcha-bot/internal/cache"
	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/evaluator"
	"github.com/revincx/ai-captcha-bot/internal/provider"
	"github.com/revincx/ai-captcha-bot/internal/store"
	"github.com/revincx/ai-captcha-bot/internal/webcaptcha"
)

func main() {
	configPath := flag.String("config", "config.yaml", "path to YAML configuration file")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		slog.Error("load config failed", "path", *configPath, "err", err)
		os.Exit(1)
	}

	logger := newLogger(cfg.Log)
	slog.SetDefault(logger)

	logger.Info("starting ai-captcha-bot",
		"config_path", *configPath,
		"log_level", cfg.Log.Level,
		"log_format", cfg.Log.Format,
		"telegram_mode", cfg.Telegram.Mode,
		"telegram_api_url", redactURL(cfg.Telegram.APIURL),
		"telegram_local_file_dir", cfg.Telegram.LocalFileDir,
		"sqlite_path", cfg.Storage.SQLitePath,
		"ai_enabled", cfg.AI.IsEnabled(),
		"web_captcha_enabled", cfg.WebCaptcha.Enabled,
		"cache_key_mode", cfg.Cache.KeyMode,
		"cache_default_ttl", cfg.Cache.DefaultTTL.String(),
		"rate_limit_enabled", cfg.RateLimit.IsEnabled(),
		"rate_limit_window", cfg.RateLimit.Window.String(),
		"rate_limit_max_attempts", cfg.RateLimit.EffectiveMaxAttempts(),
		"rate_limit_ban_duration", cfg.RateLimit.EffectiveBanDuration().String(),
		"default_provider", cfg.AI.DefaultProvider,
		"allow_group_provider_override", cfg.AI.AllowGroupProviderOverride,
		"ai_timeout", cfg.AI.Timeout.String(),
		"ai_max_retries", cfg.AI.MaxRetries,
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.NewSQLite(cfg.Storage.SQLitePath)
	if err != nil {
		logger.Error("init sqlite store failed", "path", cfg.Storage.SQLitePath, "err", err)
		os.Exit(1)
	}
	logger.Info("sqlite store initialized", "path", cfg.Storage.SQLitePath)
	defer func() {
		if closeErr := st.Close(); closeErr != nil {
			logger.Warn("close sqlite store error", "err", closeErr)
		}
	}()

	var (
		decCache *cache.DecisionCache
		registry *provider.Registry
		eval     *evaluator.Evaluator
	)
	if cfg.AI.IsEnabled() {
		decCache = cache.NewDecisionCache(st.Cache, cfg.Cache.KeyMode, cfg.Cache.MemoryMaxEntries, logger)
		decCache.StartCleaner(ctx, cfg.Cache.CleanupInterval)
		logger.Info("decision cache initialized",
			"key_mode", cfg.Cache.KeyMode,
			"max_entries", cfg.Cache.MemoryMaxEntries,
			"cleanup_interval", cfg.Cache.CleanupInterval.String(),
		)

		registry, err = provider.NewRegistry(ctx, cfg.AI, nil, logger)
		if err != nil {
			logger.Error("init AI provider registry failed", "err", err)
			os.Exit(1)
		}
		summaries := make([]string, 0, len(registry.Names()))
		for _, name := range registry.Names() {
			if info, ok := registry.Info(name); ok {
				summaries = append(summaries, fmt.Sprintf("%s(%s/%s)", info.Name, info.Type, info.Model))
			}
		}
		logger.Info("AI providers initialized", "default", registry.DefaultName(), "providers", summaries)

		eval = evaluator.New(registry, decCache, cfg.AI.AllowGroupProviderOverride, cfg.AI.Timeout, logger)
	} else {
		logger.Info("AI evaluation disabled; incoming verifications will directly use web captcha")
	}

	tgBot, err := newTelegoBot(cfg.Telegram)
	if err != nil {
		logger.Error("init telego bot failed", "err", err)
		os.Exit(1)
	}

	// Default fallback keeps borderline/error/timeout entries pending in SQLite.
	// When web_captcha.enabled is true, attach the Telegram Mini App Cloudflare Turnstile handler
	// and run its HTTP/HTTPS server alongside the bot.
	svc := bot.NewService(
		tgBot,
		cfg,
		st,
		decCache,
		registry,
		eval,
		bot.NewKeepPendingFallbackHandler(),
		logger,
	)

	if cfg.WebCaptcha.Enabled {
		svc.SetFallbackHandler(bot.NewWebCaptchaFallbackHandler(
			tgBot,
			st.Pending,
			cfg.WebCaptcha,
			svc.BotUsername,
			logger,
		))
		webSrv, err := webcaptcha.NewServer(cfg.WebCaptcha, cfg.Telegram.Token, st.Pending, svc, logger)
		if err != nil {
			logger.Error("init web captcha server failed", "err", err)
			os.Exit(1)
		}
		logger.Info("web captcha fallback enabled",
			"listen_addr", cfg.WebCaptcha.ListenAddr,
			"public_url", cfg.WebCaptcha.PublicURL,
			"tls_enabled", cfg.WebCaptcha.TLS.Enabled,
			"guard_bot_mode", cfg.WebCaptcha.GuardBotMode,
			"on_timeout", cfg.WebCaptcha.OnTimeout,
			"challenge_ttl", cfg.WebCaptcha.ChallengeTTL.String(),
		)

		runCtx, runCancel := context.WithCancel(ctx)
		defer runCancel()

		errCh := make(chan error, 2)
		go func() {
			errCh <- webSrv.Start(runCtx)
		}()
		go func() {
			errCh <- svc.Run(runCtx)
		}()

		firstErr := <-errCh
		runCancel()
		secondErr := <-errCh
		if firstErr != nil {
			logger.Error("service stopped with error", "err", firstErr)
			os.Exit(1)
		}
		if secondErr != nil {
			logger.Error("service stopped with error", "err", secondErr)
			os.Exit(1)
		}
		logger.Info("bot and web captcha server shut down gracefully")
		return
	}

	if err := svc.Run(ctx); err != nil {
		logger.Error("bot stopped with error", "err", err)
		os.Exit(1)
	}
	logger.Info("bot shut down gracefully")
}

func newTelegoBot(cfg config.TelegramConfig) (*telego.Bot, error) {
	var opts []telego.BotOption
	if cfg.APIURL != "" {
		opts = append(opts, telego.WithAPIServer(cfg.APIURL))
	}
	return telego.NewBot(cfg.Token, opts...)
}

func redactURL(raw string) string {
	if raw == "" {
		return "default"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "<invalid>"
	}
	return u.Redacted()
}

func newLogger(logCfg config.LogConfig) *slog.Logger {
	var level slog.Level
	switch strings.ToLower(strings.TrimSpace(logCfg.Level)) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: level}
	if strings.EqualFold(logCfg.Format, "json") {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}
