package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/seachicken/honnyaku/internal/codex"
	"github.com/seachicken/honnyaku/internal/translation"
)

func TestTUISwitchesFileAndSessionAndStopsWatchers(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cwd := t.TempDir()
	path := filepath.Join(cwd, "doc.txt")
	if err := os.WriteFile(path, []byte("File text."), 0600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	opened, closed := 0, 0
	fileClosed := false
	var sessionStartedBeforeFileClosed bool
	var translationRequests int
	newAgent := func() (codex.Agent, func()) {
		mu.Lock()
		opened++
		mu.Unlock()
		isFile := false
		return func(_ context.Context, input codex.Input) (string, error) {
				switch {
				case input.ListThreads:
					input.OnThreads([]codex.Session{{ID: "thread-a", Name: "Test session", Cwd: cwd}})
				case input.ReadThreadID != "":
					mu.Lock()
					if !fileClosed {
						sessionStartedBeforeFileClosed = true
					}
					mu.Unlock()
					input.OnResponses([]string{"Session response."})
				case input.ListModels:
					input.OnModels([]codex.Model{{Model: "model-a", IsDefault: true, SupportedReasoningEfforts: []codex.ReasoningEffortOption{{ReasoningEffort: "low"}}}})
				default:
					isFile = strings.HasPrefix(input.DocumentURI, "honnyaku-file:")
					var params translation.Params
					if err := json.Unmarshal([]byte(input.Text), &params); err != nil {
						return "", err
					}
					mu.Lock()
					translationRequests++
					request := translationRequests
					mu.Unlock()
					for i := range params.Lines {
						params.Lines[i].Text = fmt.Sprintf("Translated %s: %s [%d]", params.TargetLanguage, params.Lines[i].Text, request)
						if strings.Contains(params.Instructions, "Explain technical terms") {
							params.Lines[i].Text += " Explained."
						}
					}
					result, err := json.Marshal(map[string]any{"lines": params.Lines})
					return string(result), err
				}
				return "", nil
			}, func() {
				mu.Lock()
				closed++
				if isFile {
					fileClosed = true
				}
				mu.Unlock()
			}
	}
	ui := newHonnyakuTUI(context.Background(), translationConfig{Model: "model-a", PreferredLanguage: "ja", TargetLanguage: "Preferred"}, cwd, newAgent, func(context.Context) (map[string]bool, error) { return map[string]bool{"thread-a": true}, nil })
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	screen.SetSize(100, 35)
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
				t.Fatalf("TUI exited early: %v", err)
			case <-time.After(time.Second):
				t.Fatal("TUI did not process update")
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("TUI state did not reach expected condition")
	}
	command := func(text string) {
		for _, r := range text {
			screen.PostEventWait(tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
		}
		screen.PostEventWait(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	}
	command("/file doc.txt")
	waitFor(func() bool { return strings.Contains(ui.previewText, "Translated ja: File text. [1]") })
	command("/retry")
	waitFor(func() bool { return strings.Contains(ui.previewText, "Translated ja: File text. [2]") })
	command("/retry Explain technical terms")
	waitFor(func() bool {
		return strings.Contains(ui.previewText, "Translated ja: File text. [3] Explained.") && strings.Contains(ui.headerText, "Instructions active")
	})
	command("/instructions")
	waitFor(func() bool { return ui.inputFocused && string(ui.inputText) == "/instructions Explain technical terms" })
	screen.PostEventWait(tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	command("/session")
	waitFor(func() bool { return ui.picker })
	screen.PostEventWait(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	waitFor(func() bool {
		return strings.Contains(ui.previewText, "Translated ja: Session response. [4]") && !strings.Contains(ui.headerText, "Instructions active")
	})
	command("/retry")
	waitFor(func() bool { return strings.Contains(ui.previewText, "Translated ja: Session response. [5]") })
	command("/instructions Explain technical terms")
	waitFor(func() bool {
		return strings.Contains(ui.previewText, "Translated ja: Session response. [6] Explained.")
	})
	command("/instructions ")
	waitFor(func() bool {
		return strings.Contains(ui.previewText, "Translated ja: Session response. [7]") && !strings.Contains(ui.headerText, "Instructions active")
	})
	command("/target en")
	waitFor(func() bool { return strings.Contains(ui.previewText, "Translated en: Session response.") })
	screen.PostEventWait(tcell.NewEventKey(tcell.KeyRune, 'h', tcell.ModNone))
	waitFor(func() bool { return ui.source == nil && ui.picker && ui.pickerStatuses["thread-a"] == "Active" })
	screen.PostEventWait(tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
	command("/file doc.txt")
	waitFor(func() bool {
		return strings.Contains(ui.previewText, "Translated en: File text.") && strings.Contains(ui.previewText, "Explained.")
	})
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
	mu.Lock()
	defer mu.Unlock()
	if sessionStartedBeforeFileClosed || opened != closed {
		t.Fatalf("watchers overlapped or leaked: before=%v opened=%d closed=%d", sessionStartedBeforeFileClosed, opened, closed)
	}
}

func TestTUIAutomaticallyAttachesLatestSessionInCurrentDirectory(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cwd := t.TempDir()
	config := translationConfig{Model: "model-a", PreferredLanguage: "ja", TargetLanguage: "Auto"}
	listed := make(chan string, 1)
	read := make(chan string, 1)
	ui := newHonnyakuTUI(context.Background(), config, cwd, func() (codex.Agent, func()) {
		return func(_ context.Context, input codex.Input) (string, error) {
			if input.ListThreads {
				listed <- input.ThreadCWD
				input.OnThreads([]codex.Session{
					{ID: "older", Name: "Older session", UpdatedAt: 1},
					{ID: "newest", Name: "Newest session", UpdatedAt: 100},
					{ID: "closed", Name: "Closed session", UpdatedAt: 200},
				})
			} else if input.ReadThreadID != "" {
				select {
				case read <- input.ReadThreadID:
				default:
				}
				input.OnResponses(nil)
			}
			return "", nil
		}, func() {}
	}, func(context.Context) (map[string]bool, error) {
		return map[string]bool{"newest": true, "older": true}, nil
	})
	defer func() { ui.cancel(); ui.workers.Wait() }()
	ui.attachCurrentSession()
	select {
	case got := <-listed:
		if got != cwd {
			t.Fatalf("session discovery cwd=%q, want %q", got, cwd)
		}
	case <-time.After(time.Second):
		t.Fatal("startup did not list sessions")
	}
	select {
	case update := <-ui.updates:
		update()
	case <-time.After(time.Second):
		t.Fatal("startup did not select a session")
	}
	if ui.source == nil || ui.source.id != "newest" || ui.picker {
		t.Fatalf("startup source=%+v, picker=%v", ui.source, ui.picker)
	}
	select {
	case id := <-read:
		if id != "newest" {
			t.Fatalf("watching %q", id)
		}
	case <-time.After(time.Second):
		t.Fatal("startup did not start the watcher")
	}
}

func TestTUIStartupWithoutRunningSessionsRemainsIdle(t *testing.T) {
	ui := newHonnyakuTUI(context.Background(), translationConfig{}, t.TempDir(), func() (codex.Agent, func()) {
		return func(context.Context, codex.Input) (string, error) {
			t.Error("empty running-session list should not call App Server")
			return "", nil
		}, func() {}
	}, func(context.Context) (map[string]bool, error) { return map[string]bool{}, nil })
	defer func() { ui.cancel(); ui.workers.Wait() }()
	ui.attachCurrentSession()
	select {
	case update := <-ui.updates:
		update()
	case <-time.After(time.Second):
		t.Fatal("startup did not finish")
	}
	if ui.source != nil || ui.picker || !strings.Contains(ui.statusText, "No running Codex sessions") {
		t.Fatalf("unexpected idle state: %+v, %q", ui.source, ui.statusText)
	}
}

func TestTUISessionHistoryScrollsAndFollowsOnlyVisibleResponses(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cwd := t.TempDir()
	var mu sync.Mutex
	var responses, requested []string
	for i := 1; i <= 20; i++ {
		responses = append(responses, fmt.Sprintf("Response %02d.", i))
	}
	ui := newHonnyakuTUI(context.Background(), translationConfig{Model: "model-a", PreferredLanguage: "ja", TargetLanguage: "Auto"}, cwd, func() (codex.Agent, func()) {
		return func(_ context.Context, input codex.Input) (string, error) {
			switch {
			case input.ListThreads:
				input.OnThreads([]codex.Session{{ID: "thread-a", Name: "History", Cwd: cwd}})
			case input.ReadThreadID != "":
				mu.Lock()
				latest := slices.Clone(responses)
				mu.Unlock()
				input.OnResponses(latest)
			case input.ListModels:
				input.OnModels([]codex.Model{{Model: "model-a", IsDefault: true, SupportedReasoningEfforts: []codex.ReasoningEffortOption{{ReasoningEffort: "low"}}}})
			default:
				var params translation.Params
				if err := json.Unmarshal([]byte(input.Text), &params); err != nil {
					return "", err
				}
				mu.Lock()
				for i := range params.Lines {
					requested = append(requested, params.Lines[i].Text)
					params.Lines[i].Text = "Translated " + params.Lines[i].Text
				}
				mu.Unlock()
				result := map[string]any{"lines": params.Lines}
				if _, auto := translation.AutoPreferred(params.TargetLanguage); auto {
					result["targetLanguage"] = "ja"
				}
				data, err := json.Marshal(result)
				return string(data), err
			}
			return "", nil
		}, func() {}
	}, func(context.Context) (map[string]bool, error) { return map[string]bool{"thread-a": true}, nil })
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	screen.SetSize(80, 15)
	ui.screen = screen
	ui.attachCurrentSession()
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
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			matched := make(chan bool, 1)
			ui.post(ui.ctx, func() { matched <- condition() })
			select {
			case ok := <-matched:
				if ok {
					return
				}
			case err := <-done:
				t.Fatalf("TUI exited early: %v", err)
			case <-time.After(time.Second):
				t.Fatal("TUI did not process update")
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("TUI state did not reach expected condition")
	}
	key := func(r rune) { screen.PostEventWait(tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone)) }
	waitFor(func() bool {
		return ui.history != nil && strings.Contains(ui.previewText, "Translated Response 20.") && strings.Contains(ui.headerText, "Auto (JA)")
	})
	mu.Lock()
	initial := slices.Clone(requested)
	mu.Unlock()
	if slices.Contains(initial, "Response 01.") || slices.Contains(initial, "Response 10.") {
		t.Fatalf("unseen history translated on startup: %v", initial)
	}
	key('g')
	key('g')
	waitFor(func() bool {
		return !ui.follow && strings.Contains(ui.previewText, "Translated Response 01.")
	})
	mu.Lock()
	responses = append(responses, "New response.")
	mu.Unlock()
	waitFor(func() bool {
		row := ui.scrollRow
		return !ui.follow && row == 0 && strings.Contains(ui.previewText, "New response.")
	})
	mu.Lock()
	off := slices.Clone(requested)
	mu.Unlock()
	if slices.Contains(off, "New response.") {
		t.Fatalf("offscreen new response was translated: %v", off)
	}
	key('G')
	waitFor(func() bool {
		return ui.follow && strings.Contains(ui.previewText, "Translated New response.")
	})
	mu.Lock()
	after := slices.Clone(requested)
	mu.Unlock()
	if slices.Contains(after, "Response 10.") {
		t.Fatalf("middle history was translated without viewing it: %v", after)
	}
	screen.PostEventWait(tcell.NewEventKey(tcell.KeyCtrlC, 0, tcell.ModNone))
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
