package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/revincx/ai-captcha-bot/internal/domain"
)

func TestSQLiteStore_GroupsCachePendingAudit(t *testing.T) {
	ctx := context.Background()
	s, err := NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer s.Close()

	// Groups: atomic mutually-exclusive mode switch
	_, found, err := s.Groups.Get(ctx, -1001)
	if err != nil || found {
		t.Fatalf("expected missing group, got found=%v err=%v", found, err)
	}
	cfg := domain.DefaultGroupConfig(-1001, domain.GroupDefaults{
		Mode:             domain.ModeJoinRequest,
		BorderlineAction: domain.BorderlinePending,
		ErrorPolicy:      domain.ErrorPolicyPending,
		FailAction:       domain.FailActionKick,
		CacheEnabled:     true,
		CacheTTLSec:      3600,
	})
	if err := s.Groups.Save(ctx, cfg); err != nil {
		t.Fatalf("Save group: %v", err)
	}
	got, found, err := s.Groups.Get(ctx, -1001)
	if err != nil || !found || got.Mode != domain.ModeJoinRequest {
		t.Fatalf("Get group: found=%v mode=%s err=%v", found, got.Mode, err)
	}
	updated, err := s.Groups.SetMode(ctx, got, domain.ModePostJoin)
	if err != nil || updated.Mode != domain.ModePostJoin {
		t.Fatalf("SetMode: mode=%s err=%v", updated.Mode, err)
	}

	// Cache
	now := time.Now().UTC()
	err = s.Cache.Set(ctx, CacheEntry{
		Key:         "k1",
		ChatID:      -1001,
		UserID:      42,
		ProfileHash: "ph1",
		Result:      domain.EvaluationResult{CompositeRisk: 0.25, Verdict: domain.VerdictApprove},
		ExpiresAt:   now.Add(time.Hour),
		CreatedAt:   now,
	})
	if err != nil {
		t.Fatalf("Cache.Set: %v", err)
	}
	if _, ok, err := s.Cache.Get(ctx, "k1", now); err != nil || !ok {
		t.Fatalf("Cache.Get expected hit: ok=%v err=%v", ok, err)
	}
	if n, err := s.Cache.CountByGroup(ctx, -1001, now); err != nil || n != 1 {
		t.Fatalf("CountByGroup expected 1, got %d err=%v", n, err)
	}
	if _, ok, err := s.Cache.Get(ctx, "k1", now.Add(2*time.Hour)); err != nil || ok {
		t.Fatalf("Cache.Get expected expired miss: ok=%v err=%v", ok, err)
	}

	// Pending verification
	err = s.Pending.Upsert(ctx, PendingVerification{
		ID:         "-1001:42:join_request",
		ChatID:     -1001,
		UserID:     42,
		UserChatID: 4200,
		Mode:       domain.ModeJoinRequest,
		Reason:     "borderline",
		Status:     PendingStatusActive,
	})
	if err != nil {
		t.Fatalf("Pending.Upsert: %v", err)
	}
	p, ok, err := s.Pending.GetActive(ctx, -1001, 42)
	if err != nil || !ok || p.UserChatID != 4200 {
		t.Fatalf("Pending.GetActive: ok=%v p=%+v err=%v", ok, p, err)
	}
	if err := s.Pending.UpdateStatus(ctx, p.ID, PendingStatusApproved, "miniapp-ref-1"); err != nil {
		t.Fatalf("Pending.UpdateStatus: %v", err)
	}
	if _, ok, _ := s.Pending.GetActive(ctx, -1001, 42); ok {
		t.Fatal("expected no active pending after approval")
	}

	// Audit stats
	_ = s.Audit.Insert(ctx, AuditEntry{ChatID: -1001, UserID: 1, Mode: domain.ModeJoinRequest, Verdict: "approve", Action: "approve", FromCache: false, CreatedAt: now})
	_ = s.Audit.Insert(ctx, AuditEntry{ChatID: -1001, UserID: 2, Mode: domain.ModeJoinRequest, Verdict: "reject", Action: "decline", FromCache: true, CreatedAt: now})
	_ = s.Audit.Insert(ctx, AuditEntry{ChatID: -1001, UserID: 3, Mode: domain.ModeJoinRequest, Verdict: "borderline", Action: "keep_pending", FromCache: false, CreatedAt: now})
	_ = s.Audit.Insert(ctx, AuditEntry{ChatID: -1001, UserID: 4, Mode: domain.ModeJoinRequest, Verdict: "timeout", Action: "keep_pending", FromCache: false, CreatedAt: now})

	stats, err := s.Audit.StatsSince(ctx, -1001, now.Add(-time.Minute))
	if err != nil {
		t.Fatalf("StatsSince: %v", err)
	}
	if stats.Total != 4 || stats.Approved != 1 || stats.Rejected != 1 || stats.Borderline != 1 || stats.Errors != 1 || stats.CacheHits != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestPendingRepo_QueryIDExternalRefTransitionExpiry(t *testing.T) {
	ctx := context.Background()
	s, err := NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer s.Close()

	now := time.Now().UTC().Truncate(time.Second)
	err = s.Pending.Upsert(ctx, PendingVerification{
		ID:               "-1002:7:join_request",
		ChatID:           -1002,
		UserID:           7,
		UserChatID:       700,
		QueryID:          "jrq_abc123",
		Mode:             domain.ModeJoinRequest,
		Reason:           "evaluating",
		Status:           PendingStatusEvaluating,
		ExternalRef:      "wc:hash1",
		MessageID:        701,
		ServiceMessageID: 699,
		ExpiresAt:        now.Add(-10 * time.Second),
	})
	if err != nil {
		t.Fatalf("Upsert evaluating: %v", err)
	}

	got, found, err := s.Pending.GetByExternalRef(ctx, "wc:hash1")
	if err != nil || !found {
		t.Fatalf("GetByExternalRef: found=%v err=%v", found, err)
	}
	if got.QueryID != "jrq_abc123" || got.Status != PendingStatusEvaluating || got.MessageID != 701 || got.ServiceMessageID != 699 {
		t.Fatalf("unexpected record: %+v", got)
	}

	// Expired list should include evaluating records past expires_at.
	expired, err := s.Pending.ListExpiredActive(ctx, now, 10)
	if err != nil || len(expired) != 1 || expired[0].ID != got.ID {
		t.Fatalf("ListExpiredActive: len=%d err=%v", len(expired), err)
	}

	// CAS transition: evaluating -> pending succeeds once, second attempt returns false.
	ok, err := s.Pending.TransitionStatus(ctx, got.ID, PendingStatusEvaluating, PendingStatusActive, "wc:hash1")
	if err != nil || !ok {
		t.Fatalf("first TransitionStatus: ok=%v err=%v", ok, err)
	}
	ok, err = s.Pending.TransitionStatus(ctx, got.ID, PendingStatusEvaluating, PendingStatusApproved, "wc:hash1")
	if err != nil || ok {
		t.Fatalf("second TransitionStatus should fail CAS: ok=%v err=%v", ok, err)
	}
}

func TestSQLiteStore_MigratesLegacyPendingTable(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE pending_verifications (
		id           TEXT    PRIMARY KEY,
		chat_id      INTEGER NOT NULL,
		user_id      INTEGER NOT NULL,
		user_chat_id INTEGER NOT NULL DEFAULT 0,
		mode         TEXT    NOT NULL,
		reason       TEXT    NOT NULL,
		status       TEXT    NOT NULL,
		external_ref TEXT    NOT NULL DEFAULT '',
		message_id   INTEGER NOT NULL DEFAULT 0,
		result_json  TEXT    NOT NULL DEFAULT '',
		expires_at   INTEGER NOT NULL DEFAULT 0,
		created_at   INTEGER NOT NULL,
		updated_at   INTEGER NOT NULL
	);`)
	if err != nil {
		t.Fatalf("create legacy table: %v", err)
	}
	_, err = db.Exec(`INSERT INTO pending_verifications (id, chat_id, user_id, mode, reason, status, external_ref, created_at, updated_at)
		VALUES ('-1001:9:join_request', -1001, 9, 'join_request', 'borderline', 'pending', 'wc:legacy', 100, 100);`)
	if err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}
	_ = db.Close()

	s, err := NewSQLite(dbPath)
	if err != nil {
		t.Fatalf("NewSQLite on legacy db: %v", err)
	}
	defer s.Close()

	p, ok, err := s.Pending.GetByExternalRef(context.Background(), "wc:legacy")
	if err != nil || !ok || p.QueryID != "" || p.ServiceMessageID != 0 {
		t.Fatalf("expected migrated legacy row: ok=%v p=%+v err=%v", ok, p, err)
	}
}

func TestConnectionRepo_CRUDAndPersistence(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "conn.db")
	s, err := NewSQLite(dbPath)
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}

	// Initially absent
	if _, found, err := s.Connections.Get(ctx, 101); err != nil || found {
		t.Fatalf("expected missing connection, got found=%v err=%v", found, err)
	}

	// Set channel connection
	err = s.Connections.Set(ctx, AdminConnection{
		UserID:    101,
		ChatID:    -100200300,
		ChatType:  domain.ChatTypeChannel,
		ChatTitle: "Private News",
	})
	if err != nil {
		t.Fatalf("Set connection: %v", err)
	}

	// Reopen DB to verify persistence
	_ = s.Close()
	s2, err := NewSQLite(dbPath)
	if err != nil {
		t.Fatalf("reopen NewSQLite: %v", err)
	}
	defer s2.Close()

	got, found, err := s2.Connections.Get(ctx, 101)
	if err != nil || !found {
		t.Fatalf("Get after reopen: found=%v err=%v", found, err)
	}
	if got.ChatID != -100200300 || got.ChatType != domain.ChatTypeChannel || got.ChatTitle != "Private News" || got.ConnectedAt.IsZero() {
		t.Fatalf("unexpected persisted connection: %+v", got)
	}

	// Overwrite with a group connection
	if err := s2.Connections.Set(ctx, AdminConnection{
		UserID:    101,
		ChatID:    -100999888,
		ChatType:  domain.ChatTypeSupergroup,
		ChatTitle: "My Group",
	}); err != nil {
		t.Fatalf("overwrite Set: %v", err)
	}
	got, found, err = s2.Connections.Get(ctx, 101)
	if err != nil || !found || got.ChatID != -100999888 || got.ChatType != domain.ChatTypeSupergroup {
		t.Fatalf("unexpected overwritten connection: found=%v got=%+v err=%v", found, got, err)
	}

	// Delete twice
	removed, err := s2.Connections.Delete(ctx, 101)
	if err != nil || !removed {
		t.Fatalf("first Delete: removed=%v err=%v", removed, err)
	}
	removed, err = s2.Connections.Delete(ctx, 101)
	if err != nil || removed {
		t.Fatalf("second Delete should return false: removed=%v err=%v", removed, err)
	}
	if _, found, err := s2.Connections.Get(ctx, 101); err != nil || found {
		t.Fatalf("expected missing connection after delete, got found=%v err=%v", found, err)
	}
}
