package tui

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/seachicken/honnyaku/internal/codex"
)

type activeSessionFinder func(context.Context) (map[string]bool, error)

const sessionTranslationInstructions = "Translate conversation prose naturally. Preserve Markdown, code blocks, commands, paths and identifiers."

type sessionTranslator struct {
	cliTranslator
	threadID string
	target   string
}

func (s *sessionTranslator) read(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var responses []string
	_, err := s.run(ctx, codex.Input{ReadThreadID: s.threadID, OnResponses: func(result []string) { responses = result }})
	return responses, err
}

func terminalText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
}

func preview(text string) string {
	line := strings.Join(strings.Fields(terminalText(text)), " ")
	runes := []rune(line)
	if len(runes) > 90 {
		return string(runes[:90]) + "…"
	}
	return line
}
