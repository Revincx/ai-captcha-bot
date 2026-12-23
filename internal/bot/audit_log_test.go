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

type auditMockTG struct {
	mu          sync.Mutex
	calls       []tgCall
	chatsByID   map[int64]map[string]any
	chatsByUser map[string]map[string]any
	members     map[adminCacheKey]map[string]any
	failSendTo  map[int64]bool
	srv         *httptest.Server
}

func newAuditMockTG(t *testing.T) *auditMockTG {
	t.Helper()
	m := &auditMockTG{
		chatsByID:   make(map[int64]map[string]any),
		chatsByUser: make(map[string]map[string]any),
		members:     make(map[adminCacheKey]map[string]any),
		failSendTo:  make(map[int64]bool),
	}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		method := parts[len(parts)-1]

		m.mu.Lock()
		m.calls = append(m.calls, tgCall{method: method, body: payload})
		failSend := false
		if method == "sendMessage" {
			if cid, ok := payload["chat_id"].(float64); ok {
				failSend = m.failSendTo[int64(cid)]
			}
		}
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch method {
		case "sendMessage":
			if failSend {
				_, _ = w.Write([]byte(`{"ok":false,"error_code":403,"description":"Forbidden: bot is not a member of the channel chat"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":900,"date":1700000000,"chat":{"id":1,"type":"private"},"text":"ok"}}`))
		case "getChat":
			var info map[string]any
			var ok bool
			m.mu.Lock()
			if cid, isNum := payload["chat_id"].(float64); isNum {
				info, ok = m.chatsByID[int64(cid)]
			} else if uname, isStr := payload["chat_id"].(string); isStr {
				info, ok = m.chatsByUser[strings.ToLower(strings.TrimPrefix(uname, "@"))]
			}
			m.mu.Unlock()
			if !ok {
				_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": info})
		case "getChatMember":
			cid, uid := int64(0), int64(0)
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
						"user":   map[string]any{"id": uid, "first_name": "Member"},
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

func (m *auditMockTG) setChat(id int64, chatType, title, username string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	info := map[string]any{
		"id":    id,
		"type":  chatType,
		"title": title,
	}
	if username != "" {
		info["username"] = username
		m.chatsByUser[strings.ToLower(username)] = info
	}
	m.chatsByID[id] = info
}

func (m *auditMockTG) setAdmin(chatID, userID int64, isAdmin bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	status := telego.MemberStatusMember
	if isAdmin {
		status = telego.MemberStatusAdministrator
	}
	m.members[adminCacheKey{chatID: chatID, userID: userID}] = map[string]any{
		"status": status,
		"user":   map[string]any{"id": userID, "first_name": "User"},
	}
}

func (m *auditMockTG) resetCalls() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = nil
}

func (m *auditMockTG) sendMessagesTo(targetID int64) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, c := range m.calls {
		if c.method != "sendMessage" {
			continue
		}
		if cid, ok := c.body["chat_id"].(float64); ok && int64(cid) == targetID {
			if txt, ok := c.body["text"].(string); ok {
				out = append(out, txt)
			}
		}
	}
	return out
}

func (m *auditMockTG) allSendMessages() []tgCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []tgCall
	for _, c := range m.calls {
		if c.method == "sendMessage" {
			out = append(out, c)
		}
	}
	return out
}

func newAuditTestService(t *testing.T, mockTG *auditMockTG, aiEnabled, webCapEnabled bool, aiVerdictFn func() string) (*Service, *store.SQLiteStore) {
	t.Helper()
	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	var eval *evaluator.Evaluator
	var reg *provider.Registry
	cfg := &config.Config{
		Telegram: config.TelegramConfig{
			Token:           "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghi",
			DownloadTimeout: 2 * time.Second,
			MaxAvatarBytes:  1024,
		},
		AI: config.AIConfig{
			Enabled: &aiEnabled,
			Timeout: 5 * time.Second,
		},
		WebCaptcha: config.WebCaptchaConfig{
			Enabled:      webCapEnabled,
			PublicURL:    "https://captcha.example.com",
			ChallengeTTL: 5 * time.Minute,
			OnTimeout:    config.WebCaptchaOnTimeoutReject,
		},
		RateLimit: config.RateLimitConfig{
			Window: 10 * time.Minute,
		},
		Defaults: config.DefaultsConfig{
			Mode:             string(domain.ModeOff),
			FailAction:       string(domain.FailActionKick),
			BorderlineAction: string(domain.BorderlinePending),
			ErrorPolicy:      string(domain.ErrorPolicyPending),
			BotLanguage:      string(i18n.LocaleZhHans),
		},
	}
	if aiEnabled {
		aiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mode := "approve"
			if aiVerdictFn != nil {
				mode = aiVerdictFn()
			}
			w.Header().Set("Content-Type", "application/json")
			switch mode {
			case "content_blocked":
				_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Request blocked by safety filter","status":"INVALID_ARGUMENT"}}`))
				return
			case "reject":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": "gemini-decision-2",
					"answers": map[string]any{
						"spam_score":   map[string]any{"type": "score", "score": 3.8, "confidence": 0.95},
						"overall_risk": map[string]any{"type": "choice", "choice": "high_risk", "confidence": 0.95},
					},
				})
			case "borderline":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": "gemini-decision-2",
					"answers": map[string]any{
						"spam_score":   map[string]any{"type": "score", "score": 2.2, "confidence": 0.8},
						"overall_risk": map[string]any{"type": "choice", "choice": "suspicious", "confidence": 0.8},
					},
				})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": "gemini-decision-2",
					"answers": map[string]any{
						"spam_score":   map[string]any{"type": "score", "score": 0.2, "confidence": 0.95},
						"overall_risk": map[string]any{"type": "choice", "choice": "safe", "confidence": 0.95},
					},
				})
			}
		}))
		t.Cleanup(aiSrv.Close)

		cfg.AI.DefaultProvider = "gemini"
		cfg.AI.Providers = map[string]config.ProviderConfig{
			"gemini": {Type: config.ProviderGemini, Model: "gemini-decision-2", APIKey: "k", BaseURL: aiSrv.URL},
		}
		reg, err = provider.NewRegistry(context.Background(), cfg.AI, nil, slog.Default())
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		eval = evaluator.New(reg, nil, false, 5*time.Second, slog.Default())
	}

	tgBot, err := telego.NewBot(cfg.Telegram.Token, telego.WithAPIServer(mockTG.srv.URL))
	if err != nil {
		t.Fatalf("telego.NewBot: %v", err)
	}
	svc := NewService(tgBot, cfg, st, nil, reg, eval, NewKeepPendingFallbackHandler(), slog.Default())
	svc.botID = 999999
	svc.joinServiceMsgWait = 10 * time.Millisecond
	t.Cleanup(func() {
		drainCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if svc.auditDisp != nil {
			svc.auditDisp.Stop(drainCtx)
		}
	})
	return svc, st
}

func runWithTHContext(t *testing.T, svc *Service, fn func(c *th.Context)) {
	t.Helper()
	ch := make(chan telego.Update, 1)
	ch <- telego.Update{UpdateID: 1}
	close(ch)
	bh, err := th.NewBotHandler(svc.bot, ch)
	if err != nil {
		t.Fatalf("NewBotHandler: %v", err)
	}
	done := make(chan struct{})
	bh.Use(func(c *th.Context, _ telego.Update) error {
		fn(c)
		close(done)
		return nil
	})
	go func() { _ = bh.Start() }()
	<-done
	_ = bh.Stop()
}

func TestParseAuditLogChatTarget(t *testing.T) {
	if id, u, ok := domain.ParseAuditLogChatTarget("-1001234567890"); !ok || id != -1001234567890 || u != "" {
		t.Fatalf("unexpected parse for negative id: (%d, %q, %v)", id, u, ok)
	}
	if id, u, ok := domain.ParseAuditLogChatTarget("@audit_logs_ch"); !ok || id != 0 || u != "@audit_logs_ch" {
		t.Fatalf("unexpected parse for username: (%d, %q, %v)", id, u, ok)
	}
	for _, bad := range []string{"", "12345", "0", "not_a_chat", "@ab", "@bad-name!"} {
		if _, _, ok := domain.ParseAuditLogChatTarget(bad); ok {
			t.Errorf("expected ParseAuditLogChatTarget(%q) to fail", bad)
		}
	}
}

func TestFormatAuditLogMessage_CollapsibleScoresAndRedaction(t *testing.T) {
	eventID := store.NewAuditEventID()
	res := &domain.EvaluationResult{
		Spam:                domain.DimensionScore{Enabled: true, Score: 0.91, Confidence: 0.98},
		CrawlingBot:         domain.DimensionScore{Enabled: true, Score: 0.42, Confidence: 0.88},
		LanguageMatch:       domain.DimensionScore{Enabled: true, Score: 0.10, Confidence: 0.92},
		DetectedLanguage:    "en",
		ProfileAuthenticity: domain.DimensionScore{Enabled: true, Score: 0.78, Confidence: 0.85},
		AvatarRisk:          &domain.DimensionScore{Enabled: true, Score: 0.35, Confidence: 0.80},
		CustomRules:         &domain.CustomRulesResult{Enabled: true, Choice: domain.CustomRulesReject, Confidence: 0.94},
		CompositeRisk:       0.86,
		Verdict:             domain.VerdictReject,
		Reasons:             []string{"spam_score>=0.75"},
		ProviderName:        "gemini-secret",
		ProviderType:        "gemini",
		Model:               "gemini-decision-2",
		InputTokens:         321,
		OutputTokens:        12,
		LatencyMs:           456,
		FromCache:           true,
	}
	msg := FormatAuditLogMessage(i18n.LocaleZhHans, store.AuditEntry{
		EventID:   eventID,
		EventType: store.AuditEventVerification,
		ChatID:    -1001,
		UserID:    123,
		Username:  "alice",
		Mode:      domain.ModeJoinRequest,
		Verdict:   string(domain.VerdictReject),
		Action:    "decline",
		FromCache: true,
		Provider:  "gemini-secret",
		Result:    res,
	}, auditEventMeta{
		ChatTitle:       "<Test & Group>",
		UserDisplayName: "Alice <script>",
	}, false)

	for _, want := range []string{
		"原因: 广告/骚扰 0.91 ≥ 0.75\n",
		"<blockquote expandable>",
		"</blockquote>",
		"综合风险: 0.86",
		"广告/骚扰: 0.91",
		"机器人/采集: 0.42",
		"语言匹配: 0.10（英文）",
		"资料可信度: 0.78",
		"头像异常: 0.35",
		"自定义规则: 优先拒绝",
		"命中缓存",
		eventID,
		"&lt;Test &amp; Group&gt;",
		"Alice &lt;script&gt;",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("expected audit message to contain %q, got:\n%s", want, msg)
		}
	}
	if strings.Index(msg, "原因:") > strings.Index(msg, "<blockquote expandable>") {
		t.Errorf("expected rejection reason to appear before collapsible score block:\n%s", msg)
	}
	for _, forbidden := range []string{"gemini-secret", "gemini-decision-2", "321", "456", "spam_score>=0.75", "0.98", "█"} {
		if strings.Contains(msg, forbidden) {
			t.Errorf("audit message leaked forbidden detail %q:\n%s", forbidden, msg)
		}
	}

	// Content-blocked results must omit empty collapsible score block and show direct reason without duplicating on action.
	cbMsg := FormatAuditLogMessage(i18n.LocaleZhHans, store.AuditEntry{
		EventID:   eventID,
		EventType: store.AuditEventVerification,
		ChatID:    -1001,
		UserID:    124,
		Mode:      domain.ModeJoinRequest,
		Verdict:   string(domain.VerdictReject),
		Action:    "decline",
		Result:    &domain.EvaluationResult{ContentBlocked: true, Verdict: domain.VerdictReject},
	}, auditEventMeta{ChatTitle: "G", UserDisplayName: "Bob"}, false)
	if strings.Contains(cbMsg, "<blockquote expandable>") {
		t.Errorf("content-blocked audit message must not contain score block:\n%s", cbMsg)
	}
	if !strings.Contains(cbMsg, "原因: 触发内容安全拦截\n") || !strings.Contains(cbMsg, eventID) {
		t.Errorf("expected content-blocked reason and UUID in:\n%s", cbMsg)
	}
	if strings.Contains(cbMsg, "拒绝入群申请（内容安全拦截）") {
		t.Errorf("content-blocked marker should not duplicate on action line when reason line is present:\n%s", cbMsg)
	}
}

func TestFormatAuditLogMessage_DirectRejectionReasons(t *testing.T) {
	eventID := store.NewAuditEventID()

	t.Run("multiple_builtin_metrics_zh_hans", func(t *testing.T) {
		res := &domain.EvaluationResult{
			Spam:             domain.DimensionScore{Enabled: true, Score: 0.91},
			CrawlingBot:      domain.DimensionScore{Enabled: true, Score: 0.88},
			LanguageMatch:    domain.DimensionScore{Enabled: true, Score: 0.08},
			DetectedLanguage: "ru",
			AvatarRisk:       &domain.DimensionScore{Enabled: true, Score: 0.90},
			CompositeRisk:    0.89,
			Verdict:          domain.VerdictReject,
			Reasons: []string{
				"spam_score=0.91 >= 0.75",
				"crawling_bot_score=0.88 >= 0.75",
				"language_mismatch=0.92 >= 0.80 (detected=ru, allowed=zh,en)",
				"avatar_risk=0.90 (high)",
				"composite_risk=0.89 >= 0.75",
			},
		}
		msg := FormatAuditLogMessage(i18n.LocaleZhHans, store.AuditEntry{
			EventID:   eventID,
			EventType: store.AuditEventVerification,
			ChatID:    -1001,
			UserID:    10,
			Verdict:   string(domain.VerdictReject),
			Action:    "decline",
			Result:    res,
		}, auditEventMeta{ChatTitle: "G", UserDisplayName: "U"}, false)

		wantReason := "原因: 广告/骚扰 0.91 ≥ 0.75；机器人/采集 0.88 ≥ 0.75；语言不匹配（检测为俄语，允许中文/英文，0.92 ≥ 0.80）；头像异常风险高（0.90）；综合风险 0.89 ≥ 0.75\n"
		if !strings.Contains(msg, wantReason) {
			t.Fatalf("expected reason line %q, got:\n%s", wantReason, msg)
		}
		if strings.Index(msg, wantReason) > strings.Index(msg, "<blockquote expandable>") {
			t.Fatalf("reason line must appear before score block:\n%s", msg)
		}
		for _, raw := range []string{"spam_score=", "crawling_bot_score=", "language_mismatch=", "avatar_risk=", "composite_risk="} {
			if strings.Contains(msg, raw) {
				t.Fatalf("raw internal reason key %q leaked into audit message:\n%s", raw, msg)
			}
		}
	})

	t.Run("multiple_builtin_metrics_en_and_zh_hant", func(t *testing.T) {
		res := &domain.EvaluationResult{
			LanguageMatch:    domain.DimensionScore{Enabled: true, Score: 0.05},
			DetectedLanguage: "ru",
			AvatarRisk:       &domain.DimensionScore{Enabled: true, Score: 0.72},
			CompositeRisk:    0.78,
			Verdict:          domain.VerdictReject,
			Reasons: []string{
				"language_mismatch=0.95 >= 0.80 (detected=ru, allowed=en,ja)",
				"avatar_risk=0.72 (elevated)",
				"composite_risk=0.78 >= 0.75",
			},
		}
		entry := store.AuditEntry{
			EventID:   eventID,
			EventType: store.AuditEventVerification,
			ChatID:    -1001,
			UserID:    11,
			Verdict:   string(domain.VerdictReject),
			Action:    "kick",
			Result:    res,
		}
		enMsg := FormatAuditLogMessage(i18n.LocaleEN, entry, auditEventMeta{ChatTitle: "G", UserDisplayName: "U"}, false)
		wantEN := "Reason: Language mismatch (detected Russian, allowed English/Japanese, 0.95 ≥ 0.80); Elevated avatar risk (0.72); Composite risk 0.78 ≥ 0.75\n"
		if !strings.Contains(enMsg, wantEN) {
			t.Fatalf("expected EN reason %q, got:\n%s", wantEN, enMsg)
		}

		hantMsg := FormatAuditLogMessage(i18n.LocaleZhHant, entry, auditEventMeta{ChatTitle: "G", UserDisplayName: "U"}, false)
		wantHant := "原因: 語言不符（偵測為俄語，允許英文/日語，0.95 ≥ 0.80）；頭像異常風險偏高（0.72）；綜合風險 0.78 ≥ 0.75\n"
		if !strings.Contains(hantMsg, wantHant) {
			t.Fatalf("expected zh-hant reason %q, got:\n%s", wantHant, hantMsg)
		}
	})

	t.Run("custom_rules_reject_hides_confidence", func(t *testing.T) {
		res := &domain.EvaluationResult{
			CustomRules:   &domain.CustomRulesResult{Enabled: true, Choice: domain.CustomRulesReject, Confidence: 0.94},
			CompositeRisk: 0.25,
			Verdict:       domain.VerdictReject,
			Reasons:       []string{"custom_rules=reject (conf=0.94)"},
		}
		msg := FormatAuditLogMessage(i18n.LocaleZhHans, store.AuditEntry{
			EventID:   eventID,
			EventType: store.AuditEventVerification,
			ChatID:    -1001,
			UserID:    12,
			Verdict:   string(domain.VerdictReject),
			Action:    "ban",
			Result:    res,
		}, auditEventMeta{ChatTitle: "G", UserDisplayName: "U"}, false)
		if !strings.Contains(msg, "原因: 命中自定义规则（优先拒绝）\n") {
			t.Fatalf("expected custom rules reject reason, got:\n%s", msg)
		}
		if strings.Contains(msg, "0.94") || strings.Contains(msg, "conf=") || strings.Contains(msg, "custom_rules=") {
			t.Fatalf("custom rules confidence/key leaked:\n%s", msg)
		}
	})

	t.Run("borderline_rejected_by_policy", func(t *testing.T) {
		// Borderline above threshold
		msg1 := FormatAuditLogMessage(i18n.LocaleZhHans, store.AuditEntry{
			EventID:   eventID,
			EventType: store.AuditEventVerification,
			ChatID:    -1001,
			UserID:    13,
			Verdict:   string(domain.VerdictBorderline),
			Action:    "decline",
			Result: &domain.EvaluationResult{
				CompositeRisk: 0.58,
				Verdict:       domain.VerdictBorderline,
				Reasons:       []string{"borderline_risk=0.58 >= 0.50"},
			},
		}, auditEventMeta{ChatTitle: "G", UserDisplayName: "U"}, false)
		if !strings.Contains(msg1, "原因: 综合风险偏高 0.58 ≥ 0.50（待定策略拒绝）\n") {
			t.Fatalf("expected borderline threshold reason, got:\n%s", msg1)
		}

		// Borderline triggered by suspicious overall_risk with composite < threshold
		msg2 := FormatAuditLogMessage(i18n.LocaleZhHans, store.AuditEntry{
			EventID:   eventID,
			EventType: store.AuditEventVerification,
			ChatID:    -1001,
			UserID:    14,
			Verdict:   string(domain.VerdictBorderline),
			Action:    "kick",
			Result: &domain.EvaluationResult{
				CompositeRisk:     0.32,
				OverallRiskChoice: "suspicious",
				Verdict:           domain.VerdictBorderline,
				Reasons:           []string{"borderline_risk=0.32 >= 0.50"},
			},
		}, auditEventMeta{ChatTitle: "G", UserDisplayName: "U"}, false)
		if !strings.Contains(msg2, "原因: 综合风险判定为可疑（待定策略拒绝）\n") {
			t.Fatalf("expected suspicious borderline reason, got:\n%s", msg2)
		}
		if strings.Contains(msg2, "0.32 ≥ 0.50") {
			t.Fatalf("must not render false inequality 0.32 >= 0.50:\n%s", msg2)
		}

		// Borderline with elevated avatar only in Reasons
		msg3 := FormatAuditLogMessage(i18n.LocaleZhHans, store.AuditEntry{
			EventID:   eventID,
			EventType: store.AuditEventVerification,
			ChatID:    -1001,
			UserID:    15,
			Verdict:   string(domain.VerdictBorderline),
			Action:    "mute",
			Result: &domain.EvaluationResult{
				AvatarRisk:    &domain.DimensionScore{Enabled: true, Score: 0.70},
				CompositeRisk: 0.55,
				Verdict:       domain.VerdictBorderline,
				Reasons:       []string{"avatar_risk=0.70 (elevated)"},
			},
		}, auditEventMeta{ChatTitle: "G", UserDisplayName: "U"}, false)
		if !strings.Contains(msg3, "原因: 头像异常风险偏高（0.70）；待定策略拒绝\n") {
			t.Fatalf("expected avatar + borderline policy reason, got:\n%s", msg3)
		}
	})

	t.Run("fail_closed_timeout_and_api_error", func(t *testing.T) {
		timeoutMsg := FormatAuditLogMessage(i18n.LocaleZhHans, store.AuditEntry{
			EventID:   eventID,
			EventType: store.AuditEventVerification,
			ChatID:    -1001,
			UserID:    16,
			Verdict:   string(FallbackReasonTimeout),
			Action:    "fail_closed_decline",
		}, auditEventMeta{ChatTitle: "G", UserDisplayName: "U"}, false)
		if !strings.Contains(timeoutMsg, "原因: 验证评估超时（按异常拦截策略拒绝）\n") {
			t.Fatalf("expected timeout fail-closed reason, got:\n%s", timeoutMsg)
		}

		errMsg := FormatAuditLogMessage(i18n.LocaleEN, store.AuditEntry{
			EventID:   eventID,
			EventType: store.AuditEventVerification,
			ChatID:    -1001,
			UserID:    17,
			Verdict:   string(FallbackReasonAPIError),
			Action:    "fail_closed_kick",
		}, auditEventMeta{ChatTitle: "G", UserDisplayName: "U"}, false)
		if !strings.Contains(errMsg, "Reason: Evaluation error (fail-closed)\n") {
			t.Fatalf("expected api error fail-closed reason, got:\n%s", errMsg)
		}
	})

	t.Run("non_rejection_and_non_verification_events_omit_reason_line", func(t *testing.T) {
		cases := []struct {
			name  string
			entry store.AuditEntry
		}{
			{
				name: "approved_with_custom_rules",
				entry: store.AuditEntry{
					EventID:   eventID,
					EventType: store.AuditEventVerification,
					ChatID:    -1001,
					UserID:    20,
					Verdict:   string(domain.VerdictApprove),
					Action:    "approve",
					Result: &domain.EvaluationResult{
						CompositeRisk: 0.15,
						Verdict:       domain.VerdictApprove,
						Reasons:       []string{"custom_rules=approve (conf=0.95)"},
					},
				},
			},
			{
				name: "borderline_routed_to_web_captcha",
				entry: store.AuditEntry{
					EventID:   eventID,
					EventType: store.AuditEventVerification,
					ChatID:    -1001,
					UserID:    21,
					Verdict:   string(domain.VerdictBorderline),
					Action:    "keep_pending",
					Result: &domain.EvaluationResult{
						CompositeRisk: 0.56,
						Verdict:       domain.VerdictBorderline,
						Reasons:       []string{"borderline_risk=0.56 >= 0.50"},
					},
				},
			},
			{
				name: "pending_resolved_captcha_reject_does_not_reuse_ai_borderline_reason",
				entry: store.AuditEntry{
					EventID:   eventID,
					EventType: store.AuditEventPendingResolved,
					ChatID:    -1001,
					UserID:    22,
					Verdict:   string(domain.VerdictReject),
					Action:    "decline_pending",
					Result: &domain.EvaluationResult{
						CompositeRisk: 0.56,
						Verdict:       domain.VerdictBorderline,
						Reasons:       []string{"borderline_risk=0.56 >= 0.50"},
					},
				},
			},
			{
				name: "fail_open_timeout",
				entry: store.AuditEntry{
					EventID:   eventID,
					EventType: store.AuditEventVerification,
					ChatID:    -1001,
					UserID:    23,
					Verdict:   string(FallbackReasonTimeout),
					Action:    "fail_open_approve",
				},
			},
		}
		for _, tc := range cases {
			msg := FormatAuditLogMessage(i18n.LocaleZhHans, tc.entry, auditEventMeta{ChatTitle: "G", UserDisplayName: "U"}, true)
			if strings.Contains(msg, "原因:") {
				t.Errorf("%s: unexpected reason line in:\n%s", tc.name, msg)
			}
		}
	})
}

func TestSetLogChannelCommand_AndNoMenuButton(t *testing.T) {
	mockTG := newAuditMockTG(t)
	svc, st := newAuditTestService(t, mockTG, false, false, nil)
	ctx := context.Background()

	const srcGroup = int64(-10010)
	const logCh1 = int64(-10020)
	const logCh2 = int64(-10030)
	const srcChannel = int64(-10040)
	const adminID = int64(500)

	mockTG.setChat(srcGroup, telego.ChatTypeSupergroup, "Source Group", "")
	mockTG.setChat(logCh1, telego.ChatTypeChannel, "Audit Log 1", "auditlog1")
	mockTG.setChat(logCh2, telego.ChatTypeSupergroup, "Audit Log 2", "")
	mockTG.setChat(srcChannel, telego.ChatTypeChannel, "Private Channel", "")
	mockTG.setChat(777, telego.ChatTypePrivate, "Private User", "")

	mockTG.setAdmin(srcGroup, adminID, true)
	mockTG.setAdmin(logCh1, adminID, true)
	mockTG.setAdmin(logCh2, adminID, true)
	mockTG.setAdmin(srcChannel, adminID, true)

	// No button in /settings menu.
	_, kb := svc.renderMenuPage(ctx, domain.DefaultGroupConfig(srcGroup, svc.cfg.GroupDefaults()), "home", true, i18n.LocaleZhHans)
	for _, row := range kb.InlineKeyboard {
		for _, btn := range row {
			if strings.Contains(btn.Text, "日志") || strings.Contains(btn.Text, "Log") || strings.Contains(btn.CallbackData, "log") {
				t.Fatalf("unexpected audit log button in settings menu: %+v", btn)
			}
		}
	}

	sendCmd := func(chatID int64, chatType, title string, fromID int64, senderChatID int64, text string) {
		msg := telego.Message{
			MessageID: 1,
			Chat:      telego.Chat{ID: chatID, Type: chatType, Title: title},
			Text:      text,
		}
		if fromID != 0 {
			msg.From = &telego.User{ID: fromID, FirstName: "Admin", LanguageCode: "zh-hans"}
		}
		if senderChatID != 0 {
			msg.SenderChat = &telego.Chat{ID: senderChatID, Type: chatType}
		}
		runWithTHContext(t, svc, func(thCtx *th.Context) {
			_ = svc.handleSetLogChannelCommand(thCtx, msg)
		})
	}

	// 1. Unset by default.
	sendCmd(srcGroup, telego.ChatTypeSupergroup, "Source Group", adminID, 0, "/setlogchannel")
	if msgs := mockTG.sendMessagesTo(srcGroup); len(msgs) != 1 || !strings.Contains(msgs[0], "未设置") {
		t.Fatalf("expected unset status reply, got %v", msgs)
	}

	// 2. Reject self-bind, private chat, non-admin target, anonymous admin, and failed probe send.
	mockTG.resetCalls()
	sendCmd(srcGroup, telego.ChatTypeSupergroup, "Source Group", adminID, 0, "/setlogchannel -10010")
	if msgs := mockTG.sendMessagesTo(srcGroup); len(msgs) != 1 || !strings.Contains(msgs[0], "当前聊天本身") {
		t.Fatalf("expected self-bind rejection, got %v", msgs)
	}

	mockTG.resetCalls()
	sendCmd(srcGroup, telego.ChatTypeSupergroup, "Source Group", adminID, 0, "/setlogchannel -10020")
	// Make caller non-admin on logCh2
	mockTG.setAdmin(logCh2, adminID, false)
	mockTG.resetCalls()
	sendCmd(srcGroup, telego.ChatTypeSupergroup, "Source Group", adminID, 0, "/setlogchannel -10030")
	if msgs := mockTG.sendMessagesTo(srcGroup); len(msgs) != 1 || !strings.Contains(msgs[0], "必须是目标日志") {
		t.Fatalf("expected non-admin target rejection, got %v", msgs)
	}
	mockTG.setAdmin(logCh2, adminID, true)
	svc.adminCacheMu.Lock()
	delete(svc.adminCache, adminCacheKey{chatID: logCh2, userID: adminID})
	svc.adminCacheMu.Unlock()

	mockTG.resetCalls()
	sendCmd(srcGroup, telego.ChatTypeSupergroup, "Source Group", 1087968824, srcGroup, "/setlogchannel -10030")
	if msgs := mockTG.sendMessagesTo(srcGroup); len(msgs) != 1 || !strings.Contains(msgs[0], "匿名管理员") {
		t.Fatalf("expected anonymous admin rejection, got %v", msgs)
	}

	mockTG.mu.Lock()
	mockTG.failSendTo[logCh2] = true
	mockTG.mu.Unlock()
	mockTG.resetCalls()
	sendCmd(srcGroup, telego.ChatTypeSupergroup, "Source Group", adminID, 0, "/setlogchannel -10030")
	if cfg, _, _ := st.Groups.Get(ctx, srcGroup); cfg.AuditLogChatID != logCh1 {
		t.Fatalf("failed probe must preserve previous binding %d, got %d", logCh1, cfg.AuditLogChatID)
	}
	mockTG.mu.Lock()
	mockTG.failSendTo[logCh2] = false
	mockTG.mu.Unlock()

	// 3. Rebind via @username / id notifies both new and old target chats.
	mockTG.resetCalls()
	sendCmd(srcGroup, telego.ChatTypeSupergroup, "Source Group", adminID, 0, "/setlogchannel -10030")
	if len(mockTG.sendMessagesTo(logCh2)) != 1 || !strings.Contains(mockTG.sendMessagesTo(logCh2)[0], "已绑定") {
		t.Fatalf("expected bound notice in logCh2, got %v", mockTG.sendMessagesTo(logCh2))
	}
	if len(mockTG.sendMessagesTo(logCh1)) != 1 || !strings.Contains(mockTG.sendMessagesTo(logCh1)[0], "已解绑") {
		t.Fatalf("expected unbound notice in logCh1, got %v", mockTG.sendMessagesTo(logCh1))
	}

	// 4. Bind via @username in DM-connected channel mode.
	_ = st.Connections.Set(ctx, store.AdminConnection{UserID: adminID, ChatID: srcChannel, ChatType: domain.ChatTypeChannel, ChatTitle: "Private Channel"})
	mockTG.resetCalls()
	sendCmd(adminID, telego.ChatTypePrivate, "", adminID, 0, "/setlogchannel @auditlog1")
	chCfg, found, _ := st.Groups.Get(ctx, srcChannel)
	if !found || chCfg.AuditLogChatID != logCh1 || chCfg.AuditLogChatUsername != "auditlog1" {
		t.Fatalf("expected DM channel bind to logCh1, found=%v cfg=%+v", found, chCfg)
	}

	// 5. Clear removes binding and notifies old target.
	mockTG.resetCalls()
	sendCmd(srcGroup, telego.ChatTypeSupergroup, "Source Group", adminID, 0, "/setlogchannel clear")
	if cfg, _, _ := st.Groups.Get(ctx, srcGroup); cfg.AuditLogChatID != 0 {
		t.Fatalf("expected cleared AuditLogChatID=0, got %d", cfg.AuditLogChatID)
	}
	if msgs := mockTG.sendMessagesTo(logCh2); len(msgs) != 1 || !strings.Contains(msgs[0], "已解绑") {
		t.Fatalf("expected unbound notice on clear, got %v", msgs)
	}
}

func TestAuditLogPush_EventsScopeAndExclusions(t *testing.T) {
	mockTG := newAuditMockTG(t)
	mode := "reject"
	svc, st := newAuditTestService(t, mockTG, true, true, func() string { return mode })
	ctx := context.Background()

	const srcGroup = int64(-100100)
	const logChat = int64(-100200)
	const adminID = int64(900)
	mockTG.setChat(srcGroup, telego.ChatTypeSupergroup, "Main Group", "")
	mockTG.setChat(logChat, telego.ChatTypeChannel, "Audit Channel", "auditch")
	mockTG.setAdmin(srcGroup, adminID, true)
	mockTG.setAdmin(logChat, adminID, true)

	gCfg := domain.DefaultGroupConfig(srcGroup, svc.cfg.GroupDefaults())
	gCfg.Mode = domain.ModeJoinRequest
	gCfg.AuditLogChatID = logChat
	gCfg.AuditLogChatTitle = "Audit Channel"
	if err := st.Groups.Save(ctx, gCfg); err != nil {
		t.Fatalf("save group: %v", err)
	}

	// 1. AI reject pushes with <blockquote expandable> and UUIDv7; no provider/model/latency.
	runWithTHContext(t, svc, func(thCtx *th.Context) {
		_ = svc.handleChatJoinRequest(thCtx, telego.ChatJoinRequest{
			Chat:       telego.Chat{ID: srcGroup, Type: telego.ChatTypeSupergroup, Title: "Main Group"},
			From:       telego.User{ID: 101, FirstName: "Spammer", Username: "spam_bot"},
			UserChatID: 1010,
		})
	})
	svc.waitAuditIdle()
	msgs := mockTG.sendMessagesTo(logChat)
	if len(msgs) != 1 {
		t.Fatalf("expected 1 audit push for AI reject, got %d (%v)", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0], "原因: 广告/骚扰 0.95 ≥ 0.75") || !strings.Contains(msgs[0], "<blockquote expandable>") || !strings.Contains(msgs[0], "事件编号:") {
		t.Fatalf("missing direct rejection reason, score block, or event id:\n%s", msgs[0])
	}
	if strings.Index(msgs[0], "原因:") > strings.Index(msgs[0], "<blockquote expandable>") {
		t.Fatalf("expected direct rejection reason outside score block:\n%s", msgs[0])
	}
	if strings.Contains(msgs[0], "gemini") || strings.Contains(msgs[0], "gemini-decision-2") {
		t.Fatalf("audit push leaked provider/model:\n%s", msgs[0])
	}

	// 2. Excluded events: /mode config change, my_chat_member, and RecordCaptchaExhausted must NOT push.
	mockTG.resetCalls()
	runWithTHContext(t, svc, func(thCtx *th.Context) {
		_ = svc.handleModeCommand(thCtx, telego.Message{
			MessageID: 2,
			Chat:      telego.Chat{ID: srcGroup, Type: telego.ChatTypeSupergroup, Title: "Main Group"},
			From:      &telego.User{ID: adminID, FirstName: "Admin"},
			Text:      "/mode join_request",
		})
		_ = svc.handleMyChatMember(thCtx, telego.ChatMemberUpdated{
			Chat:          telego.Chat{ID: srcGroup, Type: telego.ChatTypeSupergroup, Title: "Main Group"},
			From:          telego.User{ID: adminID, FirstName: "Admin"},
			OldChatMember: &telego.ChatMemberAdministrator{Status: telego.MemberStatusAdministrator},
			NewChatMember: &telego.ChatMemberMember{Status: telego.MemberStatusMember},
		})
	})
	svc.RecordCaptchaExhausted(srcGroup, 101)
	svc.waitAuditIdle()
	if len(mockTG.sendMessagesTo(logChat)) != 0 {
		t.Fatalf("excluded events must not push to audit log, got %v", mockTG.sendMessagesTo(logChat))
	}

	// 3. direct_captcha entry writes DB with UUID but does NOT push; ResolvePending DOES push with user name.
	mockTG.resetCalls()
	gCfg.ForceCaptcha = true
	_ = st.Groups.Save(ctx, gCfg)
	runWithTHContext(t, svc, func(thCtx *th.Context) {
		_ = svc.handleChatJoinRequest(thCtx, telego.ChatJoinRequest{
			Chat:       telego.Chat{ID: srcGroup, Type: telego.ChatTypeSupergroup, Title: "Main Group"},
			From:       telego.User{ID: 202, FirstName: "Carol", Username: "carol_u"},
			UserChatID: 2020,
		})
	})
	svc.waitAuditIdle()
	if len(mockTG.sendMessagesTo(logChat)) != 0 {
		t.Fatalf("direct_captcha entry should not push audit log, got %v", mockTG.sendMessagesTo(logChat))
	}
	if err := svc.ResolvePending(ctx, srcGroup, 202, true, "wc:ref1"); err != nil {
		t.Fatalf("ResolvePending: %v", err)
	}
	svc.waitAuditIdle()
	if msgs := mockTG.sendMessagesTo(logChat); len(msgs) != 1 || !strings.Contains(msgs[0], "Carol") || !strings.Contains(msgs[0], "@carol_u") {
		t.Fatalf("expected captcha resolution audit with user name, got %v", msgs)
	}

	// 4. Rate limit temp-ban pushes.
	gCfg.ForceCaptcha = false
	svc.rateLimiter = newUserRateLimiter(config.RateLimitConfig{
		Window:      10 * time.Minute,
		MaxAttempts: intPtr(1),
		Cooldown:    durPtr(0),
		BanDuration: durPtr(time.Hour),
	})
	_ = st.Groups.Save(ctx, gCfg)
	mockTG.resetCalls()
	mode = "approve"
	reqRL := telego.ChatJoinRequest{
		Chat:       telego.Chat{ID: srcGroup, Type: telego.ChatTypeSupergroup, Title: "Main Group"},
		From:       telego.User{ID: 303, FirstName: "Flooder", Username: "flood_u"},
		UserChatID: 3030,
	}
	runWithTHContext(t, svc, func(thCtx *th.Context) {
		_ = svc.handleChatJoinRequest(thCtx, reqRL) // attempt 1 (allowed)
		_ = svc.handleChatJoinRequest(thCtx, reqRL) // attempt 2 (temp ban!)
	})
	svc.waitAuditIdle()
	rlMsgs := mockTG.sendMessagesTo(logChat)
	if len(rlMsgs) != 2 || !strings.Contains(rlMsgs[1], "触发限流保护") || !strings.Contains(rlMsgs[1], "1小时") {
		t.Fatalf("expected approve + rate limit temp ban push, got %v", rlMsgs)
	}

	// 5. Admin invite bypass in post_join pushes admin manual action.
	gCfg.Mode = domain.ModePostJoin
	_ = st.Groups.Save(ctx, gCfg)
	mockTG.resetCalls()
	runWithTHContext(t, svc, func(thCtx *th.Context) {
		_ = svc.handleChatMember(thCtx, telego.ChatMemberUpdated{
			Chat:          telego.Chat{ID: srcGroup, Type: telego.ChatTypeSupergroup, Title: "Main Group"},
			From:          telego.User{ID: adminID, FirstName: "Boss", Username: "boss"},
			OldChatMember: &telego.ChatMemberLeft{Status: telego.MemberStatusLeft},
			NewChatMember: &telego.ChatMemberMember{Status: telego.MemberStatusMember, User: telego.User{ID: 404, FirstName: "Guest"}},
		})
	})
	svc.waitAuditIdle()
	if msgs := mockTG.sendMessagesTo(logChat); len(msgs) != 1 || !strings.Contains(msgs[0], "管理员手动操作") || !strings.Contains(msgs[0], "Boss") || !strings.Contains(msgs[0], "Guest") {
		t.Fatalf("expected admin invite bypass push, got %v", msgs)
	}

	// 6. Audit send failure (403) does not block normal join_request approval.
	gCfg.Mode = domain.ModeJoinRequest
	_ = st.Groups.Save(ctx, gCfg)
	mockTG.mu.Lock()
	mockTG.failSendTo[logChat] = true
	mockTG.mu.Unlock()
	mockTG.resetCalls()
	runWithTHContext(t, svc, func(thCtx *th.Context) {
		_ = svc.handleChatJoinRequest(thCtx, telego.ChatJoinRequest{
			Chat:       telego.Chat{ID: srcGroup, Type: telego.ChatTypeSupergroup, Title: "Main Group"},
			From:       telego.User{ID: 505, FirstName: "Dave"},
			UserChatID: 5050,
		})
	})
	svc.waitAuditIdle()
	mockTG.mu.Lock()
	approved := 0
	for _, c := range mockTG.calls {
		if c.method == "approveChatJoinRequest" {
			approved++
		}
	}
	mockTG.mu.Unlock()
	if approved != 1 {
		t.Fatalf("expected join approval to succeed even when audit send fails, got %d", approved)
	}
}

func intPtr(v int) *int                { return &v }
func durPtr(v time.Duration) *time.Duration { return &v }
