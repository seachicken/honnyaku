package codex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var codexThreadID = regexp.MustCompile(`^[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// A separate App Server reports other clients' threads as notLoaded even
// while they are running. Open writer handles identify the live sessions,
// including an interactive Codex that is waiting for the user's next prompt.
func ActiveSessionIDs(ctx context.Context) (map[string]bool, error) {
	root := os.Getenv("CODEX_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		root = filepath.Join(home, ".codex")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "lsof", "-nP", "-c", "codex", "-F", "fan")
	var stderr bytes.Buffer
	command.Stderr = &stderr
	data, err := command.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		// lsof returns 1 when no matching process has an open file.
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || strings.TrimSpace(stderr.String()) != "" || len(data) != 0 {
			return nil, fmt.Errorf("detect running Codex sessions (lsof): %w", err)
		}
	}
	return parseActiveSessions(string(data), root), nil
}

func parseActiveSessions(output, root string) map[string]bool {
	active := make(map[string]bool)
	access := ""
	for _, line := range strings.Split(output, "\n") {
		if len(line) == 0 {
			continue
		}
		switch line[0] {
		case 'p', 'f':
			access = ""
		case 'a':
			access = line[1:]
		case 'n':
			if access != "u" && access != "w" {
				continue
			}
			relative, err := filepath.Rel(root, line[1:])
			if err != nil {
				continue
			}
			name := filepath.Base(relative)
			id := ""
			switch {
			case filepath.Dir(relative) == "thread-writer-locks" && strings.HasSuffix(name, ".lock"):
				id = strings.TrimSuffix(name, ".lock")
			case strings.HasPrefix(relative, "sessions"+string(filepath.Separator)) && strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl"):
				stem := strings.TrimSuffix(name, ".jsonl")
				if len(stem) >= 36 {
					id = stem[len(stem)-36:]
				}
			}
			if codexThreadID.MatchString(id) {
				active[strings.ToLower(id)] = true
			}
		}
	}
	return active
}
