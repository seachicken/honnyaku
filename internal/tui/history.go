package tui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/rivo/uniseg"

	"github.com/seachicken/honnyaku/internal/translation"
)

type historyBlock struct {
	unit           translation.Unit
	response       string
	responseOffset int
}

type historyRow struct {
	line  int
	part  int
	block int
	width int
}

// The UI owns a preview of the session history or text file. Untranslated
// blocks display their original text while the translation is pending.
type sessionHistory struct {
	responses    []string
	target       string
	lines        []string
	blocks       []historyBlock
	translations map[string]string
	rows         []historyRow
	width        int
	dirty        bool
	requested    []string
	viewport     chan []historyBlock
}

func newSessionHistory() *sessionHistory {
	return &sessionHistory{translations: make(map[string]string), viewport: make(chan []historyBlock, 1), dirty: true}
}

func (h *sessionHistory) setTarget(target string) {
	if h.target != target {
		h.target = target
		clear(h.translations)
		h.requested = nil
		h.dirty = true
	}
}

func (h *sessionHistory) setResponses(responses []string) {
	if slices.Equal(h.responses, responses) {
		return
	}
	h.responses = slices.Clone(responses)
	h.lines = nil
	h.blocks = nil
	for i, response := range responses {
		if i > 0 {
			h.lines = append(h.lines, "")
		}
		offset := len(h.lines)
		h.lines = append(h.lines, strings.Split(response, "\n")...)
		for _, unit := range translation.GroupUnits(translation.Units(response)) {
			unit.Range.Start.Line += offset
			unit.Range.End.Line += offset
			h.blocks = append(h.blocks, historyBlock{unit: unit, response: response, responseOffset: offset})
		}
	}
	h.dirty = true
}

func (h *sessionHistory) applyTranslations(translations map[string]string) {
	for source, text := range translations {
		if h.translations[source] != text {
			h.translations[source] = text
			h.dirty = true
		}
	}
}

// File watches return a complete translated snapshot with the same logical
// line count. Keep its block translations for immediate reuse on the next save.
func (h *sessionHistory) applyFileTranslation(source, text string) {
	if len(h.responses) != 1 || h.responses[0] != source {
		return
	}
	lines := strings.Split(text, "\n")
	if len(lines) != len(h.lines) {
		return
	}
	translations := make(map[string]string, len(h.blocks))
	for _, block := range h.blocks {
		start, end := block.unit.Range.Start.Line, block.unit.Range.End.Line
		translations[block.unit.Text] = strings.Join(lines[start:end+1], "\n")
	}
	h.applyTranslations(translations)
}

// Wrap into physical rows ourselves so the visible row offsets correspond
// exactly to source blocks, including translated text and wide Japanese glyphs.
func wrapHistoryLine(line string, width int) []string {
	line = strings.ReplaceAll(terminalText(line), "\t", strings.Repeat(" ", 4))
	if line == "" {
		return []string{""}
	}
	clusters := uniseg.NewGraphemes(line)
	var rows []string
	start, lineWidth, lastBreak, widthAtBreak := 0, 0, 0, 0
	for clusters.Next() {
		from, to := clusters.Positions()
		clusterWidth := clusters.Width()
		if lineWidth+clusterWidth > width && from > start {
			end := from
			if lastBreak > start && lineWidth-widthAtBreak+clusterWidth <= width {
				end = lastBreak
			}
			rows = append(rows, line[start:end])
			if end == from {
				lineWidth = 0
			} else {
				lineWidth -= widthAtBreak
			}
			start, lastBreak = end, end
		}
		lineWidth += clusterWidth
		if clusters.LineBreak() != uniseg.LineDontBreak {
			lastBreak, widthAtBreak = to, lineWidth
		}
	}
	return append(rows, line[start:])
}

func (h *sessionHistory) layout(width, top int) (string, int, bool) {
	if width < 1 || (!h.dirty && width == h.width) {
		return "", top, false
	}
	anchor := historyRow{}
	if len(h.rows) > 0 {
		anchor = h.rows[max(0, min(top, len(h.rows)-1))]
	}
	display := slices.Clone(h.lines)
	if len(display) > 0 {
		anchor.line = min(anchor.line, len(display)-1)
	}
	blockAt := make([]int, len(h.lines))
	for i := range blockAt {
		blockAt[i] = -1
	}
	for i, block := range h.blocks {
		start, end := block.unit.Range.Start.Line, block.unit.Range.End.Line
		for j := start; j <= end; j++ {
			blockAt[j] = i
		}
		if translated, ok := h.translations[block.unit.Text]; ok {
			lines := strings.Split(translated, "\n")
			if len(lines) == end-start+1 {
				copy(display[start:end+1], lines)
			}
		}
	}
	h.rows = nil
	var text []string
	newTop := 0
	for line, value := range display {
		parts := wrapHistoryLine(value, width)
		if line == anchor.line {
			newTop = len(h.rows) + min(anchor.part, len(parts)-1)
		}
		for part, row := range parts {
			h.rows = append(h.rows, historyRow{line: line, part: part, block: blockAt[line], width: uniseg.StringWidth(row)})
			text = append(text, row)
		}
	}
	h.width, h.dirty = width, false
	return strings.Join(text, "\n"), newTop, true
}

func (h *sessionHistory) visible(top, height int) []historyBlock {
	if height <= 0 || len(h.rows) == 0 {
		return nil
	}
	top = max(0, min(top, len(h.rows)-1))
	seen := make(map[string]bool)
	var blocks []historyBlock
	for _, row := range h.rows[top:min(top+height, len(h.rows))] {
		if row.block < 0 {
			continue
		}
		block := h.blocks[row.block]
		source := block.unit.Text
		if _, translated := h.translations[source]; translated || seen[source] {
			continue
		}
		seen[source] = true
		blocks = append(blocks, block)
	}
	return blocks
}

func (h *sessionHistory) request(top, height int) {
	if h.viewport == nil {
		return
	}
	blocks := h.visible(top, height)
	keys := make([]string, len(blocks))
	for i, block := range blocks {
		keys[i] = block.unit.Text
	}
	if slices.Equal(keys, h.requested) {
		return
	}
	h.requested = keys
	// Keep at most the latest viewport, not every intermediate scroll position.
	select {
	case <-h.viewport:
	default:
	}
	select {
	case h.viewport <- blocks:
	default:
	}
}

func (s *sessionTranslator) cachedHistoryBlock(block historyBlock, target string) (string, bool) {
	source := block.unit.Text
	instructions := s.effectiveInstructions(sessionTranslationInstructions)
	key := cliCacheKey(source, target, s.config.Model, instructions)
	if text, ok := s.cache.lookup(key); ok {
		return text, true
	}
	// Older CLI versions cached entire responses. Reuse their logical lines.
	responseKey := cliCacheKey(block.response, target, s.config.Model, instructions)
	if text, ok := s.cache.lookup(responseKey); ok {
		lines := strings.Split(text, "\n")
		if len(lines) == strings.Count(block.response, "\n")+1 {
			start := block.unit.Range.Start.Line - block.responseOffset
			end := block.unit.Range.End.Line - block.responseOffset
			if start >= 0 && end < len(lines) {
				return strings.Join(lines[start:end+1], "\n"), true
			}
		}
	}
	return "", false
}

func (s *sessionTranslator) translateHistoryBlocks(ctx context.Context, blocks []historyBlock) (map[string]string, error) {
	results := make(map[string]string)
	if len(blocks) == 0 {
		return results, nil
	}
	if s.config.Model == "" {
		if err := s.selectModel(ctx); err != nil {
			return results, err
		}
	}
	target := s.target
	if target == "" {
		// Standalone callers can translate a viewport without a watch.
		var responses []string
		seen := make(map[string]bool)
		for _, block := range blocks {
			if !seen[block.response] {
				seen[block.response] = true
				responses = append(responses, block.response)
			}
		}
		target = s.config.resolveTarget(strings.Join(responses, "\n\n"))
	}
	instructions := s.effectiveInstructions(sessionTranslationInstructions)
	var uncached []historyBlock
	for _, block := range blocks {
		if text, ok := s.cachedHistoryBlock(block, target); ok {
			results[block.unit.Text] = text
		} else {
			uncached = append(uncached, block)
		}
	}
	if len(uncached) == 0 {
		return results, nil
	}
	lock, err := acquireSessionTranslationLock(ctx, s.threadID, target, s.config.Model)
	if err != nil {
		return results, err
	}
	defer lock.Close()
	// Another TUI may have translated these blocks while this one waited.
	// Check the shared disk cache again before requesting any new inference.
	var missing []translation.Unit
	for _, block := range uncached {
		if text, ok := s.cachedHistoryBlock(block, target); ok {
			results[block.unit.Text] = text
		} else {
			missing = append(missing, block.unit)
		}
	}
	if len(missing) == 0 {
		return results, nil
	}
	var requestText strings.Builder
	for _, unit := range missing {
		fmt.Fprintf(&requestText, "%d:%s\n", unit.Range.Start.Line, unit.Text)
	}
	uri := fmt.Sprintf("honnyaku-session:%s:%x", s.threadID, sha256.Sum256([]byte(requestText.String())))
	translated, err := s.translateUnits(ctx, uri, target, instructions, missing)
	if err != nil {
		return results, err
	}
	for i, unit := range missing {
		results[unit.Text] = translated[i]
		s.cache.remember(cliCacheKey(unit.Text, target, s.config.Model, instructions), translated[i])
	}
	return results, nil
}

// Poll the history independently of the viewport. Translation requests are
// debounced and serialized with thread reads, using only the newest viewport.
func watchSessionHistory(ctx context.Context, view *sessionTranslator, viewport <-chan []historyBlock, snapshot func([]string), translated func(map[string]string), stderr io.Writer, interval time.Duration, findActive activeSessionFinder) error {
	var responses []string
	var nextActiveCheck time.Time
	var pending []historyBlock
	failed := make(map[string]bool)
	initial := true
	lastError := ""
	debounce := min(250*time.Millisecond, interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var timerC <-chan time.Time
	setViewport := func(blocks []historyBlock) {
		pending = blocks
		timer.Stop()
		timerC = nil
		if len(blocks) > 0 {
			timer.Reset(debounce)
			timerC = timer.C
		}
	}
	translatePending := func() {
		var blocks []historyBlock
		for _, block := range pending {
			if !failed[block.unit.Text] {
				blocks = append(blocks, block)
			}
		}
		pending = nil
		if len(blocks) == 0 || ctx.Err() != nil {
			return
		}
		fmt.Fprintln(stderr, "Updating visible history…")
		defer view.finishTranslation()
		results, err := view.translateHistoryBlocks(ctx, blocks)
		if ctx.Err() != nil {
			return
		}
		if len(results) > 0 {
			translated(results)
		}
		if err != nil {
			fmt.Fprintln(stderr, err)
			for _, block := range blocks {
				if _, ok := results[block.unit.Text]; !ok {
					failed[block.unit.Text] = true
				}
			}
		}
	}
	read := func() (bool, error) {
		closing := false
		if !time.Now().Before(nextActiveCheck) {
			active, err := findActive(ctx)
			if err != nil {
				return false, err
			}
			closing = !active[strings.ToLower(view.threadID)]
			nextActiveCheck = time.Now().Add(3 * interval)
		}
		latest, err := view.read(ctx)
		if err != nil {
			if initial || closing {
				return closing, err
			}
			if lastError != err.Error() {
				fmt.Fprintln(stderr, err)
				lastError = err.Error()
			}
			return false, nil
		}
		lastError = ""
		if initial || !slices.Equal(responses, latest) {
			responses = slices.Clone(latest)
			target := view.config.resolveTarget(strings.Join(responses, "\n\n"))
			if view.target != target {
				view.target = target
				clear(failed)
				setViewport(nil)
			}
			snapshot(responses)
		}
		initial = false
		return closing, nil
	}
	closing, err := read()
	for {
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if closing {
			// Allow the final snapshot to be drawn before handling its viewport.
			deadline := time.NewTimer(2 * debounce)
		collect:
			for {
				select {
				case <-ctx.Done():
					deadline.Stop()
					return nil
				case blocks := <-viewport:
					pending = blocks
				case <-deadline.C:
					break collect
				}
			}
			translatePending()
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			closing, err = read()
		case blocks := <-viewport:
			setViewport(blocks)
		case <-timerC:
			timerC = nil
			select {
			case blocks := <-viewport:
				setViewport(blocks)
			default:
				translatePending()
			}
		}
	}
}
