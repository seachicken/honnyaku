package codex

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseActiveSessions(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".codex")
	writer := "01234567-1234-1234-1234-012345678901"
	rollout := "12345678-1234-1234-1234-123456789012"
	reader := "23456789-1234-1234-1234-234567890123"
	other := "34567890-1234-1234-1234-345678901234"
	data := fmt.Sprintf("p10\nf4\nau\nn%s\nf5\naw\nn%s\nf6\nar\nn%s\nf7\nau\nn%s\nf8\nau\nn%s\n",
		filepath.Join(root, "thread-writer-locks", writer+".lock"),
		filepath.Join(root, "sessions", "2026", "12", "30", "rollout-2026-12-30T10-00-00-"+rollout+".jsonl"),
		filepath.Join(root, "thread-writer-locks", reader+".lock"),
		filepath.Join(root+"-other", "thread-writer-locks", other+".lock"),
		filepath.Join(root, "thread-writer-locks", ".coordination.lock"))
	active := parseActiveSessions(strings.ReplaceAll(data, "\r\n", "\n"), root)
	if len(active) != 2 || !active[writer] || !active[rollout] || active[reader] || active[other] {
		t.Fatalf("active = %v", active)
	}
}
