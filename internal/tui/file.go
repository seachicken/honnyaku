package tui

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"seachicken/honnyaku/internal/translation"
)

const fileTranslationInstructions = "Translate document prose naturally. Preserve Markdown and AsciiDoc formatting, code blocks, commands, paths and identifiers."

// Reassemble the complete file using the same grouped translation units as the
// language server. Saving a changed block does not invalidate other blocks.
func (s *cliTranslator) translateFile(ctx context.Context, path, source string) (string, error) {
	units := translation.GroupUnits(translation.Units(source))
	if len(units) == 0 {
		return source, nil
	}
	if s.config.Model == "" {
		if err := s.selectModel(ctx); err != nil {
			return "", err
		}
	}
	target := s.config.resolveFileTarget(source)
	result := make([]string, len(units))
	positions := make(map[string][]int)
	var missing []translation.Unit
	var missingKeys []string
	for i, unit := range units {
		key := cliCacheKey(unit.Text, target, s.config.Model, fileTranslationInstructions)
		if text, ok := s.cache.lookup(key); ok {
			result[i] = text
			continue
		}
		if _, ok := positions[key]; !ok {
			missing = append(missing, unit)
			missingKeys = append(missingKeys, key)
		}
		positions[key] = append(positions[key], i)
	}
	if len(missing) > 0 {
		uri := fmt.Sprintf("honnyaku-file:%x:%x", sha256.Sum256([]byte(path)), sha256.Sum256([]byte(source)))
		translated, err := s.translateUnits(ctx, uri, target, fileTranslationInstructions, missing)
		if err != nil {
			return "", err
		}
		for i, key := range missingKeys {
			s.cache.remember(key, translated[i])
			for _, position := range positions[key] {
				result[position] = translated[i]
			}
		}
	}
	return renderTranslation(source, units, result), nil
}

type watchedTextFile struct {
	path string
	info os.FileInfo
	text string
}

func (file *watchedTextFile) refresh(force bool) (bool, error) {
	info, err := os.Stat(file.path)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular text file", file.path)
	}
	if !force && file.info != nil && os.SameFile(info, file.info) && info.Size() == file.info.Size() && info.ModTime().Equal(file.info.ModTime()) {
		return false, nil
	}
	data, err := os.ReadFile(file.path)
	if err != nil {
		return false, err
	}
	if !utf8.Valid(data) || strings.ContainsRune(string(data), '\x00') {
		return false, fmt.Errorf("%s is not a UTF-8 text file", file.path)
	}
	text := strings.ReplaceAll(strings.ReplaceAll(string(data), "\r\n", "\n"), "\r", "\n")
	changed := file.info == nil || text != file.text
	file.info, file.text = info, text
	return changed, nil
}

func watchFile(ctx context.Context, file *watchedTextFile, translator *cliTranslator, stderr io.Writer, interval time.Duration, showSource func(string), showTranslation func(string, string)) error {
	showSource(file.text)
	pending := true
	due := time.Now()
	var missingSince time.Time
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return nil
		}
		changed, err := file.refresh(false)
		if errors.Is(err, os.ErrNotExist) {
			if missingSince.IsZero() {
				missingSince = time.Now()
			}
			if time.Since(missingSince) >= 4*interval {
				fmt.Fprintln(stderr, "File removed. Honnyaku stopped.")
				return nil
			}
		} else if err != nil {
			return err
		} else {
			missingSince = time.Time{}
			if changed {
				showSource(file.text)
				pending, due = true, time.Now().Add(2*interval)
			}
			if pending && !time.Now().Before(due) {
				err := func() error {
					defer translator.finishTranslation()
					snapshot := file.text
					text, translationErr := translator.translateFile(ctx, file.path, snapshot)
					if ctx.Err() != nil {
						return ctx.Err()
					}
					// Editors can save again while translation is running. Do not
					// display a result for a superseded version of the file.
					changed, readErr := file.refresh(true)
					switch {
					case errors.Is(readErr, os.ErrNotExist):
						missingSince, due = time.Now(), time.Now().Add(2*interval)
					case readErr != nil:
						return readErr
					case changed:
						showSource(file.text)
						due = time.Now().Add(2 * interval)
					default:
						pending = false
						if translationErr != nil {
							fmt.Fprintln(stderr, translationErr)
						} else {
							showTranslation(snapshot, text)
						}
					}
					return nil
				}()
				if ctx.Err() != nil {
					return nil
				}
				if err != nil {
					return err
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
