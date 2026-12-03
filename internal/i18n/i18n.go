// Package i18n loads SBM's embedded message catalogs. CLI startup selects
// one language before starting any interactive or background work.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
)

//go:embed locales/*.json
var resources embed.FS

var catalogs = loadCatalogs()
var active = "en"

func loadCatalogs() map[string]map[string]string {
	files, err := resources.ReadDir("locales")
	if err != nil {
		panic(err)
	}
	result := make(map[string]map[string]string, len(files))
	for _, file := range files {
		data, err := resources.ReadFile("locales/" + file.Name())
		if err != nil {
			panic(err)
		}
		var messages map[string]string
		if err := json.Unmarshal(data, &messages); err != nil {
			panic(fmt.Errorf("%s: %w", file.Name(), err))
		}
		result[strings.TrimSuffix(file.Name(), ".json")] = messages
	}
	return result
}

// Modes includes the system preference and each available catalog.
func Modes() []string {
	names := make([]string, 0, len(catalogs))
	for name := range catalogs {
		names = append(names, name)
	}
	slices.Sort(names)
	return append([]string{"auto"}, names...)
}

func SystemLanguage() string {
	value := ""
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if value = os.Getenv(key); value != "" {
			break
		}
	}
	tag, _, _ := strings.Cut(value, ".")
	tag, _, _ = strings.Cut(tag, "@")
	tag = strings.ReplaceAll(tag, "_", "-")
	for tag != "" {
		for name, catalog := range catalogs {
			if strings.EqualFold(tag, name) || strings.EqualFold(tag, catalog["language.alias"]) {
				return name
			}
		}
		i := strings.LastIndexByte(tag, '-')
		if i < 0 {
			break
		}
		tag = tag[:i]
	}
	return "en"
}

func Set(mode string) error {
	if mode == "auto" {
		mode = SystemLanguage()
	}
	if _, ok := catalogs[mode]; !ok {
		return fmt.Errorf(T("settings.invalid"), mode, strings.Join(Modes(), ", "))
	}
	active = mode
	return nil
}

func Active() string      { return active }
func T(key string) string { return Text(active, key) }

func Text(language, key string) string {
	if msg, ok := catalogs[language][key]; ok {
		return msg
	}
	if msg, ok := catalogs["en"][key]; ok {
		return msg
	}
	panic("missing SBM message: " + key)
}

type MessageError string

func (e MessageError) Error() string { return T(string(e)) }
