package workercheck

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

func TestSampleTeams(t *testing.T) {
	d := newDialer(t, &failingStore{})
	want := func(teams ...teamkey.Key) {
		t.Helper()
		if got := d.w.SampleTeams(); !slices.Equal(got, teams) {
			t.Fatalf("sample teams = %v, want %v", got, teams)
		}
	}
	b := d.assign(dialB, "b:1", 1, 1)
	d.assign(dialA, "a:1", 1, 1)
	want()
	for _, team := range []string{dialB, dialA} {
		if err := d.limits(team, 1); err != nil {
			t.Fatal(err)
		}
	}
	want(dialA, dialB)
	d.deny(1, DenyList{Teams: []string{dialA}})
	want(dialB)
	assigned(t, d.w, "a denied", dialA, dialB)
	d.resident(d.open(b))
	d.withdraw(dialB, 1, 2)
	want()
	d.deny(2, DenyList{})
	want(dialA)
	d.deny(3, DenyList{Workers: []string{"w"}})
	want()
	d.deny(4, DenyList{})
	d.restart()
	want(dialA)
	if _, _, err := d.w.OpenLink(d.cert(dialA, 2), host(dialA), t0); err != nil {
		t.Fatal(err)
	}
	want()
	d.assign(dialA, "a:1", 2, 2)
	want(dialA)
	delete(d.w.state.ServeRefs, dialA)
	want()
}
