package tui

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/seachicken/honnyaku/internal/translation"
)

const maxCLICacheBytes = 4 * 1024 * 1024

// CLI translations are stored separately from the editor cache and shared
// configuration. Each cached translation has its own atomically written file.
type cliCache struct {
	directory string
	memory    map[string]string
	stderr    io.Writer
	warned    bool
	refresh   bool
}

func cliCacheRoot() (string, error) {
	root := os.Getenv("XDG_CACHE_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, ".cache")
	}
	return filepath.Join(root, "honnyaku"), nil
}

func newCLICache(kind, identity string, stderr io.Writer) *cliCache {
	cache := &cliCache{memory: make(map[string]string), stderr: stderr}
	root, err := cliCacheRoot()
	if err != nil {
		cache.warn(err)
		return cache
	}
	cache.directory = filepath.Join(root, kind, fmt.Sprintf("%x", sha256.Sum256([]byte(identity))))
	return cache
}

func cliCacheKey(source, target, model, instructions string) string {
	// Include the effective language, model, and instructions so a changed
	// translation configuration cannot reuse an incompatible result.
	key, _ := json.Marshal([]string{source, target, model, translation.Prompt(target), instructions})
	return fmt.Sprintf("%x", sha256.Sum256(key))
}

func (c *cliCache) lookup(key string) (string, bool) {
	if text, ok := c.memory[key]; ok {
		return text, true
	}
	if c.refresh || c.directory == "" {
		return "", false
	}
	path := filepath.Join(c.directory, key+".txt")
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	if err != nil {
		c.warn(err)
		return "", false
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxCLICacheBytes+1))
	if err != nil {
		c.warn(err)
		return "", false
	}
	if len(data) == 0 || len(data) > maxCLICacheBytes || !utf8.Valid(data) {
		return "", false
	}
	text := string(data)
	c.memory[key] = text
	now := time.Now()
	_ = os.Chtimes(path, now, now)
	return text, true
}

func (c *cliCache) remember(key, text string) {
	c.memory[key] = text
	if c.directory == "" || len(text) == 0 || len(text) > maxCLICacheBytes {
		return
	}
	if err := c.write(key, text); err != nil {
		c.warn(err)
		return
	}
	if err := c.prune(); err != nil {
		c.warn(err)
	}
}

func (c *cliCache) write(key, text string) error {
	if err := os.MkdirAll(c.directory, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(c.directory, ".translation-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(text)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), filepath.Join(c.directory, key+".txt"))
}

func (c *cliCache) prune() error {
	entries, err := os.ReadDir(c.directory)
	if err != nil {
		return err
	}
	var files []os.FileInfo
	var total int64
	for _, entry := range entries {
		if len(entry.Name()) != sha256.Size*2+4 || !strings.HasSuffix(entry.Name(), ".txt") {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue // another process already evicted this file
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		files = append(files, info)
		total += info.Size()
	}
	if total <= maxCLICacheBytes {
		return nil
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().Before(files[j].ModTime()) })
	for _, file := range files {
		if total <= maxCLICacheBytes {
			break
		}
		if err := os.Remove(filepath.Join(c.directory, file.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		total -= file.Size()
	}
	return nil
}

func (c *cliCache) warn(err error) {
	if !c.warned && c.stderr != nil {
		fmt.Fprintf(c.stderr, "Honnyaku cache: %v\n", err)
		c.warned = true
	}
}
