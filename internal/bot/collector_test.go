package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mymmrac/telego"

	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/evaluator"
	"github.com/revincx/ai-captcha-bot/internal/i18n"
	"github.com/revincx/ai-captcha-bot/internal/provider"
)

const testBotToken = "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghi"

var testJPEGHeader = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}

type avatarMockOptions struct {
	userChatPhoto      *telego.ChatPhoto
	userChatExtra      map[string]any
	profilePhotosCount int
	profilePhotos      [][]telego.PhotoSize
	profilePhotosErr   bool
	profileAudiosCount int
	profileAudios      []telego.Audio
	profileAudiosErr   bool
	profileGiftsCount  int
	profileGifts       []map[string]any
	profileGiftsErr    bool
	filePaths          map[string]string
	filePayloads       map[string][]byte
	failFileIDs        map[string]bool
	forbidMethods      map[string]bool
}

func newAvatarTestService(t *testing.T, opts avatarMockOptions) (*Service, *[]string, *[]string) {
	t.Helper()
	var getFileIDs []string
	var fileRequestPaths []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/file/") {
			fileRequestPaths = append(fileRequestPaths, r.URL.Path)
			prefix := "/file/bot" + testBotToken + "/"
			relPath := strings.TrimPrefix(r.URL.Path, prefix)
			data, ok := opts.filePayloads[relPath]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(data)
			return
		}

		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		method := parts[len(parts)-1]

		if opts.forbidMethods[method] {
			t.Errorf("unexpected Telegram API call to forbidden method %q", method)
		}

		w.Header().Set("Content-Type", "application/json")
		switch method {
		case "getChat":
			chatIDFloat, _ := payload["chat_id"].(float64)
			chatID := int64(chatIDFloat)
			if chatID < 0 {
				_, _ = w.Write([]byte(`{"ok":true,"result":{"id":-1001,"type":"supergroup","title":"Test Group"}}`))
				return
			}
			res := map[string]any{
				"id":         chatID,
				"type":       "private",
				"first_name": "Alice",
				"bio":        "hello",
			}
			if opts.userChatPhoto != nil {
				res["photo"] = opts.userChatPhoto
			}
			for k, v := range opts.userChatExtra {
				res[k] = v
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": res})
		case "getUserProfilePhotos":
			if opts.profilePhotosErr {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: user not found"}`))
				return
			}
			photos := opts.profilePhotos
			if photos == nil {
				photos = [][]telego.PhotoSize{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"total_count": opts.profilePhotosCount,
					"photos":      photos,
				},
			})
		case "getUserProfileAudios":
			if opts.profileAudiosErr {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"ok":false,"error_code":404,"description":"Not Found"}`))
				return
			}
			audios := opts.profileAudios
			if audios == nil {
				audios = []telego.Audio{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"total_count": opts.profileAudiosCount,
					"audios":      audios,
				},
			})
		case "getUserGifts":
			if opts.profileGiftsErr {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"ok":false,"error_code":404,"description":"Not Found"}`))
				return
			}
			gifts := opts.profileGifts
			if gifts == nil {
				gifts = []map[string]any{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"total_count": opts.profileGiftsCount,
					"gifts":       gifts,
				},
			})
		case "getFile":
			fileID, _ := payload["file_id"].(string)
			getFileIDs = append(getFileIDs, fileID)
			if opts.failFileIDs[fileID] {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: wrong file_id"}`))
				return
			}
			filePath := opts.filePaths[fileID]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"file_id":        fileID,
					"file_unique_id": "uniq_" + fileID,
					"file_path":      filePath,
				},
			})
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	t.Cleanup(srv.Close)

	tgBot, err := telego.NewBot(testBotToken, telego.WithAPIServer(srv.URL))
	if err != nil {
		t.Fatalf("telego.NewBot: %v", err)
	}
	svc := &Service{
		bot: tgBot,
		cfg: &config.Config{
			Telegram: config.TelegramConfig{
				APIURL:          srv.URL,
				DownloadTimeout: 2 * time.Second,
				MaxAvatarBytes:  1024 * 1024,
			},
		},
		httpClient: srv.Client(),
		logger:     slog.Default(),
		chatCache:  make(map[int64]chatMetaEntry),
	}
	return svc, &getFileIDs, &fileRequestPaths
}

func TestCollectUserProfile_PublicPhotoTreatedAsNormalAvatar(t *testing.T) {
	publicImg := append(append([]byte(nil), testJPEGHeader...), []byte("PUBLIC_AVATAR")...)
	svc, getFileIDs, _ := newAvatarTestService(t, avatarMockOptions{
		userChatPhoto: &telego.ChatPhoto{
			SmallFileID:       "pub_small_id",
			SmallFileUniqueID: "pub_small_uid",
			BigFileID:         "pub_big_id",
			BigFileUniqueID:   "pub_big_uid",
		},
		profilePhotosCount: 0,
		profilePhotos:      nil,
		filePaths: map[string]string{
			"pub_big_id": "photos/pub_big.jpg",
		},
		filePayloads: map[string][]byte{
			"photos/pub_big.jpg": publicImg,
		},
	})

	profile := svc.collectUserProfile(context.Background(), -1001, telego.User{ID: 42, FirstName: "Alice"}, nil, "join_request", true)

	if profile.ProfilePhotoCount != 1 {
		t.Fatalf("expected ProfilePhotoCount=1 when chatPhoto is present, got %d", profile.ProfilePhotoCount)
	}
	if profile.Avatar == nil {
		t.Fatal("expected public avatar to be downloaded")
	}
	if profile.Avatar.FileID != "pub_big_id" || profile.Avatar.FileUniqueID != "pub_big_uid" {
		t.Fatalf("unexpected avatar file ids: %+v", profile.Avatar)
	}
	if !bytes.Equal(profile.Avatar.Bytes, publicImg) {
		t.Fatal("downloaded public avatar bytes mismatch")
	}
	if len(*getFileIDs) != 1 || (*getFileIDs)[0] != "pub_big_id" {
		t.Fatalf("expected getFile called once with pub_big_id, got %v", *getFileIDs)
	}

	// Verify the collected avatar flows cleanly into AI evaluation as a normal avatar without special fields.
	cfg := domain.DefaultGroupConfig(-1001, domain.GroupDefaults{
		Mode:              domain.ModeJoinRequest,
		EnableSpam:        true,
		EnableAvatarImage: true,
	})
	req := evaluator.BuildDecisionRequest(cfg, profile, "gemini-decision-2")
	if len(req.Input) != 2 || req.Input[1].Kind != provider.KindImage || !bytes.Equal(req.Input[1].Data, publicImg) {
		t.Fatalf("expected avatar image attached to DecisionRequest, got %d parts", len(req.Input))
	}
	if _, ok := req.Questions["avatar_risk"]; !ok {
		t.Fatal("expected avatar_risk question when avatar is attached")
	}
	if !strings.Contains(req.Input[0].Text, `"profile_photo_count": 1`) {
		t.Fatalf("expected profile_photo_count=1 in prompt payload:\n%s", req.Input[0].Text)
	}
	if strings.Contains(req.Input[0].Text, "public_fallback") {
		t.Fatalf("public photo should not emit special fields in prompt payload:\n%s", req.Input[0].Text)
	}
}

func TestCollectUserProfile_ChatPhotoFallsBackToSmallFileID(t *testing.T) {
	smallImg := append(append([]byte(nil), testJPEGHeader...), []byte("SMALL_PUBLIC")...)
	svc, getFileIDs, _ := newAvatarTestService(t, avatarMockOptions{
		userChatPhoto: &telego.ChatPhoto{
			SmallFileID:       "pub_small_id",
			SmallFileUniqueID: "pub_small_uid",
			BigFileID:         "pub_big_id",
			BigFileUniqueID:   "pub_big_uid",
		},
		profilePhotosCount: 0,
		failFileIDs:        map[string]bool{"pub_big_id": true},
		filePaths: map[string]string{
			"pub_small_id": "photos/pub_small.jpg",
		},
		filePayloads: map[string][]byte{
			"photos/pub_small.jpg": smallImg,
		},
	})

	profile := svc.collectUserProfile(context.Background(), -1001, telego.User{ID: 43, FirstName: "Bob"}, nil, "post_join", true)

	if profile.ProfilePhotoCount != 1 {
		t.Fatalf("expected ProfilePhotoCount=1, got %d", profile.ProfilePhotoCount)
	}
	if profile.Avatar == nil || profile.Avatar.FileID != "pub_small_id" {
		t.Fatalf("expected fallback download via small_file_id, got %+v", profile.Avatar)
	}
	if !bytes.Equal(profile.Avatar.Bytes, smallImg) {
		t.Fatal("small avatar bytes mismatch")
	}
	if len(*getFileIDs) != 2 || (*getFileIDs)[0] != "pub_big_id" || (*getFileIDs)[1] != "pub_small_id" {
		t.Fatalf("expected [pub_big_id, pub_small_id], got %v", *getFileIDs)
	}
}

func TestCollectUserProfile_NormalProfilePhotosPreserved(t *testing.T) {
	normalImg := append(append([]byte(nil), testJPEGHeader...), []byte("NORMAL_AVATAR")...)
	svc, getFileIDs, _ := newAvatarTestService(t, avatarMockOptions{
		userChatPhoto: &telego.ChatPhoto{
			SmallFileID:       "chat_small_id",
			SmallFileUniqueID: "chat_small_uid",
			BigFileID:         "chat_big_id",
			BigFileUniqueID:   "chat_big_uid",
		},
		profilePhotosCount: 3,
		profilePhotos: [][]telego.PhotoSize{
			{
				{FileID: "p160", FileUniqueID: "u160", Width: 160, Height: 160},
				{FileID: "p320", FileUniqueID: "u320", Width: 320, Height: 320},
				{FileID: "p640", FileUniqueID: "u640", Width: 640, Height: 640},
			},
		},
		filePaths: map[string]string{
			"p320": "photos/p320.jpg",
		},
		filePayloads: map[string][]byte{
			"photos/p320.jpg": normalImg,
		},
	})

	profile := svc.collectUserProfile(context.Background(), -1001, telego.User{ID: 44, FirstName: "Carol"}, nil, "join_request", true)

	if profile.ProfilePhotoCount != 3 {
		t.Fatalf("expected ProfilePhotoCount=3, got %d", profile.ProfilePhotoCount)
	}
	if profile.Avatar == nil || profile.Avatar.FileID != "p320" {
		t.Fatalf("expected normal p320 avatar, got %+v", profile.Avatar)
	}
	if len(*getFileIDs) != 1 || (*getFileIDs)[0] != "p320" {
		t.Fatalf("expected getFile with p320, got %v", *getFileIDs)
	}
}

func TestCollectUserProfile_GetUserProfilePhotosErrorStillUsesChatPhoto(t *testing.T) {
	chatImg := append(append([]byte(nil), testJPEGHeader...), []byte("CHAT_PHOTO")...)
	svc, _, _ := newAvatarTestService(t, avatarMockOptions{
		userChatPhoto: &telego.ChatPhoto{
			BigFileID:       "chat_big_id",
			BigFileUniqueID: "chat_big_uid",
		},
		profilePhotosErr: true,
		filePaths: map[string]string{
			"chat_big_id": "photos/chat_big.jpg",
		},
		filePayloads: map[string][]byte{
			"photos/chat_big.jpg": chatImg,
		},
	})

	profile := svc.collectUserProfile(context.Background(), -1001, telego.User{ID: 45, FirstName: "Dave"}, nil, "manual_check", true)

	if profile.ProfilePhotoCount != 1 {
		t.Fatalf("expected ProfilePhotoCount=1 when chatPhoto is available after error, got %d", profile.ProfilePhotoCount)
	}
	if profile.Avatar == nil || !bytes.Equal(profile.Avatar.Bytes, chatImg) {
		t.Fatalf("expected avatar downloaded from chatPhoto, got %+v", profile.Avatar)
	}
}

func TestCollectUserProfile_ChatPhotoWhenFetchAvatarDisabled(t *testing.T) {
	svc, getFileIDs, _ := newAvatarTestService(t, avatarMockOptions{
		userChatPhoto: &telego.ChatPhoto{
			BigFileID:       "pub_big_id",
			BigFileUniqueID: "pub_big_uid",
		},
		profilePhotosCount: 0,
	})

	profile := svc.collectUserProfile(context.Background(), -1001, telego.User{ID: 46, FirstName: "Eve"}, nil, "join_request", false)

	if profile.ProfilePhotoCount != 1 {
		t.Fatalf("expected ProfilePhotoCount=1 even when fetchAvatar=false, got %d", profile.ProfilePhotoCount)
	}
	if profile.Avatar != nil {
		t.Fatalf("expected Avatar=nil when fetchAvatar=false, got %+v", profile.Avatar)
	}
	if len(*getFileIDs) != 0 {
		t.Fatalf("expected no getFile calls when fetchAvatar=false, got %v", *getFileIDs)
	}
}

func TestCollectUserProfile_NoPhotosAtAll(t *testing.T) {
	svc, getFileIDs, _ := newAvatarTestService(t, avatarMockOptions{
		userChatPhoto:      nil,
		profilePhotosCount: 0,
	})

	profile := svc.collectUserProfile(context.Background(), -1001, telego.User{ID: 47, FirstName: "Frank"}, nil, "join_request", true)

	if profile.ProfilePhotoCount != 0 || profile.Avatar != nil {
		t.Fatalf("expected empty avatar state, got count=%d avatar=%+v", profile.ProfilePhotoCount, profile.Avatar)
	}
	if len(*getFileIDs) != 0 {
		t.Fatalf("expected no getFile calls, got %v", *getFileIDs)
	}
}

func TestDownloadAvatar_SelfHostedBotAPILocalAndRemotePaths(t *testing.T) {
	t.Run("same-host --local absolute file path reads directly from disk", func(t *testing.T) {
		localImg := append(append([]byte(nil), testJPEGHeader...), []byte("LOCAL_DISK")...)
		tmpFile := filepath.Join(t.TempDir(), "file_0.jpg")
		if err := os.WriteFile(tmpFile, localImg, 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		svc, _, fileReqPaths := newAvatarTestService(t, avatarMockOptions{
			userChatPhoto: &telego.ChatPhoto{
				BigFileID:       "local_big_id",
				BigFileUniqueID: "local_big_uid",
			},
			profilePhotosCount: 0,
			filePaths: map[string]string{
				"local_big_id": tmpFile,
			},
		})

		profile := svc.collectUserProfile(context.Background(), -1001, telego.User{ID: 50, FirstName: "Local"}, nil, "manual_check", true)
		if profile.Avatar == nil || !bytes.Equal(profile.Avatar.Bytes, localImg) {
			t.Fatalf("expected local file read directly, got %+v", profile.Avatar)
		}
		if len(*fileReqPaths) != 0 {
			t.Fatalf("expected no HTTP /file/ request when local file exists, got %v", *fileReqPaths)
		}
	})

	t.Run("remote --local absolute path strips token prefix for HTTP download", func(t *testing.T) {
		remoteImg := append(append([]byte(nil), testJPEGHeader...), []byte("REMOTE_LOCAL")...)
		svc, _, fileReqPaths := newAvatarTestService(t, avatarMockOptions{
			userChatPhoto: &telego.ChatPhoto{
				BigFileID:       "remote_big_id",
				BigFileUniqueID: "remote_big_uid",
			},
			profilePhotosCount: 0,
			filePaths: map[string]string{
				"remote_big_id": "/var/lib/telegram-bot-api/" + testBotToken + "/photos/file_7.jpg",
			},
			filePayloads: map[string][]byte{
				"photos/file_7.jpg": remoteImg,
			},
		})

		profile := svc.collectUserProfile(context.Background(), -1001, telego.User{ID: 51, FirstName: "Remote"}, nil, "manual_check", true)
		if profile.Avatar == nil || !bytes.Equal(profile.Avatar.Bytes, remoteImg) {
			t.Fatalf("expected normalized HTTP download to succeed, got %+v", profile.Avatar)
		}
		wantPath := "/file/bot" + testBotToken + "/photos/file_7.jpg"
		if len(*fileReqPaths) != 1 || (*fileReqPaths)[0] != wantPath {
			t.Fatalf("expected HTTP path %q, got %v", wantPath, *fileReqPaths)
		}
	})

	t.Run("local_file_dir remaps container --local path to different mount point", func(t *testing.T) {
		remappedImg := append(append([]byte(nil), testJPEGHeader...), []byte("REMAPPED_VOL")...)
		mountDir := t.TempDir()
		target := filepath.Join(mountDir, testBotToken, "photos", "file_9.jpg")
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(target, remappedImg, 0o640); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		svc, _, fileReqPaths := newAvatarTestService(t, avatarMockOptions{
			userChatPhoto: &telego.ChatPhoto{
				BigFileID:       "remap_big_id",
				BigFileUniqueID: "remap_big_uid",
			},
			profilePhotosCount: 0,
			filePaths: map[string]string{
				"remap_big_id": "/var/lib/telegram-bot-api/" + testBotToken + "/photos/file_9.jpg",
			},
		})
		svc.cfg.Telegram.LocalFileDir = mountDir

		profile := svc.collectUserProfile(context.Background(), -1001, telego.User{ID: 52, FirstName: "Remap"}, nil, "manual_check", true)
		if profile.Avatar == nil || !bytes.Equal(profile.Avatar.Bytes, remappedImg) {
			t.Fatalf("expected remapped local volume file read, got %+v", profile.Avatar)
		}
		if len(*fileReqPaths) != 0 {
			t.Fatalf("expected no HTTP /file/ request when remapped local file exists, got %v", *fileReqPaths)
		}
	})

	t.Run("local_file_dir blocks reading files outside configured directory", func(t *testing.T) {
		outsideDir := t.TempDir()
		outsideFile := filepath.Join(outsideDir, "secret.jpg")
		if err := os.WriteFile(outsideFile, append(append([]byte(nil), testJPEGHeader...), []byte("OUTSIDE")...), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		allowedDir := t.TempDir()

		svc, _, _ := newAvatarTestService(t, avatarMockOptions{
			filePaths: map[string]string{
				"escape_id": outsideFile,
			},
		})
		svc.cfg.Telegram.LocalFileDir = allowedDir

		_, err := svc.downloadAvatar(context.Background(), telego.PhotoSize{FileID: "escape_id", FileUniqueID: "u_escape"})
		if err == nil {
			t.Fatal("expected outside local file to be rejected and fail HTTP fallback")
		}
		if !strings.Contains(err.Error(), "not found under local_file_dir=") {
			t.Fatalf("expected local_file_dir hint in error, got: %v", err)
		}
	})

	t.Run("official api without api_url or local_file_dir does not read local disk", func(t *testing.T) {
		tmpFile := filepath.Join(t.TempDir(), "should_not_read.jpg")
		if err := os.WriteFile(tmpFile, append(append([]byte(nil), testJPEGHeader...), []byte("LOCAL")...), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		svc, _, fileReqPaths := newAvatarTestService(t, avatarMockOptions{
			filePaths: map[string]string{
				"abs_id": tmpFile,
			},
		})
		svc.cfg.Telegram.APIURL = ""
		svc.cfg.Telegram.LocalFileDir = ""

		_, err := svc.downloadAvatar(context.Background(), telego.PhotoSize{FileID: "abs_id", FileUniqueID: "u_abs"})
		if err == nil {
			t.Fatal("expected HTTP 404 instead of reading local disk when api_url and local_file_dir are empty")
		}
		if len(*fileReqPaths) != 1 {
			t.Fatalf("expected HTTP download attempt when local mode disabled, got %v", *fileReqPaths)
		}
	})

	t.Run("HTTP 404 error redacts bot token from file_path", func(t *testing.T) {
		svc, _, _ := newAvatarTestService(t, avatarMockOptions{
			filePaths: map[string]string{
				"missing_id": "/var/lib/telegram-bot-api/" + testBotToken + "/photos/missing.jpg",
			},
		})
		_, err := svc.downloadAvatar(context.Background(), telego.PhotoSize{FileID: "missing_id", FileUniqueID: "u_missing"})
		if err == nil {
			t.Fatal("expected HTTP 404 error")
		}
		if strings.Contains(err.Error(), testBotToken) {
			t.Fatalf("error must redact bot token: %v", err)
		}
		if !strings.Contains(err.Error(), "HTTP 404") || !strings.Contains(err.Error(), "<redacted>") {
			t.Fatalf("unexpected error format: %v", err)
		}
	})
}

func TestProfileHash_ReflectsAvatarChange(t *testing.T) {
	a := domain.UserProfile{
		UserID:            100,
		FirstName:         "Alice",
		ProfilePhotoCount: 1,
		Avatar:            &domain.AvatarImage{FileUniqueID: "uid_1"},
	}
	b := a
	b.Avatar = &domain.AvatarImage{FileUniqueID: "uid_2"}
	if a.ProfileHash() == b.ProfileHash() {
		t.Fatal("expected ProfileHash to change when avatar unique ID changes")
	}
}

func TestCollectUserProfile_LeanAudiosPersonalChannelAndGifts(t *testing.T) {
	const personalChanID int64 = -100998877

	svc, _, _ := newAvatarTestService(t, avatarMockOptions{
		userChatExtra: map[string]any{
			"personal_chat": map[string]any{
				"id":       personalChanID,
				"type":     "channel",
				"title":    "Alice's Notes",
				"username": "alice_notes",
			},
			"rating": map[string]any{
				"level":                5,
				"rating":               2400,
				"current_level_rating": 2000,
			},
		},
		profileAudiosCount: 12,
		profileAudios: []telego.Audio{
			{FileID: "a1", FileUniqueID: "au1", Title: "Clair de Lune", Performer: "Debussy", Duration: 300, FileName: "clair.mp3"},
			{FileID: "a2", FileUniqueID: "au2", Title: "Blue Bird", Performer: "Ikimonogakari", Duration: 215},
		},
		profileGiftsCount: 7,
		profileGifts: []map[string]any{
			{"type": "regular", "send_date": 1700000000, "gift": map[string]any{"id": "g1", "star_count": 25}},
		},
		forbidMethods: map[string]bool{
			"getUserPersonalChatMessages": true,
			"getChatMemberCount":          true,
		},
	})

	profile := svc.collectUserProfile(context.Background(), -1001, telego.User{ID: 60, FirstName: "Alice", IsPremium: true}, nil, "join_request", false)

	// Profile music: total count + first track name only.
	if profile.ProfileAudioCount != 12 {
		t.Fatalf("expected ProfileAudioCount=12, got %d", profile.ProfileAudioCount)
	}
	if profile.FirstProfileAudioTitle != "Debussy - Clair de Lune" {
		t.Fatalf("unexpected FirstProfileAudioTitle: %q", profile.FirstProfileAudioTitle)
	}

	// Basic personal channel metadata only.
	if profile.PersonalChat == nil {
		t.Fatal("expected PersonalChat to be collected")
	}
	if profile.PersonalChat.ID != personalChanID || profile.PersonalChat.Title != "Alice's Notes" || profile.PersonalChat.Username != "alice_notes" || profile.PersonalChat.Type != "channel" {
		t.Fatalf("unexpected PersonalChat: %+v", profile.PersonalChat)
	}

	// Profile gifts count.
	if profile.ProfileGiftCount != 7 {
		t.Fatalf("expected ProfileGiftCount=7, got %d", profile.ProfileGiftCount)
	}

	// Ensure Stars rating is never serialized into decision prompt.
	cfg := domain.DefaultGroupConfig(-1001, domain.GroupDefaults{Mode: domain.ModeJoinRequest, EnableAuthenticity: true})
	req := evaluator.BuildDecisionRequest(cfg, profile, "gemini-decision-2")
	if strings.Contains(req.Input[0].Text, `"rating"`) || strings.Contains(req.Input[0].Text, "Blue Bird") {
		t.Fatalf("unexpected extra fields in decision prompt:\n%s", req.Input[0].Text)
	}
	if !strings.Contains(req.Input[0].Text, `"first_profile_audio_title": "Debussy - Clair de Lune"`) {
		t.Fatalf("expected first_profile_audio_title in decision prompt:\n%s", req.Input[0].Text)
	}
}

func TestCollectUserProfile_FirstProfileAudioFallbackAndBestEffortErrors(t *testing.T) {
	const personalChanID int64 = -100555555
	svc, _, _ := newAvatarTestService(t, avatarMockOptions{
		userChatExtra: map[string]any{
			"personal_chat": map[string]any{
				"id":       personalChanID,
				"type":     "channel",
				"title":    "Private Diary",
				"username": "",
			},
			"first_profile_audio": map[string]any{
				"file_id":        "fa1",
				"file_unique_id": "fau1",
				"duration":       185,
				"title":          "Gymnopedie No.1",
				"performer":      "Erik Satie",
			},
		},
		profileAudiosErr: true,
		profileGiftsErr:  true,
	})

	profile := svc.collectUserProfile(context.Background(), -1001, telego.User{ID: 61, FirstName: "Bob"}, nil, "manual_check", false)

	// Falls back cleanly to FirstProfileAudio when getUserProfileAudios fails.
	if profile.ProfileAudioCount != 1 {
		t.Fatalf("expected ProfileAudioCount=1 via FirstProfileAudio fallback, got %d", profile.ProfileAudioCount)
	}
	if profile.FirstProfileAudioTitle != "Erik Satie - Gymnopedie No.1" {
		t.Fatalf("unexpected fallback audio title: %q", profile.FirstProfileAudioTitle)
	}
	if profile.PersonalChat == nil || profile.PersonalChat.ID != personalChanID || profile.PersonalChat.Title != "Private Diary" {
		t.Fatalf("expected base PersonalChat preserved, got %+v", profile.PersonalChat)
	}
	if profile.ProfileGiftCount != 0 {
		t.Fatalf("expected ProfileGiftCount=0 on getUserGifts error, got %d", profile.ProfileGiftCount)
	}
}

func TestProfileHash_ReflectsAudiosGiftsAndPersonalChat(t *testing.T) {
	base := domain.UserProfile{
		UserID:    200,
		FirstName: "Carol",
		PersonalChat: &domain.LinkedChatInfo{
			ID:       -10010,
			Title:    "Blog",
			Username: "carol_blog",
			Type:     "channel",
		},
		ProfileAudioCount:      2,
		FirstProfileAudioTitle: "Debussy - Clair de Lune",
		ProfileGiftCount:       3,
	}

	audioTitleChanged := base
	audioTitleChanged.FirstProfileAudioTitle = "Satie - Gymnopedie"
	if base.ProfileHash() == audioTitleChanged.ProfileHash() {
		t.Fatal("expected ProfileHash to change when FirstProfileAudioTitle changes")
	}

	audioCountChanged := base
	audioCountChanged.ProfileAudioCount = 3
	if base.ProfileHash() == audioCountChanged.ProfileHash() {
		t.Fatal("expected ProfileHash to change when ProfileAudioCount changes")
	}

	giftChanged := base
	giftChanged.ProfileGiftCount = 4
	if base.ProfileHash() == giftChanged.ProfileHash() {
		t.Fatal("expected ProfileHash to change when ProfileGiftCount changes")
	}
}

func TestResolveCheckTarget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		method := parts[len(parts)-1]
		w.Header().Set("Content-Type", "application/json")

		switch method {
		case "getChatMember":
			uid := int64(payload["user_id"].(float64))
			switch uid {
			case 101:
				_, _ = w.Write([]byte(`{"ok":true,"result":{"status":"member","user":{"id":101,"is_bot":false,"first_name":"Alice","username":"alice"}}}`))
			case 102:
				_, _ = w.Write([]byte(`{"ok":true,"result":{"status":"member","user":{"id":102,"is_bot":true,"first_name":"HelperBot","username":"helper_bot"}}}`))
			default:
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: user not found"}`))
			}
		case "getChat":
			cid := int64(payload["chat_id"].(float64))
			switch cid {
			case 103:
				_, _ = w.Write([]byte(`{"ok":true,"result":{"id":103,"type":"private","first_name":"Bob","username":"bob"}}`))
			case 104:
				_, _ = w.Write([]byte(`{"ok":true,"result":{"id":104,"type":"channel","title":"News Channel"}}`))
			default:
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`))
			}
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		}
	}))
	t.Cleanup(srv.Close)

	tgBot, err := telego.NewBot(testBotToken, telego.WithAPIServer(srv.URL))
	if err != nil {
		t.Fatalf("telego.NewBot: %v", err)
	}
	svc := &Service{bot: tgBot, logger: slog.Default()}
	ctx := context.Background()

	t.Run("id resolved via getChatMember normal user", func(t *testing.T) {
		u, key := svc.resolveCheckTarget(ctx, -1001, telego.Message{}, []string{"101"})
		if key != "" || u.ID != 101 || u.FirstName != "Alice" {
			t.Fatalf("got user=%+v key=%q", u, key)
		}
	})

	t.Run("id resolved via getChatMember bot rejected", func(t *testing.T) {
		_, key := svc.resolveCheckTarget(ctx, -1001, telego.Message{}, []string{"102"})
		if key != i18n.KeyCmdCheckNotUser {
			t.Fatalf("expected KeyCmdCheckNotUser, got %q", key)
		}
	})

	t.Run("id resolved via getChat private user", func(t *testing.T) {
		u, key := svc.resolveCheckTarget(ctx, -1001, telego.Message{}, []string{"103"})
		if key != "" || u.ID != 103 || u.FirstName != "Bob" {
			t.Fatalf("got user=%+v key=%q", u, key)
		}
	})

	t.Run("id resolved via getChat non-private channel rejected", func(t *testing.T) {
		_, key := svc.resolveCheckTarget(ctx, -1001, telego.Message{}, []string{"104"})
		if key != i18n.KeyCmdCheckNotUser {
			t.Fatalf("expected KeyCmdCheckNotUser, got %q", key)
		}
	})

	t.Run("unseen user id returns not_found instead of unknown evaluation", func(t *testing.T) {
		_, key := svc.resolveCheckTarget(ctx, -1001, telego.Message{}, []string{"999999999"})
		if key != i18n.KeyCmdCheckNotFound {
			t.Fatalf("expected KeyCmdCheckNotFound, got %q", key)
		}
	})

	t.Run("negative channel or group id rejected", func(t *testing.T) {
		_, key := svc.resolveCheckTarget(ctx, -1001, telego.Message{}, []string{"-100123456789"})
		if key != i18n.KeyCmdCheckNotUser {
			t.Fatalf("expected KeyCmdCheckNotUser, got %q", key)
		}
	})

	t.Run("reply to normal user succeeds", func(t *testing.T) {
		msg := telego.Message{
			ReplyToMessage: &telego.Message{
				From: &telego.User{ID: 201, FirstName: "Carol"},
			},
		}
		u, key := svc.resolveCheckTarget(ctx, -1001, msg, nil)
		if key != "" || u.ID != 201 || u.FirstName != "Carol" {
			t.Fatalf("got user=%+v key=%q", u, key)
		}
	})

	t.Run("reply to bot rejected", func(t *testing.T) {
		msg := telego.Message{
			ReplyToMessage: &telego.Message{
				From: &telego.User{ID: 202, IsBot: true, FirstName: "SomeBot"},
			},
		}
		_, key := svc.resolveCheckTarget(ctx, -1001, msg, nil)
		if key != i18n.KeyCmdCheckNotUser {
			t.Fatalf("expected KeyCmdCheckNotUser, got %q", key)
		}
	})

	t.Run("reply to channel or anonymous admin sender_chat rejected", func(t *testing.T) {
		msg := telego.Message{
			ReplyToMessage: &telego.Message{
				From:       &telego.User{ID: 777000, FirstName: "Telegram"},
				SenderChat: &telego.Chat{ID: -100555, Type: "channel", Title: "Linked Channel"},
			},
		}
		_, key := svc.resolveCheckTarget(ctx, -1001, msg, nil)
		if key != i18n.KeyCmdCheckNotUser {
			t.Fatalf("expected KeyCmdCheckNotUser, got %q", key)
		}
	})

	t.Run("reply with nil From rejected as not_user", func(t *testing.T) {
		msg := telego.Message{
			ReplyToMessage: &telego.Message{
				SenderChat: &telego.Chat{ID: -100555, Type: "supergroup", Title: "Anon Group"},
			},
		}
		_, key := svc.resolveCheckTarget(ctx, -1001, msg, nil)
		if key != i18n.KeyCmdCheckNotUser {
			t.Fatalf("expected KeyCmdCheckNotUser, got %q", key)
		}
	})

	t.Run("no reply and no args returns usage", func(t *testing.T) {
		_, key := svc.resolveCheckTarget(ctx, -1001, telego.Message{}, nil)
		if key != i18n.KeyCmdCheckUsage {
			t.Fatalf("expected KeyCmdCheckUsage, got %q", key)
		}
	})
}

func makeAnimatedGIF(t *testing.T, w, h int) []byte {
	t.Helper()
	palette := color.Palette{color.White, color.RGBA{R: 220, G: 40, B: 40, A: 255}, color.RGBA{R: 40, G: 40, B: 220, A: 255}}
	f1 := image.NewPaletted(image.Rect(0, 0, w, h), palette)
	f2 := image.NewPaletted(image.Rect(0, 0, w, h), palette)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			f1.SetColorIndex(x, y, 1)
			f2.SetColorIndex(x, y, 2)
		}
	}
	var buf bytes.Buffer
	err := gif.EncodeAll(&buf, &gif.GIF{
		Image: []*image.Paletted{f1, f2},
		Delay: []int{10, 10},
	})
	if err != nil {
		t.Fatalf("encode gif: %v", err)
	}
	return buf.Bytes()
}

func TestDownloadAvatar_ConvertsAnimatedGIFToCompressedJPEG(t *testing.T) {
	gifData := makeAnimatedGIF(t, 800, 400)
	svc, _, _ := newAvatarTestService(t, avatarMockOptions{
		profilePhotosCount: 1,
		profilePhotos: [][]telego.PhotoSize{
			{{FileID: "gif1", FileUniqueID: "ugif1", Width: 800, Height: 400}},
		},
		filePaths: map[string]string{
			"gif1": "photos/anim.gif",
		},
		filePayloads: map[string][]byte{
			"photos/anim.gif": gifData,
		},
	})

	profile := svc.collectUserProfile(context.Background(), -1001, telego.User{ID: 77, FirstName: "Anim"}, nil, "join_request", true)
	if profile.Avatar == nil {
		t.Fatal("expected converted avatar to be attached")
	}
	if profile.Avatar.MIMEType != "image/jpeg" {
		t.Fatalf("expected image/jpeg, got %q", profile.Avatar.MIMEType)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(profile.Avatar.Bytes))
	if err != nil {
		t.Fatalf("converted avatar is not valid JPEG: %v", err)
	}
	if cfg.Width != 640 || cfg.Height != 320 {
		t.Fatalf("expected downscaled 640x320 JPEG, got %dx%d", cfg.Width, cfg.Height)
	}
	if profile.Avatar.Width != 640 || profile.Avatar.Height != 320 {
		t.Fatalf("expected avatar metadata 640x320, got %dx%d", profile.Avatar.Width, profile.Avatar.Height)
	}
}
