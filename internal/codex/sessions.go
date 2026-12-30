package codex

import (
	"context"
	"sort"
	"strings"
	"time"
)

type Session struct {
	ID, Name, Preview, Cwd string
	Ephemeral              bool
	UpdatedAt              int64
}

func RecentSessions(ctx context.Context, run Agent, cwd string, active map[string]bool) ([]Session, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var sessions []Session
	read := func(ids []string) error {
		_, err := run(ctx, Input{ListThreads: true, ThreadCWD: cwd, ThreadIDs: ids, OnThreads: func(result []Session) {
			for _, session := range result {
				if !session.Ephemeral && session.ID != "" && active[strings.ToLower(session.ID)] {
					sessions = append(sessions, session)
				}
			}
		}})
		return err
	}
	ids := make([]string, 0, len(active))
	for id := range active {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for len(ids) > 0 {
		count := min(100, len(ids))
		if err := read(ids[:count]); err != nil {
			return nil, err
		}
		ids = ids[count:]
	}
	sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].UpdatedAt > sessions[j].UpdatedAt })
	return sessions, nil
}
