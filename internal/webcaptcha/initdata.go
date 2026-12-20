package webcaptcha

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	maxInitDataLen   = 8192
	maxFutureSkewSec = 60
)

// TelegramUser represents the subset of WebAppUser parsed from verified initData.
type TelegramUser struct {
	ID           int64  `json:"id"`
	IsBot        bool   `json:"is_bot"`
	FirstName    string `json:"first_name"`
	LastName     string `json:"last_name"`
	Username     string `json:"username"`
	LanguageCode string `json:"language_code"`
}

// InitData contains cryptographically verified Telegram Mini App launch parameters.
type InitData struct {
	QueryID                string
	ChatJoinRequestQueryID string
	User                   TelegramUser
	AuthDate               time.Time
	StartParam             string
	ChatType               string
	ChatInstance           string
}

var (
	ErrInitDataEmpty     = errors.New("init_data is empty")
	ErrInitDataTooLarge  = errors.New("init_data exceeds size limit")
	ErrInitDataMalformed = errors.New("init_data is malformed")
	ErrInitDataBadHash   = errors.New("init_data signature mismatch")
	ErrInitDataExpired   = errors.New("init_data has expired")
	ErrInitDataBadUser   = errors.New("init_data contains invalid user")
)

// ValidateInitData verifies Telegram Mini App initData per official specification:
// secret_key = HMAC_SHA256("WebAppData", bot_token)
// expected   = HMAC_SHA256(secret_key, sorted_data_check_string_without_hash)
// It preserves any "signature" field in data_check_string, rejects duplicate keys,
// enforces auth_date freshness, and rejects bots or invalid user IDs.
func ValidateInitData(rawInitData, botToken string, now time.Time, maxAge time.Duration) (*InitData, error) {
	if rawInitData == "" {
		return nil, ErrInitDataEmpty
	}
	if len(rawInitData) > maxInitDataLen {
		return nil, ErrInitDataTooLarge
	}
	if botToken == "" {
		return nil, errors.New("bot token is empty")
	}

	values, err := url.ParseQuery(rawInitData)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInitDataMalformed, err)
	}

	// Reject duplicate keys to prevent parameter pollution attacks.
	for k, v := range values {
		if len(v) != 1 {
			return nil, fmt.Errorf("%w: duplicate key %q", ErrInitDataMalformed, k)
		}
	}

	hashHex := values.Get("hash")
	if len(hashHex) != 64 {
		return nil, fmt.Errorf("%w: missing or invalid hash", ErrInitDataMalformed)
	}
	providedMAC, err := hex.DecodeString(hashHex)
	if err != nil || len(providedMAC) != sha256.Size {
		return nil, fmt.Errorf("%w: invalid hash encoding", ErrInitDataMalformed)
	}

	keys := make([]string, 0, len(values))
	for k := range values {
		if k == "hash" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(values.Get(k))
	}

	secretMAC := hmac.New(sha256.New, []byte("WebAppData"))
	secretMAC.Write([]byte(botToken))
	secretKey := secretMAC.Sum(nil)

	checkMAC := hmac.New(sha256.New, secretKey)
	checkMAC.Write([]byte(b.String()))
	expectedMAC := checkMAC.Sum(nil)

	if !hmac.Equal(providedMAC, expectedMAC) {
		return nil, ErrInitDataBadHash
	}

	authDateRaw := values.Get("auth_date")
	authUnix, err := strconv.ParseInt(authDateRaw, 10, 64)
	if err != nil || authUnix <= 0 {
		return nil, fmt.Errorf("%w: invalid auth_date", ErrInitDataMalformed)
	}
	authDate := time.Unix(authUnix, 0).UTC()
	nowUTC := now.UTC()
	if authDate.After(nowUTC.Add(maxFutureSkewSec * time.Second)) {
		return nil, fmt.Errorf("%w: auth_date is in the future", ErrInitDataExpired)
	}
	if maxAge > 0 && nowUTC.Sub(authDate) > maxAge {
		return nil, ErrInitDataExpired
	}

	userRaw := values.Get("user")
	if userRaw == "" {
		return nil, ErrInitDataBadUser
	}
	var user TelegramUser
	if err := json.Unmarshal([]byte(userRaw), &user); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInitDataBadUser, err)
	}
	if user.ID <= 0 || user.IsBot {
		return nil, ErrInitDataBadUser
	}

	return &InitData{
		QueryID:                values.Get("query_id"),
		ChatJoinRequestQueryID: values.Get("chat_join_request_query_id"),
		User:                   user,
		AuthDate:               authDate,
		StartParam:             values.Get("start_param"),
		ChatType:               values.Get("chat_type"),
		ChatInstance:           values.Get("chat_instance"),
	}, nil
}
