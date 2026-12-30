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

func translationConfigPath() (string, error) {
	if path := os.Getenv("HONNYAKU_CONFIG"); path != "" {
		return path, nil
	}
	root := os.Getenv("XDG_CONFIG_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, ".config")
	}
	return filepath.Join(root, "honnyaku", "config.yaml"), nil
}

func loadTranslationConfig() (translationConfig, error) {
	config := translationConfig{PreferredLanguage: "ja", TargetLanguage: "Auto"}
	path, err := translationConfigPath()
	if err != nil {
		return config, err
	}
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

// Codex responses are read back in the preferred language, matching the
// IntelliJ plugin's Auto mode for response sources.
func (config translationConfig) resolveTarget() string {
	switch strings.ToLower(config.TargetLanguage) {
	case "auto", "preferred":
		return config.PreferredLanguage
	default:
		return config.TargetLanguage
	}
}

// File previews keep IntelliJ's writing-oriented Auto mode, while session
// responses use the preferred language for reading.
func (config translationConfig) resolveFileTarget(source string) string {
	if !strings.EqualFold(config.TargetLanguage, "Auto") {
		return config.resolveTarget()
	}
	candidates := []struct {
		language string
		count    int
	}{{language: "ja"}, {language: "ko"}, {language: "zh-Hans"}, {language: "ru"}, {language: "ar"}}
	for _, r := range source {
		switch {
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			candidates[0].count++
		case unicode.In(r, unicode.Hangul):
			candidates[1].count++
		case unicode.In(r, unicode.Han):
			candidates[2].count++
		case unicode.In(r, unicode.Cyrillic):
			candidates[3].count++
		case unicode.In(r, unicode.Arabic):
			candidates[4].count++
		}
	}
	target, maximum := "en", 0
	for _, candidate := range candidates {
		if candidate.language == config.PreferredLanguage || (candidate.language == "zh-Hans" && candidates[0].count > 0) {
			continue
		}
		if candidate.count > maximum {
			target, maximum = candidate.language, candidate.count
		}
	}
	return target
}
