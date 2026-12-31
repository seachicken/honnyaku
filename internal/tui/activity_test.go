package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/seachicken/honnyaku/internal/codex"
	"github.com/seachicken/honnyaku/internal/translation"
)

func TestShimmerMovesHighlightOverOriginalText(t *testing.T) {
	ui := newHonnyakuTUI(context.Background(), translationConfig{}, t.TempDir(), nil, nil)
	defer ui.cancel()
	ui.history = newSessionHistory()
	ui.history.setResponses([]string{"Pending text.", "Already translated."})
	ui.history.applyTranslations(map[string]string{"Already translated.": "Translation."})
	ui.follow = false
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	screen.SetSize(40, 12)
	ui.screen = screen
	ui.draw()
	x, y, _, _ := ui.previewRect(screen)
	originalRune, _, originalStyle, _ := screen.GetContent(x, y)
	_, _, translatedStyle, _ := screen.GetContent(x, y+2)
	ui.translating = true
	ui.pendingBlocks = map[string]bool{"Pending text.": true}
	ui.drawTranslationShimmer(screen)
	glyph, _, first, _ := screen.GetContent(x, y)
	_, _, unchanged, _ := screen.GetContent(x, y+2)
	if glyph != originalRune || first == originalStyle || unchanged != translatedStyle {
		t.Fatalf("shimmer changed text or unaffected translation: glyph=%q, original=%q", glyph, originalRune)
	}
	ui.activityFrame = 5
	ui.draw()
	ui.drawTranslationShimmer(screen)
	glyph, _, next, _ := screen.GetContent(x, y)
	if glyph != originalRune || next == first {
		t.Fatal("shimmer did not animate original glyph")
	}
}

func TestTUIShimmersOnlyDuringRealTranslation(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cwd := t.TempDir()
	path := filepath.Join(cwd, "sample.txt")
	if err := os.WriteFile(path, []byte("Sample text."), 0600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	ui := newHonnyakuTUI(context.Background(), translationConfig{Model: "model-a", PreferredLanguage: "ja", TargetLanguage: "Preferred"}, cwd, func() (codex.Agent, func()) {
		return func(ctx context.Context, input codex.Input) (string, error) {
			if input.ListModels {
				input.OnModels([]codex.Model{{Model: "model-a", IsDefault: true, SupportedReasoningEfforts: []codex.ReasoningEffortOption{{ReasoningEffort: "low"}}}})
				return "", nil
			}
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			var params translation.Params
			if err := json.Unmarshal([]byte(input.Text), &params); err != nil {
				return "", err
			}
			params.Lines[0].Text = "翻訳済み"
			data, err := json.Marshal(map[string]any{"lines": params.Lines})
			return string(data), err
		}, func() {}
	}, func(context.Context) (map[string]bool, error) { return map[string]bool{}, nil })
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	screen.SetSize(80, 25)
	ui.screen = screen
	done := make(chan error, 1)
	go func() { done <- ui.run() }()
	finished := false
	defer func() {
		if !finished {
			screen.PostEventWait(tcell.NewEventKey(tcell.KeyCtrlC, 0, tcell.ModNone))
			select {
			case <-done:
			case <-time.After(3 * time.Second):
			}
		}
	}()
	waitFor := func(condition func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			matched := make(chan bool, 1)
			ui.post(ui.ctx, func() { matched <- condition() })
			select {
			case ok := <-matched:
				if ok {
					return
				}
			case err := <-done:
				t.Fatalf("TUI exited: %v", err)
			case <-time.After(time.Second):
				t.Fatal("TUI update timed out")
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("TUI activity state did not update")
	}
	command := func(text string) {
		for _, r := range text {
			screen.PostEventWait(tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
		}
		screen.PostEventWait(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	}
	command("/file sample.txt")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("translation did not start")
	}
	var firstStyle tcell.Style
	waitFor(func() bool {
		if !ui.translating || !ui.pendingBlocks["Sample text."] || !strings.Contains(ui.previewText, "Sample text.") {
			return false
		}
		x, y, _, _ := ui.previewRect(screen)
		glyph, _, style, _ := screen.GetContent(x, y)
		if glyph != 'S' {
			return false
		}
		firstStyle = style
		return true
	})
	waitFor(func() bool {
		x, y, _, _ := ui.previewRect(screen)
		glyph, _, style, _ := screen.GetContent(x, y)
		return ui.translating && glyph == 'S' && style != firstStyle
	})
	close(release)
	waitFor(func() bool {
		return !ui.translating && ui.activityCancel == nil && len(ui.pendingBlocks) == 0 && strings.Contains(ui.previewText, "翻訳済み")
	})
	// Watching the same unchanged file again should use the cache, without a
	// second translation request or a busy animation.
	command("/session")
	waitFor(func() bool { return ui.source == nil && strings.Contains(ui.statusText, "No Running Codex sessions") })
	command("/file sample.txt")
	waitFor(func() bool {
		return ui.source != nil && !ui.translating && strings.Contains(ui.previewText, "翻訳済み")
	})
	select {
	case <-started:
		t.Fatal("cached file started a second model request")
	default:
	}
	command("/quit")
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
		finished = true
	case <-time.After(3 * time.Second):
		t.Fatal("TUI did not quit")
	}
}
