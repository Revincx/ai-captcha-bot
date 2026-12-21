package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/revincx/ai-captcha-bot/internal/config"
)

// InputKind identifies the modality of an input part.
type InputKind string

const (
	KindText  InputKind = "text"
	KindImage InputKind = "image"
)

// InputPart is a single text or binary image segment in a shared decision input.
type InputPart struct {
	Kind     InputKind
	Text     string
	MIMEType string
	Data     []byte
}

// QuestionType enumerates unified Decisions API question types.
type QuestionType string

const (
	QuestionNoul   QuestionType = "noul"
	QuestionChoice QuestionType = "choice"
	QuestionScore  QuestionType = "score"
)

// QuestionSpec defines one independent typed question for a single-pass decision request.
type QuestionSpec struct {
	Type           QuestionType
	Instructions   string
	ChoiceCriteria map[string]string
	ScoreCriteria  []string
}

// DecisionRequest is the provider-agnostic request passed to any Decisions API provider.
type DecisionRequest struct {
	Model     string
	Input     []InputPart
	Questions map[string]QuestionSpec
}

// Answer represents a normalized response for a single question.
type Answer struct {
	Type          QuestionType
	Noul          *float64
	Choice        string
	Score         *float64
	Confidence    float64
	Probabilities map[string]float64
	Legend        map[string]string
}

// Usage captures token accounting returned by the Decisions API.
type Usage struct {
	InputTokens  int
	OutputTokens int
	TotalTokens  int
}

// DecisionResponse is the provider-agnostic response returned by a Provider.
type DecisionResponse struct {
	Model     string
	Answers   map[string]Answer
	Usage     Usage
	LatencyMs int64
}

// Provider is the unified interface implemented by Gemini, OpenAI, and Jev Decisions providers.
type Provider interface {
	Name() string
	Type() string
	Model() string
	Decide(ctx context.Context, req *DecisionRequest) (*DecisionResponse, error)
}

// ProviderInfo exposes safe, non-secret metadata about a registered provider.
type ProviderInfo struct {
	Name  string
	Type  string
	Model string
}

// APIError represents an HTTP error returned by an upstream provider.
type APIError struct {
	Provider   string
	StatusCode int
	Message    string
	Retryable  bool
}

func (e *APIError) Error() string {
	return fmt.Sprintf("provider %s returned HTTP %d: %s", e.Provider, e.StatusCode, e.Message)
}

// Registry holds all configured named providers.
type Registry struct {
	defaultName string
	providers   map[string]Provider
}

// NewRegistry constructs all configured providers from AIConfig.
func NewRegistry(ctx context.Context, aiCfg config.AIConfig, httpClient *http.Client, logger *slog.Logger) (*Registry, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: aiCfg.Timeout}
	}
	if logger == nil {
		logger = slog.Default()
	}
	r := &Registry{
		defaultName: aiCfg.DefaultProvider,
		providers:   make(map[string]Provider, len(aiCfg.Providers)),
	}
	for name, pCfg := range aiCfg.Providers {
		p, err := newProvider(ctx, name, pCfg, httpClient, aiCfg.MaxRetries)
		if err != nil {
			return nil, fmt.Errorf("init provider %q: %w", name, err)
		}
		if setter, ok := p.(interface{ SetLogger(*slog.Logger) }); ok {
			setter.SetLogger(logger.With("component", "provider", "provider", name, "provider_type", pCfg.Type))
		}
		r.providers[name] = p
	}
	if _, ok := r.providers[r.defaultName]; !ok {
		return nil, fmt.Errorf("default provider %q is not registered", r.defaultName)
	}
	return r, nil
}

func newProvider(ctx context.Context, name string, cfg config.ProviderConfig, client *http.Client, maxRetries int) (Provider, error) {
	_ = ctx
	switch cfg.Type {
	case config.ProviderGemini:
		return NewGeminiProvider(name, cfg, client, maxRetries)
	case config.ProviderOpenAI:
		return NewOpenAIProvider(name, cfg, client, maxRetries)
	case config.ProviderJev:
		return NewJevProvider(name, cfg, client, maxRetries)
	default:
		return nil, fmt.Errorf("unsupported provider type %q", cfg.Type)
	}
}

func (r *Registry) Default() Provider {
	return r.providers[r.defaultName]
}

func (r *Registry) DefaultName() string {
	return r.defaultName
}

func (r *Registry) Get(name string) (Provider, bool) {
	if name == "" {
		return r.Default(), true
	}
	p, ok := r.providers[name]
	return p, ok
}

func (r *Registry) Names() []string {
	names := make([]string, 0, len(r.providers))
	for k := range r.providers {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func (r *Registry) Info(name string) (ProviderInfo, bool) {
	p, ok := r.Get(name)
	if !ok {
		return ProviderInfo{}, false
	}
	return ProviderInfo{
		Name:  p.Name(),
		Type:  p.Type(),
		Model: p.Model(),
	}, true
}

func countRequestStats(req *DecisionRequest) (questionCount int, hasImage bool, imageBytes int) {
	if req == nil {
		return 0, false, 0
	}
	questionCount = len(req.Questions)
	for _, p := range req.Input {
		if p.Kind == KindImage {
			hasImage = true
			imageBytes += len(p.Data)
		}
	}
	return questionCount, hasImage, imageBytes
}

// doJSONPostWithRetry sends a JSON POST request and retries transient 429/5xx/network failures.
// Request headers are intentionally never logged so API keys and Bearer tokens cannot leak.
func doJSONPostWithRetry(
	ctx context.Context,
	client *http.Client,
	providerName string,
	url string,
	payload []byte,
	setHeaders func(req *http.Request) error,
	maxRetries int,
	logger *slog.Logger,
) ([]byte, int64, error) {
	if maxRetries < 0 {
		maxRetries = 0
	}
	if logger == nil {
		logger = slog.Default()
	}

	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(1<<uint(attempt-1)) * 300 * time.Millisecond
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, 0, ctx.Err()
			case <-timer.C:
			}
		}

		start := time.Now()
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return nil, 0, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if setHeaders != nil {
			if err := setHeaders(httpReq); err != nil {
				return nil, 0, err
			}
		}

		resp, err := client.Do(httpReq)
		if err != nil {
			lastErr = err
			if errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, time.Since(start).Milliseconds(), ctx.Err()
			}
			if attempt < maxRetries {
				nextBackoff := time.Duration(1<<uint(attempt)) * 300 * time.Millisecond
				logger.WarnContext(ctx, "ai decisions request retrying",
					"endpoint", url,
					"attempt", attempt+1,
					"max_retries", maxRetries,
					"backoff_ms", nextBackoff.Milliseconds(),
					"status_code", 0,
					"err", err,
				)
			}
			continue
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		latencyMs := time.Since(start).Milliseconds()
		if readErr != nil {
			lastErr = readErr
			if attempt < maxRetries {
				nextBackoff := time.Duration(1<<uint(attempt)) * 300 * time.Millisecond
				logger.WarnContext(ctx, "ai decisions request retrying",
					"endpoint", url,
					"attempt", attempt+1,
					"max_retries", maxRetries,
					"backoff_ms", nextBackoff.Milliseconds(),
					"status_code", resp.StatusCode,
					"err", readErr,
				)
			}
			continue
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return body, latencyMs, nil
		}

		if logger.Enabled(ctx, slog.LevelDebug) {
			logger.DebugContext(ctx, "ai decisions error response",
				"endpoint", url,
				"status_code", resp.StatusCode,
				"latency_ms", latencyMs,
				"response_body", truncateString(string(body), 4096),
			)
		}

		if blocked := classifyContentBlockedHTTPError(providerName, resp.StatusCode, body, latencyMs); blocked != nil {
			logger.WarnContext(ctx, "ai decisions input blocked by safety filter",
				"endpoint", url,
				"status_code", resp.StatusCode,
				"latency_ms", latencyMs,
				"category", blocked.Category,
				"detail", blocked.Detail,
			)
			return nil, latencyMs, blocked
		}

		apiErr := &APIError{
			Provider:   providerName,
			StatusCode: resp.StatusCode,
			Message:    extractErrorMessage(body),
			Retryable:  resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500,
		}
		lastErr = apiErr
		if !apiErr.Retryable {
			return nil, latencyMs, apiErr
		}
		if attempt < maxRetries {
			nextBackoff := time.Duration(1<<uint(attempt)) * 300 * time.Millisecond
			logger.WarnContext(ctx, "ai decisions request retrying",
				"endpoint", url,
				"attempt", attempt+1,
				"max_retries", maxRetries,
				"backoff_ms", nextBackoff.Milliseconds(),
				"status_code", resp.StatusCode,
				"err", apiErr,
			)
		}
	}
	return nil, 0, lastErr
}

func extractErrorMessage(body []byte) string {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil {
		if parsed.Error.Message != "" {
			return truncateString(parsed.Error.Message, 500)
		}
		if parsed.Message != "" {
			return truncateString(parsed.Message, 500)
		}
	}
	s := strings.TrimSpace(string(body))
	if s == "" {
		return "empty error response"
	}
	return truncateString(s, 500)
}

func truncateString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

func resolveEndpoint(baseURL, defaultEndpoint string) string {
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if endpoint == "" {
		return defaultEndpoint
	}
	return endpoint
}

func marshalJSONNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// flexibleProbabilities accepts both map[string]float64 and []{value/key, probability} JSON shapes.
type flexibleProbabilities map[string]float64

func (fp *flexibleProbabilities) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "{") {
		var m map[string]float64
		if err := json.Unmarshal(data, &m); err != nil {
			return err
		}
		*fp = m
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var arr []struct {
			Value       json.RawMessage `json:"value"`
			Key         string          `json:"key"`
			Probability float64         `json:"probability"`
		}
		if err := json.Unmarshal(data, &arr); err != nil {
			return err
		}
		m := make(map[string]float64, len(arr))
		for _, item := range arr {
			k := item.Key
			if k == "" && len(item.Value) > 0 {
				k = rawScalarToString(item.Value)
			}
			if k != "" {
				m[k] = item.Probability
			}
		}
		*fp = m
		return nil
	}
	return fmt.Errorf("unexpected probabilities JSON: %s", truncateString(trimmed, 100))
}

func rawScalarToString(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return strings.Trim(trimmed, `"`)
}

func firstNonZero(vals ...int) int {
	for _, v := range vals {
		if v != 0 {
			return v
		}
	}
	return 0
}

func logRequestDebug(ctx context.Context, logger *slog.Logger, model, endpoint string, qCount int, hasImg bool, imgBytes int, debugPayload []byte) {
	if logger == nil || !logger.Enabled(ctx, slog.LevelDebug) {
		return
	}
	logger.DebugContext(ctx, "ai decisions request",
		"model", model,
		"endpoint", endpoint,
		"question_count", qCount,
		"has_image", hasImg,
		"image_bytes", imgBytes,
		"request_json", string(debugPayload),
	)
}

func logResponse(ctx context.Context, logger *slog.Logger, endpoint string, resp *DecisionResponse, rawBody []byte, qCount int, hasImg bool) {
	if logger == nil || resp == nil {
		return
	}
	if logger.Enabled(ctx, slog.LevelDebug) {
		logger.DebugContext(ctx, "ai decisions response",
			"model", resp.Model,
			"endpoint", endpoint,
			"latency_ms", resp.LatencyMs,
			"input_tokens", resp.Usage.InputTokens,
			"output_tokens", resp.Usage.OutputTokens,
			"total_tokens", resp.Usage.TotalTokens,
			"response_json", string(rawBody),
		)
	}
	logger.InfoContext(ctx, "ai decisions call completed",
		"model", resp.Model,
		"latency_ms", resp.LatencyMs,
		"input_tokens", resp.Usage.InputTokens,
		"output_tokens", resp.Usage.OutputTokens,
		"question_count", qCount,
		"has_image", hasImg,
	)
}
