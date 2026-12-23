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
	PendingStatusEvaluating = "evaluating"
	PendingStatusActive     = "pending"
	PendingStatusApproved   = "approved"
	PendingStatusRejected   = "rejected"
	PendingStatusExpired    = "expired"
	PendingStatusClosed     = "closed"
)

// PendingVerification tracks users/join-requests held pending for uncertain/error/timeout cases
// and stores fields (UserChatID, QueryID, ExternalRef, MessageID) for Mini App CAPTCHA & Guard Bot flows.
type PendingVerification struct {
	ID               string
	ChatID           int64
	UserID           int64
	UserChatID       int64
	QueryID          string
	Username         string
	DisplayName      string
	Mode             domain.VerificationMode
	Reason           string
	Status           string
	ExternalRef      string
	MessageID        int
	ServiceMessageID int
	Result           *domain.EvaluationResult
	ExpiresAt        time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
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
		   (id, chat_id, user_id, user_chat_id, query_id, username, display_name, mode, reason, status, external_ref, message_id, service_message_id, result_json, expires_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   user_chat_id       = excluded.user_chat_id,
		   query_id           = excluded.query_id,
		   username           = COALESCE(NULLIF(excluded.username, ''), pending_verifications.username),
		   display_name       = COALESCE(NULLIF(excluded.display_name, ''), pending_verifications.display_name),
		   reason             = excluded.reason,
		   status             = excluded.status,
		   external_ref       = excluded.external_ref,
		   message_id         = excluded.message_id,
		   service_message_id = excluded.service_message_id,
		   result_json        = excluded.result_json,
		   expires_at         = excluded.expires_at,
		   updated_at         = excluded.updated_at`,
		p.ID, p.ChatID, p.UserID, p.UserChatID, p.QueryID, p.Username, p.DisplayName, string(p.Mode), p.Reason, p.Status,
		p.ExternalRef, p.MessageID, p.ServiceMessageID, resultJSON, expiresUnix, p.CreatedAt.Unix(), p.UpdatedAt.Unix(),
	)
	if err != nil {
		return fmt.Errorf("upsert pending_verifications %s: %w", p.ID, err)
	}
	return nil
}

func (r *PendingRepo) GetActive(ctx context.Context, chatID, userID int64) (*PendingVerification, bool, error) {
	row := r.db.QueryRowContext(
		ctx,
		`SELECT id, chat_id, user_id, user_chat_id, query_id, username, display_name, mode, reason, status, external_ref, message_id, service_message_id, result_json, expires_at, created_at, updated_at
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

// GetActiveOrEvaluating returns the latest pending or evaluating verification record for (chatID, userID).
func (r *PendingRepo) GetActiveOrEvaluating(ctx context.Context, chatID, userID int64) (*PendingVerification, bool, error) {
	row := r.db.QueryRowContext(
		ctx,
		`SELECT id, chat_id, user_id, user_chat_id, query_id, username, display_name, mode, reason, status, external_ref, message_id, service_message_id, result_json, expires_at, created_at, updated_at
		 FROM pending_verifications
		 WHERE chat_id = ? AND user_id = ? AND status IN (?, ?)
		 ORDER BY updated_at DESC LIMIT 1`,
		chatID, userID, PendingStatusActive, PendingStatusEvaluating,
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

// GetByExternalRef looks up the latest verification record matching externalRef regardless of status
// so the Mini App can render evaluating/approved/rejected/expired/challenge states accurately.
func (r *PendingRepo) GetByExternalRef(ctx context.Context, externalRef string) (*PendingVerification, bool, error) {
	if externalRef == "" {
		return nil, false, nil
	}
	row := r.db.QueryRowContext(
		ctx,
		`SELECT id, chat_id, user_id, user_chat_id, query_id, username, display_name, mode, reason, status, external_ref, message_id, service_message_id, result_json, expires_at, created_at, updated_at
		 FROM pending_verifications
		 WHERE external_ref = ?
		 ORDER BY updated_at DESC LIMIT 1`,
		externalRef,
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

// TransitionStatus atomically moves a pending record from fromStatus to toStatus.
// Returns (true, nil) if the row transitioned, or (false, nil) if it was no longer in fromStatus.
func (r *PendingRepo) TransitionStatus(ctx context.Context, id, fromStatus, toStatus, externalRef string) (bool, error) {
	res, err := r.db.ExecContext(
		ctx,
		`UPDATE pending_verifications
		 SET status = ?, external_ref = COALESCE(NULLIF(?, ''), external_ref), updated_at = ?
		 WHERE id = ? AND status = ?`,
		toStatus, externalRef, time.Now().UTC().Unix(), id, fromStatus,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ListExpiredActive returns pending or evaluating records whose expires_at timestamp has passed.
func (r *PendingRepo) ListExpiredActive(ctx context.Context, now time.Time, limit int) ([]PendingVerification, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT id, chat_id, user_id, user_chat_id, query_id, username, display_name, mode, reason, status, external_ref, message_id, service_message_id, result_json, expires_at, created_at, updated_at
		 FROM pending_verifications
		 WHERE status IN (?, ?) AND expires_at > 0 AND expires_at <= ?
		 ORDER BY expires_at ASC LIMIT ?`,
		PendingStatusActive, PendingStatusEvaluating, now.UTC().Unix(), limit,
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

// SetServiceMessageIDIfEmpty backfills service_message_id on an active or evaluating
// pending verification when the Telegram join service message arrives after the record
// was initially persisted.
func (r *PendingRepo) SetServiceMessageIDIfEmpty(ctx context.Context, id string, serviceMessageID int) (bool, error) {
	if id == "" || serviceMessageID <= 0 {
		return false, nil
	}
	res, err := r.db.ExecContext(
		ctx,
		`UPDATE pending_verifications
		 SET service_message_id = ?, updated_at = ?
		 WHERE id = ? AND status IN (?, ?) AND service_message_id = 0`,
		serviceMessageID, time.Now().UTC().Unix(), id, PendingStatusActive, PendingStatusEvaluating,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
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
		`SELECT id, chat_id, user_id, user_chat_id, query_id, username, display_name, mode, reason, status, external_ref, message_id, service_message_id, result_json, expires_at, created_at, updated_at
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
		&p.ID, &p.ChatID, &p.UserID, &p.UserChatID, &p.QueryID, &p.Username, &p.DisplayName, &mode, &p.Reason, &p.Status,
		&p.ExternalRef, &p.MessageID, &p.ServiceMessageID, &resultJSON, &expiresUnix, &createdUnix, &updatedUnix,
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
