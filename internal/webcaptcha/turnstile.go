package webcaptcha

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// ExpectedAction binds Turnstile widgets to this verification flow server-side.
	ExpectedAction       = "telegram_join_verify"
	maxTurnstileTokenLen = 2048
	maxSiteVerifyRespLen = 16 * 1024
)

// TurnstileResult represents a decoded Cloudflare Turnstile siteverify response.
type TurnstileResult struct {
	Success     bool     `json:"success"`
	ChallengeTS string   `json:"challenge_ts"`
	Hostname    string   `json:"hostname"`
	ErrorCodes  []string `json:"error-codes"`
	Action      string   `json:"action"`
	CData       string   `json:"cdata"`
}

// TurnstileVerifier validates Turnstile response tokens against Cloudflare's server-side API.
type TurnstileVerifier struct {
	httpClient        *http.Client
	verifyURL         string
	secretKey         string
	expectedHostname  string
	skipHostnameCheck bool
	expectedAction    string
}

// NewTurnstileVerifier constructs a TurnstileVerifier.
func NewTurnstileVerifier(verifyURL, secretKey, expectedHostname string, skipHostnameCheck bool, timeout time.Duration, client *http.Client) *TurnstileVerifier {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	return &TurnstileVerifier{
		httpClient:        client,
		verifyURL:         verifyURL,
		secretKey:         secretKey,
		expectedHostname:  strings.TrimSpace(expectedHostname),
		skipHostnameCheck: skipHostnameCheck,
		expectedAction:    ExpectedAction,
	}
}

// Verify checks a user's Turnstile token server-side and enforces hostname/action bindings.
func (v *TurnstileVerifier) Verify(ctx context.Context, responseToken, remoteIP, idempotencyKey string) (*TurnstileResult, error) {
	responseToken = strings.TrimSpace(responseToken)
	if responseToken == "" || len(responseToken) > maxTurnstileTokenLen {
		return nil, fmt.Errorf("turnstile token is missing or invalid")
	}

	form := url.Values{}
	form.Set("secret", v.secretKey)
	form.Set("response", responseToken)
	if remoteIP != "" {
		form.Set("remoteip", remoteIP)
	}
	if idempotencyKey != "" {
		form.Set("idempotency_key", idempotencyKey)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.verifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("build siteverify request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := v.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("siteverify request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("siteverify returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSiteVerifyRespLen))
	if err != nil {
		return nil, fmt.Errorf("read siteverify response: %w", err)
	}

	var res TurnstileResult
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, fmt.Errorf("decode siteverify response: %w", err)
	}
	if !res.Success {
		return &res, fmt.Errorf("turnstile verification rejected: %s", strings.Join(res.ErrorCodes, ","))
	}
	if !v.skipHostnameCheck {
		if v.expectedHostname != "" && !strings.EqualFold(strings.TrimSpace(res.Hostname), v.expectedHostname) {
			return &res, fmt.Errorf("turnstile hostname mismatch: got %q, expected %q", res.Hostname, v.expectedHostname)
		}
		if v.expectedAction != "" && res.Action != v.expectedAction {
			return &res, fmt.Errorf("turnstile action mismatch: got %q, expected %q", res.Action, v.expectedAction)
		}
	}
	return &res, nil
}
