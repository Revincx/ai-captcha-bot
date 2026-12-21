package webcaptcha

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

func signInitData(botToken string, fields map[string]string) string {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var check strings.Builder
	q := url.Values{}
	for i, k := range keys {
		if i > 0 {
			check.WriteByte('\n')
		}
		check.WriteString(k)
		check.WriteByte('=')
		check.WriteString(fields[k])
		q.Set(k, fields[k])
	}

	secretMAC := hmac.New(sha256.New, []byte("WebAppData"))
	secretMAC.Write([]byte(botToken))
	checkMAC := hmac.New(sha256.New, secretMAC.Sum(nil))
	checkMAC.Write([]byte(check.String()))
	q.Set("hash", hex.EncodeToString(checkMAC.Sum(nil)))
	return q.Encode()
}

func makeUserJSON(id int64, isBot bool, lang string) string {
	b, _ := json.Marshal(TelegramUser{
		ID:           id,
		IsBot:        isBot,
		FirstName:    "Alice",
		Username:     "alice",
		LanguageCode: lang,
	})
	return string(b)
}

func TestTokenHelpers(t *testing.T) {
	raw, ref, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if len(raw) != 43 || !strings.HasPrefix(ref, ExternalRefPrefix) {
		t.Fatalf("unexpected token/ref: len=%d ref=%q", len(raw), ref)
	}
	gotRef, ok := HashToken(raw)
	if !ok || gotRef != ref {
		t.Fatalf("HashToken mismatch: ok=%v got=%q want=%q", ok, gotRef, ref)
	}
	if _, ok := HashToken("short"); ok {
		t.Fatal("short token should be rejected")
	}
	if _, ok := HashToken(strings.Repeat("!", 43)); ok {
		t.Fatal("illegal charset token should be rejected")
	}
	if got := BuildVerifyURL("https://cap.example.com/", raw); !strings.HasPrefix(got, "https://cap.example.com/verify?token=") {
		t.Fatalf("unexpected verify url: %q", got)
	}
	if got := BuildStartAppURL("@my_bot", "", raw); got != "https://t.me/my_bot?startapp="+raw {
		t.Fatalf("unexpected main miniapp startapp url: %q", got)
	}
	if got := BuildStartAppURL("my_bot", "verify", raw); got != "https://t.me/my_bot/verify?startapp="+raw {
		t.Fatalf("unexpected named miniapp startapp url: %q", got)
	}
}

func TestServer_SessionReturnsChatTypeChannel(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	botToken := "987654:test_bot_token"

	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	rawToken, extRef, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if err := st.Pending.Upsert(context.Background(), store.PendingVerification{
		ID:          "-100555:42:join_request",
		ChatID:      -100555,
		UserID:      42,
		Mode:        domain.ModeJoinRequest,
		Reason:      "borderline",
		Status:      store.PendingStatusActive,
		ExternalRef: extRef,
		ExpiresAt:   now.Add(5 * time.Minute),
	}); err != nil {
		t.Fatalf("Upsert pending: %v", err)
	}

	res := &fakeResolver{
		pendingRepo: st.Pending,
		groupTitle:  "My Channel",
		groupLang:   "zh-hans",
		chatType:    domain.ChatTypeChannel,
	}
	cfg := config.WebCaptchaConfig{
		Enabled:        true,
		ListenAddr:     "127.0.0.1:0",
		PublicURL:      "https://cap.example.com",
		ChallengeTTL:   5 * time.Minute,
		InitDataMaxAge: 5 * time.Minute,
		OnTimeout:      config.WebCaptchaOnTimeoutReject,
		MaxAttempts:    3,
		Turnstile: config.TurnstileConfig{
			SiteKey:   "site_test",
			SecretKey: "secret_test",
		},
	}
	srv, err := NewServer(cfg, botToken, st.Pending, res, slog.Default())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.nowFn = func() time.Time { return now }

	initData := signInitData(botToken, map[string]string{
		"auth_date":   strconv.FormatInt(now.Unix(), 10),
		"user":        makeUserJSON(42, false, "zh-CN"),
		"start_param": rawToken,
	})
	code, body, _ := postAPI(t, srv.Handler(), "/api/session", map[string]string{
		"token":     rawToken,
		"init_data": initData,
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%+v", code, body)
	}
	if body["chat_type"] != domain.ChatTypeChannel || body["group_title"] != "My Channel" {
		t.Fatalf("expected chat_type=channel and group_title='My Channel', got %+v", body)
	}
}

func TestValidateInitData(t *testing.T) {
	now := time.Unix(1700000100, 0).UTC()
	token := "123456:ABCDEF_test_token"

	valid := signInitData(token, map[string]string{
		"auth_date":                  strconv.FormatInt(now.Add(-30*time.Second).Unix(), 10),
		"user":                       makeUserJSON(42, false, "zh-CN"),
		"signature":                  "ed25519_sig_preserved",
		"start_param":                "abc123",
		"chat_join_request_query_id": "jrq_1",
	})
	parsed, err := ValidateInitData(valid, token, now, 5*time.Minute)
	if err != nil {
		t.Fatalf("expected valid initData, got err: %v", err)
	}
	if parsed.User.ID != 42 || parsed.StartParam != "abc123" || parsed.ChatJoinRequestQueryID != "jrq_1" {
		t.Fatalf("unexpected parsed initData: %+v", parsed)
	}

	// Wrong bot token
	if _, err := ValidateInitData(valid, "other:token", now, 5*time.Minute); err == nil {
		t.Fatal("expected error for wrong bot token")
	}

	// Tampered field
	tampered := strings.Replace(valid, "abc123", "evil99", 1)
	if _, err := ValidateInitData(tampered, token, now, 5*time.Minute); err == nil {
		t.Fatal("expected error for tampered initData")
	}

	// Duplicate parameter pollution
	if _, err := ValidateInitData(valid+"&start_param=evil", token, now, 5*time.Minute); err == nil {
		t.Fatal("expected error for duplicate key")
	}

	// Expired auth_date
	expired := signInitData(token, map[string]string{
		"auth_date": strconv.FormatInt(now.Add(-10*time.Minute).Unix(), 10),
		"user":      makeUserJSON(42, false, "en"),
	})
	if _, err := ValidateInitData(expired, token, now, 5*time.Minute); err == nil {
		t.Fatal("expected error for expired auth_date")
	}

	// Future clock skew
	future := signInitData(token, map[string]string{
		"auth_date": strconv.FormatInt(now.Add(5*time.Minute).Unix(), 10),
		"user":      makeUserJSON(42, false, "en"),
	})
	if _, err := ValidateInitData(future, token, now, 5*time.Minute); err == nil {
		t.Fatal("expected error for future auth_date")
	}

	// Bot account rejected
	botUser := signInitData(token, map[string]string{
		"auth_date": strconv.FormatInt(now.Unix(), 10),
		"user":      makeUserJSON(99, true, "en"),
	})
	if _, err := ValidateInitData(botUser, token, now, 5*time.Minute); err == nil {
		t.Fatal("expected error for bot user")
	}
}

func TestTurnstileVerifier(t *testing.T) {
	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("ParseForm: %v", err)
		}
		if r.FormValue("secret") != "sec" {
			t.Errorf("missing secret")
		}
		var res TurnstileResult
		switch mode.Load() {
		case 0:
			res = TurnstileResult{Success: true, Hostname: "cap.example.com", Action: ExpectedAction}
		case 1:
			res = TurnstileResult{Success: false, ErrorCodes: []string{"invalid-input-response"}}
		case 2:
			res = TurnstileResult{Success: true, Hostname: "evil.example.com", Action: ExpectedAction}
		case 3:
			res = TurnstileResult{Success: true, Hostname: "cap.example.com", Action: "other_action"}
		}
		_ = json.NewEncoder(w).Encode(res)
	}))
	defer srv.Close()

	v := NewTurnstileVerifier(srv.URL, "sec", "cap.example.com", false, 5*time.Second, srv.Client())
	if _, err := v.Verify(context.Background(), "tok", "1.2.3.4", ""); err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	mode.Store(1)
	if _, err := v.Verify(context.Background(), "tok", "1.2.3.4", ""); err == nil {
		t.Fatal("expected failure for invalid response")
	}
	mode.Store(2)
	if _, err := v.Verify(context.Background(), "tok", "1.2.3.4", ""); err == nil {
		t.Fatal("expected failure for hostname mismatch")
	}
	mode.Store(3)
	if _, err := v.Verify(context.Background(), "tok", "1.2.3.4", ""); err == nil {
		t.Fatal("expected failure for action mismatch")
	}
	vSkip := NewTurnstileVerifier(srv.URL, "sec", "cap.example.com", true, 5*time.Second, srv.Client())
	if _, err := vSkip.Verify(context.Background(), "tok", "1.2.3.4", ""); err != nil {
		t.Fatalf("expected skip_hostname_check to pass, got %v", err)
	}
}

type fakeResolver struct {
	mu            sync.Mutex
	pendingRepo   *store.PendingRepo
	resolvedCalls int
	lastApprove   bool
	lastRef       string
	groupTitle    string
	groupLang     string
	chatType      string
}

func (f *fakeResolver) ResolvePending(ctx context.Context, chatID, userID int64, approve bool, externalRef string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok, err := f.pendingRepo.GetActive(ctx, chatID, userID)
	if err != nil {
		return err
	}
	if !ok {
		return context.DeadlineExceeded
	}
	status := store.PendingStatusRejected
	if approve {
		status = store.PendingStatusApproved
	}
	okTrans, err := f.pendingRepo.TransitionStatus(ctx, p.ID, store.PendingStatusActive, status, externalRef)
	if err != nil {
		return err
	}
	if okTrans {
		f.resolvedCalls++
		f.lastApprove = approve
		f.lastRef = externalRef
	}
	return nil
}

func (f *fakeResolver) GetGroupTitle(_ context.Context, _ int64) string       { return f.groupTitle }
func (f *fakeResolver) GetGroupBotLanguage(_ context.Context, _ int64) string { return f.groupLang }
func (f *fakeResolver) GetChatType(_ context.Context, _ int64) string         { return f.chatType }

func postAPI(t *testing.T, handler http.Handler, path string, payload any) (int, map[string]any, http.Header) {
	t.Helper()
	b, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.10:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, rec.Header()
}

func TestServer_SecurityStatesRetryAndConcurrency(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	botToken := "987654:test_bot_token"

	var cfPass atomic.Bool
	cfPass.Store(true)
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		res := TurnstileResult{
			Success:  cfPass.Load(),
			Hostname: "cap.example.com",
			Action:   ExpectedAction,
		}
		if !res.Success {
			res.ErrorCodes = []string{"invalid-input-response"}
		}
		_ = json.NewEncoder(w).Encode(res)
	}))
	defer cfSrv.Close()

	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	res := &fakeResolver{pendingRepo: st.Pending, groupTitle: "Test Group", groupLang: "zh-hans"}
	cfg := config.WebCaptchaConfig{
		Enabled:        true,
		ListenAddr:     "127.0.0.1:0",
		PublicURL:      "https://cap.example.com",
		ChallengeTTL:   5 * time.Minute,
		InitDataMaxAge: 5 * time.Minute,
		OnTimeout:      config.WebCaptchaOnTimeoutReject,
		MaxAttempts:    2,
		Turnstile: config.TurnstileConfig{
			SiteKey:          "site_test",
			SecretKey:        "secret_test",
			VerifyURL:        cfSrv.URL,
			Timeout:          5 * time.Second,
			ExpectedHostname: "cap.example.com",
		},
	}

	srv, err := NewServer(cfg, botToken, st.Pending, res, slog.Default())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.nowFn = func() time.Time { return now }
	srv.limiter = newIPRateLimiter(1000, time.Minute)

	// Security headers on HTML page (must allow Telegram Web iframe, no X-Frame-Options: DENY).
	reqPage := httptest.NewRequest(http.MethodGet, "/verify?token=abc", nil)
	recPage := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recPage, reqPage)
	if recPage.Code != http.StatusOK {
		t.Fatalf("GET /verify status=%d", recPage.Code)
	}
	if recPage.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("missing Referrer-Policy: no-referrer")
	}
	if recPage.Header().Get("X-Frame-Options") != "" {
		t.Fatalf("must not set X-Frame-Options, got %q", recPage.Header().Get("X-Frame-Options"))
	}
	if !strings.Contains(recPage.Header().Get("Content-Security-Policy"), "frame-ancestors") {
		t.Fatalf("missing frame-ancestors in CSP")
	}

	rawTok, ref, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	userInit := signInitData(botToken, map[string]string{
		"auth_date":                  strconv.FormatInt(now.Unix(), 10),
		"user":                       makeUserJSON(100, false, "en"),
		"chat_join_request_query_id": "jrq_100",
	})
	otherInit := signInitData(botToken, map[string]string{
		"auth_date": strconv.FormatInt(now.Unix(), 10),
		"user":      makeUserJSON(200, false, "en"),
	})

	// 1. Guard Bot evaluating state.
	_ = st.Pending.Upsert(context.Background(), store.PendingVerification{
		ID:          "-1001:100:join_request",
		ChatID:      -1001,
		UserID:      100,
		QueryID:     "jrq_100",
		Mode:        domain.ModeJoinRequest,
		Reason:      "evaluating",
		Status:      store.PendingStatusEvaluating,
		ExternalRef: ref,
		ExpiresAt:   now.Add(5 * time.Minute),
	})
	code, body, _ := postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: rawTok, InitData: userInit})
	if code != http.StatusOK || body["state"] != "evaluating" {
		t.Fatalf("expected evaluating, got code=%d body=%v", code, body)
	}

	// Cross-user hijack blocked (403).
	code, _, _ = postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: rawTok, InitData: otherInit})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-user session, got %d", code)
	}
	code, _, _ = postAPI(t, srv.Handler(), "/api/verify", verifyRequest{Token: rawTok, InitData: otherInit, CFTurnstileResponse: "ok"})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-user verify, got %d", code)
	}

	// Guard Bot query_id mismatch blocked (403).
	wrongQueryInit := signInitData(botToken, map[string]string{
		"auth_date":                  strconv.FormatInt(now.Unix(), 10),
		"user":                       makeUserJSON(100, false, "en"),
		"chat_join_request_query_id": "jrq_other",
	})
	code, _, _ = postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: rawTok, InitData: wrongQueryInit})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for query_id mismatch, got %d", code)
	}

	// start_param mismatch blocked (403).
	startMismatchInit := signInitData(botToken, map[string]string{
		"auth_date":   strconv.FormatInt(now.Unix(), 10),
		"user":        makeUserJSON(100, false, "en"),
		"start_param": strings.Repeat("a", 43),
	})
	code, _, _ = postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: rawTok, InitData: startMismatchInit})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for start_param mismatch, got %d", code)
	}

	// Verify rejected while still evaluating.
	code, _, _ = postAPI(t, srv.Handler(), "/api/verify", verifyRequest{Token: rawTok, InitData: userInit, CFTurnstileResponse: "ok"})
	if code != http.StatusConflict {
		t.Fatalf("expected 409 while evaluating, got %d", code)
	}

	// 2. Transition to challenge state.
	_, _ = st.Pending.TransitionStatus(context.Background(), "-1001:100:join_request", store.PendingStatusEvaluating, store.PendingStatusActive, ref)
	code, body, _ = postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: rawTok, InitData: userInit})
	if code != http.StatusOK || body["state"] != "challenge" || body["site_key"] != "site_test" {
		t.Fatalf("expected challenge, got code=%d body=%v", code, body)
	}

	// Turnstile retry & max attempts lockout.
	cfPass.Store(false)
	code, body, _ = postAPI(t, srv.Handler(), "/api/verify", verifyRequest{Token: rawTok, InitData: userInit, CFTurnstileResponse: "bad1"})
	if code != http.StatusBadRequest || body["attempts_left"] != float64(1) {
		t.Fatalf("expected 400 with 1 attempt left, got code=%d body=%v", code, body)
	}
	code, body, _ = postAPI(t, srv.Handler(), "/api/verify", verifyRequest{Token: rawTok, InitData: userInit, CFTurnstileResponse: "bad2"})
	if code != http.StatusTooManyRequests || body["attempts_left"] != float64(0) {
		t.Fatalf("expected 429 on exhausted attempts, got code=%d body=%v", code, body)
	}

	// 3. Concurrent valid verification with fresh token resolves exactly once.
	rawTok2, ref2, _ := GenerateToken()
	_ = st.Pending.Upsert(context.Background(), store.PendingVerification{
		ID:          "-1001:100:post_join",
		ChatID:      -1001,
		UserID:      100,
		Mode:        domain.ModePostJoin,
		Reason:      "borderline",
		Status:      store.PendingStatusActive,
		ExternalRef: ref2,
		ExpiresAt:   now.Add(5 * time.Minute),
	})
	cfPass.Store(true)
	var wg sync.WaitGroup
	codes := make([]int, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c, _, _ := postAPI(t, srv.Handler(), "/api/verify", verifyRequest{
				Token:               rawTok2,
				InitData:            userInit,
				CFTurnstileResponse: "good",
			})
			codes[idx] = c
		}(i)
	}
	wg.Wait()

	okCount := 0
	conflictCount := 0
	for _, c := range codes {
		if c == http.StatusOK {
			okCount++
		} else if c == http.StatusConflict {
			conflictCount++
		}
	}
	if okCount != 1 || conflictCount != 4 || res.resolvedCalls != 1 {
		t.Fatalf("expected 1 OK & 4 Conflict & 1 resolve, got ok=%d conflict=%d resolved=%d codes=%v", okCount, conflictCount, res.resolvedCalls, codes)
	}

	// Approved session returns state=approved without Turnstile site_key.
	code, body, _ = postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: rawTok2, InitData: userInit})
	if code != http.StatusOK || body["state"] != "approved" || body["site_key"] != nil {
		t.Fatalf("expected approved without site_key, got code=%d body=%v", code, body)
	}
}

func TestServer_StartsWithTLS(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	writeSelfSignedCert(t, certPath, keyPath)

	// Find a free port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find free port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	cfg := config.WebCaptchaConfig{
		Enabled:        true,
		ListenAddr:     addr,
		PublicURL:      "https://localhost",
		ChallengeTTL:   5 * time.Minute,
		InitDataMaxAge: 5 * time.Minute,
		OnTimeout:      config.WebCaptchaOnTimeoutReject,
		MaxAttempts:    5,
		TLS:            config.WebTLSConfig{Enabled: true, CertFile: certPath, KeyFile: keyPath},
		Turnstile:      config.TurnstileConfig{SiteKey: "s", SecretKey: "k", VerifyURL: "https://example.com"},
	}
	srv, err := NewServer(cfg, "123:tok", st.Pending, &fakeResolver{pendingRepo: st.Pending}, slog.Default())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Start(ctx) }()

	client := &http.Client{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		Timeout:   2 * time.Second,
	}
	var resp *http.Response
	for i := 0; i < 20; i++ {
		resp, err = client.Get("https://" + addr + "/healthz")
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("TLS healthz request failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Strict-Transport-Security") == "" {
		t.Fatalf("unexpected TLS response: status=%d hsts=%q", resp.StatusCode, resp.Header.Get("Strict-Transport-Security"))
	}
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("server shutdown error: %v", err)
	}
}

func writeSelfSignedCert(t *testing.T, certPath, keyPath string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	certOut := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyOut := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certPath, certOut, 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := os.WriteFile(keyPath, keyOut, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
}
