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
	if err != nil || config.resolveTarget() != "auto:ja" {
		t.Fatalf("defaults: %+v, %v", config, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "model: \"\"\npreferredLanguage: ja\ntargetLanguage: Auto\n"; got != want {
		t.Fatalf("generated config: %q, want %q", got, want)
	}
	existing := "model: test-model\npreferredLanguage: fr\ntargetLanguage: Preferred\n"
	if err := os.WriteFile(path, []byte(existing), 0600); err != nil {
		t.Fatal(err)
	}
	config, err = loadTranslationConfig()
	if err != nil || config.Model != "test-model" || config.resolveTarget() != "fr" {
		t.Fatalf("config: %+v, %v", config, err)
	}
	if err := createTranslationConfig(path, translationConfig{}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != existing {
		t.Fatalf("existing config changed: %q, %v", data, err)
	}
	config.TargetLanguage = "Auto"
	if got := config.resolveTarget(); got != "auto:fr" {
		t.Fatalf("auto response target: %s", got)
	}
	config.PreferredLanguage = "ja"
	if got := config.resolveTarget(); got != "auto:ja" {
		t.Fatalf("auto with preferred Japanese: %s", got)
	}
	config.TargetLanguage = "zh-Hant"
	if got := config.resolveTarget(); got != "zh-Hant" {
		t.Fatalf("explicit target: %s", got)
	}
}
