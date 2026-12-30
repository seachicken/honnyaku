package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"seachicken/honnyaku/internal/codex"
	"seachicken/honnyaku/internal/translation"
)

func TestFileTranslationReusesUnchangedBlocksAcrossRuns(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "README.md")
	if err := os.WriteFile(path, []byte("First paragraph.\r\n\r\nSecond paragraph.\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var requests [][]string
	models := 0
	run := func(_ context.Context, input codex.Input) (string, error) {
		if input.ListModels {
			models++
			input.OnModels([]codex.Model{{Model: "model-a", IsDefault: true, SupportedReasoningEfforts: []codex.ReasoningEffortOption{{ReasoningEffort: "low"}}}})
			return "", nil
		}
		if !strings.HasPrefix(input.DocumentURI, "honnyaku-file:") || input.Model != "model-a" {
			t.Fatalf("unexpected input: %+v", input)
		}
		var params translation.Params
		if err := json.Unmarshal([]byte(input.Text), &params); err != nil {
			t.Fatal(err)
		}
		if params.TargetLanguage != "ja" {
			t.Fatalf("target: %s", params.TargetLanguage)
		}
		var sources []string
		for i := range params.Lines {
			sources = append(sources, params.Lines[i].Text)
			params.Lines[i].Text = "訳: " + params.Lines[i].Text
		}
		requests = append(requests, sources)
		result, err := json.Marshal(map[string]any{"lines": params.Lines})
		return string(result), err
	}
	invoke := func() string {
		t.Helper()
		file := watchedTextFile{path: path}
		if _, err := file.refresh(true); err != nil {
			t.Fatal(err)
		}
		translator := cliTranslator{run: run, config: translationConfig{Model: "model-a", PreferredLanguage: "ja", TargetLanguage: "Preferred"}, cache: newCLICache("files", path, io.Discard)}
		text, err := translator.translateFile(context.Background(), path, file.text)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	first := invoke()
	if first != "訳: First paragraph.\n\n訳: Second paragraph.\n" {
		t.Fatalf("first translation: %q", first)
	}
	if second := invoke(); second != first || len(requests) != 1 || models != 1 {
		t.Fatalf("cache not reused: %q, requests=%v, models=%d", second, requests, models)
	}
	updated := "First paragraph.\n\nChanged paragraph.\n"
	if err := os.WriteFile(path, []byte(updated), 0600); err != nil {
		t.Fatal(err)
	}
	third := invoke()
	if third != "訳: First paragraph.\n\n訳: Changed paragraph.\n" || len(requests) != 2 || len(requests[1]) != 1 || requests[1][0] != "Changed paragraph." {
		t.Fatalf("unchanged block translated again: %q, %v", third, requests)
	}
	original, err := os.ReadFile(path)
	if err != nil || string(original) != updated {
		t.Fatalf("source file changed: %q, %v", original, err)
	}
}

func TestWatchFileDiscardsStalePreviewAndStopsOnRemoval(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "document.txt")
	if err := os.WriteFile(path, []byte("Old block.\n\nStable block."), 0600); err != nil {
		t.Fatal(err)
	}
	file := watchedTextFile{path: path}
	if _, err := file.refresh(true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	var output []string
	var originals []string
	translator := cliTranslator{config: translationConfig{PreferredLanguage: "ja", TargetLanguage: "Preferred", Model: "model-a"}, modelSelected: true, cache: newCLICache("files", path, io.Discard)}
	calls := 0
	translator.run = func(_ context.Context, input codex.Input) (string, error) {
		calls++
		var params translation.Params
		if err := json.Unmarshal([]byte(input.Text), &params); err != nil {
			t.Fatal(err)
		}
		if calls == 1 {
			if err := os.WriteFile(path, []byte("New block.\n\nStable block."), 0600); err != nil {
				t.Fatal(err)
			}
		} else {
			expected := "New block."
			if calls == 3 {
				expected = "Next block."
			}
			if len(params.Lines) != 1 || params.Lines[0].Text != expected {
				t.Fatalf("expected only changed block: %+v", params.Lines)
			}
		}
		for i := range params.Lines {
			params.Lines[i].Text = "訳: " + params.Lines[i].Text
		}
		result, err := json.Marshal(map[string]any{"lines": params.Lines})
		return string(result), err
	}
	if err := watchFile(ctx, &file, &translator, &stderr, time.Millisecond, func(source string) {
		originals = append(originals, source)
	}, func(_, text string) {
		output = append(output, text)
		if len(output) == 1 {
			if err := os.WriteFile(path, []byte("Next block.\n\nStable block."), 0600); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if len(originals) != 3 || !strings.Contains(originals[1], "New block.") || !strings.Contains(originals[2], "Next block.") {
		t.Fatalf("source snapshots: %q", originals)
	}
	if len(output) != 2 || output[0] != "訳: New block.\n\n訳: Stable block." || output[1] != "訳: Next block.\n\n訳: Stable block." || calls != 3 || !strings.Contains(stderr.String(), "File removed.") {
		t.Fatalf("calls=%d output=%q stderr=%q", calls, output, stderr.String())
	}
}
