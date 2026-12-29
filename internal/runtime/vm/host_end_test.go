package vm

import (
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// A session VM made with an end keeps it in its record and state, and its
// unit runs only for what is left until then. One made with none has no
// end, and no end that has passed makes a VM.
func TestHostCreatesASessionWithTheEndItIsGiven(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	ends := time.Now().Add(10 * time.Minute)
	if err := host.Create(EndingAt(t.Context(), ends), sessionSpec("run-a")); err != nil {
		t.Fatal(err)
	}
	if rec := mustLoad(t, h.engine, "run-a"); !rec.session() || !rec.EndsAt.Equal(ends) || rec.Lifetime != 0 {
		t.Errorf("the record is a session %t that ends %s, with the lifetime %s", rec.session(), rec.EndsAt, rec.Lifetime)
	}
	if state, err := host.State(t.Context(), "run-a"); err != nil || !state.EndsAt.Equal(ends) {
		t.Errorf("State = %+v, %v", state, err)
	}
	if err := host.Start(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if left := runtimeMax(t, h.units.last().properties); left <= 598*time.Second || left > 10*time.Minute {
		t.Errorf("the unit runs %s, want the time left until the end", left)
	}

	if err := host.Create(t.Context(), sessionSpec("run-b")); err != nil {
		t.Fatal(err)
	}
	if rec := mustLoad(t, h.engine, "run-b"); !rec.EndsAt.IsZero() {
		t.Errorf("a session made with no end ends %s", rec.EndsAt)
	}
	if err := host.Start(t.Context(), "run-b"); err != nil {
		t.Fatal(err)
	}
	for _, p := range h.units.last().properties {
		if strings.HasPrefix(p, "RuntimeMaxSec=") {
			t.Errorf("a session made with no end has the unit property %s", p)
		}
	}

	if err := host.Create(EndingAt(t.Context(), time.Now().Add(-time.Second)), sessionSpec("run-c")); err == nil {
		t.Error("a session whose end has passed was made")
	}
	if _, err := host.State(t.Context(), "run-c"); err == nil {
		t.Error("a session whose end has passed has a VM")
	}
}

// A host that keeps teams apart makes a team's sign-in as a VM of its own
// kind, which always has an end and carries no session's ID.
func TestHostCreatesATeamsSignInOnlyWithAnEnd(t *testing.T) {
	const name = "0123456789abcdefghijklmnopqrstuv"
	h := newTeamHarness(t)
	host := &Host{e: h.engine}
	key := "tabcdefghijkl-" + name
	spec := sessionSpec(key)
	delete(spec.Env, coordtransport.RunIDEnv)
	ends := time.Now().Add(10 * time.Minute)
	if err := host.Create(t.Context(), spec); err == nil {
		t.Error("a sign-in with no end was made")
	}
	if err := host.Create(EndingAt(t.Context(), ends), sessionSpec(key)); err == nil {
		t.Error("a sign-in with a session's ID was made")
	}
	alone := spec
	alone.CreationKey = name
	if err := host.Create(EndingAt(t.Context(), ends), alone); err == nil {
		t.Error("a sign-in of no team was made")
	}
	if err := host.Create(EndingAt(t.Context(), ends), spec); err != nil {
		t.Fatal(err)
	}
	if rec := mustLoad(t, h.engine, key); rec.Kind != vmkind.SignIn || rec.session() || !rec.EndsAt.Equal(ends) {
		t.Errorf("the record is of kind %q and ends %s", rec.Kind, rec.EndsAt)
	}
}
