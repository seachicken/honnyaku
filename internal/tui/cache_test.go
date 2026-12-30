package tui

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSessionCacheEvictsOlderEntries(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cache := newCLICache("sessions", "thread-a", io.Discard)
	old := cliCacheKey("old source", "ja", "model-a", sessionTranslationInstructions)
	newKey := cliCacheKey("new source", "ja", "model-a", sessionTranslationInstructions)
	text := strings.Repeat("a", maxCLICacheBytes/2+1)
	cache.remember(old, text)
	yesterday := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(filepath.Join(cache.directory, old+".txt"), yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	cache.remember(newKey, text)
	reopened := newCLICache("sessions", "thread-a", io.Discard)
	if _, ok := reopened.lookup(old); ok {
		t.Fatal("older cache entry was not evicted")
	}
	if cached, ok := reopened.lookup(newKey); !ok || cached != text {
		t.Fatal("newer cache entry was not retained")
	}
}

func TestSessionCacheSurvivesUnwritableDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(root, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", root)
	var stderr bytes.Buffer
	cache := newCLICache("sessions", "thread-a", &stderr)
	key := cliCacheKey("source", "ja", "model-a", sessionTranslationInstructions)
	cache.remember(key, "翻訳")
	if value, ok := cache.lookup(key); !ok || value != "翻訳" {
		t.Fatal("memory cache did not survive unavailable disk")
	}
	if !strings.Contains(stderr.String(), "Honnyaku cache:") {
		t.Fatal("cache error was not reported")
	}
}
