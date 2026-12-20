package bot

import (
	"context"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/mymmrac/telego"

	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

func TestMenuCallback_EncodeDecodeAndLengthLimit(t *testing.T) {
	chatID := int64(-100999999999999)
	cases := [][2]string{
		{"nav", "home"},
		{"nav", "blang"},
		{"mode", "jr"},
		{"mode", "pj"},
		{"thresh", "p_bal"},
		{"thresh", "lg-"},
		{"thresh", "lg+"},
		{"dims", "av"},
		{"act", "ep"},
		{"lc", "clr"},
		{"lc", "t_zh"},
		{"lc", "t_en"},
		{"blang", "auto"},
		{"blang", "zh-hans"},
		{"blang", "zh-hant"},
		{"blang", "en"},
		{"slang", "zh-hant"},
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

func TestFormatEvaluationReport_EscapesHTMLAndHidesProvider(t *testing.T) {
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
		ProviderName:     "secret-aistudio",
		Model:            "gemini-decision-2",
		FromCache:        true,
		LatencyMs:        42,
	}

	zhHans := FormatEvaluationReport(i18n.LocaleZhHans, profile, res)
	if strings.Contains(zhHans, "<script>") {
		t.Fatal("user HTML must be escaped")
	}
	if !strings.Contains(zhHans, "命中缓存") {
		t.Fatal("expected Simplified Chinese cache hit indicator")
	}
	if strings.Contains(zhHans, "secret-aistudio") || strings.Contains(zhHans, "gemini-decision-2") || strings.Contains(zhHans, "Provider") {
		t.Fatalf("evaluation report must not expose provider/model:\n%s", zhHans)
	}

	zhHant := FormatEvaluationReport(i18n.LocaleZhHant, profile, res)
	if !strings.Contains(zhHant, "命中快取") {
		t.Fatalf("expected Traditional Chinese cache hit indicator:\n%s", zhHant)
	}

	en := FormatEvaluationReport(i18n.LocaleEN, profile, res)
	if !strings.Contains(en, "Cached") || !strings.Contains(en, "AI Admission Evaluation Report") {
		t.Fatalf("expected English report text:\n%s", en)
	}
}

func TestFormatStatusReport_HidesProviderAndLocalizes(t *testing.T) {
	cfg := domain.GroupConfig{
		ChatID:           -100123,
		Mode:             domain.ModeJoinRequest,
		ProviderName:     "internal-openrouter",
		BotLanguage:      i18n.BotLangAuto,
		AllowedLanguages: []string{"zh", "en"},
		CacheEnabled:     true,
		CacheTTLSec:      3600,
	}
	stats := store.AuditStats{Total: 10, Approved: 8, Rejected: 1, Borderline: 1, CacheHits: 4}

	for _, tc := range []struct {
		loc  i18n.Locale
		want string
	}{
		{i18n.LocaleZhHans, "本群验证状态"},
		{i18n.LocaleZhHant, "本群驗證狀態"},
		{i18n.LocaleEN, "Group Verification Status"},
	} {
		out := FormatStatusReport(tc.loc, cfg, 3, 1, stats, nil)
		if !strings.Contains(out, tc.want) {
			t.Fatalf("locale %s expected %q in:\n%s", tc.loc, tc.want, out)
		}
		if strings.Contains(out, "internal-openrouter") || strings.Contains(out, "Provider") {
			t.Fatalf("status report must not expose provider in locale %s:\n%s", tc.loc, out)
		}
	}
}

func TestMenu_MultiLanguageToggle(t *testing.T) {
	svc := &Service{logger: slog.Default()}
	cfg := domain.GroupConfig{ChatID: -1001}

	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lc", "t_zh", i18n.LocaleZhHans, "zh-CN"); !changed {
		t.Fatal("expected changed=true adding zh")
	}
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lc", "t_en", i18n.LocaleZhHans, "zh-CN"); !changed {
		t.Fatal("expected changed=true adding en")
	}
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lc", "t_ja", i18n.LocaleZhHans, "zh-CN"); !changed {
		t.Fatal("expected changed=true adding ja")
	}
	if want := []string{"en", "ja", "zh"}; !reflect.DeepEqual(cfg.AllowedLanguages, want) {
		t.Fatalf("got %v, want %v", cfg.AllowedLanguages, want)
	}
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lc", "t_en", i18n.LocaleZhHans, "zh-CN"); !changed {
		t.Fatal("expected changed=true removing en")
	}
	if want := []string{"ja", "zh"}; !reflect.DeepEqual(cfg.AllowedLanguages, want) {
		t.Fatalf("got %v, want %v", cfg.AllowedLanguages, want)
	}
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lc", "l_off", i18n.LocaleZhHans, "zh-CN"); !changed || cfg.AllowedLanguages != nil {
		t.Fatalf("expected cleared languages, got %v (changed=%v)", cfg.AllowedLanguages, changed)
	}
}

func TestMenu_NoProviderAndBotLanguageSwitch(t *testing.T) {
	svc := &Service{
		cfg:    &config.Config{},
		logger: slog.Default(),
	}
	cfg := domain.GroupConfig{ChatID: -1001, BotLanguage: i18n.BotLangAuto, ProviderName: "hidden-prov"}

	// Provider callbacks must be ignored (no longer exposed in Bot UI).
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "prov", "default", i18n.LocaleEN, "en"); changed {
		t.Fatal("expected prov callback to be ignored")
	}

	homeText, homeKB := svc.renderMenuPage(context.Background(), cfg, "home", true, i18n.LocaleEN)
	if strings.Contains(homeText, "Provider") || strings.Contains(homeText, "hidden-prov") {
		t.Fatalf("home menu must not expose provider:\n%s", homeText)
	}
	for _, row := range homeKB.InlineKeyboard {
		for _, btn := range row {
			if strings.Contains(btn.CallbackData, ":prov:") {
				t.Fatalf("home menu must not have provider button: %+v", btn)
			}
		}
	}

	// Switch bot language via blang/slang menu ops.
	toast, changed := svc.applyMenuOp(context.Background(), &cfg, "blang", "zh-hant", i18n.LocaleEN, "en-US")
	if !changed || cfg.BotLanguage != string(i18n.LocaleZhHant) || !strings.Contains(toast, "繁體中文") {
		t.Fatalf("unexpected blang switch: lang=%q toast=%q changed=%v", cfg.BotLanguage, toast, changed)
	}
	toast, changed = svc.applyMenuOp(context.Background(), &cfg, "slang", "en", i18n.LocaleZhHant, "zh-TW")
	if !changed || cfg.BotLanguage != string(i18n.LocaleEN) || !strings.Contains(toast, "English") {
		t.Fatalf("unexpected slang switch: lang=%q toast=%q changed=%v", cfg.BotLanguage, toast, changed)
	}
	toast, changed = svc.applyMenuOp(context.Background(), &cfg, "blang", "auto", i18n.LocaleEN, "zh-CN")
	if !changed || cfg.BotLanguage != i18n.BotLangAuto || !strings.Contains(toast, "简体中文") {
		t.Fatalf("unexpected auto switch: lang=%q toast=%q changed=%v", cfg.BotLanguage, toast, changed)
	}

	// Verify /settings -> User Lang & Cache menu no longer tells users to use /setlang for allowed user languages.
	lcText, _ := svc.renderMenuPage(context.Background(), cfg, "lc", false, i18n.LocaleZhHans)
	if strings.Contains(lcText, "/setlang") {
		t.Fatalf("lc menu should not reference /setlang:\n%s", lcText)
	}
}
