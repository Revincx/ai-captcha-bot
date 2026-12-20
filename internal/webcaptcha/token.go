package webcaptcha

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
)

const (
	// ExternalRefPrefix namespaces Web Captcha SHA-256 token digests inside pending_verifications.external_ref.
	ExternalRefPrefix = "wc:"

	tokenRandomBytes = 32
	minTokenLen      = 32
	maxTokenLen      = 64
)

// GenerateToken creates a cryptographically random URL-safe token (43 chars, 256-bit entropy)
// and its SHA-256 external_ref digest. Only externalRef should be stored in SQLite or logged.
func GenerateToken() (rawToken, externalRef string, err error) {
	buf := make([]byte, tokenRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generate challenge token: %w", err)
	}
	rawToken = base64.RawURLEncoding.EncodeToString(buf)
	return rawToken, hashRawToken(rawToken), nil
}

// HashToken validates the raw token format and returns its SHA-256 external_ref digest.
func HashToken(rawToken string) (string, bool) {
	rawToken = strings.TrimSpace(rawToken)
	if len(rawToken) < minTokenLen || len(rawToken) > maxTokenLen {
		return "", false
	}
	for i := 0; i < len(rawToken); i++ {
		c := rawToken[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return "", false
		}
	}
	return hashRawToken(rawToken), true
}

func hashRawToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return ExternalRefPrefix + hex.EncodeToString(sum[:])
}

// BuildVerifyURL constructs the HTTPS Mini App URL used for DM WebApp buttons and Guard Bot.
func BuildVerifyURL(publicURL, rawToken string) string {
	base := strings.TrimRight(strings.TrimSpace(publicURL), "/")
	return base + "/verify?token=" + url.QueryEscape(rawToken)
}

// BuildStartAppURL constructs the Telegram direct startapp link for post_join group messages.
// When shortName is empty, it targets the bot's Main Mini App configured in BotFather.
func BuildStartAppURL(botUsername, shortName, rawToken string) string {
	botUsername = strings.TrimPrefix(strings.TrimSpace(botUsername), "@")
	shortName = strings.TrimSpace(shortName)
	q := url.QueryEscape(rawToken)
	if shortName != "" {
		return fmt.Sprintf("https://t.me/%s/%s?startapp=%s", botUsername, shortName, q)
	}
	return fmt.Sprintf("https://t.me/%s?startapp=%s", botUsername, q)
}
