package bot

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mymmrac/telego"

	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/evaluator"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/provider"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

type tgCall struct {
	method string
	body   map[string]any
}

type mockTelegramAPI struct {
	mu    sync.Mutex
	calls []tgCall
	srv   *httptest.Server
}

func newMockTelegramAPI(t *testing.T) *mockTelegramAPI {
	t.Helper()
	m := &mockTelegramAPI{}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		method := parts[len(parts)-1]

		m.mu.Lock()
		m.calls = append(m.calls, tgCall{method: method, body: payload})
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch method {
		case "sendMessage":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":777,"date":1700000000,"chat":{"id":1,"type":"private"},"text":"ok"}}`))
		case "editMessageText":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":777,"date":1700000000,"chat":{"id":1,"type":"private"},"text":"updated"}}`))
		case "getChat":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":-1001,"type":"supergroup","title":"Mock Group"}}`))
		case "getUserProfilePhotos":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"total_count":0,"photos":[]}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockTelegramAPI) findCalls(method string) []tgCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []tgCall
	for _, c := range m.calls {
		if c.method == method {
			out = append(out, c)
		}
	}
	return out
}

func (m *mockTelegramAPI) newBot(t *testing.T) *telego.Bot {
	t.Helper()
	b, err := telego.NewBot("123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghi", telego.WithAPIServer(m.srv.URL))
	if err != nil {
		t.Fatalf("telego.NewBot: %v", err)
	}
	return b
}

func TestWebCaptchaFallbackHandler_JoinRequestAndPostJoin(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	mockTG := newMockTelegramAPI(t)
	tgBot := mockTG.newBot(t)

	cfg := config.WebCaptchaConfig{
		Enabled:          true,
		PublicURL:        "https://cap.example.com",
		MiniAppShortName: "guard_app",
		ChallengeTTL:     5 * time.Minute,
	}
	h := NewWebCaptchaFallbackHandler(tgBot, st.Pending, cfg, func() string { return "my_captcha_bot" }, slog.Default())

	// 1. join_request -> DM with web_app button
	outJR, err := h.Handle(ctx, FallbackRequest{
		PendingID:   "-1001:11:join_request",
		ChatID:      -1001,
		UserID:      11,
		UserChatID:  1100,
		Mode:        domain.ModeJoinRequest,
		Reason:      FallbackReasonBorderline,
		GroupConfig: domain.GroupConfig{ChatID: -1001, BotLanguage: "zh-hans"},
		Profile:     domain.UserProfile{UserID: 11, FirstName: "Alice", ChatTitle: "Demo"},
	})
	if err != nil || !outJR.Handled || outJR.MessageID != 777 || !strings.HasPrefix(outJR.ExternalRef, "wc:") {
		t.Fatalf("unexpected join_request outcome: out=%+v err=%v", outJR, err)
	}

	// 2. post_join -> group message with t.me/<bot>/<short>?startapp=<token>
	outPJ, err := h.Handle(ctx, FallbackRequest{
		PendingID:   "-1001:12:post_join",
		ChatID:      -1001,
		UserID:      12,
		Mode:        domain.ModePostJoin,
		Reason:      FallbackReasonBorderline,
		GroupConfig: domain.GroupConfig{ChatID: -1001, BotLanguage: "en"},
		Profile:     domain.UserProfile{UserID: 12, FirstName: "Bob"},
	})
	if err != nil || !outPJ.Handled || outPJ.MessageID != 777 {
		t.Fatalf("unexpected post_join outcome: out=%+v err=%v", outPJ, err)
	}

	sends := mockTG.findCalls("sendMessage")
	if len(sends) != 2 {
		t.Fatalf("expected 2 sendMessage calls, got %d", len(sends))
	}
	jrRaw, _ := json.Marshal(sends[0].body["reply_markup"])
	if !strings.Contains(string(jrRaw), `"web_app"`) || !strings.Contains(string(jrRaw), "https://cap.example.com/verify?token=") {
		t.Fatalf("expected web_app button in join_request DM, got %s", jrRaw)
	}
	pjRaw, _ := json.Marshal(sends[1].body["reply_markup"])
	if !strings.Contains(string(pjRaw), "https://t.me/my_captcha_bot/guard_app?startapp=") {
		t.Fatalf("expected startapp direct link in post_join message, got %s", pjRaw)
	}
}

func TestExpirePending_PostJoinKicksNeverBans_AndJoinRequestDeclines(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	// Group fail_action is BAN, but captcha timeout must ONLY kick!
	groupCfg := domain.DefaultGroupConfig(-1001, domain.GroupDefaults{
		Mode:       domain.ModePostJoin,
		FailAction: domain.FailActionBan,
	})
	_ = st.Groups.Save(ctx, groupCfg)

	mockTG := newMockTelegramAPI(t)
	tgBot := mockTG.newBot(t)
	cfg := &config.Config{
		WebCaptcha: config.WebCaptchaConfig{
			Enabled:   true,
			OnTimeout: config.WebCaptchaOnTimeoutReject,
		},
	}
	svc := NewService(tgBot, cfg, st, nil, nil, nil, nil, slog.Default())

	pPJ := store.PendingVerification{
		ID:          "-1001:33:post_join",
		ChatID:      -1001,
		UserID:      33,
		Mode:        domain.ModePostJoin,
		Reason:      "borderline",
		Status:      store.PendingStatusActive,
		ExternalRef: "wc:pj33",
		MessageID:   777,
		ExpiresAt:   time.Now().UTC().Add(-time.Minute),
	}
	_ = st.Pending.Upsert(ctx, pPJ)

	if err := svc.ExpirePending(ctx, pPJ); err != nil {
		t.Fatalf("ExpirePending post_join: %v", err)
	}
	if len(mockTG.findCalls("banChatMember")) != 1 || len(mockTG.findCalls("unbanChatMember")) != 1 {
		t.Fatalf("post_join timeout must kick (ban + unban only_if_banned), calls: ban=%d unban=%d",
			len(mockTG.findCalls("banChatMember")), len(mockTG.findCalls("unbanChatMember")))
	}
	if len(mockTG.findCalls("deleteMessage")) != 1 {
		t.Fatalf("expected group prompt deleted on expiry")
	}

	// Guard Bot join_request timeout calls answerChatJoinRequestQuery(decline)
	pGuard := store.PendingVerification{
		ID:          "-1001:34:join_request",
		ChatID:      -1001,
		UserID:      34,
		UserChatID:  3400,
		QueryID:     "jrq_exp_34",
		Mode:        domain.ModeJoinRequest,
		Reason:      "borderline",
		Status:      store.PendingStatusActive,
		ExternalRef: "wc:jr34",
		ExpiresAt:   time.Now().UTC().Add(-time.Minute),
	}
	_ = st.Pending.Upsert(ctx, pGuard)
	if err := svc.ExpirePending(ctx, pGuard); err != nil {
		t.Fatalf("ExpirePending guard: %v", err)
	}
	answers := mockTG.findCalls("answerChatJoinRequestQuery")
	if len(answers) != 1 || answers[0].body["result"] != "decline" {
		t.Fatalf("expected guard decline on timeout, got %+v", answers)
	}

	// on_timeout=keep_pending answers Guard Bot query with "queue"
	svc.cfg.WebCaptcha.OnTimeout = config.WebCaptchaOnTimeoutKeepPending
	pGuardQ := store.PendingVerification{
		ID:          "-1001:35:join_request",
		ChatID:      -1001,
		UserID:      35,
		QueryID:     "jrq_q_35",
		Mode:        domain.ModeJoinRequest,
		Reason:      "borderline",
		Status:      store.PendingStatusActive,
		ExternalRef: "wc:jr35",
		ExpiresAt:   time.Now().UTC().Add(-time.Minute),
	}
	_ = st.Pending.Upsert(ctx, pGuardQ)
	if err := svc.ExpirePending(ctx, pGuardQ); err != nil {
		t.Fatalf("ExpirePending keep_pending: %v", err)
	}
	answers = mockTG.findCalls("answerChatJoinRequestQuery")
	if len(answers) != 2 || answers[1].body["result"] != "queue" {
		t.Fatalf("expected guard queue on keep_pending timeout, got %+v", answers)
	}
}

func TestGuardBotJoinRequest_ApproveAndBorderline(t *testing.T) {
	ctx := context.Background()
	mockTG := newMockTelegramAPI(t)
	tgBot := mockTG.newBot(t)

	// Mock AI Decisions endpoint returning configurable verdict.
	var aiMode string
	var aiMu sync.Mutex
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		aiMu.Lock()
		mode := aiMode
		aiMu.Unlock()
		score := 0.05
		overall := "safe"
		if mode == "borderline" {
			score = 0.55
			overall = "suspicious"
		}
		resp := map[string]any{
			"model": "gemini-decision-2",
			"answers": map[string]any{
				"spam_score": map[string]any{
					"type":          "score",
					"score":         score * 4,
					"confidence":    0.9,
					"probabilities": map[string]float64{"0": 1 - score, "4": score},
				},
				"crawling_bot_score": map[string]any{
					"type":          "score",
					"score":         0.2,
					"confidence":    0.95,
					"probabilities": map[string]float64{"0": 0.95, "4": 0.05},
				},
				"profile_authenticity_score": map[string]any{
					"type":          "score",
					"score":         3.5,
					"confidence":    0.9,
					"probabilities": map[string]float64{"4": 0.9, "0": 0.1},
				},
				"overall_risk": map[string]any{
					"type":          "choice",
					"choice":        overall,
					"confidence":    0.9,
					"probabilities": map[string]float64{overall: 0.9},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer aiSrv.Close()

	cfg := &config.Config{
		Telegram: config.TelegramConfig{Token: "123456:mock_token", DownloadTimeout: 2 * time.Second, MaxAvatarBytes: 1024},
		AI: config.AIConfig{
			DefaultProvider: "aistudio",
			Timeout:         5 * time.Second,
			Providers: map[string]config.ProviderConfig{
				"aistudio": {Type: config.ProviderAIStudio, Model: "gemini-decision-2", APIKey: "k", BaseURL: aiSrv.URL},
			},
		},
		WebCaptcha: config.WebCaptchaConfig{
			Enabled:      true,
			PublicURL:    "https://cap.example.com",
			GuardBotMode: true,
			ChallengeTTL: 5 * time.Minute,
			OnTimeout:    config.WebCaptchaOnTimeoutReject,
		},
	}

	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	registry, err := provider.NewRegistry(ctx, cfg.AI, aiSrv.Client(), slog.Default())
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	eval := evaluator.New(registry, nil, false, 5*time.Second, slog.Default())
	svc := NewService(tgBot, cfg, st, nil, registry, eval, nil, slog.Default())

	groupCfg := domain.DefaultGroupConfig(-1001, domain.GroupDefaults{
		Mode:                       domain.ModeJoinRequest,
		EnableSpam:                 true,
		EnableCrawlingBot:          true,
		EnableAuthenticity:         true,
		WeightSpam:                 0.5,
		WeightCrawlingBot:          0.3,
		WeightAuthenticity:         0.2,
		SpamRejectThreshold:        0.8,
		CrawlingBotRejectThreshold: 0.8,
		CompositeRejectThreshold:   0.75,
		BorderlineThreshold:        0.4,
		BorderlineAction:           domain.BorderlinePending,
		ErrorPolicy:                domain.ErrorPolicyPending,
	})
	_ = st.Groups.Save(ctx, groupCfg)

	// Case 1: AI approves -> sendChatJoinRequestWebApp + answerChatJoinRequestQuery("approve"), status=approved
	aiMu.Lock()
	aiMode = "approve"
	aiMu.Unlock()
	_ = svc.handleGuardBotJoinRequest(ctx, groupCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Title: "Mock Group"},
		From:       telego.User{ID: 501, FirstName: "GoodUser"},
		UserChatID: 5010,
		QueryID:    "jrq_good",
	})
	if len(mockTG.findCalls("sendChatJoinRequestWebApp")) != 1 {
		t.Fatalf("expected sendChatJoinRequestWebApp called")
	}
	answers := mockTG.findCalls("answerChatJoinRequestQuery")
	if len(answers) != 1 || answers[0].body["result"] != "approve" {
		t.Fatalf("expected guard approve, got %+v", answers)
	}

	// Case 2: AI borderline -> sendChatJoinRequestWebApp, status stays active pending (no answer yet)
	aiMu.Lock()
	aiMode = "borderline"
	aiMu.Unlock()
	_ = svc.handleGuardBotJoinRequest(ctx, groupCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Title: "Mock Group"},
		From:       telego.User{ID: 502, FirstName: "UncertainUser"},
		UserChatID: 5020,
		QueryID:    "jrq_border",
	})
	if len(mockTG.findCalls("sendChatJoinRequestWebApp")) != 2 {
		t.Fatalf("expected second sendChatJoinRequestWebApp call")
	}
	if len(mockTG.findCalls("answerChatJoinRequestQuery")) != 1 {
		t.Fatalf("borderline guard request must wait for Turnstile, not answer immediately")
	}
	p, ok, err := st.Pending.GetActive(ctx, -1001, 502)
	if err != nil || !ok || p.QueryID != "jrq_border" || p.Reason != string(FallbackReasonBorderline) {
		t.Fatalf("expected active pending guard record, got ok=%v p=%+v err=%v", ok, p, err)
	}

	// Resolve after Turnstile passes -> answerChatJoinRequestQuery("approve")
	if err := svc.ResolvePending(ctx, -1001, 502, true, p.ExternalRef); err != nil {
		t.Fatalf("ResolvePending guard: %v", err)
	}
	answers = mockTG.findCalls("answerChatJoinRequestQuery")
	if len(answers) != 2 || answers[1].body["chat_join_request_query_id"] != "jrq_border" || answers[1].body["result"] != "approve" {
		t.Fatalf("expected second guard approve after ResolvePending, got %+v", answers)
	}
}

func TestAIDisabled_RoutesDirectlyToWebCaptcha(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	mockTG := newMockTelegramAPI(t)
	tgBot := mockTG.newBot(t)

	aiOff := false
	cfg := &config.Config{
		AI: config.AIConfig{Enabled: &aiOff},
		WebCaptcha: config.WebCaptchaConfig{
			Enabled:          true,
			PublicURL:        "https://cap.example.com",
			MiniAppShortName: "verify_app",
			GuardBotMode:     true,
			ChallengeTTL:     5 * time.Minute,
			OnTimeout:        config.WebCaptchaOnTimeoutReject,
		},
	}

	svc := NewService(tgBot, cfg, st, nil, nil, nil, nil, slog.Default())
	svc.botUsername = "direct_captcha_bot"
	svc.SetFallbackHandler(NewWebCaptchaFallbackHandler(tgBot, st.Pending, cfg.WebCaptcha, svc.BotUsername, slog.Default()))

	// 1. Guard Bot join_request with AI disabled -> immediately active pending (skips evaluating) + sendChatJoinRequestWebApp
	groupJR := domain.DefaultGroupConfig(-1001, domain.GroupDefaults{Mode: domain.ModeJoinRequest})
	_ = st.Groups.Save(ctx, groupJR)
	if err := svc.handleGuardBotJoinRequest(ctx, groupJR, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Title: "Direct Group"},
		From:       telego.User{ID: 601, FirstName: "GuardUser"},
		UserChatID: 6010,
		QueryID:    "jrq_direct_601",
	}); err != nil {
		t.Fatalf("handleGuardBotJoinRequest: %v", err)
	}
	if len(mockTG.findCalls("sendChatJoinRequestWebApp")) != 1 {
		t.Fatalf("expected sendChatJoinRequestWebApp called once")
	}
	if len(mockTG.findCalls("answerChatJoinRequestQuery")) != 0 {
		t.Fatalf("expected no immediate answer when AI is disabled")
	}
	pGuard, ok, err := st.Pending.GetActive(ctx, -1001, 601)
	if err != nil || !ok || pGuard.Status != store.PendingStatusActive || pGuard.Reason != string(FallbackReasonDirectCaptcha) {
		t.Fatalf("expected active direct_captcha guard record, got ok=%v p=%+v err=%v", ok, pGuard, err)
	}

	// 2. Standard join_request (no query_id) with AI disabled -> directly sends DM WebApp button
	if err := svc.handleJoinRequestDirectCaptcha(ctx, groupJR, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Title: "Direct Group"},
		From:       telego.User{ID: 602, FirstName: "DMUser"},
		UserChatID: 6020,
	}); err != nil {
		t.Fatalf("handleJoinRequestDirectCaptcha: %v", err)
	}
	pDM, ok, err := st.Pending.GetActive(ctx, -1001, 602)
	if err != nil || !ok || pDM.Reason != string(FallbackReasonDirectCaptcha) || pDM.MessageID != 777 {
		t.Fatalf("expected active direct_captcha DM record, got ok=%v p=%+v err=%v", ok, pDM, err)
	}
	sends := mockTG.findCalls("sendMessage")
	if len(sends) != 1 {
		t.Fatalf("expected 1 DM sendMessage, got %d", len(sends))
	}
	rawKB, _ := json.Marshal(sends[0].body["reply_markup"])
	if !strings.Contains(string(rawKB), `"web_app"`) {
		t.Fatalf("expected web_app button in DM, got %s", rawKB)
	}
}

func TestBotPanelAndReports_WebCaptchaAwareWording(t *testing.T) {
	groupCfg := domain.GroupConfig{
		ChatID:           -1001,
		Mode:             domain.ModeJoinRequest,
		BorderlineAction: domain.BorderlinePending,
		ErrorPolicy:      domain.ErrorPolicyPending,
		FailAction:       domain.FailActionKick,
		BotLanguage:      "zh-hans",
	}

	// Disabled: shows "暂不处理"
	svcOff := &Service{cfg: &config.Config{}, logger: slog.Default()}
	homeOff, _ := svcOff.renderMenuPage(context.Background(), groupCfg, "home", false, i18n.LocaleZhHans)
	actOff, kbOff := svcOff.renderMenuPage(context.Background(), groupCfg, "act", false, i18n.LocaleZhHans)
	if !strings.Contains(homeOff, "暂不处理") || !strings.Contains(actOff, "暂不处理") {
		t.Fatalf("expected keep-pending wording when web_captcha disabled:\nhome=%s\nact=%s", homeOff, actOff)
	}
	if !strings.Contains(kbOff.InlineKeyboard[1][0].Text, "暂不处理") {
		t.Fatalf("expected pending button text when disabled, got %q", kbOff.InlineKeyboard[1][0].Text)
	}

	// Enabled: switches consistently to "网页人机验证" / "人机验证" / "Web Captcha"
	svcOn := &Service{cfg: &config.Config{WebCaptcha: config.WebCaptchaConfig{Enabled: true}}, logger: slog.Default()}
	homeOn, _ := svcOn.renderMenuPage(context.Background(), groupCfg, "home", false, i18n.LocaleZhHans)
	actOn, kbOn := svcOn.renderMenuPage(context.Background(), groupCfg, "act", false, i18n.LocaleZhHans)
	if !strings.Contains(homeOn, "网页人机验证") || strings.Contains(homeOn, "暂不处理") {
		t.Fatalf("expected web captcha wording in home menu:\n%s", homeOn)
	}
	if !strings.Contains(actOn, "网页人机验证") || strings.Contains(actOn, "暂不处理") || strings.Contains(actOn, "后续接入") {
		t.Fatalf("expected web captcha wording in act menu:\n%s", actOn)
	}
	if !strings.Contains(kbOn.InlineKeyboard[1][0].Text, "人机验证") || !strings.Contains(kbOn.InlineKeyboard[2][0].Text, "人机验证") {
		t.Fatalf("expected captcha button labels when enabled, got %q / %q", kbOn.InlineKeyboard[1][0].Text, kbOn.InlineKeyboard[2][0].Text)
	}

	toast, changed := svcOn.applyMenuOp(context.Background(), &groupCfg, "act", "bp", i18n.LocaleZhHans, "zh-CN")
	if !changed || !strings.Contains(toast, "网页人机验证") {
		t.Fatalf("expected web captcha toast, got changed=%v toast=%q", changed, toast)
	}

	statusOn := FormatStatusReportWithFallback(i18n.LocaleZhHans, groupCfg, 0, 2, store.AuditStats{}, nil, true)
	if !strings.Contains(statusOn, "进行中的人机验证: 2") || !strings.Contains(statusOn, "网页人机验证") {
		t.Fatalf("expected web captcha wording in status report:\n%s", statusOn)
	}
	statusEN := FormatStatusReportWithFallback(i18n.LocaleEN, groupCfg, 0, 2, store.AuditStats{}, nil, true)
	if !strings.Contains(statusEN, "Active Web Captcha verifications: 2") || !strings.Contains(statusEN, "Web Captcha") {
		t.Fatalf("expected EN web captcha wording in status report:\n%s", statusEN)
	}

	evalOn := FormatEvaluationReportWithFallback(i18n.LocaleZhHans, domain.UserProfile{UserID: 1, FirstName: "Test"}, &domain.EvaluationResult{
		Verdict: domain.VerdictBorderline,
	}, true)
	if !strings.Contains(evalOn, "需人机验证") {
		t.Fatalf("expected borderline verdict to show 需人机验证 when web captcha enabled:\n%s", evalOn)
	}
}

func TestForceCaptcha_MenuVisibilityToggleAndRuntimeBypass(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	mockTG := newMockTelegramAPI(t)
	tgBot := mockTG.newBot(t)

	groupCfg := domain.DefaultGroupConfig(-1001, domain.GroupDefaults{
		Mode: domain.ModeJoinRequest,
	})
	_ = st.Groups.Save(ctx, groupCfg)

	// 1. When web_captcha is disabled: mode menu hides Force Captcha button and ignores op="fc".
	svcOff := &Service{
		bot:    tgBot,
		cfg:    &config.Config{WebCaptcha: config.WebCaptchaConfig{Enabled: false}},
		store:  st,
		logger: slog.Default(),
	}
	modeTextOff, modeKBOff := svcOff.renderMenuPage(ctx, groupCfg, "mode", false, i18n.LocaleZhHans)
	if strings.Contains(modeTextOff, "强制人机验证") {
		t.Fatalf("mode menu must hide force_captcha when web_captcha disabled:\n%s", modeTextOff)
	}
	for _, row := range modeKBOff.InlineKeyboard {
		for _, btn := range row {
			if strings.HasSuffix(btn.CallbackData, ":mode:fc") {
				t.Fatalf("mode menu must not render fc button when web_captcha disabled")
			}
		}
	}
	if _, changed := svcOff.applyMenuOp(ctx, &groupCfg, "mode", "fc", i18n.LocaleZhHans, "zh-CN"); changed || groupCfg.ForceCaptcha {
		t.Fatalf("fc callback must not toggle when web_captcha disabled")
	}

	// 2. When web_captcha is enabled: mode menu renders Force Captcha button and toggles cleanly.
	aiOn := true
	aiCalls := 0
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		aiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer aiSrv.Close()

	cfgOn := &config.Config{
		Telegram: config.TelegramConfig{Token: "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghi", DownloadTimeout: 2 * time.Second},
		AI: config.AIConfig{
			Enabled:         &aiOn,
			DefaultProvider: "aistudio",
			Timeout:         5 * time.Second,
			Providers: map[string]config.ProviderConfig{
				"aistudio": {Type: config.ProviderAIStudio, Model: "gemini-decision-2", APIKey: "k", BaseURL: aiSrv.URL},
			},
		},
		WebCaptcha: config.WebCaptchaConfig{
			Enabled:      true,
			PublicURL:    "https://cap.example.com",
			GuardBotMode: true,
			ChallengeTTL: 5 * time.Minute,
			OnTimeout:    config.WebCaptchaOnTimeoutReject,
		},
	}
	registry, err := provider.NewRegistry(ctx, cfgOn.AI, aiSrv.Client(), slog.Default())
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	eval := evaluator.New(registry, nil, false, 5*time.Second, slog.Default())
	svcOn := NewService(tgBot, cfgOn, st, nil, registry, eval, nil, slog.Default())
	svcOn.botUsername = "force_cap_bot"
	svcOn.SetFallbackHandler(NewWebCaptchaFallbackHandler(tgBot, st.Pending, cfgOn.WebCaptcha, svcOn.BotUsername, slog.Default()))

	modeTextOn, modeKBOn := svcOn.renderMenuPage(ctx, groupCfg, "mode", false, i18n.LocaleZhHans)
	if !strings.Contains(modeTextOn, "强制人机验证") {
		t.Fatalf("mode menu should show force_captcha status when web_captcha enabled:\n%s", modeTextOn)
	}
	foundFC := false
	for _, row := range modeKBOn.InlineKeyboard {
		for _, btn := range row {
			if strings.HasSuffix(btn.CallbackData, ":mode:fc") {
				foundFC = true
			}
		}
	}
	if !foundFC {
		t.Fatalf("mode menu missing fc toggle button when web_captcha enabled")
	}

	toast, changed := svcOn.applyMenuOp(ctx, &groupCfg, "mode", "fc", i18n.LocaleZhHans, "zh-CN")
	if !changed || !groupCfg.ForceCaptcha || !strings.Contains(toast, "已开启强制人机验证") {
		t.Fatalf("unexpected fc toggle on: changed=%v fc=%v toast=%q", changed, groupCfg.ForceCaptcha, toast)
	}

	// Status report includes Force Captcha state when web_captcha is enabled.
	statusText := FormatStatusReportWithFallback(i18n.LocaleZhHans, groupCfg, 0, 0, store.AuditStats{}, nil, true)
	if !strings.Contains(statusText, "强制人机验证: <b>开启</b>") {
		t.Fatalf("status report missing force_captcha state:\n%s", statusText)
	}

	// 3. With AI enabled globally AND groupCfg.ForceCaptcha == true, Guard Bot skips AI completely.
	if svcOn.shouldUseAI(groupCfg) {
		t.Fatal("shouldUseAI must return false when ForceCaptcha is true and web_captcha is enabled")
	}
	_ = svcOn.handleGuardBotJoinRequest(ctx, groupCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Title: "ForceCap Group"},
		From:       telego.User{ID: 701, FirstName: "ForcedUser"},
		UserChatID: 7010,
		QueryID:    "jrq_force_701",
	})
	if aiCalls != 0 {
		t.Fatalf("expected 0 AI API calls when ForceCaptcha is enabled, got %d", aiCalls)
	}
	p, ok, err := st.Pending.GetActive(ctx, -1001, 701)
	if err != nil || !ok || p.Status != store.PendingStatusActive || p.Reason != string(FallbackReasonDirectCaptcha) {
		t.Fatalf("expected active direct_captcha pending record, got ok=%v p=%+v err=%v", ok, p, err)
	}

	// 4. Parse helper check for /forcecaptcha command arguments.
	if v, ok := parseOnOff("on"); !ok || !v {
		t.Fatalf("parseOnOff(on) = (%v, %v)", v, ok)
	}
	if v, ok := parseOnOff("关闭"); !ok || v {
		t.Fatalf("parseOnOff(关闭) = (%v, %v)", v, ok)
	}
	if _, ok := parseOnOff("maybe"); ok {
		t.Fatal("parseOnOff(maybe) should fail")
	}
}
