package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/seachicken/honnyaku/internal/codex"
	"github.com/seachicken/honnyaku/internal/translation"
)

type cliTranslator struct {
	modelSelected  bool
	run            codex.Agent
	config         translationConfig
	cache          *cliCache
	onTranslate    func([]translation.Unit)
	instructions   string
	resolvedTarget string
	onTarget       func(string)
}

func (s *cliTranslator) selectModel(ctx context.Context) error {
	if s.modelSelected {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var models []codex.Model
	_, err := s.run(ctx, codex.Input{ListModels: true, OnModels: func(result []codex.Model) { models = result }})
	if err != nil {
		return err
	}
	selected := ""
	for _, model := range models {
		if model.Hidden || model.Model == "" || !model.SupportsLow() {
			continue
		}
		if s.config.Model != "" {
			if s.config.Model == model.Model {
				s.modelSelected = true
				return nil
			}
			continue
		}
		if selected == "" || model.IsDefault {
			selected = model.Model
		}
		if model.IsDefault {
			break
		}
	}
	if selected == "" {
		return fmt.Errorf("select an available model supporting low reasoning before translating")
	}
	s.config.Model = selected
	s.modelSelected = true
	return nil
}

func (s *cliTranslator) target() string {
	policy := s.config.resolveTarget()
	if _, auto := translation.AutoPreferred(policy); !auto {
		return policy
	}
	if s.resolvedTarget == "" {
		if target, ok := s.cache.lookup(cliCacheKey("", policy, s.config.Model, "automatic-target")); ok && translation.ValidAutoTarget(policy, target) {
			s.resolvedTarget = target
			if s.onTarget != nil {
				s.onTarget(target)
			}
		}
	}
	if s.resolvedTarget != "" {
		return s.resolvedTarget
	}
	return policy
}

func (s *cliTranslator) effectiveInstructions(base string) string {
	if s.instructions == "" {
		return base
	}
	return base + "\n" + s.instructions
}

func (s *cliTranslator) translateUnits(ctx context.Context, uri, target, instructions string, units []translation.Unit) (translation.Result, error) {
	if err := s.selectModel(ctx); err != nil {
		return translation.Result{}, err
	}
	lines := make([]translation.Line, len(units))
	for i, unit := range units {
		lines[i] = translation.Line{Line: unit.Range.Start.Line, Character: unit.Range.Start.Character, Text: unit.Text}
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	if s.onTranslate != nil {
		s.onTranslate(units)
	}
	result, err := translation.Translate(ctx, translation.Params{Lines: lines, TargetLanguage: target, Instructions: instructions}, nil, func(ctx context.Context, input codex.Input) (string, error) {
		input.Model = s.config.Model
		input.DocumentURI = uri
		return s.run(ctx, input)
	})
	if err == nil && translation.ValidAutoTarget(target, result.TargetLanguage) {
		s.resolvedTarget = result.TargetLanguage
		s.cache.remember(cliCacheKey("", target, s.config.Model, "automatic-target"), result.TargetLanguage)
		if s.onTarget != nil {
			s.onTarget(result.TargetLanguage)
		}
	}
	return result, err
}

// Watchers finish the activity after delivering the result to the preview.
// This keeps the original shimmering until its replacement can be drawn.
func (s *cliTranslator) finishTranslation() {
	if s.onTranslate != nil {
		s.onTranslate(nil)
	}
}

func renderTranslation(source string, units []translation.Unit, translated []string) string {
	original := strings.Split(source, "\n")
	result := make([]string, 0, len(original))
	start := 0
	for i, unit := range units {
		result = append(result, original[start:unit.Range.Start.Line]...)
		result = append(result, translated[i])
		start = unit.Range.End.Line + 1
	}
	result = append(result, original[start:]...)
	return strings.Join(result, "\n")
}
