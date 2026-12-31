package tui

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/seachicken/honnyaku/internal/codex"
)

func TestTUIVimPreviewAndPickerNavigation(t *testing.T) {
	ui := newHonnyakuTUI(context.Background(), translationConfig{}, t.TempDir(), nil, nil)
	defer ui.cancel()
	runeKey := func(r rune) *tcell.EventKey { return tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone) }
	key := func(k tcell.Key) *tcell.EventKey { return tcell.NewEventKey(k, 0, tcell.ModNone) }
	if ui.inputFocused || ui.picker {
		t.Fatal("TUI should initially focus the translation preview")
	}
	ui.handleKey(runeKey('j'))
	if row := ui.scrollRow; row != 1 || ui.follow {
		t.Fatalf("j: row=%d follow=%v", row, ui.follow)
	}
	ui.handleKey(runeKey('k'))
	if row := ui.scrollRow; row != 0 {
		t.Fatalf("k: row=%d", row)
	}
	ui.handleKey(key(tcell.KeyCtrlD))
	if row := ui.scrollRow; row <= 0 {
		t.Fatalf("Ctrl-D: row=%d", row)
	}
	ui.handleKey(runeKey('g'))
	ui.handleKey(runeKey('g'))
	if row := ui.scrollRow; row != 0 || ui.follow {
		t.Fatalf("gg: row=%d follow=%v", row, ui.follow)
	}
	ui.handleKey(runeKey('G'))
	if !ui.follow {
		t.Fatal("G should follow the end of the preview")
	}
	ui.handleKey(runeKey('/'))
	if !ui.inputFocused || string(ui.inputText) != "/" {
		t.Fatal("/ did not enter command mode")
	}
	ui.handleKey(runeKey('j'))
	if string(ui.inputText) != "/j" {
		t.Fatal("j should be editable text in command mode")
	}
	ui.handleKey(key(tcell.KeyEscape))
	if ui.inputFocused || ui.picker || string(ui.inputText) != "" {
		t.Fatal("Esc did not return to the translation preview")
	}
	ui.handleKey(runeKey('i'))
	if ui.inputFocused || ui.picker {
		t.Fatal("i should not enter command mode")
	}
	ui.handleKey(runeKey(':'))
	if !ui.inputFocused || string(ui.inputText) != ":" {
		t.Fatal(": did not enter command mode")
	}
	ui.handleKey(key(tcell.KeyEscape))
	ui.showPicker("Test", []tuiChoice{{label: "A"}, {label: "B"}, {label: "C"}})
	ui.handleKey(runeKey('j'))
	if ui.choiceIndex != 1 {
		t.Fatal("j did not move down in picker")
	}
	ui.handleKey(runeKey('G'))
	if ui.choiceIndex != 2 {
		t.Fatal("G did not jump to last item")
	}
	ui.handleKey(runeKey('g'))
	ui.handleKey(runeKey('g'))
	if ui.choiceIndex != 0 {
		t.Fatal("gg did not jump to first item")
	}
	ui.handleKey(runeKey('l'))
	if ui.picker || ui.inputFocused {
		t.Fatal("l did not select and close the picker")
	}
}

func TestTUITargetCodeCompletion(t *testing.T) {
	ui := newHonnyakuTUI(context.Background(), translationConfig{TargetLanguage: "Auto"}, t.TempDir(), nil, nil)
	defer ui.cancel()
	ui.command("/target")
	if ui.picker || !ui.inputFocused || string(ui.inputText) != "/target " {
		t.Fatal("target should open command completion")
	}
	ui.editCommand("/target zH-hanT")
	ui.command(string(ui.inputText))
	if ui.config.TargetLanguage != "zh-Hant" {
		t.Fatalf("target = %q", ui.config.TargetLanguage)
	}
	ui.editCommand("/target pref")
	ui.handleKey(tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone))
	if string(ui.inputText) != "/target Preferred" {
		t.Fatalf("Tab completion: %q", string(ui.inputText))
	}
	ui.handleKey(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	if ui.config.TargetLanguage != "Preferred" {
		t.Fatalf("target = %q", ui.config.TargetLanguage)
	}
	ui.editCommand("/target e")
	ui.handleKey(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	if ui.config.TargetLanguage != "en" || !strings.Contains(ui.headerText, "Target: en ·") {
		t.Fatalf("default completion: target=%q, header=%q", ui.config.TargetLanguage, ui.headerText)
	}
	ui.editCommand("/target e")
	ui.handleKey(tcell.NewEventKey(tcell.KeyDown, 0, tcell.ModNone))
	ui.handleKey(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	if ui.config.TargetLanguage != "es" || !strings.Contains(ui.headerText, "Target: es ·") {
		t.Fatalf("selected completion: target=%q, header=%q", ui.config.TargetLanguage, ui.headerText)
	}
}

func TestTUIFilePathCompletion(t *testing.T) {
	cwd := t.TempDir()
	if err := os.Mkdir(filepath.Join(cwd, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"docs/user guide.md", ".hidden", "README.md"} {
		if err := os.WriteFile(filepath.Join(cwd, path), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ui := newHonnyakuTUI(context.Background(), translationConfig{}, cwd, nil, nil)
	defer ui.cancel()
	ui.command("/file")
	if ui.picker || !ui.inputFocused || string(ui.inputText) != "/file " {
		t.Fatal("file should open path completion")
	}
	for input, want := range map[string][]string{
		"/file":                    {"/file README.md", "/file docs/"},
		"/file ":                   {"/file README.md", "/file docs/"},
		"/file ./d":                {"/file ./docs/"},
		"/file docs/u":             {"/file docs/user guide.md"},
		"/file .h":                 {"/file .hidden"},
		"/file docs/user guide.md": nil,
		"/file " + cwd + "/R":      {"/file " + cwd + "/README.md"},
	} {
		if got := ui.completions(input); !reflect.DeepEqual(got, want) {
			t.Errorf("completion(%q) = %q, want %q", input, got, want)
		}
	}
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	screen.SetSize(80, 20)
	ui.screen = screen
	ui.editCommand("/file")
	ui.draw()
	rowText := func(y int) string {
		var line strings.Builder
		for x := 0; x < 80; x++ {
			r, _, _, _ := screen.GetContent(x, y)
			line.WriteRune(r)
		}
		return strings.TrimSpace(line.String())
	}
	y := ui.promptRow(screen)
	if rowText(y+1) != "README.md" || rowText(y+2) != "docs/" {
		t.Fatalf("completion rows: %q, %q", rowText(y+1), rowText(y+2))
	}
	tab := tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone)
	backtab := tcell.NewEventKey(tcell.KeyBacktab, 0, tcell.ModNone)
	ui.handleKey(tab)
	if string(ui.inputText) != "/file README.md" {
		t.Fatalf("first completion: %q", string(ui.inputText))
	}
	ui.handleKey(tab)
	if string(ui.inputText) != "/file docs/" {
		t.Fatalf("second completion: %q", string(ui.inputText))
	}
	ui.handleKey(tab)
	if string(ui.inputText) != "/file README.md" {
		t.Fatalf("wrapped completion: %q", string(ui.inputText))
	}
	ui.handleKey(backtab)
	if string(ui.inputText) != "/file docs/" {
		t.Fatalf("reverse completion: %q", string(ui.inputText))
	}
	ui.handleKey(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	ui.draw()
	if rowText(ui.promptRow(screen)+1) != "docs/user guide.md" {
		t.Fatal("directory contents not rendered")
	}
	ui.editCommand("/file d")
	ui.handleKey(tab)
	if string(ui.inputText) != "/file docs/" {
		t.Fatalf("directory completion: %q", string(ui.inputText))
	}
	ui.handleKey(tab)
	if string(ui.inputText) != "/file docs/user guide.md" {
		t.Fatalf("file completion: %q", string(ui.inputText))
	}
}

func TestTUITargetAndModelShareCompletion(t *testing.T) {
	requests := make(chan struct{}, 2)
	low := []codex.ReasoningEffortOption{{ReasoningEffort: "low"}}
	ui := newHonnyakuTUI(context.Background(), translationConfig{PreferredLanguage: "ja", TargetLanguage: "Preferred"}, t.TempDir(), func() (codex.Agent, func()) {
		return func(_ context.Context, input codex.Input) (string, error) {
			if !input.ListModels {
				t.Error("model completion must only list the model catalog")
				return "", nil
			}
			requests <- struct{}{}
			input.OnModels([]codex.Model{
				{Model: "model-b", SupportedReasoningEfforts: low},
				{Model: "model-a", IsDefault: true, SupportedReasoningEfforts: low},
				{Model: "hidden", Hidden: true, SupportedReasoningEfforts: low},
				{Model: "high-only", SupportedReasoningEfforts: []codex.ReasoningEffortOption{{ReasoningEffort: "high"}}},
			})
			return "", nil
		}, func() {}
	}, nil)
	defer func() { ui.cancel(); ui.workers.Wait() }()
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	screen.SetSize(80, 25)
	ui.screen = screen
	ui.editCommand("/target")
	ui.draw()
	if !strings.Contains(ui.headerText, "Preferred (JA)") || ui.completionLabel("/target Preferred") != "Preferred (JA)" {
		t.Fatal("preferred target should display the configured language")
	}
	rowText := func(y int) string {
		var line strings.Builder
		for x := 0; x < 80; x++ {
			r, _, _, _ := screen.GetContent(x, y)
			line.WriteRune(r)
		}
		return strings.TrimSpace(line.String())
	}
	if rowText(ui.promptRow(screen)+2) != "Preferred (JA)" {
		t.Fatalf("preferred completion row: %q", rowText(ui.promptRow(screen)+2))
	}
	if ui.completionLabel("/target ja") != "日本語 (JA)" {
		t.Fatal("target labels should match the editor")
	}
	ui.command("/model")
	select {
	case update := <-ui.updates:
		update()
	case <-time.After(time.Second):
		t.Fatal("model catalog was not loaded")
	}
	if ui.picker || !ui.inputFocused || !reflect.DeepEqual(ui.completionMatches, []string{"/model Auto", "/model model-a", "/model model-b"}) {
		t.Fatalf("model completion: %q", ui.completionMatches)
	}
	ui.draw()
	if rowText(ui.promptRow(screen)+1) != "Auto (model-a)" || rowText(ui.promptRow(screen)+2) != "model-a" {
		t.Fatal("model candidates were not drawn in the completion area")
	}
	tab := tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone)
	ui.handleKey(tab)
	ui.handleKey(tab)
	ui.handleKey(tab)
	ui.handleKey(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
	if ui.config.Model != "model-b" {
		t.Fatalf("selected model = %q", ui.config.Model)
	}
	ui.command("/model")
	ui.workers.Wait()
	if len(requests) != 1 || !ui.modelCatalogReady {
		t.Fatal("model catalog should be reused")
	}
}
