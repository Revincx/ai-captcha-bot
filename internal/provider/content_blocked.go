package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// ErrContentBlocked is the sentinel error returned when an upstream provider or relay
// explicitly rejects input due to safety filters, content policy, moderation, or refusal.
var ErrContentBlocked = errors.New("input blocked by upstream safety filter")

const (
	ContentBlockCategoryProhibitedContent = "prohibited_content"
	ContentBlockCategorySafetyFilter      = "safety_filter"
	ContentBlockCategoryContentPolicy     = "content_policy_violation"
	ContentBlockCategoryModeration        = "moderation"
	ContentBlockCategoryRefusal           = "refusal"
)

const maxContentBlockRawDepth = 2

// ContentBlockedError represents a deterministic upstream safety/content-filter block.
// It is distinct from transient API errors and must not be retried or routed through error_policy.
type ContentBlockedError struct {
	Provider   string
	StatusCode int
	Category   string
	Detail     string
	LatencyMs  int64
}

func (e *ContentBlockedError) Error() string {
	cat := e.Category
	if cat == "" {
		cat = ContentBlockCategorySafetyFilter
	}
	if e.Detail != "" {
		return fmt.Sprintf("provider %s blocked input (%s, HTTP %d): %s", e.Provider, cat, e.StatusCode, e.Detail)
	}
	return fmt.Sprintf("provider %s blocked input (%s, HTTP %d)", e.Provider, cat, e.StatusCode)
}

func (e *ContentBlockedError) Unwrap() error {
	return ErrContentBlocked
}

// IsContentBlocked reports whether err or any error in its chain is a ContentBlockedError / ErrContentBlocked.
func IsContentBlocked(err error) bool {
	return errors.Is(err, ErrContentBlocked)
}

// AsContentBlocked extracts a *ContentBlockedError from err if present.
func AsContentBlocked(err error) (*ContentBlockedError, bool) {
	var cb *ContentBlockedError
	if errors.As(err, &cb) && cb != nil {
		return cb, true
	}
	return nil, false
}

// classifyContentBlockedHTTPError inspects a non-2xx HTTP error response and returns a
// *ContentBlockedError only on high-confidence safety/policy/moderation signals.
func classifyContentBlockedHTTPError(providerName string, statusCode int, body []byte, latencyMs int64) *ContentBlockedError {
	if isExcludedContentBlockStatus(statusCode) {
		return nil
	}
	allowMessageMatch := isDirectContentBlockStatus(statusCode)
	return classifyContentBlockedJSON(providerName, statusCode, body, latencyMs, allowMessageMatch, 0)
}

// classifyContentBlockedBody inspects a 2xx (or arbitrary) JSON response body for in-band
// block reasons such as Gemini promptFeedback.blockReason or embedded relay error envelopes.
func classifyContentBlockedBody(providerName string, statusCode int, body []byte, latencyMs int64) *ContentBlockedError {
	if isExcludedContentBlockStatus(statusCode) {
		return nil
	}
	allowMessageMatch := statusCode == http.StatusOK || isDirectContentBlockStatus(statusCode)
	return classifyContentBlockedJSON(providerName, statusCode, body, latencyMs, allowMessageMatch, 0)
}

func isExcludedContentBlockStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusUnauthorized, // 401
		http.StatusPaymentRequired,       // 402
		http.StatusNotFound,              // 404
		http.StatusRequestTimeout,        // 408
		http.StatusRequestEntityTooLarge, // 413
		http.StatusUnsupportedMediaType,  // 415
		http.StatusTooManyRequests,       // 429
		http.StatusGatewayTimeout,        // 504
		529:                              // overloaded
		return true
	default:
		return false
	}
}

func isDirectContentBlockStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusBadRequest, // 400
		http.StatusForbidden,                   // 403
		http.StatusUnprocessableEntity,         // 422
		http.StatusUnavailableForLegalReasons:  // 451
		return true
	default:
		return false
	}
}

type contentBlockEnvelope struct {
	Error          *contentBlockErrorObj `json:"error"`
	Message        string                `json:"message"`
	Code           json.RawMessage       `json:"code"`
	Status         string                `json:"status"`
	BlockReason    string                `json:"blockReason"`
	BlockReasonSnk string                `json:"block_reason"`
	PromptFeedback *struct {
		BlockReason    string `json:"blockReason"`
		BlockReasonSnk string `json:"block_reason"`
	} `json:"promptFeedback"`
	PromptFeedbackSnk *struct {
		BlockReason    string `json:"blockReason"`
		BlockReasonSnk string `json:"block_reason"`
	} `json:"prompt_feedback"`
}

type contentBlockErrorObj struct {
	Message    string                `json:"message"`
	Code       json.RawMessage       `json:"code"`
	Type       string                `json:"type"`
	Status     string                `json:"status"`
	InnerError *contentBlockInnerErr `json:"innererror"`
	Details    json.RawMessage       `json:"details"`
	Metadata   *contentBlockMetadata `json:"metadata"`
}

type contentBlockInnerErr struct {
	Code                string          `json:"code"`
	ContentFilterResult json.RawMessage `json:"content_filter_result"`
}

type contentBlockMetadata struct {
	Reasons      []string        `json:"reasons"`
	FlaggedInput json.RawMessage `json:"flagged_input"`
	Raw          json.RawMessage `json:"raw"`
}

func classifyContentBlockedJSON(providerName string, statusCode int, body []byte, latencyMs int64, allowMessageMatch bool, depth int) *ContentBlockedError {
	if depth > maxContentBlockRawDepth {
		return nil
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil
	}

	var env contentBlockEnvelope
	if err := json.Unmarshal(body, &env); err == nil {
		// 1. Top-level / promptFeedback blockReason (Gemini / Vertex / compatible relays).
		for _, br := range []string{
			env.BlockReason,
			env.BlockReasonSnk,
		} {
			if cat, ok := matchBlockReason(br); ok {
				return &ContentBlockedError{
					Provider:   providerName,
					StatusCode: statusCode,
					Category:   cat,
					Detail:     fmt.Sprintf("block_reason=%s", strings.TrimSpace(br)),
					LatencyMs:  latencyMs,
				}
			}
		}
		if env.PromptFeedback != nil {
			for _, br := range []string{env.PromptFeedback.BlockReason, env.PromptFeedback.BlockReasonSnk} {
				if cat, ok := matchBlockReason(br); ok {
					return &ContentBlockedError{
						Provider:   providerName,
						StatusCode: statusCode,
						Category:   cat,
						Detail:     fmt.Sprintf("block_reason=%s", strings.TrimSpace(br)),
						LatencyMs:  latencyMs,
					}
				}
			}
		}
		if env.PromptFeedbackSnk != nil {
			for _, br := range []string{env.PromptFeedbackSnk.BlockReason, env.PromptFeedbackSnk.BlockReasonSnk} {
				if cat, ok := matchBlockReason(br); ok {
					return &ContentBlockedError{
						Provider:   providerName,
						StatusCode: statusCode,
						Category:   cat,
						Detail:     fmt.Sprintf("block_reason=%s", strings.TrimSpace(br)),
						LatencyMs:  latencyMs,
					}
				}
			}
		}

		// 2. Structured error object inspection.
		if env.Error != nil {
			if cb := classifyContentBlockedErrorObj(providerName, statusCode, env.Error, latencyMs, allowMessageMatch, depth); cb != nil {
				return cb
			}
		}

		// 3. Top-level error code / message when envelope is flat.
		topCode := strings.ToLower(strings.TrimSpace(rawScalarToString(env.Code)))
		if cat, ok := matchExactSafetyCode(topCode, env.Message); ok && allowMessageMatch {
			return &ContentBlockedError{
				Provider:   providerName,
				StatusCode: statusCode,
				Category:   cat,
				Detail:     formatCodeDetail(topCode, env.Message),
				LatencyMs:  latencyMs,
			}
		}
		if allowMessageMatch {
			if cat, ok := matchSafetyMessagePhrase(env.Message); ok {
				return &ContentBlockedError{
					Provider:   providerName,
					StatusCode: statusCode,
					Category:   cat,
					Detail:     truncateString(strings.TrimSpace(env.Message), 300),
					LatencyMs:  latencyMs,
				}
			}
		}
		return nil
	}

	// Non-JSON plain text error body: only match high-confidence phrases on direct statuses or inside metadata.raw.
	if allowMessageMatch {
		if cat, ok := matchSafetyMessagePhrase(trimmed); ok {
			return &ContentBlockedError{
				Provider:   providerName,
				StatusCode: statusCode,
				Category:   cat,
				Detail:     truncateString(trimmed, 300),
				LatencyMs:  latencyMs,
			}
		}
	}
	return nil
}

func classifyContentBlockedErrorObj(providerName string, statusCode int, errObj *contentBlockErrorObj, latencyMs int64, allowMessageMatch bool, depth int) *ContentBlockedError {
	if errObj == nil {
		return nil
	}

	// OpenRouter metadata signals (allowed even when wrapped in HTTP 500/502).
	if errObj.Metadata != nil {
		// Unwrap error.metadata.raw first to capture more specific upstream codes (e.g. PROHIBITED_CONTENT).
		if len(errObj.Metadata.Raw) > 0 {
			if rawCB := classifyMetadataRaw(providerName, statusCode, errObj.Metadata.Raw, latencyMs, depth+1); rawCB != nil {
				return rawCB
			}
		}

		// OpenRouter moderation reasons (never echo raw flagged_input user text).
		reasons := cleanNonEmptyStrings(errObj.Metadata.Reasons)
		if len(reasons) > 0 {
			cat := ContentBlockCategoryModeration
			joinedLower := strings.ToLower(strings.Join(reasons, " "))
			if strings.Contains(joinedLower, "csam") ||
				strings.Contains(joinedLower, "csae") ||
				strings.Contains(joinedLower, "child") ||
				strings.Contains(joinedLower, "prohibited") {
				cat = ContentBlockCategoryProhibitedContent
			}
			return &ContentBlockedError{
				Provider:   providerName,
				StatusCode: statusCode,
				Category:   cat,
				Detail:     fmt.Sprintf("moderation reasons=%s", truncateString(strings.Join(reasons, ","), 300)),
				LatencyMs:  latencyMs,
			}
		}

		if hasNonEmptyJSONValue(errObj.Metadata.FlaggedInput) {
			return &ContentBlockedError{
				Provider:   providerName,
				StatusCode: statusCode,
				Category:   ContentBlockCategoryModeration,
				Detail:     "input flagged by moderation",
				LatencyMs:  latencyMs,
			}
		}
	}

	// Azure OpenAI / compatible relay innererror signals.
	if errObj.InnerError != nil {
		innerCode := strings.ToLower(strings.TrimSpace(errObj.InnerError.Code))
		if innerCode == "responsibleaipolicyviolation" {
			return &ContentBlockedError{
				Provider:   providerName,
				StatusCode: statusCode,
				Category:   ContentBlockCategoryContentPolicy,
				Detail:     formatCodeDetail(errObj.InnerError.Code, errObj.Message),
				LatencyMs:  latencyMs,
			}
		}
		if hasNonEmptyJSONValue(errObj.InnerError.ContentFilterResult) {
			return &ContentBlockedError{
				Provider:   providerName,
				StatusCode: statusCode,
				Category:   ContentBlockCategoryContentPolicy,
				Detail:     "content_filter_result triggered",
				LatencyMs:  latencyMs,
			}
		}
	}

	// Google RPC error.details signals.
	if len(errObj.Details) > 0 {
		detailsUpper := strings.ToUpper(string(errObj.Details))
		switch {
		case strings.Contains(detailsUpper, "BLOCKED_REASON_PROHIBITED_CONTENT"),
			strings.Contains(detailsUpper, "PROHIBITED_CONTENT"):
			return &ContentBlockedError{
				Provider:   providerName,
				StatusCode: statusCode,
				Category:   ContentBlockCategoryProhibitedContent,
				Detail:     "PROHIBITED_CONTENT in error.details",
				LatencyMs:  latencyMs,
			}
		case strings.Contains(detailsUpper, "IMAGE_SAFETY"),
			strings.Contains(detailsUpper, "HARM_CATEGORY_"):
			return &ContentBlockedError{
				Provider:   providerName,
				StatusCode: statusCode,
				Category:   ContentBlockCategorySafetyFilter,
				Detail:     "safety harm category in error.details",
				LatencyMs:  latencyMs,
			}
		}
	}

	// Exact error codes (on direct statuses or inside metadata.raw).
	if allowMessageMatch {
		code := strings.ToLower(strings.TrimSpace(rawScalarToString(errObj.Code)))
		if cat, ok := matchExactSafetyCode(code, errObj.Message); ok {
			return &ContentBlockedError{
				Provider:   providerName,
				StatusCode: statusCode,
				Category:   cat,
				Detail:     formatCodeDetail(code, errObj.Message),
				LatencyMs:  latencyMs,
			}
		}
		status := strings.ToLower(strings.TrimSpace(errObj.Status))
		if cat, ok := matchExactSafetyCode(status, errObj.Message); ok {
			return &ContentBlockedError{
				Provider:   providerName,
				StatusCode: statusCode,
				Category:   cat,
				Detail:     formatCodeDetail(status, errObj.Message),
				LatencyMs:  latencyMs,
			}
		}

		// High-confidence message phrases (on direct statuses or inside metadata.raw).
		if cat, ok := matchSafetyMessagePhrase(errObj.Message); ok {
			return &ContentBlockedError{
				Provider:   providerName,
				StatusCode: statusCode,
				Category:   cat,
				Detail:     truncateString(strings.TrimSpace(errObj.Message), 300),
				LatencyMs:  latencyMs,
			}
		}
	}

	return nil
}

func classifyMetadataRaw(providerName string, statusCode int, raw json.RawMessage, latencyMs int64, depth int) *ContentBlockedError {
	if depth > maxContentBlockRawDepth {
		return nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	// OpenRouter often double-encodes error.metadata.raw as a JSON string.
	if strings.HasPrefix(trimmed, `"`) {
		var unquoted string
		if err := json.Unmarshal(raw, &unquoted); err == nil {
			return classifyContentBlockedJSON(providerName, statusCode, []byte(unquoted), latencyMs, true, depth)
		}
	}
	return classifyContentBlockedJSON(providerName, statusCode, raw, latencyMs, true, depth)
}

func matchBlockReason(raw string) (string, bool) {
	upper := strings.ToUpper(strings.TrimSpace(raw))
	if upper == "" {
		return "", false
	}
	switch upper {
	case "PROHIBITED_CONTENT", "BLOCKED_REASON_PROHIBITED_CONTENT", "CSAM", "CSAE":
		return ContentBlockCategoryProhibitedContent, true
	case "SAFETY", "BLOCKED_REASON_SAFETY", "IMAGE_SAFETY", "BLOCKLIST", "SPII":
		return ContentBlockCategorySafetyFilter, true
	default:
		return "", false
	}
}

func matchExactSafetyCode(codeLower, message string) (string, bool) {
	switch codeLower {
	case "prohibited_content", "blocked_reason_prohibited_content":
		return ContentBlockCategoryProhibitedContent, true
	case "content_policy_violation", "content_filter", "responsibleaipolicyviolation":
		return ContentBlockCategoryContentPolicy, true
	case "moderation_blocked":
		return ContentBlockCategoryModeration, true
	case "safety_violation", "input_blocked":
		return ContentBlockCategorySafetyFilter, true
	case "invalid_prompt":
		msgLower := strings.ToLower(message)
		if strings.Contains(msgLower, "usage policy") ||
			strings.Contains(msgLower, "safety") ||
			strings.Contains(msgLower, "flagged") ||
			strings.Contains(msgLower, "policy") {
			return ContentBlockCategoryContentPolicy, true
		}
		return "", false
	default:
		return "", false
	}
}

func matchSafetyMessagePhrase(msg string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(msg))
	if lower == "" {
		return "", false
	}
	switch {
	case strings.Contains(lower, "prohibited_content"),
		strings.Contains(lower, "blocked_reason_prohibited_content"),
		strings.Contains(lower, "csam"),
		strings.Contains(lower, "child sexual"):
		return ContentBlockCategoryProhibitedContent, true
	case strings.Contains(lower, "content_policy_violation"),
		strings.Contains(lower, "responsibleaipolicyviolation"),
		strings.Contains(lower, "flagged as potentially violating our usage policy"),
		strings.Contains(lower, "violates our usage policy"),
		strings.Contains(lower, "violating our usage policy"),
		strings.Contains(lower, "content management policy"):
		return ContentBlockCategoryContentPolicy, true
	case strings.Contains(lower, "rejected as a result of our safety system"),
		strings.Contains(lower, "safety filter"),
		strings.Contains(lower, "safety filters"),
		strings.Contains(lower, "blocked by safety"),
		strings.Contains(lower, "input blocked:"),
		strings.Contains(lower, "image_safety"),
		strings.Contains(lower, "harm_category_"):
		return ContentBlockCategorySafetyFilter, true
	case strings.Contains(lower, "moderation_blocked"),
		strings.Contains(lower, "flagged by moderation"),
		strings.Contains(lower, "input was flagged"),
		strings.Contains(lower, "prompt was flagged"):
		return ContentBlockCategoryModeration, true
	default:
		return "", false
	}
}

func formatCodeDetail(code, msg string) string {
	code = strings.TrimSpace(code)
	msg = truncateString(strings.TrimSpace(msg), 240)
	switch {
	case code != "" && msg != "":
		return fmt.Sprintf("%s: %s", code, msg)
	case code != "":
		return code
	default:
		return msg
	}
}

func cleanNonEmptyStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, s := range items {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func hasNonEmptyJSONValue(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	switch trimmed {
	case "", "null", `""`, "{}", "[]":
		return false
	default:
		return true
	}
}
