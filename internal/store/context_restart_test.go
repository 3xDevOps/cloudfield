package store

import (
	"context"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A start whose assistant-sandbox and assistant-wake are as at the last
// start, or at their defaults (both off) when no start recorded them,
// lowers no open context: each keeps its level and trees. A first start
// with either on lowers every open context, and a start that cannot read
// the last options fails.
func TestAPlainRestartLowersNoOpenContext(t *testing.T) {
	t.Parallel()
	own := contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{"run-a"}, Method: "run.get"}
	cases := []struct {
		name string
		// last is the options of the start before, nil for none since the
		// migration.
		last          *[2]bool
		sandbox, wake bool
		lowered       bool
	}{
		{name: "restart with both on", last: &[2]bool{true, true}, sandbox: true, wake: true},
		{name: "restart with both off", last: &[2]bool{false, false}},
		{name: "first start after the migration with both off"},
		{name: "first start after the migration with sandbox on", sandbox: true, lowered: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := openTestDB(t)
			ctx := context.Background()
			m := mustCreateMember(t, db)
			if tc.last != nil {
				if err := db.AssistantOptionsAtStart(ctx, tc.last[0], tc.last[1]); err != nil {
					t.Fatal(err)
				}
			}
			ref := conversationRef(m.ID, 1)
			if err := db.Open(ctx, ref, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Lower(ctx, ref, own); err != nil {
				t.Fatal(err)
			}
			if err := db.AssistantOptionsAtStart(ctx, tc.sandbox, tc.wake); err != nil {
				t.Fatal(err)
			}
			st, err := db.Current(ctx, ref)
			if err != nil {
				t.Fatal(err)
			}
			kept := st.Level == contextlevel.Own && slices.Equal(st.Trees, own.Trees)
			if kept == tc.lowered || tc.lowered && st.Level != contextlevel.Outside {
				t.Fatalf("context after the start = %+v; want lowered to outside %v", st, tc.lowered)
			}
		})
	}
	t.Run("failed read of the last options", func(t *testing.T) {
		t.Parallel()
		db := openTestDB(t)
		ctx := context.Background()
		m := mustCreateMember(t, db)
		ref := conversationRef(m.ID, 1)
		if err := db.Open(ctx, ref, own); err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.ExecContext(ctx, `DROP TABLE assistant_context_options`); err != nil {
			t.Fatal(err)
		}
		if err := db.AssistantOptionsAtStart(ctx, false, false); err == nil {
			t.Fatal("a start that cannot read the last options succeeded")
		}
	})
}
