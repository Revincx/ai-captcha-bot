package provider

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/revincx/ai-captcha-bot/internal/config"
)

const defaultAIStudioEndpoint = "https://generativelanguage.googleapis.com/v1beta/decisions"

// AIStudioProvider implements the Gemini Decisions 2 API via Google AI Studio.
type AIStudioProvider struct {
	name       string
	model      string
	endpoint   string
	apiKey     string
	httpClient *http.Client
	maxRetries int
	logger     *slog.Logger
}

func NewAIStudioProvider(name string, cfg config.ProviderConfig, client *http.Client, maxRetries int) (*AIStudioProvider, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("aistudio api_key is required")
	}
	endpoint := strings.TrimSpace(cfg.BaseURL)
	if endpoint == "" {
		endpoint = defaultAIStudioEndpoint
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = config.DefaultGoogleModel
	}
	if client == nil {
		client = &http.Client{}
	}
	return &AIStudioProvider{
		name:       name,
		model:      model,
		endpoint:   endpoint,
		apiKey:     cfg.APIKey,
		httpClient: client,
		maxRetries: maxRetries,
		logger:     slog.Default(),
	}, nil
}

func (p *AIStudioProvider) SetLogger(l *slog.Logger) {
	if l != nil {
		p.logger = l
	}
}

func (p *AIStudioProvider) Name() string  { return p.name }
func (p *AIStudioProvider) Type() string  { return config.ProviderAIStudio }
func (p *AIStudioProvider) Model() string { return p.model }

func (p *AIStudioProvider) Decide(ctx context.Context, req *DecisionRequest) (*DecisionResponse, error) {
	model := p.model
	if req.Model != "" {
		model = req.Model
	}
	payload, err := encodeGoogleRequest(model, req)
	if err != nil {
		return nil, err
	}
	qCount, hasImg, imgBytes := countRequestStats(req)
	if p.logger.Enabled(ctx, slog.LevelDebug) {
		if debugPayload, dErr := encodeGoogleRequestWithOptions(model, req, true); dErr == nil {
			p.logger.DebugContext(ctx, "ai decisions request",
				"model", model,
				"endpoint", p.endpoint,
				"question_count", qCount,
				"has_image", hasImg,
				"image_bytes", imgBytes,
				"request_json", string(debugPayload),
			)
		}
	}
	body, latencyMs, err := doJSONPostWithRetry(
		ctx,
		p.httpClient,
		p.name,
		p.endpoint,
		payload,
		func(r *http.Request) error {
			r.Header.Set("x-goog-api-key", p.apiKey)
			return nil
		},
		p.maxRetries,
		p.logger,
	)
	if err != nil {
		return nil, err
	}
	resp, err := decodeGoogleResponse(body, model, latencyMs)
	if err != nil {
		return nil, err
	}
	if p.logger.Enabled(ctx, slog.LevelDebug) {
		p.logger.DebugContext(ctx, "ai decisions response",
			"model", resp.Model,
			"endpoint", p.endpoint,
			"latency_ms", resp.LatencyMs,
			"input_tokens", resp.Usage.InputTokens,
			"output_tokens", resp.Usage.OutputTokens,
			"total_tokens", resp.Usage.TotalTokens,
			"response_json", string(body),
		)
	}
	p.logger.InfoContext(ctx, "ai decisions call completed",
		"model", resp.Model,
		"latency_ms", resp.LatencyMs,
		"input_tokens", resp.Usage.InputTokens,
		"output_tokens", resp.Usage.OutputTokens,
		"question_count", qCount,
		"has_image", hasImg,
	)
	return resp, nil
}
