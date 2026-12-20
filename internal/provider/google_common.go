package provider

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
)

type googleDecisionRequest struct {
	Model     string                    `json:"model"`
	Input     any                       `json:"input"`
	Questions map[string]googleQuestion `json:"questions"`
}

type googleInputPart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MIMEType string `json:"mime_type,omitempty"`
	Data     string `json:"data,omitempty"`
}

type googleQuestion struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

type googleDecisionResponse struct {
	Model   string                  `json:"model"`
	Answers map[string]googleAnswer `json:"answers"`
	Usage   googleUsage             `json:"usage"`
}

type googleAnswer struct {
	Type          string             `json:"type"`
	Noul          *float64           `json:"noul,omitempty"`
	Choice        string             `json:"choice,omitempty"`
	Score         *float64           `json:"score,omitempty"`
	Confidence    float64            `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Legend        map[string]string  `json:"legend,omitempty"`
}

type googleUsage struct {
	TotalInputTokens  int `json:"total_input_tokens"`
	TotalOutputTokens int `json:"total_output_tokens"`
	TotalTokens       int `json:"total_tokens"`
	InputTokens       int `json:"input_tokens"`
	OutputTokens      int `json:"output_tokens"`
}

func encodeGoogleRequest(model string, req *DecisionRequest) ([]byte, error) {
	return encodeGoogleRequestWithOptions(model, req, false)
}

func encodeGoogleRequestWithOptions(model string, req *DecisionRequest, redactImages bool) ([]byte, error) {
	if model == "" {
		model = req.Model
	}
	if len(req.Input) == 0 {
		return nil, fmt.Errorf("decision request input cannot be empty")
	}
	if len(req.Questions) == 0 {
		return nil, fmt.Errorf("decision request questions cannot be empty")
	}

	var input any
	if len(req.Input) == 1 && req.Input[0].Kind == KindText {
		input = req.Input[0].Text
	} else {
		parts := make([]googleInputPart, 0, len(req.Input))
		for _, p := range req.Input {
			switch p.Kind {
			case KindText:
				parts = append(parts, googleInputPart{
					Type: "text",
					Text: p.Text,
				})
			case KindImage:
				mime := p.MIMEType
				if mime == "" {
					mime = "image/jpeg"
				}
				data := base64.StdEncoding.EncodeToString(p.Data)
				if redactImages {
					data = fmt.Sprintf("<omitted %s %d bytes>", mime, len(p.Data))
				}
				parts = append(parts, googleInputPart{
					Type:     "image",
					MIMEType: mime,
					Data:     data,
				})
			default:
				return nil, fmt.Errorf("unsupported input kind %q", p.Kind)
			}
		}
		input = parts
	}

	questions := make(map[string]googleQuestion, len(req.Questions))
	for key, q := range req.Questions {
		gq := googleQuestion{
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

	payload := googleDecisionRequest{
		Model:     model,
		Input:     input,
		Questions: questions,
	}
	if redactImages {
		return marshalJSONNoEscape(payload)
	}
	return json.Marshal(payload)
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

func decodeGoogleResponse(body []byte, fallbackModel string, latencyMs int64) (*DecisionResponse, error) {
	var raw googleDecisionResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode google decisions response: %w", err)
	}
	if len(raw.Answers) == 0 {
		return nil, fmt.Errorf("google decisions response contained no answers")
	}

	answers := make(map[string]Answer, len(raw.Answers))
	for k, a := range raw.Answers {
		answers[k] = Answer{
			Type:          QuestionType(a.Type),
			Noul:          a.Noul,
			Choice:        a.Choice,
			Score:         a.Score,
			Confidence:    a.Confidence,
			Probabilities: a.Probabilities,
			Legend:        a.Legend,
		}
	}

	inTok := raw.Usage.TotalInputTokens
	if inTok == 0 {
		inTok = raw.Usage.InputTokens
	}
	outTok := raw.Usage.TotalOutputTokens
	if outTok == 0 {
		outTok = raw.Usage.OutputTokens
	}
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
