package evaluator

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/revincx/ai-captcha-bot/internal/cache"
	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/provider"
)

// Evaluator orchestrates provider selection, two-tier caching, Gemini Decision 2 invocation,
// and deterministic multi-dimensional policy verdict calculation.
type Evaluator struct {
	registry              *provider.Registry
	cache                 *cache.DecisionCache
	prompts               *PromptConfig
	allowProviderOverride bool
	timeout               time.Duration
	logger                *slog.Logger
}

func New(registry *provider.Registry, decisionCache *cache.DecisionCache, allowProviderOverride bool, timeout time.Duration, logger *slog.Logger) *Evaluator {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Evaluator{
		registry:              registry,
		cache:                 decisionCache,
		prompts:               DefaultPromptConfig(),
		allowProviderOverride: allowProviderOverride,
		timeout:               timeout,
		logger:                logger,
	}
}

// SetPromptConfig overrides the prompt configuration used for decision requests (ignores nil).
func (e *Evaluator) SetPromptConfig(cfg *PromptConfig) {
	if cfg != nil {
		e.prompts = cfg
	}
}

// ResolveProvider selects the effective provider for a group configuration.
func (e *Evaluator) ResolveProvider(groupCfg domain.GroupConfig) provider.Provider {
	if e.allowProviderOverride && groupCfg.ProviderName != "" {
		if p, ok := e.registry.Get(groupCfg.ProviderName); ok {
			return p
		}
	}
	return e.registry.Default()
}

// LookupCached performs a read-only cache lookup strictly in user_group mode so callers can
// skip profile/avatar collection API calls on cache hits. Cached scores are still re-checked
// against the group's current thresholds via ApplyPolicy.
func (e *Evaluator) LookupCached(
	ctx context.Context,
	groupCfg domain.GroupConfig,
	profile domain.UserProfile,
) (*domain.EvaluationResult, bool) {
	if e == nil || e.cache == nil || !groupCfg.CacheEnabled || e.cache.KeyMode() != config.CacheKeyUserGroup {
		return nil, false
	}
	prov := e.ResolveProvider(groupCfg)
	if prov == nil {
		return nil, false
	}
	promptCfg := e.prompts
	if promptCfg == nil {
		promptCfg = DefaultPromptConfig()
	}
	policyFP := groupCfg.PolicyFingerprint() + ":" + promptCfg.Fingerprint()

	res, ok := e.cache.Get(ctx, cache.KeyParams{
		ChatID:            groupCfg.ChatID,
		UserID:            profile.UserID,
		ProviderName:      prov.Name(),
		Model:             prov.Model(),
		PolicyFingerprint: policyFP,
	})
	if !ok {
		return nil, false
	}

	evaluated := *res
	ApplyPolicy(groupCfg, &evaluated)
	e.logEvaluationResult(ctx, groupCfg, profile, &evaluated)
	return &evaluated, true
}

// Evaluate scores a user profile against groupCfg using cache (unless bypassCache=true).
// Cached raw dimensional scores are always re-checked against the group's current thresholds
// so threshold adjustments take effect immediately without wasting AI API calls.
func (e *Evaluator) Evaluate(
	ctx context.Context,
	groupCfg domain.GroupConfig,
	profile domain.UserProfile,
	bypassCache bool,
) (*domain.EvaluationResult, error) {
	prov := e.ResolveProvider(groupCfg)
	if prov == nil {
		return nil, fmt.Errorf("no AI provider available")
	}

	promptCfg := e.prompts
	if promptCfg == nil {
		promptCfg = DefaultPromptConfig()
	}
	promptFP := promptCfg.Fingerprint()

	profileHash := profile.ProfileHash()
	policyFP := groupCfg.PolicyFingerprint() + ":" + promptFP
	if e.logger.Enabled(ctx, slog.LevelDebug) {
		profileJSON, _ := json.Marshal(profile)
		e.logger.DebugContext(ctx, "starting user evaluation",
			"chat_id", groupCfg.ChatID,
			"user_id", profile.UserID,
			"username", profile.Username,
			"display_name", profile.DisplayName(),
			"join_source", profile.JoinSource,
			"provider", prov.Name(),
			"model", prov.Model(),
			"cache_enabled", groupCfg.CacheEnabled,
			"bypass_cache", bypassCache,
			"profile_hash", profileHash,
			"policy_fingerprint", policyFP,
			"prompt_fingerprint", promptFP,
			"profile_json", string(profileJSON),
		)
	}

	compute := func(c context.Context) (*domain.EvaluationResult, error) {
		callCtx, cancel := context.WithTimeout(c, e.timeout)
		defer cancel()

		req := BuildDecisionRequestWithPrompts(promptCfg, groupCfg, profile, prov.Model())
		resp, err := prov.Decide(callCtx, req)
		if err != nil {
			if blocked, ok := provider.AsContentBlocked(err); ok {
				cat := sanitizeBlockedCategory(blocked.Category)
				e.logger.WarnContext(c, "user evaluation input blocked by upstream safety filter; rejecting directly",
					"chat_id", groupCfg.ChatID,
					"user_id", profile.UserID,
					"username", profile.Username,
					"join_source", profile.JoinSource,
					"provider", prov.Name(),
					"provider_type", prov.Type(),
					"model", prov.Model(),
					"status_code", blocked.StatusCode,
					"category", cat,
					"detail", blocked.Detail,
					"latency_ms", blocked.LatencyMs,
				)
				res := buildContentBlockedResult(prov, profileHash, blocked)
				return &res, nil
			}
			return nil, err
		}
		res := mapAnswersToResult(groupCfg, req, resp, prov, profileHash)
		return &res, nil
	}

	var res *domain.EvaluationResult
	var err error
	if e.cache != nil && groupCfg.CacheEnabled && !bypassCache {
		ttl := time.Duration(groupCfg.CacheTTLSec) * time.Second
		params := cache.KeyParams{
			ChatID:            groupCfg.ChatID,
			UserID:            profile.UserID,
			ProviderName:      prov.Name(),
			Model:             prov.Model(),
			PolicyFingerprint: policyFP,
			ProfileHash:       profileHash,
		}
		res, err = e.cache.GetOrCompute(ctx, params, ttl, compute)
	} else {
		res, err = compute(ctx)
	}
	if err != nil {
		return nil, err
	}

	// Always recompute deterministic verdict against current group thresholds/weights.
	evaluated := *res
	ApplyPolicy(groupCfg, &evaluated)
	e.logEvaluationResult(ctx, groupCfg, profile, &evaluated)
	return &evaluated, nil
}

func (e *Evaluator) logEvaluationResult(ctx context.Context, cfg domain.GroupConfig, profile domain.UserProfile, res *domain.EvaluationResult) {
	attrs := []any{
		"chat_id", cfg.ChatID,
		"user_id", profile.UserID,
		"username", profile.Username,
		"join_source", profile.JoinSource,
		"verdict", string(res.Verdict),
		"composite_risk", round2(res.CompositeRisk),
	}
	if res.Spam.Enabled {
		attrs = append(attrs, "spam_score", round2(res.Spam.Score))
	}
	if res.CrawlingBot.Enabled {
		attrs = append(attrs, "bot_score", round2(res.CrawlingBot.Score))
	}
	if res.LanguageMatch.Enabled {
		attrs = append(attrs, "lang_match", round2(res.LanguageMatch.Score))
	}
	if res.DetectedLanguage != "" {
		attrs = append(attrs, "detected_lang", res.DetectedLanguage)
	}
	if res.ProfileAuthenticity.Enabled {
		attrs = append(attrs, "auth_score", round2(res.ProfileAuthenticity.Score))
	}
	if res.AvatarRisk != nil && res.AvatarRisk.Enabled {
		attrs = append(attrs, "avatar_risk", round2(res.AvatarRisk.Score))
	}
	if res.CustomRules != nil && res.CustomRules.Enabled {
		attrs = append(attrs,
			"custom_rules_decision", string(res.CustomRules.Choice),
			"custom_rules_confidence", round2(res.CustomRules.Confidence),
		)
	}
	if res.ContentBlocked {
		attrs = append(attrs, "content_blocked", true, "content_blocked_reason", res.ContentBlockedReason)
	}
	attrs = append(attrs,
		"overall_risk", res.OverallRiskChoice,
		"reasons", res.Reasons,
		"from_cache", res.FromCache,
		"provider", res.ProviderName,
		"model", res.Model,
		"latency_ms", res.LatencyMs,
		"input_tokens", res.InputTokens,
	)
	e.logger.InfoContext(ctx, "user evaluation completed", attrs...)

	if e.logger.Enabled(ctx, slog.LevelDebug) {
		scoresJSON, _ := json.Marshal(res)
		thresholds := struct {
			SpamReject        float64 `json:"spam_reject"`
			CrawlingBotReject float64 `json:"crawling_bot_reject"`
			LanguageMismatch  float64 `json:"language_mismatch"`
			CompositeReject   float64 `json:"composite_reject"`
			Borderline        float64 `json:"borderline"`
			WeightSpam        float64 `json:"weight_spam"`
			WeightCrawlingBot float64 `json:"weight_crawling_bot"`
			WeightLanguage    float64 `json:"weight_language"`
			WeightAuth        float64 `json:"weight_authenticity"`
		}{
			SpamReject:        cfg.SpamRejectThreshold,
			CrawlingBotReject: cfg.CrawlingBotRejectThreshold,
			LanguageMismatch:  cfg.LanguageMismatchThreshold,
			CompositeReject:   cfg.CompositeRejectThreshold,
			Borderline:        cfg.BorderlineThreshold,
			WeightSpam:        cfg.WeightSpam,
			WeightCrawlingBot: cfg.WeightCrawlingBot,
			WeightLanguage:    cfg.WeightLanguage,
			WeightAuth:        cfg.WeightAuthenticity,
		}
		thresholdsJSON, _ := json.Marshal(thresholds)
		e.logger.DebugContext(ctx, "user evaluation detailed scores",
			"chat_id", cfg.ChatID,
			"user_id", profile.UserID,
			"join_source", profile.JoinSource,
			"verdict", string(res.Verdict),
			"from_cache", res.FromCache,
			"scores_json", string(scoresJSON),
			"thresholds_json", string(thresholdsJSON),
		)
	}
}

func mapAnswersToResult(
	groupCfg domain.GroupConfig,
	req *provider.DecisionRequest,
	resp *provider.DecisionResponse,
	prov provider.Provider,
	profileHash string,
) domain.EvaluationResult {
	res := domain.EvaluationResult{
		ProviderName: prov.Name(),
		ProviderType: prov.Type(),
		Model:        resp.Model,
		InputTokens:  resp.Usage.InputTokens,
		OutputTokens: resp.Usage.OutputTokens,
		LatencyMs:    resp.LatencyMs,
		EvaluatedAt:  time.Now().UTC(),
		ProfileHash:  profileHash,
	}

	if q, ok := req.Questions[qSpamScore]; ok {
		if a, exists := resp.Answers[qSpamScore]; exists {
			res.Spam = normalizeScoreAnswer(a, len(q.ScoreCriteria))
		}
	}
	if q, ok := req.Questions[qCrawlingBotScore]; ok {
		if a, exists := resp.Answers[qCrawlingBotScore]; exists {
			res.CrawlingBot = normalizeScoreAnswer(a, len(q.ScoreCriteria))
		}
	}
	if q, ok := req.Questions[qLanguageMatchScore]; ok {
		if a, exists := resp.Answers[qLanguageMatchScore]; exists {
			res.LanguageMatch = normalizeScoreAnswer(a, len(q.ScoreCriteria))
		}
	}
	if a, exists := resp.Answers[qDetectedLanguage]; exists {
		if norm := domain.NormalizeLanguageCode(a.Choice); norm != "" {
			res.DetectedLanguage = norm
		} else {
			res.DetectedLanguage = a.Choice
		}
		res.DetectedLanguageConfidence = a.Confidence
		if len(a.Probabilities) > 0 {
			probs := make(map[string]float64, len(a.Probabilities))
			for k, v := range a.Probabilities {
				probs[k] = v
			}
			res.DetectedLanguageProbabilities = probs
		}
	}
	if q, ok := req.Questions[qAuthenticityScore]; ok {
		if a, exists := resp.Answers[qAuthenticityScore]; exists {
			res.ProfileAuthenticity = normalizeScoreAnswer(a, len(q.ScoreCriteria))
		}
	}
	if _, ok := req.Questions[qAvatarRisk]; ok {
		if a, exists := resp.Answers[qAvatarRisk]; exists && a.Noul != nil {
			val := clamp01(*a.Noul)
			res.AvatarRisk = &domain.DimensionScore{
				Enabled:    true,
				Score:      val,
				RawScore:   *a.Noul,
				Confidence: a.Confidence,
			}
		}
	}
	if _, ok := req.Questions[qCustomRulesDecision]; ok {
		if a, exists := resp.Answers[qCustomRulesDecision]; exists {
			cr := &domain.CustomRulesResult{
				Enabled:    true,
				Choice:     domain.NormalizeCustomRulesChoice(a.Choice),
				Confidence: a.Confidence,
			}
			if len(a.Probabilities) > 0 {
				probs := make(map[string]float64, len(a.Probabilities))
				for k, v := range a.Probabilities {
					probs[k] = v
				}
				cr.Probabilities = probs
			}
			res.CustomRules = cr
		}
	}
	if a, exists := resp.Answers[qOverallRisk]; exists {
		res.OverallRiskChoice = a.Choice
		res.OverallRiskConfidence = a.Confidence
	}

	_ = groupCfg
	return res
}

func normalizeScoreAnswer(a provider.Answer, numLevels int) domain.DimensionScore {
	ds := domain.DimensionScore{
		Enabled:       true,
		Confidence:    a.Confidence,
		Probabilities: a.Probabilities,
	}
	if a.Score == nil {
		return ds
	}
	ds.RawScore = *a.Score
	denom := float64(numLevels - 1)
	if denom <= 0 {
		denom = 4
	}
	ds.Score = clamp01(*a.Score / denom)
	return ds
}

// ApplyPolicy computes CompositeRisk, Verdict, and human-readable Reasons deterministically.
func ApplyPolicy(cfg domain.GroupConfig, res *domain.EvaluationResult) {
	if res.ContentBlocked {
		cat := sanitizeBlockedCategory(res.ContentBlockedReason)
		res.ContentBlockedReason = cat
		res.CompositeRisk = 1.0
		res.Verdict = domain.VerdictReject
		res.Reasons = []string{"input_blocked_by_safety_filter=" + cat}
		return
	}
	var weightedSum float64
	var weightTotal float64

	if res.Spam.Enabled && cfg.EnableSpam {
		weightedSum += res.Spam.Score * cfg.WeightSpam
		weightTotal += cfg.WeightSpam
	}
	if res.CrawlingBot.Enabled && cfg.EnableCrawlingBot {
		weightedSum += res.CrawlingBot.Score * cfg.WeightCrawlingBot
		weightTotal += cfg.WeightCrawlingBot
	}
	allowed := domain.NormalizeLanguages(cfg.AllowedLanguages)
	langActive := res.LanguageMatch.Enabled && cfg.EnableLanguage && len(allowed) > 0
	var langRisk float64
	if langActive {
		effectiveMatch := computeEffectiveLanguageMatch(res, allowed)
		langRisk = clamp01(1.0 - effectiveMatch)
		weightedSum += langRisk * cfg.WeightLanguage
		weightTotal += cfg.WeightLanguage
	}
	if res.ProfileAuthenticity.Enabled && cfg.EnableAuthenticity {
		authRisk := clamp01(1.0 - res.ProfileAuthenticity.Score)
		weightedSum += authRisk * cfg.WeightAuthenticity
		weightTotal += cfg.WeightAuthenticity
	}

	composite := 0.0
	if weightTotal > 0 {
		composite = clamp01(weightedSum / weightTotal)
	}

	var avatarReason string
	if res.AvatarRisk != nil && res.AvatarRisk.Enabled && cfg.EnableAvatarImage {
		if res.AvatarRisk.Score >= 0.85 {
			composite = math.Max(composite, clamp01(0.5*composite+0.5*res.AvatarRisk.Score))
			avatarReason = fmt.Sprintf("avatar_risk=%.2f (high)", res.AvatarRisk.Score)
		} else if res.AvatarRisk.Score >= 0.65 {
			composite = math.Max(composite, clamp01(composite+0.10))
			avatarReason = fmt.Sprintf("avatar_risk=%.2f (elevated)", res.AvatarRisk.Score)
		}
	}

	res.CompositeRisk = round2(composite)

	// Custom group rules take highest priority over built-in heuristics when matched.
	if res.CustomRules != nil && res.CustomRules.Enabled && strings.TrimSpace(cfg.CustomRules) != "" {
		switch domain.NormalizeCustomRulesChoice(string(res.CustomRules.Choice)) {
		case domain.CustomRulesApprove:
			res.Verdict = domain.VerdictApprove
			res.Reasons = []string{fmt.Sprintf("custom_rules=approve (conf=%.2f)", res.CustomRules.Confidence)}
			return
		case domain.CustomRulesReject:
			res.Verdict = domain.VerdictReject
			res.Reasons = []string{fmt.Sprintf("custom_rules=reject (conf=%.2f)", res.CustomRules.Confidence)}
			return
		}
	}

	reasons := make([]string, 0, 6)
	hardReject := false

	if res.Spam.Enabled && cfg.EnableSpam && res.Spam.Score >= cfg.SpamRejectThreshold {
		hardReject = true
		reasons = append(reasons, fmt.Sprintf("spam_score=%.2f >= %.2f", res.Spam.Score, cfg.SpamRejectThreshold))
	}
	if res.CrawlingBot.Enabled && cfg.EnableCrawlingBot && res.CrawlingBot.Score >= cfg.CrawlingBotRejectThreshold {
		hardReject = true
		reasons = append(reasons, fmt.Sprintf("crawling_bot_score=%.2f >= %.2f", res.CrawlingBot.Score, cfg.CrawlingBotRejectThreshold))
	}
	if langActive && langRisk >= cfg.LanguageMismatchThreshold {
		hardReject = true
		reasons = append(reasons, fmt.Sprintf("language_mismatch=%.2f >= %.2f (detected=%s, allowed=%s)",
			langRisk, cfg.LanguageMismatchThreshold, res.DetectedLanguage, strings.Join(allowed, ",")))
	}
	if avatarReason != "" {
		reasons = append(reasons, avatarReason)
	}

	if res.CompositeRisk >= cfg.CompositeRejectThreshold {
		hardReject = true
		reasons = append(reasons, fmt.Sprintf("composite_risk=%.2f >= %.2f", res.CompositeRisk, cfg.CompositeRejectThreshold))
	}

	switch {
	case hardReject:
		res.Verdict = domain.VerdictReject
	case res.CompositeRisk >= cfg.BorderlineThreshold || res.OverallRiskChoice == "suspicious":
		res.Verdict = domain.VerdictBorderline
		if len(reasons) == 0 {
			reasons = append(reasons, fmt.Sprintf("borderline_risk=%.2f >= %.2f", res.CompositeRisk, cfg.BorderlineThreshold))
		}
	default:
		res.Verdict = domain.VerdictApprove
	}
	res.Reasons = reasons
}

func computeEffectiveLanguageMatch(res *domain.EvaluationResult, allowed []string) float64 {
	effective := clamp01(res.LanguageMatch.Score)
	if len(res.DetectedLanguageProbabilities) > 0 {
		var allowedProb float64
		for code, p := range res.DetectedLanguageProbabilities {
			if domain.HasAllowedLanguage(allowed, code) {
				allowedProb += p
			}
		}
		if allowedProb = clamp01(allowedProb); allowedProb > effective {
			effective = allowedProb
		}
	} else if res.DetectedLanguage != "" && domain.HasAllowedLanguage(allowed, res.DetectedLanguage) {
		if conf := clamp01(res.DetectedLanguageConfidence); conf > effective {
			effective = conf
		}
	}
	return effective
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func sanitizeBlockedCategory(cat string) string {
	switch strings.ToLower(strings.TrimSpace(cat)) {
	case provider.ContentBlockCategoryProhibitedContent,
		provider.ContentBlockCategorySafetyFilter,
		provider.ContentBlockCategoryContentPolicy,
		provider.ContentBlockCategoryModeration,
		provider.ContentBlockCategoryRefusal:
		return strings.ToLower(strings.TrimSpace(cat))
	default:
		return provider.ContentBlockCategorySafetyFilter
	}
}

func buildContentBlockedResult(prov provider.Provider, profileHash string, blocked *provider.ContentBlockedError) domain.EvaluationResult {
	cat := sanitizeBlockedCategory(blocked.Category)
	return domain.EvaluationResult{
		OverallRiskChoice:     "high_risk",
		OverallRiskConfidence: 1.0,
		CompositeRisk:         1.0,
		Verdict:               domain.VerdictReject,
		Reasons:               []string{"input_blocked_by_safety_filter=" + cat},
		ContentBlocked:        true,
		ContentBlockedReason:  cat,
		ProviderName:          prov.Name(),
		ProviderType:          prov.Type(),
		Model:                 prov.Model(),
		LatencyMs:             blocked.LatencyMs,
		EvaluatedAt:           time.Now().UTC(),
		ProfileHash:           profileHash,
	}
}
