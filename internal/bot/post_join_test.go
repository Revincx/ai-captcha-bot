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
			DefaultProvider: "aistudio",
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
			"aistudio": {
				Type:    config.ProviderAIStudio,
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

func TestPostJoin_WebCaptchaApproveKeepsServiceMessage_AndKeepPendingTimeoutKeepsServiceMessage(t *testing.T) {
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

	// Case B: ExpirePending with on_timeout=keep_pending -> prompt deleted, join service message kept.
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
	if !containsInt(delIDs, 778) || containsInt(delIDs, 521) {
		t.Fatalf("expected prompt 778 deleted and service message 521 kept on keep_pending timeout, got %v", delIDs)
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
