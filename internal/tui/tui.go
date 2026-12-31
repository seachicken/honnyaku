package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"

	"github.com/seachicken/honnyaku/internal/codex"
	"github.com/seachicken/honnyaku/internal/translation"
)

type tuiSource struct {
	kind, id, title string
	parentInfo      os.FileInfo
}

type tuiChoice struct {
	label, detail string
	sessionID     string
	selectChoice  func()
}

type tuiAgentFactory func() (codex.Agent, func())

type tuiWriter func(string)

func (w tuiWriter) Write(data []byte) (int, error) { w(string(data)); return len(data), nil }

// The UI owns the selected source and view state. Watchers and catalog queries
// each own their App Server and publish updates back to the UI event loop.
type honnyakuTUI struct {
	screen               tcell.Screen
	previewText          string
	headerText           string
	scrollRow            int
	previewHeight        int
	inputText            []rune
	inputCursor          int
	inputFocused         bool
	completionIndex      int
	completionMatches    []string
	completionCycling    bool
	modelCatalog         []codex.Model
	modelCatalogLoading  bool
	modelCatalogReady    bool
	modelCatalogError    string
	pickerTitle          string
	choices              []tuiChoice
	choiceIndex          int
	pickerTop            int
	pickerStatusAt       time.Time
	pickerStatuses       map[string]string
	sessionPickerChoices []tuiChoice
	pickerWatching       bool
	config               translationConfig
	instructions         map[string]string
	cwd                  string
	source               *tuiSource
	picker               bool
	follow               bool
	pendingG             bool
	history              *sessionHistory
	statusText           string
	translating          bool
	activityID           uint64
	activityCancel       context.CancelFunc
	activityFrame        int
	pendingBlocks        map[string]bool

	ctx             context.Context
	cancel          context.CancelFunc
	updates         chan func()
	workers         sync.WaitGroup
	closing         bool
	generation      uint64
	watchCancel     context.CancelFunc
	watchDone       chan struct{}
	queryGeneration uint64
	queryCancel     context.CancelFunc
	newAgent        tuiAgentFactory
	findActive      activeSessionFinder
}

func Run(ctx context.Context) (int, error) {
	// Treat terminal closure and an external termination like /quit, so all
	// watchers cancel and reap their App Server before the TUI exits.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	config, err := loadTranslationConfig()
	if err != nil {
		return 1, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return 1, err
	}
	ui := newHonnyakuTUI(ctx, config, cwd, func() (codex.Agent, func()) {
		client := codex.NewClient(io.Discard)
		return client.Run, client.Close
	}, codex.ActiveSessionIDs)
	ui.attachCurrentSession()
	if err := ui.run(); err != nil {
		return 1, err
	}
	return 0, nil
}

var tuiCommands = []string{"/session", "/file", "/target", "/model", "/retry", "/instructions", "/help", "/quit"}
var tuiTargetCodes = []string{"Auto", "Preferred", "ja", "en", "ar", "de", "es", "fr", "it", "ko", "pt", "ru", "zh-Hans", "zh-Hant"}
var tuiLanguageNames = map[string]string{
	"ar": "العربية", "de": "Deutsch", "en": "English", "es": "Español",
	"fr": "Français", "it": "Italiano", "ja": "日本語", "ko": "한국어",
	"pt": "Português", "ru": "Русский", "zh-Hans": "简体中文", "zh-Hant": "繁體中文",
}

func commandArgument(text, command string) (string, bool) {
	if text == command {
		return "", true
	}
	return strings.CutPrefix(text, command+" ")
}

func argumentCompletions(command, prefix string, values []string) []string {
	var matches []string
	for _, value := range values {
		if strings.EqualFold(value, prefix) {
			return nil
		}
		if strings.HasPrefix(strings.ToLower(value), strings.ToLower(prefix)) {
			matches = append(matches, command+" "+value)
		}
	}
	return matches
}

func (u *honnyakuTUI) completions(text string) []string {
	if path, ok := commandArgument(text, "/file"); ok {
		return u.fileCompletions(path)
	}
	if prefix, ok := commandArgument(text, "/target"); ok {
		return argumentCompletions("/target", prefix, tuiTargetCodes)
	}
	if prefix, ok := commandArgument(text, "/model"); ok {
		values := []string{"Auto"}
		for _, model := range u.modelCatalog {
			values = append(values, model.Model)
		}
		return argumentCompletions("/model", prefix, values)
	}
	if !strings.HasPrefix(text, "/") || strings.ContainsAny(text, " \t") {
		return nil
	}
	var matches []string
	for _, command := range tuiCommands {
		if command == text {
			return nil
		}
		if strings.HasPrefix(command, text) {
			matches = append(matches, command)
		}
	}
	return matches
}

func (u *honnyakuTUI) preferredTargetLabel() string {
	if u.config.PreferredLanguage == "" {
		return "Preferred"
	}
	return "Preferred (" + strings.ToUpper(u.config.PreferredLanguage) + ")"
}

func (u *honnyakuTUI) completionLabel(value string) string {
	if path, ok := strings.CutPrefix(value, "/file "); ok {
		return path
	}
	if target, ok := strings.CutPrefix(value, "/target "); ok {
		if target == "Preferred" {
			return u.preferredTargetLabel()
		}
		if name := tuiLanguageNames[target]; name != "" {
			return name + " (" + strings.ToUpper(target) + ")"
		}
		return target
	}
	if model, ok := strings.CutPrefix(value, "/model "); ok {
		if model == "Auto" {
			for _, entry := range u.modelCatalog {
				if entry.IsDefault {
					return "Auto (" + entry.Model + ")"
				}
			}
		}
		return model
	}
	return value
}

func newHonnyakuTUI(parent context.Context, config translationConfig, cwd string, newAgent tuiAgentFactory, findActive activeSessionFinder) *honnyakuTUI {
	ctx, cancel := context.WithCancel(parent)
	u := &honnyakuTUI{
		config: config, cwd: cwd, ctx: ctx, cancel: cancel, updates: make(chan func(), 64),
		newAgent: newAgent, findActive: findActive, follow: true, instructions: make(map[string]string),
	}
	u.refreshHeader()
	u.previewText = "Choose a translation source.\n\n/session    Running Codex sessions\n/file       Text file path\n\nYou can also enter /session ID or /file PATH."
	u.setStatus("/target CODE: language   /model: model   Ctrl+C: quit")
	return u
}

func (u *honnyakuTUI) run() error {
	defer func() {
		u.cancel()
		if u.screen != nil {
			u.screen.Fini()
		}
		u.workers.Wait()
	}()
	if u.screen == nil {
		screen, err := tcell.NewScreen()
		if err != nil {
			return err
		}
		if err = screen.Init(); err != nil {
			return err
		}
		u.screen = screen
	}
	u.screen.EnableMouse()
	events := make(chan tcell.Event)
	go u.screen.ChannelEvents(events, u.ctx.Done())
	u.draw()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-u.ctx.Done():
			return nil
		case <-ticker.C:
			if !u.picker {
				continue
			}
		case update := <-u.updates:
			update()
		case event, ok := <-events:
			if !ok {
				return nil
			}
			switch event := event.(type) {
			case *tcell.EventKey:
				u.handleKey(event)
			case *tcell.EventResize:
				u.screen.Sync()
			case *tcell.EventMouse:
				u.handleMouse(event)
			}
		}
		if u.closing {
			return nil
		}
		u.draw()
	}
}

func (u *honnyakuTUI) post(ctx context.Context, update func()) {
	select {
	case <-ctx.Done():
	case <-u.ctx.Done():
	case u.updates <- update:
	}
}

func (u *honnyakuTUI) quit() {
	if u.closing {
		return
	}
	u.closing = true
	u.setTranslationActivity(false)
	u.setStatus("Stopping translation…")
	u.cancel()
}

func (u *honnyakuTUI) refreshHeader() {
	source := "No source"
	if u.source != nil {
		source = u.source.kind + " · " + u.source.title
	}
	model := u.config.Model
	if model == "" {
		model = "Auto"
	}
	target := u.config.TargetLanguage
	if strings.EqualFold(target, "Preferred") {
		target = u.preferredTargetLabel()
	} else if strings.EqualFold(target, "Auto") && u.source != nil && u.history != nil && u.history.target != "" {
		target = "Auto (" + strings.ToUpper(u.history.target) + ")"
	}
	u.headerText = fmt.Sprintf("Honnyaku  |  %s\nTarget: %s · Model: %s", terminalText(source), target, terminalText(model))
	if u.currentInstructions() != "" {
		u.headerText += " · Instructions active"
	}
}

func (u *honnyakuTUI) command(line string) {
	if u.closing {
		return
	}
	hasArgument := strings.ContainsAny(strings.TrimLeftFunc(line, unicode.IsSpace), " \t")
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	if u.queryCancel != nil {
		u.queryCancel()
	}
	u.queryGeneration++
	if strings.HasPrefix(line, ":") {
		line = "/" + strings.TrimPrefix(line, ":")
	}
	name, value := line, ""
	if split := strings.IndexFunc(line, unicode.IsSpace); split >= 0 {
		name, value = line[:split], strings.TrimSpace(line[split:])
	}
	if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'')) {
		value = value[1 : len(value)-1]
	}
	switch name {
	case "/session":
		u.pickSession(value)
	case "/file":
		if value == "" {
			u.editFilePath("")
		} else {
			u.openFile(value)
		}
	case "/target":
		if value == "" {
			u.editCommand("/target ")
		} else {
			u.setTarget(value)
		}
	case "/model":
		if value == "" {
			u.editCommand("/model ")
		} else {
			u.setModel(value)
		}
	case "/retry":
		if value != "" {
			u.setInstructions(value)
		} else {
			u.retranslate()
		}
	case "/instructions":
		if u.source == nil {
			u.setStatus("Choose /session or /file first.")
		} else if !hasArgument {
			u.editCommand("/instructions " + u.currentInstructions())
			u.setStatus("Edit translation instructions · Enter apply · Clear text to remove")
		} else {
			u.setInstructions(value)
		}
	case "/help":
		u.setStatus("/session [ID] · /file [PATH] · /target CODE · /model [MODEL] · /retry · /instructions · /quit")
	case "/quit", "/exit", "/q":
		u.quit()
	default:
		u.setStatus("Unknown command. Type /help.")
	}
}

func (u *honnyakuTUI) query(label string, direct bool, task func(context.Context, codex.Agent) ([]tuiChoice, error)) {
	if u.queryCancel != nil {
		u.queryCancel()
	}
	u.queryGeneration++
	generation := u.queryGeneration
	ctx, cancel := context.WithTimeout(u.ctx, 20*time.Second)
	u.queryCancel = cancel
	u.setStatus("Loading " + label + "…")
	u.workers.Add(1)
	go func() {
		defer u.workers.Done()
		defer cancel()
		run, closeAgent := u.newAgent()
		defer closeAgent()
		choices, err := task(ctx, run)
		// The result is useful even if the query itself timed out. The UI
		// generation still prevents its display after a newer command.
		u.post(u.ctx, func() {
			if u.closing || generation != u.queryGeneration {
				return
			}
			if err != nil {
				u.setStatus(terminalText(err.Error()))
				return
			}
			if len(choices) == 0 {
				u.setStatus("No " + label + " available.")
				return
			}
			if direct && len(choices) == 1 {
				choices[0].selectChoice()
				return
			}
			u.showPicker(label, choices)
		})
	}()
}

func (u *honnyakuTUI) showPicker(title string, choices []tuiChoice) {
	u.picker = true
	u.pickerTitle = title
	u.choices = choices
	u.choiceIndex, u.pickerTop = 0, 0
	u.pickerStatusAt = time.Time{}
	u.pickerStatuses = nil
	u.sessionPickerChoices = nil
	u.pickerWatching = false
	if len(choices) > 0 && choices[0].sessionID != "" {
		u.sessionPickerChoices = choices
		u.refreshSessionPicker()
		if len(u.choices) == 0 {
			u.pickerWatching = true
			u.filterSessionPicker()
		}
	}
	u.inputFocused = false
	u.pendingG = false
	if u.history != nil {
		u.history.request(0, 0)
	}
}

func (u *honnyakuTUI) closePicker() {
	u.picker = false
	u.choices = nil
	u.sessionPickerChoices = nil
	u.pickerStatuses = nil
	u.pendingG = false
	u.inputFocused = false
}

// Refresh only local lock state; this does not send Codex requests.
func (u *honnyakuTUI) refreshSessionPicker() {
	if u.sessionPickerChoices == nil {
		return
	}
	u.pickerStatuses = make(map[string]string, len(u.sessionPickerChoices))
	for _, choice := range u.sessionPickerChoices {
		u.pickerStatuses[choice.sessionID] = sessionWatchStatus(choice.sessionID)
	}
	u.pickerStatusAt = time.Now()
	u.filterSessionPicker()
}

func (u *honnyakuTUI) filterSessionPicker() {
	selectedID := ""
	if u.choiceIndex < len(u.choices) {
		selectedID = u.choices[u.choiceIndex].sessionID
	}
	u.choices = nil
	for _, choice := range u.sessionPickerChoices {
		busy := u.pickerStatuses[choice.sessionID] != "Active"
		if busy == u.pickerWatching {
			u.choices = append(u.choices, choice)
		}
	}
	u.choiceIndex = max(0, min(u.choiceIndex, len(u.choices)-1))
	for i, choice := range u.choices {
		if choice.sessionID == selectedID {
			u.choiceIndex = i
			break
		}
	}
}

func (u *honnyakuTUI) switchSessionTab(watching bool) {
	if u.sessionPickerChoices == nil || watching == u.pickerWatching {
		return
	}
	u.pickerWatching = watching
	u.choiceIndex, u.pickerTop = 0, 0
	u.choices = nil
	u.refreshSessionPicker()
}

// On startup, attach to the latest open session for the current project.
// The same query mechanism lets a user command cancel a pending auto-attach.
func (u *honnyakuTUI) attachCurrentSession() {
	u.query("running Codex sessions in this directory", true, func(ctx context.Context, run codex.Agent) ([]tuiChoice, error) {
		active, err := u.findActive(ctx)
		if err != nil {
			return nil, err
		}
		sessions, err := codex.RecentSessions(ctx, run, u.cwd, active)
		if err != nil {
			return nil, err
		}
		if len(sessions) == 0 {
			return nil, nil
		}
		return u.sessionChoices(sessions[:1]), nil
	})
}

func (u *honnyakuTUI) sessionChoices(sessions []codex.Session) []tuiChoice {
	choices := make([]tuiChoice, 0, len(sessions))
	for _, session := range sessions {
		title := session.Name
		if title == "" {
			title = preview(session.Preview)
		}
		if title == "" {
			title = session.ID
		}
		source := tuiSource{kind: "session", id: session.ID, title: title}
		choices = append(choices, tuiChoice{label: title, detail: session.Cwd + "  ·  " + session.ID, sessionID: session.ID, selectChoice: func() {
			if u.source != nil && u.source.kind == "session" && strings.EqualFold(u.source.id, session.ID) {
				u.setStatus("Already watching this session")
				return
			}
			u.startWatching(source)
		}})
	}
	return choices
}

func (u *honnyakuTUI) pickSession(id string) {
	var previous <-chan struct{}
	if id == "" {
		u.stopWatching()
		previous = u.watchDone
	}
	u.query("Running Codex sessions", id != "", func(ctx context.Context, run codex.Agent) ([]tuiChoice, error) {
		if previous != nil {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-previous:
			}
		}
		active, err := u.findActive(ctx)
		if err != nil {
			return nil, err
		}
		if id != "" {
			id = strings.ToLower(id)
			if !active[id] {
				return nil, fmt.Errorf("Codex session is not running: %s", id)
			}
			active = map[string]bool{id: true}
		}
		sessions, err := codex.RecentSessions(ctx, run, "", active)
		if err != nil {
			return nil, err
		}
		return u.sessionChoices(sessions), nil
	})
}

func (u *honnyakuTUI) resolveFilePath(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
		}
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(u.cwd, path)
	}
	return filepath.Clean(path)
}

func (u *honnyakuTUI) openFile(path string) {
	inputPath := path
	path = u.resolveFilePath(path)
	info, err := os.Stat(path)
	if err != nil {
		u.setStatus(terminalText(err.Error()))
		return
	}
	if info.IsDir() {
		u.editFilePath(strings.TrimRight(inputPath, "/") + "/")
		return
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		u.setStatus(terminalText(err.Error()))
		return
	}
	defer root.Close()
	parent, err := root.Stat(".")
	if err != nil {
		u.setStatus(terminalText(err.Error()))
		return
	}
	entry, err := root.Lstat(filepath.Base(path))
	if err != nil {
		u.setStatus(terminalText(err.Error()))
		return
	}
	if !entry.Mode().IsRegular() {
		u.setStatus("Choose a regular text file.")
		return
	}
	// Retain the selected directory identity across target/model changes.
	u.startWatching(tuiSource{kind: "file", id: path, title: path, parentInfo: parent})
}

func (u *honnyakuTUI) editFilePath(path string) {
	u.editCommand("/file " + path)
}

func (u *honnyakuTUI) fileCompletions(path string) []string {
	if path == "~" || path == "." || path == ".." {
		return []string{"/file " + path + "/"}
	}
	// Preserve the entered directory prefix, including relative paths and ~/.
	var directory, prefix string
	if split := strings.LastIndex(path, "/"); split >= 0 {
		directory, prefix = path[:split+1], path[split+1:]
	} else {
		prefix = path
	}
	entries, err := os.ReadDir(u.resolveFilePath(directory))
	if err != nil {
		return nil
	}
	var matches []string
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || (strings.HasPrefix(name, ".") && !strings.HasPrefix(prefix, ".")) {
			continue
		}
		info, err := os.Stat(u.resolveFilePath(directory + name))
		if err != nil {
			continue
		}
		if info.IsDir() {
			name += "/"
		} else if !info.Mode().IsRegular() || entry.Type()&os.ModeSymlink != 0 {
			continue
		} else if name == prefix {
			return nil
		}
		matches = append(matches, "/file "+directory+name)
	}
	return matches
}

// Fetch the model catalog on demand, then reuse it for subsequent completion
// in this run. Listing models does not issue a translation request.
func (u *honnyakuTUI) loadModelCatalog() {
	if u.modelCatalogReady || u.modelCatalogLoading || u.newAgent == nil {
		return
	}
	u.modelCatalogLoading = true
	u.modelCatalogError = ""
	ctx, cancel := context.WithTimeout(u.ctx, 15*time.Second)
	u.workers.Add(1)
	go func() {
		defer u.workers.Done()
		defer cancel()
		run, closeAgent := u.newAgent()
		defer closeAgent()
		var models []codex.Model
		_, err := run(ctx, codex.Input{ListModels: true, OnModels: func(result []codex.Model) { models = result }})
		u.post(u.ctx, func() {
			u.modelCatalogLoading = false
			if err != nil {
				u.modelCatalogError = terminalText(err.Error())
				return
			}
			sort.SliceStable(models, func(i, j int) bool { return models[i].IsDefault && !models[j].IsDefault })
			for _, model := range models {
				if !model.Hidden && model.Model != "" && model.SupportsLow() {
					u.modelCatalog = append(u.modelCatalog, model)
				}
			}
			u.modelCatalogReady = true
			if _, editing := commandArgument(string(u.inputText), "/model"); u.inputFocused && editing && !u.completionCycling {
				u.refreshCompletions()
			}
		})
	}()
}

func (u *honnyakuTUI) setTarget(target string) {
	for _, code := range tuiTargetCodes {
		if strings.EqualFold(code, target) {
			target = code
			break
		}
	}
	if target == u.config.TargetLanguage {
		return
	}
	u.config.TargetLanguage = target
	if u.source != nil {
		u.startWatching(*u.source)
	} else {
		u.refreshHeader()
	}
}

func (u *honnyakuTUI) setModel(model string) {
	if strings.EqualFold(model, "auto") {
		model = ""
	}
	if model == u.config.Model {
		return
	}
	u.config.Model = model
	if u.source != nil {
		u.startWatching(*u.source)
	} else {
		u.refreshHeader()
	}
}

func (u *honnyakuTUI) stopWatching() {
	u.setTranslationActivity(false)
	u.generation++
	if u.watchCancel != nil {
		u.watchCancel()
	}
	u.source = nil
	if u.history != nil {
		u.history.viewport = nil
	}
	u.history = nil
	u.previewText = "Choose /session or /file."
	u.scrollRow = 0
	u.refreshHeader()
	u.setStatus("Choose /session or /file.")
}

func (u *honnyakuTUI) currentInstructions() string {
	if u.source == nil {
		return ""
	}
	return u.instructions[u.source.kind+":"+u.source.id]
}

func (u *honnyakuTUI) setInstructions(value string) {
	if u.source == nil {
		u.setStatus("Choose /session or /file first.")
		return
	}
	u.instructions[u.source.kind+":"+u.source.id] = strings.TrimSpace(value)
	u.retranslate()
}

func (u *honnyakuTUI) retranslate() {
	if u.source == nil {
		u.setStatus("Choose /session or /file first.")
		return
	}
	u.watchSource(*u.source, true)
}

func (u *honnyakuTUI) startWatching(source tuiSource) {
	u.watchSource(source, false)
}

func (u *honnyakuTUI) watchSource(source tuiSource, refresh bool) {
	if u.closing {
		return
	}
	u.setTranslationActivity(false)
	if u.watchCancel != nil {
		u.watchCancel()
	}
	previous := u.watchDone
	u.generation++
	generation := u.generation
	ctx, cancel := context.WithCancel(u.ctx)
	done := make(chan struct{})
	u.watchCancel, u.watchDone = cancel, done
	sameSource := u.source != nil && u.source.kind == source.kind && u.source.id == source.id && u.history != nil
	previousHistory := u.history
	if previousHistory != nil {
		previousHistory.viewport = nil
	}
	u.source = &source
	history := newSessionHistory()
	var viewport <-chan []historyBlock
	if source.kind == "session" {
		viewport = history.viewport
	} else {
		history.viewport = nil
	}
	if sameSource {
		// A target/model change keeps the current source location and only
		// invalidates translated text, not the user's scroll position.
		history.rows = previousHistory.rows
		history.setResponses(previousHistory.responses)
		history.setTarget(u.config.resolveTarget(strings.Join(history.responses, "\n\n")))
	}
	u.history = history
	if !sameSource {
		u.follow = source.kind == "session"
		u.previewText = ""
		u.scrollRow = 0
	}
	u.refreshHeader()
	u.setStatus("Watching · h: sessions · /retry · /instructions")
	config := u.config
	instructions := u.currentInstructions()
	u.workers.Add(1)
	go func() {
		defer u.workers.Done()
		defer close(done)
		defer cancel()
		// A replacement watcher starts only after the previous one has reaped
		// its App Server, even when targets are changed in quick succession.
		if previous != nil {
			<-previous
		}
		if ctx.Err() != nil {
			return
		}
		if source.kind == "session" {
			lock, err := acquireSessionLock(ctx, source.id)
			if err != nil {
				u.post(ctx, func() {
					if generation == u.generation && !u.closing {
						u.source = nil
						history.viewport = nil
						u.refreshHeader()
						u.setStatus(terminalText(err.Error()))
					}
				})
				return
			}
			defer lock.Close()
		}
		run, closeAgent := u.newAgent()
		defer closeAgent()

		stderr := tuiWriter(func(text string) {
			u.post(ctx, func() {
				if generation == u.generation && !u.closing {
					u.setStatus(strings.TrimSpace(terminalText(text)))
				}
			})
		})
		activity := func(units []translation.Unit) {
			pending := make(map[string]bool, len(units))
			for _, unit := range units {
				pending[unit.Text] = true
			}
			u.post(ctx, func() {
				if generation == u.generation && !u.closing {
					u.pendingBlocks = pending
					u.setTranslationActivity(len(pending) > 0)
				}
			})
		}
		var err error
		if source.kind == "session" {
			cache := newCLICache("sessions", source.id, stderr)
			cache.refresh = refresh
			translator := sessionTranslator{threadID: source.id, cliTranslator: cliTranslator{run: run, config: config, cache: cache, onTranslate: activity, instructions: instructions}}
			err = watchSessionHistory(ctx, &translator, viewport, func(responses []string) {
				u.post(ctx, func() {
					if u.closing || generation != u.generation {
						return
					}
					newResponses := len(responses) > len(history.responses)
					history.setResponses(responses)
					history.setTarget(config.resolveTarget(strings.Join(responses, "\n\n")))
					u.refreshHeader()
					if newResponses && !u.follow {
						u.setStatus("New responses · G to follow latest")
					}
				})
			}, func(translations map[string]string) {
				u.post(ctx, func() {
					if u.closing || generation != u.generation {
						return
					}
					history.applyTranslations(translations)
					u.setStatus("Watching · h: sessions · G: follow latest · /retry")
				})
			}, stderr, time.Second, u.findActive)
		} else {
			file := watchedTextFile{path: source.id, parentInfo: source.parentInfo}
			if _, err = file.refresh(true); err == nil {
				cache := newCLICache("files", source.id, stderr)
				cache.refresh = refresh
				translator := cliTranslator{run: run, config: config, cache: cache, onTranslate: activity, instructions: instructions}
				err = watchFile(ctx, &file, &translator, stderr, 250*time.Millisecond, func(source string) {
					u.post(ctx, func() {
						if u.closing || generation != u.generation {
							return
						}
						history.setResponses([]string{source})
						history.setTarget(config.resolveTarget(source))
						u.refreshHeader()
					})
				}, func(source, text string) {
					u.post(ctx, func() {
						if u.closing || generation != u.generation {
							return
						}
						history.applyFileTranslation(source, text)
						u.setStatus("Watching · h: sessions · /retry · /instructions")
					})
				})
			}
		}
		if ctx.Err() == nil {
			u.post(u.ctx, func() {
				if u.closing || generation != u.generation {
					return
				}
				u.setTranslationActivity(false)
				u.source = nil
				if u.history != nil {
					u.history.viewport = nil
				}
				u.refreshHeader()
				if err != nil {
					u.setStatus(terminalText(err.Error()))
				} else {
					u.setStatus("Source closed. Choose /session or /file.")
				}
			})
		}
	}()
}
