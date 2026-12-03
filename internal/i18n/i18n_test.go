package i18n

import (
	"maps"
	"regexp"
	"strconv"
	"testing"
)

func TestSystemLanguage(t *testing.T) {
	for _, tc := range []struct{ all, messages, lang, want string }{
		{"", "", "zh_CN.UTF-8", "zh-CN"},
		{"", "zh-Hans", "en_US.UTF-8", "zh-CN"},
		{"en_GB.UTF-8", "zh_CN", "", "en"},
		{"C.UTF-8", "zh_CN", "zh_CN", "en"},
		{"", "", "zh_TW.UTF-8@variant", "zh-CN"},
		{"", "", "ja_JP.UTF-8", "en"},
		{"", "", "", "en"},
	} {
		t.Setenv("LC_ALL", tc.all)
		t.Setenv("LC_MESSAGES", tc.messages)
		t.Setenv("LANG", tc.lang)
		if got := SystemLanguage(); got != tc.want {
			t.Errorf("%+v: got %s", tc, got)
		}
	}
}

// Compare argument indexes and verbs, allowing translations to reorder them.
func TestCatalogParity(t *testing.T) {
	verb := regexp.MustCompile(`%(?:\[([0-9]+)\])?([sdqvw%])`)
	args := func(msg string) map[int]string {
		next := 1
		args := make(map[int]string)
		for _, m := range verb.FindAllStringSubmatch(msg, -1) {
			if m[2] == "%" {
				continue
			}
			if m[1] != "" {
				next, _ = strconv.Atoi(m[1])
			}
			args[next] = m[2]
			next++
		}
		return args
	}
	base := catalogs["en"]
	for lang, messages := range catalogs {
		if len(messages) != len(base) {
			t.Errorf("%s has %d keys, want %d", lang, len(messages), len(base))
		}
		for key, english := range base {
			text := messages[key]
			if text == "" || !maps.Equal(args(text), args(english)) {
				t.Errorf("%s: missing or incompatible message %q: %q", lang, key, text)
			}
		}
	}
}
