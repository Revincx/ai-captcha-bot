package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/revincx/ai-captcha-bot/internal/config"
)

func TestNewTelegoBot_CustomAPIURL(t *testing.T) {
	const testToken = "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghi"

	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"id":123456789,"is_bot":true,"first_name":"TestBot","username":"test_bot"}}`))
	}))
	defer srv.Close()

	bot, err := newTelegoBot(config.TelegramConfig{
		Token:  testToken,
		APIURL: srv.URL,
	})
	if err != nil {
		t.Fatalf("newTelegoBot failed: %v", err)
	}

	me, err := bot.GetMe(context.Background())
	if err != nil {
		t.Fatalf("GetMe against custom api_url failed: %v", err)
	}
	if me.Username != "test_bot" {
		t.Fatalf("unexpected bot username: %q", me.Username)
	}
	wantPath := "/bot" + testToken + "/getMe"
	if gotPath != wantPath {
		t.Fatalf("expected request path %q, got %q", wantPath, gotPath)
	}

	dlURL := bot.FileDownloadURL("photos/file_0.jpg")
	wantDLURL := srv.URL + "/file/bot" + testToken + "/photos/file_0.jpg"
	if dlURL != wantDLURL {
		t.Fatalf("expected file download URL %q, got %q", wantDLURL, dlURL)
	}
}

func TestNewTelegoBot_DefaultAPIURL(t *testing.T) {
	const testToken = "123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghi"

	bot, err := newTelegoBot(config.TelegramConfig{Token: testToken})
	if err != nil {
		t.Fatalf("newTelegoBot failed: %v", err)
	}
	dlURL := bot.FileDownloadURL("photos/file_0.jpg")
	if !strings.HasPrefix(dlURL, "https://api.telegram.org/file/bot"+testToken+"/") {
		t.Fatalf("expected default official api.telegram.org file URL, got %q", dlURL)
	}
}

func TestRedactURL(t *testing.T) {
	if got := redactURL(""); got != "default" {
		t.Fatalf("expected default, got %q", got)
	}
	if got := redactURL("http://127.0.0.1:8081"); got != "http://127.0.0.1:8081" {
		t.Fatalf("unexpected plain url: %q", got)
	}
	got := redactURL("https://user:secret@bot-api.example.com/proxy")
	if strings.Contains(got, "secret") {
		t.Fatalf("expected password to be redacted, got %q", got)
	}
	if got != "https://user:xxxxx@bot-api.example.com/proxy" {
		t.Fatalf("unexpected redacted url: %q", got)
	}
}
