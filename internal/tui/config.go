package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Translation preferences shared with editor clients. A target is a language
// code, or one of the target modes Auto and Preferred.
type translationConfig struct {
	Model             string `yaml:"model"`
	PreferredLanguage string `yaml:"preferredLanguage"`
	TargetLanguage    string `yaml:"targetLanguage"`
}

func loadTranslationConfig() (translationConfig, error) {
	config := translationConfig{PreferredLanguage: "ja", TargetLanguage: "Auto"}
	home, err := os.UserHomeDir()
	if err != nil {
		return config, err
	}
	path := filepath.Join(home, ".config", "honnyaku", "config.yaml")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, err
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return config, fmt.Errorf("read %s: %w", path, err)
	}
	config.Model = strings.TrimSpace(config.Model)
	config.PreferredLanguage = strings.TrimSpace(config.PreferredLanguage)
	config.TargetLanguage = strings.TrimSpace(config.TargetLanguage)
	if config.PreferredLanguage == "" {
		config.PreferredLanguage = "ja"
	}
	if config.TargetLanguage == "" {
		config.TargetLanguage = "Auto"
	}
	return config, nil
}

// Auto uses the same source-language detection for files and sessions.
func (config translationConfig) resolveTarget(source string) string {
	if strings.EqualFold(config.TargetLanguage, "Preferred") {
		return config.PreferredLanguage
	}
	if !strings.EqualFold(config.TargetLanguage, "Auto") {
		return config.TargetLanguage
	}
	// East Asian characters typically carry more text per character than Latin
	// letters, especially when Japanese prose contains English identifiers.
	counts := map[string]int{}
	for _, r := range source {
		switch {
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			counts["ja"] += 2
		case unicode.In(r, unicode.Hangul):
			counts["ko"] += 2
		case unicode.In(r, unicode.Han):
			counts["zh"] += 2
		case unicode.In(r, unicode.Cyrillic):
			counts["ru"]++
		case unicode.In(r, unicode.Arabic):
			counts["ar"]++
		case unicode.In(r, unicode.Latin):
			counts["latin"]++
		}
	}
	// Han characters belong to Japanese when kana is present. With Japanese
	// preferred, also recognize Japanese text consisting only of kanji.
	if counts["ja"] > 0 || config.PreferredLanguage == "ja" {
		counts["ja"] += counts["zh"]
		delete(counts, "zh")
	}
	preferredScript := config.PreferredLanguage
	if strings.HasPrefix(preferredScript, "zh-") {
		preferredScript = "zh"
	}
	preferredCount := counts[preferredScript]
	if preferredCount == 0 {
		return config.PreferredLanguage
	}
	for _, count := range counts {
		if count > preferredCount {
			return config.PreferredLanguage
		}
	}
	return "en"
}
