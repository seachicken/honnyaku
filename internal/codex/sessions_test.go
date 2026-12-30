package codex

import (
	"context"
	"slices"
	"testing"
)

func TestRecentSessionsListsOnlyActiveSessions(t *testing.T) {
	sessions, err := RecentSessions(context.Background(), func(_ context.Context, input Input) (string, error) {
		if !input.ListThreads || input.ThreadCWD != "/project" || !slices.Equal(input.ThreadIDs, []string{"helper", "thread-a"}) {
			t.Fatalf("wrong session query: %+v", input)
		}
		input.OnThreads([]Session{{ID: "thread-a", Name: "Example", Cwd: "/project"}, {ID: "helper", Ephemeral: true}, {ID: "closed"}})
		return "", nil
	}, "/project", map[string]bool{"thread-a": true, "helper": true})
	if err != nil || len(sessions) != 1 || sessions[0].ID != "thread-a" {
		t.Fatalf("sessions=%v err=%v", sessions, err)
	}
	sessions, err = RecentSessions(context.Background(), func(context.Context, Input) (string, error) {
		t.Fatal("empty active sessions must not start App Server")
		return "", nil
	}, "/project", nil)
	if err != nil || len(sessions) != 0 {
		t.Fatalf("empty sessions=%v err=%v", sessions, err)
	}
}
