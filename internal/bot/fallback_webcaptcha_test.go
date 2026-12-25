package bot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"

	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/evaluator"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/provider"
	"github.com/revincx/ai-captcha-bot/internal/store"
	"github.com/revincx/ai-captcha-bot/internal/webcaptcha"
)

type tgCall struct {
	method string
	body   map[string]any
}

type mockTelegramAPI struct {
	mu      sync.Mutex
	calls   []tgCall
	handler func(method string, body map[string]any) (status int, respJSON string, handled bool)
	srv     *httptest.Server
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
		fn := m.handler
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if fn != nil {
			if status, respJSON, handled := fn(method, payload); handled {
				if status > 0 && status != http.StatusOK {
					w.WriteHeader(status)
				}
				_, _ = w.Write([]byte(respJSON))
				return
			}
		}
		switch method {
		case "sendMessage":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":777,"date":1700000000,"chat":{"id":1,"type":"private"},"text":"ok"}}`))
		case "editMessageText":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":777,"date":1700000000,"chat":{"id":1,"type":"private"},"text":"updated"}}`))
		case "getChat":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":-1001,"type":"supergroup","title":"Mock Group"}}`))
		case "getChatMember":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"status":"restricted","is_member":true,"can_send_messages":false,"user":{"id":1,"first_name":"PendingUser"}}}`))
		case "getUserProfilePhotos":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"total_count":0,"photos":[]}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockTelegramAPI) setHandler(fn func(method string, body map[string]any) (int, string, bool)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.handler = fn
}

func (m *mockTelegramAPI) resetCalls() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = nil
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

func TestGuardBotJoinRequest_ApproveRejectBorderlineAndFallbacks(t *testing.T) {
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
		switch mode {
		case "borderline":
			score = 0.55
			overall = "suspicious"
		case "reject":
			score = 0.95
			overall = "high_risk"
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
			DefaultProvider: "gemini",
			Timeout:         5 * time.Second,
			Providers: map[string]config.ProviderConfig{
				"gemini": {Type: config.ProviderGemini, Model: "gemini-decision-2", APIKey: "k", BaseURL: aiSrv.URL},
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
	svc.SetFallbackHandler(NewWebCaptchaFallbackHandler(tgBot, st.Pending, cfg.WebCaptcha, svc.BotUsername, slog.Default()))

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
		BotLanguage:                "zh-hans",
	})
	_ = st.Groups.Save(ctx, groupCfg)

	// Case 1: AI approves -> NO sendChatJoinRequestWebApp, NO DM, answerChatJoinRequestQuery("approve"), no pending row
	aiMu.Lock()
	aiMode = "approve"
	aiMu.Unlock()
	mockTG.resetCalls()
	_ = svc.handleGuardBotJoinRequest(ctx, groupCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Title: "Mock Group"},
		From:       telego.User{ID: 501, FirstName: "GoodUser"},
		UserChatID: 5010,
		QueryID:    "jrq_good",
	})
	if len(mockTG.findCalls("sendChatJoinRequestWebApp")) != 0 {
		t.Fatalf("direct AI approve must NOT launch Mini App, got %+v", mockTG.findCalls("sendChatJoinRequestWebApp"))
	}
	if len(mockTG.findCalls("sendMessage")) != 0 {
		t.Fatalf("direct AI approve in Guard Mode must NOT send DM, got %+v", mockTG.findCalls("sendMessage"))
	}
	answers := mockTG.findCalls("answerChatJoinRequestQuery")
	if len(answers) != 1 || answers[0].body["result"] != "approve" {
		t.Fatalf("expected guard approve, got %+v", answers)
	}
	if _, ok, err := st.Pending.GetActiveOrEvaluating(ctx, -1001, 501); err != nil || ok {
		t.Fatalf("expected no pending row on direct approve, ok=%v err=%v", ok, err)
	}

	// Case 2: AI rejects -> NO sendChatJoinRequestWebApp, NO DM, answerChatJoinRequestQuery("decline"), no pending row
	aiMu.Lock()
	aiMode = "reject"
	aiMu.Unlock()
	mockTG.resetCalls()
	_ = svc.handleGuardBotJoinRequest(ctx, groupCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Title: "Mock Group"},
		From:       telego.User{ID: 503, FirstName: "SpamUser"},
		UserChatID: 5030,
		QueryID:    "jrq_spam",
	})
	if len(mockTG.findCalls("sendChatJoinRequestWebApp")) != 0 {
		t.Fatalf("direct AI reject must NOT launch Mini App, got %+v", mockTG.findCalls("sendChatJoinRequestWebApp"))
	}
	if len(mockTG.findCalls("sendMessage")) != 0 {
		t.Fatalf("direct AI reject in Guard Mode must NOT send DM, got %+v", mockTG.findCalls("sendMessage"))
	}
	answers = mockTG.findCalls("answerChatJoinRequestQuery")
	if len(answers) != 1 || answers[0].body["result"] != "decline" {
		t.Fatalf("expected guard decline, got %+v", answers)
	}
	if _, ok, err := st.Pending.GetActiveOrEvaluating(ctx, -1001, 503); err != nil || ok {
		t.Fatalf("expected no pending row on direct reject, ok=%v err=%v", ok, err)
	}

	// Case 3: AI borderline -> launches Mini App via sendChatJoinRequestWebApp, status stays active pending (no answer yet)
	aiMu.Lock()
	aiMode = "borderline"
	aiMu.Unlock()
	mockTG.resetCalls()
	_ = svc.handleGuardBotJoinRequest(ctx, groupCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Title: "Mock Group"},
		From:       telego.User{ID: 502, FirstName: "UncertainUser"},
		UserChatID: 5020,
		QueryID:    "jrq_border",
	})
	if len(mockTG.findCalls("sendChatJoinRequestWebApp")) != 1 {
		t.Fatalf("expected sendChatJoinRequestWebApp called once for borderline, got %d", len(mockTG.findCalls("sendChatJoinRequestWebApp")))
	}
	if len(mockTG.findCalls("answerChatJoinRequestQuery")) != 0 {
		t.Fatalf("borderline guard request must wait for Turnstile, not answer immediately")
	}
	if len(mockTG.findCalls("sendMessage")) != 0 {
		t.Fatalf("borderline guard request with valid query must NOT send DM, got %+v", mockTG.findCalls("sendMessage"))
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
	if len(answers) != 1 || answers[0].body["chat_join_request_query_id"] != "jrq_border" || answers[0].body["result"] != "approve" {
		t.Fatalf("expected guard approve after ResolvePending, got %+v", answers)
	}

	// Case 4a: Guard query expired during AI approve -> fallback to approveChatJoinRequest, no DM
	aiMu.Lock()
	aiMode = "approve"
	aiMu.Unlock()
	mockTG.resetCalls()
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "answerChatJoinRequestQuery" {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: QUERY_ID_INVALID"}`, true
		}
		return 0, "", false
	})
	_ = svc.handleGuardBotJoinRequest(ctx, groupCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Title: "Mock Group"},
		From:       telego.User{ID: 504, FirstName: "SlowApproveUser"},
		UserChatID: 5040,
		QueryID:    "jrq_expired_approve",
	})
	if len(mockTG.findCalls("approveChatJoinRequest")) != 1 {
		t.Fatalf("expected fallback approveChatJoinRequest on QUERY_ID_INVALID")
	}
	if len(mockTG.findCalls("sendMessage")) != 0 {
		t.Fatalf("expected no DM on approve fallback, got %+v", mockTG.findCalls("sendMessage"))
	}

	// Case 4b: Guard query expired during AI reject -> fallback to declineChatJoinRequest, no DM
	aiMu.Lock()
	aiMode = "reject"
	aiMu.Unlock()
	mockTG.resetCalls()
	_ = svc.handleGuardBotJoinRequest(ctx, groupCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Title: "Mock Group"},
		From:       telego.User{ID: 505, FirstName: "SlowRejectUser"},
		UserChatID: 5050,
		QueryID:    "jrq_expired_reject",
	})
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 {
		t.Fatalf("expected fallback declineChatJoinRequest on QUERY_ID_INVALID")
	}
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 0 {
		t.Fatalf("expected NO DM after decline fallback, got %+v", sends)
	}

	// Case 4c: Guard query expired during AI borderline -> fallback to DM Web Captcha with cleared QueryID
	aiMu.Lock()
	aiMode = "borderline"
	aiMu.Unlock()
	mockTG.resetCalls()
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "sendChatJoinRequestWebApp" {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: QUERY_ID_INVALID"}`, true
		}
		return 0, "", false
	})
	_ = svc.handleGuardBotJoinRequest(ctx, groupCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Title: "Mock Group"},
		From:       telego.User{ID: 506, FirstName: "SlowBorderUser"},
		UserChatID: 5060,
		QueryID:    "jrq_expired_border",
	})
	sends := mockTG.findCalls("sendMessage")
	if len(sends) != 1 {
		t.Fatalf("expected DM web captcha fallback when sendChatJoinRequestWebApp returns QUERY_ID_INVALID, got %+v", sends)
	}
	rawKB, _ := json.Marshal(sends[0].body["reply_markup"])
	if !strings.Contains(string(rawKB), `"web_app"`) {
		t.Fatalf("expected web_app button in DM fallback, got %s", rawKB)
	}
	pFallback, ok, err := st.Pending.GetActive(ctx, -1001, 506)
	if err != nil || !ok || pFallback.QueryID != "" || pFallback.MessageID != 777 {
		t.Fatalf("expected active DM fallback pending record with empty QueryID, got ok=%v p=%+v err=%v", ok, pFallback, err)
	}
}

func TestNonGuardGroupJoinRequest_DMOnlyOnCaptcha(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	mockTG := newMockTelegramAPI(t)
	tgBot := mockTG.newBot(t)

	var aiMu sync.Mutex
	var aiMode string
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		aiMu.Lock()
		mode := aiMode
		aiMu.Unlock()
		if mode == "error" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"upstream failed"}`))
			return
		}
		spam := 0.05
		overall := "safe"
		switch mode {
		case "reject":
			spam = 0.95
			overall = "high_risk"
		case "borderline":
			spam = 0.55
			overall = "suspicious"
		}
		resp := map[string]any{
			"model": "gemini-decision-2",
			"answers": map[string]any{
				"spam_score": map[string]any{
					"type":          "score",
					"score":         spam * 4,
					"confidence":    0.95,
					"probabilities": map[string]float64{"0": 1 - spam, "4": spam},
				},
				"crawling_bot_score": map[string]any{
					"type":          "score",
					"score":         0.1,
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

	aiOn := true
	cfg := &config.Config{
		Telegram: config.TelegramConfig{Token: "123456:mock_token", DownloadTimeout: 2 * time.Second},
		AI: config.AIConfig{
			Enabled:         &aiOn,
			DefaultProvider: "gemini",
			Timeout:         5 * time.Second,
			Providers: map[string]config.ProviderConfig{
				"gemini": {Type: config.ProviderGemini, Model: "gemini-decision-2", APIKey: "k", BaseURL: aiSrv.URL},
			},
		},
		WebCaptcha: config.WebCaptchaConfig{
			Enabled:      true,
			PublicURL:    "https://cap.example.com",
			GuardBotMode: false,
			ChallengeTTL: 5 * time.Minute,
			OnTimeout:    config.WebCaptchaOnTimeoutReject,
		},
	}

	registry, err := provider.NewRegistry(ctx, cfg.AI, aiSrv.Client(), slog.Default())
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	eval := evaluator.New(registry, nil, false, 5*time.Second, slog.Default())
	svc := NewService(tgBot, cfg, st, nil, registry, eval, nil, slog.Default())
	svc.SetFallbackHandler(NewWebCaptchaFallbackHandler(tgBot, st.Pending, cfg.WebCaptcha, svc.BotUsername, slog.Default()))

	groupID := int64(-100991)
	groupCfg := domain.DefaultGroupConfig(groupID, domain.GroupDefaults{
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
		BotLanguage:                "zh-hans",
	})
	_ = st.Groups.Save(ctx, groupCfg)

	dispatchJR := func(s *Service, req telego.ChatJoinRequest) {
		t.Helper()
		done := make(chan struct{})
		ch := make(chan telego.Update, 1)
		ch <- telego.Update{UpdateID: 1, ChatJoinRequest: &req}
		close(ch)
		h, err := th.NewBotHandler(s.bot, ch)
		if err != nil {
			t.Fatalf("NewBotHandler: %v", err)
		}
		h.Use(func(c *th.Context, u telego.Update) error {
			defer close(done)
			return c.Next(u)
		})
		s.registerHandlers(h)
		if err := h.Start(); err != nil {
			t.Fatalf("Start: %v", err)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("timeout waiting for join_request handler")
		}
	}

	// 1. AI Approve -> approveChatJoinRequest, NO DM
	aiMu.Lock()
	aiMode = "approve"
	aiMu.Unlock()
	mockTG.resetCalls()
	dispatchJR(svc, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Test Group"},
		From:       telego.User{ID: 9101, FirstName: "GoodUser"},
		UserChatID: 91010,
	})
	if len(mockTG.findCalls("approveChatJoinRequest")) != 1 {
		t.Fatalf("expected approveChatJoinRequest called once")
	}
	if len(mockTG.findCalls("sendMessage")) != 0 {
		t.Fatalf("expected NO DM on direct AI approve, got %+v", mockTG.findCalls("sendMessage"))
	}

	// 2. AI Reject -> declineChatJoinRequest, NO DM
	aiMu.Lock()
	aiMode = "reject"
	aiMu.Unlock()
	mockTG.resetCalls()
	dispatchJR(svc, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Test Group"},
		From:       telego.User{ID: 9102, FirstName: "SpamUser"},
		UserChatID: 91020,
	})
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 {
		t.Fatalf("expected declineChatJoinRequest called once")
	}
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 0 {
		t.Fatalf("expected NO DM on direct AI reject, got %+v", sends)
	}

	// 3. AI Borderline with BorderlineReject -> declineChatJoinRequest, NO DM
	aiMu.Lock()
	aiMode = "borderline"
	aiMu.Unlock()
	groupCfg.BorderlineAction = domain.BorderlineReject
	_ = st.Groups.Save(ctx, groupCfg)
	mockTG.resetCalls()
	dispatchJR(svc, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Test Group"},
		From:       telego.User{ID: 9103, FirstName: "BorderRejectUser"},
		UserChatID: 91030,
	})
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 {
		t.Fatalf("expected declineChatJoinRequest on borderline reject")
	}
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 0 {
		t.Fatalf("expected NO DM on borderline reject, got %+v", sends)
	}

	// 4. AI Error with ErrorPolicyFailClosed -> declineChatJoinRequest, NO DM
	aiMu.Lock()
	aiMode = "error"
	aiMu.Unlock()
	groupCfg.BorderlineAction = domain.BorderlinePending
	groupCfg.ErrorPolicy = domain.ErrorPolicyFailClosed
	_ = st.Groups.Save(ctx, groupCfg)
	mockTG.resetCalls()
	dispatchJR(svc, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Test Group"},
		From:       telego.User{ID: 9104, FirstName: "FailClosedUser"},
		UserChatID: 91040,
	})
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 {
		t.Fatalf("expected declineChatJoinRequest on fail_closed")
	}
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 0 {
		t.Fatalf("expected NO DM on fail_closed, got %+v", sends)
	}

	// 5. AI Borderline with BorderlinePending + Web Captcha enabled -> sends Web Captcha DM
	aiMu.Lock()
	aiMode = "borderline"
	aiMu.Unlock()
	groupCfg.ErrorPolicy = domain.ErrorPolicyPending
	_ = st.Groups.Save(ctx, groupCfg)
	mockTG.resetCalls()
	dispatchJR(svc, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Test Group"},
		From:       telego.User{ID: 9105, FirstName: "BorderCapUser"},
		UserChatID: 91050,
	})
	sends := mockTG.findCalls("sendMessage")
	if len(sends) != 1 {
		t.Fatalf("expected Web Captcha DM on borderline pending, got %+v", sends)
	}
	rawKB, _ := json.Marshal(sends[0].body["reply_markup"])
	if !strings.Contains(string(rawKB), `"web_app"`) {
		t.Fatalf("expected web_app button in DM, got %s", rawKB)
	}

	// 6. AI Borderline with Web Captcha disabled -> keeps pending, sends NO DM
	svcNoCap := NewService(tgBot, &config.Config{
		Telegram:   cfg.Telegram,
		AI:         cfg.AI,
		WebCaptcha: config.WebCaptchaConfig{Enabled: false},
	}, st, nil, registry, eval, NewKeepPendingFallbackHandler(), slog.Default())
	mockTG.resetCalls()
	dispatchJR(svcNoCap, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Test Group"},
		From:       telego.User{ID: 9106, FirstName: "KeepPendingUser"},
		UserChatID: 91060,
	})
	if len(mockTG.findCalls("sendMessage")) != 0 {
		t.Fatalf("expected NO DM when web captcha is disabled on borderline, got %+v", mockTG.findCalls("sendMessage"))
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
			DefaultProvider: "gemini",
			Timeout:         5 * time.Second,
			Providers: map[string]config.ProviderConfig{
				"gemini": {Type: config.ProviderGemini, Model: "gemini-decision-2", APIKey: "k", BaseURL: aiSrv.URL},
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

func TestResolvePending_JoinRequestErrorClassification(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	mockTG := newMockTelegramAPI(t)
	tgBot := mockTG.newBot(t)
	cfg := &config.Config{
		WebCaptcha: config.WebCaptchaConfig{Enabled: true, OnTimeout: config.WebCaptchaOnTimeoutReject},
	}
	svc := NewService(tgBot, cfg, st, nil, nil, nil, nil, slog.Default())

	groupCfg := domain.DefaultGroupConfig(-1001, domain.GroupDefaults{Mode: domain.ModeJoinRequest, BotLanguage: "zh-hans"})
	_ = st.Groups.Save(ctx, groupCfg)
	chCfg := domain.DefaultGroupConfig(-1002, domain.GroupDefaults{Mode: domain.ModeJoinRequest, BotLanguage: "zh-hans"})
	chCfg.ChatType = telego.ChatTypeChannel
	_ = st.Groups.Save(ctx, chCfg)

	seed := func(chatID, userID int64, ref, queryID string, dmMsgID int) {
		_ = st.Pending.Upsert(ctx, store.PendingVerification{
			ID:          makePendingID(chatID, userID, domain.ModeJoinRequest),
			ChatID:      chatID,
			UserID:      userID,
			UserChatID:  userID * 10,
			QueryID:     queryID,
			Mode:        domain.ModeJoinRequest,
			Reason:      "borderline",
			Status:      store.PendingStatusActive,
			ExternalRef: ref,
			MessageID:   dmMsgID,
			ExpiresAt:   time.Now().UTC().Add(5 * time.Minute),
		})
	}

	assertResolveErr := func(t *testing.T, err error, wantCode, wantState string, wantTerminal bool) {
		t.Helper()
		var rerr *webcaptcha.ResolveError
		if !errors.As(err, &rerr) {
			t.Fatalf("expected *webcaptcha.ResolveError, got %T (%v)", err, err)
		}
		if rerr.Code != wantCode || rerr.State != wantState || rerr.Terminal != wantTerminal {
			t.Fatalf("got ResolveError{code=%q state=%q terminal=%t}, want {%q %q %t}",
				rerr.Code, rerr.State, rerr.Terminal, wantCode, wantState, wantTerminal)
		}
	}

	// 1. Group join_request: USER_ALREADY_PARTICIPANT -> approved + DM edit
	seed(-1001, 1001, "wc:err1", "", 901)
	mockTG.resetCalls()
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "approveChatJoinRequest" {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: USER_ALREADY_PARTICIPANT"}`, true
		}
		return 0, "", false
	})
	err = svc.ResolvePending(ctx, -1001, 1001, true, "wc:err1")
	assertResolveErr(t, err, webcaptcha.ResolveCodeAlreadyApproved, "approved", true)
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:err1"); !ok || p.Status != store.PendingStatusApproved {
		t.Fatalf("expected status=approved, got ok=%v p=%+v", ok, p)
	}
	if edits := mockTG.findCalls("editMessageText"); len(edits) != 1 || !strings.Contains(edits[0].body["text"].(string), "已通过") {
		t.Fatalf("expected approved DM edit, got %+v", edits)
	}

	// 2. Channel join_request: HIDE_REQUESTER_MISSING + getChatMember(left) -> closed + channel closed DM
	seed(-1002, 1002, "wc:err2", "", 902)
	mockTG.resetCalls()
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "approveChatJoinRequest" {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: HIDE_REQUESTER_MISSING"}`, true
		}
		if method == "getChatMember" {
			return http.StatusOK, `{"ok":true,"result":{"status":"left","user":{"id":1002,"first_name":"U"}}}`, true
		}
		return 0, "", false
	})
	err = svc.ResolvePending(ctx, -1002, 1002, true, "wc:err2")
	assertResolveErr(t, err, webcaptcha.ResolveCodeRequestAlreadyHandled, "handled", true)
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:err2"); !ok || p.Status != store.PendingStatusClosed {
		t.Fatalf("expected status=closed, got ok=%v p=%+v", ok, p)
	}
	if edits := mockTG.findCalls("editMessageText"); len(edits) != 1 || !strings.Contains(edits[0].body["text"].(string), "频道") || !strings.Contains(edits[0].body["text"].(string), "已结束") {
		t.Fatalf("expected channel closed DM edit, got %+v", edits)
	}

	// 3. HIDE_REQUESTER_MISSING + getChatMember(member) -> approved
	seed(-1001, 1003, "wc:err3", "", 903)
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "approveChatJoinRequest" {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: HIDE_REQUESTER_MISSING"}`, true
		}
		if method == "getChatMember" {
			return http.StatusOK, `{"ok":true,"result":{"status":"member","user":{"id":1003,"first_name":"U"}}}`, true
		}
		return 0, "", false
	})
	err = svc.ResolvePending(ctx, -1001, 1003, true, "wc:err3")
	assertResolveErr(t, err, webcaptcha.ResolveCodeAlreadyApproved, "approved", true)
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:err3"); !ok || p.Status != store.PendingStatusApproved {
		t.Fatalf("expected status=approved, got ok=%v p=%+v", ok, p)
	}

	// 4a. Guard Bot QUERY_ID_INVALID -> fallback approveChatJoinRequest succeeds
	seed(-1001, 1004, "wc:err4a", "jrq_old_1", 0)
	mockTG.resetCalls()
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "answerChatJoinRequestQuery" {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: QUERY_ID_INVALID"}`, true
		}
		return 0, "", false
	})
	if err := svc.ResolvePending(ctx, -1001, 1004, true, "wc:err4a"); err != nil {
		t.Fatalf("expected guard fallback approveChatJoinRequest to succeed, got %v", err)
	}
	if len(mockTG.findCalls("approveChatJoinRequest")) != 1 {
		t.Fatalf("expected fallback approveChatJoinRequest called once")
	}
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:err4a"); !ok || p.Status != store.PendingStatusApproved {
		t.Fatalf("expected status=approved, got ok=%v p=%+v", ok, p)
	}

	// 4b. Guard Bot QUERY_ID_INVALID -> fallback approveChatJoinRequest returns HIDE_REQUESTER_MISSING -> closed
	seed(-1001, 1005, "wc:err4b", "jrq_old_2", 0)
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "answerChatJoinRequestQuery" {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: QUERY_ID_INVALID"}`, true
		}
		if method == "approveChatJoinRequest" {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: HIDE_REQUESTER_MISSING"}`, true
		}
		if method == "getChatMember" {
			return http.StatusOK, `{"ok":true,"result":{"status":"left","user":{"id":1005,"first_name":"U"}}}`, true
		}
		return 0, "", false
	})
	err = svc.ResolvePending(ctx, -1001, 1005, true, "wc:err4b")
	assertResolveErr(t, err, webcaptcha.ResolveCodeRequestAlreadyHandled, "handled", true)
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:err4b"); !ok || p.Status != store.PendingStatusClosed {
		t.Fatalf("expected status=closed, got ok=%v p=%+v", ok, p)
	}

	// 5. Permission denied (CHAT_ADMIN_REQUIRED / 403), limit (USER_CHANNELS_TOO_MUCH), transient (500)
	seed(-1001, 1006, "wc:err5", "", 0)
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "approveChatJoinRequest" {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: CHAT_ADMIN_REQUIRED"}`, true
		}
		return 0, "", false
	})
	assertResolveErr(t, svc.ResolvePending(ctx, -1001, 1006, true, "wc:err5"), webcaptcha.ResolveCodeBotPermissionDenied, "resolve_error", true)

	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "approveChatJoinRequest" {
			return http.StatusForbidden, `{"ok":false,"error_code":403,"description":"Forbidden: bot was kicked from the supergroup chat"}`, true
		}
		return 0, "", false
	})
	assertResolveErr(t, svc.ResolvePending(ctx, -1001, 1006, true, "wc:err5"), webcaptcha.ResolveCodeBotPermissionDenied, "resolve_error", true)

	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "approveChatJoinRequest" {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: USER_CHANNELS_TOO_MUCH"}`, true
		}
		return 0, "", false
	})
	assertResolveErr(t, svc.ResolvePending(ctx, -1001, 1006, true, "wc:err5"), webcaptcha.ResolveCodeTelegramLimit, "resolve_error", true)

	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "approveChatJoinRequest" {
			return http.StatusInternalServerError, `{"ok":false,"error_code":500,"description":"Internal Server Error"}`, true
		}
		return 0, "", false
	})
	assertResolveErr(t, svc.ResolvePending(ctx, -1001, 1006, true, "wc:err5"), webcaptcha.ResolveCodeTransient, "resolve_error", false)
}

func TestPostJoin_PreCheckAndExpiryRespectAdminManualActions(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	mockTG := newMockTelegramAPI(t)
	tgBot := mockTG.newBot(t)
	cfg := &config.Config{
		WebCaptcha: config.WebCaptchaConfig{Enabled: true, OnTimeout: config.WebCaptchaOnTimeoutReject},
	}
	svc := NewService(tgBot, cfg, st, nil, nil, nil, nil, slog.Default())
	_ = st.Groups.Save(ctx, domain.DefaultGroupConfig(-1001, domain.GroupDefaults{Mode: domain.ModePostJoin, FailAction: domain.FailActionKick}))

	seedPJ := func(userID int64, ref string, msgID int, expired bool) store.PendingVerification {
		exp := time.Now().UTC().Add(5 * time.Minute)
		if expired {
			exp = time.Now().UTC().Add(-time.Minute)
		}
		p := store.PendingVerification{
			ID:          makePendingID(-1001, userID, domain.ModePostJoin),
			ChatID:      -1001,
			UserID:      userID,
			Mode:        domain.ModePostJoin,
			Reason:      "borderline",
			Status:      store.PendingStatusActive,
			ExternalRef: ref,
			MessageID:   msgID,
			ExpiresAt:   exp,
		}
		_ = st.Pending.Upsert(ctx, p)
		return p
	}

	// 1. ResolvePending: admin already unmuted (member) -> already_approved, no restrictChatMember
	seedPJ(2001, "wc:pj1", 801, false)
	mockTG.resetCalls()
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "getChatMember" {
			return http.StatusOK, `{"ok":true,"result":{"status":"member","user":{"id":2001,"first_name":"U"}}}`, true
		}
		return 0, "", false
	})
	err = svc.ResolvePending(ctx, -1001, 2001, true, "wc:pj1")
	var rerr *webcaptcha.ResolveError
	if !errors.As(err, &rerr) || rerr.Code != webcaptcha.ResolveCodeAlreadyApproved || !rerr.Terminal {
		t.Fatalf("expected already_approved, got %v", err)
	}
	if len(mockTG.findCalls("restrictChatMember")) != 0 {
		t.Fatal("must not call restrictChatMember when user is already unrestricted")
	}

	// 2. ResolvePending: admin already banned (kicked) -> already_rejected, no restrictChatMember
	seedPJ(2002, "wc:pj2", 802, false)
	mockTG.resetCalls()
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "getChatMember" {
			return http.StatusOK, `{"ok":true,"result":{"status":"kicked","user":{"id":2002,"first_name":"U"}}}`, true
		}
		return 0, "", false
	})
	err = svc.ResolvePending(ctx, -1001, 2002, true, "wc:pj2")
	if !errors.As(err, &rerr) || rerr.Code != webcaptcha.ResolveCodeAlreadyRejected || !rerr.Terminal {
		t.Fatalf("expected already_rejected, got %v", err)
	}
	if len(mockTG.findCalls("restrictChatMember")) != 0 {
		t.Fatal("must not call restrictChatMember on banned user")
	}

	// 3. ResolvePending: user already left -> user_not_in_chat, status=closed
	seedPJ(2003, "wc:pj3", 803, false)
	mockTG.resetCalls()
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "getChatMember" {
			return http.StatusOK, `{"ok":true,"result":{"status":"left","user":{"id":2003,"first_name":"U"}}}`, true
		}
		return 0, "", false
	})
	err = svc.ResolvePending(ctx, -1001, 2003, true, "wc:pj3")
	if !errors.As(err, &rerr) || rerr.Code != webcaptcha.ResolveCodeUserNotInChat || !rerr.Terminal {
		t.Fatalf("expected user_not_in_chat, got %v", err)
	}
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:pj3"); !ok || p.Status != store.PendingStatusClosed {
		t.Fatalf("expected status=closed, got ok=%v p=%+v", ok, p)
	}

	// 4. ExpirePending: admin already unmuted -> does NOT kick, transitions to approved and deletes prompt only
	pExp := seedPJ(2004, "wc:pj4", 804, true)
	pExp.ServiceMessageID = 704
	_ = st.Pending.Upsert(ctx, pExp)
	mockTG.resetCalls()
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "getChatMember" {
			return http.StatusOK, `{"ok":true,"result":{"status":"member","user":{"id":2004,"first_name":"U"}}}`, true
		}
		return 0, "", false
	})
	if err := svc.ExpirePending(ctx, pExp); err != nil {
		t.Fatalf("ExpirePending: %v", err)
	}
	if len(mockTG.findCalls("banChatMember")) != 0 || len(mockTG.findCalls("unbanChatMember")) != 0 {
		t.Fatal("must not kick user already approved by admin")
	}
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:pj4"); !ok || p.Status != store.PendingStatusApproved {
		t.Fatalf("expected status=approved, got ok=%v p=%+v", ok, p)
	}
	delIDs := deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	if !containsInt(delIDs, 804) || containsInt(delIDs, 704) {
		t.Fatalf("expected only prompt 804 deleted (service msg 704 preserved), got %v", delIDs)
	}
}

func TestReconcilePendingFromChatMember(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	mockTG := newMockTelegramAPI(t)
	tgBot := mockTG.newBot(t)
	cfg := &config.Config{WebCaptcha: config.WebCaptchaConfig{Enabled: true}}
	svc := NewService(tgBot, cfg, st, nil, nil, nil, nil, slog.Default())
	svc.botID = 9999

	_ = st.Groups.Save(ctx, domain.DefaultGroupConfig(-1001, domain.GroupDefaults{Mode: domain.ModeJoinRequest, BotLanguage: "zh-hans"}))
	chCfg := domain.DefaultGroupConfig(-1002, domain.GroupDefaults{Mode: domain.ModeJoinRequest, BotLanguage: "zh-hans"})
	chCfg.ChatType = telego.ChatTypeChannel
	_ = st.Groups.Save(ctx, chCfg)
	_ = st.Groups.Save(ctx, domain.DefaultGroupConfig(-1003, domain.GroupDefaults{Mode: domain.ModePostJoin, BotLanguage: "zh-hans"}))

	// 1. join_request group manual approval
	_ = st.Pending.Upsert(ctx, store.PendingVerification{
		ID: makePendingID(-1001, 3001, domain.ModeJoinRequest), ChatID: -1001, UserID: 3001, UserChatID: 30010,
		Mode: domain.ModeJoinRequest, Status: store.PendingStatusActive, ExternalRef: "wc:rec1", MessageID: 911,
	})
	mockTG.resetCalls()
	svc.reconcilePendingFromChatMember(ctx, telego.ChatMemberUpdated{
		Chat:          telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		From:          telego.User{ID: 42, FirstName: "Admin"},
		OldChatMember: &telego.ChatMemberLeft{Status: telego.MemberStatusLeft, User: telego.User{ID: 3001}},
		NewChatMember: &telego.ChatMemberMember{Status: telego.MemberStatusMember, User: telego.User{ID: 3001}},
	})
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:rec1"); !ok || p.Status != store.PendingStatusApproved {
		t.Fatalf("expected group join_request reconciled to approved, got ok=%v p=%+v", ok, p)
	}
	if len(mockTG.findCalls("editMessageText")) != 1 {
		t.Fatalf("expected DM edited on manual approval")
	}

	// 2. join_request channel manual approval
	_ = st.Pending.Upsert(ctx, store.PendingVerification{
		ID: makePendingID(-1002, 3002, domain.ModeJoinRequest), ChatID: -1002, UserID: 3002, UserChatID: 30020,
		Mode: domain.ModeJoinRequest, Status: store.PendingStatusActive, ExternalRef: "wc:rec2", MessageID: 912,
	})
	svc.reconcilePendingFromChatMember(ctx, telego.ChatMemberUpdated{
		Chat:          telego.Chat{ID: -1002, Type: telego.ChatTypeChannel},
		From:          telego.User{ID: 42, FirstName: "Admin"},
		OldChatMember: &telego.ChatMemberLeft{Status: telego.MemberStatusLeft, User: telego.User{ID: 3002}},
		NewChatMember: &telego.ChatMemberMember{Status: telego.MemberStatusMember, User: telego.User{ID: 3002}},
	})
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:rec2"); !ok || p.Status != store.PendingStatusApproved {
		t.Fatalf("expected channel join_request reconciled to approved, got ok=%v p=%+v", ok, p)
	}

	// 3. post_join: bot's own restrict update is ignored; admin manual unmute -> approved (keep service msg);
	//    admin manual ban -> rejected (delete join + leave service msgs); user self-leave -> closed (delete join + leave service msgs).
	_ = st.Pending.Upsert(ctx, store.PendingVerification{
		ID: makePendingID(-1003, 3003, domain.ModePostJoin), ChatID: -1003, UserID: 3003,
		Mode: domain.ModePostJoin, Status: store.PendingStatusActive, ExternalRef: "wc:rec3", MessageID: 913, ServiceMessageID: 613,
	})
	// Bot's own update must be ignored.
	svc.reconcilePendingFromChatMember(ctx, telego.ChatMemberUpdated{
		Chat:          telego.Chat{ID: -1003, Type: telego.ChatTypeSupergroup},
		From:          telego.User{ID: svc.botID, IsBot: true},
		OldChatMember: &telego.ChatMemberRestricted{Status: telego.MemberStatusRestricted, IsMember: true, CanSendMessages: false, User: telego.User{ID: 3003}},
		NewChatMember: &telego.ChatMemberMember{Status: telego.MemberStatusMember, User: telego.User{ID: 3003}},
	})
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:rec3"); !ok || p.Status != store.PendingStatusActive {
		t.Fatalf("bot self update must be ignored, got ok=%v p=%+v", ok, p)
	}
	// Admin manual unmute -> approved (prompt 913 deleted, join service msg 613 kept).
	mockTG.resetCalls()
	svc.reconcilePendingFromChatMember(ctx, telego.ChatMemberUpdated{
		Chat:          telego.Chat{ID: -1003, Type: telego.ChatTypeSupergroup},
		From:          telego.User{ID: 42, FirstName: "Admin"},
		OldChatMember: &telego.ChatMemberRestricted{Status: telego.MemberStatusRestricted, IsMember: true, CanSendMessages: false, User: telego.User{ID: 3003}},
		NewChatMember: &telego.ChatMemberMember{Status: telego.MemberStatusMember, User: telego.User{ID: 3003}},
	})
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:rec3"); !ok || p.Status != store.PendingStatusApproved {
		t.Fatalf("expected post_join manual unmute -> approved, got ok=%v p=%+v", ok, p)
	}
	delIDs := deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	if !containsInt(delIDs, 913) || containsInt(delIDs, 613) {
		t.Fatalf("expected only prompt 913 deleted on manual unmute (keep service msg 613), got %v", delIDs)
	}

	// Admin manual ban -> rejected (prompt 914, join service msg 614, and admin's left_chat_member 624 all deleted).
	_ = st.Pending.Upsert(ctx, store.PendingVerification{
		ID: makePendingID(-1003, 3004, domain.ModePostJoin), ChatID: -1003, UserID: 3004,
		Mode: domain.ModePostJoin, Status: store.PendingStatusActive, ExternalRef: "wc:rec4", MessageID: 914, ServiceMessageID: 614,
	})
	mockTG.resetCalls()
	svc.reconcilePendingFromChatMember(ctx, telego.ChatMemberUpdated{
		Chat:          telego.Chat{ID: -1003, Type: telego.ChatTypeSupergroup},
		From:          telego.User{ID: 42, FirstName: "Admin"},
		OldChatMember: &telego.ChatMemberRestricted{Status: telego.MemberStatusRestricted, IsMember: true, User: telego.User{ID: 3004}},
		NewChatMember: &telego.ChatMemberBanned{Status: telego.MemberStatusBanned, User: telego.User{ID: 3004}},
	})
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:rec4"); !ok || p.Status != store.PendingStatusRejected {
		t.Fatalf("expected post_join manual ban -> rejected, got ok=%v p=%+v", ok, p)
	}
	svc.cleanupRejectedLeftChatMemberMessage(ctx, telego.Message{
		MessageID:      624,
		Chat:           telego.Chat{ID: -1003, Type: telego.ChatTypeSupergroup},
		From:           &telego.User{ID: 42, FirstName: "Admin"},
		LeftChatMember: &telego.User{ID: 3004, FirstName: "BannedUser"},
	})
	delIDs = deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	for _, want := range []int{914, 614, 624} {
		if !containsInt(delIDs, want) {
			t.Fatalf("expected message %d deleted on admin manual ban, got %v", want, delIDs)
		}
	}

	// User self-leave -> closed (prompt 915, join service msg 615, and user's left_chat_member 625 all deleted,
	// even if left_chat_member arrives before chat_member).
	_ = st.Pending.Upsert(ctx, store.PendingVerification{
		ID: makePendingID(-1003, 3005, domain.ModePostJoin), ChatID: -1003, UserID: 3005,
		Mode: domain.ModePostJoin, Status: store.PendingStatusActive, ExternalRef: "wc:rec5", MessageID: 915, ServiceMessageID: 615,
	})
	mockTG.resetCalls()
	svc.cleanupRejectedLeftChatMemberMessage(ctx, telego.Message{
		MessageID:      625,
		Chat:           telego.Chat{ID: -1003, Type: telego.ChatTypeSupergroup},
		From:           &telego.User{ID: 3005, FirstName: "User"},
		LeftChatMember: &telego.User{ID: 3005, FirstName: "User"},
	})
	svc.reconcilePendingFromChatMember(ctx, telego.ChatMemberUpdated{
		Chat:          telego.Chat{ID: -1003, Type: telego.ChatTypeSupergroup},
		From:          telego.User{ID: 3005, FirstName: "User"},
		OldChatMember: &telego.ChatMemberRestricted{Status: telego.MemberStatusRestricted, IsMember: true, User: telego.User{ID: 3005}},
		NewChatMember: &telego.ChatMemberLeft{Status: telego.MemberStatusLeft, User: telego.User{ID: 3005}},
	})
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:rec5"); !ok || p.Status != store.PendingStatusClosed {
		t.Fatalf("expected post_join leave -> closed, got ok=%v p=%+v", ok, p)
	}
	delIDs = deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	for _, want := range []int{915, 615, 625} {
		if !containsInt(delIDs, want) {
			t.Fatalf("expected message %d deleted on unverified user leave, got %v", want, delIDs)
		}
	}
}

func TestChallengeTTL_PerGroupOverride_MenuAndCommand(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	mockTG := newMockTelegramAPI(t)
	adminID := int64(42)
	nonAdminID := int64(99)
	groupID := int64(-1009)
	mockTG.setHandler(func(method string, body map[string]any) (int, string, bool) {
		if method == "getChatMember" {
			uid := int64(0)
			if v, ok := body["user_id"].(float64); ok {
				uid = int64(v)
			}
			if uid == adminID {
				return http.StatusOK, `{"ok":true,"result":{"status":"administrator","user":{"id":42,"first_name":"Admin"}}}`, true
			}
			return http.StatusOK, `{"ok":true,"result":{"status":"member","user":{"id":99,"first_name":"Member"}}}`, true
		}
		return 0, "", false
	})

	tgBot := mockTG.newBot(t)

	// 1. When web_captcha is disabled: home hides TTL button, ttl ops rejected, /setttl returns unavailable.
	svcOff := NewService(tgBot, &config.Config{WebCaptcha: config.WebCaptchaConfig{Enabled: false}}, st, nil, nil, nil, nil, slog.Default())
	groupCfg := domain.DefaultGroupConfig(groupID, domain.GroupDefaults{Mode: domain.ModeJoinRequest, BotLanguage: "zh-hans"})
	_ = st.Groups.Save(ctx, groupCfg)

	homeOff, kbOff := svcOff.renderMenuPage(ctx, groupCfg, "home", true, i18n.LocaleZhHans)
	if strings.Contains(homeOff, "验证超时") {
		t.Fatalf("home menu must hide challenge_ttl when web_captcha disabled:\n%s", homeOff)
	}
	for _, row := range kbOff.InlineKeyboard {
		for _, btn := range row {
			if strings.HasSuffix(btn.CallbackData, ":nav:ttl") {
				t.Fatalf("home menu must not render ttl button when web_captcha disabled")
			}
		}
	}
	if _, changed := svcOff.applyMenuOp(ctx, &groupCfg, "ttl", "120", i18n.LocaleZhHans, "zh-CN"); changed || groupCfg.ChallengeTTLSec != 0 {
		t.Fatalf("ttl callback must be rejected when web_captcha disabled")
	}

	// 2. When web_captcha is enabled: home shows TTL button & line, menu ops update & reset ChallengeTTLSec.
	aiOff := false
	cfgOn := &config.Config{
		AI: config.AIConfig{Enabled: &aiOff},
		WebCaptcha: config.WebCaptchaConfig{
			Enabled:          true,
			PublicURL:        "https://cap.example.com",
			MiniAppShortName: "guard_app",
			GuardBotMode:     true,
			ChallengeTTL:     5 * time.Minute,
			OnTimeout:        config.WebCaptchaOnTimeoutReject,
		},
	}
	svcOn := NewService(tgBot, cfgOn, st, nil, nil, nil, nil, slog.Default())
	svcOn.botUsername = "ttl_test_bot"
	svcOn.SetFallbackHandler(NewWebCaptchaFallbackHandler(tgBot, st.Pending, cfgOn.WebCaptcha, svcOn.BotUsername, slog.Default()))

	homeOn, kbOn := svcOn.renderMenuPage(ctx, groupCfg, "home", true, i18n.LocaleZhHans)
	if !strings.Contains(homeOn, "验证超时: <b>5分钟</b>") {
		t.Fatalf("expected default 5分钟 timeout on home menu:\n%s", homeOn)
	}
	foundTTLBtn := false
	for _, row := range kbOn.InlineKeyboard {
		for _, btn := range row {
			if strings.HasSuffix(btn.CallbackData, ":nav:ttl") && strings.Contains(btn.Text, "5分钟") {
				foundTTLBtn = true
			}
		}
	}
	if !foundTTLBtn {
		t.Fatalf("expected nav:ttl button on home menu when web_captcha enabled")
	}

	// Menu op: select 120s (2m), then reset to default.
	toast, changed := svcOn.applyMenuOp(ctx, &groupCfg, "ttl", "120", i18n.LocaleZhHans, "zh-CN")
	if !changed || groupCfg.ChallengeTTLSec != 120 || !strings.Contains(toast, "2分钟") {
		t.Fatalf("unexpected ttl menu op: changed=%v sec=%d toast=%q", changed, groupCfg.ChallengeTTLSec, toast)
	}
	ttlText, ttlKB := svcOn.renderMenuPage(ctx, groupCfg, "ttl", true, i18n.LocaleZhHans)
	if !strings.Contains(ttlText, "<b>2分钟</b>") || len(ttlKB.InlineKeyboard) != 4 {
		t.Fatalf("unexpected ttl submenu: text=%q rows=%d", ttlText, len(ttlKB.InlineKeyboard))
	}
	// Verify 2分钟 button is selected with radio bullet.
	foundSelected := false
	for _, row := range ttlKB.InlineKeyboard {
		for _, btn := range row {
			if strings.HasSuffix(btn.CallbackData, ":ttl:120") && strings.HasPrefix(btn.Text, "🔘 ") {
				foundSelected = true
			}
		}
	}
	if !foundSelected {
		t.Fatalf("expected 2分钟 preset button highlighted with radio bullet")
	}

	toast, changed = svcOn.applyMenuOp(ctx, &groupCfg, "ttl", "def", i18n.LocaleZhHans, "zh-CN")
	if !changed || groupCfg.ChallengeTTLSec != 0 || !strings.Contains(toast, "5分钟") {
		t.Fatalf("unexpected ttl reset menu op: changed=%v sec=%d toast=%q", changed, groupCfg.ChallengeTTLSec, toast)
	}

	// 3. /setttl command dispatch tests.
	dispatchMsg := func(svc *Service, fromID int64, text string) {
		t.Helper()
		done := make(chan struct{})
		msg := telego.Message{
			MessageID: 1,
			Chat:      telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "TTL Group"},
			From:      &telego.User{ID: fromID, FirstName: "U", LanguageCode: "zh-hans"},
			Text:      text,
		}
		ch := make(chan telego.Update, 1)
		ch <- telego.Update{UpdateID: 1, Message: &msg}
		close(ch)
		h, err := th.NewBotHandler(svc.bot, ch)
		if err != nil {
			t.Fatalf("NewBotHandler: %v", err)
		}
		h.Use(func(c *th.Context, u telego.Update) error {
			defer close(done)
			return c.Next(u)
		})
		svc.registerHandlers(h)
		if err := h.Start(); err != nil {
			t.Fatalf("Start: %v", err)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("timeout waiting for command %q", text)
		}
	}

	// Disabled bot rejects /setttl.
	mockTG.resetCalls()
	dispatchMsg(svcOff, adminID, "/setttl 2min")
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 1 || !strings.Contains(sends[0].body["text"].(string), "未启用") {
		t.Fatalf("expected unavailable reply when web_captcha disabled, got %+v", sends)
	}

	// Non-admin rejected.
	mockTG.resetCalls()
	dispatchMsg(svcOn, nonAdminID, "/setttl 30s")
	if got, _, _ := st.Groups.Get(ctx, groupID); got.ChallengeTTLSec != 0 {
		t.Fatalf("non-admin must not modify ChallengeTTLSec, got %d", got.ChallengeTTLSec)
	}

	// No args opens sttl inline picker keyboard.
	mockTG.resetCalls()
	dispatchMsg(svcOn, adminID, "/setttl")
	sends := mockTG.findCalls("sendMessage")
	if len(sends) != 1 || sends[0].body["reply_markup"] == nil || !strings.Contains(sends[0].body["text"].(string), "验证超时时间") {
		t.Fatalf("expected /setttl with no args to render inline picker, got %+v", sends)
	}

	// /setttl 30s persists 30s.
	mockTG.resetCalls()
	dispatchMsg(svcOn, adminID, "/setttl 30s")
	gotCfg, _, _ := st.Groups.Get(ctx, groupID)
	if gotCfg.ChallengeTTLSec != 30 {
		t.Fatalf("expected ChallengeTTLSec=30 after /setttl 30s, got %d", gotCfg.ChallengeTTLSec)
	}
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 1 || !strings.Contains(sends[0].body["text"].(string), "30秒") {
		t.Fatalf("expected 30秒 confirmation, got %+v", sends)
	}

	// /setttl 2min persists 120s.
	mockTG.resetCalls()
	dispatchMsg(svcOn, adminID, "/setttl 2min")
	gotCfg, _, _ = st.Groups.Get(ctx, groupID)
	if gotCfg.ChallengeTTLSec != 120 {
		t.Fatalf("expected ChallengeTTLSec=120 after /setttl 2min, got %d", gotCfg.ChallengeTTLSec)
	}

	// Out of range rejected without overwriting.
	mockTG.resetCalls()
	dispatchMsg(svcOn, adminID, "/setttl 10s")
	gotCfg, _, _ = st.Groups.Get(ctx, groupID)
	if gotCfg.ChallengeTTLSec != 120 {
		t.Fatalf("out-of-range /setttl 10s must not change saved value, got %d", gotCfg.ChallengeTTLSec)
	}
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 1 || !strings.Contains(sends[0].body["text"].(string), "30秒") {
		t.Fatalf("expected range error message, got %+v", sends)
	}

	// Invalid format rejected.
	mockTG.resetCalls()
	dispatchMsg(svcOn, adminID, "/setttl 120")
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 1 || !strings.Contains(sends[0].body["text"].(string), "格式不对") {
		t.Fatalf("expected invalid format message, got %+v", sends)
	}

	// /status reflects customized 2分钟 timeout.
	mockTG.resetCalls()
	dispatchMsg(svcOn, adminID, "/status")
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 1 || !strings.Contains(sends[0].body["text"].(string), "验证超时时间: <b>2分钟</b>") {
		t.Fatalf("expected /status to display 2分钟 timeout, got %+v", sends)
	}

	// 4. Runtime verification flows respect per-group ChallengeTTLSec (30s) in both ExpiresAt and prompt text!
	gotCfg.ChallengeTTLSec = 30
	_ = st.Groups.Save(ctx, gotCfg)

	// 4a. WebCaptchaFallbackHandler DM join_request + post_join prompt and ExpiresAt
	h := NewWebCaptchaFallbackHandler(tgBot, st.Pending, cfgOn.WebCaptcha, svcOn.BotUsername, slog.Default())
	mockTG.resetCalls()
	before := time.Now().UTC()
	outJR, err := h.Handle(ctx, FallbackRequest{
		PendingID:   "-1009:71:join_request",
		ChatID:      groupID,
		UserID:      71,
		UserChatID:  7100,
		Mode:        domain.ModeJoinRequest,
		Reason:      FallbackReasonDirectCaptcha,
		GroupConfig: gotCfg,
		Profile:     domain.UserProfile{UserID: 71, FirstName: "FastUser", ChatTitle: "TTL Group"},
	})
	if err != nil || !outJR.Handled {
		t.Fatalf("fallback Handle join_request failed: out=%+v err=%v", outJR, err)
	}
	ttlDelta := outJR.ExpiresAt.Sub(before)
	if ttlDelta < 25*time.Second || ttlDelta > 40*time.Second {
		t.Fatalf("expected ~30s ExpiresAt from group ChallengeTTLSec, got %v", ttlDelta)
	}
	sends = mockTG.findCalls("sendMessage")
	if len(sends) != 1 || !strings.Contains(sends[0].body["text"].(string), "<b>30秒</b>") {
		t.Fatalf("expected DM prompt to show 30秒, got %+v", sends)
	}

	// 4b. Guard Bot join_request uses per-group ChallengeTTLSec (90s -> ~1m30s)
	gotCfg.ChallengeTTLSec = 90
	_ = st.Groups.Save(ctx, gotCfg)
	beforeGuard := time.Now().UTC()
	if err := svcOn.handleGuardBotJoinRequest(ctx, gotCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Title: "TTL Group"},
		From:       telego.User{ID: 72, FirstName: "GuardTTLUser"},
		UserChatID: 7200,
		QueryID:    "jrq_ttl_72",
	}); err != nil {
		t.Fatalf("handleGuardBotJoinRequest: %v", err)
	}
	pGuard, ok, err := st.Pending.GetActive(ctx, groupID, 72)
	if err != nil || !ok {
		t.Fatalf("expected active guard pending record, got ok=%v err=%v", ok, err)
	}
	guardDelta := pGuard.ExpiresAt.Sub(beforeGuard)
	if guardDelta < 85*time.Second || guardDelta > 100*time.Second {
		t.Fatalf("expected ~90s ExpiresAt from group ChallengeTTLSec in Guard Bot, got %v", guardDelta)
	}

	// 5. /setttl default resets to 0 (inherits 5m global default).
	mockTG.resetCalls()
	dispatchMsg(svcOn, adminID, "/setttl default")
	gotCfg, _, _ = st.Groups.Get(ctx, groupID)
	if gotCfg.ChallengeTTLSec != 0 {
		t.Fatalf("expected ChallengeTTLSec=0 after /setttl default, got %d", gotCfg.ChallengeTTLSec)
	}
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 1 || !strings.Contains(sends[0].body["text"].(string), "5分钟") {
		t.Fatalf("expected default 5分钟 reset confirmation, got %+v", sends)
	}
}

func TestJoinRequest_FailActionBanBehavior(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	mockTG := newMockTelegramAPI(t)
	tgBot := mockTG.newBot(t)

	var aiMu sync.Mutex
	var aiMode string
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		aiMu.Lock()
		mode := aiMode
		aiMu.Unlock()
		if mode == "error" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"upstream failed"}`))
			return
		}
		spam := 0.05
		overall := "safe"
		switch mode {
		case "reject":
			spam = 0.95
			overall = "high_risk"
		case "borderline":
			spam = 0.55
			overall = "suspicious"
		}
		resp := map[string]any{
			"model": "gemini-decision-2",
			"answers": map[string]any{
				"spam_score": map[string]any{
					"type":          "score",
					"score":         spam * 4,
					"confidence":    0.95,
					"probabilities": map[string]float64{"0": 1 - spam, "4": spam},
				},
				"crawling_bot_score": map[string]any{
					"type":          "score",
					"score":         0.1,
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

	aiOn := true
	cfg := &config.Config{
		Telegram: config.TelegramConfig{Token: "123456:mock_token", DownloadTimeout: 2 * time.Second},
		AI: config.AIConfig{
			Enabled:         &aiOn,
			DefaultProvider: "gemini",
			Timeout:         5 * time.Second,
			Providers: map[string]config.ProviderConfig{
				"gemini": {Type: config.ProviderGemini, Model: "gemini-decision-2", APIKey: "k", BaseURL: aiSrv.URL},
			},
		},
		WebCaptcha: config.WebCaptchaConfig{
			Enabled:      true,
			PublicURL:    "https://cap.example.com",
			GuardBotMode: false,
			ChallengeTTL: 5 * time.Minute,
			OnTimeout:    config.WebCaptchaOnTimeoutReject,
		},
	}

	registry, err := provider.NewRegistry(ctx, cfg.AI, aiSrv.Client(), slog.Default())
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	eval := evaluator.New(registry, nil, false, 5*time.Second, slog.Default())
	svc := NewService(tgBot, cfg, st, nil, registry, eval, nil, slog.Default())
	svc.SetFallbackHandler(NewWebCaptchaFallbackHandler(tgBot, st.Pending, cfg.WebCaptcha, svc.BotUsername, slog.Default()))

	groupID := int64(-1009981)
	auditLogChatID := int64(-1009999)
	groupCfg := domain.DefaultGroupConfig(groupID, domain.GroupDefaults{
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
		FailAction:                 domain.FailActionBan,
		BorderlineAction:           domain.BorderlineReject,
		ErrorPolicy:                domain.ErrorPolicyFailClosed,
		BotLanguage:                "zh-hans",
	})
	groupCfg.ChatType = telego.ChatTypeSupergroup
	groupCfg.AuditLogChatID = auditLogChatID
	_ = st.Groups.Save(ctx, groupCfg)

	dispatchJR := func(req telego.ChatJoinRequest) {
		t.Helper()
		done := make(chan struct{})
		ch := make(chan telego.Update, 1)
		ch <- telego.Update{UpdateID: 1, ChatJoinRequest: &req}
		close(ch)
		h, err := th.NewBotHandler(svc.bot, ch)
		if err != nil {
			t.Fatalf("NewBotHandler: %v", err)
		}
		h.Use(func(c *th.Context, u telego.Update) error {
			defer close(done)
			return c.Next(u)
		})
		svc.registerHandlers(h)
		if err := h.Start(); err != nil {
			t.Fatalf("Start: %v", err)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("timeout waiting for join_request handler")
		}
	}

	// 1. Non-Guard AI Reject with FailActionBan -> declines AND permanently bans (no until_date).
	aiMu.Lock()
	aiMode = "reject"
	aiMu.Unlock()
	mockTG.resetCalls()
	dispatchJR(telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Ban Group"},
		From:       telego.User{ID: 6101, FirstName: "Spammer"},
		UserChatID: 61010,
	})
	svc.waitAuditIdle()
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 {
		t.Fatalf("expected 1 declineChatJoinRequest, got %d", len(mockTG.findCalls("declineChatJoinRequest")))
	}
	bans := mockTG.findCalls("banChatMember")
	if len(bans) != 1 {
		t.Fatalf("expected 1 banChatMember on join_request reject with FailActionBan, got %d", len(bans))
	}
	if _, hasUntil := bans[0].body["until_date"]; hasUntil {
		t.Fatalf("expected permanent ban without until_date, got %+v", bans[0].body)
	}
	auditMsgs := mockTG.findCalls("sendMessage")
	if len(auditMsgs) != 1 || !strings.Contains(auditMsgs[0].body["text"].(string), "拒绝入群申请并封禁") {
		t.Fatalf("expected localized decline+ban audit message, got %+v", auditMsgs)
	}

	// 2. Non-Guard BorderlineReject with FailActionBan -> declines AND permanently bans, audit includes reason.
	aiMu.Lock()
	aiMode = "borderline"
	aiMu.Unlock()
	mockTG.resetCalls()
	dispatchJR(telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Ban Group"},
		From:       telego.User{ID: 6102, FirstName: "BorderUser"},
		UserChatID: 61020,
	})
	svc.waitAuditIdle()
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 || len(mockTG.findCalls("banChatMember")) != 1 {
		t.Fatalf("expected decline+ban on BorderlineReject, got decline=%d ban=%d",
			len(mockTG.findCalls("declineChatJoinRequest")), len(mockTG.findCalls("banChatMember")))
	}
	auditMsgs = mockTG.findCalls("sendMessage")
	if len(auditMsgs) != 1 || !strings.Contains(auditMsgs[0].body["text"].(string), "拒绝入群申请并封禁") || !strings.Contains(auditMsgs[0].body["text"].(string), "原因:") {
		t.Fatalf("expected borderline reject audit with action and reason, got %+v", auditMsgs)
	}

	// 3. Non-Guard ErrorPolicyFailClosed (API error & timeout) with FailActionBan -> MUST ONLY decline, NEVER ban.
	aiMu.Lock()
	aiMode = "error"
	aiMu.Unlock()
	mockTG.resetCalls()
	dispatchJR(telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Ban Group"},
		From:       telego.User{ID: 6103, FirstName: "ErrUser"},
		UserChatID: 61030,
	})
	svc.waitAuditIdle()
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 {
		t.Fatalf("expected declineChatJoinRequest on fail_closed API error")
	}
	if len(mockTG.findCalls("banChatMember")) != 0 {
		t.Fatalf("must NEVER ban on API error fail_closed, got %d bans", len(mockTG.findCalls("banChatMember")))
	}

	mockTG.resetCalls()
	_ = svc.handleJoinRequestError(ctx, groupCfg, telego.ChatJoinRequest{
		Chat: telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Ban Group"},
		From: telego.User{ID: 6104, FirstName: "TimeoutUser"},
	}, domain.UserProfile{UserID: 6104, FirstName: "TimeoutUser"}, context.DeadlineExceeded)
	svc.waitAuditIdle()
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 || len(mockTG.findCalls("banChatMember")) != 0 {
		t.Fatalf("must ONLY decline on timeout fail_closed, got decline=%d ban=%d",
			len(mockTG.findCalls("declineChatJoinRequest")), len(mockTG.findCalls("banChatMember")))
	}

	// 4. ExpirePending (Web Captcha timeout) with FailActionBan -> MUST ONLY decline, NEVER ban.
	mockTG.resetCalls()
	pExp := store.PendingVerification{
		ID:          makePendingID(groupID, 6105, domain.ModeJoinRequest),
		ChatID:      groupID,
		UserID:      6105,
		Mode:        domain.ModeJoinRequest,
		Reason:      string(FallbackReasonBorderline),
		Status:      store.PendingStatusActive,
		ExternalRef: "wc:jr_exp_6105",
		ExpiresAt:   time.Now().UTC().Add(-time.Minute),
	}
	_ = st.Pending.Upsert(ctx, pExp)
	if err := svc.ExpirePending(ctx, pExp); err != nil {
		t.Fatalf("ExpirePending: %v", err)
	}
	svc.waitAuditIdle()
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 || len(mockTG.findCalls("banChatMember")) != 0 {
		t.Fatalf("must ONLY decline on captcha timeout, got decline=%d ban=%d",
			len(mockTG.findCalls("declineChatJoinRequest")), len(mockTG.findCalls("banChatMember")))
	}

	// 5. FailActionKick -> ONLY declines, does NOT ban.
	kickCfg := groupCfg
	kickCfg.FailAction = domain.FailActionKick
	_ = st.Groups.Save(ctx, kickCfg)
	aiMu.Lock()
	aiMode = "reject"
	aiMu.Unlock()
	mockTG.resetCalls()
	dispatchJR(telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Ban Group"},
		From:       telego.User{ID: 6106, FirstName: "KickOnlyUser"},
		UserChatID: 61060,
	})
	svc.waitAuditIdle()
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 || len(mockTG.findCalls("banChatMember")) != 0 {
		t.Fatalf("FailActionKick in join_request must only decline, got decline=%d ban=%d",
			len(mockTG.findCalls("declineChatJoinRequest")), len(mockTG.findCalls("banChatMember")))
	}
	_ = st.Groups.Save(ctx, groupCfg) // restore FailActionBan

	// 6. Guard Bot mode: AI Reject, BorderlineReject, QUERY_ID_INVALID fallback -> decline + ban; Error -> decline only!
	svc.cfg.WebCaptcha.GuardBotMode = true
	aiMu.Lock()
	aiMode = "reject"
	aiMu.Unlock()
	mockTG.resetCalls()
	_ = svc.handleGuardBotJoinRequest(ctx, groupCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Ban Group"},
		From:       telego.User{ID: 6201, FirstName: "GuardSpam"},
		UserChatID: 62010,
		QueryID:    "jrq_ban_6201",
	})
	svc.waitAuditIdle()
	answers := mockTG.findCalls("answerChatJoinRequestQuery")
	if len(answers) != 1 || answers[0].body["result"] != "decline" || len(mockTG.findCalls("banChatMember")) != 1 {
		t.Fatalf("expected guard decline + ban on reject, got answers=%+v bans=%d", answers, len(mockTG.findCalls("banChatMember")))
	}

	aiMu.Lock()
	aiMode = "borderline"
	aiMu.Unlock()
	mockTG.resetCalls()
	_ = svc.handleGuardBotJoinRequest(ctx, groupCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Ban Group"},
		From:       telego.User{ID: 6202, FirstName: "GuardBorder"},
		UserChatID: 62020,
		QueryID:    "jrq_ban_6202",
	})
	svc.waitAuditIdle()
	answers = mockTG.findCalls("answerChatJoinRequestQuery")
	if len(answers) != 1 || answers[0].body["result"] != "decline" || len(mockTG.findCalls("banChatMember")) != 1 {
		t.Fatalf("expected guard decline + ban on BorderlineReject, got answers=%+v bans=%d", answers, len(mockTG.findCalls("banChatMember")))
	}

	// Guard QUERY_ID_INVALID fallback on reject still bans.
	aiMu.Lock()
	aiMode = "reject"
	aiMu.Unlock()
	mockTG.resetCalls()
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "answerChatJoinRequestQuery" {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: QUERY_ID_INVALID"}`, true
		}
		return 0, "", false
	})
	_ = svc.handleGuardBotJoinRequest(ctx, groupCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Ban Group"},
		From:       telego.User{ID: 6203, FirstName: "GuardExpiredReject"},
		UserChatID: 62030,
		QueryID:    "jrq_ban_6203",
	})
	svc.waitAuditIdle()
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 || len(mockTG.findCalls("banChatMember")) != 1 {
		t.Fatalf("expected fallback decline + ban on Guard QUERY_ID_INVALID, got decline=%d ban=%d",
			len(mockTG.findCalls("declineChatJoinRequest")), len(mockTG.findCalls("banChatMember")))
	}
	mockTG.setHandler(nil)

	// Guard ErrorPolicyFailClosed -> MUST ONLY decline, NEVER ban.
	aiMu.Lock()
	aiMode = "error"
	aiMu.Unlock()
	mockTG.resetCalls()
	_ = svc.handleGuardBotJoinRequest(ctx, groupCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "Ban Group"},
		From:       telego.User{ID: 6204, FirstName: "GuardErr"},
		UserChatID: 62040,
		QueryID:    "jrq_ban_6204",
	})
	svc.waitAuditIdle()
	answers = mockTG.findCalls("answerChatJoinRequestQuery")
	if len(answers) != 1 || answers[0].body["result"] != "decline" || len(mockTG.findCalls("banChatMember")) != 0 {
		t.Fatalf("expected guard fail_closed to ONLY decline, got answers=%+v bans=%d", answers, len(mockTG.findCalls("banChatMember")))
	}

	// 7. Channel with FailActionBan -> declines only, never bans.
	svc.cfg.WebCaptcha.GuardBotMode = false
	chID := int64(-1009982)
	chCfg := groupCfg
	chCfg.ChatID = chID
	chCfg.ChatType = telego.ChatTypeChannel
	chCfg.AuditLogChatID = 0
	_ = st.Groups.Save(ctx, chCfg)
	aiMu.Lock()
	aiMode = "reject"
	aiMu.Unlock()
	mockTG.resetCalls()
	dispatchJR(telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: chID, Type: telego.ChatTypeChannel, Title: "Channel"},
		From:       telego.User{ID: 6301, FirstName: "ChanSpam"},
		UserChatID: 63010,
	})
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 || len(mockTG.findCalls("banChatMember")) != 0 {
		t.Fatalf("channel join_request must not ban via group FailAction, got decline=%d ban=%d",
			len(mockTG.findCalls("declineChatJoinRequest")), len(mockTG.findCalls("banChatMember")))
	}

	// 8. Permission check warns when join_request + FailActionBan lacks can_restrict_members.
	svc.botID = 9001
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "getChatMember" {
			return http.StatusOK, `{"ok":true,"result":{"status":"administrator","user":{"id":9001,"is_bot":true,"first_name":"Bot"},"can_invite_users":true,"can_restrict_members":false,"can_delete_messages":true,"can_be_edited":false,"is_anonymous":false}}`, true
		}
		return 0, "", false
	})
	warnings := svc.checkBotPermissionsForConfig(ctx, groupCfg, i18n.LocaleZhHans)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "封禁/限制用户") {
		t.Fatalf("expected restrict permission warning for join_request + FailActionBan, got %v", warnings)
	}
	warningsKick := svc.checkBotPermissionsForConfig(ctx, kickCfg, i18n.LocaleZhHans)
	if len(warningsKick) != 0 {
		t.Fatalf("expected no permission warning for join_request + FailActionKick, got %v", warningsKick)
	}
	mockTG.setHandler(nil)
}
