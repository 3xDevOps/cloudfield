package watch

import (
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A saved link is given in the repository's own form, also when a read
// within the reuse window returns the saved snapshot whole or copies it to
// read only the required checks.
func TestSavedSnapshotLinksHaveTheRepositorysForm(t *testing.T) {
	p := newPRHarness(t)
	prs, err := NewPRs(PRConfig{GitHub: github.New(p.homes), Store: p.db, Bus: p.bus, Now: p.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		requiredRead bool
	}{{"returned whole", true}, {"copied for the required checks", false}} {
		saved := github.Snapshot{Repo: "acme/app", Number: 7, State: "open", HeadSHA: "1111111111111111111111111111111111111111", RequiredRead: tc.requiredRead,
			URL:       "https://github.example/acme/app/pull/7",
			CheckRuns: []github.CheckRun{{ID: 1, Name: "build", Status: "completed", Conclusion: "success", URL: "https://github.example/acme/app/runs/1"}},
			Statuses:  []github.CommitStatus{{ID: 2, Context: "deploy", State: "success", TargetURL: "http://ci.example.test/deploy/1"}}}
		data, err := json.Marshal(saved)
		if err != nil {
			t.Fatal(err)
		}
		if err = p.db.SaveWatchPRSnapshot(p.ctx, &store.WatchPRSnapshot{MemberID: p.ada.ID, Repo: "acme/app", Number: 7, Snapshot: data, CheckedAt: p.clock.now()}); err != nil {
			t.Fatal(err)
		}
		snap, err := prs.Snapshot(p.ctx, p.ada.ID, "acme/app", 7, true, false)
		if err != nil || !snap.Reused {
			t.Fatalf("%s: read = reused %v, %v; want the saved snapshot", tc.name, snap.Reused, err)
		}
		if snap.URL != "https://github.com/acme/app/pull/7" || len(snap.CheckRuns) != 1 || snap.CheckRuns[0].URL != "" || len(snap.Statuses) != 1 || snap.Statuses[0].TargetURL != "" {
			t.Fatalf("%s: links = %q %+v %+v", tc.name, snap.URL, snap.CheckRuns, snap.Statuses)
		}
	}
}
