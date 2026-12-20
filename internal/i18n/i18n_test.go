package i18n

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestDetectLocale(t *testing.T) {
	cases := map[string]Locale{
		"zh":         LocaleZhHans,
		"zh-hans":    LocaleZhHans,
		"zh-CN":      LocaleZhHans,
		"zh_sg":      LocaleZhHans,
		"zh-hant":    LocaleZhHant,
		"zh-TW":      LocaleZhHant,
		"zh_hk":      LocaleZhHant,
		"zh-MO":      LocaleZhHant,
		"zh-Hant-TW": LocaleZhHant,
		"yue":        LocaleZhHant,
		"en":         LocaleEN,
		"en-US":      LocaleEN,
		"ja":         LocaleEN,
		"ru":         LocaleEN,
		"":           LocaleEN,
	}
	for in, want := range cases {
		if got := DetectLocale(in); got != want {
			t.Errorf("DetectLocale(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseBotLanguageSetting(t *testing.T) {
	valid := map[string]string{
		"auto":    BotLangAuto,
		"自动":      BotLangAuto,
		"自動":      BotLangAuto,
		"zh-hans": string(LocaleZhHans),
		"zh-cn":   string(LocaleZhHans),
		"简中":      string(LocaleZhHans),
		"简体中文":    string(LocaleZhHans),
		"zh-hant": string(LocaleZhHant),
		"zh-tw":   string(LocaleZhHant),
		"繁中":      string(LocaleZhHant),
		"繁體中文":    string(LocaleZhHant),
		"en":      string(LocaleEN),
		"en-US":   string(LocaleEN),
		"english": string(LocaleEN),
		"英文":      string(LocaleEN),
	}
	for in, want := range valid {
		got, ok := ParseBotLanguageSetting(in)
		if !ok || got != want {
			t.Errorf("ParseBotLanguageSetting(%q) = (%q, %v), want (%q, true)", in, got, ok, want)
		}
	}
	if _, ok := ParseBotLanguageSetting("klingon"); ok {
		t.Fatal("expected invalid setting to be rejected")
	}
}

func TestResolveLocale(t *testing.T) {
	if got := ResolveLocale("", "zh-TW"); got != LocaleZhHant {
		t.Fatalf("expected zh-hant from telegram code, got %q", got)
	}
	if got := ResolveLocale("auto", "zh-CN"); got != LocaleZhHans {
		t.Fatalf("expected zh-hans from auto, got %q", got)
	}
	if got := ResolveLocale("en", "zh-CN"); got != LocaleEN {
		t.Fatalf("expected explicit en override, got %q", got)
	}
	if got := ResolveLocale("zh-hant", "en-US"); got != LocaleZhHant {
		t.Fatalf("expected explicit zh-hant override, got %q", got)
	}
}

func TestCatalogs_CompleteAndFormatParity(t *testing.T) {
	verbRe := regexp.MustCompile(`%%|%[0-9.]*[sdvf]`)
	extractVerbs := func(s string) []string {
		matches := verbRe.FindAllString(s, -1)
		out := make([]string, 0, len(matches))
		for _, m := range matches {
			if m == "%%" {
				continue
			}
			out = append(out, m)
		}
		return out
	}

	base := catalogs[LocaleEN]
	for _, loc := range []Locale{LocaleZhHans, LocaleZhHant} {
		cat := catalogs[loc]
		for k, enVal := range base {
			val, ok := cat[k]
			if !ok || val == "" {
				t.Errorf("locale %s missing or empty key %q", loc, k)
				continue
			}
			wantVerbs := extractVerbs(enVal)
			gotVerbs := extractVerbs(val)
			if !reflect.DeepEqual(wantVerbs, gotVerbs) {
				t.Errorf("locale %s key %q format verbs %v != en %v", loc, k, gotVerbs, wantVerbs)
			}
		}
		for k := range cat {
			if _, ok := base[k]; !ok {
				t.Errorf("locale %s has extra key %q not present in en", loc, k)
			}
		}
	}
}

func TestChineseCatalogs_PlainLanguageAndNoParentheticalEnglish(t *testing.T) {
	banned := []string{
		"灰区", "灰區", "故障", "阈值", "閾值", "维度", "維度", "conf ",
		"(kick)", "(ban)", "(mute)", "(pending)", "(reject)", "(approve)",
		"(fail_open)", "(fail_closed)", "(borderline)", "(off)", "(join_request)", "(post_join)",
		"(Invite Users)", "(Restrict Members)", "(Delete Messages)",
	}
	parenASCII := regexp.MustCompile(`[（(][A-Za-z_ /]+[）)]`)

	for _, loc := range []Locale{LocaleZhHans, LocaleZhHant} {
		for k, v := range catalogs[loc] {
			for _, term := range banned {
				if strings.Contains(v, term) {
					t.Errorf("locale %s key %q contains banned term %q: %s", loc, k, term, v)
				}
			}
			if m := parenASCII.FindString(v); m != "" {
				t.Errorf("locale %s key %q contains parenthetical English %q: %s", loc, k, m, v)
			}
		}
	}

	if got := LanguageLabel(LocaleZhHans, "zh"); got != "中文" {
		t.Errorf("LanguageLabel(zh-hans, zh) = %q, want %q", got, "中文")
	}
	if got := LanguageLabel(LocaleZhHant, "en"); got != "英文" {
		t.Errorf("LanguageLabel(zh-hant, en) = %q, want %q", got, "英文")
	}
	if got := LanguageDisplayName(LocaleZhHans, "other"); got != "其他语言" {
		t.Errorf("LanguageDisplayName(zh-hans, other) = %q, want %q", got, "其他语言")
	}
	if got := LanguageDisplayName(LocaleZhHant, "unknown"); got != "未知" {
		t.Errorf("LanguageDisplayName(zh-hant, unknown) = %q, want %q", got, "未知")
	}
}
