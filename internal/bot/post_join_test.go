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
	"sync/atomic"
	"testing"
	"time"

	"github.com/mymmrac/telego"
	th "github.com/mymmrac/telego/telegohandler"

	"github.com/revincx/ai-captcha-bot/internal/cache"
	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/evaluator"
	"github.com/revincx/ai-captcha-bot/internal/provider"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

func newMockAIDecisionsServer(t *testing.T, modeFn func() string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mode := modeFn()
		spamScore := 0.05
		overall := "safe"
		switch mode {
		case "borderline":
			spamScore = 0.55
			overall = "suspicious"
		case "reject":
			spamScore = 0.95
			overall = "high_risk"
		}
		resp := map[string]any{
			"model": "gemini-decision-2",
			"answers": map[string]any{
				"spam_score": map[string]any{
					"type":          "score",
					"score":         spamScore * 4,
					"confidence":    0.95,
					"probabilities": map[string]float64{"0": 1 - spamScore, "4": spamScore},
				},
				"crawling_bot_score": map[string]any{
					"type":          "score",
					"score":         0.1,
					"confidence":    0.95,
					"probabilities": map[string]float64{"0": 0.95, "4": 0.05},
				},
				"profile_authenticity_score": map[string]any{
					"type":          "score",
					"score":         3.6,
					"confidence":    0.9,
					"probabilities": map[string]float64{"4": 0.9, "0": 0.1},
				},
				"overall_risk": map[string]any{
					"type":          "choice",
					"choice":        overall,
					"confidence":    0.95,
					"probabilities": map[string]float64{overall: 0.95},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func makePostJoinUpdate(chatID int64, user telego.User) telego.ChatMemberUpdated {
	return telego.ChatMemberUpdated{
		Chat:          telego.Chat{ID: chatID, Type: telego.ChatTypeSupergroup, Title: "Test Group"},
		From:          user,
		Date:          time.Now().Unix(),
		OldChatMember: &telego.ChatMemberLeft{Status: telego.MemberStatusLeft, User: user},
		NewChatMember: &telego.ChatMemberMember{Status: telego.MemberStatusMember, User: user},
	}
}

func deletedMessageIDs(calls []tgCall) []int {
	var ids []int
	for _, c := range calls {
		if v, ok := c.body["message_id"].(float64); ok {
			ids = append(ids, int(v))
		}
	}
	return ids
}

func containsInt(slice []int, target int) bool {
	for _, v := range slice {
		if v == target {
			return true
		}
	}
	return false
}

func setupPostJoinService(t *testing.T, mockTG *mockTelegramAPI, aiSrv *httptest.Server, webCaptchaEnabled bool) (*Service, *store.SQLiteStore, domain.GroupConfig) {
	t.Helper()
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	aiEnabled := aiSrv != nil
	cfg := &config.Config{
		Telegram: config.TelegramConfig{
			Token:           "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghi",
			DownloadTimeout: 2 * time.Second,
			MaxAvatarBytes:  1024,
		},
		AI: config.AIConfig{
			Enabled:         &aiEnabled,
			DefaultProvider: "gemini",
			Timeout:         5 * time.Second,
		},
		WebCaptcha: config.WebCaptchaConfig{
			Enabled:          webCaptchaEnabled,
			PublicURL:        "https://cap.example.com",
			MiniAppShortName: "guard_app",
			ChallengeTTL:     5 * time.Minute,
			OnTimeout:        config.WebCaptchaOnTimeoutReject,
		},
	}

	var reg *provider.Registry
	var eval *evaluator.Evaluator
	if aiSrv != nil {
		cfg.AI.Providers = map[string]config.ProviderConfig{
			"gemini": {
				Type:    config.ProviderGemini,
				Model:   "gemini-decision-2",
				APIKey:  "k",
				BaseURL: aiSrv.URL,
			},
		}
		reg, err = provider.NewRegistry(ctx, cfg.AI, aiSrv.Client(), slog.Default())
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		eval = evaluator.New(reg, nil, false, 5*time.Second, slog.Default())
	}

	tgBot := mockTG.newBot(t)
	svc := NewService(tgBot, cfg, st, nil, reg, eval, nil, slog.Default())
	svc.botID = 999999
	svc.botUsername = "my_captcha_bot"
	svc.joinServiceMsgWait = 150 * time.Millisecond
	if webCaptchaEnabled {
		svc.SetFallbackHandler(NewWebCaptchaFallbackHandler(tgBot, st.Pending, cfg.WebCaptcha, svc.BotUsername, slog.Default()))
	}

	groupCfg := domain.DefaultGroupConfig(-1001, domain.GroupDefaults{
		Mode:                       domain.ModePostJoin,
		BotLanguage:                "zh-hans",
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
		FailAction:                 domain.FailActionKick,
	})
	if err := st.Groups.Save(ctx, groupCfg); err != nil {
		t.Fatalf("Groups.Save: %v", err)
	}
	return svc, st, groupCfg
}

func TestPostJoin_VerifyingReply_ApproveDeletesPromptOnly(t *testing.T) {
	ctx := context.Background()
	mockTG := newMockTelegramAPI(t)
	aiSrv := newMockAIDecisionsServer(t, func() string { return "approve" })
	svc, _, _ := setupPostJoinService(t, mockTG, aiSrv, true)

	user := telego.User{ID: 101, FirstName: "Alice", LanguageCode: "zh-hans"}
	svc.recordNewChatMembersMessage(telego.Message{
		MessageID:      501,
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		NewChatMembers: []telego.User{user},
	})

	if err := svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user)); err != nil {
		t.Fatalf("processPostJoinMember: %v", err)
	}

	sends := mockTG.findCalls("sendMessage")
	if len(sends) != 1 {
		t.Fatalf("expected 1 sendMessage (verifying prompt), got %d", len(sends))
	}
	text, _ := sends[0].body["text"].(string)
	if !strings.Contains(text, `<a href="tg://user?id=101">Alice</a>`) || !strings.Contains(text, "正在验证") {
		t.Fatalf("unexpected verifying prompt text: %q", text)
	}
	replyParams, _ := sends[0].body["reply_parameters"].(map[string]any)
	if replyParams == nil || int(replyParams["message_id"].(float64)) != 501 {
		t.Fatalf("expected verifying prompt to reply to service message 501, got %+v", replyParams)
	}

	// Approved user: prompt (777) deleted, join service message (501) preserved, permissions restored.
	delIDs := deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	if len(delIDs) != 1 || delIDs[0] != 777 {
		t.Fatalf("expected only verifying prompt 777 deleted on approve, got %v", delIDs)
	}
	if len(mockTG.findCalls("restrictChatMember")) != 2 {
		t.Fatalf("expected 2 restrictChatMember calls (pre-restrict + restore), got %d", len(mockTG.findCalls("restrictChatMember")))
	}
}

func TestPostJoin_VerifyingReply_BorderlineEditsInPlace_AndExpiryDeletesBoth(t *testing.T) {
	ctx := context.Background()
	mockTG := newMockTelegramAPI(t)
	aiSrv := newMockAIDecisionsServer(t, func() string { return "borderline" })
	svc, st, _ := setupPostJoinService(t, mockTG, aiSrv, true)

	user := telego.User{ID: 102, FirstName: "Bob", LanguageCode: "zh-hans"}

	// Simulate chat_member arriving slightly BEFORE new_chat_members service message.
	go func() {
		time.Sleep(20 * time.Millisecond)
		svc.recordNewChatMembersMessage(telego.Message{
			MessageID:      502,
			Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
			NewChatMembers: []telego.User{user},
		})
	}()

	if err := svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user)); err != nil {
		t.Fatalf("processPostJoinMember: %v", err)
	}

	// Only 1 sendMessage (the initial verifying reply); Web Captcha edited it in-place.
	sends := mockTG.findCalls("sendMessage")
	if len(sends) != 1 {
		t.Fatalf("expected exactly 1 sendMessage, got %d", len(sends))
	}
	replyParams, _ := sends[0].body["reply_parameters"].(map[string]any)
	if replyParams == nil || int(replyParams["message_id"].(float64)) != 502 {
		t.Fatalf("expected verifying prompt to reply to delayed service message 502, got %+v", replyParams)
	}

	edits := mockTG.findCalls("editMessageText")
	if len(edits) != 1 {
		t.Fatalf("expected 1 editMessageText to transition into Web Captcha prompt, got %d", len(edits))
	}
	if int(edits[0].body["message_id"].(float64)) != 777 {
		t.Fatalf("expected editMessageText on message 777, got %+v", edits[0].body["message_id"])
	}
	editText, _ := edits[0].body["text"].(string)
	if !strings.Contains(editText, `<a href="tg://user?id=102">Bob</a>`) || !strings.Contains(editText, "人机验证") {
		t.Fatalf("unexpected edited Web Captcha prompt: %q", editText)
	}
	rawKB, _ := json.Marshal(edits[0].body["reply_markup"])
	if !strings.Contains(string(rawKB), "https://t.me/my_captcha_bot/guard_app?startapp=") {
		t.Fatalf("expected startapp button on edited message, got %s", rawKB)
	}

	pending, ok, err := st.Pending.GetActive(ctx, -1001, 102)
	if err != nil || !ok {
		t.Fatalf("expected active pending verification, got ok=%v err=%v", ok, err)
	}
	if pending.MessageID != 777 || pending.ServiceMessageID != 502 {
		t.Fatalf("expected MessageID=777 ServiceMessageID=502, got %+v", pending)
	}

	// Timeout expiration (on_timeout=reject) kicks user and deletes BOTH prompt (777) and service message (502).
	if err := svc.ExpirePending(ctx, *pending); err != nil {
		t.Fatalf("ExpirePending: %v", err)
	}
	delIDs := deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	if !containsInt(delIDs, 777) || !containsInt(delIDs, 502) {
		t.Fatalf("expected both prompt 777 and service message 502 deleted on expiry, got %v", delIDs)
	}

	// Bot's own kick service message (left_chat_member) is also cleaned up.
	svc.cleanupRejectedLeftChatMemberMessage(ctx, telego.Message{
		MessageID:      509,
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		From:           &telego.User{ID: svc.botID, IsBot: true},
		LeftChatMember: &user,
	})
	delIDs = deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	if !containsInt(delIDs, 509) {
		t.Fatalf("expected bot removal service message 509 deleted, got %v", delIDs)
	}
}

func TestPostJoin_VerifyingReply_RejectDeletesBothMessagesAndLeavesNoTrace(t *testing.T) {
	ctx := context.Background()
	mockTG := newMockTelegramAPI(t)
	aiSrv := newMockAIDecisionsServer(t, func() string { return "reject" })
	svc, _, _ := setupPostJoinService(t, mockTG, aiSrv, true)

	user := telego.User{ID: 103, FirstName: "Spammer", LanguageCode: "en"}
	svc.recordNewChatMembersMessage(telego.Message{
		MessageID:      504,
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		NewChatMembers: []telego.User{user},
	})

	if err := svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user)); err != nil {
		t.Fatalf("processPostJoinMember: %v", err)
	}

	if len(mockTG.findCalls("banChatMember")) != 1 || len(mockTG.findCalls("unbanChatMember")) != 1 {
		t.Fatalf("expected kick (ban + unban) on reject")
	}
	delIDs := deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	if !containsInt(delIDs, 777) || !containsInt(delIDs, 504) {
		t.Fatalf("expected both prompt 777 and join service message 504 deleted on reject, got %v", delIDs)
	}

	// Bot-initiated left_chat_member is deleted; self-leave by another user is ignored.
	svc.cleanupRejectedLeftChatMemberMessage(ctx, telego.Message{
		MessageID:      510,
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		From:           &telego.User{ID: svc.botID, IsBot: true},
		LeftChatMember: &user,
	})
	otherUser := telego.User{ID: 888, FirstName: "Other"}
	svc.cleanupRejectedLeftChatMemberMessage(ctx, telego.Message{
		MessageID:      511,
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		From:           &otherUser,
		LeftChatMember: &otherUser,
	})
	delIDs = deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	if !containsInt(delIDs, 510) || containsInt(delIDs, 511) {
		t.Fatalf("expected 510 deleted and 511 untouched, got %v", delIDs)
	}
}

func TestPostJoin_WebCaptchaApproveKeepsServiceMessage_AndKeepPendingTimeoutDeletesServiceMessage(t *testing.T) {
	ctx := context.Background()
	mockTG := newMockTelegramAPI(t)
	aiSrv := newMockAIDecisionsServer(t, func() string { return "borderline" })
	svc, st, _ := setupPostJoinService(t, mockTG, aiSrv, true)

	// Case A: User passes Web Captcha -> prompt deleted, join service message kept.
	userA := telego.User{ID: 104, FirstName: "Carol"}
	svc.recordNewChatMembersMessage(telego.Message{
		MessageID:      520,
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		NewChatMembers: []telego.User{userA},
	})
	if err := svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, userA)); err != nil {
		t.Fatalf("processPostJoinMember: %v", err)
	}
	pA, ok, err := st.Pending.GetActive(ctx, -1001, 104)
	if err != nil || !ok {
		t.Fatalf("expected active pending for userA")
	}
	if err := svc.ResolvePending(ctx, -1001, 104, true, pA.ExternalRef); err != nil {
		t.Fatalf("ResolvePending approve: %v", err)
	}
	delIDs := deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	if !containsInt(delIDs, 777) || containsInt(delIDs, 520) {
		t.Fatalf("expected only prompt 777 deleted on Web Captcha approve (keep 520), got %v", delIDs)
	}

	// Case B: ExpirePending with on_timeout=keep_pending (member still restricted) -> BOTH prompt and join service message deleted.
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "getChatMember" {
			return http.StatusOK, `{"ok":true,"result":{"status":"restricted","is_member":true,"can_send_messages":false,"user":{"id":105,"first_name":"Muted"}}}`, true
		}
		return 0, "", false
	})
	svc.cfg.WebCaptcha.OnTimeout = config.WebCaptchaOnTimeoutKeepPending
	pB := store.PendingVerification{
		ID:               "-1001:105:post_join",
		ChatID:           -1001,
		UserID:           105,
		Mode:             domain.ModePostJoin,
		Reason:           "borderline",
		Status:           store.PendingStatusActive,
		ExternalRef:      "wc:kp105",
		MessageID:        778,
		ServiceMessageID: 521,
		ExpiresAt:        time.Now().UTC().Add(-time.Minute),
	}
	_ = st.Pending.Upsert(ctx, pB)
	if err := svc.ExpirePending(ctx, pB); err != nil {
		t.Fatalf("ExpirePending keep_pending: %v", err)
	}
	delIDs = deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	if !containsInt(delIDs, 778) || !containsInt(delIDs, 521) {
		t.Fatalf("expected BOTH prompt 778 and service message 521 deleted on keep_pending timeout, got %v", delIDs)
	}
}

func TestPostJoin_WebCaptchaEditFailureFallsBackToSendReply(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	var mu sync.Mutex
	var calls []tgCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		method := parts[len(parts)-1]

		mu.Lock()
		calls = append(calls, tgCall{method: method, body: payload})
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch method {
		case "editMessageText":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: message to edit not found"}`))
		case "sendMessage":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":888,"date":1700000000,"chat":{"id":-1001,"type":"supergroup"},"text":"fallback"}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	defer srv.Close()

	tgBot, err := telego.NewBot("123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghi", telego.WithAPIServer(srv.URL))
	if err != nil {
		t.Fatalf("NewBot: %v", err)
	}

	h := NewWebCaptchaFallbackHandler(tgBot, st.Pending, config.WebCaptchaConfig{
		Enabled:          true,
		PublicURL:        "https://cap.example.com",
		MiniAppShortName: "guard_app",
		ChallengeTTL:     5 * time.Minute,
	}, func() string { return "my_captcha_bot" }, slog.Default())

	out, err := h.Handle(ctx, FallbackRequest{
		PendingID:        "-1001:201:post_join",
		ChatID:           -1001,
		UserID:           201,
		Mode:             domain.ModePostJoin,
		Reason:           FallbackReasonBorderline,
		GroupConfig:      domain.GroupConfig{ChatID: -1001, BotLanguage: "zh-hans"},
		Profile:          domain.UserProfile{UserID: 201, FirstName: "Dave"},
		PromptMessageID:  777,
		ServiceMessageID: 550,
	})
	if err != nil || !out.Handled || out.MessageID != 888 {
		t.Fatalf("expected fallback sendMessage with ID 888, got out=%+v err=%v", out, err)
	}

	mu.Lock()
	defer mu.Unlock()
	var sendCalls []tgCall
	for _, c := range calls {
		if c.method == "sendMessage" {
			sendCalls = append(sendCalls, c)
		}
	}
	if len(sendCalls) != 1 {
		t.Fatalf("expected 1 fallback sendMessage, got %d", len(sendCalls))
	}
	replyParams, _ := sendCalls[0].body["reply_parameters"].(map[string]any)
	if replyParams == nil || int(replyParams["message_id"].(float64)) != 550 {
		t.Fatalf("expected fallback sendMessage to reply to service message 550, got %+v", replyParams)
	}
}

func TestPostJoin_DirectCaptchaAndKeepPendingFallback(t *testing.T) {
	ctx := context.Background()

	// 1. Direct captcha (AI disabled): sends Web Captcha replying to service message directly (no verifying prompt).
	mockTG1 := newMockTelegramAPI(t)
	svcDirect, st1, _ := setupPostJoinService(t, mockTG1, nil, true)
	user1 := telego.User{ID: 301, FirstName: "Eve"}
	svcDirect.recordNewChatMembersMessage(telego.Message{
		MessageID:      601,
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		NewChatMembers: []telego.User{user1},
	})
	if err := svcDirect.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user1)); err != nil {
		t.Fatalf("direct captcha processPostJoinMember: %v", err)
	}
	sends1 := mockTG1.findCalls("sendMessage")
	if len(sends1) != 1 {
		t.Fatalf("expected 1 direct Web Captcha sendMessage, got %d", len(sends1))
	}
	rp1, _ := sends1[0].body["reply_parameters"].(map[string]any)
	if rp1 == nil || int(rp1["message_id"].(float64)) != 601 {
		t.Fatalf("expected direct Web Captcha message to reply to 601, got %+v", rp1)
	}
	p1, ok, _ := st1.Pending.GetActive(ctx, -1001, 301)
	if !ok || p1.ServiceMessageID != 601 || p1.MessageID != 777 {
		t.Fatalf("expected pending with ServiceMessageID=601 MessageID=777, got ok=%v p=%+v", ok, p1)
	}

	// 2. Web Captcha disabled + AI borderline -> verifying message edited to pending notice.
	mockTG2 := newMockTelegramAPI(t)
	aiSrv := newMockAIDecisionsServer(t, func() string { return "borderline" })
	svcKeep, st2, _ := setupPostJoinService(t, mockTG2, aiSrv, false)
	user2 := telego.User{ID: 302, FirstName: "Frank"}
	svcKeep.recordNewChatMembersMessage(telego.Message{
		MessageID:      602,
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		NewChatMembers: []telego.User{user2},
	})
	if err := svcKeep.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user2)); err != nil {
		t.Fatalf("keep_pending processPostJoinMember: %v", err)
	}
	edits2 := mockTG2.findCalls("editMessageText")
	if len(edits2) != 1 {
		t.Fatalf("expected verifying message edited to pending notice, got %d edits", len(edits2))
	}
	editText2, _ := edits2[0].body["text"].(string)
	if !strings.Contains(editText2, `<a href="tg://user?id=302">Frank</a>`) || !strings.Contains(editText2, "管理员") {
		t.Fatalf("unexpected pending notice text: %q", editText2)
	}
	p2, ok, _ := st2.Pending.GetActive(ctx, -1001, 302)
	if !ok || p2.MessageID != 777 || p2.ServiceMessageID != 602 {
		t.Fatalf("expected pending record keeping MessageID=777 ServiceMessageID=602, got ok=%v p=%+v", ok, p2)
	}
}

func extractInlineKeyboardRows(t *testing.T, body map[string]any) [][]map[string]any {
	t.Helper()
	rawMarkup, ok := body["reply_markup"]
	if !ok || rawMarkup == nil {
		t.Fatalf("expected reply_markup in Telegram request body, got %+v", body)
	}
	b, err := json.Marshal(rawMarkup)
	if err != nil {
		t.Fatalf("marshal reply_markup: %v", err)
	}
	var parsed struct {
		InlineKeyboard [][]map[string]any `json:"inline_keyboard"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatalf("unmarshal reply_markup: %v", err)
	}
	return parsed.InlineKeyboard
}

func TestPostJoinAdminCallback_EncodeDecodeAndLengthLimit(t *testing.T) {
	chatID := int64(-1009999999999999)
	userID := int64(9223372036854775807)
	for _, approve := range []bool{true, false} {
		cb := encodePostJoinAdminCB(approve, chatID, userID)
		if len(cb) > 64 {
			t.Fatalf("post_join admin callback exceeds 64 bytes (%d): %q", len(cb), cb)
		}
		gotApprove, gotChat, gotUser, ok := parsePostJoinAdminCB(cb)
		if !ok || gotApprove != approve || gotChat != chatID || gotUser != userID {
			t.Fatalf("roundtrip mismatch for %q: got (%v, %d, %d, %v)", cb, gotApprove, gotChat, gotUser, ok)
		}
	}
	for _, bad := range []string{"pj:x:-1001:42", "m:-1001:a:42", "pj:a:abc:42", "pj:a:-1001:0", "pj:a:-1001:-5"} {
		if _, _, _, ok := parsePostJoinAdminCB(bad); ok {
			t.Fatalf("expected invalid callback %q to fail parsing", bad)
		}
	}
}

func TestPostJoin_PromptKeyboards_WithAndWithoutWebCaptcha(t *testing.T) {
	ctx := context.Background()

	// 1. With Web Captcha: verifying prompt has NO buttons; edited Web Captcha prompt has ONLY 1 row [Verify URL] (no admin buttons).
	mockTG1 := newMockTelegramAPI(t)
	aiSrv := newMockAIDecisionsServer(t, func() string { return "borderline" })
	svcCap, _, _ := setupPostJoinService(t, mockTG1, aiSrv, true)
	user1 := telego.User{ID: 401, FirstName: "Alice", LanguageCode: "zh-hans"}
	if err := svcCap.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user1)); err != nil {
		t.Fatalf("processPostJoinMember (with captcha): %v", err)
	}

	sends1 := mockTG1.findCalls("sendMessage")
	if len(sends1) != 1 {
		t.Fatalf("expected 1 verifying sendMessage, got %d", len(sends1))
	}
	if sends1[0].body["reply_markup"] != nil {
		t.Fatalf("expected verifying prompt to have no reply_markup, got %+v", sends1[0].body["reply_markup"])
	}

	edits1 := mockTG1.findCalls("editMessageText")
	if len(edits1) != 1 {
		t.Fatalf("expected 1 editMessageText for Web Captcha, got %d", len(edits1))
	}
	capRows := extractInlineKeyboardRows(t, edits1[0].body)
	if len(capRows) != 1 {
		t.Fatalf("expected ONLY 1 row (verify button, no admin buttons) in Web Captcha post_join keyboard, got %d: %+v", len(capRows), capRows)
	}
	if len(capRows[0]) != 1 || !strings.Contains(capRows[0][0]["url"].(string), "https://t.me/my_captcha_bot/guard_app?startapp=") {
		t.Fatalf("expected row 0 to be user startapp verify button, got %+v", capRows[0])
	}

	// 2. Direct Web Captcha (AI disabled): single sendMessage with ONLY 1 row [Verify URL] (no admin buttons).
	mockTGDirect := newMockTelegramAPI(t)
	svcDirect, _, _ := setupPostJoinService(t, mockTGDirect, nil, true)
	userDirect := telego.User{ID: 402, FirstName: "Bob", LanguageCode: "en"}
	if err := svcDirect.processPostJoinMember(ctx, makePostJoinUpdate(-1001, userDirect)); err != nil {
		t.Fatalf("processPostJoinMember (direct captcha): %v", err)
	}
	sendsDirect := mockTGDirect.findCalls("sendMessage")
	if len(sendsDirect) != 1 {
		t.Fatalf("expected 1 direct Web Captcha sendMessage, got %d", len(sendsDirect))
	}
	directRows := extractInlineKeyboardRows(t, sendsDirect[0].body)
	if len(directRows) != 1 || len(directRows[0]) != 1 || !strings.Contains(directRows[0][0]["url"].(string), "https://t.me/my_captcha_bot/guard_app?startapp=") {
		t.Fatalf("unexpected direct captcha keyboard rows (expected only verify button): %+v", directRows)
	}

	// 3. Without Web Captcha: edited pending notice has 1 row [Approve, Reject] side-by-side.
	mockTGNoCap := newMockTelegramAPI(t)
	svcNoCap, _, _ := setupPostJoinService(t, mockTGNoCap, aiSrv, false)
	userNoCap := telego.User{ID: 403, FirstName: "Carol", LanguageCode: "zh-hans"}
	if err := svcNoCap.processPostJoinMember(ctx, makePostJoinUpdate(-1001, userNoCap)); err != nil {
		t.Fatalf("processPostJoinMember (no captcha): %v", err)
	}
	editsNoCap := mockTGNoCap.findCalls("editMessageText")
	if len(editsNoCap) != 1 {
		t.Fatalf("expected 1 editMessageText for keep_pending notice, got %d", len(editsNoCap))
	}
	noCapRows := extractInlineKeyboardRows(t, editsNoCap[0].body)
	if len(noCapRows) != 1 || len(noCapRows[0]) != 2 ||
		noCapRows[0][0]["callback_data"] != encodePostJoinAdminCB(true, -1001, 403) ||
		noCapRows[0][1]["callback_data"] != encodePostJoinAdminCB(false, -1001, 403) {
		t.Fatalf("expected keep_pending notice to have 1 row of [approve, reject], got %+v", noCapRows)
	}
}

func TestPostJoinAdminCallback_PermissionsApproveRejectAndInFlightRace(t *testing.T) {
	ctx := context.Background()
	mockTG := newMockTelegramAPI(t)
	adminID := int64(42)
	nonAdminID := int64(99)

	var memberMu sync.Mutex
	memberStatus := map[int64]string{
		adminID:    `{"ok":true,"result":{"status":"administrator","user":{"id":42,"first_name":"Admin"}}}`,
		nonAdminID: `{"ok":true,"result":{"status":"member","user":{"id":99,"first_name":"Member"}}}`,
	}
	mockTG.setHandler(func(method string, body map[string]any) (int, string, bool) {
		if method == "getChatMember" {
			uid := int64(0)
			if v, ok := body["user_id"].(float64); ok {
				uid = int64(v)
			}
			memberMu.Lock()
			resp, ok := memberStatus[uid]
			memberMu.Unlock()
			if ok {
				return http.StatusOK, resp, true
			}
			return http.StatusOK, `{"ok":true,"result":{"status":"restricted","is_member":true,"can_send_messages":false,"user":{"id":500,"first_name":"Restricted"}}}`, true
		}
		return 0, "", false
	})

	aiGate := make(chan struct{})
	var aiModeMu sync.Mutex
	aiMode := "borderline"
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		aiModeMu.Lock()
		mode := aiMode
		aiModeMu.Unlock()
		if mode == "slow_reject" {
			<-aiGate
			mode = "reject"
		}
		spam := 0.55
		overall := "suspicious"
		if mode == "reject" {
			spam = 0.95
			overall = "high_risk"
		}
		resp := map[string]any{
			"model": "gemini-decision-2",
			"answers": map[string]any{
				"spam_score":                 map[string]any{"type": "score", "score": spam * 4, "confidence": 0.95, "probabilities": map[string]float64{"0": 1 - spam, "4": spam}},
				"crawling_bot_score":         map[string]any{"type": "score", "score": 0.1, "confidence": 0.95, "probabilities": map[string]float64{"0": 0.95, "4": 0.05}},
				"profile_authenticity_score": map[string]any{"type": "score", "score": 3.5, "confidence": 0.9, "probabilities": map[string]float64{"4": 0.9, "0": 0.1}},
				"overall_risk":               map[string]any{"type": "choice", "choice": overall, "confidence": 0.95, "probabilities": map[string]float64{overall: 0.95}},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer aiSrv.Close()

	svc, st, _ := setupPostJoinService(t, mockTG, aiSrv, true)

	dispatchCB := func(fromID int64, msgChatID int64, msgID int, data string) {
		t.Helper()
		done := make(chan struct{})
		cb := telego.CallbackQuery{
			ID:   "cb_pj",
			From: telego.User{ID: fromID, FirstName: "Actor", LanguageCode: "zh-hans"},
			Data: data,
			Message: &telego.Message{
				MessageID: msgID,
				Chat:      telego.Chat{ID: msgChatID, Type: telego.ChatTypeSupergroup},
			},
		}
		ch := make(chan telego.Update, 1)
		ch <- telego.Update{UpdateID: 1, CallbackQuery: &cb}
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
			t.Fatalf("timeout waiting for callback %q", data)
		}
	}

	// Seed active pending user 501 (with Web Captcha).
	_ = st.Pending.Upsert(ctx, store.PendingVerification{
		ID:               makePendingID(-1001, 501, domain.ModePostJoin),
		ChatID:           -1001,
		UserID:           501,
		Mode:             domain.ModePostJoin,
		Reason:           "borderline",
		Status:           store.PendingStatusActive,
		ExternalRef:      "wc:pj501",
		MessageID:        701,
		ServiceMessageID: 601,
		ExpiresAt:        time.Now().UTC().Add(5 * time.Minute),
	})

	// 1. Non-admin (and target user) cannot approve or reject.
	mockTG.resetCalls()
	dispatchCB(nonAdminID, -1001, 701, encodePostJoinAdminCB(true, -1001, 501))
	if len(mockTG.findCalls("restrictChatMember")) != 0 || len(mockTG.findCalls("deleteMessage")) != 0 {
		t.Fatal("non-admin must not approve or delete prompt")
	}
	ans := mockTG.findCalls("answerCallbackQuery")
	if len(ans) != 1 || ans[0].body["show_alert"] != true {
		t.Fatalf("expected show_alert rejection for non-admin, got %+v", ans)
	}
	if _, ok, _ := st.Pending.GetActive(ctx, -1001, 501); !ok {
		t.Fatal("pending must remain active after non-admin click")
	}

	// 2. Cross-chat callback spoofing rejected.
	mockTG.resetCalls()
	dispatchCB(adminID, -1002, 701, encodePostJoinAdminCB(true, -1001, 501))
	if len(mockTG.findCalls("restrictChatMember")) != 0 {
		t.Fatal("cross-chat callback must be rejected")
	}

	// 3. Admin approves pending user 501 -> unrestrict, delete prompt only (keep service msg 601), status=approved.
	mockTG.resetCalls()
	dispatchCB(adminID, -1001, 701, encodePostJoinAdminCB(true, -1001, 501))
	if len(mockTG.findCalls("restrictChatMember")) != 1 {
		t.Fatalf("expected 1 restrictChatMember (restore permissions), got %d", len(mockTG.findCalls("restrictChatMember")))
	}
	delIDs := deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	if !containsInt(delIDs, 701) || containsInt(delIDs, 601) {
		t.Fatalf("expected only prompt 701 deleted on admin approve (keep 601), got %v", delIDs)
	}
	if p, ok, _ := st.Pending.GetByExternalRef(ctx, "wc:pj501"); !ok || p.Status != store.PendingStatusApproved {
		t.Fatalf("expected status=approved, got ok=%v p=%+v", ok, p)
	}

	// 4. Admin rejects pending user 502 (without Web Captcha) -> kick (ban+unban), delete BOTH prompt 702 and service msg 602, status=rejected.
	_ = st.Pending.Upsert(ctx, store.PendingVerification{
		ID:               makePendingID(-1001, 502, domain.ModePostJoin),
		ChatID:           -1001,
		UserID:           502,
		Mode:             domain.ModePostJoin,
		Reason:           "borderline",
		Status:           store.PendingStatusActive,
		MessageID:        702,
		ServiceMessageID: 602,
	})
	mockTG.resetCalls()
	dispatchCB(adminID, -1001, 702, encodePostJoinAdminCB(false, -1001, 502))
	if len(mockTG.findCalls("banChatMember")) != 1 || len(mockTG.findCalls("unbanChatMember")) != 1 {
		t.Fatalf("expected kick (ban + unban) on admin reject")
	}
	delIDs = deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	if !containsInt(delIDs, 702) || !containsInt(delIDs, 602) {
		t.Fatalf("expected both prompt 702 and service msg 602 deleted on admin reject, got %v", delIDs)
	}
	if _, ok, _ := st.Pending.GetActive(ctx, -1001, 502); ok {
		t.Fatal("expected pending 502 no longer active after admin reject")
	}

	// 5. Admin clicks approve during in-flight AI evaluation -> user approved immediately, delayed AI reject is ignored!
	aiModeMu.Lock()
	aiMode = "slow_reject"
	aiModeMu.Unlock()
	mockTG.resetCalls()
	user503 := telego.User{ID: 503, FirstName: "FastAdminTarget", LanguageCode: "zh-hans"}
	evalDone := make(chan error, 1)
	go func() {
		evalDone <- svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user503))
	}()
	// Wait until verifying prompt is sent.
	deadline := time.Now().Add(3 * time.Second)
	for len(mockTG.findCalls("sendMessage")) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(mockTG.findCalls("sendMessage")) == 0 {
		t.Fatal("timed out waiting for verifying prompt")
	}
	// Admin clicks approve before AI responds.
	dispatchCB(adminID, -1001, 777, encodePostJoinAdminCB(true, -1001, 503))
	// Release slow AI reject verdict.
	close(aiGate)
	if err := <-evalDone; err != nil {
		t.Fatalf("processPostJoinMember: %v", err)
	}
	if len(mockTG.findCalls("banChatMember")) != 0 {
		t.Fatal("delayed AI reject must NOT kick a member already approved by admin")
	}
	if len(mockTG.findCalls("restrictChatMember")) != 2 {
		t.Fatalf("expected 2 restrictChatMember calls (pre-restrict + admin restore), got %d", len(mockTG.findCalls("restrictChatMember")))
	}
}

func setupPostJoinRateLimitService(
	t *testing.T,
	mockTG *mockTelegramAPI,
	keyMode string,
	rlCfg config.RateLimitConfig,
	webCapEnabled bool,
	aiModeFn func() string,
	aiCalls *atomic.Int32,
) (*Service, *store.SQLiteStore, domain.GroupConfig) {
	t.Helper()
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if aiCalls != nil {
			aiCalls.Add(1)
		}
		mode := "approve"
		if aiModeFn != nil {
			mode = aiModeFn()
		}
		spam := 0.05
		overall := "safe"
		switch mode {
		case "borderline":
			spam = 0.55
			overall = "suspicious"
		case "reject":
			spam = 0.95
			overall = "high_risk"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "gemini-decision-2",
			"answers": map[string]any{
				"spam_score":   map[string]any{"type": "score", "score": spam * 4, "confidence": 0.95},
				"overall_risk": map[string]any{"type": "choice", "choice": overall, "confidence": 0.95},
			},
		})
	}))
	t.Cleanup(aiSrv.Close)

	aiEnabled := true
	cfg := &config.Config{
		Telegram: config.TelegramConfig{
			Token:           "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghi",
			DownloadTimeout: 2 * time.Second,
			MaxAvatarBytes:  1024,
		},
		AI: config.AIConfig{
			Enabled:         &aiEnabled,
			DefaultProvider: "gemini",
			Timeout:         5 * time.Second,
			Providers: map[string]config.ProviderConfig{
				"gemini": {Type: config.ProviderGemini, Model: "gemini-decision-2", APIKey: "k", BaseURL: aiSrv.URL},
			},
		},
		Cache: config.CacheConfig{
			DefaultTTL:       time.Hour,
			MemoryMaxEntries: 100,
			KeyMode:          keyMode,
		},
		RateLimit: rlCfg,
		WebCaptcha: config.WebCaptchaConfig{
			Enabled:          webCapEnabled,
			PublicURL:        "https://cap.example.com",
			MiniAppShortName: "guard_app",
			ChallengeTTL:     5 * time.Minute,
			OnTimeout:        config.WebCaptchaOnTimeoutReject,
		},
	}

	dc := cache.NewDecisionCache(st.Cache, keyMode, 100, slog.Default())
	reg, err := provider.NewRegistry(ctx, cfg.AI, aiSrv.Client(), slog.Default())
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	ev := evaluator.New(reg, dc, false, 5*time.Second, slog.Default())
	tgBot := mockTG.newBot(t)
	svc := NewService(tgBot, cfg, st, dc, reg, ev, nil, slog.Default())
	svc.botID = 999999
	svc.botUsername = "my_captcha_bot"
	svc.joinServiceMsgWait = 80 * time.Millisecond
	if webCapEnabled {
		svc.SetFallbackHandler(NewWebCaptchaFallbackHandler(tgBot, st.Pending, cfg.WebCaptcha, svc.BotUsername, slog.Default()))
	}

	gCfg := domain.DefaultGroupConfig(-1001, domain.GroupDefaults{
		Mode:                     domain.ModePostJoin,
		EnableSpam:               true,
		EnableAvatarImage:        true,
		WeightSpam:               1.0,
		SpamRejectThreshold:      0.75,
		CompositeRejectThreshold: 0.70,
		BorderlineThreshold:      0.45,
		FailAction:               domain.FailActionKick,
		BorderlineAction:         domain.BorderlinePending,
		ErrorPolicy:              domain.ErrorPolicyPending,
		CacheEnabled:             true,
		CacheTTLSec:              3600,
	})
	gCfg.ChatType = domain.ChatTypeSupergroup
	if err := st.Groups.Save(ctx, gCfg); err != nil {
		t.Fatalf("save group config: %v", err)
	}
	return svc, st, gCfg
}

func TestPostJoin_CacheApproveCooldownTempBanAndDedup(t *testing.T) {
	ctx := context.Background()
	mockTG := newMockTelegramAPI(t)
	var aiCalls atomic.Int32
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	svc, st, _ := setupPostJoinRateLimitService(
		t, mockTG, config.CacheKeyUserGroup,
		testRateLimitCfg(true, 10*time.Minute, 20*time.Second, 5*time.Minute, time.Hour, 3, 2),
		false, func() string { return "approve" }, &aiCalls,
	)
	svc.rateLimiter.nowFn = func() time.Time { return now }

	user := telego.User{ID: 8001, FirstName: "RejoinUser"}
	// 1. First join: evaluates normally and approves.
	if err := svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user)); err != nil {
		t.Fatalf("join 1: %v", err)
	}
	if aiCalls.Load() != 1 {
		t.Fatalf("expected 1 AI call on first join, got %d", aiCalls.Load())
	}

	// 2. Rapid rejoin within cooldown (5s): fast-kicks, deletes join service message, no verifying prompt, no AI.
	mockTG.resetCalls()
	now = now.Add(5 * time.Second)
	svc.joinMsgTracker.RecordJoin(-1001, user.ID, 600)
	if err := svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user)); err != nil {
		t.Fatalf("join 2: %v", err)
	}
	if len(mockTG.findCalls("banChatMember")) != 1 || len(mockTG.findCalls("unbanChatMember")) != 1 {
		t.Fatalf("expected fast kick (ban+unban) during cooldown, got ban=%d unban=%d",
			len(mockTG.findCalls("banChatMember")), len(mockTG.findCalls("unbanChatMember")))
	}
	if len(mockTG.findCalls("sendMessage")) != 0 || len(mockTG.findCalls("getUserProfilePhotos")) != 0 || aiCalls.Load() != 1 {
		t.Fatalf("cooldown fast-kick must not prompt/fetch/eval: send=%d photos=%d ai=%d",
			len(mockTG.findCalls("sendMessage")), len(mockTG.findCalls("getUserProfilePhotos")), aiCalls.Load())
	}
	if !containsInt(deletedMessageIDs(mockTG.findCalls("deleteMessage")), 600) {
		t.Fatal("expected join service message 600 deleted on cooldown fast-kick")
	}

	// 3. Rejoin after cooldown (30s): user_group cache hit approve skips restrict/send/profile completely!
	mockTG.resetCalls()
	now = now.Add(30 * time.Second)
	if err := svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user)); err != nil {
		t.Fatalf("join 3: %v", err)
	}
	if len(mockTG.findCalls("restrictChatMember")) != 0 || len(mockTG.findCalls("sendMessage")) != 0 ||
		len(mockTG.findCalls("getUserProfilePhotos")) != 0 || aiCalls.Load() != 1 {
		t.Fatalf("cached approve must be silent (0 restrict/send/photos/AI), got restrict=%d send=%d photos=%d ai=%d",
			len(mockTG.findCalls("restrictChatMember")), len(mockTG.findCalls("sendMessage")),
			len(mockTG.findCalls("getUserProfilePhotos")), aiCalls.Load())
	}

	// 4. Fourth join exceeds max_attempts (3): temp ban with until_date + delete service msg + 1 rate_limited audit row.
	mockTG.resetCalls()
	now = now.Add(30 * time.Second)
	svc.joinMsgTracker.RecordJoin(-1001, user.ID, 601)
	if err := svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user)); err != nil {
		t.Fatalf("join 4: %v", err)
	}
	bans := mockTG.findCalls("banChatMember")
	if len(bans) != 1 || len(mockTG.findCalls("unbanChatMember")) != 0 {
		t.Fatalf("expected temp-ban without unban, got ban=%d unban=%d", len(bans), len(mockTG.findCalls("unbanChatMember")))
	}
	if _, hasUntil := bans[0].body["until_date"]; !hasUntil {
		t.Fatal("expected until_date set on temp-ban")
	}
	if !containsInt(deletedMessageIDs(mockTG.findCalls("deleteMessage")), 601) {
		t.Fatal("expected join service message 601 deleted on temp-ban")
	}

	// 5. Duplicate join while unexpired active post_join pending exists deduplicates prompt.
	user2 := telego.User{ID: 8002, FirstName: "PendingDup"}
	_ = st.Pending.Upsert(ctx, store.PendingVerification{
		ID:        makePendingID(-1001, user2.ID, domain.ModePostJoin),
		ChatID:    -1001,
		UserID:    user2.ID,
		Mode:      domain.ModePostJoin,
		Reason:    "borderline",
		Status:    store.PendingStatusActive,
		MessageID: 801,
		ExpiresAt: time.Now().UTC().Add(5 * time.Minute),
	})
	mockTG.resetCalls()
	if err := svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user2)); err != nil {
		t.Fatalf("dedup join: %v", err)
	}
	if len(mockTG.findCalls("sendMessage")) != 0 || len(mockTG.findCalls("restrictChatMember")) != 1 {
		t.Fatalf("expected re-restrict only without duplicate prompt, got send=%d restrict=%d",
			len(mockTG.findCalls("sendMessage")), len(mockTG.findCalls("restrictChatMember")))
	}
}

func TestPostJoin_ProfileAwareAICapAndAdminApproveReset(t *testing.T) {
	ctx := context.Background()
	mockTG := newMockTelegramAPI(t)
	var aiCalls atomic.Int32
	svc, st, _ := setupPostJoinRateLimitService(
		t, mockTG, config.CacheKeyProfileAware,
		testRateLimitCfg(true, 10*time.Minute, 0, 0, time.Hour, 10, 2),
		true, func() string { return "approve" }, &aiCalls,
	)

	for i, name := range []string{"N1", "N2", "N3"} {
		mockTG.resetCalls()
		err := svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, telego.User{ID: 8101, FirstName: name}))
		if err != nil {
			t.Fatalf("join %d: %v", i, err)
		}
		if i == 2 {
			if _, ok, _ := st.Pending.GetActive(ctx, -1001, 8101); !ok {
				t.Fatal("expected 3rd profile_aware retry routed to Web Captcha pending")
			}
		}
	}
	if aiCalls.Load() != 2 {
		t.Fatalf("expected AI cap of 2 enforced in post_join, got %d", aiCalls.Load())
	}

	// Admin manual approve resets rate limiter state.
	adminID := int64(555)
	mockTG.setHandler(func(method string, body map[string]any) (int, string, bool) {
		if method == "getChatMember" {
			uid := int64(body["user_id"].(float64))
			if uid == adminID {
				return 0, `{"ok":true,"result":{"status":"administrator","user":{"id":555,"first_name":"Admin"}}}`, true
			}
			return 0, `{"ok":true,"result":{"status":"restricted","is_member":true,"can_send_messages":false,"user":{"id":8101,"first_name":"N3"}}}`, true
		}
		return 0, "", false
	})
	svc.rateLimiter.RecordRejection(-1001, 8101)

	ch := make(chan telego.Update, 1)
	ch <- telego.Update{
		UpdateID: 1,
		CallbackQuery: &telego.CallbackQuery{
			ID:   "cb_reset",
			From: telego.User{ID: adminID, FirstName: "Admin"},
			Data: encodePostJoinAdminCB(true, -1001, 8101),
			Message: &telego.Message{
				MessageID: 777,
				Chat:      telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
			},
		},
	}
	close(ch)
	h, _ := th.NewBotHandler(svc.bot, ch)
	done := make(chan struct{})
	h.Use(func(c *th.Context, u telego.Update) error {
		defer close(done)
		return c.Next(u)
	})
	svc.registerHandlers(h)
	_ = h.Start()
	<-done

	if d := svc.rateLimiter.CheckAndRecordAttempt(-1001, 8101); d.Action != rateLimitAllow || d.Attempts != 1 {
		t.Fatalf("expected rate limiter reset after admin approve, got %+v", d)
	}
}

func TestPostJoin_PerGroupRateLimitDisabled(t *testing.T) {
	ctx := context.Background()
	mockTG := newMockTelegramAPI(t)
	var aiCalls atomic.Int32
	svc, st, gCfg := setupPostJoinRateLimitService(
		t, mockTG, config.CacheKeyUserGroup,
		testRateLimitCfg(true, 10*time.Minute, 20*time.Second, 5*time.Minute, time.Hour, 1, 1),
		false, func() string { return "approve" }, &aiCalls,
	)
	gCfg.SetRateLimitEnabled(false)
	if err := st.Groups.Save(ctx, gCfg); err != nil {
		t.Fatalf("save group config: %v", err)
	}

	user := telego.User{ID: 8201, FirstName: "NoRLPostJoin"}
	for i := 0; i < 4; i++ {
		mockTG.resetCalls()
		if err := svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user)); err != nil {
			t.Fatalf("join %d: %v", i, err)
		}
		if len(mockTG.findCalls("banChatMember")) != 0 {
			t.Fatalf("join %d must not kick or temp-ban when per-group rate limit is off", i+1)
		}
	}
	if aiCalls.Load() != 1 {
		t.Fatalf("expected cache pre-check to keep AI calls at 1, got %d", aiCalls.Load())
	}
}

func TestPostJoin_LateJoinServiceMessage_BackfillAndImmediateDelete(t *testing.T) {
	ctx := context.Background()

	// 1. Late new_chat_members arriving AFTER direct Web Captcha persisted pending with ServiceMessageID=0
	//    is backfilled into SQLite and deleted when ExpirePending runs even if in-memory tracker is cleared.
	mockTG1 := newMockTelegramAPI(t)
	svc1, st1, _ := setupPostJoinService(t, mockTG1, nil, true)
	svc1.joinServiceMsgWait = 20 * time.Millisecond

	user1 := telego.User{ID: 9001, FirstName: "LatePending"}
	if err := svc1.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user1)); err != nil {
		t.Fatalf("processPostJoinMember direct captcha: %v", err)
	}
	p1, ok, _ := st1.Pending.GetActive(ctx, -1001, user1.ID)
	if !ok || p1.ServiceMessageID != 0 {
		t.Fatalf("expected initial pending with ServiceMessageID=0, got ok=%v p=%+v", ok, p1)
	}

	// Late join service message arrives after WaitJoin timed out.
	svc1.recordNewChatMembersMessageWithContext(ctx, telego.Message{
		MessageID:      9501,
		Date:           time.Now().Unix(),
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		NewChatMembers: []telego.User{user1},
	})
	p1, ok, _ = st1.Pending.GetActive(ctx, -1001, user1.ID)
	if !ok || p1.ServiceMessageID != 9501 {
		t.Fatalf("expected SQLite ServiceMessageID backfilled to 9501, got ok=%v p=%+v", ok, p1)
	}

	// Simulate process restart / expired in-memory tracker: SQLite still knows 9501.
	svc1.joinMsgTracker = postJoinMsgTracker{}
	mockTG1.resetCalls()
	if err := svc1.ExpirePending(ctx, *p1); err != nil {
		t.Fatalf("ExpirePending: %v", err)
	}
	delIDs := deletedMessageIDs(mockTG1.findCalls("deleteMessage"))
	if !containsInt(delIDs, p1.MessageID) || !containsInt(delIDs, 9501) {
		t.Fatalf("expected prompt %d and backfilled join service msg 9501 deleted on expiry, got %v", p1.MessageID, delIDs)
	}

	// 2. Late new_chat_members arriving AFTER AI reject already completed is deleted immediately on arrival.
	mockTG2 := newMockTelegramAPI(t)
	aiReject := newMockAIDecisionsServer(t, func() string { return "reject" })
	svc2, _, _ := setupPostJoinService(t, mockTG2, aiReject, true)
	svc2.joinServiceMsgWait = 20 * time.Millisecond

	user2 := telego.User{ID: 9002, FirstName: "LateReject"}
	joinTS := time.Now().Unix()
	upd2 := makePostJoinUpdate(-1001, user2)
	upd2.Date = joinTS
	if err := svc2.processPostJoinMember(ctx, upd2); err != nil {
		t.Fatalf("processPostJoinMember reject: %v", err)
	}
	mockTG2.resetCalls()
	svc2.recordNewChatMembersMessageWithContext(ctx, telego.Message{
		MessageID:      9502,
		Date:           joinTS,
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		NewChatMembers: []telego.User{user2},
	})
	delIDs = deletedMessageIDs(mockTG2.findCalls("deleteMessage"))
	if !containsInt(delIDs, 9502) {
		t.Fatalf("expected late join service msg 9502 deleted immediately after reject, got %v", delIDs)
	}

	// 3. Rejoin later by user2 that gets approved must NOT have its new join service msg deleted.
	mockTG2.resetCalls()
	svc2.recordNewChatMembersMessageWithContext(ctx, telego.Message{
		MessageID:      9503,
		Date:           joinTS + 30,
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		NewChatMembers: []telego.User{user2},
	})
	if len(mockTG2.findCalls("deleteMessage")) != 0 {
		t.Fatalf("subsequent rejoin message 9503 must not be deleted prematurely, got %v", deletedMessageIDs(mockTG2.findCalls("deleteMessage")))
	}
}

func TestPostJoin_InFlightDepartureAndAdminReject_CleanAllServiceMessages(t *testing.T) {
	ctx := context.Background()

	// 1. User leaves on their own while AI evaluation is in flight:
	//    verifying prompt, join service msg, and user's left_chat_member are all deleted, and delayed AI verdict is skipped.
	mockTG := newMockTelegramAPI(t)
	aiGate := make(chan struct{})
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-aiGate
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "gemini-decision-2",
			"answers": map[string]any{
				"spam_score":   map[string]any{"type": "score", "score": 2.2, "confidence": 0.9},
				"overall_risk": map[string]any{"type": "choice", "choice": "suspicious", "confidence": 0.9},
			},
		})
	}))
	defer aiSrv.Close()

	svc, st, _ := setupPostJoinService(t, mockTG, aiSrv, true)
	user := telego.User{ID: 9101, FirstName: "EarlyLeaver"}
	svc.recordNewChatMembersMessageWithContext(ctx, telego.Message{
		MessageID:      9601,
		Date:           time.Now().Unix(),
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		NewChatMembers: []telego.User{user},
	})

	evalDone := make(chan error, 1)
	go func() {
		evalDone <- svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user))
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(mockTG.findCalls("sendMessage")) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(mockTG.findCalls("sendMessage")) == 0 {
		t.Fatal("timed out waiting for verifying prompt")
	}

	// Simulate left_chat_member arriving BEFORE chat_member while AI is still in flight.
	svc.cleanupRejectedLeftChatMemberMessage(ctx, telego.Message{
		MessageID:      9602,
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		From:           &user,
		LeftChatMember: &user,
	})
	// Then chat_member reports user left.
	svc.reconcilePendingFromChatMember(ctx, telego.ChatMemberUpdated{
		Chat:          telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		From:          user,
		OldChatMember: &telego.ChatMemberRestricted{Status: telego.MemberStatusRestricted, IsMember: true, User: user},
		NewChatMember: &telego.ChatMemberLeft{Status: telego.MemberStatusLeft, User: user},
	})

	close(aiGate)
	if err := <-evalDone; err != nil {
		t.Fatalf("processPostJoinMember: %v", err)
	}

	delIDs := deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	for _, want := range []int{777, 9601, 9602} {
		if !containsInt(delIDs, want) {
			t.Fatalf("expected message %d deleted on in-flight leave, got %v", want, delIDs)
		}
	}
	if _, ok, _ := st.Pending.GetActive(ctx, -1001, user.ID); ok {
		t.Fatal("must not create pending record after user left during AI evaluation")
	}

	// 2. Admin clicks reject button during in-flight AI evaluation -> deletes BOTH prompt and join service msg (9701).
	mockTG2 := newMockTelegramAPI(t)
	adminID := int64(42)
	mockTG2.setHandler(func(method string, body map[string]any) (int, string, bool) {
		if method == "getChatMember" {
			uid := int64(body["user_id"].(float64))
			if uid == adminID {
				return http.StatusOK, `{"ok":true,"result":{"status":"administrator","user":{"id":42,"first_name":"Admin"}}}`, true
			}
			return http.StatusOK, `{"ok":true,"result":{"status":"restricted","is_member":true,"can_send_messages":false,"user":{"id":9102,"first_name":"InFlightReject"}}}`, true
		}
		return 0, "", false
	})
	aiGate2 := make(chan struct{})
	aiSrv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-aiGate2
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "gemini-decision-2",
			"answers": map[string]any{
				"spam_score":   map[string]any{"type": "score", "score": 0.1, "confidence": 0.9},
				"overall_risk": map[string]any{"type": "choice", "choice": "safe", "confidence": 0.9},
			},
		})
	}))
	defer aiSrv2.Close()

	svc2, _, _ := setupPostJoinService(t, mockTG2, aiSrv2, true)
	user2 := telego.User{ID: 9102, FirstName: "InFlightReject"}
	svc2.recordNewChatMembersMessageWithContext(ctx, telego.Message{
		MessageID:      9701,
		Date:           time.Now().Unix(),
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		NewChatMembers: []telego.User{user2},
	})
	evalDone2 := make(chan error, 1)
	go func() {
		evalDone2 <- svc2.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user2))
	}()
	deadline = time.Now().Add(3 * time.Second)
	for len(mockTG2.findCalls("sendMessage")) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	ch := make(chan telego.Update, 1)
	ch <- telego.Update{
		UpdateID: 1,
		CallbackQuery: &telego.CallbackQuery{
			ID:   "cb_inf_rej",
			From: telego.User{ID: adminID, FirstName: "Admin"},
			Data: encodePostJoinAdminCB(false, -1001, user2.ID),
			Message: &telego.Message{
				MessageID: 777,
				Chat:      telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
			},
		},
	}
	close(ch)
	h, _ := th.NewBotHandler(svc2.bot, ch)
	cbDone := make(chan struct{})
	h.Use(func(c *th.Context, u telego.Update) error {
		defer close(cbDone)
		return c.Next(u)
	})
	svc2.registerHandlers(h)
	_ = h.Start()
	<-cbDone
	close(aiGate2)
	if err := <-evalDone2; err != nil {
		t.Fatalf("processPostJoinMember 2: %v", err)
	}

	delIDs = deletedMessageIDs(mockTG2.findCalls("deleteMessage"))
	if !containsInt(delIDs, 777) || !containsInt(delIDs, 9701) {
		t.Fatalf("expected prompt 777 and join service msg 9701 deleted on in-flight admin reject, got %v", delIDs)
	}
}

func TestPostJoin_ApprovedMemberLaterLeave_PreservesBothServiceMessages(t *testing.T) {
	ctx := context.Background()
	mockTG := newMockTelegramAPI(t)
	aiSrv := newMockAIDecisionsServer(t, func() string { return "approve" })
	svc, _, _ := setupPostJoinService(t, mockTG, aiSrv, true)

	user := telego.User{ID: 9201, FirstName: "LegitMember"}
	svc.recordNewChatMembersMessageWithContext(ctx, telego.Message{
		MessageID:      9801,
		Date:           time.Now().Unix(),
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		NewChatMembers: []telego.User{user},
	})
	if err := svc.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user)); err != nil {
		t.Fatalf("processPostJoinMember: %v", err)
	}
	mockTG.resetCalls()

	// Approved member leaves later: left_chat_member must NOT be deleted.
	svc.cleanupRejectedLeftChatMemberMessage(ctx, telego.Message{
		MessageID:      9802,
		Chat:           telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		From:           &user,
		LeftChatMember: &user,
	})
	if len(mockTG.findCalls("deleteMessage")) != 0 {
		t.Fatalf("approved member's later left_chat_member must NOT be deleted, got %v", deletedMessageIDs(mockTG.findCalls("deleteMessage")))
	}
}

func TestPostJoin_CommunityChatJoinedServiceMessage_DispatchedAndDeletedOnRejectOrTimeout(t *testing.T) {
	ctx := context.Background()

	// 1. Dispatched through BotHandler (testing predicate + handler): community_chat_joined (without new_chat_members)
	//    is replied to during verification and deleted on AI reject.
	mockTG := newMockTelegramAPI(t)
	aiReject := newMockAIDecisionsServer(t, func() string { return "reject" })
	svc, _, _ := setupPostJoinService(t, mockTG, aiReject, true)

	user := telego.User{ID: 8958632763, FirstName: "CommunityJoiner"}
	joinTS := time.Now().Unix()

	ch := make(chan telego.Update, 1)
	ch <- telego.Update{
		UpdateID: 1,
		Message: &telego.Message{
			MessageID: 98334,
			Date:      joinTS,
			Chat:      telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
			From:      &user,
			CommunityChatJoined: &telego.CommunityChatJoined{
				Community: telego.Community{ID: 1091552826634},
			},
		},
	}
	close(ch)
	h, err := th.NewBotHandler(svc.bot, ch)
	if err != nil {
		t.Fatalf("NewBotHandler: %v", err)
	}
	msgDone := make(chan struct{})
	h.Use(func(c *th.Context, u telego.Update) error {
		defer close(msgDone)
		return c.Next(u)
	})
	svc.registerHandlers(h)
	if err := h.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-msgDone

	upd := makePostJoinUpdate(-1001, user)
	upd.Date = joinTS
	if err := svc.processPostJoinMember(ctx, upd); err != nil {
		t.Fatalf("processPostJoinMember: %v", err)
	}

	sends := mockTG.findCalls("sendMessage")
	if len(sends) != 1 {
		t.Fatalf("expected 1 verifying sendMessage, got %d", len(sends))
	}
	rp, _ := sends[0].body["reply_parameters"].(map[string]any)
	if rp == nil || int(rp["message_id"].(float64)) != 98334 {
		t.Fatalf("expected verifying prompt to reply to community_chat_joined message 98334, got %+v", rp)
	}

	delIDs := deletedMessageIDs(mockTG.findCalls("deleteMessage"))
	if !containsInt(delIDs, 777) || !containsInt(delIDs, 98334) {
		t.Fatalf("expected both prompt 777 and community_chat_joined service msg 98334 deleted on reject, got %v", delIDs)
	}

	// 2. Late community_chat_joined arriving after direct Web Captcha persisted pending is backfilled and deleted on timeout.
	mockTG2 := newMockTelegramAPI(t)
	svc2, st2, _ := setupPostJoinService(t, mockTG2, nil, true)
	svc2.joinServiceMsgWait = 20 * time.Millisecond

	user2 := telego.User{ID: 8958632764, FirstName: "LateCommunityJoiner"}
	if err := svc2.processPostJoinMember(ctx, makePostJoinUpdate(-1001, user2)); err != nil {
		t.Fatalf("processPostJoinMember direct captcha: %v", err)
	}
	svc2.recordNewChatMembersMessageWithContext(ctx, telego.Message{
		MessageID: 98335,
		Date:      time.Now().Unix(),
		Chat:      telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup},
		From:      &user2,
		CommunityChatJoined: &telego.CommunityChatJoined{
			Community: telego.Community{ID: 1091552826634},
		},
	})
	p2, ok, _ := st2.Pending.GetActive(ctx, -1001, user2.ID)
	if !ok || p2.ServiceMessageID != 98335 {
		t.Fatalf("expected backfilled ServiceMessageID=98335, got ok=%v p=%+v", ok, p2)
	}
	mockTG2.resetCalls()
	if err := svc2.ExpirePending(ctx, *p2); err != nil {
		t.Fatalf("ExpirePending: %v", err)
	}
	delIDs = deletedMessageIDs(mockTG2.findCalls("deleteMessage"))
	if !containsInt(delIDs, p2.MessageID) || !containsInt(delIDs, 98335) {
		t.Fatalf("expected prompt %d and community_chat_joined service msg 98335 deleted on expiry, got %v", p2.MessageID, delIDs)
	}
}
