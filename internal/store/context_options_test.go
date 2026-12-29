package store

import (
	"context"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
)

// Changing assistant-sandbox or assistant-wake across a start lowers every
// open context to outside; a start with both as before lowers nothing, and
// a New conversation after the change opens at its own start level.
func TestOptionChangeLowersOpenContexts(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	m := mustCreateMember(t, db)
	level := func(when string, gen int64, want contextlevel.Level) {
		t.Helper()
		st, err := db.Current(ctx, conversationRef(m.ID, gen))
		if err != nil || st.Level != want {
			t.Fatalf("%s: context %d = %+v, %v; want %s", when, gen, st, err, want)
		}
	}
	start := func(sandbox, wake bool) {
		t.Helper()
		if err := db.AssistantOptionsAtStart(ctx, sandbox, wake); err != nil {
			t.Fatal(err)
		}
	}
	start(true, false)
	if err := db.Open(ctx, conversationRef(m.ID, 1), contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	start(true, false)
	level("after a start with the same options", 1, contextlevel.Server)
	start(true, true)
	level("after assistant-wake was switched on", 1, contextlevel.Outside)

	if err := db.Open(ctx, conversationRef(m.ID, 2), contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	level("a New conversation after the change", 2, contextlevel.Server)
	start(false, true)
	level("after assistant-sandbox was switched off", 2, contextlevel.Outside)
	drops, err := db.Drops(ctx, conversationRef(m.ID, 2))
	if err != nil || len(drops) == 0 || drops[len(drops)-1].Method != "start" {
		t.Fatalf("drops %+v, %v; want the last named start", drops, err)
	}
}
