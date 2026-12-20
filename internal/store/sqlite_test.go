package store

import (
	"context"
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
