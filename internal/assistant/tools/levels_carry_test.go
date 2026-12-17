package tools

import (
	"encoding/json"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/contextlevel"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A carried session's state and hold keep the level with the words the
// server picks; a member's name or a wake's error lowers it to outside.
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
		outside       bool
	}{
		{protocol.MethodRunGet, run, false},
		{protocol.MethodRunGet, locked, true},
		{protocol.MethodAttentionList, held, false},
		{protocol.MethodAttentionList, failed, true},
	} {
		got := lowered(t, tc.method, `{"run_id":"run-1"}`, json.RawMessage(tc.reply), nil)
		if (got == contextlevel.Outside) != tc.outside {
			t.Errorf("%s %s = %s; want outside %v", tc.method, tc.reply, got, tc.outside)
		}
	}
}
