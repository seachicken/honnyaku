package tui

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/seachicken/honnyaku/internal/codex"
)

func TestSessionLockHelper(t *testing.T) {
	if os.Getenv("HONNYAKU_TEST_LOCK_HELPER") != "1" {
		return
	}
	watch, err := acquireSessionLock(context.Background(), "thread-a")
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	fmt.Println("ready")
	// Keep the lock until the parent terminates this process.
	time.Sleep(time.Minute)
}

func TestSessionLockAcrossProcesses(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSessionLockHelper$")
	child.Env = append(os.Environ(), "HONNYAKU_TEST_LOCK_HELPER=1")
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	child.Stderr = os.Stderr
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	})
	scanner := bufio.NewScanner(stdout)
	if !scanner.Scan() || scanner.Text() != "ready" {
		t.Fatalf("child did not acquire locks: %q, %v", scanner.Text(), scanner.Err())
	}
	if status := sessionWatchStatus("THREAD-A"); status != "Watching" {
		t.Fatalf("status = %q", status)
	}
	watch, err := acquireSessionLock(ctx, "thread-a")
	if err != nil {
		t.Fatalf("second process should acquire a shared watch: %v", err)
	}
	defer watch.Close()
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait()
	if status := sessionWatchStatus("thread-a"); status != "Watching" {
		t.Fatalf("first process exited but second is watching: %q", status)
	}
	if err := watch.Close(); err != nil {
		t.Fatal(err)
	}
	if status := sessionWatchStatus("thread-a"); status != "Active" {
		t.Fatalf("after all watchers exit: %q", status)
	}
}

func TestTUISessionChoiceAllowsSecondWatcher(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	lock, err := acquireSessionLock(context.Background(), "busy")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	read := make(chan string, 1)
	ui := newHonnyakuTUI(context.Background(), translationConfig{}, t.TempDir(), func() (codex.Agent, func()) {
		return func(_ context.Context, input codex.Input) (string, error) {
			if input.ReadThreadID != "" {
				select {
				case read <- input.ReadThreadID:
				default:
				}
				input.OnResponses(nil)
			}
			return "", nil
		}, func() {}
	}, func(context.Context) (map[string]bool, error) { return map[string]bool{"busy": true}, nil })
	defer func() { ui.cancel(); ui.workers.Wait() }()
	ui.showPicker("Running Codex sessions", ui.sessionChoices([]codex.Session{
		{ID: "busy", Name: "Busy"}, {ID: "free", Name: "Free"},
	}))
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	screen.SetSize(80, 20)
	ui.screen = screen
	ui.draw()
	if ui.pickerStatuses["busy"] != "Watching" || ui.pickerStatuses["free"] != "Active" {
		t.Fatalf("picker statuses = %+v", ui.pickerStatuses)
	}
	if len(ui.choices) != 1 || ui.choices[0].sessionID != "free" {
		t.Fatalf("Active tab: %+v", ui.choices)
	}
	ui.handleKey(tcell.NewEventKey(tcell.KeyRight, 0, tcell.ModNone))
	if !ui.pickerWatching || len(ui.choices) != 1 || ui.choices[0].sessionID != "busy" {
		t.Fatalf("Watching tab: %+v", ui.choices)
	}
	ui.handleKey(tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone))
	if ui.pickerWatching || len(ui.choices) != 1 || ui.choices[0].sessionID != "free" {
		t.Fatalf("Tab back: %+v", ui.choices)
	}
	ui.handleKey(tcell.NewEventKey(tcell.KeyRight, 0, tcell.ModNone))
	ui.selectChoice()
	if ui.source == nil || ui.source.id != "busy" {
		t.Fatalf("second watcher source=%+v status=%s", ui.source, ui.statusText)
	}
	select {
	case id := <-read:
		if id != "busy" {
			t.Fatalf("watching %s", id)
		}
	case <-time.After(time.Second):
		t.Fatal("second watcher did not read the session")
	}
	ui.stopWatching()
	<-ui.watchDone
	if sessionWatchStatus("busy") != "Watching" {
		t.Fatal("other watcher should still be registered")
	}
	ui.showPicker("Running Codex sessions", ui.sessionChoices([]codex.Session{
		{ID: "busy", Name: "Busy"}, {ID: "free", Name: "Free"},
	}))
	ui.switchSessionTab(true)
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	ui.refreshSessionPicker()
	if len(ui.choices) != 0 {
		t.Fatalf("released session still in Watching tab: %+v", ui.choices)
	}
	ui.switchSessionTab(false)
	if len(ui.choices) != 2 {
		t.Fatalf("released session missing from Active tab: %+v", ui.choices)
	}
}
