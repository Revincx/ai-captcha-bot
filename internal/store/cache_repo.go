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

// CacheEntry represents a persisted AI decision cache row.
type CacheEntry struct {
	Key         string
	ChatID      int64
	UserID      int64
	ProfileHash string
	Result      domain.EvaluationResult
	ExpiresAt   time.Time
	CreatedAt   time.Time
}

// CacheRepo manages L2 SQLite persistence for cached AI evaluation results.
type CacheRepo struct {
	db *sql.DB
}

func (r *CacheRepo) Get(ctx context.Context, key string, now time.Time) (*CacheEntry, bool, error) {
	var e CacheEntry
	var raw string
	var expiresUnix, createdUnix int64
	err := r.db.QueryRowContext(
		ctx,
		`SELECT cache_key, chat_id, user_id, profile_hash, result_json, expires_at, created_at
		 FROM decision_cache WHERE cache_key = ?`,
		key,
	).Scan(&e.Key, &e.ChatID, &e.UserID, &e.ProfileHash, &raw, &expiresUnix, &createdUnix)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("query decision_cache: %w", err)
	}
	e.ExpiresAt = time.Unix(expiresUnix, 0).UTC()
	e.CreatedAt = time.Unix(createdUnix, 0).UTC()
	if !e.ExpiresAt.After(now) {
		_, _ = r.db.ExecContext(ctx, `DELETE FROM decision_cache WHERE cache_key = ?`, key)
		return nil, false, nil
	}
	if err := json.Unmarshal([]byte(raw), &e.Result); err != nil {
		return nil, false, fmt.Errorf("unmarshal decision_cache: %w", err)
	}
	return &e, true, nil
}

func (r *CacheRepo) Set(ctx context.Context, e CacheEntry) error {
	raw, err := json.Marshal(e.Result)
	if err != nil {
		return fmt.Errorf("marshal decision_cache: %w", err)
	}
	_, err = r.db.ExecContext(
		ctx,
		`INSERT INTO decision_cache (cache_key, chat_id, user_id, profile_hash, result_json, expires_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(cache_key) DO UPDATE SET
		   profile_hash = excluded.profile_hash,
		   result_json  = excluded.result_json,
		   expires_at   = excluded.expires_at,
		   created_at   = excluded.created_at`,
		e.Key, e.ChatID, e.UserID, e.ProfileHash, string(raw), e.ExpiresAt.Unix(), e.CreatedAt.Unix(),
	)
	if err != nil {
		return fmt.Errorf("upsert decision_cache: %w", err)
	}
	return nil
}

func (r *CacheRepo) DeleteUser(ctx context.Context, chatID, userID int64) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM decision_cache WHERE chat_id = ? AND user_id = ?`, chatID, userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *CacheRepo) DeleteGroup(ctx context.Context, chatID int64) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM decision_cache WHERE chat_id = ?`, chatID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *CacheRepo) PruneExpired(ctx context.Context, now time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM decision_cache WHERE expires_at <= ?`, now.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *CacheRepo) CountByGroup(ctx context.Context, chatID int64, now time.Time) (int, error) {
	var n int
	err := r.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM decision_cache WHERE chat_id = ? AND expires_at > ?`,
		chatID, now.Unix(),
	).Scan(&n)
	return n, err
}
