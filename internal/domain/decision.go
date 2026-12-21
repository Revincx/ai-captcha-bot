package domain

import "time"

// Verdict represents the final deterministic policy decision for a user evaluation.
type Verdict string

const (
	VerdictApprove    Verdict = "approve"
	VerdictBorderline Verdict = "borderline"
	VerdictReject     Verdict = "reject"
)

// DimensionScore stores a normalized [0.0, 1.0] score and metadata for one evaluation dimension.
type DimensionScore struct {
	Enabled       bool               `json:"enabled"`
	Score         float64            `json:"score"`
	RawScore      float64            `json:"raw_score"`
	Confidence    float64            `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
}

// EvaluationResult contains all dimensional scores, final verdict, and provider metadata.
type EvaluationResult struct {
	Spam                       DimensionScore  `json:"spam"`
	CrawlingBot                DimensionScore  `json:"crawling_bot"`
	LanguageMatch                 DimensionScore     `json:"language_match"`
	DetectedLanguage              string             `json:"detected_language,omitempty"`
	DetectedLanguageConfidence    float64            `json:"detected_language_confidence,omitempty"`
	DetectedLanguageProbabilities map[string]float64 `json:"detected_language_probabilities,omitempty"`
	ProfileAuthenticity           DimensionScore     `json:"profile_authenticity"`
	AvatarRisk                    *DimensionScore    `json:"avatar_risk,omitempty"`
	CustomRulesViolation          *DimensionScore    `json:"custom_rules_violation,omitempty"`

	OverallRiskChoice     string  `json:"overall_risk_choice,omitempty"`
	OverallRiskConfidence float64 `json:"overall_risk_confidence,omitempty"`

	CompositeRisk        float64  `json:"composite_risk"`
	Verdict              Verdict  `json:"verdict"`
	Reasons              []string `json:"reasons,omitempty"`
	ContentBlocked       bool     `json:"content_blocked,omitempty"`
	ContentBlockedReason string   `json:"content_blocked_reason,omitempty"`

	ProviderName string    `json:"provider_name"`
	ProviderType string    `json:"provider_type"`
	Model        string    `json:"model"`
	InputTokens  int       `json:"input_tokens"`
	OutputTokens int       `json:"output_tokens"`
	LatencyMs    int64     `json:"latency_ms"`
	FromCache    bool      `json:"from_cache"`
	EvaluatedAt  time.Time `json:"evaluated_at"`
	ProfileHash  string    `json:"profile_hash,omitempty"`
}
