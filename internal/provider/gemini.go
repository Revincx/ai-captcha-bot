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

// GeminiProvider implements the Google Gemini Decisions 2 wire protocol.
type GeminiProvider struct {
	name       string
	model      string
	endpoint   string
	apiKey     string
	httpClient *http.Client
	maxRetries int
	logger     *slog.Logger
}

func NewGeminiProvider(name string, cfg config.ProviderConfig, client *http.Client, maxRetries int) (*GeminiProvider, error) {
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return nil, fmt.Errorf("gemini model is required")
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("gemini api_key is required")
	}
	if client == nil {
		client = &http.Client{}
	}
	return &GeminiProvider{
		name:       name,
		model:      model,
		endpoint:   resolveEndpoint(cfg.BaseURL, config.DefaultGeminiEndpoint),
		apiKey:     apiKey,
		httpClient: client,
		maxRetries: maxRetries,
		logger:     slog.Default(),
	}, nil
}

func (p *GeminiProvider) SetLogger(l *slog.Logger) {
	if l != nil {
		p.logger = l
	}
}

func (p *GeminiProvider) Name() string  { return p.name }
func (p *GeminiProvider) Type() string  { return config.ProviderGemini }
func (p *GeminiProvider) Model() string { return p.model }

type geminiDecisionRequest struct {
	Model     string                    `json:"model"`
	Input     any                       `json:"input"`
	Questions map[string]geminiQuestion `json:"questions"`
}

type geminiInputPart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MIMEType string `json:"mime_type,omitempty"`
	Data     string `json:"data,omitempty"`
}

type geminiQuestion struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

type geminiDecisionResponse struct {
	Model   string                  `json:"model"`
	Answers map[string]geminiAnswer `json:"answers"`
	Usage   geminiUsage             `json:"usage"`
}

type geminiAnswer struct {
	Type          string                `json:"type"`
	Noul          *float64              `json:"noul,omitempty"`
	Choice        string                `json:"choice,omitempty"`
	Score         *float64              `json:"score,omitempty"`
	Confidence    float64               `json:"confidence"`
	Probabilities flexibleProbabilities `json:"probabilities,omitempty"`
	Legend        map[string]string     `json:"legend,omitempty"`
}

type geminiUsage struct {
	TotalInputTokens  int `json:"total_input_tokens"`
	TotalOutputTokens int `json:"total_output_tokens"`
	TotalTokens       int `json:"total_tokens"`
	InputTokens       int `json:"input_tokens"`
	OutputTokens      int `json:"output_tokens"`
	PromptTokens      int `json:"prompt_tokens"`
	CompletionTokens  int `json:"completion_tokens"`
}

func (p *GeminiProvider) Decide(ctx context.Context, req *DecisionRequest) (*DecisionResponse, error) {
	model := p.model
	if strings.TrimSpace(req.Model) != "" {
		model = strings.TrimSpace(req.Model)
	}
	payload, err := encodeGeminiRequestWithOptions(model, req, false)
	if err != nil {
		return nil, err
	}
	qCount, hasImg, imgBytes := countRequestStats(req)
	if p.logger.Enabled(ctx, slog.LevelDebug) {
		if debugPayload, dErr := encodeGeminiRequestWithOptions(model, req, true); dErr == nil {
			logRequestDebug(ctx, p.logger, model, p.endpoint, qCount, hasImg, imgBytes, debugPayload)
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
	resp, err := decodeGeminiResponse(p.name, body, model, latencyMs)
	if err != nil {
		if blocked, ok := AsContentBlocked(err); ok {
			p.logger.WarnContext(ctx, "ai decisions input blocked by safety filter",
				"endpoint", p.endpoint,
				"status_code", blocked.StatusCode,
				"latency_ms", latencyMs,
				"category", blocked.Category,
				"detail", blocked.Detail,
			)
			if p.logger.Enabled(ctx, slog.LevelDebug) {
				p.logger.DebugContext(ctx, "ai decisions content blocked response",
					"endpoint", p.endpoint,
					"status_code", blocked.StatusCode,
					"response_body", truncateString(string(body), 4096),
				)
			}
		}
		return nil, err
	}
	logResponse(ctx, p.logger, p.endpoint, resp, body, qCount, hasImg)
	return resp, nil
}

func encodeGeminiRequestWithOptions(model string, req *DecisionRequest, redactImages bool) ([]byte, error) {
	if req == nil || len(req.Input) == 0 {
		return nil, fmt.Errorf("decision request input cannot be empty")
	}
	if len(req.Questions) == 0 {
		return nil, fmt.Errorf("decision request questions cannot be empty")
	}

	var input any
	if len(req.Input) == 1 && req.Input[0].Kind == KindText {
		input = req.Input[0].Text
	} else {
		parts := make([]geminiInputPart, 0, len(req.Input))
		for _, p := range req.Input {
			switch p.Kind {
			case KindText:
				parts = append(parts, geminiInputPart{
					Type: "text",
					Text: p.Text,
				})
			case KindImage:
				imgData, mime, err := NormalizeImagePart(p.Data, p.MIMEType)
				if err != nil {
					return nil, fmt.Errorf("normalize image input: %w", err)
				}
				var dataStr string
				if redactImages {
					dataStr = fmt.Sprintf("<omitted %s %d bytes>", mime, len(imgData))
				} else {
					dataStr = base64.StdEncoding.EncodeToString(imgData)
				}
				parts = append(parts, geminiInputPart{
					Type:     "image",
					MIMEType: mime,
					Data:     dataStr,
				})
			default:
				return nil, fmt.Errorf("unsupported input kind %q", p.Kind)
			}
		}
		input = parts
	}

	questions := make(map[string]geminiQuestion, len(req.Questions))
	for key, q := range req.Questions {
		gq := geminiQuestion{
			Type:         string(q.Type),
			Instructions: q.Instructions,
		}
		switch q.Type {
		case QuestionNoul:
		case QuestionChoice:
			gq.Criteria = q.ChoiceCriteria
		case QuestionScore:
			gq.Criteria = q.ScoreCriteria
		default:
			return nil, fmt.Errorf("question %q: unsupported type %q", key, q.Type)
		}
		questions[key] = gq
	}

	payload := geminiDecisionRequest{
		Model:     model,
		Input:     input,
		Questions: questions,
	}
	if redactImages {
		return marshalJSONNoEscape(payload)
	}
	return json.Marshal(payload)
}

func decodeGeminiResponse(providerName string, body []byte, fallbackModel string, latencyMs int64) (*DecisionResponse, error) {
	if blocked := classifyContentBlockedBody(providerName, http.StatusOK, body, latencyMs); blocked != nil {
		return nil, blocked
	}
	var raw geminiDecisionResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode gemini decisions response: %w", err)
	}
	if len(raw.Answers) == 0 {
		return nil, fmt.Errorf("gemini decisions response contained no answers")
	}

	answers := make(map[string]Answer, len(raw.Answers))
	for k, a := range raw.Answers {
		aType := strings.ToLower(strings.TrimSpace(a.Type))
		if aType == "refusal" {
			return nil, &ContentBlockedError{
				Provider:   providerName,
				StatusCode: http.StatusOK,
				Category:   ContentBlockCategoryRefusal,
				Detail:     fmt.Sprintf("refused question %q", k),
				LatencyMs:  latencyMs,
			}
		}
		answers[k] = Answer{
			Type:          QuestionType(aType),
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
