package bot

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mymmrac/telego"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/provider"
)

const (
	chatMetaTTL       = 10 * time.Minute
	maxAudioNameRunes = 120
)

// collectUserProfile gathers available Telegram metadata and optional avatar image for a user.
// Extended calls (getChat / getUserProfilePhotos / getUserProfileAudios / getUserGifts)
// are best-effort, parallelized, and never block verification.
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
		UserID:       user.ID,
		FirstName:    user.FirstName,
		LastName:     user.LastName,
		Username:     user.Username,
		LanguageCode: user.LanguageCode,
		IsPremium:    user.IsPremium,
		ChatID:       chatID,
		JoinSource:   joinSource,
		ObservedAt:   time.Now().UTC(),
	}

	if joinReq != nil {
		profile.ChatTitle = joinReq.Chat.Title
		if joinReq.Bio != "" {
			profile.Bio = joinReq.Bio
		}
	}

	// Fetch independent profile signals concurrently.
	var (
		metaTitle, metaDesc string
		fullInfo            *telego.ChatFullInfo
		fullInfoErr         error
		photos              *telego.UserProfilePhotos
		photosErr           error
		audios              *telego.UserProfileAudios
		audiosErr           error
		gifts               *telego.OwnedGifts
		giftsErr            error
	)

	var wg sync.WaitGroup
	wg.Add(5)
	go func() {
		defer wg.Done()
		metaTitle, metaDesc = s.getChatMeta(ctx, chatID)
	}()
	go func() {
		defer wg.Done()
		fullInfo, fullInfoErr = s.bot.GetChat(ctx, &telego.GetChatParams{
			ChatID: telego.ChatID{ID: user.ID},
		})
	}()
	go func() {
		defer wg.Done()
		photos, photosErr = s.bot.GetUserProfilePhotos(ctx, &telego.GetUserProfilePhotosParams{
			UserID: user.ID,
			Limit:  1,
		})
	}()
	go func() {
		defer wg.Done()
		audios, audiosErr = s.bot.GetUserProfileAudios(ctx, &telego.GetUserProfileAudiosParams{
			UserID: user.ID,
			Limit:  1,
		})
	}()
	go func() {
		defer wg.Done()
		gifts, giftsErr = s.bot.GetUserGifts(ctx, &telego.GetUserGiftsParams{
			UserID: user.ID,
			Limit:  1,
		})
	}()
	wg.Wait()

	if profile.ChatTitle == "" {
		profile.ChatTitle = metaTitle
	}
	profile.ChatDescription = metaDesc

	var chatPhoto *telego.ChatPhoto

	if fullInfoErr != nil {
		s.logger.DebugContext(ctx, "getChat(user) failed; continuing with base fields", "user_id", user.ID, "err", fullInfoErr)
	} else if fullInfo != nil {
		if fullInfo.Bio != "" {
			profile.Bio = fullInfo.Bio
		}
		if len(fullInfo.ActiveUsernames) > 0 && !(len(fullInfo.ActiveUsernames) == 1 && strings.EqualFold(fullInfo.ActiveUsernames[0], profile.Username)) {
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
		profile.HasPrivateForwards = fullInfo.HasPrivateForwards
		profile.HasRestrictedVoiceAndVideo = fullInfo.HasRestrictedVoiceAndVideoMessages
		if fullInfo.Photo != nil && (fullInfo.Photo.BigFileID != "" || fullInfo.Photo.SmallFileID != "") {
			chatPhoto = fullInfo.Photo
		}
	}

	// Best-effort profile photos count + optional avatar download.
	// Telegram's getUserProfilePhotos omits a user's separately configured public photo when
	// main profile photos are restricted by privacy settings (e.g. "My Contacts" / "Nobody"),
	// returning total_count=0 even though getChat(user_id) exposes that public photo in ChatFullInfo.Photo.
	if photosErr != nil {
		s.logger.DebugContext(ctx, "getUserProfilePhotos failed", "user_id", user.ID, "err", photosErr)
	} else if photos != nil {
		profile.ProfilePhotoCount = photos.TotalCount
	}

	hasProfilePhotos := photosErr == nil && photos != nil && len(photos.Photos) > 0 && len(photos.Photos[0]) > 0
	if profile.ProfilePhotoCount == 0 && chatPhoto != nil {
		// Treat a visible ChatFullInfo.Photo (including a separately set public photo) as 1 normal profile photo.
		profile.ProfilePhotoCount = 1
	}

	// Best-effort profile audios: collect total count + first track name only, with fallback to ChatFullInfo.FirstProfileAudio.
	if audiosErr != nil {
		s.logger.DebugContext(ctx, "getUserProfileAudios failed", "user_id", user.ID, "err", audiosErr)
	} else if audios != nil {
		profile.ProfileAudioCount = audios.TotalCount
		if len(audios.Audios) > 0 {
			profile.FirstProfileAudioTitle = formatAudioName(audios.Audios[0])
			if profile.ProfileAudioCount < 1 {
				profile.ProfileAudioCount = len(audios.Audios)
			}
		}
	}
	if fullInfo != nil && fullInfo.FirstProfileAudio != nil {
		if profile.ProfileAudioCount == 0 {
			profile.ProfileAudioCount = 1
		}
		if profile.FirstProfileAudioTitle == "" {
			profile.FirstProfileAudioTitle = formatAudioName(*fullInfo.FirstProfileAudio)
		}
	}

	// Best-effort profile gifts count.
	if giftsErr != nil {
		s.logger.DebugContext(ctx, "getUserGifts failed", "user_id", user.ID, "err", giftsErr)
	} else if gifts != nil {
		profile.ProfileGiftCount = gifts.TotalCount
		if profile.ProfileGiftCount < len(gifts.Gifts) {
			profile.ProfileGiftCount = len(gifts.Gifts)
		}
	}

	if fetchAvatar {
		if hasProfilePhotos {
			chosen := selectAvatarSize(photos.Photos[0])
			img, dlErr := s.downloadAvatar(ctx, chosen)
			if dlErr != nil {
				s.logger.WarnContext(ctx, "download avatar from profile photos failed",
					"user_id", user.ID,
					"err", dlErr,
				)
			} else {
				profile.Avatar = img
			}
		}
		if profile.Avatar == nil && chatPhoto != nil {
			img, dlErr := s.downloadChatPhoto(ctx, chatPhoto)
			if dlErr != nil {
				s.logger.WarnContext(ctx, "download avatar from chat photo failed",
					"user_id", user.ID,
					"err", dlErr,
				)
			} else {
				profile.Avatar = img
			}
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
		"profile_audio_count", profile.ProfileAudioCount,
		"has_first_audio_title", profile.FirstProfileAudioTitle != "",
		"profile_gift_count", profile.ProfileGiftCount,
		"has_personal_chat", profile.PersonalChat != nil,
		"has_business_intro", profile.BusinessIntro != nil,
		"is_premium", profile.IsPremium,
		"language_code", profile.LanguageCode,
		"elapsed_ms", time.Since(start).Milliseconds(),
	)
	return profile
}

func formatAudioName(a telego.Audio) string {
	title := strings.TrimSpace(a.Title)
	performer := strings.TrimSpace(a.Performer)
	var name string
	switch {
	case performer != "" && title != "":
		name = performer + " - " + title
	case title != "":
		name = title
	case performer != "":
		name = performer
	default:
		name = strings.TrimSpace(a.FileName)
	}
	return truncateRunes(name, maxAudioNameRunes)
}

func truncateRunes(s string, maxRunes int) string {
	cleaned := strings.Join(strings.Fields(s), " ")
	if maxRunes <= 0 || cleaned == "" {
		return cleaned
	}
	runes := []rune(cleaned)
	if len(runes) <= maxRunes {
		return cleaned
	}
	return string(runes[:maxRunes]) + "…"
}

func (s *Service) cacheChatInfo(chatID int64, title, desc, chatType string) {
	if chatID == 0 {
		return
	}
	now := time.Now()
	s.chatCacheMu.Lock()
	if s.chatCache == nil {
		s.chatCache = make(map[int64]chatMetaEntry)
	}
	entry := s.chatCache[chatID]
	if title != "" {
		entry.title = title
	}
	if desc != "" {
		entry.description = desc
	}
	if chatType != "" {
		entry.chatType = chatType
	}
	entry.expiresAt = now.Add(chatMetaTTL)
	s.chatCache[chatID] = entry
	s.chatCacheMu.Unlock()
}

func (s *Service) getChatMeta(ctx context.Context, chatID int64) (string, string) {
	title, desc, _ := s.getChatMetaFull(ctx, chatID)
	return title, desc
}

func (s *Service) getChatMetaFull(ctx context.Context, chatID int64) (string, string, string) {
	now := time.Now()
	s.chatCacheMu.RLock()
	entry, ok := s.chatCache[chatID]
	s.chatCacheMu.RUnlock()
	if ok && entry.expiresAt.After(now) && (entry.title != "" || entry.chatType != "") {
		return entry.title, entry.description, entry.chatType
	}
	if s.bot == nil {
		return entry.title, entry.description, entry.chatType
	}
	info, err := s.bot.GetChat(ctx, &telego.GetChatParams{ChatID: telego.ChatID{ID: chatID}})
	if err != nil || info == nil {
		return entry.title, entry.description, entry.chatType
	}
	s.cacheChatInfo(chatID, info.Title, info.Description, info.Type)
	return info.Title, info.Description, info.Type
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

// chatPhotoSizes builds ordered download candidates from ChatFullInfo.Photo,
// preferring the 640x640 big photo and falling back to the 160x160 small photo.
func chatPhotoSizes(photo *telego.ChatPhoto) []telego.PhotoSize {
	if photo == nil {
		return nil
	}
	sizes := make([]telego.PhotoSize, 0, 2)
	if photo.BigFileID != "" {
		sizes = append(sizes, telego.PhotoSize{
			FileID:       photo.BigFileID,
			FileUniqueID: photo.BigFileUniqueID,
			Width:        640,
			Height:       640,
		})
	}
	if photo.SmallFileID != "" && photo.SmallFileID != photo.BigFileID {
		sizes = append(sizes, telego.PhotoSize{
			FileID:       photo.SmallFileID,
			FileUniqueID: photo.SmallFileUniqueID,
			Width:        160,
			Height:       160,
		})
	}
	return sizes
}

func (s *Service) downloadChatPhoto(ctx context.Context, photo *telego.ChatPhoto) (*domain.AvatarImage, error) {
	candidates := chatPhotoSizes(photo)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("chat photo has no downloadable file_id")
	}
	var lastErr error
	for _, cand := range candidates {
		img, err := s.downloadAvatar(ctx, cand)
		if err == nil && img != nil {
			return img, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// normalizeFileDownloadPath converts a Telegram getFile file_path into the relative path
// expected by /file/bot<token>/<path>. In particular, self-hosted telegram-bot-api servers
// started with --local return absolute paths like /var/lib/telegram-bot-api/<token>/photos/file_0.jpg.
func normalizeFileDownloadPath(filePath, token string) string {
	p := strings.TrimSpace(filePath)
	if token != "" {
		for _, marker := range []string{"/bot" + token + "/", "/" + token + "/"} {
			if idx := strings.Index(p, marker); idx >= 0 {
				p = p[idx+len(marker):]
				break
			}
		}
	}
	return strings.TrimLeft(p, "/")
}

func redactBotToken(s, token string) string {
	if token == "" || s == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "<redacted>")
}

func readLocalAvatarFile(path string, maxBytes int64) ([]byte, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if info.IsDir() {
		return nil, false, fmt.Errorf("local avatar path is a directory")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, true, err
	}
	if int64(len(data)) > maxBytes {
		return nil, true, fmt.Errorf("avatar exceeds max size limit (%d bytes)", maxBytes)
	}
	if len(data) == 0 {
		return nil, true, fmt.Errorf("downloaded avatar is empty")
	}
	return data, true, nil
}

func isPathWithinDir(baseDir, target string) bool {
	base := filepath.Clean(baseDir)
	cleanTarget := filepath.Clean(target)
	rel, err := filepath.Rel(base, cleanTarget)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// localAvatarCandidates resolves local filesystem candidates for a getFile file_path returned
// by a same-host self-hosted telegram-bot-api (--local) server. When localFileDir is configured,
// all returned paths are strictly confined inside localFileDir and support remapping container
// paths (e.g. /var/lib/telegram-bot-api/<token>/photos/file_0.jpg) to another mount point.
func localAvatarCandidates(filePath, token, localFileDir string) []string {
	p := strings.TrimSpace(filePath)
	if p == "" {
		return nil
	}
	dir := strings.TrimSpace(localFileDir)
	if dir == "" {
		if filepath.IsAbs(p) {
			return []string{filepath.Clean(p)}
		}
		return nil
	}

	dir = filepath.Clean(dir)
	seen := make(map[string]struct{}, 4)
	out := make([]string, 0, 4)
	add := func(cand string) {
		cand = filepath.Clean(cand)
		if !isPathWithinDir(dir, cand) {
			return
		}
		if _, exists := seen[cand]; exists {
			return
		}
		seen[cand] = struct{}{}
		out = append(out, cand)
	}

	if filepath.IsAbs(p) {
		add(p)
	}
	if rel := normalizeFileDownloadPath(p, token); rel != "" {
		relNative := filepath.FromSlash(rel)
		if token != "" {
			add(filepath.Join(dir, token, relNative))
			add(filepath.Join(dir, "bot"+token, relNative))
		}
		add(filepath.Join(dir, relNative))
	}
	return out
}

func (s *Service) downloadAvatar(ctx context.Context, size telego.PhotoSize) (*domain.AvatarImage, error) {
	start := time.Now()
	token := s.bot.Token()

	file, err := s.bot.GetFile(ctx, &telego.GetFileParams{FileID: size.FileID})
	if err != nil {
		return nil, fmt.Errorf("getFile failed: %s", redactBotToken(err.Error(), token))
	}
	if file.FilePath == "" {
		return nil, fmt.Errorf("empty file path returned by telegram getFile")
	}

	var (
		maxBytes     int64
		apiURL       string
		localFileDir string
	)
	if s.cfg != nil {
		maxBytes = s.cfg.Telegram.MaxAvatarBytes
		apiURL = strings.TrimSpace(s.cfg.Telegram.APIURL)
		localFileDir = strings.TrimSpace(s.cfg.Telegram.LocalFileDir)
	}
	if maxBytes <= 0 {
		maxBytes = 2 * 1024 * 1024
	}

	var (
		data       []byte
		avatarFrom string
	)
	if apiURL != "" || localFileDir != "" {
		for _, cand := range localAvatarCandidates(file.FilePath, token, localFileDir) {
			localData, found, localErr := readLocalAvatarFile(cand, maxBytes)
			if localErr != nil {
				if os.IsPermission(localErr) {
					return nil, fmt.Errorf("read local avatar (%s): %s (check shared volume mount and group_add/permissions)", redactBotToken(cand, token), redactBotToken(localErr.Error(), token))
				}
				return nil, fmt.Errorf("read local avatar (%s): %s", redactBotToken(cand, token), redactBotToken(localErr.Error(), token))
			}
			if found {
				data = localData
				avatarFrom = "local_file"
				break
			}
		}
	}

	if len(data) == 0 {
		dlTimeout := 10 * time.Second
		if s.cfg != nil && s.cfg.Telegram.DownloadTimeout > 0 {
			dlTimeout = s.cfg.Telegram.DownloadTimeout
		}
		dlCtx, cancel := context.WithTimeout(ctx, dlTimeout)
		defer cancel()

		relPath := normalizeFileDownloadPath(file.FilePath, token)
		req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, s.bot.FileDownloadURL(relPath), nil)
		if err != nil {
			return nil, fmt.Errorf("build avatar download request: %s", redactBotToken(err.Error(), token))
		}
		client := s.httpClient
		if client == nil {
			client = http.DefaultClient
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("download avatar request: %s", redactBotToken(err.Error(), token))
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			if localFileDir != "" {
				return nil, fmt.Errorf("download avatar HTTP %d (file_path=%s; not found under local_file_dir=%s)", resp.StatusCode, redactBotToken(file.FilePath, token), localFileDir)
			}
			return nil, fmt.Errorf("download avatar HTTP %d (file_path=%s)", resp.StatusCode, redactBotToken(file.FilePath, token))
		}
		data, err = io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("avatar exceeds max size limit (%d bytes)", maxBytes)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("downloaded avatar is empty")
		}
		avatarFrom = "http"
	}

	mimeType := http.DetectContentType(data)
	width, height := size.Width, size.Height
	if provider.IsGIF(data, mimeType) {
		origBytes := len(data)
		converted, w, h, convErr := provider.ConvertAnimatedGIFToJPEG(data, provider.DefaultAvatarMaxDim, provider.DefaultAvatarJPEGQuality)
		if convErr != nil {
			return nil, fmt.Errorf("convert animated gif avatar to jpeg: %w", convErr)
		}
		data = converted
		mimeType = "image/jpeg"
		width = w
		height = h
		s.logger.DebugContext(ctx, "converted animated gif avatar to compressed jpeg",
			"file_unique_id", size.FileUniqueID,
			"orig_bytes", origBytes,
			"jpeg_bytes", len(data),
			"width", width,
			"height", height,
		)
	}
	s.logger.DebugContext(ctx, "avatar downloaded",
		"file_unique_id", size.FileUniqueID,
		"source", avatarFrom,
		"width", width,
		"height", height,
		"mime_type", mimeType,
		"bytes", len(data),
		"elapsed_ms", time.Since(start).Milliseconds(),
	)
	return &domain.AvatarImage{
		FileID:       size.FileID,
		FileUniqueID: size.FileUniqueID,
		MIMEType:     mimeType,
		Width:        width,
		Height:       height,
		Bytes:        data,
	}, nil
}
