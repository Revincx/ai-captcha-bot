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

const (
	PendingStatusActive   = "pending"
	PendingStatusApproved = "approved"
	PendingStatusRejected = "rejected"
	PendingStatusExpired  = "expired"
)

// PendingVerification tracks users/join-requests held pending for uncertain/error/timeout cases
// and reserves fields (UserChatID, ExternalRef) for future Mini App CAPTCHA fallback integration.
type PendingVerification struct {
	ID          string
	ChatID      int64
	UserID      int64
	UserChatID  int64
	Mode        domain.VerificationMode
	Reason      string
	Status      string
	ExternalRef string
	MessageID   int
	Result      *domain.EvaluationResult
	ExpiresAt   time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// PendingRepo manages pending_verifications records.
type PendingRepo struct {
	db *sql.DB
}

func (r *PendingRepo) Upsert(ctx context.Context, p PendingVerification) error {
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	if p.Status == "" {
		p.Status = PendingStatusActive
	}
	resultJSON := ""
	if p.Result != nil {
		raw, err := json.Marshal(p.Result)
		if err != nil {
			return fmt.Errorf("marshal pending result: %w", err)
		}
		resultJSON = string(raw)
	}
	var expiresUnix int64
	if !p.ExpiresAt.IsZero() {
		expiresUnix = p.ExpiresAt.Unix()
	}

	_, err := r.db.ExecContext(
		ctx,
		`INSERT INTO pending_verifications
		   (id, chat_id, user_id, user_chat_id, mode, reason, status, external_ref, message_id, result_json, expires_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   user_chat_id = excluded.user_chat_id,
		   reason       = excluded.reason,
		   status       = excluded.status,
		   external_ref = excluded.external_ref,
		   message_id   = excluded.message_id,
		   result_json  = excluded.result_json,
		   expires_at   = excluded.expires_at,
		   updated_at   = excluded.updated_at`,
		p.ID, p.ChatID, p.UserID, p.UserChatID, string(p.Mode), p.Reason, p.Status,
		p.ExternalRef, p.MessageID, resultJSON, expiresUnix, p.CreatedAt.Unix(), p.UpdatedAt.Unix(),
	)
	if err != nil {
		return fmt.Errorf("upsert pending_verifications %s: %w", p.ID, err)
	}
	return nil
}

func (r *PendingRepo) GetActive(ctx context.Context, chatID, userID int64) (*PendingVerification, bool, error) {
	row := r.db.QueryRowContext(
		ctx,
		`SELECT id, chat_id, user_id, user_chat_id, mode, reason, status, external_ref, message_id, result_json, expires_at, created_at, updated_at
		 FROM pending_verifications
		 WHERE chat_id = ? AND user_id = ? AND status = ?
		 ORDER BY updated_at DESC LIMIT 1`,
		chatID, userID, PendingStatusActive,
	)
	p, err := scanPending(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return p, true, nil
}

func (r *PendingRepo) UpdateStatus(ctx context.Context, id, status, externalRef string) error {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE pending_verifications
		 SET status = ?, external_ref = COALESCE(NULLIF(?, ''), external_ref), updated_at = ?
		 WHERE id = ?`,
		status, externalRef, time.Now().UTC().Unix(), id,
	)
	return err
}

func (r *PendingRepo) CountActiveByGroup(ctx context.Context, chatID int64) (int, error) {
	var n int
	err := r.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM pending_verifications WHERE chat_id = ? AND status = ?`,
		chatID, PendingStatusActive,
	).Scan(&n)
	return n, err
}

func (r *PendingRepo) ListActiveByGroup(ctx context.Context, chatID int64, limit int) ([]PendingVerification, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, chat_id, user_id, user_chat_id, mode, reason, status, external_ref, message_id, result_json, expires_at, created_at, updated_at
		 FROM pending_verifications
		 WHERE chat_id = ? AND status = ?
		 ORDER BY updated_at DESC LIMIT ?`,
		chatID, PendingStatusActive, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PendingVerification
	for rows.Next() {
		p, err := scanPending(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

type scannable interface {
	Scan(dest ...any) error
}

func scanPending(row scannable) (*PendingVerification, error) {
	var p PendingVerification
	var mode, resultJSON string
	var expiresUnix, createdUnix, updatedUnix int64
	if err := row.Scan(
		&p.ID, &p.ChatID, &p.UserID, &p.UserChatID, &mode, &p.Reason, &p.Status,
		&p.ExternalRef, &p.MessageID, &resultJSON, &expiresUnix, &createdUnix, &updatedUnix,
	); err != nil {
		return nil, err
	}
	p.Mode = domain.VerificationMode(mode)
	if expiresUnix > 0 {
		p.ExpiresAt = time.Unix(expiresUnix, 0).UTC()
	}
	p.CreatedAt = time.Unix(createdUnix, 0).UTC()
	p.UpdatedAt = time.Unix(updatedUnix, 0).UTC()
	if resultJSON != "" {
		var res domain.EvaluationResult
		if err := json.Unmarshal([]byte(resultJSON), &res); err == nil {
			p.Result = &res
		}
	}
	return &p, nil
}
