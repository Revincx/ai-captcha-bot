package bot

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/mymmrac/telego"

	"github.com/revincx/ai-captcha-bot/internal/domain"
)

const chatMetaTTL = 10 * time.Minute

// collectUserProfile gathers all available Telegram metadata and optional avatar image for a user.
// Extended calls (getChat / getUserProfilePhotos) are best-effort and never block verification.
func (s *Service) collectUserProfile(
	ctx context.Context,
	chatID int64,
	user telego.User,
	joinReq *telego.ChatJoinRequest,
	joinSource string,
	fetchAvatar bool,
) domain.UserProfile {
	start := time.Now()
	profile := domain.UserProfile{
		UserID:                user.ID,
		IsBot:                 user.IsBot,
		FirstName:             user.FirstName,
		LastName:              user.LastName,
		Username:              user.Username,
		LanguageCode:          user.LanguageCode,
		IsPremium:             user.IsPremium,
		AddedToAttachmentMenu: user.AddedToAttachmentMenu,
		ChatID:                chatID,
		JoinSource:            joinSource,
		ObservedAt:            time.Now().UTC(),
	}

	if joinReq != nil {
		profile.ChatTitle = joinReq.Chat.Title
		if joinReq.Bio != "" {
			profile.Bio = joinReq.Bio
		}
		if joinReq.InviteLink != nil {
			profile.InviteLink = &domain.InviteLinkInfo{
				Name:               joinReq.InviteLink.Name,
				CreatorID:          joinReq.InviteLink.Creator.ID,
				IsPrimary:          joinReq.InviteLink.IsPrimary,
				CreatesJoinRequest: joinReq.InviteLink.CreatesJoinRequest,
			}
		}
	}

	// Best-effort group title/description lookup (cached).
	title, desc := s.getChatMeta(ctx, chatID)
	if profile.ChatTitle == "" {
		profile.ChatTitle = title
	}
	profile.ChatDescription = desc

	// Best-effort user ChatFullInfo lookup for extended profile fields.
	if fullInfo, err := s.bot.GetChat(ctx, &telego.GetChatParams{
		ChatID: telego.ChatID{ID: user.ID},
	}); err != nil {
		s.logger.Debug("getChat(user) failed; continuing with base fields", "user_id", user.ID, "err", err)
	} else if fullInfo != nil {
		if fullInfo.Bio != "" {
			profile.Bio = fullInfo.Bio
		}
		if len(fullInfo.ActiveUsernames) > 0 {
			profile.ActiveUsernames = append([]string(nil), fullInfo.ActiveUsernames...)
		}
		if fullInfo.Birthdate != nil {
			if fullInfo.Birthdate.Year > 0 {
				profile.Birthdate = fmt.Sprintf("%04d-%02d-%02d", fullInfo.Birthdate.Year, fullInfo.Birthdate.Month, fullInfo.Birthdate.Day)
			} else {
				profile.Birthdate = fmt.Sprintf("%02d-%02d", fullInfo.Birthdate.Month, fullInfo.Birthdate.Day)
			}
		}
		if fullInfo.PersonalChat != nil {
			profile.PersonalChat = &domain.LinkedChatInfo{
				ID:       fullInfo.PersonalChat.ID,
				Title:    fullInfo.PersonalChat.Title,
				Username: fullInfo.PersonalChat.Username,
				Type:     fullInfo.PersonalChat.Type,
			}
		}
		if fullInfo.BusinessIntro != nil && (fullInfo.BusinessIntro.Title != "" || fullInfo.BusinessIntro.Message != "") {
			profile.BusinessIntro = &domain.BusinessIntroInfo{
				Title:   fullInfo.BusinessIntro.Title,
				Message: fullInfo.BusinessIntro.Message,
			}
		}
		profile.HasEmojiStatus = fullInfo.EmojiStatusCustomEmojiID != ""
		if fullInfo.AccentColorID != 0 {
			v := fullInfo.AccentColorID
			profile.AccentColorID = &v
		}
		if fullInfo.ProfileAccentColorID != 0 {
			v := fullInfo.ProfileAccentColorID
			profile.ProfileAccentColorID = &v
		}
		profile.HasPrivateForwards = fullInfo.HasPrivateForwards
		profile.HasRestrictedVoiceAndVideo = fullInfo.HasRestrictedVoiceAndVideoMessages
	}

	// Best-effort profile photos count + optional avatar download.
	photos, err := s.bot.GetUserProfilePhotos(ctx, &telego.GetUserProfilePhotosParams{
		UserID: user.ID,
		Limit:  1,
	})
	if err != nil {
		s.logger.Debug("getUserProfilePhotos failed", "user_id", user.ID, "err", err)
		return profile
	}
	profile.ProfilePhotoCount = photos.TotalCount
	if fetchAvatar && len(photos.Photos) > 0 && len(photos.Photos[0]) > 0 {
		chosen := selectAvatarSize(photos.Photos[0])
		img, dlErr := s.downloadAvatar(ctx, chosen)
		if dlErr != nil {
			s.logger.DebugContext(ctx, "downloadAvatar failed", "user_id", user.ID, "err", dlErr)
		} else {
			profile.Avatar = img
		}
	}
	avatarBytes := 0
	if profile.Avatar != nil {
		avatarBytes = len(profile.Avatar.Bytes)
	}
	s.logger.DebugContext(ctx, "user profile collected",
		"chat_id", chatID,
		"user_id", user.ID,
		"username", profile.Username,
		"display_name", profile.DisplayName(),
		"join_source", joinSource,
		"has_bio", profile.Bio != "",
		"bio_len", len([]rune(profile.Bio)),
		"profile_photo_count", profile.ProfilePhotoCount,
		"has_avatar", profile.Avatar != nil,
		"avatar_bytes", avatarBytes,
		"has_personal_chat", profile.PersonalChat != nil,
		"has_business_intro", profile.BusinessIntro != nil,
		"is_premium", profile.IsPremium,
		"language_code", profile.LanguageCode,
		"elapsed_ms", time.Since(start).Milliseconds(),
	)
	return profile
}

func (s *Service) getChatMeta(ctx context.Context, chatID int64) (string, string) {
	now := time.Now()
	s.chatCacheMu.RLock()
	entry, ok := s.chatCache[chatID]
	s.chatCacheMu.RUnlock()
	if ok && entry.expiresAt.After(now) {
		return entry.title, entry.description
	}
	info, err := s.bot.GetChat(ctx, &telego.GetChatParams{ChatID: telego.ChatID{ID: chatID}})
	if err != nil || info == nil {
		return "", ""
	}
	s.chatCacheMu.Lock()
	s.chatCache[chatID] = chatMetaEntry{
		title:       info.Title,
		description: info.Description,
		expiresAt:   now.Add(chatMetaTTL),
	}
	s.chatCacheMu.Unlock()
	return info.Title, info.Description
}

// selectAvatarSize prefers a medium resolution (~320-640px) to balance visual detail and latency/tokens.
func selectAvatarSize(sizes []telego.PhotoSize) telego.PhotoSize {
	best := sizes[len(sizes)-1]
	for _, sz := range sizes {
		if sz.Width >= 320 && sz.Width <= 640 {
			return sz
		}
		if sz.Width >= 160 && sz.Width < best.Width {
			best = sz
		}
	}
	return best
}

func (s *Service) downloadAvatar(ctx context.Context, size telego.PhotoSize) (*domain.AvatarImage, error) {
	start := time.Now()
	file, err := s.bot.GetFile(ctx, &telego.GetFileParams{FileID: size.FileID})
	if err != nil {
		return nil, err
	}
	if file.FilePath == "" {
		return nil, fmt.Errorf("empty file path returned by telegram getFile")
	}

	dlCtx, cancel := context.WithTimeout(ctx, s.cfg.Telegram.DownloadTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, s.bot.FileDownloadURL(file.FilePath), nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download avatar HTTP %d", resp.StatusCode)
	}
	maxBytes := s.cfg.Telegram.MaxAvatarBytes
	if maxBytes <= 0 {
		maxBytes = 2 * 1024 * 1024
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("avatar exceeds max size limit (%d bytes)", maxBytes)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("downloaded avatar is empty")
	}
	mimeType := http.DetectContentType(data)
	s.logger.DebugContext(ctx, "avatar downloaded",
		"file_unique_id", size.FileUniqueID,
		"width", size.Width,
		"height", size.Height,
		"mime_type", mimeType,
		"bytes", len(data),
		"elapsed_ms", time.Since(start).Milliseconds(),
	)
	return &domain.AvatarImage{
		FileID:       size.FileID,
		FileUniqueID: size.FileUniqueID,
		MIMEType:     mimeType,
		Width:        size.Width,
		Height:       size.Height,
		Bytes:        data,
	}, nil
}
