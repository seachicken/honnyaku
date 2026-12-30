package tui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTranslationConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(home, ".config", "honnyaku", "config.yaml")
	config, err := loadTranslationConfig()
	if err != nil || config.resolveTarget() != "ja" {
		t.Fatalf("defaults: %+v, %v", config, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# Shared translation settings\nmodel: test-model\npreferredLanguage: fr\ntargetLanguage: Preferred\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config, err = loadTranslationConfig()
	if err != nil || config.Model != "test-model" || config.resolveTarget() != "fr" {
		t.Fatalf("config: %+v, %v", config, err)
	}
	config.TargetLanguage = "Auto"
	if got := config.resolveTarget(); got != "fr" {
		t.Fatalf("auto response target: %s", got)
	}
	config.PreferredLanguage = "ja"
	if got := config.resolveTarget(); got != "ja" {
		t.Fatalf("auto with preferred Japanese: %s", got)
	}
	config.TargetLanguage = "zh-Hant"
	if got := config.resolveTarget(); got != "zh-Hant" {
		t.Fatalf("explicit target: %s", got)
	}
}

func TestFileAutoTargetMatchesEditorWritingMode(t *testing.T) {
	config := translationConfig{PreferredLanguage: "ja", TargetLanguage: "Auto"}
	if target := config.resolveFileTarget("日本語で書く"); target != "en" {
		t.Fatalf("Japanese writing target: %s", target)
	}
	if target := config.resolveFileTarget("한국어"); target != "ko" {
		t.Fatalf("Korean target: %s", target)
	}
	config.PreferredLanguage = "en"
	if target := config.resolveFileTarget("日本語で書く"); target != "ja" {
		t.Fatalf("Japanese target: %s", target)
	}
	config.TargetLanguage = "Preferred"
	if target := config.resolveFileTarget("日本語で書く"); target != "en" {
		t.Fatalf("preferred target: %s", target)
	}
}
