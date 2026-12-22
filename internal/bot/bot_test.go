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
		{"mode", "fc"},
		{"thresh", "p_bal"},
		{"thresh", "lg-"},
		{"thresh", "lg+"},
		{"dims", "av"},
		{"act", "ep"},
		{"nav", "lang"},
		{"nav", "cache"},
		{"lang", "t_zh"},
		{"lang", "t_en"},
		{"lang", "l_off"},
		{"cache", "ct"},
		{"cache", "ttl"},
		{"cache", "clr"},
		{"nav", "ttl"},
		{"ttl", "30"},
		{"ttl", "3600"},
		{"ttl", "def"},
		{"sttl", "300"},
		{"sttl", "def"},
		{"nav", "rl"},
		{"rl", "on"},
		{"rl", "off"},
		{"blang", "auto"},
		{"blang", "zh-hans"},
		{"blang", "zh-hant"},
		{"blang", "en"},
		{"slang", "zh-hant"},
		{"conn", "disc"},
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
		PersonalChat: &domain.LinkedChatInfo{
			ID:       -100777,
			Title:    "<i>My Blog</i>",
			Username: "my_blog",
			Type:     "channel",
		},
		ProfileAudioCount: 3,
		ProfileGiftCount:  5,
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
	if strings.Contains(zhHans, "<script>") || strings.Contains(zhHans, "<i>My Blog</i>") {
		t.Fatal("user HTML must be escaped")
	}
	if !strings.Contains(zhHans, "命中缓存") {
		t.Fatal("expected Simplified Chinese cache hit indicator")
	}
	if !strings.Contains(zhHans, "个人频道: &lt;i&gt;My Blog&lt;/i&gt; @my_blog") ||
		!strings.Contains(zhHans, "资料音乐: 3 首") ||
		!strings.Contains(zhHans, "资料礼物: 5 个") {
		t.Fatalf("expected extended profile fields in zh-hans report:\n%s", zhHans)
	}
	if strings.Contains(zhHans, "secret-aistudio") || strings.Contains(zhHans, "gemini-decision-2") || strings.Contains(zhHans, "Provider") {
		t.Fatalf("evaluation report must not expose provider/model:\n%s", zhHans)
	}

	zhHant := FormatEvaluationReport(i18n.LocaleZhHant, profile, res)
	if !strings.Contains(zhHant, "命中快取") || !strings.Contains(zhHant, "個人頻道:") || !strings.Contains(zhHant, "個人音樂: 3 首") {
		t.Fatalf("expected Traditional Chinese report fields:\n%s", zhHant)
	}

	en := FormatEvaluationReport(i18n.LocaleEN, profile, res)
	if !strings.Contains(en, "Cached") || !strings.Contains(en, "AI Admission Evaluation Report") ||
		!strings.Contains(en, "Personal channel:") || !strings.Contains(en, "Profile audios: 3") || !strings.Contains(en, "Profile gifts: 5") {
		t.Fatalf("expected English report text:\n%s", en)
	}
}

func TestFormatEvaluationReport_CustomRulesChoices(t *testing.T) {
	profile := domain.UserProfile{UserID: 101, FirstName: "Alice"}
	cases := []struct {
		choice domain.CustomRulesChoice
		zhHans string
		zhHant string
		en     string
	}{
		{domain.CustomRulesApprove, "优先放行", "優先放行", "Priority Approve"},
		{domain.CustomRulesReject, "优先拒绝", "優先拒絕", "Priority Reject"},
		{domain.CustomRulesNoMatch, "未命中", "未命中", "No match"},
	}
	for _, tc := range cases {
		res := &domain.EvaluationResult{
			CustomRules: &domain.CustomRulesResult{
				Enabled:    true,
				Choice:     tc.choice,
				Confidence: 0.93,
			},
			Verdict:      domain.VerdictApprove,
			ProviderName: "secret-prov",
			Model:        "secret-model",
		}
		for _, check := range []struct {
			loc  i18n.Locale
			want string
		}{
			{i18n.LocaleZhHans, tc.zhHans},
			{i18n.LocaleZhHant, tc.zhHant},
			{i18n.LocaleEN, tc.en},
		} {
			out := FormatEvaluationReport(check.loc, profile, res)
			if !strings.Contains(out, check.want) || !strings.Contains(out, "0.93") {
				t.Fatalf("choice=%s locale=%s expected %q and confidence 0.93 in:\n%s", tc.choice, check.loc, check.want, out)
			}
			if strings.Contains(out, "secret-prov") || strings.Contains(out, "secret-model") {
				t.Fatalf("report must not expose provider/model:\n%s", out)
			}
		}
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

	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lang", "t_zh", i18n.LocaleZhHans, "zh-CN"); !changed {
		t.Fatal("expected changed=true adding zh")
	}
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lang", "t_en", i18n.LocaleZhHans, "zh-CN"); !changed {
		t.Fatal("expected changed=true adding en")
	}
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lang", "t_ja", i18n.LocaleZhHans, "zh-CN"); !changed {
		t.Fatal("expected changed=true adding ja")
	}
	if want := []string{"en", "ja", "zh"}; !reflect.DeepEqual(cfg.AllowedLanguages, want) {
		t.Fatalf("got %v, want %v", cfg.AllowedLanguages, want)
	}
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lang", "t_en", i18n.LocaleZhHans, "zh-CN"); !changed {
		t.Fatal("expected changed=true removing en")
	}
	if want := []string{"ja", "zh"}; !reflect.DeepEqual(cfg.AllowedLanguages, want) {
		t.Fatalf("got %v, want %v", cfg.AllowedLanguages, want)
	}
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "lang", "l_off", i18n.LocaleZhHans, "zh-CN"); !changed || cfg.AllowedLanguages != nil {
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

	// Verify /settings -> Allowed Languages menu no longer tells users to use /setlang for allowed user languages.
	langText, _ := svc.renderMenuPage(context.Background(), cfg, "lang", false, i18n.LocaleZhHans)
	if strings.Contains(langText, "/setlang") {
		t.Fatalf("lang menu should not reference /setlang:\n%s", langText)
	}

	// Verify Cache submenu renders and handles toggle/TTL ops independently.
	cfg.CacheEnabled = false
	cfg.CacheTTLSec = 3600
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "cache", "ct", i18n.LocaleZhHans, "zh-CN"); !changed || !cfg.CacheEnabled {
		t.Fatalf("expected cache toggled on, got enabled=%v changed=%v", cfg.CacheEnabled, changed)
	}
	if _, changed := svc.applyMenuOp(context.Background(), &cfg, "cache", "ttl", i18n.LocaleZhHans, "zh-CN"); !changed || cfg.CacheTTLSec != 21600 {
		t.Fatalf("expected cache TTL cycled to 21600, got ttl=%d changed=%v", cfg.CacheTTLSec, changed)
	}
	cacheText, cacheKB := svc.renderMenuPage(context.Background(), cfg, "cache", false, i18n.LocaleZhHans)
	if !strings.Contains(cacheText, "缓存设置") || len(cacheKB.InlineKeyboard) != 3 {
		t.Fatalf("unexpected cache menu: text=%q rows=%d", cacheText, len(cacheKB.InlineKeyboard))
	}

	// Verify home menu keyboard layout with split Language/Cache, rate limit row, and bottom row.
	svcWithName := &Service{cfg: &config.Config{}, logger: slog.Default(), botUsername: "test_captcha_bot", rateLimiter: newUserRateLimiter(config.RateLimitConfig{})}
	_, groupKB := svcWithName.renderMenuPage(context.Background(), cfg, "home", true, i18n.LocaleZhHans)
	if len(groupKB.InlineKeyboard) != 5 {
		t.Fatalf("expected 5 rows in group home menu, got %d", len(groupKB.InlineKeyboard))
	}
	row3 := groupKB.InlineKeyboard[2]
	if len(row3) != 2 || !strings.HasSuffix(row3[0].CallbackData, ":nav:lang") || !strings.HasSuffix(row3[1].CallbackData, ":nav:cache") {
		t.Fatalf("expected row 3 to be [lang, cache], got %+v", row3)
	}
	row4Extra := groupKB.InlineKeyboard[3]
	if len(row4Extra) != 1 || !strings.HasSuffix(row4Extra[0].CallbackData, ":nav:rl") {
		t.Fatalf("expected row 4 to be [rl] when web_captcha disabled, got %+v", row4Extra)
	}
	row5Group := groupKB.InlineKeyboard[4]
	if len(row5Group) != 3 ||
		!strings.HasSuffix(row5Group[0].CallbackData, ":nav:blang") ||
		row5Group[1].URL == "" ||
		!strings.HasSuffix(row5Group[2].CallbackData, ":close:x") {
		t.Fatalf("expected group row 5 to be [blang, dm_url, close], got %+v", row5Group)
	}

	_, dmKB := svcWithName.renderMenuPage(context.Background(), cfg, "home", false, i18n.LocaleZhHans)
	if len(dmKB.InlineKeyboard) != 5 {
		t.Fatalf("expected 5 rows in DM home menu, got %d", len(dmKB.InlineKeyboard))
	}
	row5DM := dmKB.InlineKeyboard[4]
	if len(row5DM) != 3 ||
		!strings.HasSuffix(row5DM[0].CallbackData, ":nav:blang") ||
		!strings.HasSuffix(row5DM[1].CallbackData, ":conn:disc") ||
		!strings.HasSuffix(row5DM[2].CallbackData, ":close:x") {
		t.Fatalf("expected DM row 5 to be [blang, conn:disc, close], got %+v", row5DM)
	}

	// Verify Rate Limit button appears immediately to the right of Timeout when web_captcha is enabled.
	svcWebCap := &Service{
		cfg:         &config.Config{WebCaptcha: config.WebCaptchaConfig{Enabled: true, ChallengeTTL: 5 * 60e9}},
		logger:      slog.Default(),
		botUsername: "test_captcha_bot",
		rateLimiter: newUserRateLimiter(config.RateLimitConfig{}),
	}
	homeCapText, homeCapKB := svcWebCap.renderMenuPage(context.Background(), cfg, "home", true, i18n.LocaleZhHans)
	if !strings.Contains(homeCapText, "限流保护: <b>开启</b>") {
		t.Fatalf("expected rate limit default ON in home menu:\n%s", homeCapText)
	}
	rowExtraCap := homeCapKB.InlineKeyboard[3]
	if len(rowExtraCap) != 2 || !strings.HasSuffix(rowExtraCap[0].CallbackData, ":nav:ttl") || !strings.HasSuffix(rowExtraCap[1].CallbackData, ":nav:rl") {
		t.Fatalf("expected row 4 to be [ttl, rl] when web_captcha enabled, got %+v", rowExtraCap)
	}

	// Verify rl submenu toggles group rate limit off/on and resets chat state when disabled.
	svcWebCap.rateLimiter.RecordRejection(cfg.ChatID, 999)
	toast, changed = svcWebCap.applyMenuOp(context.Background(), &cfg, "rl", "off", i18n.LocaleZhHans, "zh-CN")
	if !changed || cfg.IsRateLimitEnabled() || !strings.Contains(toast, "已关闭限流保护") {
		t.Fatalf("unexpected rl off op: changed=%v enabled=%v toast=%q", changed, cfg.IsRateLimitEnabled(), toast)
	}
	if d := svcWebCap.rateLimiter.CheckAndRecordAttempt(cfg.ChatID, 999); d.Action != rateLimitAllow {
		t.Fatalf("expected chat rate limit state cleared when rl toggled off, got %+v", d)
	}
	rlTextOff, rlKBOff := svcWebCap.renderMenuPage(context.Background(), cfg, "rl", true, i18n.LocaleZhHans)
	if !strings.Contains(rlTextOff, "<b>关闭</b>") || len(rlKBOff.InlineKeyboard) != 2 ||
		!strings.HasSuffix(rlKBOff.InlineKeyboard[0][0].CallbackData, ":rl:on") ||
		!strings.HasSuffix(rlKBOff.InlineKeyboard[0][1].CallbackData, ":rl:off") ||
		!strings.HasPrefix(rlKBOff.InlineKeyboard[0][1].Text, "🔘") {
		t.Fatalf("unexpected rl off submenu: text=%q kb=%+v", rlTextOff, rlKBOff.InlineKeyboard)
	}

	// Global off hint displayed when global rate_limit.enabled=false.
	rlGlobalOff := false
	svcGlobalOff := &Service{
		cfg:         &config.Config{},
		logger:      slog.Default(),
		rateLimiter: newUserRateLimiter(config.RateLimitConfig{Enabled: &rlGlobalOff}),
	}
	rlHintText, _ := svcGlobalOff.renderMenuPage(context.Background(), cfg, "rl", true, i18n.LocaleZhHans)
	if !strings.Contains(rlHintText, "全局配置已关闭限流保护") {
		t.Fatalf("expected global off hint in rl submenu:\n%s", rlHintText)
	}

	toast, changed = svcWebCap.applyMenuOp(context.Background(), &cfg, "rl", "on", i18n.LocaleZhHans, "zh-CN")
	if !changed || !cfg.IsRateLimitEnabled() || !strings.Contains(toast, "已开启限流保护") {
		t.Fatalf("unexpected rl on op: changed=%v enabled=%v toast=%q", changed, cfg.IsRateLimitEnabled(), toast)
	}
}

func TestFormatTTL_ExactAndCompound(t *testing.T) {
	cases := []struct {
		sec    int
		zhHans string
		zhHant string
		en     string
	}{
		{30, "30秒", "30秒", "30s"},
		{90, "1分钟30秒", "1分鐘30秒", "1m30s"},
		{120, "2分钟", "2分鐘", "2m"},
		{300, "5分钟", "5分鐘", "5m"},
		{3600, "1小时", "1小時", "1h"},
		{5400, "1小时30分钟", "1小時30分鐘", "1h30m"},
		{86400, "1天", "1天", "1d"},
	}
	for _, tc := range cases {
		if got := formatTTL(i18n.LocaleZhHans, tc.sec); got != tc.zhHans {
			t.Errorf("formatTTL(zh-hans, %d) = %q, want %q", tc.sec, got, tc.zhHans)
		}
		if got := formatTTL(i18n.LocaleZhHant, tc.sec); got != tc.zhHant {
			t.Errorf("formatTTL(zh-hant, %d) = %q, want %q", tc.sec, got, tc.zhHant)
		}
		if got := formatTTL(i18n.LocaleEN, tc.sec); got != tc.en {
			t.Errorf("formatTTL(en, %d) = %q, want %q", tc.sec, got, tc.en)
		}
	}
}
