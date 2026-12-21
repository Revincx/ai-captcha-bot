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

const typeSafeDangerZoneImagesHeader = "TypeSafe-Danger-Zone-Images"

// JevProvider implements the TypeSafe System One / Jev 1.16+ wire protocol.
// Its top-level state array + assets format is also natively supported by OpenRouter's /api/v1/decisions.
type JevProvider struct {
	name       string
	model      string
	endpoint   string
	apiKey     string
	httpClient *http.Client
	maxRetries int
	logger     *slog.Logger
}

func NewJevProvider(name string, cfg config.ProviderConfig, client *http.Client, maxRetries int) (*JevProvider, error) {
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return nil, fmt.Errorf("jev model is required")
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("jev api_key is required")
	}
	if client == nil {
		client = &http.Client{}
	}
	return &JevProvider{
		name:       name,
		model:      model,
		endpoint:   resolveEndpoint(cfg.BaseURL, config.DefaultJevEndpoint),
		apiKey:     apiKey,
		httpClient: client,
		maxRetries: maxRetries,
		logger:     slog.Default(),
	}, nil
}

func (p *JevProvider) SetLogger(l *slog.Logger) {
	if l != nil {
		p.logger = l
	}
}

func (p *JevProvider) Name() string  { return p.name }
func (p *JevProvider) Type() string  { return config.ProviderJev }
func (p *JevProvider) Model() string { return p.model }

type jevDecisionRequest struct {
	Model     string                 `json:"model"`
	State     any                    `json:"state"`
	Assets    map[string]jevAsset    `json:"assets,omitempty"`
	Questions map[string]jevQuestion `json:"questions"`
}

type jevAsset struct {
	Type       string `json:"type"`
	Format     string `json:"format"`
	DataBase64 string `json:"data_base64"`
}

type jevQuestion struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

type jevDecisionResponse struct {
	Model   string               `json:"model"`
	Answers map[string]jevAnswer `json:"answers"`
	Usage   jevUsage             `json:"usage"`
}

type jevAnswer struct {
	Type          string                `json:"type"`
	Noul          *float64              `json:"noul,omitempty"`
	Choice        string                `json:"choice,omitempty"`
	Score         *float64              `json:"score,omitempty"`
	Confidence    float64               `json:"confidence"`
	Probabilities flexibleProbabilities `json:"probabilities,omitempty"`
	Legend        map[string]string     `json:"legend,omitempty"`
}

type jevUsage struct {
	InputTokens       *int `json:"input_tokens"`
	OutputTokens      *int `json:"output_tokens"`
	TotalTokens       *int `json:"total_tokens"`
	PromptTokens      *int `json:"prompt_tokens"`
	CompletionTokens  *int `json:"completion_tokens"`
	TotalInputTokens  *int `json:"total_input_tokens"`
	TotalOutputTokens *int `json:"total_output_tokens"`
}

func (p *JevProvider) Decide(ctx context.Context, req *DecisionRequest) (*DecisionResponse, error) {
	model := p.model
	if strings.TrimSpace(req.Model) != "" {
		model = strings.TrimSpace(req.Model)
	}
	payload, hasImages, err := encodeJevRequestWithOptions(model, req, false)
	if err != nil {
		return nil, err
	}
	qCount, hasImg, imgBytes := countRequestStats(req)
	if p.logger.Enabled(ctx, slog.LevelDebug) {
		if debugPayload, _, dErr := encodeJevRequestWithOptions(model, req, true); dErr == nil {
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
			r.Header.Set("Authorization", "Bearer "+p.apiKey)
			if hasImages {
				r.Header.Set(typeSafeDangerZoneImagesHeader, "true")
			}
			return nil
		},
		p.maxRetries,
		p.logger,
	)
	if err != nil {
		return nil, err
	}
	resp, err := decodeJevResponse(p.name, body, model, latencyMs)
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

func encodeJevRequestWithOptions(model string, req *DecisionRequest, redactImages bool) ([]byte, bool, error) {
	if req == nil || len(req.Input) == 0 {
		return nil, false, fmt.Errorf("decision request input cannot be empty")
	}
	if len(req.Questions) == 0 {
		return nil, false, fmt.Errorf("decision request questions cannot be empty")
	}

	var (
		state     any
		assets    map[string]jevAsset
		hasImages bool
	)
	if len(req.Input) == 1 && req.Input[0].Kind == KindText {
		state = req.Input[0].Text
	} else {
		items := make([]any, 0, len(req.Input))
		imgIdx := 0
		for _, part := range req.Input {
			switch part.Kind {
			case KindText:
				items = append(items, part.Text)
			case KindImage:
				format, imgData, err := jevImageFormat(part.Data, part.MIMEType)
				if err != nil {
					return nil, false, err
				}
				ref := fmt.Sprintf("__tg_avatar_img_%d__", imgIdx)
				imgIdx++
				if assets == nil {
					assets = make(map[string]jevAsset)
				}
				var dataB64 string
				if redactImages {
					dataB64 = fmt.Sprintf("<omitted image/%s %d bytes>", format, len(imgData))
				} else {
					dataB64 = base64.StdEncoding.EncodeToString(imgData)
				}
				assets[ref] = jevAsset{
					Type:       "image",
					Format:     format,
					DataBase64: dataB64,
				}
				items = append(items, ref)
				hasImages = true
			default:
				return nil, false, fmt.Errorf("unsupported input kind %q", part.Kind)
			}
		}
		state = items
	}

	questions := make(map[string]jevQuestion, len(req.Questions))
	for key, q := range req.Questions {
		jq := jevQuestion{
			Type:         string(q.Type),
			Instructions: q.Instructions,
		}
		switch q.Type {
		case QuestionNoul:
		case QuestionChoice:
			jq.Criteria = q.ChoiceCriteria
		case QuestionScore:
			jq.Criteria = q.ScoreCriteria
		default:
			return nil, false, fmt.Errorf("question %q: unsupported type %q", key, q.Type)
		}
		questions[key] = jq
	}

	payload := jevDecisionRequest{
		Model:     model,
		State:     state,
		Assets:    assets,
		Questions: questions,
	}
	var (
		data []byte
		err  error
	)
	if redactImages {
		data, err = marshalJSONNoEscape(payload)
	} else {
		data, err = json.Marshal(payload)
	}
	if err != nil {
		return nil, false, err
	}
	return data, hasImages, nil
}

func decodeJevResponse(providerName string, body []byte, fallbackModel string, latencyMs int64) (*DecisionResponse, error) {
	if blocked := classifyContentBlockedBody(providerName, http.StatusOK, body, latencyMs); blocked != nil {
		return nil, blocked
	}
	var raw jevDecisionResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode jev decisions response: %w", err)
	}
	if len(raw.Answers) == 0 {
		return nil, fmt.Errorf("jev decisions response contained no answers")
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

	inTok := firstNonZero(intPtrVal(raw.Usage.TotalInputTokens), intPtrVal(raw.Usage.InputTokens), intPtrVal(raw.Usage.PromptTokens))
	outTok := firstNonZero(intPtrVal(raw.Usage.TotalOutputTokens), intPtrVal(raw.Usage.OutputTokens), intPtrVal(raw.Usage.CompletionTokens))
	totalTok := intPtrVal(raw.Usage.TotalTokens)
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

func intPtrVal(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}
