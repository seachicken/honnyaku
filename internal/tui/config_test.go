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
	if err != nil || config.resolveTarget("English text") != "ja" {
		t.Fatalf("defaults: %+v, %v", config, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# Shared translation settings\nmodel: test-model\npreferredLanguage: fr\ntargetLanguage: Preferred\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config, err = loadTranslationConfig()
	if err != nil || config.Model != "test-model" || config.resolveTarget("English text") != "fr" {
		t.Fatalf("config: %+v, %v", config, err)
	}
	config.TargetLanguage = "Auto"
	if got := config.resolveTarget("English text"); got != "fr" {
		t.Fatalf("auto response target: %s", got)
	}
	config.PreferredLanguage = "ja"
	if got := config.resolveTarget("English text"); got != "ja" {
		t.Fatalf("auto with preferred Japanese: %s", got)
	}
	config.TargetLanguage = "zh-Hant"
	if got := config.resolveTarget("English text"); got != "zh-Hant" {
		t.Fatalf("explicit target: %s", got)
	}
}

func TestAutoTargetFollowsSourceLanguage(t *testing.T) {
	config := translationConfig{PreferredLanguage: "ja", TargetLanguage: "Auto"}
	for source, want := range map[string]string{
		"日本語で書く": "en", "日本語": "en", "English text": "ja", "한국어": "ja", "": "ja",
		"日本語の文章に英単語が含まれています。API": "en",
		"日本語の説明です。Use the API.":  "ja", "English text with a brief note (日本語)": "ja",
	} {
		if got := config.resolveTarget(source); got != want {
			t.Errorf("auto target for %q = %q, want %q", source, got, want)
		}
	}
	config.PreferredLanguage = "en"
	if target := config.resolveTarget("日本語で書く"); target != "en" {
		t.Fatalf("Japanese target: %s", target)
	}
	config.TargetLanguage = "Preferred"
	if target := config.resolveTarget("日本語で書く"); target != "en" {
		t.Fatalf("preferred target: %s", target)
	}
}
