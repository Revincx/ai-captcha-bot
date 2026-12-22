package bot

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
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

func setupRateLimitJoinService(
	t *testing.T,
	mockTG *mockTelegramAPI,
	keyMode string,
	rlCfg config.RateLimitConfig,
	webCapEnabled bool,
	guardBotMode bool,
	aiModeFn func() string,
	aiCalls *atomic.Int32,
	aiBlock <-chan struct{},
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
		if aiBlock != nil {
			<-aiBlock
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
				"spam_score": map[string]any{"type": "score", "score": spam * 4, "confidence": 0.95},
				"overall_risk": map[string]any{
					"type":       "choice",
					"choice":     overall,
					"confidence": 0.95,
				},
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
			GuardBotMode:     guardBotMode,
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
	svc := NewService(tgBot, cfg, st, dc, reg, ev, NewKeepPendingFallbackHandler(), slog.Default())
	svc.botID = 999999
	svc.botUsername = "my_captcha_bot"
	svc.joinServiceMsgWait = 100 * time.Millisecond
	if webCapEnabled {
		svc.SetFallbackHandler(NewWebCaptchaFallbackHandler(tgBot, st.Pending, cfg.WebCaptcha, svc.BotUsername, slog.Default()))
	}

	gCfg := domain.DefaultGroupConfig(-1001, domain.GroupDefaults{
		Mode:                     domain.ModeJoinRequest,
		EnableSpam:               true,
		EnableCrawlingBot:        false,
		EnableLanguage:           false,
		EnableAuthenticity:       false,
		EnableAvatarImage:        true,
		WeightSpam:               1.0,
		SpamRejectThreshold:      0.75,
		CompositeRejectThreshold: 0.70,
		BorderlineThreshold:      0.45,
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

func dispatchJRUpdate(t *testing.T, svc *Service, req telego.ChatJoinRequest) {
	t.Helper()
	ch := make(chan telego.Update, 1)
	ch <- telego.Update{UpdateID: 1, ChatJoinRequest: &req}
	close(ch)
	h, err := th.NewBotHandler(svc.bot, ch)
	if err != nil {
		t.Fatalf("NewBotHandler: %v", err)
	}
	done := make(chan struct{})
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
		t.Fatal("timeout waiting for join_request handler")
	}
}

func TestJoinRequest_CachePreCheckCooldownAndTempBan(t *testing.T) {
	mockTG := newMockTelegramAPI(t)
	var aiCalls atomic.Int32
	var aiModeMu sync.Mutex
	aiMode := "approve"
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	svc, st, _ := setupRateLimitJoinService(
		t, mockTG, config.CacheKeyUserGroup,
		testRateLimitCfg(true, 10*time.Minute, 20*time.Second, 5*time.Minute, time.Hour, 3, 2),
		false, false,
		func() string { aiModeMu.Lock(); defer aiModeMu.Unlock(); return aiMode },
		&aiCalls, nil,
	)
	svc.rateLimiter.nowFn = func() time.Time { return now }

	req := telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup, Title: "RL Group"},
		From:       telego.User{ID: 7001, FirstName: "Alice"},
		UserChatID: 70010,
	}

	// 1. First request: miss -> collects profile + calls AI -> approves.
	dispatchJRUpdate(t, svc, req)
	if aiCalls.Load() != 1 || len(mockTG.findCalls("getUserProfilePhotos")) != 1 || len(mockTG.findCalls("approveChatJoinRequest")) != 1 {
		t.Fatalf("expected 1 AI + 1 profile + 1 approve, got ai=%d photos=%d approve=%d",
			aiCalls.Load(), len(mockTG.findCalls("getUserProfilePhotos")), len(mockTG.findCalls("approveChatJoinRequest")))
	}

	// 2. Second request within cooldown (5s later): fast-decline, 0 profile/AI, no extra audit row.
	mockTG.resetCalls()
	now = now.Add(5 * time.Second)
	dispatchJRUpdate(t, svc, req)
	if aiCalls.Load() != 1 || len(mockTG.findCalls("getUserProfilePhotos")) != 0 || len(mockTG.findCalls("declineChatJoinRequest")) != 1 {
		t.Fatalf("expected cooldown fast-decline without profile/AI, got ai=%d photos=%d decline=%d",
			aiCalls.Load(), len(mockTG.findCalls("getUserProfilePhotos")), len(mockTG.findCalls("declineChatJoinRequest")))
	}
	stats, _ := st.Audit.StatsSince(context.Background(), -1001, time.Unix(0, 0))
	if stats.Total != 1 {
		t.Fatalf("expected cooldown fast-decline not to spam audit_logs (total=1), got %d", stats.Total)
	}

	// 3. Third request after cooldown (30s later): user_group cache hit skips collectUserProfile completely!
	mockTG.resetCalls()
	now = now.Add(30 * time.Second)
	dispatchJRUpdate(t, svc, req)
	if aiCalls.Load() != 1 || len(mockTG.findCalls("getUserProfilePhotos")) != 0 || len(mockTG.findCalls("getChat")) != 0 {
		t.Fatalf("expected cache pre-check to skip profile/AI calls, got ai=%d photos=%d getChat=%d",
			aiCalls.Load(), len(mockTG.findCalls("getUserProfilePhotos")), len(mockTG.findCalls("getChat")))
	}
	if len(mockTG.findCalls("approveChatJoinRequest")) != 1 {
		t.Fatal("expected cached approve")
	}

	// 4. Fourth request exceeds max_attempts (3) -> decline + banChatMember with valid until_date + 1 rate_limited audit row.
	mockTG.resetCalls()
	now = now.Add(30 * time.Second)
	realNow := time.Now().UTC()
	dispatchJRUpdate(t, svc, req)
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 {
		t.Fatal("expected declineChatJoinRequest on temp-ban")
	}
	bans := mockTG.findCalls("banChatMember")
	if len(bans) != 1 {
		t.Fatalf("expected 1 banChatMember on temp-ban, got %d", len(bans))
	}
	untilUnix := int64(bans[0].body["until_date"].(float64))
	if untilUnix < realNow.Add(55*time.Second).Unix() || untilUnix > realNow.Add(365*24*time.Hour).Unix() {
		t.Fatalf("unexpected until_date=%d (now=%d)", untilUnix, realNow.Unix())
	}

	// 5. Fifth request while temp-banned: fast-decline without calling banChatMember again.
	mockTG.resetCalls()
	now = now.Add(10 * time.Minute)
	dispatchJRUpdate(t, svc, req)
	if len(mockTG.findCalls("declineChatJoinRequest")) != 1 || len(mockTG.findCalls("banChatMember")) != 0 {
		t.Fatalf("expected fast-decline only while already temp-banned, decline=%d ban=%d",
			len(mockTG.findCalls("declineChatJoinRequest")), len(mockTG.findCalls("banChatMember")))
	}
}

func TestJoinRequest_BasicGroupAndPermissionFallback(t *testing.T) {
	// 1. Basic group (chat_type=group) must NEVER call banChatMember.
	mockTG := newMockTelegramAPI(t)
	var aiCalls atomic.Int32
	svcBasic, stBasic, gCfg := setupRateLimitJoinService(
		t, mockTG, config.CacheKeyUserGroup,
		testRateLimitCfg(true, 10*time.Minute, 0, 0, time.Hour, 1, 2),
		false, false, nil, &aiCalls, nil,
	)
	gCfg.ChatType = domain.ChatTypeGroup
	_ = stBasic.Groups.Save(context.Background(), gCfg)

	reqBasic := telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Type: telego.ChatTypeGroup, Title: "Basic Group"},
		From:       telego.User{ID: 7101, FirstName: "Bob"},
		UserChatID: 71010,
	}
	dispatchJRUpdate(t, svcBasic, reqBasic)
	mockTG.resetCalls()
	dispatchJRUpdate(t, svcBasic, reqBasic)
	if len(mockTG.findCalls("banChatMember")) != 0 || len(mockTG.findCalls("declineChatJoinRequest")) != 1 {
		t.Fatalf("basic group must skip banChatMember and only decline, got ban=%d decline=%d",
			len(mockTG.findCalls("banChatMember")), len(mockTG.findCalls("declineChatJoinRequest")))
	}

	// 2. Supergroup where banChatMember returns 403 (missing can_restrict_members) degrades cleanly to local block.
	mockTG2 := newMockTelegramAPI(t)
	mockTG2.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "banChatMember" {
			return http.StatusForbidden, `{"ok":false,"error_code":403,"description":"Forbidden: not enough rights to restrict/unrestrict chat member"}`, true
		}
		return 0, "", false
	})
	svcPerm, _, _ := setupRateLimitJoinService(
		t, mockTG2, config.CacheKeyUserGroup,
		testRateLimitCfg(true, 10*time.Minute, 0, 0, time.Hour, 1, 2),
		true, true, nil, nil, nil,
	)
	reqGuard := telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup, Title: "Guard Group"},
		From:       telego.User{ID: 7102, FirstName: "Carol"},
		UserChatID: 71020,
		QueryID:    "jrq_7102",
	}
	dispatchJRUpdate(t, svcPerm, reqGuard)
	mockTG2.resetCalls()
	dispatchJRUpdate(t, svcPerm, reqGuard)
	if len(mockTG2.findCalls("answerChatJoinRequestQuery")) != 1 || len(mockTG2.findCalls("banChatMember")) != 1 {
		t.Fatalf("expected guard decline + attempted ban, got ans=%d ban=%d",
			len(mockTG2.findCalls("answerChatJoinRequestQuery")), len(mockTG2.findCalls("banChatMember")))
	}
	// Next attempt inside local block window must NOT retry banChatMember.
	mockTG2.resetCalls()
	dispatchJRUpdate(t, svcPerm, reqGuard)
	if len(mockTG2.findCalls("banChatMember")) != 0 || len(mockTG2.findCalls("answerChatJoinRequestQuery")) != 1 {
		t.Fatalf("expected local block fallback without retrying banChatMember, got ban=%d ans=%d",
			len(mockTG2.findCalls("banChatMember")), len(mockTG2.findCalls("answerChatJoinRequestQuery")))
	}
}

func TestJoinRequest_GuardQueryInvalidFallbackNoDeadlock(t *testing.T) {
	mockTG := newMockTelegramAPI(t)
	mockTG.setHandler(func(method string, _ map[string]any) (int, string, bool) {
		if method == "sendChatJoinRequestWebApp" {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: QUERY_ID_INVALID"}`, true
		}
		return 0, "", false
	})
	svc, st, gCfg := setupRateLimitJoinService(
		t, mockTG, config.CacheKeyUserGroup,
		testRateLimitCfg(true, 10*time.Minute, 0, 0, time.Hour, 5, 2),
		true, true,
		func() string { return "borderline" },
		nil, nil,
	)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = svc.launchGuardWebCaptcha(
			context.Background(),
			gCfg,
			telego.ChatJoinRequest{
				Chat:       telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup, Title: "Guard"},
				From:       telego.User{ID: 7201, FirstName: "Dave"},
				UserChatID: 72010,
				QueryID:    "jrq_invalid",
			},
			domain.UserProfile{UserID: 7201, FirstName: "Dave", ChatTitle: "Guard"},
			makePendingID(-1001, 7201, domain.ModeJoinRequest),
			FallbackReasonBorderline,
			nil,
			true,
		)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("deadlock detected in launchGuardWebCaptcha QUERY_ID_INVALID fallback")
	}

	if len(mockTG.findCalls("sendMessage")) != 1 {
		t.Fatalf("expected DM web captcha fallback sent, got %d", len(mockTG.findCalls("sendMessage")))
	}
	if _, ok, _ := st.Pending.GetActive(context.Background(), -1001, 7201); !ok {
		t.Fatal("expected active pending record after fallback")
	}
}

func TestJoinRequest_ConcurrentBurstAndSupersededDM(t *testing.T) {
	// 1. Concurrent burst of 10 identical requests executes AI at most once and triggers temp-ban.
	mockTG := newMockTelegramAPI(t)
	var aiCalls atomic.Int32
	unblock := make(chan struct{})
	svc, _, _ := setupRateLimitJoinService(
		t, mockTG, config.CacheKeyUserGroup,
		testRateLimitCfg(true, 10*time.Minute, 20*time.Second, 5*time.Minute, time.Hour, 3, 2),
		false, false,
		func() string { return "approve" },
		&aiCalls, unblock,
	)

	req := telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup, Title: "Burst"},
		From:       telego.User{ID: 7301, FirstName: "Eve"},
		UserChatID: 73010,
	}

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dispatchJRUpdate(t, svc, req)
		}()
	}
	time.Sleep(80 * time.Millisecond)
	close(unblock)
	wg.Wait()

	if aiCalls.Load() != 1 {
		t.Fatalf("expected AI called exactly once during burst, got %d", aiCalls.Load())
	}
	if len(mockTG.findCalls("banChatMember")) != 1 {
		t.Fatalf("expected exactly 1 temp-ban during 10x burst, got %d", len(mockTG.findCalls("banChatMember")))
	}

	// 2. Replacing an active join_request pending edits/closes the superseded DM prompt.
	mockTG2 := newMockTelegramAPI(t)
	svc2, st2, gCfg2 := setupRateLimitJoinService(
		t, mockTG2, config.CacheKeyUserGroup,
		testRateLimitCfg(true, 10*time.Minute, 0, 0, time.Hour, 10, 5),
		true, false,
		func() string { return "borderline" },
		nil, nil,
	)
	_ = st2.Pending.Upsert(context.Background(), store.PendingVerification{
		ID:          makePendingID(-1001, 7302, domain.ModeJoinRequest),
		ChatID:      -1001,
		UserID:      7302,
		UserChatID:  73020,
		Mode:        domain.ModeJoinRequest,
		Reason:      "borderline",
		Status:      store.PendingStatusActive,
		ExternalRef: "wc:old_ref",
		MessageID:   444,
	})
	mockTG2.resetCalls()
	if err := svc2.recordPendingAndInvokeFallback(context.Background(), FallbackRequest{
		PendingID:   makePendingID(-1001, 7302, domain.ModeJoinRequest),
		ChatID:      -1001,
		UserID:      7302,
		UserChatID:  73020,
		Mode:        domain.ModeJoinRequest,
		Reason:      FallbackReasonBorderline,
		GroupConfig: gCfg2,
		Profile:     domain.UserProfile{UserID: 7302, FirstName: "Frank", ChatTitle: "Burst"},
	}); err != nil {
		t.Fatalf("recordPendingAndInvokeFallback: %v", err)
	}
	edits := mockTG2.findCalls("editMessageText")
	if len(edits) != 1 || int(edits[0].body["message_id"].(float64)) != 444 {
		t.Fatalf("expected superseded DM 444 edited before sending new challenge, got %+v", edits)
	}
	if len(mockTG2.findCalls("sendMessage")) != 1 {
		t.Fatalf("expected 1 replacement DM sent, got %d", len(mockTG2.findCalls("sendMessage")))
	}
}

func TestJoinRequest_ProfileAwareAICapRoutesToCaptchaOrDecline(t *testing.T) {
	// With Web Captcha enabled -> 3rd profile-churn retry routes directly to Web Captcha (no 3rd AI call).
	mockTG := newMockTelegramAPI(t)
	var aiCalls atomic.Int32
	svcCap, _, _ := setupRateLimitJoinService(
		t, mockTG, config.CacheKeyProfileAware,
		testRateLimitCfg(true, 10*time.Minute, 0, 0, time.Hour, 10, 2),
		true, false,
		func() string { return "approve" },
		&aiCalls, nil,
	)
	for i, name := range []string{"Name1", "Name2", "Name3"} {
		mockTG.resetCalls()
		dispatchJRUpdate(t, svcCap, telego.ChatJoinRequest{
			Chat:       telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup, Title: "PA"},
			From:       telego.User{ID: 7401, FirstName: name},
			UserChatID: 74010,
		})
		if i == 2 && len(mockTG.findCalls("sendMessage")) != 1 {
			t.Fatalf("expected 3rd retry routed to Web Captcha DM, got %+v", mockTG.findCalls("sendMessage"))
		}
	}
	if aiCalls.Load() != 2 {
		t.Fatalf("expected AI cap of 2 enforced in profile_aware mode, got %d calls", aiCalls.Load())
	}

	// Without Web Captcha -> 3rd retry is declined without calling AI.
	mockTG2 := newMockTelegramAPI(t)
	var aiCalls2 atomic.Int32
	svcNoCap, _, _ := setupRateLimitJoinService(
		t, mockTG2, config.CacheKeyProfileAware,
		testRateLimitCfg(true, 10*time.Minute, 0, 0, time.Hour, 10, 2),
		false, false,
		func() string { return "approve" },
		&aiCalls2, nil,
	)
	for i, name := range []string{"Name1", "Name2", "Name3"} {
		mockTG2.resetCalls()
		dispatchJRUpdate(t, svcNoCap, telego.ChatJoinRequest{
			Chat:       telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup, Title: "PA2"},
			From:       telego.User{ID: 7402, FirstName: name},
			UserChatID: 74020,
		})
		if i == 2 && len(mockTG2.findCalls("declineChatJoinRequest")) != 1 {
			t.Fatal("expected 3rd retry declined when Web Captcha is disabled")
		}
	}
	if aiCalls2.Load() != 2 {
		t.Fatalf("expected AI cap of 2 enforced without Web Captcha, got %d calls", aiCalls2.Load())
	}
}

func TestJoinRequest_PerGroupRateLimitToggleAndLegacyDefault(t *testing.T) {
	ctx := context.Background()
	mockTG := newMockTelegramAPI(t)
	var aiCalls atomic.Int32
	svc, st, gCfg := setupRateLimitJoinService(
		t, mockTG, config.CacheKeyUserGroup,
		testRateLimitCfg(true, 10*time.Minute, 20*time.Second, 5*time.Minute, time.Hour, 1, 1),
		false, false, nil, &aiCalls, nil,
	)

	// 1. Legacy group config without rate_limit_enabled field must default to true.
	var legacyCfg domain.GroupConfig
	if err := json.Unmarshal([]byte(`{"chat_id":-1002,"mode":"join_request"}`), &legacyCfg); err != nil {
		t.Fatalf("unmarshal legacy config: %v", err)
	}
	if !legacyCfg.IsRateLimitEnabled() {
		t.Fatal("expected legacy GroupConfig without rate_limit_enabled to default to true")
	}

	// 2. Disable rate limiting for group -1001; repeated requests must NOT trigger cooldown or temp-ban.
	gCfg.SetRateLimitEnabled(false)
	if err := st.Groups.Save(ctx, gCfg); err != nil {
		t.Fatalf("save group config: %v", err)
	}
	reloaded, found, err := st.Groups.Get(ctx, gCfg.ChatID)
	if err != nil || !found || reloaded.IsRateLimitEnabled() {
		t.Fatalf("expected saved rate_limit_enabled=false, got found=%v enabled=%v err=%v", found, reloaded.IsRateLimitEnabled(), err)
	}

	req := telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1001, Type: telego.ChatTypeSupergroup, Title: "NoRL"},
		From:       telego.User{ID: 7501, FirstName: "NoRLUser"},
		UserChatID: 75010,
	}
	for i := 0; i < 4; i++ {
		mockTG.resetCalls()
		dispatchJRUpdate(t, svc, req)
		if len(mockTG.findCalls("banChatMember")) != 0 || len(mockTG.findCalls("declineChatJoinRequest")) != 0 {
			t.Fatalf("attempt %d must not be rate limited or banned when group rate limit is off", i+1)
		}
		if len(mockTG.findCalls("approveChatJoinRequest")) != 1 {
			t.Fatalf("attempt %d expected approve", i+1)
		}
	}
	// Cache pre-check still works even when rate limit is off -> AI called once.
	if aiCalls.Load() != 1 {
		t.Fatalf("expected cache pre-check to keep AI calls at 1, got %d", aiCalls.Load())
	}

	// 3. Another group (-1009) with default settings remains rate limited.
	otherCfg := gCfg
	otherCfg.ChatID = -1009
	otherCfg.SetRateLimitEnabled(true)
	_ = st.Groups.Save(ctx, otherCfg)
	reqOther := telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: -1009, Type: telego.ChatTypeSupergroup, Title: "RLOn"},
		From:       telego.User{ID: 7501, FirstName: "NoRLUser"},
		UserChatID: 75010,
	}
	mockTG.resetCalls()
	dispatchJRUpdate(t, svc, reqOther)
	mockTG.resetCalls()
	dispatchJRUpdate(t, svc, reqOther)
	if len(mockTG.findCalls("banChatMember")) != 1 || len(mockTG.findCalls("declineChatJoinRequest")) != 1 {
		t.Fatalf("expected group -1009 with rate limit enabled to temp-ban, ban=%d decline=%d",
			len(mockTG.findCalls("banChatMember")), len(mockTG.findCalls("declineChatJoinRequest")))
	}
}
