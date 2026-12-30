package tui

import (
	"context"
	"time"

	"github.com/gdamore/tcell/v2"
)

func (u *honnyakuTUI) setStatus(text string) {
	u.statusText = terminalText(text)
}

// A shimmer is presentation state, driven only by an actual model request.
// Cached translations and an idle source have no animation or ticker.
func (u *honnyakuTUI) setTranslationActivity(active bool) {
	if !active {
		u.pendingBlocks = nil
	}
	if u.translating == active {
		return
	}
	u.translating = active
	u.activityID++
	if u.activityCancel != nil {
		u.activityCancel()
		u.activityCancel = nil
	}
	if !active {
		return
	}
	ctx, cancel := context.WithCancel(u.ctx)
	u.activityCancel = cancel
	id := u.activityID
	u.activityFrame = 0
	u.workers.Add(1)
	go func() {
		defer u.workers.Done()
		ticker := time.NewTicker(80 * time.Millisecond)
		defer ticker.Stop()
		frame := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				frame++
				next := frame
				u.post(ctx, func() {
					if u.translating && u.activityID == id && !u.closing {
						u.activityFrame = next
					}
				})
			}
		}
	}()
}

var shimmerColors = []tcell.Color{
	tcell.NewHexColor(0xeef6ff), tcell.NewHexColor(0xb8d7f4), tcell.NewHexColor(0x89abc9),
	tcell.NewHexColor(0x657c91), tcell.NewHexColor(0x556474),
}

func shimmerColor(column, width, frame int) tcell.Color {
	period := max(8, min(32, width+6))
	position := frame % period
	distance := column%period - position
	if distance < 0 {
		distance = -distance
	}
	distance = min(distance, period-distance)
	return shimmerColors[min(distance, len(shimmerColors)-1)]
}

// Recolor the already drawn original glyphs instead of replacing the text or
// laying out the document again. This keeps the viewport and prompt stable
// during animation and preserves Japanese graphemes and existing text styles.
func (u *honnyakuTUI) drawTranslationShimmer(screen tcell.Screen) {
	if !u.translating || u.history == nil || u.picker {
		return
	}
	left, top, width, height := u.previewRect(screen)
	offset := u.scrollRow
	for row := 0; row < height && offset+row < len(u.history.rows); row++ {
		if offset+row < 0 {
			continue
		}
		display := u.history.rows[offset+row]
		if display.block < 0 {
			continue
		}
		source := u.history.blocks[display.block].unit.Text
		if !u.pendingBlocks[source] {
			continue
		}
		if _, translated := u.history.translations[source]; translated {
			continue
		}
		for column := 0; column < min(width, display.width); {
			glyph, combining, style, glyphWidth := screen.GetContent(left+column, top+row)
			if glyph != ' ' && glyph != 0 {
				color := shimmerColor(column, display.width, u.activityFrame)
				screen.SetContent(left+column, top+row, glyph, combining, style.Foreground(color))
			}
			column += max(1, glyphWidth)
		}
	}
}
