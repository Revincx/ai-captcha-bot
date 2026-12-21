package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/revincx/ai-captcha-bot/internal/config"
)

func testQuestions() map[string]QuestionSpec {
	return map[string]QuestionSpec{
		"spam_score": {
			Type:          QuestionScore,
			Instructions:  "Rate spam risk.",
			ScoreCriteria: []string{"Clearly benign: normal", "Low risk: minor", "Moderate: ambiguous", "High risk: promo", "Definite spam: scam"},
		},
		"avatar_risk": {
			Type:         QuestionNoul,
			Instructions: "Does the avatar contain spam/QR/NSFW?",
		},
		"overall_risk": {
			Type:         QuestionChoice,
			Instructions: "Classify overall risk.",
			ChoiceCriteria: map[string]string{
				"safe":       "Safe user",
				"suspicious": "Suspicious",
				"high_risk":  "High risk",
			},
		},
	}
}

func makeTestGIF(t *testing.T, w, h int) []byte {
	t.Helper()
	palette := color.Palette{color.Transparent, color.RGBA{R: 255, G: 0, B: 0, A: 255}, color.RGBA{R: 0, G: 128, B: 255, A: 255}}
	f1 := image.NewPaletted(image.Rect(0, 0, w, h), palette)
	f2 := image.NewPaletted(image.Rect(0, 0, w, h), palette)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if (x+y)%2 == 0 {
				f1.SetColorIndex(x, y, 1)
			} else {
				f1.SetColorIndex(x, y, 0)
			}
			f2.SetColorIndex(x, y, 2)
		}
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{Image: []*image.Paletted{f1, f2}, Delay: []int{10, 10}}); err != nil {
		t.Fatalf("encode gif: %v", err)
	}
	return buf.Bytes()
}

func TestProvider_RequiresModelAndAPIKey(t *testing.T) {
	types := []string{config.ProviderGemini, config.ProviderOpenAI, config.ProviderJev}
	for _, typ := range types {
		t.Run(typ+"_missing_model", func(t *testing.T) {
			if _, err := newProvider(context.Background(), "p", config.ProviderConfig{Type: typ, APIKey: "k"}, nil, 0); err == nil {
				t.Fatalf("expected error for missing model on %s", typ)
			}
		})
		t.Run(typ+"_missing_api_key", func(t *testing.T) {
			if _, err := newProvider(context.Background(), "p", config.ProviderConfig{Type: typ, Model: "m"}, nil, 0); err == nil {
				t.Fatalf("expected error for missing api_key on %s", typ)
			}
		})
	}
	if _, err := newProvider(context.Background(), "legacy", config.ProviderConfig{Type: "openrouter", Model: "m", APIKey: "k"}, nil, 0); err == nil {
		t.Fatal("expected error for legacy provider type openrouter")
	}
}

func TestGeminiProvider_MultimodalAndHeaders(t *testing.T) {
	gifBytes := makeTestGIF(t, 800, 400)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if r.Header.Get("x-goog-api-key") != "gemini-secret" {
			t.Errorf("missing or wrong x-goog-api-key: %q", r.Header.Get("x-goog-api-key"))
		}
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatalf("unmarshal req: %v", err)
		}
		if req["model"] != "gemini-decision-2" {
			t.Errorf("unexpected model: %v", req["model"])
		}
		parts, ok := req["input"].([]any)
		if !ok || len(parts) != 2 {
			t.Fatalf("expected 2 multimodal input parts, got %T %v", req["input"], req["input"])
		}
		imgPart := parts[1].(map[string]any)
		if imgPart["type"] != "image" || imgPart["mime_type"] != "image/jpeg" {
			t.Errorf("expected converted image/jpeg part, got %v", imgPart)
		}
		decoded, err := base64.StdEncoding.DecodeString(imgPart["data"].(string))
		if err != nil {
			t.Fatalf("decode sent base64: %v", err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(decoded))
		if err != nil || cfg.Width != 640 || cfg.Height != 320 {
			t.Fatalf("expected compressed 640x320 jpeg, err=%v cfg=%+v", err, cfg)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "gemini-decision-2",
			"answers": {
				"spam_score": {"type": "score", "score": 3.2, "confidence": 0.91, "probabilities": {"3": 0.8, "4": 0.2}},
				"avatar_risk": {"type": "noul", "noul": 0.87, "confidence": 0.87},
				"overall_risk": {"type": "choice", "choice": "high_risk", "confidence": 0.95, "probabilities": {"safe": 0.01, "suspicious": 0.04, "high_risk": 0.95}}
			},
			"usage": {"total_input_tokens": 210, "total_output_tokens": 0, "total_tokens": 210}
		}`))
	}))
	defer srv.Close()

	// Verify default endpoint when base_url is omitted.
	defP, err := NewGeminiProvider("gdef", config.ProviderConfig{
		Type:   config.ProviderGemini,
		Model:  "gemini-decision-2",
		APIKey: "k",
	}, nil, 0)
	if err != nil || defP.endpoint != config.DefaultGeminiEndpoint {
		t.Fatalf("unexpected default gemini endpoint: %v %q", err, defP.endpoint)
	}

	p, err := NewGeminiProvider("gem", config.ProviderConfig{
		Type:    config.ProviderGemini,
		Model:   "gemini-decision-2",
		APIKey:  "gemini-secret",
		BaseURL: srv.URL,
	}, srv.Client(), 0)
	if err != nil {
		t.Fatalf("NewGeminiProvider: %v", err)
	}

	resp, err := p.Decide(context.Background(), &DecisionRequest{
		Input: []InputPart{
			{Kind: KindText, Text: "user profile"},
			{Kind: KindImage, MIMEType: "image/gif", Data: gifBytes},
		},
		Questions: testQuestions(),
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if resp.Answers["spam_score"].Score == nil || *resp.Answers["spam_score"].Score != 3.2 {
		t.Fatalf("unexpected spam_score: %+v", resp.Answers["spam_score"])
	}
	if resp.Answers["avatar_risk"].Noul == nil || *resp.Answers["avatar_risk"].Noul != 0.87 {
		t.Fatalf("unexpected avatar_risk: %+v", resp.Answers["avatar_risk"])
	}
	if resp.Answers["overall_risk"].Choice != "high_risk" {
		t.Fatalf("unexpected overall_risk: %+v", resp.Answers["overall_risk"])
	}
	if resp.Usage.InputTokens != 210 || resp.Usage.OutputTokens != 0 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}
}

func TestOpenAIProvider_MultimodalAndResponses(t *testing.T) {
	imgBytes := []byte("fake-jpeg-bytes")
	var callCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if callCount.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limit"}}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer oa-key" {
			t.Errorf("wrong auth header: %q", r.Header.Get("Authorization"))
		}
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatalf("unmarshal req: %v", err)
		}
		if req["model"] != "gpt-6-luna" {
			t.Errorf("unexpected model: %v", req["model"])
		}
		msgs, ok := req["input"].([]any)
		if !ok || len(msgs) != 1 {
			t.Fatalf("expected 1 input message, got %T %v", req["input"], req["input"])
		}
		msg := msgs[0].(map[string]any)
		if msg["role"] != "user" {
			t.Errorf("expected role=user, got %v", msg["role"])
		}
		content := msg["content"].([]any)
		if len(content) != 2 {
			t.Fatalf("expected 2 content parts, got %d", len(content))
		}
		if content[0].(map[string]any)["type"] != "input_text" {
			t.Errorf("expected input_text, got %v", content[0])
		}
		imgPart := content[1].(map[string]any)
		if imgPart["type"] != "input_image" || !strings.HasPrefix(imgPart["image_url"].(string), "data:image/jpeg;base64,") {
			t.Errorf("unexpected input_image part: %v", imgPart)
		}

		// Questions must be sorted deterministically: avatar_risk, overall_risk, spam_score.
		qs := req["questions"].([]any)
		if len(qs) != 3 {
			t.Fatalf("expected 3 questions, got %d", len(qs))
		}
		q0 := qs[0].(map[string]any)
		q1 := qs[1].(map[string]any)
		q2 := qs[2].(map[string]any)
		if q0["name"] != "avatar_risk" || q0["type"] != "predicate" {
			t.Fatalf("unexpected q0: %v", q0)
		}
		if q1["name"] != "overall_risk" || q1["type"] != "choice" {
			t.Fatalf("unexpected q1: %v", q1)
		}
		choices := q1["choices"].([]any)
		if len(choices) != 3 || choices[0].(map[string]any)["value"] != "high_risk" {
			t.Fatalf("expected sorted choices, got %v", choices)
		}
		if q2["name"] != "spam_score" || q2["type"] != "score" {
			t.Fatalf("unexpected q2: %v", q2)
		}
		levels := q2["levels"].([]any)
		if len(levels) != 5 || levels[0].(map[string]any)["label"] != "Clearly benign" {
			t.Fatalf("unexpected levels: %v", levels)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "gpt-6-luna",
			"answers": [
				{"type": "predicate", "name": "avatar_risk", "probability": 0.72},
				{"type": "choice", "name": "overall_risk", "choice": "suspicious", "confidence": 0.81, "probabilities": [{"value": "safe", "probability": 0.1}, {"value": "suspicious", "probability": 0.81}, {"value": "high_risk", "probability": 0.09}]},
				{"type": "score", "name": "spam_score", "score": 2.3, "confidence": 0.76, "probabilities": [{"value": 2, "label": "Moderate", "probability": 0.7}, {"value": 3, "label": "High risk", "probability": 0.3}]}
			],
			"usage": {"input_tokens": 180, "output_tokens": 0, "total_tokens": 180}
		}`))
	}))
	defer srv.Close()

	defP, err := NewOpenAIProvider("oadef", config.ProviderConfig{
		Type:   config.ProviderOpenAI,
		Model:  "gpt-6-luna",
		APIKey: "k",
	}, nil, 0)
	if err != nil || defP.endpoint != config.DefaultOpenAIEndpoint {
		t.Fatalf("unexpected default openai endpoint: %v %q", err, defP.endpoint)
	}

	p, err := NewOpenAIProvider("oa", config.ProviderConfig{
		Type:    config.ProviderOpenAI,
		Model:   "gpt-6-luna",
		APIKey:  "oa-key",
		BaseURL: srv.URL,
	}, srv.Client(), 1)
	if err != nil {
		t.Fatalf("NewOpenAIProvider: %v", err)
	}

	resp, err := p.Decide(context.Background(), &DecisionRequest{
		Input: []InputPart{
			{Kind: KindText, Text: "profile data"},
			{Kind: KindImage, MIMEType: "image/jpeg", Data: imgBytes},
		},
		Questions: testQuestions(),
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if callCount.Load() != 2 {
		t.Fatalf("expected 1 retry (2 calls), got %d", callCount.Load())
	}
	if resp.Answers["avatar_risk"].Noul == nil || *resp.Answers["avatar_risk"].Noul != 0.72 {
		t.Fatalf("unexpected avatar_risk: %+v", resp.Answers["avatar_risk"])
	}
	if resp.Answers["overall_risk"].Choice != "suspicious" || resp.Answers["overall_risk"].Probabilities["suspicious"] != 0.81 {
		t.Fatalf("unexpected overall_risk: %+v", resp.Answers["overall_risk"])
	}
	if resp.Answers["spam_score"].Score == nil || *resp.Answers["spam_score"].Score != 2.3 || resp.Answers["spam_score"].Probabilities["2"] != 0.7 || resp.Answers["spam_score"].Legend["2"] != "Moderate" {
		t.Fatalf("unexpected spam_score: %+v", resp.Answers["spam_score"])
	}
	if resp.Usage.InputTokens != 180 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}
}

func TestOpenAIProvider_RefusalReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"model": "gpt-6-luna",
			"answers": [{"type": "refusal", "name": "avatar_risk"}],
			"usage": {"input_tokens": 20, "output_tokens": 0}
		}`))
	}))
	defer srv.Close()

	p, err := NewOpenAIProvider("oa", config.ProviderConfig{
		Type:    config.ProviderOpenAI,
		Model:   "gpt-6-luna",
		APIKey:  "oa-key",
		BaseURL: srv.URL,
	}, srv.Client(), 0)
	if err != nil {
		t.Fatalf("NewOpenAIProvider: %v", err)
	}
	_, err = p.Decide(context.Background(), &DecisionRequest{
		Input:     []InputPart{{Kind: KindText, Text: "x"}},
		Questions: map[string]QuestionSpec{"avatar_risk": testQuestions()["avatar_risk"]},
	})
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("expected refusal error, got %v", err)
	}
}

func TestJevProvider_TextAndMultimodalAssets(t *testing.T) {
	// 1. Text-only omits assets and TypeSafe-Danger-Zone-Images header.
	t.Run("text_only", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get(typeSafeDangerZoneImagesHeader) != "" {
				t.Errorf("text-only request must not set %s", typeSafeDangerZoneImagesHeader)
			}
			body, _ := io.ReadAll(r.Body)
			var req map[string]any
			_ = json.Unmarshal(body, &req)
			if _, ok := req["assets"]; ok {
				t.Errorf("text-only request must not include assets")
			}
			if _, ok := req["state"].(string); !ok {
				t.Errorf("expected string state for text-only, got %T", req["state"])
			}
			_, _ = w.Write([]byte(`{
				"model": "jev-1.16.0",
				"answers": {"avatar_risk": {"type": "noul", "noul": 0.12}},
				"usage": {"input_tokens": 50, "output_tokens": 0}
			}`))
		}))
		defer srv.Close()

		p, err := NewJevProvider("jev", config.ProviderConfig{
			Type:    config.ProviderJev,
			Model:   "jev-1.16.0",
			APIKey:  "jev-key",
			BaseURL: srv.URL,
		}, srv.Client(), 0)
		if err != nil {
			t.Fatalf("NewJevProvider: %v", err)
		}
		resp, err := p.Decide(context.Background(), &DecisionRequest{
			Input:     []InputPart{{Kind: KindText, Text: "plain text"}},
			Questions: map[string]QuestionSpec{"avatar_risk": testQuestions()["avatar_risk"]},
		})
		if err != nil {
			t.Fatalf("Decide: %v", err)
		}
		if resp.Answers["avatar_risk"].Noul == nil || *resp.Answers["avatar_risk"].Noul != 0.12 {
			t.Fatalf("unexpected answer: %+v", resp.Answers["avatar_risk"])
		}
	})

	// 2. Multimodal with GIF -> compressed JPEG + OpenRouter-style array probabilities & prompt_tokens + arbitrary model name.
	t.Run("multimodal_gif_and_openrouter_compat", func(t *testing.T) {
		gifBytes := makeTestGIF(t, 700, 700)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer or-jev-key" {
				t.Errorf("wrong auth header: %q", r.Header.Get("Authorization"))
			}
			if r.Header.Get(typeSafeDangerZoneImagesHeader) != "true" {
				t.Errorf("expected %s: true", typeSafeDangerZoneImagesHeader)
			}
			body, _ := io.ReadAll(r.Body)
			var req map[string]any
			_ = json.Unmarshal(body, &req)
			stateArr, ok := req["state"].([]any)
			if !ok || len(stateArr) != 2 {
				t.Fatalf("expected 2-item state array, got %T %v", req["state"], req["state"])
			}
			ref, ok := stateArr[1].(string)
			if !ok || ref == "" {
				t.Fatalf("expected string asset ref in state[1], got %T", stateArr[1])
			}
			assets := req["assets"].(map[string]any)
			asset := assets[ref].(map[string]any)
			if asset["type"] != "image" || asset["format"] != "jpg" {
				t.Fatalf("expected image/jpg asset, got %v", asset)
			}
			b64 := asset["data_base64"].(string)
			if strings.HasPrefix(b64, "data:") {
				t.Fatalf("data_base64 must not contain data: prefix")
			}
			decoded, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				t.Fatalf("decode asset base64: %v", err)
			}
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(decoded))
			if err != nil || cfg.Width != 640 || cfg.Height != 640 {
				t.Fatalf("expected resized 640x640 jpeg, err=%v cfg=%+v", err, cfg)
			}

			_, _ = w.Write([]byte(`{
				"model": "typesafe/jev-1.13",
				"answers": {
					"spam_score": {
						"type": "score",
						"score": 1.0,
						"confidence": 0.8,
						"probabilities": [{"value": "0", "probability": 0.2}, {"value": "1", "probability": 0.8}]
					},
					"overall_risk": {"type": "choice", "choice": "safe", "confidence": 0.9}
				},
				"usage": {"prompt_tokens": 150, "completion_tokens": null}
			}`))
		}))
		defer srv.Close()

		defP, err := NewJevProvider("jdef", config.ProviderConfig{
			Type:   config.ProviderJev,
			Model:  "jev-1.16.0",
			APIKey: "k",
		}, nil, 0)
		if err != nil || defP.endpoint != config.DefaultJevEndpoint {
			t.Fatalf("unexpected default jev endpoint: %v %q", err, defP.endpoint)
		}

		// User-supplied older model string must NOT be rejected by code.
		p, err := NewJevProvider("jev", config.ProviderConfig{
			Type:    config.ProviderJev,
			Model:   "typesafe/jev-1.13",
			APIKey:  "or-jev-key",
			BaseURL: srv.URL,
		}, srv.Client(), 0)
		if err != nil {
			t.Fatalf("NewJevProvider: %v", err)
		}
		resp, err := p.Decide(context.Background(), &DecisionRequest{
			Input: []InputPart{
				{Kind: KindText, Text: "profile json"},
				{Kind: KindImage, MIMEType: "image/gif", Data: gifBytes},
			},
			Questions: map[string]QuestionSpec{
				"spam_score":   testQuestions()["spam_score"],
				"overall_risk": testQuestions()["overall_risk"],
			},
		})
		if err != nil {
			t.Fatalf("Decide: %v", err)
		}
		if resp.Answers["spam_score"].Probabilities["1"] != 0.8 {
			t.Fatalf("expected array probabilities parsed, got %+v", resp.Answers["spam_score"].Probabilities)
		}
		if resp.Usage.InputTokens != 150 || resp.Usage.OutputTokens != 0 {
			t.Fatalf("unexpected usage: %+v", resp.Usage)
		}
	})

	// 3. Unsupported image format (WebP) fails fast.
	t.Run("unsupported_webp_error", func(t *testing.T) {
		p, _ := NewJevProvider("jev", config.ProviderConfig{
			Type:    config.ProviderJev,
			Model:   "jev-1.16.0",
			APIKey:  "k",
			BaseURL: "https://example.invalid",
		}, nil, 0)
		_, err := p.Decide(context.Background(), &DecisionRequest{
			Input: []InputPart{
				{Kind: KindText, Text: "x"},
				{Kind: KindImage, MIMEType: "image/webp", Data: []byte("RIFFxxxxWEBP")},
			},
			Questions: map[string]QuestionSpec{"avatar_risk": testQuestions()["avatar_risk"]},
		})
		if err == nil || !strings.Contains(err.Error(), "image/webp") {
			t.Fatalf("expected webp format error, got %v", err)
		}
	})
}

func TestJevProvider_RefusalReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"model": "jev-1.16.0",
			"answers": {"avatar_risk": {"type": "refusal"}},
			"usage": {"input_tokens": 10, "output_tokens": 0}
		}`))
	}))
	defer srv.Close()

	p, _ := NewJevProvider("jev", config.ProviderConfig{
		Type:    config.ProviderJev,
		Model:   "jev-1.16.0",
		APIKey:  "k",
		BaseURL: srv.URL,
	}, srv.Client(), 0)
	_, err := p.Decide(context.Background(), &DecisionRequest{
		Input:     []InputPart{{Kind: KindText, Text: "x"}},
		Questions: map[string]QuestionSpec{"avatar_risk": testQuestions()["avatar_risk"]},
	})
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("expected refusal error, got %v", err)
	}
}

func TestProvider_NoRetryOn400(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid question"}}`))
	}))
	defer srv.Close()

	p, _ := NewGeminiProvider("g", config.ProviderConfig{
		Type:    config.ProviderGemini,
		Model:   "gemini-decision-2",
		APIKey:  "k",
		BaseURL: srv.URL,
	}, srv.Client(), 3)

	_, err := p.Decide(context.Background(), &DecisionRequest{
		Input:     []InputPart{{Kind: KindText, Text: "x"}},
		Questions: map[string]QuestionSpec{"q": {Type: QuestionNoul, Instructions: "ok?"}},
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if calls.Load() != 1 {
		t.Fatalf("expected no retry on HTTP 400, got %d calls", calls.Load())
	}
}

func TestProvider_DebugAndInfoLoggingRedactsSecretsAndImages(t *testing.T) {
	imgBytes := []byte("super-secret-raw-image-payload")
	imgB64 := base64.StdEncoding.EncodeToString(imgBytes)

	mapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "test-model",
			"answers": {
				"spam_score": {"type": "score", "score": 1.5, "confidence": 0.88, "probabilities": {"1": 0.5, "2": 0.5}}
			},
			"usage": {"total_input_tokens": 111, "total_output_tokens": 0, "total_tokens": 111}
		}`))
	}))
	defer mapSrv.Close()

	openAISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "gpt-6-luna",
			"answers": [
				{"type": "score", "name": "spam_score", "score": 1.5, "confidence": 0.88, "probabilities": [0.1, 0.4, 0.5]}
			],
			"usage": {"input_tokens": 111, "output_tokens": 0, "total_tokens": 111}
		}`))
	}))
	defer openAISrv.Close()

	req := &DecisionRequest{
		Input: []InputPart{
			{Kind: KindText, Text: "prompt-profile-sentinel"},
			{Kind: KindImage, MIMEType: "image/jpeg", Data: imgBytes},
		},
		Questions: map[string]QuestionSpec{
			"spam_score": testQuestions()["spam_score"],
		},
	}

	cases := []struct {
		name     string
		aiCfg    config.AIConfig
		secret   string
		wantOmit string
		client   *http.Client
	}{
		{
			name: "gemini",
			aiCfg: config.AIConfig{
				DefaultProvider: "gem",
				Providers: map[string]config.ProviderConfig{
					"gem": {Type: config.ProviderGemini, Model: "gemini-decision-2", APIKey: "gemini-top-secret-key", BaseURL: mapSrv.URL},
				},
			},
			secret:   "gemini-top-secret-key",
			wantOmit: "<omitted image/jpeg 30 bytes>",
			client:   mapSrv.Client(),
		},
		{
			name: "openai",
			aiCfg: config.AIConfig{
				DefaultProvider: "oa",
				Providers: map[string]config.ProviderConfig{
					"oa": {Type: config.ProviderOpenAI, Model: "gpt-6-luna", APIKey: "openai-top-secret-key", BaseURL: openAISrv.URL},
				},
			},
			secret:   "openai-top-secret-key",
			wantOmit: "<omitted image/jpeg 30 bytes>",
			client:   openAISrv.Client(),
		},
		{
			name: "jev",
			aiCfg: config.AIConfig{
				DefaultProvider: "jev",
				Providers: map[string]config.ProviderConfig{
					"jev": {Type: config.ProviderJev, Model: "jev-1.16.0", APIKey: "jev-top-secret-key", BaseURL: mapSrv.URL},
				},
			},
			secret:   "jev-top-secret-key",
			wantOmit: "<omitted image/jpg 30 bytes>",
			client:   mapSrv.Client(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			reg, err := NewRegistry(context.Background(), tc.aiCfg, tc.client, logger)
			if err != nil {
				t.Fatalf("NewRegistry: %v", err)
			}
			if _, err := reg.Default().Decide(context.Background(), req); err != nil {
				t.Fatalf("Decide: %v", err)
			}
			logs := buf.String()
			for _, must := range []string{
				"ai decisions request",
				"request_json=",
				"prompt-profile-sentinel",
				"Rate spam risk.",
				tc.wantOmit,
				"ai decisions response",
				"response_json=",
				"ai decisions call completed",
			} {
				if !strings.Contains(logs, must) {
					t.Fatalf("expected logs to contain %q, got:\n%s", must, logs)
				}
			}
			if strings.Contains(logs, tc.secret) {
				t.Fatalf("secret leaked into logs:\n%s", logs)
			}
			if strings.Contains(logs, imgB64) {
				t.Fatalf("raw base64 image leaked into logs:\n%s", logs)
			}
		})
	}
}

func TestContentBlockedClassification(t *testing.T) {
	t.Run("positive_http_errors", func(t *testing.T) {
		cases := []struct {
			name         string
			status       int
			body         string
			wantCategory string
			notContains  string
		}{
			{
				name:         "gemini_400_prohibited_content",
				status:       http.StatusBadRequest,
				body:         `{"error":{"code":400,"message":"Input blocked: PROHIBITED_CONTENT","status":"INVALID_ARGUMENT"}}`,
				wantCategory: ContentBlockCategoryProhibitedContent,
			},
			{
				name:         "gemini_400_error_details_harm_category",
				status:       http.StatusBadRequest,
				body:         `{"error":{"code":400,"message":"Request rejected","details":[{"reason":"HARM_CATEGORY_SEXUALLY_EXPLICIT"}]}}`,
				wantCategory: ContentBlockCategorySafetyFilter,
			},
			{
				name:         "gemini_400_error_details_prohibited",
				status:       http.StatusBadRequest,
				body:         `{"error":{"code":400,"message":"Request rejected","details":[{"reason":"BLOCKED_REASON_PROHIBITED_CONTENT"}]}}`,
				wantCategory: ContentBlockCategoryProhibitedContent,
			},
			{
				name:         "openai_400_content_policy_violation",
				status:       http.StatusBadRequest,
				body:         `{"error":{"message":"Your request was rejected as a result of our safety system.","type":"invalid_request_error","code":"content_policy_violation"}}`,
				wantCategory: ContentBlockCategoryContentPolicy,
			},
			{
				name:         "openai_400_invalid_prompt_usage_policy",
				status:       http.StatusBadRequest,
				body:         `{"error":{"message":"Invalid prompt: your prompt was flagged as potentially violating our usage policy.","type":"invalid_request_error","code":"invalid_prompt"}}`,
				wantCategory: ContentBlockCategoryContentPolicy,
			},
			{
				name:         "azure_400_responsible_ai_policy_violation",
				status:       http.StatusBadRequest,
				body:         `{"error":{"message":"The response was filtered due to the prompt triggering Azure OpenAI's content management policy.","code":"content_filter","innererror":{"code":"ResponsibleAIPolicyViolation","content_filter_result":{"sexual":{"filtered":true}}}}}`,
				wantCategory: ContentBlockCategoryContentPolicy,
			},
			{
				name:         "azure_400_innererror_content_filter_result_only",
				status:       http.StatusBadRequest,
				body:         `{"error":{"message":"Filtered","innererror":{"content_filter_result":{"hate":{"filtered":true}}}}}`,
				wantCategory: ContentBlockCategoryContentPolicy,
			},
			{
				name:         "openrouter_403_metadata_reasons_sanitizes_flagged_input",
				status:       http.StatusForbidden,
				body:         `{"error":{"code":403,"message":"Moderation error","metadata":{"reasons":["sexual/minors","csam"],"flagged_input":"secret bad spam profile text"}}}`,
				wantCategory: ContentBlockCategoryProhibitedContent,
				notContains:  "secret bad spam profile text",
			},
			{
				name:         "openrouter_403_metadata_flagged_input_only",
				status:       http.StatusForbidden,
				body:         `{"error":{"code":403,"message":"Moderation error","metadata":{"flagged_input":"bad profile text"}}}`,
				wantCategory: ContentBlockCategoryModeration,
				notContains:  "bad profile text",
			},
			{
				name:         "openrouter_403_metadata_raw_double_encoded_gemini",
				status:       http.StatusForbidden,
				body:         `{"error":{"code":403,"message":"Provider returned error","metadata":{"provider_name":"Google","raw":"{\"error\":{\"code\":400,\"message\":\"Request blocked due to PROHIBITED_CONTENT\",\"status\":\"INVALID_ARGUMENT\"}}"}}}`,
				wantCategory: ContentBlockCategoryProhibitedContent,
			},
			{
				name:         "openrouter_502_metadata_raw_wrapped_gemini",
				status:       http.StatusBadGateway,
				body:         `{"error":{"code":502,"message":"Provider returned error","metadata":{"provider_name":"Google","raw":{"error":{"code":400,"message":"Input blocked: IMAGE_SAFETY"}}}}}`,
				wantCategory: ContentBlockCategorySafetyFilter,
			},
			{
				name:         "openrouter_502_metadata_reasons",
				status:       http.StatusBadGateway,
				body:         `{"error":{"code":502,"message":"Provider returned error","metadata":{"reasons":["harassment"]}}}`,
				wantCategory: ContentBlockCategoryModeration,
			},
			{
				name:         "http_451_safety_phrase",
				status:       http.StatusUnavailableForLegalReasons,
				body:         `{"error":{"message":"Blocked by safety filter"}}`,
				wantCategory: ContentBlockCategorySafetyFilter,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cb := classifyContentBlockedHTTPError("test-prov", tc.status, []byte(tc.body), 42)
				if cb == nil {
					t.Fatalf("expected ContentBlockedError for %s, got nil", tc.name)
				}
				if !IsContentBlocked(cb) {
					t.Fatalf("expected IsContentBlocked=true")
				}
				if cb.Category != tc.wantCategory {
					t.Fatalf("expected category %q, got %q (detail=%q)", tc.wantCategory, cb.Category, cb.Detail)
				}
				if tc.notContains != "" && strings.Contains(cb.Error(), tc.notContains) {
					t.Fatalf("expected error not to contain %q, got %q", tc.notContains, cb.Error())
				}
			})
		}
	})

	t.Run("negative_non_safety_errors", func(t *testing.T) {
		cases := []struct {
			name   string
			status int
			body   string
		}{
			{
				name:   "openrouter_502_zod_usage_undefined",
				status: http.StatusBadGateway,
				body:   `[{"expected":"object","code":"invalid_type","path":["usage"],"message":"Invalid input: expected object, received undefined"}]`,
			},
			{
				name:   "bare_502_safety_message_without_metadata_raw",
				status: http.StatusBadGateway,
				body:   `{"error":{"message":"PROHIBITED_CONTENT gateway glitch"}}`,
			},
			{
				name:   "bare_503_safety_message_without_metadata_raw",
				status: http.StatusServiceUnavailable,
				body:   `{"error":{"message":"safety filter service unavailable"}}`,
			},
			{
				name:   "403_region_restricted",
				status: http.StatusForbidden,
				body:   `{"error":{"code":403,"message":"Region not supported for this model"}}`,
			},
			{
				name:   "403_data_policy",
				status: http.StatusForbidden,
				body:   `{"error":{"code":403,"message":"No endpoints found matching your data policy"}}`,
			},
			{
				name:   "403_terms_of_service_generic",
				status: http.StatusForbidden,
				body:   `{"error":{"code":403,"message":"The request is prohibited due to a violation of provider Terms Of Service"}}`,
			},
			{
				name:   "403_cloudflare_waf",
				status: http.StatusForbidden,
				body:   `<html><title>Access denied</title><body>Error 1020 Cloudflare</body></html>`,
			},
			{
				name:   "400_generic_invalid_question",
				status: http.StatusBadRequest,
				body:   `{"error":{"code":"invalid_prompt","message":"missing required field instructions"}}`,
			},
			{
				name:   "401_unauthorized_even_with_safety_word",
				status: http.StatusUnauthorized,
				body:   `{"error":{"message":"PROHIBITED_CONTENT invalid api key"}}`,
			},
			{
				name:   "402_payment_required",
				status: http.StatusPaymentRequired,
				body:   `{"error":{"message":"insufficient credits"}}`,
			},
			{
				name:   "429_rate_limit",
				status: http.StatusTooManyRequests,
				body:   `{"error":{"message":"rate limit exceeded","code":"content_policy_violation"}}`,
			},
			{
				name:   "504_timeout",
				status: http.StatusGatewayTimeout,
				body:   `{"error":{"message":"gateway timeout"}}`,
			},
			{
				name:   "529_overloaded",
				status: 529,
				body:   `{"error":{"message":"overloaded"}}`,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if cb := classifyContentBlockedHTTPError("test-prov", tc.status, []byte(tc.body), 42); cb != nil {
					t.Fatalf("expected nil ContentBlockedError for %s, got %+v", tc.name, cb)
				}
			})
		}
	})
}

func TestProvider_ContentBlockedSkipsRetry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"code":502,"message":"Provider returned error","metadata":{"raw":"{\"error\":{\"code\":400,\"message\":\"Input blocked: PROHIBITED_CONTENT\"}}"}}}`))
	}))
	defer srv.Close()

	p, err := NewJevProvider("openrouter", config.ProviderConfig{
		Type:    config.ProviderJev,
		Model:   "google/gemini-decision-2",
		APIKey:  "k",
		BaseURL: srv.URL,
	}, srv.Client(), 3)
	if err != nil {
		t.Fatalf("NewJevProvider: %v", err)
	}

	_, err = p.Decide(context.Background(), &DecisionRequest{
		Input:     []InputPart{{Kind: KindText, Text: "x"}},
		Questions: map[string]QuestionSpec{"q": {Type: QuestionNoul, Instructions: "ok?"}},
	})
	cb, ok := AsContentBlocked(err)
	if !ok {
		t.Fatalf("expected ContentBlockedError, got %v", err)
	}
	if cb.Category != ContentBlockCategoryProhibitedContent {
		t.Fatalf("unexpected category: %q", cb.Category)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected content block to skip retries (1 call), got %d", calls.Load())
	}
}

func TestGeminiProvider_PromptFeedbackAndRefusalAreContentBlocked(t *testing.T) {
	t.Run("http_200_prompt_feedback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT"}}`))
		}))
		defer srv.Close()

		p, _ := NewGeminiProvider("g", config.ProviderConfig{
			Type:    config.ProviderGemini,
			Model:   "gemini-decision-2",
			APIKey:  "k",
			BaseURL: srv.URL,
		}, srv.Client(), 2)
		_, err := p.Decide(context.Background(), &DecisionRequest{
			Input:     []InputPart{{Kind: KindText, Text: "x"}},
			Questions: map[string]QuestionSpec{"q": {Type: QuestionNoul, Instructions: "ok?"}},
		})
		cb, ok := AsContentBlocked(err)
		if !ok || cb.Category != ContentBlockCategoryProhibitedContent {
			t.Fatalf("expected prohibited_content ContentBlockedError, got %v", err)
		}
	})

	t.Run("http_200_refusal", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"model":"gemini-decision-2","answers":{"avatar_risk":{"type":"refusal"}}}`))
		}))
		defer srv.Close()

		p, _ := NewGeminiProvider("g", config.ProviderConfig{
			Type:    config.ProviderGemini,
			Model:   "gemini-decision-2",
			APIKey:  "k",
			BaseURL: srv.URL,
		}, srv.Client(), 0)
		_, err := p.Decide(context.Background(), &DecisionRequest{
			Input:     []InputPart{{Kind: KindText, Text: "x"}},
			Questions: map[string]QuestionSpec{"avatar_risk": testQuestions()["avatar_risk"]},
		})
		cb, ok := AsContentBlocked(err)
		if !ok || cb.Category != ContentBlockCategoryRefusal || !strings.Contains(err.Error(), "refused") {
			t.Fatalf("expected refusal ContentBlockedError containing 'refused', got %v", err)
		}
	})
}

func TestOpenAIAndJevRefusal_AreContentBlocked(t *testing.T) {
	oaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"model":"gpt-6-luna","answers":[{"type":"refusal","name":"avatar_risk"}]}`))
	}))
	defer oaSrv.Close()

	oaP, _ := NewOpenAIProvider("oa", config.ProviderConfig{
		Type: config.ProviderOpenAI, Model: "gpt-6-luna", APIKey: "k", BaseURL: oaSrv.URL,
	}, oaSrv.Client(), 0)
	_, err := oaP.Decide(context.Background(), &DecisionRequest{
		Input:     []InputPart{{Kind: KindText, Text: "x"}},
		Questions: map[string]QuestionSpec{"avatar_risk": testQuestions()["avatar_risk"]},
	})
	if cb, ok := AsContentBlocked(err); !ok || cb.Category != ContentBlockCategoryRefusal || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("openai: expected refusal ContentBlockedError, got %v", err)
	}

	jevSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"model":"jev-1.16.0","answers":{"avatar_risk":{"type":"refusal"}}}`))
	}))
	defer jevSrv.Close()

	jevP, _ := NewJevProvider("jev", config.ProviderConfig{
		Type: config.ProviderJev, Model: "jev-1.16.0", APIKey: "k", BaseURL: jevSrv.URL,
	}, jevSrv.Client(), 0)
	_, err = jevP.Decide(context.Background(), &DecisionRequest{
		Input:     []InputPart{{Kind: KindText, Text: "x"}},
		Questions: map[string]QuestionSpec{"avatar_risk": testQuestions()["avatar_risk"]},
	})
	if cb, ok := AsContentBlocked(err); !ok || cb.Category != ContentBlockCategoryRefusal || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("jev: expected refusal ContentBlockedError, got %v", err)
	}
}
