package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

// AvatarImage holds metadata and optional raw bytes for a user's profile picture.
// Bytes is excluded from JSON serialization so image payloads are never persisted in SQLite or logs.
type AvatarImage struct {
	FileID       string `json:"file_id,omitempty"`
	FileUniqueID string `json:"file_unique_id,omitempty"`
	MIMEType     string `json:"mime_type,omitempty"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	Bytes        []byte `json:"-"`
}

// LinkedChatInfo describes basic metadata of a user's personal channel linked on their Telegram profile.
type LinkedChatInfo struct {
	ID       int64  `json:"id"`
	Title    string `json:"title,omitempty"`
	Username string `json:"username,omitempty"`
	Type     string `json:"type,omitempty"`
}

// BusinessIntroInfo describes a user's Telegram Business introduction fields.
type BusinessIntroInfo struct {
	Title   string `json:"title,omitempty"`
	Message string `json:"message,omitempty"`
}

// InviteLinkInfo captures non-secret metadata of the invite link used to join.
type InviteLinkInfo struct {
	Name               string `json:"name,omitempty"`
	CreatorID          int64  `json:"creator_id,omitempty"`
	IsPrimary          bool   `json:"is_primary,omitempty"`
	CreatesJoinRequest bool   `json:"creates_join_request,omitempty"`
}

// UserProfile captures available Telegram user and join context signals for AI evaluation.
type UserProfile struct {
	UserID                int64  `json:"user_id"`
	IsBot                 bool   `json:"is_bot"`
	FirstName             string `json:"first_name"`
	LastName              string `json:"last_name,omitempty"`
	Username              string `json:"username,omitempty"`
	LanguageCode          string `json:"language_code,omitempty"`
	IsPremium             bool   `json:"is_premium"`
	AddedToAttachmentMenu bool   `json:"added_to_attachment_menu"`

	Bio                        string             `json:"bio,omitempty"`
	ActiveUsernames            []string           `json:"active_usernames,omitempty"`
	Birthdate                  string             `json:"birthdate,omitempty"`
	PersonalChat               *LinkedChatInfo    `json:"personal_chat,omitempty"`
	BusinessIntro              *BusinessIntroInfo `json:"business_intro,omitempty"`
	HasEmojiStatus             bool               `json:"has_emoji_status"`
	AccentColorID              *int               `json:"accent_color_id,omitempty"`
	ProfileAccentColorID       *int               `json:"profile_accent_color_id,omitempty"`
	HasPrivateForwards         bool               `json:"has_private_forwards"`
	HasRestrictedVoiceAndVideo bool               `json:"has_restricted_voice_and_video"`
	InviteLink                 *InviteLinkInfo    `json:"invite_link,omitempty"`

	ProfilePhotoCount      int          `json:"profile_photo_count"`
	Avatar                 *AvatarImage `json:"avatar,omitempty"`
	ProfileAudioCount      int          `json:"profile_audio_count"`
	FirstProfileAudioTitle string       `json:"first_profile_audio_title,omitempty"`
	ProfileGiftCount       int          `json:"profile_gift_count"`

	ChatID          int64     `json:"chat_id"`
	ChatTitle       string    `json:"chat_title,omitempty"`
	ChatDescription string    `json:"chat_description,omitempty"`
	JoinSource      string    `json:"join_source"`
	ObservedAt      time.Time `json:"observed_at"`
}

// DisplayName returns the user's combined first and last name.
func (p UserProfile) DisplayName() string {
	full := strings.TrimSpace(p.FirstName + " " + p.LastName)
	if full == "" {
		if p.Username != "" {
			return "@" + p.Username
		}
		return "unknown"
	}
	return full
}

// ProfileHash computes a deterministic SHA-256 hash of the user's profile attributes
// and avatar unique ID (without raw bytes or timestamps).
func (p UserProfile) ProfileHash() string {
	avatarUID := ""
	if p.Avatar != nil {
		avatarUID = p.Avatar.FileUniqueID
	}
	payload := struct {
		UserID                 int64              `json:"id"`
		IsBot                  bool               `json:"bot"`
		FirstName              string             `json:"fn"`
		LastName               string             `json:"ln"`
		Username               string             `json:"un"`
		LanguageCode           string             `json:"lc"`
		IsPremium              bool               `json:"pr"`
		Bio                    string             `json:"bio"`
		ActiveUsernames        []string           `json:"au"`
		Birthdate              string             `json:"bd"`
		PersonalChat           *LinkedChatInfo    `json:"pc"`
		BusinessIntro          *BusinessIntroInfo `json:"bi"`
		HasEmojiStatus         bool               `json:"es"`
		AccentColorID          *int               `json:"ac"`
		ProfileAccentColorID   *int               `json:"pac"`
		ProfilePhotoCount      int                `json:"ppc"`
		AvatarUniqueID         string             `json:"auid"`
		ProfileAudioCount      int                `json:"pacnt,omitempty"`
		FirstProfileAudioTitle string             `json:"fpat,omitempty"`
		ProfileGiftCount       int                `json:"pgcnt,omitempty"`
	}{
		UserID:                 p.UserID,
		IsBot:                  p.IsBot,
		FirstName:              p.FirstName,
		LastName:               p.LastName,
		Username:               p.Username,
		LanguageCode:           p.LanguageCode,
		IsPremium:              p.IsPremium,
		Bio:                    p.Bio,
		ActiveUsernames:        p.ActiveUsernames,
		Birthdate:              p.Birthdate,
		PersonalChat:           p.PersonalChat,
		BusinessIntro:          p.BusinessIntro,
		HasEmojiStatus:         p.HasEmojiStatus,
		AccentColorID:          p.AccentColorID,
		ProfileAccentColorID:   p.ProfileAccentColorID,
		ProfilePhotoCount:      p.ProfilePhotoCount,
		AvatarUniqueID:         avatarUID,
		ProfileAudioCount:      p.ProfileAudioCount,
		FirstProfileAudioTitle: p.FirstProfileAudioTitle,
		ProfileGiftCount:       p.ProfileGiftCount,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
