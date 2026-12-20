package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/revincx/ai-captcha-bot/internal/config"
)

const defaultOpenRouterEndpoint = "https://openrouter.ai/api/v1/decisions"

// OpenRouterProvider calls the OpenRouter Decisions API (/api/v1/decisions).
// Unlike Google native endpoints, OpenRouter uses top-level "state" and chat-style
// "image_url" data URIs placed directly inside the state array.
type OpenRouterProvider struct {
	name        string
	model       string
	endpoint    string
	apiKey      string
	httpReferer string
	appTitle    string
	httpClient  *http.Client
	maxRetries  int
	logger      *slog.Logger
}

func NewOpenRouterProvider(name string, cfg config.ProviderConfig, client *http.Client, maxRetries int) (*OpenRouterProvider, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("openrouter api_key is required")
	}
	endpoint := strings.TrimSpace(cfg.BaseURL)
	if endpoint == "" {
		endpoint = defaultOpenRouterEndpoint
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = config.DefaultOpenRouterModel
	}
	if client == nil {
		client = &http.Client{}
	}
	return &OpenRouterProvider{
		name:        name,
		model:       model,
		endpoint:    endpoint,
		apiKey:      cfg.APIKey,
		httpReferer: strings.TrimSpace(cfg.HTTPReferer),
		appTitle:    strings.TrimSpace(cfg.AppTitle),
		httpClient:  client,
		maxRetries:  maxRetries,
		logger:      slog.Default(),
	}, nil
}

func (p *OpenRouterProvider) SetLogger(l *slog.Logger) {
	if l != nil {
		p.logger = l
	}
}

func (p *OpenRouterProvider) Name() string  { return p.name }
func (p *OpenRouterProvider) Type() string  { return config.ProviderOpenRouter }
func (p *OpenRouterProvider) Model() string { return p.model }

type openRouterDecisionRequest struct {
	Model     string                        `json:"model"`
	State     any                           `json:"state"`
	Questions map[string]openRouterQuestion `json:"questions"`
}

type openRouterQuestion struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

type openRouterImagePart struct {
	Type     string `json:"type"`
	ImageURL struct {
		URL string `json:"url"`
	} `json:"image_url"`
}

type openRouterDecisionResponse struct {
	Model   string                      `json:"model"`
	Answers map[string]openRouterAnswer `json:"answers"`
	Usage   openRouterUsage             `json:"usage"`
}

type openRouterAnswer struct {
	Type          string                  `json:"type"`
	Noul          *float64                `json:"noul,omitempty"`
	Choice        string                  `json:"choice,omitempty"`
	Score         *float64                `json:"score,omitempty"`
	Confidence    float64                 `json:"confidence"`
	Probabilities openRouterProbabilities `json:"probabilities,omitempty"`
	Legend        map[string]string       `json:"legend,omitempty"`
}

// openRouterProbabilities accepts both map[string]float64 and []{value, probability} JSON shapes.
type openRouterProbabilities map[string]float64

func (op *openRouterProbabilities) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if strings.HasPrefix(trimmed, "{") {
		var m map[string]float64
		if err := json.Unmarshal(data, &m); err != nil {
			return err
		}
		*op = m
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var arr []struct {
			Value       string  `json:"value"`
			Key         string  `json:"key"`
			Probability float64 `json:"probability"`
		}
		if err := json.Unmarshal(data, &arr); err != nil {
			return err
		}
		m := make(map[string]float64, len(arr))
		for _, item := range arr {
			k := item.Value
			if k == "" {
				k = item.Key
			}
			m[k] = item.Probability
		}
		*op = m
		return nil
	}
	return fmt.Errorf("unexpected probabilities JSON: %s", truncateString(trimmed, 100))
}

type openRouterUsage struct {
	PromptTokens      int `json:"prompt_tokens"`
	CompletionTokens  int `json:"completion_tokens"`
	InputTokens       int `json:"input_tokens"`
	OutputTokens      int `json:"output_tokens"`
	TotalInputTokens  int `json:"total_input_tokens"`
	TotalOutputTokens int `json:"total_output_tokens"`
	TotalTokens       int `json:"total_tokens"`
}

func (p *OpenRouterProvider) Decide(ctx context.Context, req *DecisionRequest) (*DecisionResponse, error) {
	model := p.model
	if req.Model != "" {
		model = req.Model
	}
	payload, err := encodeOpenRouterRequest(model, req)
	if err != nil {
		return nil, err
	}
	qCount, hasImg, imgBytes := countRequestStats(req)
	if p.logger.Enabled(ctx, slog.LevelDebug) {
		if debugPayload, dErr := encodeOpenRouterRequestWithOptions(model, req, true); dErr == nil {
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
			r.Header.Set("Authorization", "Bearer "+p.apiKey)
			if p.httpReferer != "" {
				r.Header.Set("HTTP-Referer", p.httpReferer)
			}
			if p.appTitle != "" {
				r.Header.Set("X-Title", p.appTitle)
			}
			return nil
		},
		p.maxRetries,
		p.logger,
	)
	if err != nil {
		return nil, err
	}
	resp, err := decodeOpenRouterResponse(body, model, latencyMs)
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

func encodeOpenRouterRequest(model string, req *DecisionRequest) ([]byte, error) {
	return encodeOpenRouterRequestWithOptions(model, req, false)
}

func encodeOpenRouterRequestWithOptions(model string, req *DecisionRequest, redactImages bool) ([]byte, error) {
	if len(req.Input) == 0 {
		return nil, fmt.Errorf("decision request input cannot be empty")
	}
	if len(req.Questions) == 0 {
		return nil, fmt.Errorf("decision request questions cannot be empty")
	}

	var state any
	if len(req.Input) == 1 && req.Input[0].Kind == KindText {
		state = req.Input[0].Text
	} else {
		items := make([]any, 0, len(req.Input))
		for _, part := range req.Input {
			switch part.Kind {
			case KindText:
				// OpenRouter requires plain strings for text elements in multimodal state arrays.
				items = append(items, part.Text)
			case KindImage:
				mime := part.MIMEType
				if mime == "" {
					mime = "image/jpeg"
				}
				var img openRouterImagePart
				img.Type = "image_url"
				if redactImages {
					img.ImageURL.URL = fmt.Sprintf("<omitted %s %d bytes>", mime, len(part.Data))
				} else {
					img.ImageURL.URL = fmt.Sprintf("data:%s;base64,%s", mime, base64.StdEncoding.EncodeToString(part.Data))
				}
				items = append(items, img)
			default:
				return nil, fmt.Errorf("unsupported input kind %q", part.Kind)
			}
		}
		state = items
	}

	questions := make(map[string]openRouterQuestion, len(req.Questions))
	for key, q := range req.Questions {
		oq := openRouterQuestion{
			Type:         string(q.Type),
			Instructions: q.Instructions,
		}
		switch q.Type {
		case QuestionNoul:
		case QuestionChoice:
			oq.Criteria = q.ChoiceCriteria
		case QuestionScore:
			oq.Criteria = q.ScoreCriteria
		default:
			return nil, fmt.Errorf("question %q: unsupported type %q", key, q.Type)
		}
		questions[key] = oq
	}

	payload := openRouterDecisionRequest{
		Model:     model,
		State:     state,
		Questions: questions,
	}
	if redactImages {
		return marshalJSONNoEscape(payload)
	}
	return json.Marshal(payload)
}

func decodeOpenRouterResponse(body []byte, fallbackModel string, latencyMs int64) (*DecisionResponse, error) {
	var raw openRouterDecisionResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode openrouter decisions response: %w", err)
	}
	if len(raw.Answers) == 0 {
		return nil, fmt.Errorf("openrouter decisions response contained no answers")
	}

	answers := make(map[string]Answer, len(raw.Answers))
	for k, a := range raw.Answers {
		answers[k] = Answer{
			Type:          QuestionType(a.Type),
			Noul:          a.Noul,
			Choice:        a.Choice,
			Score:         a.Score,
			Confidence:    a.Confidence,
			Probabilities: map[string]float64(a.Probabilities),
			Legend:        a.Legend,
		}
	}

	inTok := firstNonZero(raw.Usage.TotalInputTokens, raw.Usage.InputTokens, raw.Usage.PromptTokens)
	outTok := firstNonZero(raw.Usage.TotalOutputTokens, raw.Usage.OutputTokens, raw.Usage.CompletionTokens)
	totalTok := raw.Usage.TotalTokens
	if totalTok == 0 {
		totalTok = inTok + outTok
	}

	model := raw.Model
	if model == "" {
		model = fallbackModel
	}
	return &DecisionResponse{
		Model:     model,
		Answers:   answers,
		Usage:     Usage{InputTokens: inTok, OutputTokens: outTok, TotalTokens: totalTok},
		LatencyMs: latencyMs,
	}, nil
}

func firstNonZero(vals ...int) int {
	for _, v := range vals {
		if v != 0 {
			return v
		}
	}
	return 0
}
