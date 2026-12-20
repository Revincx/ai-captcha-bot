package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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
			ScoreCriteria: []string{"none", "low", "med", "high", "extreme"},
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

func TestAIStudioProvider_MultimodalAndHeaders(t *testing.T) {
	imgBytes := []byte("fake-jpeg-bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if r.Header.Get("x-goog-api-key") != "studio-secret" {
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
			t.Errorf("unexpected image part: %v", imgPart)
		}
		if imgPart["data"] != base64.StdEncoding.EncodeToString(imgBytes) {
			t.Errorf("unexpected base64 image data")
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

	p, err := NewAIStudioProvider("studio", config.ProviderConfig{
		Type:    config.ProviderAIStudio,
		APIKey:  "studio-secret",
		BaseURL: srv.URL,
	}, srv.Client(), 0)
	if err != nil {
		t.Fatalf("NewAIStudioProvider: %v", err)
	}

	resp, err := p.Decide(context.Background(), &DecisionRequest{
		Input: []InputPart{
			{Kind: KindText, Text: "user profile"},
			{Kind: KindImage, MIMEType: "image/jpeg", Data: imgBytes},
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

func TestGCPAgentPlatformProvider_EndpointAndAuth(t *testing.T) {
	globalURL, err := resolveGCPEndpoint(config.ProviderConfig{ProjectID: "my-proj", Location: "global"})
	if err != nil {
		t.Fatalf("resolve global: %v", err)
	}
	if globalURL != "https://aiplatform.googleapis.com/v1beta1/projects/my-proj/locations/global/decisions" {
		t.Fatalf("unexpected global URL: %s", globalURL)
	}

	regionalURL, err := resolveGCPEndpoint(config.ProviderConfig{ProjectID: "my-proj", Location: "us-central1"})
	if err != nil {
		t.Fatalf("resolve regional: %v", err)
	}
	if regionalURL != "https://us-central1-aiplatform.googleapis.com/v1beta1/projects/my-proj/locations/us-central1/decisions" {
		t.Fatalf("unexpected regional URL: %s", regionalURL)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-123" {
			t.Errorf("expected Bearer tok-123, got %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("X-Goog-User-Project") != "my-proj" {
			t.Errorf("expected X-Goog-User-Project my-proj, got %q", r.Header.Get("X-Goog-User-Project"))
		}
		_, _ = w.Write([]byte(`{
			"answers": {"overall_risk": {"type": "choice", "choice": "safe", "confidence": 0.99}},
			"usage": {"total_input_tokens": 100, "total_output_tokens": 0}
		}`))
	}))
	defer srv.Close()

	p, err := NewGCPAgentPlatformProvider(context.Background(), "gcp", config.ProviderConfig{
		Type:        config.ProviderGCPAgentPlatform,
		ProjectID:   "my-proj",
		AccessToken: "tok-123",
		BaseURL:     srv.URL,
	}, srv.Client(), 0)
	if err != nil {
		t.Fatalf("NewGCPAgentPlatformProvider: %v", err)
	}
	resp, err := p.Decide(context.Background(), &DecisionRequest{
		Input:     []InputPart{{Kind: KindText, Text: "hello"}},
		Questions: map[string]QuestionSpec{"overall_risk": testQuestions()["overall_risk"]},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if resp.Answers["overall_risk"].Choice != "safe" {
		t.Fatalf("unexpected answer: %+v", resp.Answers["overall_risk"])
	}
}

func TestOpenRouterProvider_StateMultimodalAndProbShapes(t *testing.T) {
	imgBytes := []byte("png-data")
	var callCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if callCount.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limit"}}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer or-key" {
			t.Errorf("wrong auth header: %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("HTTP-Referer") != "https://example.com" || r.Header.Get("X-Title") != "bot" {
			t.Errorf("missing optional openrouter headers")
		}
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatalf("unmarshal req: %v", err)
		}
		if _, hasInput := req["input"]; hasInput {
			t.Errorf("openrouter request must use 'state', not 'input'")
		}
		stateArr, ok := req["state"].([]any)
		if !ok || len(stateArr) != 2 {
			t.Fatalf("expected 2 state items, got %T %v", req["state"], req["state"])
		}
		if _, isStr := stateArr[0].(string); !isStr {
			t.Fatalf("expected first state item to be plain string, got %T", stateArr[0])
		}
		imgObj := stateArr[1].(map[string]any)
		if imgObj["type"] != "image_url" {
			t.Fatalf("expected image_url part, got %v", imgObj)
		}
		urlVal := imgObj["image_url"].(map[string]any)["url"].(string)
		if !strings.HasPrefix(urlVal, "data:image/png;base64,") {
			t.Fatalf("expected data URI prefix, got %q", urlVal)
		}

		// Test BOTH array and map probabilities shapes in the same response.
		_, _ = w.Write([]byte(`{
			"model": "google/gemini-decision-2",
			"answers": {
				"spam_score": {
					"type": "score",
					"score": 1.0,
					"confidence": 0.8,
					"probabilities": [{"value": "0", "probability": 0.2}, {"value": "1", "probability": 0.8}]
				},
				"overall_risk": {
					"type": "choice",
					"choice": "safe",
					"confidence": 0.9,
					"probabilities": {"safe": 0.9, "suspicious": 0.08, "high_risk": 0.02}
				}
			},
			"usage": {"prompt_tokens": 150, "completion_tokens": 0}
		}`))
	}))
	defer srv.Close()

	p, err := NewOpenRouterProvider("or", config.ProviderConfig{
		Type:        config.ProviderOpenRouter,
		APIKey:      "or-key",
		BaseURL:     srv.URL,
		HTTPReferer: "https://example.com",
		AppTitle:    "bot",
	}, srv.Client(), 1)
	if err != nil {
		t.Fatalf("NewOpenRouterProvider: %v", err)
	}

	resp, err := p.Decide(context.Background(), &DecisionRequest{
		Input: []InputPart{
			{Kind: KindText, Text: "profile json"},
			{Kind: KindImage, MIMEType: "image/png", Data: imgBytes},
		},
		Questions: map[string]QuestionSpec{
			"spam_score":   testQuestions()["spam_score"],
			"overall_risk": testQuestions()["overall_risk"],
		},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if callCount.Load() != 2 {
		t.Fatalf("expected 1 retry (2 calls), got %d", callCount.Load())
	}
	if resp.Answers["spam_score"].Probabilities["1"] != 0.8 {
		t.Fatalf("array probabilities not parsed: %+v", resp.Answers["spam_score"].Probabilities)
	}
	if resp.Answers["overall_risk"].Probabilities["safe"] != 0.9 {
		t.Fatalf("map probabilities not parsed: %+v", resp.Answers["overall_risk"].Probabilities)
	}
	if resp.Usage.InputTokens != 150 {
		t.Fatalf("expected prompt_tokens=150 mapped to InputTokens, got %d", resp.Usage.InputTokens)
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

	p, _ := NewAIStudioProvider("s", config.ProviderConfig{
		Type:    config.ProviderAIStudio,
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

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "gemini-decision-2",
			"answers": {
				"spam_score": {"type": "score", "score": 1.5, "confidence": 0.88, "probabilities": {"1": 0.5, "2": 0.5}}
			},
			"usage": {"total_input_tokens": 111, "total_output_tokens": 0, "total_tokens": 111}
		}`))
	}))
	defer srv.Close()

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
		name      string
		aiCfg     config.AIConfig
		secret    string
		wantOmit  string
	}{
		{
			name: "aistudio",
			aiCfg: config.AIConfig{
				DefaultProvider: "studio",
				Providers: map[string]config.ProviderConfig{
					"studio": {Type: config.ProviderAIStudio, APIKey: "studio-top-secret-key", BaseURL: srv.URL},
				},
			},
			secret:   "studio-top-secret-key",
			wantOmit: "<omitted image/jpeg 30 bytes>",
		},
		{
			name: "gcp_agent_platform",
			aiCfg: config.AIConfig{
				DefaultProvider: "gcp",
				Providers: map[string]config.ProviderConfig{
					"gcp": {Type: config.ProviderGCPAgentPlatform, ProjectID: "proj-1", AccessToken: "gcp-bearer-top-secret", BaseURL: srv.URL},
				},
			},
			secret:   "gcp-bearer-top-secret",
			wantOmit: "<omitted image/jpeg 30 bytes>",
		},
		{
			name: "openrouter",
			aiCfg: config.AIConfig{
				DefaultProvider: "or",
				Providers: map[string]config.ProviderConfig{
					"or": {Type: config.ProviderOpenRouter, APIKey: "or-top-secret-key", BaseURL: srv.URL},
				},
			},
			secret:   "or-top-secret-key",
			wantOmit: "<omitted image/jpeg 30 bytes>",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			reg, err := NewRegistry(context.Background(), tc.aiCfg, srv.Client(), logger)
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
