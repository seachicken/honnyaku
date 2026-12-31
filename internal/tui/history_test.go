package tui

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rivo/uniseg"

	"github.com/seachicken/honnyaku/internal/codex"
	"github.com/seachicken/honnyaku/internal/translation"
)

func TestHistoryRequestsOnlyBlocksIntersectingViewport(t *testing.T) {
	h := newSessionHistory()
	h.setResponses([]string{"Old paragraph.\n\nMiddle paragraph.", "Latest paragraph."})
	text, _, changed := h.layout(80, 0)
	if !changed || text != "Old paragraph.\n\nMiddle paragraph.\n\nLatest paragraph." {
		t.Fatalf("history: %q", text)
	}
	latest := h.visible(4, 1)
	if len(latest) != 1 || latest[0].unit.Text != "Latest paragraph." {
		t.Fatalf("latest viewport: %+v", latest)
	}
	old := h.visible(0, 1)
	if len(old) != 1 || old[0].unit.Text != "Old paragraph." {
		t.Fatalf("old viewport: %+v", old)
	}
	h.applyTranslations(map[string]string{"Latest paragraph.": "最新の段落。"})
	text, _, _ = h.layout(80, 0)
	if !strings.Contains(text, "最新の段落。") || !strings.Contains(text, "Old paragraph.") || len(h.visible(4, 1)) != 0 {
		t.Fatalf("partially translated history: %q", text)
	}
}

func TestHistoryPreservesLogicalScrollAnchorAcrossTranslationAndAppend(t *testing.T) {
	h := newSessionHistory()
	h.setResponses([]string{"Short paragraph.\n\nKeep this place.\n\nLater response."})
	h.layout(12, 0)
	top := slices.IndexFunc(h.rows, func(row historyRow) bool { return row.line == 2 })
	if top < 0 {
		t.Fatal("missing anchor")
	}
	h.applyTranslations(map[string]string{"Short paragraph.": "前の段落の長い日本語訳を追加しました。"})
	h.setResponses([]string{"Short paragraph.\n\nKeep this place.\n\nLater response.", "New response."})
	_, newTop, _ := h.layout(12, top)
	if h.rows[newTop].line != 2 {
		t.Fatalf("scroll anchor moved to line %d", h.rows[newTop].line)
	}
}

func TestHistoryWrapFitsTerminalWidth(t *testing.T) {
	for _, source := range []string{"Build completed successfully.", "日本語の文章です。English text.", "a bbbb界", "[link](url)\twith code"} {
		rows := wrapHistoryLine(source, 5)
		if strings.Join(rows, "") != strings.ReplaceAll(source, "\t", "    ") {
			t.Fatalf("wrap lost content: %q => %v", source, rows)
		}
		for _, row := range rows {
			if width := uniseg.StringWidth(row); width > 5 {
				t.Fatalf("row %q has width %d", row, width)
			}
		}
	}
}

func TestHistoryTranslationUsesVisibleBlocksAndExistingResponseCache(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cache := newCLICache("sessions", "thread-a", io.Discard)
	response := "Earlier paragraph.\n\nCached paragraph."
	cache.remember(cliCacheKey(response, "ja", "model-a", sessionTranslationInstructions), "前の段落。\n\n保存済みの段落。")
	h := newSessionHistory()
	h.setResponses([]string{response, "Latest paragraph.\n\nAnother unseen paragraph."})
	h.layout(80, 0)
	var sources []string
	view := sessionTranslator{threadID: "thread-a", cliTranslator: cliTranslator{config: translationConfig{PreferredLanguage: "ja", TargetLanguage: "Preferred", Model: "model-a"}, modelSelected: true, cache: cache}}
	view.run = func(_ context.Context, input codex.Input) (string, error) {
		var params translation.Params
		if err := json.Unmarshal([]byte(input.Text), &params); err != nil {
			t.Fatal(err)
		}
		for i := range params.Lines {
			sources = append(sources, params.Lines[i].Text)
			params.Lines[i].Text = "最新の段落。"
		}
		result, err := json.Marshal(map[string]any{"lines": params.Lines})
		return string(result), err
	}
	results, err := view.translateHistoryBlocks(context.Background(), h.visible(2, 3))
	if err != nil || results["Cached paragraph."] != "保存済みの段落。" || results["Latest paragraph."] != "最新の段落。" || !slices.Equal(sources, []string{"Latest paragraph."}) {
		t.Fatalf("results=%v, sources=%v, err=%v", results, sources, err)
	}
	// Reopen the cache to make sure a visible paragraph is persistent.
	view.cache = newCLICache("sessions", "thread-a", io.Discard)
	if _, err := view.translateHistoryBlocks(context.Background(), h.visible(4, 1)); err != nil || len(sources) != 1 {
		t.Fatalf("visible paragraph was translated again: %v, %v", sources, err)
	}
}

func TestConcurrentSessionTranslationsReuseSharedCache(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	history := newSessionHistory()
	history.setResponses([]string{"Shared response."})
	history.layout(80, 0)
	blocks := history.visible(0, 1)
	started := make(chan struct{})
	release := make(chan struct{})
	duplicate := make(chan struct{}, 1)
	translate := func(input codex.Input) (string, error) {
		var params translation.Params
		if err := json.Unmarshal([]byte(input.Text), &params); err != nil {
			return "", err
		}
		params.Lines[0].Text = "translated " + params.TargetLanguage
		data, err := json.Marshal(map[string]any{"lines": params.Lines})
		return string(data), err
	}
	newTranslator := func(target string, run codex.Agent) *sessionTranslator {
		return &sessionTranslator{threadID: "shared", cliTranslator: cliTranslator{
			config: translationConfig{PreferredLanguage: "ja", TargetLanguage: target, Model: "model-a"}, modelSelected: true,
			run: run, cache: newCLICache("sessions", "shared", io.Discard),
		}}
	}
	first := newTranslator("ja", func(ctx context.Context, input codex.Input) (string, error) {
		close(started)
		select {
		case <-release:
			return translate(input)
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	second := newTranslator("ja", func(_ context.Context, input codex.Input) (string, error) {
		duplicate <- struct{}{}
		return translate(input)
	})
	type result struct {
		text string
		err  error
	}
	firstDone, secondDone := make(chan result, 1), make(chan result, 1)
	go func() {
		translations, err := first.translateHistoryBlocks(ctx, blocks)
		firstDone <- result{translations["Shared response."], err}
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("first translation did not start")
	}
	go func() {
		translations, err := second.translateHistoryBlocks(ctx, blocks)
		secondDone <- result{translations["Shared response."], err}
	}()
	// A different target can make progress while the Japanese request is pending.
	other := newTranslator("en", func(_ context.Context, input codex.Input) (string, error) { return translate(input) })
	translated, err := other.translateHistoryBlocks(ctx, blocks)
	if err != nil || translated["Shared response."] != "translated en" {
		t.Fatalf("independent target translation=%v err=%v", translated, err)
	}
	select {
	case <-duplicate:
		t.Fatal("concurrent watcher issued a duplicate translation")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	for _, done := range []chan result{firstDone, secondDone} {
		select {
		case got := <-done:
			if got.err != nil || got.text != "translated ja" {
				t.Fatalf("shared translation: %+v", got)
			}
		case <-ctx.Done():
			t.Fatal("translation did not finish")
		}
	}
	select {
	case <-duplicate:
		t.Fatal("second watcher missed the shared cache")
	default:
	}
}
