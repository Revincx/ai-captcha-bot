package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/revincx/ai-captcha-bot/internal/domain"
)

// GroupRepo manages persistent per-group verification configurations.
type GroupRepo struct {
	db *sql.DB
}

// Get returns the stored GroupConfig for chatID, or found=false if none exists yet.
func (r *GroupRepo) Get(ctx context.Context, chatID int64) (domain.GroupConfig, bool, error) {
	var raw string
	var mode string
	var updatedUnix int64
	err := r.db.QueryRowContext(
		ctx,
		`SELECT mode, config_json, updated_at FROM group_configs WHERE chat_id = ?`,
		chatID,
	).Scan(&mode, &raw, &updatedUnix)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.GroupConfig{}, false, nil
	}
	if err != nil {
		return domain.GroupConfig{}, false, fmt.Errorf("query group_configs %d: %w", chatID, err)
	}
	var cfg domain.GroupConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return domain.GroupConfig{}, false, fmt.Errorf("unmarshal group_configs %d: %w", chatID, err)
	}
	cfg.ChatID = chatID
	cfg.Mode = domain.VerificationMode(mode)
	cfg.UpdatedAt = time.Unix(updatedUnix, 0).UTC()
	return cfg, true, nil
}

// Save upserts a GroupConfig atomically.
func (r *GroupRepo) Save(ctx context.Context, cfg domain.GroupConfig) error {
	if !cfg.Mode.Valid() {
		return fmt.Errorf("invalid verification mode %q", cfg.Mode)
	}
	now := time.Now().UTC()
	cfg.UpdatedAt = now
	raw, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal group_configs %d: %w", cfg.ChatID, err)
	}
	_, err = r.db.ExecContext(
		ctx,
		`INSERT INTO group_configs (chat_id, mode, config_json, updated_at)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(chat_id) DO UPDATE SET
		   mode = excluded.mode,
		   config_json = excluded.config_json,
		   updated_at = excluded.updated_at`,
		cfg.ChatID, string(cfg.Mode), string(raw), now.Unix(),
	)
	if err != nil {
		return fmt.Errorf("upsert group_configs %d: %w", cfg.ChatID, err)
	}
	return nil
}

// SetMode atomically updates a group's mutually-exclusive VerificationMode.
func (r *GroupRepo) SetMode(ctx context.Context, cfg domain.GroupConfig, mode domain.VerificationMode) (domain.GroupConfig, error) {
	if !mode.Valid() {
		return domain.GroupConfig{}, fmt.Errorf("invalid verification mode %q", mode)
	}
	cfg.Mode = mode
	if err := r.Save(ctx, cfg); err != nil {
		return domain.GroupConfig{}, err
	}
	return cfg, nil
}
