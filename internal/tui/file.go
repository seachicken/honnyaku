package tui

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/seachicken/honnyaku/internal/translation"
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
	target := s.target()
	instructions := s.effectiveInstructions(fileTranslationInstructions)
	result := make([]string, len(units))
	positions := make(map[string][]int)
	var missing []translation.Unit
	var missingKeys []string
	for i, unit := range units {
		key := cliCacheKey(unit.Text, target, s.config.Model, instructions)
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
		translated, err := s.translateUnits(ctx, uri, target, instructions, missing)
		if err != nil {
			return "", err
		}
		for i, key := range missingKeys {
			cacheKey := cliCacheKey(missing[i].Text, translated.TargetLanguage, s.config.Model, instructions)
			s.cache.remember(cacheKey, translated.Texts[i])
			for _, position := range positions[key] {
				result[position] = translated.Texts[i]
			}
		}
	}
	return renderTranslation(source, units, result), nil
}

var errFileChangedDuringOpen = errors.New("file changed while opening")

type watchedTextFile struct {
	path       string
	parentInfo os.FileInfo
	info       os.FileInfo
	text       string
}

func (file *watchedTextFile) refresh(force bool) (bool, error) {
	// Resolve each operation inside a directory handle. Changes to a parent
	// symlink cannot redirect an existing watch into another directory.
	root, err := os.OpenRoot(filepath.Dir(file.path))
	if err != nil {
		return false, err
	}
	defer root.Close()
	parent, err := root.Stat(".")
	if err != nil {
		return false, err
	}
	if file.parentInfo != nil && !os.SameFile(file.parentInfo, parent) {
		return false, fmt.Errorf("watched directory changed: %s", file.path)
	}
	name := filepath.Base(file.path)
	info, err := root.Lstat(name)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular text file", file.path)
	}
	if !force && file.info != nil && os.SameFile(info, file.info) && info.Size() == file.info.Size() && info.ModTime().Equal(file.info.ModTime()) {
		return false, nil
	}
	handle, err := openWatchedFile(root, name)
	if err != nil {
		return false, err
	}
	defer handle.Close()
	opened, err := handle.Stat()
	if err != nil {
		return false, err
	}
	// An editor can atomically replace a regular file while a poll is in
	// flight. Check the descriptor before reading and retry on the next poll.
	if !opened.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular text file", file.path)
	}
	if !os.SameFile(info, opened) {
		return false, errFileChangedDuringOpen
	}
	data, err := io.ReadAll(handle)
	if err != nil {
		return false, err
	}
	if !utf8.Valid(data) || strings.ContainsRune(string(data), '\x00') {
		return false, fmt.Errorf("%s is not a UTF-8 text file", file.path)
	}
	text := strings.ReplaceAll(strings.ReplaceAll(string(data), "\r\n", "\n"), "\r", "\n")
	changed := file.info == nil || text != file.text
	file.parentInfo, file.info, file.text = parent, opened, text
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
		} else if errors.Is(err, errFileChangedDuringOpen) {
			pending, due = true, time.Now().Add(2*interval)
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
					case errors.Is(readErr, errFileChangedDuringOpen):
						due = time.Now().Add(2 * interval)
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
