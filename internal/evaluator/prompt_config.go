package evaluator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"unicode"

	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/provider"
	"github.com/revincx/ai-captcha-bot/prompts"
)

const promptSchemaVersion = 1

// PromptText unmarshals either a JSON string or an array of strings joined with "\n".
type PromptText string

func (p *PromptText) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*p = ""
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*p = PromptText(s)
		return nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var lines []string
		if err := json.Unmarshal(data, &lines); err != nil {
			return err
		}
		*p = PromptText(strings.Join(lines, "\n"))
		return nil
	}
	return fmt.Errorf("prompt text must be a JSON string or array of strings")
}

// InputTemplate holds framing text and XML-like wrapper tags for the decision input.
type InputTemplate struct {
	SystemPreamble          PromptText `json:"system_preamble"`
	CustomRulesPriorityNote PromptText `json:"custom_rules_priority_note"`
	GroupContextTag         string     `json:"group_context_tag"`
	UserProfileTag          string     `json:"user_profile_tag"`
	AvatarAttachedNote      string     `json:"avatar_attached_note"`
}

// LanguageDescriptions defines prompt descriptions for detected_language choice criteria.
type LanguageDescriptions struct {
	Common           map[string]string `json:"common"`
	Extra            map[string]string `json:"extra,omitempty"`
	FallbackTemplate string            `json:"fallback_template"`
}

// QuestionTemplate defines a single typed decision question loaded from JSON.
type QuestionTemplate struct {
	Type           provider.QuestionType `json:"type"`
	Instructions   PromptText            `json:"instructions"`
	RawCriteria    json.RawMessage       `json:"criteria,omitempty"`
	ScoreCriteria  []string              `json:"-"`
	ChoiceCriteria map[string]string     `json:"-"`
}

// PromptConfig is the validated, structured Gemini Decisions 2 prompt definition.
type PromptConfig struct {
	SchemaVersion        int                         `json:"schema_version"`
	Description          string                      `json:"description,omitempty"`
	InputTemplate        InputTemplate               `json:"input_template"`
	LanguageDescriptions LanguageDescriptions        `json:"language_descriptions"`
	Questions            map[string]QuestionTemplate `json:"questions"`

	fingerprint string
}

var defaultPromptConfig *PromptConfig

func init() {
	cfg, err := ParsePromptConfig(prompts.DecisionsPromptJSON)
	if err != nil {
		panic(fmt.Sprintf("invalid embedded prompts/decisions_prompt.json: %v", err))
	}
	defaultPromptConfig = cfg
}

// DefaultPromptConfig returns the validated prompt configuration embedded at build time.
func DefaultPromptConfig() *PromptConfig {
	return defaultPromptConfig
}

// LoadPromptConfigFile reads, parses, and validates a prompt JSON file from disk.
func LoadPromptConfigFile(path string) (*PromptConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read prompt config %q: %w", path, err)
	}
	return ParsePromptConfig(raw)
}

// ParsePromptConfig parses, decodes typed question criteria, validates, and fingerprints prompt JSON.
func ParsePromptConfig(raw []byte) (*PromptConfig, error) {
	var cfg PromptConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse prompt config json: %w", err)
	}

	for key, q := range cfg.Questions {
		trimmedCriteria := strings.TrimSpace(string(q.RawCriteria))
		switch q.Type {
		case provider.QuestionScore:
			if trimmedCriteria == "" || trimmedCriteria == "null" {
				return nil, fmt.Errorf("question %q: score criteria is required", key)
			}
			var sc []string
			if err := json.Unmarshal(q.RawCriteria, &sc); err != nil {
				return nil, fmt.Errorf("question %q: score criteria must be an array of strings: %w", key, err)
			}
			q.ScoreCriteria = sc
		case provider.QuestionChoice:
			if trimmedCriteria == "" || trimmedCriteria == "null" {
				return nil, fmt.Errorf("question %q: choice criteria is required", key)
			}
			var cc map[string]string
			if err := json.Unmarshal(q.RawCriteria, &cc); err != nil {
				return nil, fmt.Errorf("question %q: choice criteria must be an object mapping key to description: %w", key, err)
			}
			q.ChoiceCriteria = cc
		case provider.QuestionNoul:
			if trimmedCriteria != "" && trimmedCriteria != "null" && trimmedCriteria != "{}" && trimmedCriteria != "[]" {
				return nil, fmt.Errorf("question %q: noul question must not define criteria", key)
			}
		default:
			return nil, fmt.Errorf("question %q: unsupported type %q", key, q.Type)
		}
		cfg.Questions[key] = q
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	cfg.fingerprint = computePromptFingerprint(&cfg)
	return &cfg, nil
}

// Fingerprint returns the canonical SHA-256 hex digest of the semantic prompt fields.
func (c *PromptConfig) Fingerprint() string {
	if c == nil {
		return ""
	}
	return c.fingerprint
}

// Validate checks schema version, wrapper tags, language descriptions, and required questions.
func (c *PromptConfig) Validate() error {
	if c.SchemaVersion != promptSchemaVersion {
		return fmt.Errorf("unsupported prompt schema_version %d (expected %d)", c.SchemaVersion, promptSchemaVersion)
	}
	if strings.TrimSpace(string(c.InputTemplate.SystemPreamble)) == "" {
		return fmt.Errorf("input_template.system_preamble is required")
	}
	if strings.TrimSpace(string(c.InputTemplate.CustomRulesPriorityNote)) == "" {
		return fmt.Errorf("input_template.custom_rules_priority_note is required")
	}
	if err := validateTagName("input_template.group_context_tag", c.InputTemplate.GroupContextTag); err != nil {
		return err
	}
	if err := validateTagName("input_template.user_profile_tag", c.InputTemplate.UserProfileTag); err != nil {
		return err
	}
	if strings.TrimSpace(c.InputTemplate.AvatarAttachedNote) == "" {
		return fmt.Errorf("input_template.avatar_attached_note is required")
	}

	if len(c.LanguageDescriptions.Common) == 0 {
		return fmt.Errorf("language_descriptions.common must not be empty")
	}
	for k, v := range c.LanguageDescriptions.Common {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return fmt.Errorf("language_descriptions.common contains empty key or value (%q: %q)", k, v)
		}
	}
	for k, v := range c.LanguageDescriptions.Extra {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return fmt.Errorf("language_descriptions.extra contains empty key or value (%q: %q)", k, v)
		}
	}
	if !strings.Contains(c.LanguageDescriptions.FallbackTemplate, "{{code}}") {
		return fmt.Errorf("language_descriptions.fallback_template must contain {{code}}")
	}

	requiredQuestions := []struct {
		key             string
		qType           provider.QuestionType
		minScoreLevels  int
		requiredChoices []string
		mustContain     string
	}{
		{key: qSpamScore, qType: provider.QuestionScore, minScoreLevels: 2},
		{key: qCrawlingBotScore, qType: provider.QuestionScore, minScoreLevels: 2},
		{key: qLanguageMatchScore, qType: provider.QuestionScore, minScoreLevels: 2, mustContain: "{{allowed_languages}}"},
		{key: qDetectedLanguage, qType: provider.QuestionChoice, requiredChoices: []string{"other", "unknown"}},
		{key: qAuthenticityScore, qType: provider.QuestionScore, minScoreLevels: 2},
		{key: qAvatarRisk, qType: provider.QuestionNoul},
		{key: qCustomRulesViolation, qType: provider.QuestionScore, minScoreLevels: 2, mustContain: "{{custom_rules}}"},
		{key: qOverallRisk, qType: provider.QuestionChoice, requiredChoices: []string{"safe", "suspicious", "high_risk"}},
	}

	for _, req := range requiredQuestions {
		q, ok := c.Questions[req.key]
		if !ok {
			return fmt.Errorf("missing required question %q", req.key)
		}
		if q.Type != req.qType {
			return fmt.Errorf("question %q: expected type %q, got %q", req.key, req.qType, q.Type)
		}
		if strings.TrimSpace(string(q.Instructions)) == "" {
			return fmt.Errorf("question %q: instructions must not be empty", req.key)
		}
		if req.mustContain != "" && !strings.Contains(string(q.Instructions), req.mustContain) {
			return fmt.Errorf("question %q: instructions must contain %s", req.key, req.mustContain)
		}
		if req.qType == provider.QuestionScore {
			if len(q.ScoreCriteria) < req.minScoreLevels {
				return fmt.Errorf("question %q: score criteria must have at least %d items", req.key, req.minScoreLevels)
			}
			for i, item := range q.ScoreCriteria {
				if strings.TrimSpace(item) == "" {
					return fmt.Errorf("question %q: score criteria[%d] must not be empty", req.key, i)
				}
			}
		}
		if req.qType == provider.QuestionChoice {
			for k, v := range q.ChoiceCriteria {
				if strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
					return fmt.Errorf("question %q: choice criteria contains empty key or value (%q: %q)", req.key, k, v)
				}
			}
			for _, needed := range req.requiredChoices {
				if strings.TrimSpace(q.ChoiceCriteria[needed]) == "" {
					return fmt.Errorf("question %q: choice criteria missing required key %q", req.key, needed)
				}
			}
		}
	}
	return nil
}

// LanguagePromptDesc returns the English prompt description for a language code.
func (c *PromptConfig) LanguagePromptDesc(code string) string {
	norm := domain.NormalizeLanguageCode(code)
	if norm != "" {
		if desc, ok := c.LanguageDescriptions.Common[norm]; ok {
			return desc
		}
		if desc, ok := c.LanguageDescriptions.Extra[norm]; ok {
			return desc
		}
		code = norm
	}
	return strings.ReplaceAll(c.LanguageDescriptions.FallbackTemplate, "{{code}}", code)
}

func validateTagName(field, tag string) error {
	if tag == "" {
		return fmt.Errorf("%s is required", field)
	}
	if strings.ContainsAny(tag, "<>") {
		return fmt.Errorf("%s %q must not contain '<' or '>'", field, tag)
	}
	for _, r := range tag {
		if unicode.IsSpace(r) {
			return fmt.Errorf("%s %q must not contain whitespace", field, tag)
		}
	}
	return nil
}

func computePromptFingerprint(c *PromptConfig) string {
	type canonicalQuestion struct {
		Type           provider.QuestionType `json:"type"`
		Instructions   string                `json:"instructions"`
		ScoreCriteria  []string              `json:"score_criteria,omitempty"`
		ChoiceCriteria map[string]string     `json:"choice_criteria,omitempty"`
	}
	questions := make(map[string]canonicalQuestion, len(c.Questions))
	for k, q := range c.Questions {
		questions[k] = canonicalQuestion{
			Type:           q.Type,
			Instructions:   string(q.Instructions),
			ScoreCriteria:  q.ScoreCriteria,
			ChoiceCriteria: q.ChoiceCriteria,
		}
	}
	canonical := struct {
		SchemaVersion        int                          `json:"schema_version"`
		InputTemplate        InputTemplate                `json:"input_template"`
		LanguageDescriptions LanguageDescriptions         `json:"language_descriptions"`
		Questions            map[string]canonicalQuestion `json:"questions"`
	}{
		SchemaVersion:        c.SchemaVersion,
		InputTemplate:        c.InputTemplate,
		LanguageDescriptions: c.LanguageDescriptions,
		Questions:            questions,
	}
	raw, _ := json.Marshal(canonical)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
