package tui

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/seachicken/honnyaku/internal/codex"
	"github.com/seachicken/honnyaku/internal/translation"
)

func TestSessionHistoryCacheSeparatesModelsTargetsAndSessions(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	models, inference := 0, 0
	run := func(_ context.Context, input codex.Input) (string, error) {
		if input.ListModels {
			models++
			low := []codex.ReasoningEffortOption{{ReasoningEffort: "low"}}
			input.OnModels([]codex.Model{{Model: "model-a", IsDefault: true, SupportedReasoningEfforts: low}, {Model: "model-b", SupportedReasoningEfforts: low}})
			return "", nil
		}
		inference++
		var params translation.Params
		if err := json.Unmarshal([]byte(input.Text), &params); err != nil {
			t.Fatal(err)
		}
		params.Lines[0].Text = "translated " + params.TargetLanguage + " " + input.Model
		result := map[string]any{"lines": params.Lines}
		if _, auto := translation.AutoPreferred(params.TargetLanguage); auto {
			result["targetLanguage"] = "en"
		}
		data, err := json.Marshal(result)
		return string(data), err
	}
	history := newSessionHistory()
	history.setResponses([]string{"The tests passed."})
	history.layout(80, 0)
	invoke := func(model, target, id string) string {
		t.Helper()
		view := sessionTranslator{threadID: id, cliTranslator: cliTranslator{run: run, config: translationConfig{Model: model, PreferredLanguage: "ja", TargetLanguage: target}, cache: newCLICache("sessions", id, io.Discard)}}
		result, err := view.translateHistoryBlocks(context.Background(), history.visible(0, 1))
		if err != nil {
			t.Fatal(err)
		}
		return result["The tests passed."]
	}
	first := invoke("model-a", "ja", "thread-a")
	if cached := invoke("model-a", "ja", "thread-a"); cached != first || inference != 1 || models != 1 {
		t.Fatalf("cache hit: result=%q inference=%d models=%d", cached, inference, models)
	}
	if changed := invoke("model-a", "fr", "thread-a"); changed == first {
		t.Fatal("changing target reused stale translation")
	}
	if changed := invoke("model-b", "ja", "thread-a"); changed == first {
		t.Fatal("changing model reused stale translation")
	}
	invoke("model-a", "ja", "thread-b")
	if auto := invoke("model-a", "Auto", "thread-a"); auto == first || invoke("model-a", "Auto", "thread-a") != auto {
		t.Fatal("Auto and fixed targets must use separate cache entries")
	}
	if inference != 5 {
		t.Fatalf("expected separate caches, got %d inferences", inference)
	}
}

func TestWatchSessionHistoryStopsAndReadsFinalResponse(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	checks := 0
	closed := false
	var sources, targets []string
	const final = "最後の応答です。"
	view := sessionTranslator{threadID: "thread-a", cliTranslator: cliTranslator{config: translationConfig{PreferredLanguage: "ja", TargetLanguage: "Auto", Model: "model-a"}, modelSelected: true, cache: newCLICache("sessions", "thread-a", io.Discard)}}
	view.run = func(_ context.Context, input codex.Input) (string, error) {
		if input.ReadThreadID != "" {
			responses := []string{"Current response"}
			if closed {
				responses = append(responses, final)
			}
			input.OnResponses(responses)
			return "", nil
		}
		var params translation.Params
		if err := json.Unmarshal([]byte(input.Text), &params); err != nil {
			t.Fatal(err)
		}
		targets = append(targets, params.TargetLanguage)
		for i := range params.Lines {
			sources = append(sources, params.Lines[i].Text)
			params.Lines[i].Text = "translated " + params.Lines[i].Text
		}
		result := map[string]any{"lines": params.Lines}
		if _, auto := translation.AutoPreferred(params.TargetLanguage); auto {
			result["targetLanguage"] = "ja"
		}
		data, err := json.Marshal(result)
		return string(data), err
	}
	findActive := func(context.Context) (map[string]bool, error) {
		checks++
		if checks == 1 {
			return map[string]bool{"thread-a": true}, nil
		}
		closed = true
		return map[string]bool{}, nil
	}
	history := newSessionHistory()
	err := watchSessionHistory(ctx, &view, history.viewport, func(responses []string) {
		history.setResponses(responses)
		history.layout(80, 0)
		history.request(0, len(history.rows))
	}, history.applyTranslations, io.Discard, 10*time.Millisecond, findActive)
	if err != nil || checks != 2 || !slices.Equal(sources, []string{"Current response", final}) || !slices.Equal(targets, []string{"auto:ja", "ja"}) || !strings.Contains(history.translations[final], "translated") {
		t.Fatalf("checks=%d sources=%v targets=%v translations=%v err=%v", checks, sources, targets, history.translations, err)
	}
}
