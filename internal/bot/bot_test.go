package bot

import (
	"context"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/mymmrac/telego"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

func TestMenuCallback_EncodeDecodeAndLengthLimit(t *testing.T) {
	chatID := int64(-100999999999999)
	cases := [][2]string{
		{"nav", "home"},
		{"mode", "jr"},
		{"mode", "pj"},
		{"thresh", "p_bal"},
		{"dims", "av"},
		{"act", "ep"},
		{"lc", "clr"},
		{"lc", "t_zh"},
		{"lc", "t_en"},
		{"thresh", "lg-"},
		{"thresh", "lg+"},
		{"prov", "openrouter_prod"},
	}
	for _, tc := range cases {
		cb := encodeMenuCB(chatID, tc[0], tc[1])
		if len(cb) > 64 {
			t.Fatalf("callback data exceeds 64 bytes (%d): %q", len(cb), cb)
		}
		gotID, gotPage, gotOp, ok := parseMenuCB(cb)
		if !ok || gotID != chatID || gotPage != tc[0] || gotOp != tc[1] {
			t.Fatalf("roundtrip mismatch for %q: got (%d, %q, %q, %v)", cb, gotID, gotPage, gotOp, ok)
		}
	}
}

func TestIsNewMemberJoin(t *testing.T) {
	left := &telego.ChatMemberLeft{Status: telego.MemberStatusLeft}
	banned := &telego.ChatMemberBanned{Status: telego.MemberStatusBanned}
	member := &telego.ChatMemberMember{Status: telego.MemberStatusMember}
	restrictedOut := &telego.ChatMemberRestricted{Status: telego.MemberStatusRestricted, IsMember: false}
	restrictedIn := &telego.ChatMemberRestricted{Status: telego.MemberStatusRestricted, IsMember: true}

	if !isNewMemberJoin(telego.ChatMemberUpdated{OldChatMember: left, NewChatMember: member}) {
		t.Fatal("left -> member must count as join")
	}
	if !isNewMemberJoin(telego.ChatMemberUpdated{OldChatMember: restrictedOut, NewChatMember: restrictedIn}) {
		t.Fatal("restricted(not member) -> restricted(member) must count as join")
	}
	if isNewMemberJoin(telego.ChatMemberUpdated{OldChatMember: member, NewChatMember: left}) {
		t.Fatal("member -> left must not count as join")
	}
	if isNewMemberJoin(telego.ChatMemberUpdated{OldChatMember: member, NewChatMember: restrictedIn}) {
		t.Fatal("member -> restricted(still member) must not count as join")
	}
	if isNewMemberJoin(telego.ChatMemberUpdated{OldChatMember: left, NewChatMember: banned}) {
		t.Fatal("left -> banned must not count as join")
	}
}

type recordingFallback struct {
	called bool
	req    FallbackRequest
}

func (f *recordingFallback) Handle(_ context.Context, req FallbackRequest) (FallbackOutcome, error) {
	f.called = true
	f.req = req
	return FallbackOutcome{Handled: true, ExternalRef: "miniapp-123"}, nil
}

func TestRecordPendingAndInvokeFallback(t *testing.T) {
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	fb := &recordingFallback{}
	svc := &Service{
		store:    st,
		fallback: fb,
		logger:   slog.Default(),
	}
	err = svc.recordPendingAndInvokeFallback(context.Background(), FallbackRequest{
		PendingID:  makePendingID(-1001, 55, domain.ModeJoinRequest),
		ChatID:     -1001,
		UserID:     55,
		UserChatID: 5500,
		Mode:       domain.ModeJoinRequest,
		Reason:     FallbackReasonBorderline,
	})
	if err != nil {
		t.Fatalf("recordPendingAndInvokeFallback: %v", err)
	}
	if !fb.called || fb.req.Reason != FallbackReasonBorderline {
		t.Fatalf("expected fallback invoked with borderline, got called=%v req=%+v", fb.called, fb.req)
	}
	p, ok, err := st.Pending.GetActive(context.Background(), -1001, 55)
	if err != nil || !ok {
		t.Fatalf("expected active pending record: ok=%v err=%v", ok, err)
	}
	if p.ExternalRef != "miniapp-123" || p.UserChatID != 5500 {
		t.Fatalf("unexpected pending record: %+v", p)
	}
}

func TestFormatEvaluationReport_EscapesHTML(t *testing.T) {
	profile := domain.UserProfile{
		UserID:    99,
		FirstName: "<script>alert(1)</script>",
		Bio:       "<b>fake</b>",
	}
	res := &domain.EvaluationResult{
		Spam:             domain.DimensionScore{Enabled: true, Score: 0.2, Confidence: 0.9},
		DetectedLanguage: "zh",
		CompositeRisk:    0.2,
		Verdict:          domain.VerdictApprove,
		ProviderName:     "aistudio",
		Model:            "gemini-decision-2",
		FromCache:        true,
	}
	out := FormatEvaluationReport(profile, res)
	if strings.Contains(out, "<script>") {
		t.Fatal("user HTML must be escaped")
	}
	if !strings.Contains(out, "命中缓存") {
		t.Fatal("expected cache hit indicator in report")
	}
}

func TestMenu_MultiLanguageToggle(t *testing.T) {
	svc := &Service{logger: slog.Default()}
	cfg := domain.GroupConfig{ChatID: -1001}

	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lc", "t_zh"); !changed {
		t.Fatal("expected changed=true adding zh")
	}
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lc", "t_en"); !changed {
		t.Fatal("expected changed=true adding en")
	}
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lc", "t_ja"); !changed {
		t.Fatal("expected changed=true adding ja")
	}
	if want := []string{"en", "ja", "zh"}; !reflect.DeepEqual(cfg.AllowedLanguages, want) {
		t.Fatalf("got %v, want %v", cfg.AllowedLanguages, want)
	}
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lc", "t_en"); !changed {
		t.Fatal("expected changed=true removing en")
	}
	if want := []string{"ja", "zh"}; !reflect.DeepEqual(cfg.AllowedLanguages, want) {
		t.Fatalf("got %v, want %v", cfg.AllowedLanguages, want)
	}
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lc", "l_off"); !changed || cfg.AllowedLanguages != nil {
		t.Fatalf("expected cleared languages, got %v (changed=%v)", cfg.AllowedLanguages, changed)
	}
}
