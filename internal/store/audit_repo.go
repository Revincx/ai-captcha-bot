package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/revincx/ai-captcha-bot/internal/domain"
)

// AuditEntry records a completed moderation or fallback decision for observability and /status metrics.
type AuditEntry struct {
	ChatID        int64
	UserID        int64
	Username      string
	Mode          domain.VerificationMode
	Verdict       string
	Action        string
	CompositeRisk float64
	FromCache     bool
	Provider      string
	Result        *domain.EvaluationResult
	CreatedAt     time.Time
}

// AuditStats aggregates audit outcomes for a group over a time window.
type AuditStats struct {
	Total      int
	Approved   int
	Rejected   int
	Borderline int
	Errors     int
	CacheHits  int
}

// AuditRepo writes and aggregates audit_logs rows.
type AuditRepo struct {
	db *sql.DB
}

func (r *AuditRepo) Insert(ctx context.Context, e AuditEntry) error {
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}
	resultJSON := "{}"
	if e.Result != nil {
		raw, err := json.Marshal(e.Result)
		if err != nil {
			return fmt.Errorf("marshal audit result: %w", err)
		}
		resultJSON = string(raw)
	}
	fromCache := 0
	if e.FromCache {
		fromCache = 1
	}
	_, err := r.db.ExecContext(
		ctx,
		`INSERT INTO audit_logs
		   (chat_id, user_id, username, mode, verdict, action, composite_risk, from_cache, provider, result_json, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ChatID, e.UserID, e.Username, string(e.Mode), e.Verdict, e.Action,
		e.CompositeRisk, fromCache, e.Provider, resultJSON, e.CreatedAt.Unix(),
	)
	return err
}

func (r *AuditRepo) StatsSince(ctx context.Context, chatID int64, since time.Time) (AuditStats, error) {
	var s AuditStats
	err := r.db.QueryRowContext(
		ctx,
		`SELECT
		   COUNT(*),
		   COALESCE(SUM(CASE WHEN verdict = 'approve' THEN 1 ELSE 0 END), 0),
		   COALESCE(SUM(CASE WHEN verdict = 'reject' THEN 1 ELSE 0 END), 0),
		   COALESCE(SUM(CASE WHEN verdict = 'borderline' THEN 1 ELSE 0 END), 0),
		   COALESCE(SUM(CASE WHEN verdict IN ('api_error', 'timeout') THEN 1 ELSE 0 END), 0),
		   COALESCE(SUM(CASE WHEN from_cache = 1 THEN 1 ELSE 0 END), 0)
		 FROM audit_logs
		 WHERE chat_id = ? AND created_at >= ?`,
		chatID, since.Unix(),
	).Scan(&s.Total, &s.Approved, &s.Rejected, &s.Borderline, &s.Errors, &s.CacheHits)
	return s, err
}
