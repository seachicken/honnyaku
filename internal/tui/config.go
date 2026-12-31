package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/seachicken/honnyaku/internal/translation"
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
		if err := createTranslationConfig(path, config); err != nil {
			return config, fmt.Errorf("create %s: %w", path, err)
		}
		data, err = os.ReadFile(path)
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

func createTranslationConfig(path string, config translationConfig) error {
	data, err := yaml.Marshal(config)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	// Publish the complete file without replacing an existing configuration.
	if err := os.Link(file.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

// Auto carries the preferred language until the first translation resolves it.
func (config translationConfig) resolveTarget() string {
	switch strings.ToLower(config.TargetLanguage) {
	case "auto":
		return translation.AutoTarget(config.PreferredLanguage)
	case "preferred":
		return config.PreferredLanguage
	default:
		return config.TargetLanguage
	}
}
