package webcaptcha

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	externalAuthKeyLabel = "WebCaptchaExternalAuth"
	maxExternalAuthLen   = 1024
)

var (
	ErrExternalAuthInvalid       = errors.New("external_auth is invalid")
	ErrExternalAuthExpired       = errors.New("external_auth has expired")
	ErrExternalAuthTokenMismatch = errors.New("external_auth does not match token")
)

// ExternalAuthPayload is the signed claim set used when a Telegram Desktop Mini App user
// hands off verification to an external browser where Telegram.WebApp.initData is unavailable.
type ExternalAuthPayload struct {
	Ref          string `json:"ref"`
	UserID       int64  `json:"uid"`
	QueryID      string `json:"qid,omitempty"`
	LanguageCode string `json:"lang,omitempty"`
	ExpiresAt    int64  `json:"exp"`
}

func deriveExternalAuthKey(botToken string) []byte {
	mac := hmac.New(sha256.New, []byte(externalAuthKeyLabel))
	mac.Write([]byte(botToken))
	return mac.Sum(nil)
}

func signExternalAuthPayload(botToken, payloadB64 string) []byte {
	mac := hmac.New(sha256.New, deriveExternalAuthKey(botToken))
	mac.Write([]byte(payloadB64))
	return mac.Sum(nil)
}

// IssueExternalAuth signs a short-lived external-browser handoff token bound to a single
// pending verification ref and Telegram user identity.
func IssueExternalAuth(botToken string, payload ExternalAuthPayload) (string, error) {
	if strings.TrimSpace(botToken) == "" {
		return "", errors.New("bot token is empty")
	}
	if payload.Ref == "" || payload.UserID <= 0 || payload.ExpiresAt <= 0 {
		return "", ErrExternalAuthInvalid
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	sigB64 := base64.RawURLEncoding.EncodeToString(signExternalAuthPayload(botToken, payloadB64))
	return payloadB64 + "." + sigB64, nil
}

// ValidateExternalAuth verifies an external-browser handoff token, checks expiry and
// token-ref binding, and returns an equivalent InitData struct for identity checks.
func ValidateExternalAuth(rawToken, botToken, expectedRef string, now time.Time) (*InitData, error) {
	if strings.TrimSpace(botToken) == "" {
		return nil, errors.New("bot token is empty")
	}
	if rawToken == "" || len(rawToken) > maxExternalAuthLen {
		return nil, ErrExternalAuthInvalid
	}
	parts := strings.Split(rawToken, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, ErrExternalAuthInvalid
	}
	providedSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(providedSig) != sha256.Size {
		return nil, ErrExternalAuthInvalid
	}
	expectedSig := signExternalAuthPayload(botToken, parts[0])
	if !hmac.Equal(providedSig, expectedSig) {
		return nil, ErrExternalAuthInvalid
	}

	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrExternalAuthInvalid
	}
	var payload ExternalAuthPayload
	if err := json.Unmarshal(payloadJSON, &payload); err != nil {
		return nil, ErrExternalAuthInvalid
	}
	if payload.UserID <= 0 || payload.Ref == "" || payload.ExpiresAt <= 0 {
		return nil, ErrExternalAuthInvalid
	}
	if now.UTC().Unix() > payload.ExpiresAt {
		return nil, ErrExternalAuthExpired
	}
	if expectedRef == "" || payload.Ref != expectedRef {
		return nil, ErrExternalAuthTokenMismatch
	}

	return &InitData{
		ChatJoinRequestQueryID: payload.QueryID,
		User: TelegramUser{
			ID:           payload.UserID,
			LanguageCode: payload.LanguageCode,
		},
	}, nil
}
