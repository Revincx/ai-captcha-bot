package domain

import (
	"reflect"
	"testing"
)

func TestNormalizeLanguageCode(t *testing.T) {
	cases := map[string]string{
		"zh":      "zh",
		"zh-Hans": "zh",
		"zh_CN":   "zh",
		"zh-TW":   "zh",
		"中文":      "zh",
		"chinese": "zh",
		"en-US":   "en",
		"英文":      "en",
		"ja-JP":   "ja",
		"jp":      "ja",
		"ko_KR":   "ko",
		"俄语":      "ru",
		"pt-BR":   "pt",
		"uk":      "uk",
		"nl-NL":   "nl",
		"sv-SE":   "sv",
		"":        "",
		"!!!":     "",
		"a":       "",
	}
	for in, want := range cases {
		if got := NormalizeLanguageCode(in); got != want {
			t.Errorf("NormalizeLanguageCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseLanguageInput(t *testing.T) {
	got := ParseLanguageInput("zh-CN，英文; ja / en | ko  zh-Hans")
	want := []string{"en", "ja", "ko", "zh"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseLanguageInput = %v, want %v", got, want)
	}
}

func TestToggleAddRemoveAllowedLanguages(t *testing.T) {
	var langs []string
	var added bool

	langs, added = ToggleAllowedLanguage(langs, "zh")
	if !added || !reflect.DeepEqual(langs, []string{"zh"}) {
		t.Fatalf("after toggle zh: langs=%v added=%v", langs, added)
	}
	langs, added = ToggleAllowedLanguage(langs, "en-US")
	if !added || !reflect.DeepEqual(langs, []string{"en", "zh"}) {
		t.Fatalf("after toggle en-US: langs=%v added=%v", langs, added)
	}
	langs = AddAllowedLanguages(langs, []string{"ja", "zh"})
	if !reflect.DeepEqual(langs, []string{"en", "ja", "zh"}) {
		t.Fatalf("after add ja,zh: langs=%v", langs)
	}
	langs, added = ToggleAllowedLanguage(langs, "en")
	if added || !reflect.DeepEqual(langs, []string{"ja", "zh"}) {
		t.Fatalf("after toggle en off: langs=%v added=%v", langs, added)
	}
	langs = RemoveAllowedLanguages(langs, []string{"zh"})
	if !reflect.DeepEqual(langs, []string{"ja"}) {
		t.Fatalf("after remove zh: langs=%v", langs)
	}
	langs = RemoveAllowedLanguages(langs, []string{"ja"})
	if langs != nil {
		t.Fatalf("expected nil when emptied, got %v", langs)
	}
}
