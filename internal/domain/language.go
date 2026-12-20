package domain

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// LanguageOption describes a supported language entry for UI toggles and AI prompts.
type LanguageOption struct {
	Code       string
	Label      string
	PromptDesc string
}

// CommonLanguages lists the 12 common languages exposed in the Inline Keyboard multi-select menu
// and used as the baseline choices for detected_language.
var CommonLanguages = []LanguageOption{
	{Code: "zh", Label: "中文", PromptDesc: "Chinese (Simplified or Traditional)"},
	{Code: "en", Label: "英文", PromptDesc: "English"},
	{Code: "ja", Label: "日语", PromptDesc: "Japanese"},
	{Code: "ko", Label: "韩语", PromptDesc: "Korean"},
	{Code: "ru", Label: "俄语", PromptDesc: "Russian / Cyrillic"},
	{Code: "es", Label: "西语", PromptDesc: "Spanish"},
	{Code: "fr", Label: "法语", PromptDesc: "French"},
	{Code: "de", Label: "德语", PromptDesc: "German"},
	{Code: "pt", Label: "葡语", PromptDesc: "Portuguese"},
	{Code: "ar", Label: "阿语", PromptDesc: "Arabic"},
	{Code: "vi", Label: "越语", PromptDesc: "Vietnamese"},
	{Code: "th", Label: "泰语", PromptDesc: "Thai"},
}

var extraLanguageMeta = map[string]LanguageOption{
	"uk": {Code: "uk", Label: "乌克兰语", PromptDesc: "Ukrainian"},
	"id": {Code: "id", Label: "印尼语", PromptDesc: "Indonesian"},
	"it": {Code: "it", Label: "意大利语", PromptDesc: "Italian"},
	"tr": {Code: "tr", Label: "土耳其语", PromptDesc: "Turkish"},
	"nl": {Code: "nl", Label: "荷兰语", PromptDesc: "Dutch"},
	"pl": {Code: "pl", Label: "波兰语", PromptDesc: "Polish"},
}

var languageAliases = map[string]string{
	"zh":         "zh",
	"zh-hans":    "zh",
	"zh-hant":    "zh",
	"zh-cn":      "zh",
	"zh-tw":      "zh",
	"zh-hk":      "zh",
	"zh-sg":      "zh",
	"cn":         "zh",
	"chinese":    "zh",
	"中文":         "zh",
	"汉语":         "zh",
	"en":         "en",
	"en-us":      "en",
	"en-gb":      "en",
	"en-au":      "en",
	"english":    "en",
	"英文":         "en",
	"英语":         "en",
	"ja":         "ja",
	"ja-jp":      "ja",
	"jp":         "ja",
	"japanese":   "ja",
	"日语":         "ja",
	"日文":         "ja",
	"ko":         "ko",
	"ko-kr":      "ko",
	"kr":         "ko",
	"korean":     "ko",
	"韩语":         "ko",
	"韩文":         "ko",
	"ru":         "ru",
	"ru-ru":      "ru",
	"russian":    "ru",
	"俄语":         "ru",
	"俄文":         "ru",
	"es":         "es",
	"es-es":      "es",
	"es-mx":      "es",
	"spanish":    "es",
	"西语":         "es",
	"西班牙语":       "es",
	"fr":         "fr",
	"fr-fr":      "fr",
	"french":     "fr",
	"法语":         "fr",
	"法文":         "fr",
	"de":         "de",
	"de-de":      "de",
	"german":     "de",
	"德语":         "de",
	"德文":         "de",
	"pt":         "pt",
	"pt-br":      "pt",
	"pt-pt":      "pt",
	"portuguese": "pt",
	"葡语":         "pt",
	"葡萄牙语":       "pt",
	"ar":         "ar",
	"arabic":     "ar",
	"阿语":         "ar",
	"阿拉伯语":       "ar",
	"vi":         "vi",
	"vn":         "vi",
	"vietnamese": "vi",
	"越语":         "vi",
	"越南语":        "vi",
	"th":         "th",
	"thai":       "th",
	"泰语":         "th",
	"uk":         "uk",
	"ua":         "uk",
	"ukrainian":  "uk",
	"乌克兰语":       "uk",
	"id":         "id",
	"indonesian": "id",
	"印尼语":        "id",
	"it":         "it",
	"italian":    "it",
	"意大利语":       "it",
	"tr":         "tr",
	"turkish":    "tr",
	"土耳其语":       "tr",
	"nl":         "nl",
	"dutch":      "nl",
	"荷兰语":        "nl",
	"pl":         "pl",
	"polish":     "pl",
	"波兰语":        "pl",
}

// NormalizeLanguageCode normalizes a raw language alias, Chinese name, or BCP-47 tag
// into a canonical lowercase ISO code (or "" if invalid/empty).
func NormalizeLanguageCode(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "_", "-")
	if mapped, ok := languageAliases[s]; ok {
		return mapped
	}
	if idx := strings.IndexByte(s, '-'); idx > 0 {
		base := s[:idx]
		if mapped, ok := languageAliases[base]; ok {
			return mapped
		}
		if isASCIILetters(base) && len(base) >= 2 && len(base) <= 3 {
			return base
		}
	}
	if isValidLangCode(s) {
		return s
	}
	return ""
}

func isASCIILetters(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return len(s) > 0
}

func isValidLangCode(s string) bool {
	if len(s) < 2 || len(s) > 8 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		isDash := c == '-'
		if !isLower && !isDigit && !isDash {
			return false
		}
	}
	if s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	return true
}

// NormalizeLanguages normalizes, deduplicates, and sorts a list of language codes.
// Returns nil when the resulting set is empty.
func NormalizeLanguages(langs []string) []string {
	if len(langs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(langs))
	out := make([]string, 0, len(langs))
	for _, l := range langs {
		code := NormalizeLanguageCode(l)
		if code == "" {
			continue
		}
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return out
}

// ParseLanguageInput parses user-provided language lists separated by commas, Chinese commas,
// semicolons, slashes, pipes, or whitespace.
func ParseLanguageInput(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '/' || r == '|' || unicode.IsSpace(r)
	})
	return NormalizeLanguages(parts)
}

// HasAllowedLanguage reports whether code is contained in allowed after normalization.
func HasAllowedLanguage(allowed []string, code string) bool {
	norm := NormalizeLanguageCode(code)
	if norm == "" {
		return false
	}
	for _, a := range allowed {
		if NormalizeLanguageCode(a) == norm {
			return true
		}
	}
	return false
}

// ToggleAllowedLanguage adds code to current if absent or removes it if present.
func ToggleAllowedLanguage(current []string, code string) ([]string, bool) {
	norm := NormalizeLanguageCode(code)
	if norm == "" {
		return NormalizeLanguages(current), false
	}
	if HasAllowedLanguage(current, norm) {
		return RemoveAllowedLanguages(current, []string{norm}), false
	}
	return AddAllowedLanguages(current, []string{norm}), true
}

// AddAllowedLanguages returns the normalized union of current and toAdd.
func AddAllowedLanguages(current, toAdd []string) []string {
	combined := make([]string, 0, len(current)+len(toAdd))
	combined = append(combined, current...)
	combined = append(combined, toAdd...)
	return NormalizeLanguages(combined)
}

// RemoveAllowedLanguages returns the normalized difference current \ toRemove.
func RemoveAllowedLanguages(current, toRemove []string) []string {
	if len(current) == 0 {
		return nil
	}
	drop := make(map[string]struct{}, len(toRemove))
	for _, r := range toRemove {
		if c := NormalizeLanguageCode(r); c != "" {
			drop[c] = struct{}{}
		}
	}
	out := make([]string, 0, len(current))
	for _, c := range current {
		norm := NormalizeLanguageCode(c)
		if norm == "" {
			continue
		}
		if _, rm := drop[norm]; rm {
			continue
		}
		out = append(out, norm)
	}
	return NormalizeLanguages(out)
}

func lookupLanguageOption(code string) (LanguageOption, bool) {
	norm := NormalizeLanguageCode(code)
	for _, opt := range CommonLanguages {
		if opt.Code == norm {
			return opt, true
		}
	}
	if opt, ok := extraLanguageMeta[norm]; ok {
		return opt, true
	}
	return LanguageOption{}, false
}

// LanguageLabel returns a concise human-readable label such as "中文(zh)".
func LanguageLabel(code string) string {
	norm := NormalizeLanguageCode(code)
	if opt, ok := lookupLanguageOption(norm); ok {
		return fmt.Sprintf("%s(%s)", opt.Label, opt.Code)
	}
	if norm != "" {
		return norm
	}
	return code
}

// LanguagePromptDesc returns an English description suitable for Gemini Decision 2 choice criteria.
func LanguagePromptDesc(code string) string {
	norm := NormalizeLanguageCode(code)
	if opt, ok := lookupLanguageOption(norm); ok {
		return opt.PromptDesc
	}
	if norm == "" {
		norm = code
	}
	return fmt.Sprintf("Language code %q", norm)
}
