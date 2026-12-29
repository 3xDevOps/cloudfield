package workercheck

import (
	"fmt"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// A worker that starts again on its journal holds each team as it did:
// every assignment, also of a team with no session here, and each
// session's generations under the team that made them.
func TestAssignmentsAndGenerationsSurviveAReopen(t *testing.T) {
	a := newVectorWorld(t, "w1")
	b, idle := a, a
	b.team, idle.team = "tmnopqrstuvwx", "tnopqrstuvwxy"
	w := a.open()
	n := 0
	create := func(v vectorWorld, l *Link, session string, generation int64) (Created, error) {
		t.Helper()
		n++
		r := vectorAsk(session, "standard")
		made, _ := v.made(UnderOrder, 4, r, generation, n)
		return w.CreateUnderOrder(l, made, r, vectorNow)
	}
	must := func(v vectorWorld, l *Link, session string, generation int64) Admission {
		t.Helper()
		made, err := create(v, l, session, generation)
		if err != nil || made.Repeat {
			t.Fatalf("%s of %s at generation %d: %+v, %v", session, v.team, generation, made, err)
		}
		return made.Admission
	}
	standing := func(what string, l *Link, want ...string) {
		t.Helper()
		records, err := w.List(l)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range records {
			got = append(got, fmt.Sprintf("%s/%s@%d", r.Team, r.Session, r.Generation))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}

	for _, v := range []vectorWorld{idle, b, a} {
		v.serve(w)
	}
	la, lb := a.link(w), b.link(w)
	replaced := must(a, la, "s1", 3)
	must(a, la, "s1", 5)
	must(a, la, "s2", 1)
	must(b, lb, "s1", 2)
	must(b, lb, "s3", 4)
	if err := w.Destroy(lb, "s3", 4); err != nil {
		t.Fatal(err)
	}

	w = a.open()
	la, lb = a.link(w), b.link(w)
	li := idle.link(w)
	teams := []teamkey.Key{teamkey.Key(a.team), teamkey.Key(b.team), teamkey.Key(idle.team)}
	if got := w.AssignedTeams(); !slices.Equal(got, teams) {
		t.Errorf("assigned teams %v, want %v", got, teams)
	}
	if got := w.Teams(); !slices.Equal(got, []string{a.team, b.team}) {
		t.Errorf("teams with a session %v, want %v", got, []string{a.team, b.team})
	}
	standing("the first team", la, a.team+"/s1@5", a.team+"/s2@1")
	standing("the second team", lb, b.team+"/s1@2")
	standing("the team with no session", li)
	for session, generation := range map[string]int64{"s1": 5, "s2": 1} {
		if rec, err := w.VM(la, session); err != nil || rec.Team != a.team || rec.Generation != generation {
			t.Errorf("%s of the first team: %+v, %v, want generation %d", session, rec, err, generation)
		}
	}
	_, err := w.VM(lb, "s2")
	wantRefusal(t, "the first team's session on the second team's link", err, ErrNoSuchSession)
	_, err = w.VM(li, "s1")
	wantRefusal(t, "a session on the link of the team with none", err, ErrNoSuchSession)

	got, err := w.Admitted(la, "s1", 3)
	wantAdmission(t, "the replaced generation of the first team", got, err, replaced)
	_, err = w.Admitted(lb, "s1", 3)
	wantRefusal(t, "that generation on the second team's link", err, ErrNoSuchSession)

	// Each session's floor is its own team's.
	_, err = create(a, la, "s1", 5)
	wantRefusal(t, "the first team's s1 at the generation that stands", err, ErrGrant)
	_, err = create(b, lb, "s3", 4)
	wantRefusal(t, "the second team's s3 at the generation that ended", err, ErrGrant)
	must(b, lb, "s1", 3)
	must(b, lb, "s3", 5)
	must(idle, li, "s1", 1)
	standing("the first team after the others created", la, a.team+"/s1@5", a.team+"/s2@1")
	standing("the second team after its creates", lb, b.team+"/s1@3", b.team+"/s3@5")
	standing("the team that had no session", li, idle.team+"/s1@1")
}
