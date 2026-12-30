package tui

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Keep locks separate from cache eviction. An open OS lock is released when
// the process exits, including after a crash. Never unlink a lock file: another
// process may already have opened its inode.
func sessionLockPath(id string) (string, error) {
	root, err := cliCacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "locks", fmt.Sprintf("%x.watch.lock", sha256.Sum256([]byte(strings.ToLower(id))))), nil
}

// A shared watch lock indicates that at least one TUI is monitoring the
// session. It does not prevent another TUI from opening the same session.
func acquireSessionLock(ctx context.Context, id string) (*os.File, error) {
	path, err := sessionLockPath(id)
	if err != nil {
		return nil, err
	}
	return acquireFileLock(ctx, path, false)
}

// Serialize cache misses only for the same session, effective language and
// model. Other targets can translate independently.
func acquireSessionTranslationLock(ctx context.Context, id, target, model string) (*os.File, error) {
	root, err := cliCacheRoot()
	if err != nil {
		return nil, err
	}
	key := cliCacheKey(strings.ToLower(id), target, model, sessionTranslationInstructions)
	return acquireFileLock(ctx, filepath.Join(root, "locks", key+".translate.lock"), true)
}

func acquireFileLock(ctx context.Context, path string, exclusive bool) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			file.Close()
			return nil, err
		}
		locked, err := tryFileLock(file, exclusive)
		if err != nil {
			file.Close()
			return nil, err
		}
		if locked {
			return file, nil
		}
		select {
		case <-ctx.Done():
			file.Close()
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func sessionLockHeld(id string) (bool, error) {
	path, err := sessionLockPath(id)
	if err != nil {
		return false, err
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0600)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	locked, err := tryFileLock(file, true)
	return !locked, err
}

func sessionWatchStatus(id string) string {
	watching, err := sessionLockHeld(id)
	if err != nil {
		return "Unknown"
	}
	if !watching {
		return "Active"
	}
	return "Watching"
}
