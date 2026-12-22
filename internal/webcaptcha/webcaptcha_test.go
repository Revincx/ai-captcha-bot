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
	nextErr       error
	groupTitle    string
	groupLang     string
	chatType      string
}

func (f *fakeResolver) ResolvePending(ctx context.Context, chatID, userID int64, approve bool, externalRef string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.nextErr != nil {
		err := f.nextErr
		f.nextErr = nil
		return err
	}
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

func TestServer_ClosedStatusAndClassifiedResolveErrors(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	botToken := "987654:test_bot_token"

	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(TurnstileResult{
			Success:  true,
			Hostname: "cap.example.com",
			Action:   ExpectedAction,
		})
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
		MaxAttempts:    3,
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

	userInit := signInitData(botToken, map[string]string{
		"auth_date": strconv.FormatInt(now.Unix(), 10),
		"user":      makeUserJSON(100, false, "zh-CN"),
	})

	// 1. Closed status -> /api/session returns state=handled, /api/verify returns 409 handled.
	rawClosed, refClosed, _ := GenerateToken()
	_ = st.Pending.Upsert(context.Background(), store.PendingVerification{
		ID: "-1001:100:join_request", ChatID: -1001, UserID: 100,
		Mode: domain.ModeJoinRequest, Status: store.PendingStatusClosed,
		ExternalRef: refClosed, ExpiresAt: now.Add(5 * time.Minute),
	})
	code, body, _ := postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: rawClosed, InitData: userInit})
	if code != http.StatusOK || body["state"] != "handled" {
		t.Fatalf("expected 200 state=handled for closed pending, got code=%d body=%v", code, body)
	}
	code, body, _ = postAPI(t, srv.Handler(), "/api/verify", verifyRequest{Token: rawClosed, InitData: userInit, CFTurnstileResponse: "ok"})
	if code != http.StatusConflict || body["state"] != "handled" || body["code"] != ResolveCodeRequestAlreadyHandled {
		t.Fatalf("expected 409 handled for closed verify, got code=%d body=%v", code, body)
	}

	// 2. Classified ResolveError mappings & attempt clearing on terminal errors.
	cases := []struct {
		name         string
		resolveErr   *ResolveError
		wantStatus   int
		wantOK       bool
		wantState    string
		wantCode     string
		wantTermSet  bool
		wantTerminal bool
		wantCleared  bool
	}{
		{
			name:        "already_approved",
			resolveErr:  &ResolveError{Code: ResolveCodeAlreadyApproved, State: "approved", Terminal: true},
			wantStatus:  http.StatusOK,
			wantOK:      true,
			wantState:   "approved",
			wantCode:    ResolveCodeAlreadyApproved,
			wantCleared: true,
		},
		{
			name:         "request_already_handled",
			resolveErr:   &ResolveError{Code: ResolveCodeRequestAlreadyHandled, State: "handled", Terminal: true},
			wantStatus:   http.StatusConflict,
			wantOK:       false,
			wantState:    "handled",
			wantCode:     ResolveCodeRequestAlreadyHandled,
			wantTermSet:  true,
			wantTerminal: true,
			wantCleared:  true,
		},
		{
			name:         "already_rejected",
			resolveErr:   &ResolveError{Code: ResolveCodeAlreadyRejected, State: "rejected", Terminal: true},
			wantStatus:   http.StatusConflict,
			wantOK:       false,
			wantState:    "rejected",
			wantCode:     ResolveCodeAlreadyRejected,
			wantTermSet:  true,
			wantTerminal: true,
			wantCleared:  true,
		},
		{
			name:         "user_not_in_chat",
			resolveErr:   &ResolveError{Code: ResolveCodeUserNotInChat, State: "handled", Terminal: true},
			wantStatus:   http.StatusConflict,
			wantOK:       false,
			wantState:    "handled",
			wantCode:     ResolveCodeUserNotInChat,
			wantTermSet:  true,
			wantTerminal: true,
			wantCleared:  true,
		},
		{
			name:         "bot_permission_denied",
			resolveErr:   &ResolveError{Code: ResolveCodeBotPermissionDenied, State: "resolve_error", Terminal: true},
			wantStatus:   http.StatusBadGateway,
			wantOK:       false,
			wantState:    "resolve_error",
			wantCode:     ResolveCodeBotPermissionDenied,
			wantTermSet:  true,
			wantTerminal: true,
			wantCleared:  true,
		},
		{
			name:         "telegram_limit",
			resolveErr:   &ResolveError{Code: ResolveCodeTelegramLimit, State: "resolve_error", Terminal: true},
			wantStatus:   http.StatusConflict,
			wantOK:       false,
			wantState:    "resolve_error",
			wantCode:     ResolveCodeTelegramLimit,
			wantTermSet:  true,
			wantTerminal: true,
			wantCleared:  true,
		},
		{
			name:         "resolve_transient",
			resolveErr:   &ResolveError{Code: ResolveCodeTransient, State: "resolve_error", Terminal: false},
			wantStatus:   http.StatusBadGateway,
			wantOK:       false,
			wantState:    "resolve_error",
			wantCode:     ResolveCodeTransient,
			wantTermSet:  true,
			wantTerminal: false,
			wantCleared:  false,
		},
		{
			name:         "resolve_failed",
			resolveErr:   &ResolveError{Code: ResolveCodeFailed, State: "resolve_error", Terminal: true},
			wantStatus:   http.StatusBadGateway,
			wantOK:       false,
			wantState:    "resolve_error",
			wantCode:     ResolveCodeFailed,
			wantTermSet:  true,
			wantTerminal: true,
			wantCleared:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rawTok, ref, _ := GenerateToken()
			const pendingID = "-1001:100:join_request"
			_ = st.Pending.Upsert(context.Background(), store.PendingVerification{
				ID: pendingID, ChatID: -1001, UserID: 100,
				Mode: domain.ModeJoinRequest, Status: store.PendingStatusActive,
				ExternalRef: ref, ExpiresAt: now.Add(5 * time.Minute),
			})
			srv.attempts.increment(pendingID, time.Minute, now)
			res.nextErr = tc.resolveErr

			gotStatus, gotBody, _ := postAPI(t, srv.Handler(), "/api/verify", verifyRequest{
				Token: rawTok, InitData: userInit, CFTurnstileResponse: "ok",
			})
			if gotStatus != tc.wantStatus {
				t.Fatalf("status=%d want=%d body=%v", gotStatus, tc.wantStatus, gotBody)
			}
			if gotBody["ok"] != tc.wantOK || gotBody["state"] != tc.wantState || gotBody["code"] != tc.wantCode {
				t.Fatalf("unexpected body=%v want ok=%v state=%q code=%q", gotBody, tc.wantOK, tc.wantState, tc.wantCode)
			}
			if tc.wantTermSet {
				if term, ok := gotBody["terminal"].(bool); !ok || term != tc.wantTerminal {
					t.Fatalf("unexpected terminal=%v want=%v body=%v", gotBody["terminal"], tc.wantTerminal, gotBody)
				}
			}
			cnt := srv.attempts.count(pendingID, now)
			if tc.wantCleared && cnt != 0 {
				t.Fatalf("expected attempts cleared on terminal result, got %d", cnt)
			}
			if !tc.wantCleared && cnt == 0 {
				t.Fatalf("expected attempts preserved on non-terminal result")
			}
		})
	}

	// 3. Sanity check: verify.html must not auto-reset Turnstile on resolve_failed.
	page := string(verifyPageHTML)
	if strings.Contains(page, `data.code === "resolve_failed" ? t.resolveFail : t.turnstileFail`) {
		t.Fatal("verify.html still contains old resolve_failed resetWidget branch")
	}
	if !strings.Contains(page, `request_already_handled`) || !strings.Contains(page, `resolve_transient`) {
		t.Fatal("verify.html missing classified resolve error handlers")
	}
}

func TestExternalAuthHandoff_SessionAndVerifyFlow(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	botToken := "987654:test_bot_token"

	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(TurnstileResult{
			Success:  true,
			Hostname: "cap.example.com",
			Action:   ExpectedAction,
		})
	}))
	defer cfSrv.Close()

	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	res := &fakeResolver{pendingRepo: st.Pending, groupTitle: "Desktop Group", groupLang: "zh-hans"}
	cfg := config.WebCaptchaConfig{
		Enabled:        true,
		ListenAddr:     "127.0.0.1:0",
		PublicURL:      "https://cap.example.com",
		ChallengeTTL:   5 * time.Minute,
		InitDataMaxAge: 5 * time.Minute,
		OnTimeout:      config.WebCaptchaOnTimeoutReject,
		MaxAttempts:    3,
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

	rawTok, ref, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	_ = st.Pending.Upsert(context.Background(), store.PendingVerification{
		ID:          "-1001:555:join_request",
		ChatID:      -1001,
		UserID:      555,
		QueryID:     "jrq_555",
		Mode:        domain.ModeJoinRequest,
		Reason:      "borderline",
		Status:      store.PendingStatusActive,
		ExternalRef: ref,
		ExpiresAt:   now.Add(5 * time.Minute),
	})

	userInit := signInitData(botToken, map[string]string{
		"auth_date":                  strconv.FormatInt(now.Unix(), 10),
		"user":                       makeUserJSON(555, false, "zh-CN"),
		"chat_join_request_query_id": "jrq_555",
	})

	// 1. Telegram /api/session returns external_token on challenge state.
	code, body, _ := postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: rawTok, InitData: userInit})
	if code != http.StatusOK || body["state"] != "challenge" {
		t.Fatalf("expected 200 challenge, got code=%d body=%v", code, body)
	}
	extTok, ok := body["external_token"].(string)
	if !ok || extTok == "" {
		t.Fatalf("expected non-empty external_token, got %v", body["external_token"])
	}

	// 2. External browser /api/session with external_auth (no init_data) succeeds and does NOT re-issue external_token.
	code, body, _ = postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: rawTok, ExternalAuth: extTok})
	if code != http.StatusOK || body["state"] != "challenge" || body["site_key"] != "site_test" {
		t.Fatalf("expected external session 200 challenge, got code=%d body=%v", code, body)
	}
	if _, hasExt := body["external_token"]; hasExt {
		t.Fatalf("external session must not re-issue external_token, got %v", body["external_token"])
	}

	// 3. Security negative cases.
	// 3a. Neither init_data nor external_auth -> 401.
	code, _, _ = postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: rawTok})
	if code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with no auth, got %d", code)
	}
	// 3b. Tampered signature -> 401.
	code, _, _ = postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: rawTok, ExternalAuth: extTok + "x"})
	if code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for tampered external_auth, got %d", code)
	}
	// 3c. Expired external_auth -> 401.
	expiredExt, err := IssueExternalAuth(botToken, ExternalAuthPayload{
		Ref: ref, UserID: 555, QueryID: "jrq_555", LanguageCode: "zh-CN", ExpiresAt: now.Add(-time.Second).Unix(),
	})
	if err != nil {
		t.Fatalf("IssueExternalAuth expired: %v", err)
	}
	code, _, _ = postAPI(t, srv.Handler(), "/api/verify", verifyRequest{Token: rawTok, ExternalAuth: expiredExt, CFTurnstileResponse: "ok"})
	if code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired external_auth, got %d", code)
	}
	// 3d. Paired with a different token -> 403 token_mismatch.
	otherTok, _, _ := GenerateToken()
	code, body, _ = postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: otherTok, ExternalAuth: extTok})
	if code != http.StatusForbidden || body["code"] != "token_mismatch" {
		t.Fatalf("expected 403 token_mismatch, got code=%d body=%v", code, body)
	}
	// 3e. Wrong user ID -> 403 user_mismatch.
	wrongUserExt, _ := IssueExternalAuth(botToken, ExternalAuthPayload{
		Ref: ref, UserID: 999, QueryID: "jrq_555", ExpiresAt: now.Add(5 * time.Minute).Unix(),
	})
	code, body, _ = postAPI(t, srv.Handler(), "/api/verify", verifyRequest{Token: rawTok, ExternalAuth: wrongUserExt, CFTurnstileResponse: "ok"})
	if code != http.StatusForbidden || body["code"] != "user_mismatch" {
		t.Fatalf("expected 403 user_mismatch for wrong uid, got code=%d body=%v", code, body)
	}
	// 3f. Wrong query_id -> 403 user_mismatch.
	wrongQueryExt, _ := IssueExternalAuth(botToken, ExternalAuthPayload{
		Ref: ref, UserID: 555, QueryID: "jrq_wrong", ExpiresAt: now.Add(5 * time.Minute).Unix(),
	})
	code, body, _ = postAPI(t, srv.Handler(), "/api/verify", verifyRequest{Token: rawTok, ExternalAuth: wrongQueryExt, CFTurnstileResponse: "ok"})
	if code != http.StatusForbidden || body["code"] != "user_mismatch" {
		t.Fatalf("expected 403 user_mismatch for wrong query_id, got code=%d body=%v", code, body)
	}

	// 4. External browser /api/verify succeeds and resolves pending once.
	code, body, _ = postAPI(t, srv.Handler(), "/api/verify", verifyRequest{
		Token: rawTok, ExternalAuth: extTok, CFTurnstileResponse: "ok",
	})
	if code != http.StatusOK || body["ok"] != true || body["state"] != "approved" {
		t.Fatalf("expected external verify 200 approved, got code=%d body=%v", code, body)
	}
	if res.resolvedCalls != 1 {
		t.Fatalf("expected 1 resolve call, got %d", res.resolvedCalls)
	}

	// 5. Non-challenge state (approved) must not include external_token.
	code, body, _ = postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: rawTok, InitData: userInit})
	if code != http.StatusOK || body["state"] != "approved" {
		t.Fatalf("expected approved state, got code=%d body=%v", code, body)
	}
	if _, hasExt := body["external_token"]; hasExt {
		t.Fatalf("approved session must not include external_token, got %v", body["external_token"])
	}

	// 6. Sanity check verify.html contains desktop openLink fallback hooks.
	page := string(verifyPageHTML)
	for _, needle := range []string{"tg.openLink", `"tdesktop"`, "STUCK_HINT_DELAY_MS", "external_auth", "externalOpenBtn"} {
		if !strings.Contains(page, needle) {
			t.Fatalf("verify.html missing expected external-browser hook %q", needle)
		}
	}
}

type exhaustionObserverResolver struct {
	*fakeResolver
	mu       sync.Mutex
	observed []struct{ chatID, userID int64 }
}

func (r *exhaustionObserverResolver) RecordCaptchaExhausted(chatID, userID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.observed = append(r.observed, struct{ chatID, userID int64 }{chatID: chatID, userID: userID})
}

func TestServer_AttemptsPersistAcrossRegeneratedExternalRef(t *testing.T) {
	const botToken = "123456:TEST_TOKEN_EXHAUST"
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":false,"error-codes":["invalid-input-response"]}`))
	}))
	defer cfSrv.Close()

	st, err := store.NewSQLite(":memory:")
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	defer st.Close()

	res := &exhaustionObserverResolver{fakeResolver: &fakeResolver{pendingRepo: st.Pending, groupTitle: "Retry Group", groupLang: "en"}}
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

	userInit := signInitData(botToken, map[string]string{
		"auth_date": strconv.FormatInt(now.Unix(), 10),
		"user":      makeUserJSON(303, false, "en"),
	})

	// Token 1 fails once -> 1 attempt left.
	rawTok1, ref1, _ := GenerateToken()
	_ = st.Pending.Upsert(context.Background(), store.PendingVerification{
		ID:          "-1001:303:join_request",
		ChatID:      -1001,
		UserID:      303,
		Mode:        domain.ModeJoinRequest,
		Reason:      "borderline",
		Status:      store.PendingStatusActive,
		ExternalRef: ref1,
		ExpiresAt:   now.Add(5 * time.Minute),
	})
	code, body, _ := postAPI(t, srv.Handler(), "/api/verify", verifyRequest{
		Token: rawTok1, InitData: userInit, CFTurnstileResponse: "bad1",
	})
	if code != http.StatusBadRequest || body["attempts_left"] != float64(1) {
		t.Fatalf("expected 400 with 1 attempt left on token 1, got code=%d body=%v", code, body)
	}

	// Re-apply replaces external_ref on same pending ID; remaining attempt count MUST carry over!
	rawTok2, ref2, _ := GenerateToken()
	_ = st.Pending.Upsert(context.Background(), store.PendingVerification{
		ID:          "-1001:303:join_request",
		ChatID:      -1001,
		UserID:      303,
		Mode:        domain.ModeJoinRequest,
		Reason:      "borderline",
		Status:      store.PendingStatusActive,
		ExternalRef: ref2,
		ExpiresAt:   now.Add(5 * time.Minute),
	})
	code, body, _ = postAPI(t, srv.Handler(), "/api/session", sessionRequest{Token: rawTok2, InitData: userInit})
	if code != http.StatusOK || body["attempts_left"] != float64(1) {
		t.Fatalf("expected attempts_left=1 carried over to regenerated token, got code=%d body=%v", code, body)
	}

	// Second failure exhausts attempts and notifies CaptchaExhaustionObserver.
	code, body, _ = postAPI(t, srv.Handler(), "/api/verify", verifyRequest{
		Token: rawTok2, InitData: userInit, CFTurnstileResponse: "bad2",
	})
	if code != http.StatusTooManyRequests || body["attempts_left"] != float64(0) {
		t.Fatalf("expected 429 exhausted on token 2, got code=%d body=%v", code, body)
	}
	res.mu.Lock()
	defer res.mu.Unlock()
	if len(res.observed) != 1 || res.observed[0].chatID != -1001 || res.observed[0].userID != 303 {
		t.Fatalf("expected exhaustion observer notified for (-1001, 303), got %+v", res.observed)
	}
}
