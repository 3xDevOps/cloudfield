package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/shadow"
)

// A recommend takes its question out of the agreement record, whether the
// Assistant's earlier pick was hidden or not: the person read a
// recommendation before answering.
func TestRecommendLeavesTheAgreementRecord(t *testing.T) {
	t.Parallel()
	f := newPickFixture(t)
	ctx := context.Background()
	at := time.Now().UTC()
	for i, c := range []struct {
		hidden, recommend bool
		want              string
	}{{true, true, "none"}, {false, true, "none"}, {true, false, "same"}} {
		key := f.question(t)
		f.record(t, key, "opt-a", 1, c.hidden)
		if c.recommend {
			id := strings.TrimPrefix(key, "question:")
			r := PresentRequest{MemberID: f.m.ID, WorkspaceID: string(f.run.WorkspaceID), Kind: "recommend", Key: "rec-" + id,
				PayloadHash: "hash-" + id, Subject: "{}", Reason: "The migration is reversible.",
				Body:  `{"question":"` + id + `","version":1,"option":"opt-a"}`,
				State: "shown", Origin: "conversation", ContextLevel: "outside", CreatedAt: at, QuestionID: id}
			if err := f.db.AddPresentRequest(ctx, &r); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.db.RevealPick(ctx, f.m.ID, key, shadow.Close{As: "answered", Answer: "opt-a", Actor: shadow.ActorPerson, Version: 1, At: at}); err != nil {
			t.Fatal(err)
		}
		if got := f.column(t, "agreement", key); got != c.want {
			t.Errorf("case %d (hidden %v, recommend %v): agreement %q, want %q", i, c.hidden, c.recommend, got, c.want)
		}
	}

	recs, err := f.db.Recommendations(ctx, f.m.ID, []string{"q-none"})
	if err != nil || len(recs) != 0 {
		t.Fatalf("recommendations of a question never recommended = %v, %v", recs, err)
	}
}
