package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/revincx/ai-captcha-bot/internal/domain"
)

const (
	AuditEventVerification    = "verification"
	AuditEventPendingResolved = "pending_resolved"
	AuditEventRateLimit       = "rate_limit"
	AuditEventAdminManual     = "admin_manual"
)

// NewAuditEventID generates a globally unique RFC 9562 UUIDv7 identifier
// (falling back to UUIDv4 only if time-ordered generation fails).
func NewAuditEventID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.New().String()
	}
	return id.String()
}

// AuditEntry records a completed moderation, fallback, rate-limit, or manual admin event.
type AuditEntry struct {
	EventID       string
	EventType     string
	ChatID        int64
	UserID        int64
	Username      string
	ActorID       int64
	ActorUsername string
	Mode          domain.VerificationMode
	Verdict       string
	Action        string
	Detail        string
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

// AuditRepo writes, queries, and aggregates audit_logs rows.
type AuditRepo struct {
	db *sql.DB
}

func (r *AuditRepo) Insert(ctx context.Context, e AuditEntry) (string, error) {
	if e.EventID == "" {
		e.EventID = NewAuditEventID()
	}
	if e.EventType == "" {
		e.EventType = AuditEventVerification
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}
	resultJSON := "{}"
	if e.Result != nil {
		raw, err := json.Marshal(e.Result)
		if err != nil {
			return "", fmt.Errorf("marshal audit result: %w", err)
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
		   (event_id, event_type, chat_id, user_id, username, actor_id, actor_username, mode, verdict, action, detail, composite_risk, from_cache, provider, result_json, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.EventID, e.EventType, e.ChatID, e.UserID, e.Username, e.ActorID, e.ActorUsername,
		string(e.Mode), e.Verdict, e.Action, e.Detail,
		e.CompositeRisk, fromCache, e.Provider, resultJSON, e.CreatedAt.Unix(),
	)
	if err != nil {
		return "", err
	}
	return e.EventID, nil
}

// GetByEventID looks up a single audit log row by its public UUID event_id.
func (r *AuditRepo) GetByEventID(ctx context.Context, eventID string) (*AuditEntry, bool, error) {
	if eventID == "" {
		return nil, false, nil
	}
	var (
		e           AuditEntry
		mode        string
		fromCache   int
		resultJSON  string
		createdUnix int64
	)
	err := r.db.QueryRowContext(
		ctx,
		`SELECT event_id, event_type, chat_id, user_id, username, actor_id, actor_username,
		        mode, verdict, action, detail, composite_risk, from_cache, provider, result_json, created_at
		 FROM audit_logs
		 WHERE event_id = ?`,
		eventID,
	).Scan(
		&e.EventID, &e.EventType, &e.ChatID, &e.UserID, &e.Username, &e.ActorID, &e.ActorUsername,
		&mode, &e.Verdict, &e.Action, &e.Detail, &e.CompositeRisk, &fromCache, &e.Provider, &resultJSON, &createdUnix,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	e.Mode = domain.VerificationMode(mode)
	e.FromCache = fromCache == 1
	e.CreatedAt = time.Unix(createdUnix, 0).UTC()
	if resultJSON != "" && resultJSON != "{}" {
		var res domain.EvaluationResult
		if err := json.Unmarshal([]byte(resultJSON), &res); err == nil {
			e.Result = &res
		}
	}
	return &e, true, nil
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
