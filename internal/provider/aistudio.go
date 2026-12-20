package provider

import (
	"context"
	"fmt"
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
	}, nil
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
	)
	if err != nil {
		return nil, err
	}
	return decodeGoogleResponse(body, model, latencyMs)
}
