package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/revincx/ai-captcha-bot/internal/config"
)

// OpenAIProvider implements the OpenAI Decisions API (/v1/decisions) wire protocol.
type OpenAIProvider struct {
	name       string
	model      string
	endpoint   string
	apiKey     string
	httpClient *http.Client
	maxRetries int
	logger     *slog.Logger
}

func NewOpenAIProvider(name string, cfg config.ProviderConfig, client *http.Client, maxRetries int) (*OpenAIProvider, error) {
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return nil, fmt.Errorf("openai model is required")
	}
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("openai api_key is required")
	}
	if client == nil {
		client = &http.Client{}
	}
	return &OpenAIProvider{
		name:       name,
		model:      model,
		endpoint:   resolveEndpoint(cfg.BaseURL, config.DefaultOpenAIEndpoint),
		apiKey:     apiKey,
		httpClient: client,
		maxRetries: maxRetries,
		logger:     slog.Default(),
	}, nil
}

func (p *OpenAIProvider) SetLogger(l *slog.Logger) {
	if l != nil {
		p.logger = l
	}
}

func (p *OpenAIProvider) Name() string  { return p.name }
func (p *OpenAIProvider) Type() string  { return config.ProviderOpenAI }
func (p *OpenAIProvider) Model() string { return p.model }

type openAIDecisionRequest struct {
	Model     string           `json:"model"`
	Input     any              `json:"input"`
	Questions []openAIQuestion `json:"questions"`
}

type openAIInputMessage struct {
	Role    string            `json:"role"`
	Content []openAIInputPart `json:"content"`
}

type openAIInputPart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
}

type openAIQuestion struct {
	Type         string               `json:"type"`
	Name         string               `json:"name"`
	Instructions string               `json:"instructions"`
	Choices      []openAIChoiceOption `json:"choices,omitempty"`
	Levels       []openAIScoreLevel   `json:"levels,omitempty"`
}

type openAIChoiceOption struct {
	Value       string `json:"value"`
	Description string `json:"description,omitempty"`
}

type openAIScoreLevel struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type openAIDecisionResponse struct {
	Model   string         `json:"model"`
	Answers []openAIAnswer `json:"answers"`
	Usage   openAIUsage    `json:"usage"`
}

type openAIAnswer struct {
	Type          string          `json:"type"`
	Name          string          `json:"name,omitempty"`
	Probability   *float64        `json:"probability,omitempty"`
	Choice        json.RawMessage `json:"choice,omitempty"`
	Score         *float64        `json:"score,omitempty"`
	Confidence    float64         `json:"confidence"`
	Probabilities json.RawMessage `json:"probabilities,omitempty"`
}

type openAIUsage struct {
	InputTokens       int `json:"input_tokens"`
	OutputTokens      int `json:"output_tokens"`
	TotalTokens       int `json:"total_tokens"`
	PromptTokens      int `json:"prompt_tokens"`
	CompletionTokens  int `json:"completion_tokens"`
	TotalInputTokens  int `json:"total_input_tokens"`
	TotalOutputTokens int `json:"total_output_tokens"`
}

func (p *OpenAIProvider) Decide(ctx context.Context, req *DecisionRequest) (*DecisionResponse, error) {
	model := p.model
	if strings.TrimSpace(req.Model) != "" {
		model = strings.TrimSpace(req.Model)
	}
	payload, orderedKeys, err := encodeOpenAIRequestWithOptions(model, req, false)
	if err != nil {
		return nil, err
	}
	qCount, hasImg, imgBytes := countRequestStats(req)
	if p.logger.Enabled(ctx, slog.LevelDebug) {
		if debugPayload, _, dErr := encodeOpenAIRequestWithOptions(model, req, true); dErr == nil {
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
			return nil
		},
		p.maxRetries,
		p.logger,
	)
	if err != nil {
		return nil, err
	}
	resp, err := decodeOpenAIResponse(p.name, body, model, orderedKeys, latencyMs)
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

func encodeOpenAIRequestWithOptions(model string, req *DecisionRequest, redactImages bool) ([]byte, []string, error) {
	if req == nil || len(req.Input) == 0 {
		return nil, nil, fmt.Errorf("decision request input cannot be empty")
	}
	if len(req.Questions) == 0 {
		return nil, nil, fmt.Errorf("decision request questions cannot be empty")
	}

	var input any
	if len(req.Input) == 1 && req.Input[0].Kind == KindText {
		input = req.Input[0].Text
	} else {
		parts := make([]openAIInputPart, 0, len(req.Input))
		for _, p := range req.Input {
			switch p.Kind {
			case KindText:
				parts = append(parts, openAIInputPart{
					Type: "input_text",
					Text: p.Text,
				})
			case KindImage:
				imgData, mime, err := NormalizeImagePart(p.Data, p.MIMEType)
				if err != nil {
					return nil, nil, fmt.Errorf("normalize image input: %w", err)
				}
				var imgURL string
				if redactImages {
					imgURL = fmt.Sprintf("<omitted %s %d bytes>", mime, len(imgData))
				} else {
					imgURL = fmt.Sprintf("data:%s;base64,%s", mime, base64.StdEncoding.EncodeToString(imgData))
				}
				parts = append(parts, openAIInputPart{
					Type:     "input_image",
					ImageURL: imgURL,
				})
			default:
				return nil, nil, fmt.Errorf("unsupported input kind %q", p.Kind)
			}
		}
		input = []openAIInputMessage{
			{
				Role:    "user",
				Content: parts,
			},
		}
	}

	orderedKeys := make([]string, 0, len(req.Questions))
	for key := range req.Questions {
		orderedKeys = append(orderedKeys, key)
	}
	sort.Strings(orderedKeys)

	questions := make([]openAIQuestion, 0, len(orderedKeys))
	for _, key := range orderedKeys {
		q := req.Questions[key]
		oq := openAIQuestion{
			Name:         key,
			Instructions: q.Instructions,
		}
		switch q.Type {
		case QuestionNoul:
			oq.Type = "predicate"
		case QuestionChoice:
			oq.Type = "choice"
			optKeys := make([]string, 0, len(q.ChoiceCriteria))
			for k := range q.ChoiceCriteria {
				optKeys = append(optKeys, k)
			}
			sort.Strings(optKeys)
			choices := make([]openAIChoiceOption, 0, len(optKeys))
			for _, k := range optKeys {
				choices = append(choices, openAIChoiceOption{
					Value:       k,
					Description: q.ChoiceCriteria[k],
				})
			}
			oq.Choices = choices
		case QuestionScore:
			oq.Type = "score"
			levels := make([]openAIScoreLevel, 0, len(q.ScoreCriteria))
			for idx, text := range q.ScoreCriteria {
				levels = append(levels, scoreCriterionToOpenAILevel(idx, text))
			}
			oq.Levels = levels
		default:
			return nil, nil, fmt.Errorf("question %q: unsupported type %q", key, q.Type)
		}
		questions = append(questions, oq)
	}

	payload := openAIDecisionRequest{
		Model:     model,
		Input:     input,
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
		return nil, nil, err
	}
	return data, orderedKeys, nil
}

func scoreCriterionToOpenAILevel(idx int, text string) openAIScoreLevel {
	trimmed := strings.TrimSpace(text)
	if before, after, ok := strings.Cut(trimmed, ":"); ok {
		label := strings.TrimSpace(before)
		desc := strings.TrimSpace(after)
		if label != "" && len(label) <= 48 && desc != "" {
			return openAIScoreLevel{
				Label:       label,
				Description: desc,
			}
		}
	}
	return openAIScoreLevel{
		Label:       fmt.Sprintf("Level %d", idx),
		Description: trimmed,
	}
}

func decodeOpenAIResponse(providerName string, body []byte, fallbackModel string, orderedKeys []string, latencyMs int64) (*DecisionResponse, error) {
	if blocked := classifyContentBlockedBody(providerName, http.StatusOK, body, latencyMs); blocked != nil {
		return nil, blocked
	}
	var raw openAIDecisionResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode openai decisions response: %w", err)
	}
	if len(raw.Answers) == 0 {
		return nil, fmt.Errorf("openai decisions response contained no answers")
	}

	answers := make(map[string]Answer, len(raw.Answers))
	for i, a := range raw.Answers {
		key := strings.TrimSpace(a.Name)
		if key == "" && i < len(orderedKeys) {
			key = orderedKeys[i]
		}
		if key == "" {
			return nil, fmt.Errorf("openai decisions response answer[%d] missing name", i)
		}

		aType := strings.ToLower(strings.TrimSpace(a.Type))
		switch aType {
		case "refusal":
			return nil, &ContentBlockedError{
				Provider:   providerName,
				StatusCode: http.StatusOK,
				Category:   ContentBlockCategoryRefusal,
				Detail:     fmt.Sprintf("refused question %q", key),
				LatencyMs:  latencyMs,
			}
		case "predicate":
			if a.Probability == nil {
				return nil, fmt.Errorf("openai decisions response predicate answer %q missing probability", key)
			}
			pVal := *a.Probability
			answers[key] = Answer{
				Type:       QuestionNoul,
				Noul:       &pVal,
				Confidence: pVal,
			}
		case "choice":
			probs, err := parseOpenAIChoiceProbabilities(a.Probabilities)
			if err != nil {
				return nil, fmt.Errorf("openai decisions response choice %q probabilities: %w", key, err)
			}
			answers[key] = Answer{
				Type:          QuestionChoice,
				Choice:        rawScalarToString(a.Choice),
				Confidence:    a.Confidence,
				Probabilities: probs,
			}
		case "score":
			probs, legend, err := parseOpenAIScoreProbabilities(a.Probabilities)
			if err != nil {
				return nil, fmt.Errorf("openai decisions response score %q probabilities: %w", key, err)
			}
			answers[key] = Answer{
				Type:          QuestionScore,
				Score:         a.Score,
				Confidence:    a.Confidence,
				Probabilities: probs,
				Legend:        legend,
			}
		default:
			return nil, fmt.Errorf("openai decisions response answer %q: unsupported type %q", key, a.Type)
		}
	}

	inTok := firstNonZero(raw.Usage.InputTokens, raw.Usage.PromptTokens, raw.Usage.TotalInputTokens)
	outTok := firstNonZero(raw.Usage.OutputTokens, raw.Usage.CompletionTokens, raw.Usage.TotalOutputTokens)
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

func parseOpenAIChoiceProbabilities(raw json.RawMessage) (map[string]float64, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var fp flexibleProbabilities
	if err := json.Unmarshal(raw, &fp); err != nil {
		return nil, err
	}
	return map[string]float64(fp), nil
}

func parseOpenAIScoreProbabilities(raw json.RawMessage) (map[string]float64, map[string]string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil, nil
	}
	if strings.HasPrefix(trimmed, "{") {
		var m map[string]float64
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, nil, err
		}
		return m, nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		// Try plain []float64 first (e.g. [0.01, 0.04, 0.95]).
		var floatArr []float64
		if err := json.Unmarshal(raw, &floatArr); err == nil {
			probs := make(map[string]float64, len(floatArr))
			for idx, val := range floatArr {
				probs[strconv.Itoa(idx)] = val
			}
			return probs, nil, nil
		}
		// Official OpenAI shape: [{"value": 0, "label": "...", "probability": 0.1}]
		var objArr []struct {
			Value       json.RawMessage `json:"value"`
			Key         string          `json:"key"`
			Label       string          `json:"label"`
			Probability float64         `json:"probability"`
		}
		if err := json.Unmarshal(raw, &objArr); err != nil {
			return nil, nil, err
		}
		probs := make(map[string]float64, len(objArr))
		var legend map[string]string
		for idx, item := range objArr {
			k := item.Key
			if k == "" && len(item.Value) > 0 {
				k = rawScalarToString(item.Value)
			}
			if k == "" {
				k = strconv.Itoa(idx)
			}
			probs[k] = item.Probability
			if item.Label != "" {
				if legend == nil {
					legend = make(map[string]string, len(objArr))
				}
				legend[k] = item.Label
			}
		}
		return probs, legend, nil
	}
	return nil, nil, fmt.Errorf("unexpected score probabilities JSON: %s", truncateString(trimmed, 100))
}
