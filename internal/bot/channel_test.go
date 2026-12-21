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
	th "github.com/mymmrac/telego/telegohandler"

	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/evaluator"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/provider"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

type channelMockTG struct {
	mu      sync.Mutex
	calls   []tgCall
	chats   map[int64]map[string]any
	members map[adminCacheKey]map[string]any
	srv     *httptest.Server
}

func newChannelMockTG(t *testing.T) *channelMockTG {
	t.Helper()
	m := &channelMockTG{
		chats:   make(map[int64]map[string]any),
		members: make(map[adminCacheKey]map[string]any),
	}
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
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":888,"date":1700000000,"chat":{"id":1,"type":"private"},"text":"ok"}}`))
		case "editMessageText":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":888,"date":1700000000,"chat":{"id":1,"type":"private"},"text":"updated"}}`))
		case "getChat":
			cid := int64(0)
			if v, ok := payload["chat_id"].(float64); ok {
				cid = int64(v)
			}
			m.mu.Lock()
			info, ok := m.chats[cid]
			m.mu.Unlock()
			if !ok {
				_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": info})
		case "getChatMember":
			cid := int64(0)
			uid := int64(0)
			if v, ok := payload["chat_id"].(float64); ok {
				cid = int64(v)
			}
			if v, ok := payload["user_id"].(float64); ok {
				uid = int64(v)
			}
			m.mu.Lock()
			mem, ok := m.members[adminCacheKey{chatID: cid, userID: uid}]
			m.mu.Unlock()
			if !ok {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"result": map[string]any{
						"status": "member",
						"user":   map[string]any{"id": uid, "first_name": "User"},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": mem})
		case "getUserProfilePhotos":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"total_count":0,"photos":[]}}`))
		case "getUserProfileAudios":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"total_count":0,"audios":[]}}`))
		case "getUserGifts":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"total_count":0,"gifts":[]}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *channelMockTG) setChat(id int64, chatType, title string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.chats[id] = map[string]any{
		"id":    id,
		"type":  chatType,
		"title": title,
	}
}

func (m *channelMockTG) setMember(chatID, userID int64, status string, extra map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mem := map[string]any{
		"status": status,
		"user":   map[string]any{"id": userID, "first_name": "U"},
	}
	for k, v := range extra {
		mem[k] = v
	}
	m.members[adminCacheKey{chatID: chatID, userID: userID}] = mem
}

func (m *channelMockTG) findCalls(method string) []tgCall {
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

func (m *channelMockTG) resetCalls() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = nil
}

func (m *channelMockTG) newBot(t *testing.T) *telego.Bot {
	t.Helper()
	b, err := telego.NewBot("123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghi", telego.WithAPIServer(m.srv.URL))
	if err != nil {
		t.Fatalf("telego.NewBot: %v", err)
	}
	return b
}

func TestChannel_ModeAndActionRestrictions(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	mockTG := newChannelMockTG(t)
	channelID := int64(-1005001)
	botID := int64(9001)
	mockTG.setChat(channelID, telego.ChatTypeChannel, "Secret Channel")
	mockTG.setMember(channelID, botID, telego.MemberStatusAdministrator, map[string]any{
		"can_invite_users":    false,
		"can_delete_messages": false,
		"can_be_edited":       false,
		"is_anonymous":        false,
	})

	cfg := &config.Config{
		Defaults: config.DefaultsConfig{Mode: string(domain.ModePostJoin)},
		WebCaptcha: config.WebCaptchaConfig{
			Enabled: true,
		},
	}
	svc := NewService(mockTG.newBot(t), cfg, st, nil, nil, nil, nil, slog.Default())
	svc.botID = botID

	// Default post_join must coerce to off for channels.
	chCfg, err := svc.getChatConfig(ctx, channelID, telego.ChatTypeChannel)
	if err != nil {
		t.Fatalf("getChatConfig: %v", err)
	}
	if !chCfg.IsChannel() || chCfg.Mode != domain.ModeOff {
		t.Fatalf("expected channel mode coerced to off, got chat_type=%q mode=%q", chCfg.ChatType, chCfg.Mode)
	}
	if chCfg.SupportsMode(domain.ModePostJoin) {
		t.Fatal("channel must not support post_join")
	}
	if !chCfg.SupportsMode(domain.ModeJoinRequest) || !chCfg.SupportsMode(domain.ModeOff) {
		t.Fatal("channel must support off and join_request")
	}

	// applyMenuOp rejects post_join and kick/ban/mute for channels.
	if _, changed := svc.applyMenuOp(ctx, &chCfg, "mode", "pj", i18n.LocaleZhHans, "zh-CN"); changed || chCfg.Mode != domain.ModeOff {
		t.Fatalf("channel mode pj must be rejected: changed=%v mode=%q", changed, chCfg.Mode)
	}
	for _, op := range []string{"fk", "fb", "fm"} {
		if _, changed := svc.applyMenuOp(ctx, &chCfg, "act", op, i18n.LocaleZhHans, "zh-CN"); changed {
			t.Fatalf("channel act %s must be rejected", op)
		}
	}

	// Channel mode menu hides post_join button.
	modeText, modeKB := svc.renderMenuPage(ctx, chCfg, "mode", false, i18n.LocaleZhHans)
	if !strings.Contains(modeText, "频道") {
		t.Fatalf("expected channel wording in mode menu:\n%s", modeText)
	}
	for _, row := range modeKB.InlineKeyboard {
		for _, btn := range row {
			if strings.HasSuffix(btn.CallbackData, ":mode:pj") {
				t.Fatalf("channel mode menu must not render post_join button")
			}
		}
	}

	// Channel act menu hides kick/ban/mute row.
	actText, actKB := svc.renderMenuPage(ctx, chCfg, "act", false, i18n.LocaleZhHans)
	if strings.Contains(actText, "入群后验证") {
		t.Fatalf("channel act menu must omit post_join line:\n%s", actText)
	}
	for _, row := range actKB.InlineKeyboard {
		for _, btn := range row {
			if strings.HasSuffix(btn.CallbackData, ":act:fk") ||
				strings.HasSuffix(btn.CallbackData, ":act:fb") ||
				strings.HasSuffix(btn.CallbackData, ":act:fm") {
				t.Fatalf("channel act menu must not render FailAction button: %+v", btn)
			}
		}
	}

	// Status report omits fail_action and uses channel header.
	statusOut := FormatStatusReportWithTitleAndFallback(i18n.LocaleZhHans, chCfg, "Secret Channel", 0, 0, store.AuditStats{}, nil, true)
	if !strings.Contains(statusOut, "频道验证状态") || !strings.Contains(statusOut, "Secret Channel") || strings.Contains(statusOut, "验证未通过时") {
		t.Fatalf("unexpected channel status report:\n%s", statusOut)
	}

	// checkBotPermissionsForChat warns on missing can_invite_users, skips can_delete_messages.
	warnings := svc.checkBotPermissionsForChat(ctx, channelID, true, domain.ModeJoinRequest, i18n.LocaleZhHans)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "邀请用户") {
		t.Fatalf("expected single invite permission warning for channel, got %v", warnings)
	}

	// processPostJoinMember ignores channel updates.
	mockTG.resetCalls()
	err = svc.processPostJoinMember(ctx, telego.ChatMemberUpdated{
		Chat:          telego.Chat{ID: channelID, Type: telego.ChatTypeChannel, Title: "Secret Channel"},
		From:          telego.User{ID: 500, FirstName: "U"},
		OldChatMember: &telego.ChatMemberLeft{Status: telego.MemberStatusLeft},
		NewChatMember: &telego.ChatMemberMember{Status: telego.MemberStatusMember, User: telego.User{ID: 500, FirstName: "U"}},
	})
	if err != nil {
		t.Fatalf("processPostJoinMember: %v", err)
	}
	if len(mockTG.findCalls("restrictChatMember")) != 0 {
		t.Fatal("channel must never trigger post_join restrictChatMember")
	}
}

func TestDMConnection_ChannelAndGroupWorkflow(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	mockTG := newChannelMockTG(t)
	channelID := int64(-1007001)
	groupID := int64(-1007002)
	adminID := int64(42)
	nonAdminID := int64(99)
	botID := int64(9001)

	mockTG.setChat(channelID, telego.ChatTypeChannel, "My Channel")
	mockTG.setChat(groupID, telego.ChatTypeSupergroup, "My Group")
	mockTG.setChat(12345, telego.ChatTypePrivate, "Private")
	mockTG.setMember(channelID, adminID, telego.MemberStatusAdministrator, map[string]any{"can_be_edited": false, "is_anonymous": false})
	mockTG.setMember(groupID, adminID, telego.MemberStatusCreator, map[string]any{"is_anonymous": false})
	mockTG.setMember(channelID, botID, telego.MemberStatusAdministrator, map[string]any{"can_invite_users": true, "can_be_edited": false, "is_anonymous": false})

	cfg := &config.Config{
		Defaults:   config.DefaultsConfig{Mode: string(domain.ModeOff)},
		WebCaptcha: config.WebCaptchaConfig{Enabled: true},
	}
	svc := NewService(mockTG.newBot(t), cfg, st, nil, nil, nil, nil, slog.Default())
	svc.botID = botID

	dmMsg := func(fromID int64, text string) telego.Message {
		return telego.Message{
			MessageID: 1,
			Chat:      telego.Chat{ID: fromID, Type: telego.ChatTypePrivate},
			From:      &telego.User{ID: fromID, FirstName: "Admin", LanguageCode: "zh-hans"},
			Text:      text,
		}
	}

	runUpdate := func(upd telego.Update) {
		t.Helper()
		done := make(chan struct{})
		ch := make(chan telego.Update, 1)
		ch <- upd
		close(ch)
		h, err := th.NewBotHandler(svc.bot, ch)
		if err != nil {
			t.Fatalf("NewBotHandler: %v", err)
		}
		h.Use(func(ctx *th.Context, u telego.Update) error {
			defer close(done)
			return ctx.Next(u)
		})
		svc.registerHandlers(h)
		if err := h.Start(); err != nil {
			t.Fatalf("handler Start: %v", err)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for handler on update %+v", upd)
		}
	}

	dispatch := func(msg telego.Message) {
		t.Helper()
		runUpdate(telego.Update{UpdateID: 1, Message: &msg})
	}

	dispatchCB := func(fromID int64, data string) {
		t.Helper()
		cb := telego.CallbackQuery{
			ID:   "cb_1",
			From: telego.User{ID: fromID, FirstName: "Admin", LanguageCode: "zh-hans"},
			Data: data,
			Message: &telego.Message{
				MessageID: 888,
				Chat:      telego.Chat{ID: fromID, Type: telego.ChatTypePrivate},
			},
		}
		runUpdate(telego.Update{UpdateID: 2, CallbackQuery: &cb})
	}

	// 1. Non-admin cannot connect
	dispatch(dmMsg(nonAdminID, "/settings -1007001"))
	if _, found, _ := st.Connections.Get(ctx, nonAdminID); found {
		t.Fatal("non-admin must not be able to connect")
	}

	// 2. Positive ID rejected
	mockTG.resetCalls()
	dispatch(dmMsg(adminID, "/settings 12345"))
	if _, found, _ := st.Connections.Get(ctx, adminID); found {
		t.Fatal("private positive ID must not connect")
	}

	// 3. Unreachable chat rejected
	dispatch(dmMsg(adminID, "/settings -100999999"))
	if _, found, _ := st.Connections.Get(ctx, adminID); found {
		t.Fatal("unreachable chat must not connect")
	}

	// 4. Admin runs /settings <id> inside a group -> rejected with DM-only hint
	mockTG.resetCalls()
	dispatch(telego.Message{
		MessageID: 1,
		Chat:      telego.Chat{ID: groupID, Type: telego.ChatTypeSupergroup, Title: "My Group"},
		From:      &telego.User{ID: adminID, FirstName: "Admin", LanguageCode: "zh-hans"},
		Text:      "/settings -1007001",
	})
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 1 || !strings.Contains(sends[0].body["text"].(string), "私聊") {
		t.Fatalf("expected DM-only reply when passing chat_id in group, got %+v", sends)
	}

	// 5. Connect to channel via /config -1007001
	mockTG.resetCalls()
	dispatch(dmMsg(adminID, "/config -1007001"))
	conn, found, err := st.Connections.Get(ctx, adminID)
	if err != nil || !found || conn.ChatID != channelID || conn.ChatType != telego.ChatTypeChannel {
		t.Fatalf("expected connected channel, got found=%v conn=%+v err=%v", found, conn, err)
	}
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 1 || !strings.Contains(sends[0].body["text"].(string), "My Channel") {
		t.Fatalf("expected channel settings panel in DM, got %+v", sends)
	}

	// 6. /mode post_join rejected for connected channel
	mockTG.resetCalls()
	dispatch(dmMsg(adminID, "/mode post_join"))
	if chCfg, _, _ := st.Groups.Get(ctx, channelID); chCfg.Mode == domain.ModePostJoin {
		t.Fatal("channel mode must never be set to post_join")
	}
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 1 || !strings.Contains(sends[0].body["text"].(string), "不支持") {
		t.Fatalf("expected rejection for channel post_join, got %+v", sends)
	}

	// 7. /mode join_request succeeds on connected channel
	dispatch(dmMsg(adminID, "/mode join_request"))
	chCfg, found, _ := st.Groups.Get(ctx, channelID)
	if !found || chCfg.Mode != domain.ModeJoinRequest || chCfg.ChatType != telego.ChatTypeChannel {
		t.Fatalf("expected channel mode=join_request, got found=%v cfg=%+v", found, chCfg)
	}

	// 8. /setrules updates connected channel
	dispatch(dmMsg(adminID, "/setrules No crypto ads"))
	chCfg, _, _ = st.Groups.Get(ctx, channelID)
	if chCfg.CustomRules != "No crypto ads" {
		t.Fatalf("expected custom rules saved on channel, got %q", chCfg.CustomRules)
	}

	// 9. /forcecaptcha and /setttl update connected channel
	dispatch(dmMsg(adminID, "/forcecaptcha on"))
	chCfg, _, _ = st.Groups.Get(ctx, channelID)
	if !chCfg.ForceCaptcha {
		t.Fatal("expected force_captcha enabled on channel")
	}
	dispatch(dmMsg(adminID, "/setttl 2min"))
	chCfg, _, _ = st.Groups.Get(ctx, channelID)
	if chCfg.ChallengeTTLSec != 120 {
		t.Fatalf("expected connected channel challenge_ttl_sec=120, got %d", chCfg.ChallengeTTLSec)
	}

	// 10. /setlang updates connected channel while connected
	dispatch(dmMsg(adminID, "/setlang en"))
	chCfg, _, _ = st.Groups.Get(ctx, channelID)
	if chCfg.BotLanguage != string(i18n.LocaleEN) {
		t.Fatalf("expected connected channel bot_language=en, got %q", chCfg.BotLanguage)
	}

	// 11. /status renders connected channel status without FailAction
	mockTG.resetCalls()
	dispatch(dmMsg(adminID, "/status"))
	if sends := mockTG.findCalls("sendMessage"); len(sends) != 1 || !strings.Contains(sends[0].body["text"].(string), "My Channel") || !strings.Contains(sends[0].body["text"].(string), "Channel Verification Status") {
		t.Fatalf("expected English channel status report, got %+v", sends)
	}

	// 12. Switch to group via /start cfg_-1007002 deep link
	dispatch(dmMsg(adminID, "/start cfg_-1007002"))
	conn, found, _ = st.Connections.Get(ctx, adminID)
	if !found || conn.ChatID != groupID || conn.ChatType != telego.ChatTypeSupergroup {
		t.Fatalf("expected deep link connected to group, got found=%v conn=%+v", found, conn)
	}
	dispatch(dmMsg(adminID, "/mode post_join"))
	grpCfg, found, _ := st.Groups.Get(ctx, groupID)
	if !found || grpCfg.Mode != domain.ModePostJoin {
		t.Fatalf("expected connected group mode=post_join, got found=%v cfg=%+v", found, grpCfg)
	}

	// 13. Disconnect via /settings disconnect -> /setlang now updates user's own DM
	dispatch(dmMsg(adminID, "/settings disconnect"))
	if _, found, _ := st.Connections.Get(ctx, adminID); found {
		t.Fatal("expected connection removed after /settings disconnect")
	}
	dispatch(dmMsg(adminID, "/setlang zh-hant"))
	dmCfg, found, _ := st.Groups.Get(ctx, adminID)
	if !found || dmCfg.BotLanguage != string(i18n.LocaleZhHant) {
		t.Fatalf("expected user DM bot_language=zh-hant after disconnect, got found=%v cfg=%+v", found, dmCfg)
	}

	// 14. Demoted admin can still disconnect via inline button callback
	_ = st.Connections.Set(ctx, store.AdminConnection{UserID: nonAdminID, ChatID: channelID, ChatType: telego.ChatTypeChannel, ChatTitle: "My Channel"})
	mockTG.resetCalls()
	dispatchCB(nonAdminID, encodeMenuCB(channelID, "conn", "disc"))
	if _, found, _ := st.Connections.Get(ctx, nonAdminID); found {
		t.Fatal("expected demoted admin able to disconnect via callback button")
	}
}

func TestChannelJoinRequest_NoGuardModeAndDMOnlyOnCaptchaOrReject(t *testing.T) {
	ctx := context.Background()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	mockTG := newChannelMockTG(t)
	channelID := int64(-1008001)
	mockTG.setChat(channelID, telego.ChatTypeChannel, "VIP Channel")

	var aiMu sync.Mutex
	var aiMode string
	aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		aiMu.Lock()
		mode := aiMode
		aiMu.Unlock()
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
			GuardBotMode: true, // Enabled globally, MUST be bypassed for channels!
			ChallengeTTL: 5 * time.Minute,
			OnTimeout:    config.WebCaptchaOnTimeoutReject,
		},
	}

	registry, err := provider.NewRegistry(ctx, cfg.AI, aiSrv.Client(), slog.Default())
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	eval := evaluator.New(registry, nil, false, 5*time.Second, slog.Default())
	tgBot := mockTG.newBot(t)
	svc := NewService(tgBot, cfg, st, nil, registry, eval, nil, slog.Default())
	svc.SetFallbackHandler(NewWebCaptchaFallbackHandler(tgBot, st.Pending, cfg.WebCaptcha, svc.BotUsername, slog.Default()))

	chCfg := domain.DefaultGroupConfig(channelID, domain.GroupDefaults{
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
	chCfg.ChatType = telego.ChatTypeChannel
	_ = st.Groups.Save(ctx, chCfg)

	dispatchJR := func(req telego.ChatJoinRequest) {
		t.Helper()
		done := make(chan struct{})
		upd := telego.Update{UpdateID: 10, ChatJoinRequest: &req}
		ch := make(chan telego.Update, 1)
		ch <- upd
		close(ch)
		h, err := th.NewBotHandler(svc.bot, ch)
		if err != nil {
			t.Fatalf("NewBotHandler: %v", err)
		}
		h.Use(func(ctx *th.Context, u telego.Update) error {
			defer close(done)
			return ctx.Next(u)
		})
		svc.registerHandlers(h)
		if err := h.Start(); err != nil {
			t.Fatalf("handler Start: %v", err)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for join_request handler")
		}
	}

	// 1. AI Approve (even with GuardBotMode=true & QueryID): approves via standard API, NO Guard popup, NO DM!
	aiMu.Lock()
	aiMode = "approve"
	aiMu.Unlock()
	mockTG.resetCalls()
	dispatchJR(telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: channelID, Type: telego.ChatTypeChannel, Title: "VIP Channel"},
		From:       telego.User{ID: 801, FirstName: "GoodUser"},
		UserChatID: 8010,
		QueryID:    "jrq_chan_801",
	})
	if len(mockTG.findCalls("sendChatJoinRequestWebApp")) != 0 || len(mockTG.findCalls("answerChatJoinRequestQuery")) != 0 {
		t.Fatal("channel must never use Guard Bot popup APIs")
	}
	if len(mockTG.findCalls("approveChatJoinRequest")) != 1 {
		t.Fatal("expected approveChatJoinRequest for approved channel request")
	}
	if len(mockTG.findCalls("sendMessage")) != 0 {
		t.Fatalf("expected NO DM on direct AI approval for channel, got %+v", mockTG.findCalls("sendMessage"))
	}

	// 2. AI Reject: declines via standard API + sends channel rejection DM!
	aiMu.Lock()
	aiMode = "reject"
	aiMu.Unlock()
	mockTG.resetCalls()
	dispatchJR(telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: channelID, Type: telego.ChatTypeChannel, Title: "VIP Channel"},
		From:       telego.User{ID: 802, FirstName: "SpamUser"},
		UserChatID: 8020,
		QueryID:    "jrq_chan_802",
	})
	if len(mockTG.findCalls("sendChatJoinRequestWebApp")) != 0 || len(mockTG.findCalls("declineChatJoinRequest")) != 1 {
		t.Fatalf("expected standard decline for rejected channel request")
	}
	sends := mockTG.findCalls("sendMessage")
	if len(sends) != 1 || int64(sends[0].body["chat_id"].(float64)) != 8020 || !strings.Contains(sends[0].body["text"].(string), "频道") {
		t.Fatalf("expected single channel rejection DM, got %+v", sends)
	}

	// 3. AI Borderline + Web Captcha enabled: sends channel Web Captcha DM (no initial evaluating DM), then resolves cleanly.
	aiMu.Lock()
	aiMode = "borderline"
	aiMu.Unlock()
	mockTG.resetCalls()
	dispatchJR(telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: channelID, Type: telego.ChatTypeChannel, Title: "VIP Channel"},
		From:       telego.User{ID: 803, FirstName: "BorderUser"},
		UserChatID: 8030,
		QueryID:    "jrq_chan_803",
	})
	if len(mockTG.findCalls("sendChatJoinRequestWebApp")) != 0 {
		t.Fatal("channel borderline must not use Guard Bot popup")
	}
	sends = mockTG.findCalls("sendMessage")
	if len(sends) != 1 || !strings.Contains(sends[0].body["text"].(string), "频道人机验证") {
		t.Fatalf("expected channel Web Captcha DM, got %+v", sends)
	}
	p, ok, err := st.Pending.GetActive(ctx, channelID, 803)
	if err != nil || !ok || p.QueryID != "" {
		t.Fatalf("expected active pending record without QueryID for channel, got ok=%v p=%+v err=%v", ok, p, err)
	}
	mockTG.resetCalls()
	if err := svc.ResolvePending(ctx, channelID, 803, true, p.ExternalRef); err != nil {
		t.Fatalf("ResolvePending channel: %v", err)
	}
	if len(mockTG.findCalls("approveChatJoinRequest")) != 1 {
		t.Fatal("expected approveChatJoinRequest after Web Captcha pass")
	}
	edits := mockTG.findCalls("editMessageText")
	if len(edits) != 1 || !strings.Contains(edits[0].body["text"].(string), "频道") {
		t.Fatalf("expected channel-approved DM edit, got %+v", edits)
	}

	// 4. AI Borderline + Web Captcha disabled: keeps pending, sends NO DM.
	svcNoCap := NewService(tgBot, &config.Config{
		Telegram: cfg.Telegram,
		AI:       cfg.AI,
		WebCaptcha: config.WebCaptchaConfig{
			Enabled: false,
		},
	}, st, nil, registry, eval, NewKeepPendingFallbackHandler(), slog.Default())
	mockTG.resetCalls()
	svcNoCap.handleJoinRequestBorderline(ctx, chCfg, telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: channelID, Type: telego.ChatTypeChannel, Title: "VIP Channel"},
		From:       telego.User{ID: 804, FirstName: "PendUser"},
		UserChatID: 8040,
	}, domain.UserProfile{UserID: 804, FirstName: "PendUser", ChatID: channelID, ChatTitle: "VIP Channel"}, &domain.EvaluationResult{Verdict: domain.VerdictBorderline})
	if len(mockTG.findCalls("sendMessage")) != 0 {
		t.Fatalf("expected NO DM when web captcha is disabled on borderline, got %+v", mockTG.findCalls("sendMessage"))
	}

	// 5. ForceCaptcha on channel: directly sends channel Web Captcha DM, no AI call.
	chCfg.ForceCaptcha = true
	_ = st.Groups.Save(ctx, chCfg)
	mockTG.resetCalls()
	dispatchJR(telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: channelID, Type: telego.ChatTypeChannel, Title: "VIP Channel"},
		From:       telego.User{ID: 805, FirstName: "ForceUser"},
		UserChatID: 8050,
		QueryID:    "jrq_chan_805",
	})
	if len(mockTG.findCalls("sendChatJoinRequestWebApp")) != 0 {
		t.Fatal("channel ForceCaptcha must not use Guard Bot popup")
	}
	sends = mockTG.findCalls("sendMessage")
	if len(sends) != 1 || !strings.Contains(sends[0].body["text"].(string), "频道人机验证") {
		t.Fatalf("expected direct channel Web Captcha DM, got %+v", sends)
	}
}
