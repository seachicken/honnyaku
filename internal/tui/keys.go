package tui

import (
	"slices"

	"github.com/gdamore/tcell/v2"
)

func (u *honnyakuTUI) editCommand(text string) {
	u.inputText = []rune(text)
	u.inputCursor = len(u.inputText)
	u.inputFocused = true
	u.refreshCompletions()
}

func (u *honnyakuTUI) refreshCompletions() {
	if _, ok := commandArgument(string(u.inputText), "/model"); ok {
		u.loadModelCatalog()
	}
	u.completionMatches = u.completions(string(u.inputText))
	u.completionIndex = 0
	u.completionCycling = false
}

// With multiple matches, retain the original candidate set until an edit or
// Enter confirms the selected path. A unique directory can complete directly
// into its contents on the next Tab.
func (u *honnyakuTUI) completeCommand(reverse bool) {
	count := len(u.completionMatches)
	if count == 0 {
		return
	}
	if u.completionCycling || reverse {
		delta := 1
		if reverse {
			delta = -1
		}
		u.completionIndex = (u.completionIndex + delta + count) % count
	}
	u.applyCompletion()
}

func (u *honnyakuTUI) applyCompletion() {
	text := u.completionMatches[u.completionIndex]
	if text == "/target" || text == "/file" || text == "/model" {
		text += " "
	}
	if len(u.completionMatches) == 1 {
		u.editCommand(text)
		return
	}
	u.inputText = []rune(text)
	u.inputCursor = len(u.inputText)
	u.completionCycling = true
}

func (u *honnyakuTUI) handleKey(event *tcell.EventKey) {
	switch event.Key() {
	case tcell.KeyCtrlC:
		u.quit()
		return
	case tcell.KeyEscape:
		u.pendingG = false
		if u.picker {
			u.closePicker()
		} else {
			u.inputText = nil
			u.inputCursor = 0
			u.inputFocused = false
			u.completionMatches = nil
			u.completionCycling = false
		}
		return
	}
	if u.inputFocused {
		u.editKey(event)
		return
	}
	page := max(1, u.previewHeight-2)
	if u.picker {
		page = max(1, u.previewHeight/2)
	}
	if event.Key() != tcell.KeyRune || event.Rune() != 'g' {
		u.pendingG = false
	}
	switch event.Key() {
	case tcell.KeyLeft:
		u.switchSessionTab(false)
	case tcell.KeyRight:
		u.switchSessionTab(true)
	case tcell.KeyTab, tcell.KeyBacktab:
		u.switchSessionTab(!u.pickerWatching)
	case tcell.KeyDown:
		u.moveNavigation(1)
	case tcell.KeyUp:
		u.moveNavigation(-1)
	case tcell.KeyPgDn, tcell.KeyCtrlF:
		u.moveNavigation(page)
	case tcell.KeyPgUp, tcell.KeyCtrlB:
		u.moveNavigation(-page)
	case tcell.KeyCtrlD:
		u.moveNavigation(max(1, page/2))
	case tcell.KeyCtrlU:
		u.moveNavigation(-max(1, page/2))
	case tcell.KeyHome:
		u.jumpNavigation(false)
	case tcell.KeyEnd:
		u.jumpNavigation(true)
	case tcell.KeyEnter:
		u.selectChoice()
	case tcell.KeyRune:
		switch event.Rune() {
		case 'j':
			u.moveNavigation(1)
		case 'k':
			u.moveNavigation(-1)
		case 'g':
			if u.pendingG {
				u.jumpNavigation(false)
			}
			u.pendingG = !u.pendingG
		case 'G':
			u.jumpNavigation(true)
		case 'q':
			if u.picker {
				u.closePicker()
			} else {
				u.quit()
			}
		case 'h':
			if u.picker {
				u.closePicker()
			} else if u.source != nil {
				u.pickSession("")
			}
		case 'l':
			u.selectChoice()
		case '/', ':':
			if !u.picker {
				u.editCommand(string(event.Rune()))
			}
		}
	}
}

func (u *honnyakuTUI) editKey(event *tcell.EventKey) {
	switch event.Key() {
	case tcell.KeyEnter:
		text := string(u.inputText)
		// Enter confirms the highlighted language or model, even if the
		// user navigated the suggestions without pressing Tab first.
		if len(u.completionMatches) > 0 {
			if _, target := commandArgument(text, "/target"); target && text != "/target" {
				text = u.completionMatches[u.completionIndex]
			} else if _, model := commandArgument(text, "/model"); model && text != "/model" {
				text = u.completionMatches[u.completionIndex]
			}
		}
		u.inputText = nil
		u.inputCursor = 0
		u.inputFocused = false
		u.completionMatches = nil
		u.completionCycling = false
		u.command(text)
	case tcell.KeyTab, tcell.KeyBacktab:
		u.completeCommand(event.Key() == tcell.KeyBacktab)
	case tcell.KeyUp, tcell.KeyDown:
		matches := u.completionMatches
		if len(matches) > 0 {
			delta := 1
			if event.Key() == tcell.KeyUp {
				delta = -1
			}
			u.completionIndex = (u.completionIndex + delta + len(matches)) % len(matches)
			if u.completionCycling {
				u.applyCompletion()
			}
		}
	case tcell.KeyLeft, tcell.KeyCtrlB:
		u.inputCursor = max(0, u.inputCursor-1)
	case tcell.KeyRight, tcell.KeyCtrlF:
		u.inputCursor = min(len(u.inputText), u.inputCursor+1)
	case tcell.KeyHome, tcell.KeyCtrlA:
		u.inputCursor = 0
	case tcell.KeyEnd, tcell.KeyCtrlE:
		u.inputCursor = len(u.inputText)
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		if u.inputCursor > 0 {
			u.inputText = slices.Delete(u.inputText, u.inputCursor-1, u.inputCursor)
			u.inputCursor--
			u.refreshCompletions()
		}
	case tcell.KeyDelete, tcell.KeyCtrlD:
		if u.inputCursor < len(u.inputText) {
			u.inputText = slices.Delete(u.inputText, u.inputCursor, u.inputCursor+1)
			u.refreshCompletions()
		}
	case tcell.KeyCtrlU:
		u.inputText = slices.Delete(u.inputText, 0, u.inputCursor)
		u.inputCursor = 0
		u.refreshCompletions()
	case tcell.KeyRune:
		u.inputText = slices.Insert(u.inputText, u.inputCursor, event.Rune())
		u.inputCursor++
		u.refreshCompletions()
	}
}

func (u *honnyakuTUI) selectChoice() {
	if u.picker && len(u.choices) > 0 {
		choice := u.choices[u.choiceIndex]
		u.closePicker()
		if choice.selectChoice != nil {
			choice.selectChoice()
		}
	}
}

func (u *honnyakuTUI) moveNavigation(delta int) {
	if u.picker {
		u.choiceIndex = max(0, min(len(u.choices)-1, u.choiceIndex+delta))
		return
	}
	u.follow = false
	u.scrollRow = max(0, u.scrollRow+delta)
}

func (u *honnyakuTUI) jumpNavigation(end bool) {
	if u.picker {
		u.choiceIndex = 0
		if end {
			u.choiceIndex = max(0, len(u.choices)-1)
		}
		return
	}
	u.follow = end
	u.scrollRow = 0
}
