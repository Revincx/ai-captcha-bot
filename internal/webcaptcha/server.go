package webcaptcha

import (
	"context"
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

//go:embed web/verify.html
var verifyPageHTML []byte

const (
	maxRequestBodyBytes = 16 * 1024
	defaultIPRateLimit  = 30
	defaultIPRateWindow = time.Minute
	pollAfterMillis     = 1200

	htmlCSP = "default-src 'none'; " +
		"script-src 'self' 'unsafe-inline' https://telegram.org https://challenges.cloudflare.com; " +
		"style-src 'self' 'unsafe-inline'; " +
		"frame-src https://challenges.cloudflare.com; " +
		"connect-src 'self' https://challenges.cloudflare.com; " +
		"img-src 'self' data:; " +
		"base-uri 'none'; form-action 'none'; " +
		"frame-ancestors https://web.telegram.org https://webk.telegram.org https://webz.telegram.org https://*.telegram.org"
)

// PendingResolver is the narrow interface implemented by *bot.Service.
type PendingResolver interface {
	ResolvePending(ctx context.Context, chatID, userID int64, approve bool, externalRef string) error
	GetGroupTitle(ctx context.Context, chatID int64) string
	GetGroupBotLanguage(ctx context.Context, chatID int64) string
}

// ChatTypeProvider is an optional interface implemented by *bot.Service to report
// whether a pending verification targets a group or a channel.
type ChatTypeProvider interface {
	GetChatType(ctx context.Context, chatID int64) string
}

// CaptchaExhaustionObserver is an optional interface implemented by *bot.Service
// to extend rejection cooldown when a user exhausts Web Captcha attempts.
type CaptchaExhaustionObserver interface {
	RecordCaptchaExhausted(chatID, userID int64)
}

// Server serves the Telegram Mini App verification page and Turnstile verification API.
type Server struct {
	cfg         config.WebCaptchaConfig
	botToken    string
	pendingRepo *store.PendingRepo
	resolver    PendingResolver
	turnstile   *TurnstileVerifier
	limiter     *ipRateLimiter
	attempts    *attemptTracker
	verifyLocks verifyKeyedMutex
	nowFn       func() time.Time
	logger      *slog.Logger
	handler     http.Handler
}

// NewServer constructs a Web Captcha HTTP/TLS Server.
func NewServer(
	cfg config.WebCaptchaConfig,
	botToken string,
	pendingRepo *store.PendingRepo,
	resolver PendingResolver,
	logger *slog.Logger,
) (*Server, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if pendingRepo == nil {
		return nil, errors.New("pending repo is required")
	}
	if resolver == nil {
		return nil, errors.New("pending resolver is required")
	}
	if strings.TrimSpace(botToken) == "" {
		return nil, errors.New("bot token is required")
	}

	s := &Server{
		cfg:         cfg,
		botToken:    botToken,
		pendingRepo: pendingRepo,
		resolver:    resolver,
		turnstile: NewTurnstileVerifier(
			cfg.Turnstile.VerifyURL,
			cfg.Turnstile.SecretKey,
			cfg.Turnstile.ExpectedHostname,
			cfg.Turnstile.SkipHostnameCheck,
			cfg.Turnstile.Timeout,
			nil,
		),
		limiter:  newIPRateLimiter(defaultIPRateLimit, defaultIPRateWindow),
		attempts: newAttemptTracker(),
		nowFn:    func() time.Time { return time.Now().UTC() },
		logger:   logger,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /", s.handleVerifyPage)
	mux.HandleFunc("GET /verify", s.handleVerifyPage)
	mux.HandleFunc("POST /api/session", s.handleSession)
	mux.HandleFunc("POST /api/verify", s.handleVerify)
	s.handler = s.withSecurityHeaders(mux)
	return s, nil
}

// Handler returns the HTTP handler (useful for httptest).
func (s *Server) Handler() http.Handler {
	return s.handler
}

// Start binds the TCP listener immediately, serves HTTP or TLS, and shuts down cleanly when ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("web captcha listen %q: %w", s.cfg.ListenAddr, err)
	}

	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	if s.cfg.TLS.Enabled {
		srv.TLSConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
		}
	}

	errCh := make(chan error, 1)
	go func() {
		if s.cfg.TLS.Enabled {
			s.logger.Info("web captcha HTTPS server listening", "addr", ln.Addr().String(), "public_url", s.cfg.PublicURL)
			errCh <- srv.ServeTLS(ln, s.cfg.TLS.CertFile, s.cfg.TLS.KeyFile)
		} else {
			s.logger.Info("web captcha HTTP server listening", "addr", ln.Addr().String(), "public_url", s.cfg.PublicURL)
			errCh <- srv.Serve(ln)
		}
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		if serveErr := <-errCh; serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}
		return nil
	case serveErr := <-errCh:
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return fmt.Errorf("web captcha server: %w", serveErr)
		}
		return nil
	}
}

func (s *Server) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store, no-cache, must-revalidate")
		if s.cfg.TLS.Enabled {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		if r.Method == http.MethodGet && (r.URL.Path == "/" || r.URL.Path == "/verify") {
			h.Set("Content-Security-Policy", htmlCSP)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleVerifyPage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(verifyPageHTML)
}

type sessionRequest struct {
	Token        string `json:"token"`
	InitData     string `json:"init_data"`
	ExternalAuth string `json:"external_auth,omitempty"`
}

type sessionResponse struct {
	State         string `json:"state"`
	SiteKey       string `json:"site_key,omitempty"`
	Action        string `json:"action,omitempty"`
	ExternalToken string `json:"external_token,omitempty"`
	GroupTitle    string `json:"group_title,omitempty"`
	ChatType      string `json:"chat_type,omitempty"`
	Mode          string `json:"mode,omitempty"`
	Locale        string `json:"locale,omitempty"`
	ExpiresAt     int64  `json:"expires_at,omitempty"`
	RemainingSec  int64  `json:"remaining_sec,omitempty"`
	AttemptsLeft  *int   `json:"attempts_left,omitempty"`
	PollAfterMs   int    `json:"poll_after_ms,omitempty"`
	Code          string `json:"code,omitempty"`
}

type verifyRequest struct {
	Token               string `json:"token"`
	InitData            string `json:"init_data"`
	ExternalAuth        string `json:"external_auth,omitempty"`
	CFTurnstileResponse string `json:"cf_turnstile_response"`
}

type verifyResponse struct {
	OK           bool   `json:"ok"`
	State        string `json:"state,omitempty"`
	Mode         string `json:"mode,omitempty"`
	Code         string `json:"code,omitempty"`
	Terminal     *bool  `json:"terminal,omitempty"`
	AttemptsLeft *int   `json:"attempts_left,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	now := s.nowFn()
	ip := s.clientIP(r)
	if !s.limiter.allow(ip, now) {
		writeJSON(w, http.StatusTooManyRequests, sessionResponse{Code: "rate_limited"})
		return
	}

	var req sessionRequest
	if err := decodeJSONLimited(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, sessionResponse{Code: "bad_request"})
		return
	}

	initData, ref, isExternal, statusCode, errCode, authErr := s.authenticateRequest(req.Token, req.InitData, req.ExternalAuth, now)
	if statusCode != 0 {
		if errCode == "invalid_init_data" {
			s.logger.WarnContext(r.Context(), "web captcha auth rejected", "endpoint", "session", "ip", ip, "err", authErr)
		} else {
			s.logger.WarnContext(r.Context(), "web captcha token check failed", "endpoint", "session", "code", errCode)
		}
		writeJSON(w, statusCode, sessionResponse{Code: errCode})
		return
	}

	pending, found, err := s.pendingRepo.GetByExternalRef(r.Context(), ref)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "lookup pending by external_ref failed", "external_ref", ref, "err", err)
		writeJSON(w, http.StatusInternalServerError, sessionResponse{Code: "internal_error"})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, sessionResponse{Code: "not_found"})
		return
	}

	if !s.checkIdentityBinding(initData, pending) {
		s.logger.WarnContext(r.Context(), "web captcha identity mismatch blocked",
			"endpoint", "session",
			"external_ref", ref,
			"pending_user_id", pending.UserID,
			"init_user_id", initData.User.ID,
			"chat_id", pending.ChatID,
			"ip", ip,
		)
		writeJSON(w, http.StatusForbidden, sessionResponse{Code: "user_mismatch"})
		return
	}

	loc := string(i18n.ResolveLocale(s.resolver.GetGroupBotLanguage(r.Context(), pending.ChatID), initData.User.LanguageCode))
	groupTitle := s.resolver.GetGroupTitle(r.Context(), pending.ChatID)
	chatType := ""
	if ctp, ok := s.resolver.(ChatTypeProvider); ok {
		chatType = ctp.GetChatType(r.Context(), pending.ChatID)
	}

	resp := sessionResponse{
		GroupTitle: groupTitle,
		ChatType:   chatType,
		Mode:       string(pending.Mode),
		Locale:     loc,
	}

	switch pending.Status {
	case store.PendingStatusEvaluating:
		if isExpired(pending, now) {
			resp.State = "expired"
		} else {
			resp.State = "evaluating"
			resp.PollAfterMs = pollAfterMillis
		}
	case store.PendingStatusApproved:
		resp.State = "approved"
	case store.PendingStatusRejected:
		resp.State = "rejected"
	case store.PendingStatusClosed:
		resp.State = "handled"
	case store.PendingStatusExpired:
		resp.State = "expired"
	case store.PendingStatusActive:
		if isExpired(pending, now) {
			resp.State = "expired"
			break
		}
		left := s.cfg.MaxAttempts - s.attempts.count(attemptKeyForPending(pending), now)
		if left < 0 {
			left = 0
		}
		resp.State = "challenge"
		resp.SiteKey = s.cfg.Turnstile.SiteKey
		resp.Action = ExpectedAction
		resp.AttemptsLeft = &left
		if !isExternal {
			extExp := pending.ExpiresAt.Unix()
			if pending.ExpiresAt.IsZero() {
				ttl := s.cfg.ChallengeTTL
				if s.cfg.InitDataMaxAge > ttl {
					ttl = s.cfg.InitDataMaxAge
				}
				if ttl < 5*time.Minute {
					ttl = 5 * time.Minute
				}
				extExp = now.Add(ttl).Unix()
			}
			extTok, extErr := IssueExternalAuth(s.botToken, ExternalAuthPayload{
				Ref:          ref,
				UserID:       pending.UserID,
				QueryID:      pending.QueryID,
				LanguageCode: initData.User.LanguageCode,
				ExpiresAt:    extExp,
			})
			if extErr != nil {
				s.logger.WarnContext(r.Context(), "issue external auth token failed", "external_ref", ref, "err", extErr)
			} else {
				resp.ExternalToken = extTok
			}
		}
		if !pending.ExpiresAt.IsZero() {
			resp.ExpiresAt = pending.ExpiresAt.Unix()
			rem := int64(pending.ExpiresAt.Sub(now).Seconds())
			if rem < 0 {
				rem = 0
			}
			resp.RemainingSec = rem
		}
	default:
		resp.State = "expired"
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	now := s.nowFn()
	ip := s.clientIP(r)
	if !s.limiter.allow(ip, now) {
		writeJSON(w, http.StatusTooManyRequests, verifyResponse{OK: false, Code: "rate_limited"})
		return
	}

	var req verifyRequest
	if err := decodeJSONLimited(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, verifyResponse{OK: false, Code: "bad_request"})
		return
	}

	initData, ref, _, statusCode, errCode, authErr := s.authenticateRequest(req.Token, req.InitData, req.ExternalAuth, now)
	if statusCode != 0 {
		if errCode == "invalid_init_data" {
			s.logger.WarnContext(r.Context(), "web captcha auth rejected", "endpoint", "verify", "ip", ip, "err", authErr)
		} else {
			s.logger.WarnContext(r.Context(), "web captcha token check failed", "endpoint", "verify", "code", errCode)
		}
		writeJSON(w, statusCode, verifyResponse{OK: false, Code: errCode})
		return
	}

	pending, found, err := s.pendingRepo.GetByExternalRef(r.Context(), ref)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "lookup pending by external_ref failed", "external_ref", ref, "err", err)
		writeJSON(w, http.StatusInternalServerError, verifyResponse{OK: false, Code: "internal_error"})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, verifyResponse{OK: false, Code: "not_found"})
		return
	}

	if !s.checkIdentityBinding(initData, pending) {
		s.logger.WarnContext(r.Context(), "web captcha identity mismatch blocked",
			"endpoint", "verify",
			"external_ref", ref,
			"pending_user_id", pending.UserID,
			"init_user_id", initData.User.ID,
			"chat_id", pending.ChatID,
			"ip", ip,
		)
		writeJSON(w, http.StatusForbidden, verifyResponse{OK: false, Code: "user_mismatch"})
		return
	}

	unlock := s.lockPending(pending.ID)
	defer unlock()

	// Re-read inside lock to prevent concurrent double-resolution or replay races.
	pending, found, err = s.pendingRepo.GetByExternalRef(r.Context(), ref)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, verifyResponse{OK: false, Code: "internal_error"})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, verifyResponse{OK: false, Code: "not_found"})
		return
	}
	if !s.checkIdentityBinding(initData, pending) {
		writeJSON(w, http.StatusForbidden, verifyResponse{OK: false, Code: "user_mismatch"})
		return
	}

	switch pending.Status {
	case store.PendingStatusActive:
		if isExpired(pending, now) {
			writeJSON(w, http.StatusGone, verifyResponse{OK: false, State: "expired", Code: "expired"})
			return
		}
	case store.PendingStatusApproved:
		writeJSON(w, http.StatusConflict, verifyResponse{OK: false, State: "approved", Code: "already_resolved"})
		return
	case store.PendingStatusRejected:
		writeJSON(w, http.StatusConflict, verifyResponse{OK: false, State: "rejected", Code: "already_resolved"})
		return
	case store.PendingStatusClosed:
		writeJSON(w, http.StatusConflict, verifyResponse{OK: false, State: "handled", Code: ResolveCodeRequestAlreadyHandled})
		return
	case store.PendingStatusEvaluating:
		writeJSON(w, http.StatusConflict, verifyResponse{OK: false, State: "evaluating", Code: "not_ready"})
		return
	default:
		writeJSON(w, http.StatusGone, verifyResponse{OK: false, State: "expired", Code: "expired"})
		return
	}

	attemptKey := attemptKeyForPending(pending)
	if s.attempts.count(attemptKey, now) >= s.cfg.MaxAttempts {
		zero := 0
		writeJSON(w, http.StatusTooManyRequests, verifyResponse{OK: false, Code: "too_many_attempts", AttemptsLeft: &zero})
		return
	}

	attemptTTL := s.cfg.ChallengeTTL + time.Minute
	if attemptTTL < 10*time.Minute {
		attemptTTL = 10 * time.Minute
	}
	if !pending.ExpiresAt.IsZero() {
		if d := pending.ExpiresAt.Sub(now) + time.Minute; d > attemptTTL {
			attemptTTL = d
		}
	}

	if _, err := s.turnstile.Verify(r.Context(), req.CFTurnstileResponse, ip, ""); err != nil {
		used := s.attempts.increment(attemptKey, attemptTTL, now)
		left := s.cfg.MaxAttempts - used
		if left < 0 {
			left = 0
		}
		s.logger.WarnContext(r.Context(), "turnstile verification failed",
			"external_ref", ref,
			"chat_id", pending.ChatID,
			"user_id", pending.UserID,
			"attempts_used", used,
			"attempts_left", left,
			"err", err,
		)
		code := http.StatusBadRequest
		errKey := "turnstile_failed"
		if left == 0 {
			code = http.StatusTooManyRequests
			errKey = "too_many_attempts"
			if obs, ok := s.resolver.(CaptchaExhaustionObserver); ok {
				obs.RecordCaptchaExhausted(pending.ChatID, pending.UserID)
			}
		}
		writeJSON(w, code, verifyResponse{OK: false, Code: errKey, AttemptsLeft: &left})
		return
	}

	if err := s.resolver.ResolvePending(r.Context(), pending.ChatID, pending.UserID, true, pending.ExternalRef); err != nil {
		var rerr *ResolveError
		if errors.As(err, &rerr) {
			if rerr.Code == ResolveCodeAlreadyApproved {
				s.attempts.clear(attemptKey)
				s.logger.InfoContext(r.Context(), "web captcha already approved by admin",
					"external_ref", ref,
					"chat_id", pending.ChatID,
					"user_id", pending.UserID,
					"mode", string(pending.Mode),
				)
				writeJSON(w, http.StatusOK, verifyResponse{
					OK:    true,
					State: "approved",
					Mode:  string(pending.Mode),
					Code:  ResolveCodeAlreadyApproved,
				})
				return
			}
			s.logger.WarnContext(r.Context(), "resolve pending after turnstile pass failed (classified)",
				"external_ref", ref,
				"chat_id", pending.ChatID,
				"user_id", pending.UserID,
				"code", rerr.Code,
				"state", rerr.State,
				"terminal", rerr.Terminal,
				"err", err,
			)
			if rerr.Terminal {
				s.attempts.clear(attemptKey)
				httpStatus := http.StatusBadGateway
				switch rerr.Code {
				case ResolveCodeRequestAlreadyHandled, ResolveCodeAlreadyRejected, ResolveCodeUserNotInChat, ResolveCodeTelegramLimit:
					httpStatus = http.StatusConflict
				}
				state := rerr.State
				if state == "" {
					state = "resolve_error"
				}
				writeJSON(w, httpStatus, verifyResponse{
					OK:       false,
					State:    state,
					Code:     rerr.Code,
					Terminal: boolPtr(true),
				})
				return
			}
			writeJSON(w, http.StatusBadGateway, verifyResponse{
				OK:       false,
				State:    "resolve_error",
				Code:     ResolveCodeTransient,
				Terminal: boolPtr(false),
			})
			return
		}
		s.logger.ErrorContext(r.Context(), "resolve pending after turnstile pass failed",
			"external_ref", ref,
			"chat_id", pending.ChatID,
			"user_id", pending.UserID,
			"err", err,
		)
		writeJSON(w, http.StatusBadGateway, verifyResponse{
			OK:       false,
			State:    "resolve_error",
			Code:     ResolveCodeFailed,
			Terminal: boolPtr(true),
		})
		return
	}

	s.attempts.clear(attemptKey)
	s.logger.InfoContext(r.Context(), "web captcha verification succeeded",
		"external_ref", ref,
		"chat_id", pending.ChatID,
		"user_id", pending.UserID,
		"mode", string(pending.Mode),
	)
	writeJSON(w, http.StatusOK, verifyResponse{OK: true, State: "approved", Mode: string(pending.Mode)})
}

func (s *Server) authenticateRequest(reqToken, rawInitData, rawExternalAuth string, now time.Time) (initData *InitData, ref string, isExternal bool, httpStatus int, errCode string, err error) {
	rawInitData = strings.TrimSpace(rawInitData)
	rawExternalAuth = strings.TrimSpace(rawExternalAuth)
	if rawInitData != "" {
		initData, err = ValidateInitData(rawInitData, s.botToken, now, s.cfg.InitDataMaxAge)
		if err != nil {
			return nil, "", false, http.StatusUnauthorized, "invalid_init_data", err
		}
		ref, httpStatus, errCode = s.resolveTokenRef(reqToken, initData)
		if httpStatus != 0 {
			return nil, "", false, httpStatus, errCode, nil
		}
		return initData, ref, false, 0, "", nil
	}
	if rawExternalAuth != "" {
		hashed, ok := HashToken(reqToken)
		if !ok {
			return nil, "", true, http.StatusBadRequest, "invalid_token", nil
		}
		initData, err = ValidateExternalAuth(rawExternalAuth, s.botToken, hashed, now)
		if errors.Is(err, ErrExternalAuthTokenMismatch) {
			return nil, "", true, http.StatusForbidden, "token_mismatch", err
		}
		if err != nil {
			return nil, "", true, http.StatusUnauthorized, "invalid_init_data", err
		}
		return initData, hashed, true, 0, "", nil
	}
	return nil, "", false, http.StatusUnauthorized, "invalid_init_data", ErrInitDataEmpty
}

func (s *Server) resolveTokenRef(reqToken string, initData *InitData) (ref string, httpStatus int, errCode string) {
	reqToken = strings.TrimSpace(reqToken)
	startParam := strings.TrimSpace(initData.StartParam)
	if startParam != "" && reqToken != "" && startParam != reqToken {
		return "", http.StatusForbidden, "token_mismatch"
	}
	effective := startParam
	if effective == "" {
		effective = reqToken
	}
	hashed, ok := HashToken(effective)
	if !ok {
		return "", http.StatusBadRequest, "invalid_token"
	}
	return hashed, 0, ""
}

func (s *Server) checkIdentityBinding(initData *InitData, pending *store.PendingVerification) bool {
	if initData.User.ID != pending.UserID {
		return false
	}
	if pending.QueryID != "" && initData.ChatJoinRequestQueryID != "" && pending.QueryID != initData.ChatJoinRequestQueryID {
		return false
	}
	return true
}

func attemptKeyForPending(p *store.PendingVerification) string {
	if p == nil {
		return ""
	}
	if p.ID != "" {
		return p.ID
	}
	return fmt.Sprintf("%d:%d:%s", p.ChatID, p.UserID, p.Mode)
}

func (s *Server) lockPending(id string) func() {
	return s.verifyLocks.Lock(id)
}

func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxyHeaders {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			if net.ParseIP(cf) != nil {
				return cf
			}
		}
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if net.ParseIP(first) != nil {
				return first
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func isExpired(p *store.PendingVerification, now time.Time) bool {
	return !p.ExpiresAt.IsZero() && !now.Before(p.ExpiresAt)
}

func decodeJSONLimited(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing data")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
