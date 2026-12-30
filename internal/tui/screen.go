package tui

import (
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"
)

var tuiAccent = tcell.StyleDefault.Foreground(tcell.NewRGBColor(128, 185, 255))
var tuiMuted = tcell.StyleDefault.Foreground(tcell.ColorGray)
var tuiBorder = tcell.StyleDefault.Foreground(tcell.ColorDarkSlateGray)
var tuiSelected = tcell.StyleDefault.Foreground(tcell.ColorWhite).Background(tcell.NewRGBColor(50, 75, 100))

func drawText(screen tcell.Screen, x, y, width int, text string, style tcell.Style) {
	screenWidth, screenHeight := screen.Size()
	if y < 0 || y >= screenHeight || x < 0 || x >= screenWidth {
		return
	}
	width = min(width, screenWidth-x)
	graphemes := uniseg.NewGraphemes(terminalText(text))
	for graphemes.Next() {
		glyphs := graphemes.Runes()
		columns := graphemes.Width()
		if columns < 1 || len(glyphs) == 0 {
			continue
		}
		if columns > width {
			break
		}
		screen.SetContent(x, y, glyphs[0], glyphs[1:], style)
		x += columns
		width -= columns
	}
}

func (u *honnyakuTUI) completionRows(screen tcell.Screen) int {
	if !u.inputFocused || len(u.completionMatches) == 0 {
		return 0
	}
	_, height := screen.Size()
	return min(5, max(1, height-8), len(u.completionMatches))
}

func (u *honnyakuTUI) promptRow(screen tcell.Screen) int {
	_, height := screen.Size()
	return height - 1 - max(1, u.completionRows(screen))
}

func (u *honnyakuTUI) previewRect(screen tcell.Screen) (int, int, int, int) {
	width, _ := screen.Size()
	return 1, 3, max(0, width-2), max(0, u.promptRow(screen)-5)
}

func (u *honnyakuTUI) draw() {
	screen := u.screen
	screen.Clear()
	width, height := screen.Size()
	if width < 3 || height < 8 {
		screen.HideCursor()
		screen.Show()
		return
	}
	_, _, previewWidth, previewHeight := u.previewRect(screen)
	u.previewHeight = previewHeight
	if u.picker {
		u.drawPicker()
		screen.HideCursor()
		screen.Show()
		return
	}
	if u.history != nil {
		if text, top, changed := u.history.layout(previewWidth, u.scrollRow); changed {
			u.previewText = text
			u.scrollRow = top
		}
	}
	rows := strings.Split(u.previewText, "\n")
	if u.history == nil {
		rows = nil
		for _, line := range strings.Split(u.previewText, "\n") {
			rows = append(rows, wrapHistoryLine(line, previewWidth)...)
		}
	}
	lastRow := max(0, len(rows)-previewHeight)
	if u.follow {
		u.scrollRow = lastRow
	}
	u.scrollRow = max(0, min(u.scrollRow, lastRow))
	for y, line := range strings.Split(u.headerText, "\n") {
		drawText(screen, 1, y, width-2, line, tuiAccent)
	}
	u.drawPreview(rows)
	if u.history != nil {
		u.history.request(u.scrollRow, previewHeight)
		u.drawTranslationShimmer(screen)
	}
	status := u.statusText
	if u.translating {
		status = "Translating…"
	}
	if _, editing := commandArgument(string(u.inputText), "/model"); u.inputFocused && editing {
		if u.modelCatalogLoading {
			status = "Loading models…"
		} else if u.modelCatalogError != "" {
			status = "Model catalog: " + u.modelCatalogError
		}
	}
	drawText(screen, 1, u.promptRow(screen)-1, width-2, status, tuiMuted)
	u.drawPrompt()
	screen.Show()
}

func (u *honnyakuTUI) drawPreview(rows []string) {
	screen := u.screen
	width, _ := screen.Size()
	left, top, innerWidth, innerHeight := u.previewRect(screen)
	drawText(screen, 0, top-1, width, "┌"+strings.Repeat("─", width-2)+"┐", tuiBorder)
	drawText(screen, 2, top-1, width-4, " Translation ", tuiBorder)
	for y := top; y < top+innerHeight; y++ {
		screen.SetContent(0, y, '│', nil, tuiBorder)
		screen.SetContent(width-1, y, '│', nil, tuiBorder)
		row := u.scrollRow + y - top
		if row < len(rows) {
			drawText(screen, left, y, innerWidth, rows[row], tcell.StyleDefault)
		}
	}
	drawText(screen, 0, top+innerHeight, width, "└"+strings.Repeat("─", width-2)+"┘", tuiBorder)
}

func (u *honnyakuTUI) drawPrompt() {
	screen := u.screen
	width, _ := screen.Size()
	promptY := u.promptRow(screen)
	drawText(screen, 1, promptY, width-2, "❯", tuiAccent)
	if !u.inputFocused {
		drawText(screen, 3, promptY, width-3, "/ command  ·  j/k scroll  ·  gg/G top/end", tuiMuted)
		screen.HideCursor()
		return
	}
	start := 0
	for start < u.inputCursor && uniseg.StringWidth(string(u.inputText[start:u.inputCursor])) >= width-3 {
		start++
	}
	drawText(screen, 3, promptY, width-3, string(u.inputText[start:]), tcell.StyleDefault)
	cursor := 3 + uniseg.StringWidth(string(u.inputText[start:u.inputCursor]))
	screen.ShowCursor(cursor, promptY)
	matches := u.completionMatches
	rows := u.completionRows(screen)
	if rows == 0 {
		return
	}
	selected := min(u.completionIndex, len(matches)-1)
	first := min(max(0, selected-rows+1), len(matches)-rows)
	for i := first; i < first+rows; i++ {
		y := promptY + 1 + i - first
		style := tuiMuted
		if i == selected {
			style = tuiSelected
			drawText(screen, 3, y, width-4, strings.Repeat(" ", max(0, width-4)), style)
		}
		label := u.completionLabel(matches[i])
		drawText(screen, 3, y, width-4, label, style)
	}
}

func (u *honnyakuTUI) drawPicker() {
	screen := u.screen
	width, height := screen.Size()
	drawText(screen, 1, 0, width-2, u.pickerTitle, tuiAccent)
	rowStart := 1
	hint := "j/k move  ·  Enter select  ·  Esc back"
	if u.sessionPickerChoices != nil {
		if time.Since(u.pickerStatusAt) >= time.Second {
			u.refreshSessionPicker()
		}
		activeStyle, watchingStyle := tuiMuted, tuiSelected
		if !u.pickerWatching {
			activeStyle, watchingStyle = tuiSelected, tuiMuted
		}
		drawText(screen, 1, 1, width-2, " Active ", activeStyle)
		drawText(screen, 10, 1, width-11, " Watching ", watchingStyle)
		rowStart = 3
		hint = "←/→ Tab switch  ·  j/k move  ·  Enter select  ·  Esc back"
		if len(u.choices) == 0 {
			drawText(screen, 1, rowStart, width-2, "No sessions", tuiMuted)
		}
	}
	visible := max(1, (height-rowStart-1)/2)
	u.pickerTop = min(u.pickerTop, u.choiceIndex)
	u.pickerTop = max(u.pickerTop, u.choiceIndex-visible+1)
	for i := u.pickerTop; i < min(len(u.choices), u.pickerTop+visible); i++ {
		y := rowStart + (i-u.pickerTop)*2
		style := tcell.StyleDefault
		if i == u.choiceIndex {
			style = tuiSelected
			drawText(screen, 0, y, width, strings.Repeat(" ", width), style)
			drawText(screen, 0, y+1, width, strings.Repeat(" ", width), style)
		}
		label := u.choices[i].label
		if u.sessionPickerChoices != nil && u.source != nil && u.source.kind == "session" && strings.EqualFold(u.source.id, u.choices[i].sessionID) {
			label += " (here)"
		} else if u.pickerStatuses[u.choices[i].sessionID] == "Unknown" {
			label += " (unknown)"
		}
		drawText(screen, 1, y, width-2, label, style)
		drawText(screen, 1, y+1, width-2, u.choices[i].detail, style.Foreground(tcell.ColorGray))
	}
	drawText(screen, 1, height-1, width-2, hint, tuiMuted)
}

func (u *honnyakuTUI) handleMouse(event *tcell.EventMouse) {
	switch event.Buttons() {
	case tcell.WheelUp:
		u.moveNavigation(-3)
	case tcell.WheelDown:
		u.moveNavigation(3)
	case tcell.Button1:
		x, y := event.Position()
		_, height := u.screen.Size()
		rowStart := 1
		if u.picker && u.sessionPickerChoices != nil {
			rowStart = 3
			if y == 1 {
				if x >= 1 && x < 9 {
					u.switchSessionTab(false)
				} else if x >= 10 && x < 20 {
					u.switchSessionTab(true)
				}
				return
			}
		}
		if u.picker && y >= rowStart && y < height-1 {
			index := u.pickerTop + (y-rowStart)/2
			if index < len(u.choices) {
				u.choiceIndex = index
				u.selectChoice()
			}
		} else if !u.picker && y == u.promptRow(u.screen) {
			u.inputFocused = true
			u.refreshCompletions()
		}
	}
}
