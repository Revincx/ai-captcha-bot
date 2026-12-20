package provider

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/revincx/ai-captcha-bot/internal/config"
)

const gcpCloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"

// GCPAgentPlatformProvider calls the Gemini Decisions 2 API on GCP Agent Platform / Vertex AI.
type GCPAgentPlatformProvider struct {
	name        string
	model       string
	endpoint    string
	projectID   string
	accessToken string
	apiKey      string
	tokenSource oauth2.TokenSource
	httpClient  *http.Client
	maxRetries  int
	logger      *slog.Logger
}

func NewGCPAgentPlatformProvider(ctx context.Context, name string, cfg config.ProviderConfig, client *http.Client, maxRetries int) (*GCPAgentPlatformProvider, error) {
	endpoint, err := resolveGCPEndpoint(cfg)
	if err != nil {
		return nil, err
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = config.DefaultGoogleModel
	}
	if client == nil {
		client = &http.Client{}
	}

	p := &GCPAgentPlatformProvider{
		name:        name,
		model:       model,
		endpoint:    endpoint,
		projectID:   strings.TrimSpace(cfg.ProjectID),
		accessToken: strings.TrimSpace(cfg.AccessToken),
		apiKey:      strings.TrimSpace(cfg.APIKey),
		httpClient:  client,
		maxRetries:  maxRetries,
		logger:      slog.Default(),
	}

	// Auth precedence: credentials_json -> credentials_file -> access_token -> api_key -> ADC
	switch {
	case strings.TrimSpace(cfg.CredentialsJSON) != "":
		creds, err := google.CredentialsFromJSON(ctx, []byte(cfg.CredentialsJSON), gcpCloudPlatformScope)
		if err != nil {
			return nil, fmt.Errorf("parse gcp credentials_json: %w", err)
		}
		p.tokenSource = creds.TokenSource
	case strings.TrimSpace(cfg.CredentialsFile) != "":
		data, err := os.ReadFile(cfg.CredentialsFile)
		if err != nil {
			return nil, fmt.Errorf("read gcp credentials_file %q: %w", cfg.CredentialsFile, err)
		}
		creds, err := google.CredentialsFromJSON(ctx, data, gcpCloudPlatformScope)
		if err != nil {
			return nil, fmt.Errorf("parse gcp credentials_file: %w", err)
		}
		p.tokenSource = creds.TokenSource
	case p.accessToken != "":
	case p.apiKey != "":
	default:
		ts, err := google.DefaultTokenSource(ctx, gcpCloudPlatformScope)
		if err != nil {
			return nil, fmt.Errorf("init gcp ADC token source: %w", err)
		}
		p.tokenSource = ts
	}

	return p, nil
}

func (p *GCPAgentPlatformProvider) SetLogger(l *slog.Logger) {
	if l != nil {
		p.logger = l
	}
}

func resolveGCPEndpoint(cfg config.ProviderConfig) (string, error) {
	if base := strings.TrimSpace(cfg.BaseURL); base != "" {
		return base, nil
	}
	projectID := strings.TrimSpace(cfg.ProjectID)
	if projectID == "" {
		return "", fmt.Errorf("gcp_agent_platform requires project_id or base_url")
	}
	loc := strings.TrimSpace(cfg.Location)
	if loc == "" || loc == "global" {
		return fmt.Sprintf("https://aiplatform.googleapis.com/v1beta1/projects/%s/locations/global/decisions", projectID), nil
	}
	return fmt.Sprintf("https://%s-aiplatform.googleapis.com/v1beta1/projects/%s/locations/%s/decisions", loc, projectID, loc), nil
}

func (p *GCPAgentPlatformProvider) Name() string  { return p.name }
func (p *GCPAgentPlatformProvider) Type() string  { return config.ProviderGCPAgentPlatform }
func (p *GCPAgentPlatformProvider) Model() string { return p.model }

func (p *GCPAgentPlatformProvider) Decide(ctx context.Context, req *DecisionRequest) (*DecisionResponse, error) {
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
			if p.projectID != "" {
				r.Header.Set("X-Goog-User-Project", p.projectID)
			}
			switch {
			case p.tokenSource != nil:
				tok, err := p.tokenSource.Token()
				if err != nil {
					return fmt.Errorf("obtain gcp access token: %w", err)
				}
				r.Header.Set("Authorization", "Bearer "+tok.AccessToken)
			case p.accessToken != "":
				r.Header.Set("Authorization", "Bearer "+p.accessToken)
			case p.apiKey != "":
				r.Header.Set("x-goog-api-key", p.apiKey)
			}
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
