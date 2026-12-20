package main

import (
	"context"
	"flag"
	"log/slog"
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.NewSQLite(cfg.Storage.SQLitePath)
	if err != nil {
		logger.Error("init sqlite store failed", "path", cfg.Storage.SQLitePath, "err", err)
		os.Exit(1)
	}
	defer func() {
		if closeErr := st.Close(); closeErr != nil {
			logger.Warn("close sqlite store error", "err", closeErr)
		}
	}()

	decCache := cache.NewDecisionCache(st.Cache, cfg.Cache.KeyMode, cfg.Cache.MemoryMaxEntries, logger)
	decCache.StartCleaner(ctx, cfg.Cache.CleanupInterval)

	registry, err := provider.NewRegistry(ctx, cfg.AI, nil)
	if err != nil {
		logger.Error("init AI provider registry failed", "err", err)
		os.Exit(1)
	}
	logger.Info("AI providers initialized", "default", registry.DefaultName(), "providers", registry.Names())

	eval := evaluator.New(registry, decCache, cfg.AI.AllowGroupProviderOverride, cfg.AI.Timeout)

	tgBot, err := telego.NewBot(cfg.Telegram.Token)
	if err != nil {
		logger.Error("init telego bot failed", "err", err)
		os.Exit(1)
	}

	// Default fallback keeps borderline/error/timeout entries pending in SQLite
	// until a future fallback verification flow (e.g. Telegram Mini App CAPTCHA) is plugged in.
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

	if err := svc.Run(ctx); err != nil {
		logger.Error("bot stopped with error", "err", err)
		os.Exit(1)
	}
	logger.Info("bot shut down gracefully")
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
