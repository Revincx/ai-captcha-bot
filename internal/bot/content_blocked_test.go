package bot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

func dispatchJoinRequest(t *testing.T, svc *Service, req telego.ChatJoinRequest) {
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
		t.Fatalf("timeout waiting for chat_join_request")
	}
}

func TestContentBlocked_JoinRequestBypassesErrorPolicy(t *testing.T) {
	for _, policy := range []domain.ErrorPolicy{domain.ErrorPolicyFailOpen, domain.ErrorPolicyPending} {
		t.Run("error_policy_"+string(policy), func(t *testing.T) {
			aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Input blocked: PROHIBITED_CONTENT","status":"INVALID_ARGUMENT"}}`))
			}))
			defer aiSrv.Close()

			mockTG := newMockTelegramAPI(t)
			svc, st, gCfg := setupPostJoinService(t, mockTG, aiSrv, policy == domain.ErrorPolicyPending)
			gCfg.Mode = domain.ModeJoinRequest
			gCfg.ErrorPolicy = policy
			if err := st.Groups.Save(context.Background(), gCfg); err != nil {
				t.Fatalf("Save group: %v", err)
			}

			req := telego.ChatJoinRequest{
				Chat:       telego.Chat{ID: gCfg.ChatID, Type: telego.ChatTypeSupergroup, Title: "Test Group"},
				From:       telego.User{ID: 5001, FirstName: "Spammer"},
				UserChatID: 5001,
			}
			dispatchJoinRequest(t, svc, req)

			if len(mockTG.findCalls("declineChatJoinRequest")) != 1 {
				t.Fatalf("expected declineChatJoinRequest to be called once, calls=%v", mockTG.calls)
			}
			if len(mockTG.findCalls("sendMessage")) != 0 {
				t.Fatalf("expected NO DM on direct rejection, calls=%v", mockTG.calls)
			}
			if len(mockTG.findCalls("approveChatJoinRequest")) != 0 {
				t.Fatalf("expected approveChatJoinRequest NOT to be called, calls=%v", mockTG.calls)
			}
			if count, _ := st.Pending.CountActiveByGroup(context.Background(), gCfg.ChatID); count != 0 {
				t.Fatalf("expected 0 pending verifications, got %d", count)
			}
		})
	}
}

func TestContentBlocked_GuardBotJoinRequestDirectlyDeclines(t *testing.T) {
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Provider returned error","metadata":{"reasons":["csam"],"flagged_input":"bad text"}}}`))
	}))
	defer aiSrv.Close()

	mockTG := newMockTelegramAPI(t)
	svc, st, gCfg := setupPostJoinService(t, mockTG, aiSrv, true)
	svc.cfg.WebCaptcha.GuardBotMode = true
	gCfg.Mode = domain.ModeJoinRequest
	gCfg.ErrorPolicy = domain.ErrorPolicyPending
	if err := st.Groups.Save(context.Background(), gCfg); err != nil {
		t.Fatalf("Save group: %v", err)
	}

	req := telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: gCfg.ChatID, Type: telego.ChatTypeSupergroup, Title: "Test Group"},
		From:       telego.User{ID: 5002, FirstName: "Spammer"},
		UserChatID: 5002,
		QueryID:    "guard-q-5002",
	}
	dispatchJoinRequest(t, svc, req)

	if len(mockTG.findCalls("sendChatJoinRequestWebApp")) != 0 {
		t.Fatalf("expected direct content-blocked guard decline NOT to launch Mini App")
	}
	if len(mockTG.findCalls("sendMessage")) != 0 {
		t.Fatalf("expected direct guard decline NOT to send DM")
	}
	answers := mockTG.findCalls("answerChatJoinRequestQuery")
	if len(answers) != 1 || answers[0].body["result"] != "decline" {
		t.Fatalf("expected answerChatJoinRequestQuery(result=decline), got %v", answers)
	}
	if _, ok, err := st.Pending.GetActiveOrEvaluating(context.Background(), gCfg.ChatID, 5002); err != nil || ok {
		t.Fatalf("expected no active/evaluating pending row after direct reject, ok=%v err=%v", ok, err)
	}
	stats, err := st.Audit.StatsSince(context.Background(), gCfg.ChatID, time.Now().UTC().Add(-time.Hour))
	if err != nil {
		t.Fatalf("StatsSince: %v", err)
	}
	if stats.Rejected != 1 || stats.Errors != 0 {
		t.Fatalf("expected audit rejected=1 errors=0, got %+v", stats)
	}
}

func TestContentBlocked_PostJoinDirectlyKicks(t *testing.T) {
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Your request was rejected as a result of our safety system.","code":"content_policy_violation"}}`))
	}))
	defer aiSrv.Close()

	mockTG := newMockTelegramAPI(t)
	svc, st, gCfg := setupPostJoinService(t, mockTG, aiSrv, true)
	gCfg.Mode = domain.ModePostJoin
	gCfg.ErrorPolicy = domain.ErrorPolicyPending
	gCfg.FailAction = domain.FailActionKick
	if err := st.Groups.Save(context.Background(), gCfg); err != nil {
		t.Fatalf("Save group: %v", err)
	}

	upd := makePostJoinUpdate(gCfg.ChatID, telego.User{ID: 5003, FirstName: "Spammer"})
	if err := svc.processPostJoinMember(context.Background(), upd); err != nil {
		t.Fatalf("processPostJoinMember: %v", err)
	}

	if len(mockTG.findCalls("banChatMember")) != 1 {
		t.Fatalf("expected banChatMember (kick) to be called once, calls=%v", mockTG.calls)
	}
	if count, _ := st.Pending.CountActiveByGroup(context.Background(), gCfg.ChatID); count != 0 {
		t.Fatalf("expected 0 active pending verifications, got %d", count)
	}
}

func TestNonSafetyErrors_StillFollowErrorPolicy(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{
			name:   "openrouter_502_zod_usage",
			status: http.StatusBadGateway,
			body:   `[{"expected":"object","code":"invalid_type","path":["usage"],"message":"Invalid input: expected object, received undefined"}]`,
		},
		{
			name:   "non_safety_403_data_policy",
			status: http.StatusForbidden,
			body:   `{"error":{"code":403,"message":"No endpoints found matching your data policy"}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer aiSrv.Close()

			mockTG := newMockTelegramAPI(t)
			svc, st, gCfg := setupPostJoinService(t, mockTG, aiSrv, true)
			svc.cfg.WebCaptcha.GuardBotMode = true
			gCfg.Mode = domain.ModeJoinRequest
			gCfg.ErrorPolicy = domain.ErrorPolicyPending
			if err := st.Groups.Save(context.Background(), gCfg); err != nil {
				t.Fatalf("Save group: %v", err)
			}

			req := telego.ChatJoinRequest{
				Chat:       telego.Chat{ID: gCfg.ChatID, Type: telego.ChatTypeSupergroup, Title: "Test Group"},
				From:       telego.User{ID: 5004, FirstName: "NormalUser"},
				UserChatID: 5004,
				QueryID:    "guard-q-5004",
			}
			dispatchJoinRequest(t, svc, req)

			if len(mockTG.findCalls("sendChatJoinRequestWebApp")) != 1 {
				t.Fatalf("expected non-safety error to launch Mini App for web captcha")
			}
			if len(mockTG.findCalls("answerChatJoinRequestQuery")) != 0 {
				t.Fatalf("expected non-safety error to fall back to web captcha instead of declining")
			}
			pending, ok, err := st.Pending.GetActive(context.Background(), gCfg.ChatID, 5004)
			if err != nil || !ok {
				t.Fatalf("expected active pending row, ok=%v err=%v", ok, err)
			}
			if pending.Status != store.PendingStatusActive || pending.Reason != string(FallbackReasonAPIError) {
				t.Fatalf("expected status=active reason=api_error, got status=%s reason=%s", pending.Status, pending.Reason)
			}
		})
	}
}

func TestFormatEvaluationReport_ContentBlockedHidesProviderAndModel(t *testing.T) {
	res := &domain.EvaluationResult{
		Verdict:              domain.VerdictReject,
		CompositeRisk:        1.0,
		ContentBlocked:       true,
		ContentBlockedReason: "prohibited_content",
		Reasons:              []string{"input_blocked_by_safety_filter=prohibited_content"},
		ProviderName:         "secret-openrouter-alias",
		ProviderType:         "jev",
		Model:                "google/gemini-decision-2",
		LatencyMs:            123,
		EvaluatedAt:          time.Now().UTC(),
	}
	report := FormatEvaluationReportWithFallback(i18n.LocaleZhHans, domain.UserProfile{UserID: 42, FirstName: "Test"}, res, true)
	if !strings.Contains(report, i18n.T(i18n.LocaleZhHans, i18n.KeyVerdictReject)) {
		t.Fatalf("expected reject verdict badge in report:\n%s", report)
	}
	if !strings.Contains(report, "input_blocked_by_safety_filter=prohibited_content") {
		t.Fatalf("expected sanitized safety filter reason in report:\n%s", report)
	}
	for _, secret := range []string{"secret-openrouter-alias", "google/gemini-decision-2", "jev"} {
		if strings.Contains(report, secret) {
			t.Fatalf("report leaked %q:\n%s", secret, report)
		}
	}
}
