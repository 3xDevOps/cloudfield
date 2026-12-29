package tools

import (
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A carried session's state and hold keep the level with the words the
// server picks; who controls the session lowers it to team, as a member's
// name does, and a wake's error lowers it to outside.
func TestCarriedStateKeepsTheLevelUntilItHoldsFreeText(t *testing.T) {
	const (
		run = `{"run":{"id":"run-1","title_redacted":true,"branch_redacted":true,"carry":{"mode":"fallback",
			"reason":"a repository uses Git LFS","mark":"carried","version":2,"liftable":true,"subsessions":1}}}`
		locked = `{"run":{"id":"run-1","carry":{"mode":"confined","mark":"carried","version":2,
			"locked":"Ada controls this session now"}}}`
		held = `{"items":[{"kind":"permission","run_id":"run-1","request":{"carry":true,"carry_kind":"merge"},
			"hold":{"state":"released","waited":3,"why":"wake_failed"}}]}`
		failed = `{"items":[{"kind":"permission","run_id":"run-1","request":{"carry":true,"carry_kind":"merge"},
			"hold":{"state":"released","waited":3,"why":"wake_failed","error":"push rejected by remote"}}]}`
	)
	for _, tc := range []struct {
		method, reply string
		want          func(row contextlevel.Level) contextlevel.Level
	}{
		{protocol.MethodRunGet, run, func(row contextlevel.Level) contextlevel.Level { return row }},
		{protocol.MethodRunGet, locked, func(row contextlevel.Level) contextlevel.Level { return min(row, contextlevel.Team) }},
		{protocol.MethodAttentionList, held, func(row contextlevel.Level) contextlevel.Level { return row }},
		{protocol.MethodAttentionList, failed, func(contextlevel.Level) contextlevel.Level { return contextlevel.Outside }},
	} {
		row := lowered(t, tc.method, `{"run_id":"run-1"}`, json.RawMessage(`{}`), nil)
		if row == contextlevel.Outside {
			t.Fatalf("%s with an empty reply = outside; want its row's level", tc.method)
		}
		if got, want := lowered(t, tc.method, `{"run_id":"run-1"}`, json.RawMessage(tc.reply), nil), tc.want(row); got != want {
			t.Errorf("%s %s = %s; want %s", tc.method, tc.reply, got, want)
		}
	}
}
