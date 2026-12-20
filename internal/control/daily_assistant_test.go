package control

import (
	"errors"
	"testing"
)

var assistantOf = Principal{Kind: PrincipalAssistant, MemberID: "member"}

// TestAssistantPrincipalNeverTakesHeldSurface: the Assistant takes only a
// free surface; one a person or the session's agent holds, connected or
// in its reconnect window, refuses it.
func TestAssistantPrincipalNeverTakesHeldSurface(t *testing.T) {
	surface := Surface{Kind: SurfaceTerminal, ID: "shell", Incarnation: "one"}
	for name, holder := range map[string]Principal{
		"the member":   {Kind: PrincipalMember, MemberID: "member"},
		"a teammate":   {Kind: PrincipalMember, MemberID: "other"},
		"the agent":    {Kind: PrincipalRunAgent, RunID: "run"},
		"an Assistant": {Kind: PrincipalAssistant, MemberID: "other"},
	} {
		s := New(Config{})
		held := acquireTestSurface(t, s, "run", surface, holder, "holder")
		if _, _, err := s.AcquireSurface("run", surface, assistantOf, "card", false, 0, allowSurface); !errors.Is(err, ErrOccupied) {
			t.Errorf("Assistant took a surface %s holds: %v", name, err)
		}
		s.DisconnectSurface("run", surface, holder, "holder", held.Generation)
		if _, _, err := s.AcquireSurface("run", surface, assistantOf, "card", false, 0, allowSurface); !errors.Is(err, ErrOccupied) {
			t.Errorf("Assistant took a surface %s holds in its reconnect window: %v", name, err)
		}
	}
	s := New(Config{})
	lease, _, err := s.AcquireSurface("run", surface, assistantOf, "card", false, 0, allowSurface)
	if err != nil || lease.Principal != assistantOf {
		t.Fatalf("Assistant on a free surface = %+v, %v", lease, err)
	}
	if err := s.AdmitSurface("run", surface, assistantOf, "card", lease.Generation, allowSurface); err != nil {
		t.Fatalf("Assistant's own step = %v", err)
	}
	for name, p := range map[string]Principal{
		"no member":  {Kind: PrincipalAssistant},
		"with a run": {Kind: PrincipalAssistant, MemberID: "member", RunID: "run"},
	} {
		if _, _, err := New(Config{}).AcquireSurface("run", surface, p, "card", false, 0, allowSurface); !errors.Is(err, ErrInvalid) {
			t.Errorf("Assistant principal with %s = %v, want invalid", name, err)
		}
	}
}

// TestAssistantPrincipalCannotForce: a forced takeover by the Assistant is
// refused before anything is read, held or free.
func TestAssistantPrincipalCannotForce(t *testing.T) {
	surface := Surface{Kind: SurfaceTerminal, ID: "shell", Incarnation: "one"}
	s := New(Config{})
	called := false
	if _, _, err := s.AcquireSurface("run", surface, assistantOf, "card", true, 0, func() error { called = true; return nil }); !errors.Is(err, ErrAssistantTakeover) || called {
		t.Fatalf("forced Assistant on a free surface = %v, authorize called %v", err, called)
	}
	human := Principal{Kind: PrincipalMember, MemberID: "member"}
	held := acquireTestSurface(t, s, "run", surface, human, "tab")
	if _, _, err := s.AcquireSurface("run", surface, assistantOf, "card", true, held.Generation, allowSurface); !errors.Is(err, ErrAssistantTakeover) {
		t.Fatalf("forced Assistant over a person = %v", err)
	}
	if err := s.AdmitSurface("run", surface, human, "tab", held.Generation, allowSurface); err != nil {
		t.Fatalf("person fenced by a refused Assistant takeover: %v", err)
	}
}

// TestAssistantLeaseEndsOnTime: an Assistant lease ends AssistantLeaseMax
// after it was taken, connected or not, and a person then takes the
// surface without a takeover.
func TestAssistantLeaseEndsOnTime(t *testing.T) {
	clock := newTestClock()
	s := New(Config{Now: clock.Now})
	surface := Surface{Kind: SurfaceBrowser, ID: "browser", Incarnation: "context"}
	lease := acquireTestSurface(t, s, "run", surface, assistantOf, "card")
	if !lease.ExpiresAt.Equal(clock.Now().Add(AssistantLeaseMax)) || !lease.Connected {
		t.Fatalf("Assistant lease = %+v, want connected with a deadline at %v", lease, clock.Now().Add(AssistantLeaseMax))
	}
	clock.Advance(AssistantLeaseMax - 1)
	if err := s.AdmitSurface("run", surface, assistantOf, "card", lease.Generation, allowSurface); err != nil {
		t.Fatalf("step before the deadline = %v", err)
	}
	clock.Advance(1)
	if err := s.AdmitSurface("run", surface, assistantOf, "card", lease.Generation, allowSurface); !errors.Is(err, ErrStale) {
		t.Fatalf("step at the deadline = %v, want stale", err)
	}
	if _, ok := s.SurfaceStatus("run", surface); ok {
		t.Fatal("an Assistant lease past its deadline still holds the surface")
	}
	human := Principal{Kind: PrincipalMember, MemberID: "member"}
	if _, _, err := s.AcquireSurface("run", surface, human, "tab", false, 0, allowSurface); err != nil {
		t.Fatalf("person after the deadline = %v", err)
	}
}

// TestAssistantLeaseNotRestored: a restart ends an Assistant lease; the
// next process finds the surface free at a generation above it.
func TestAssistantLeaseNotRestored(t *testing.T) {
	clock := newTestClock()
	records := &surfaceRecords{leases: map[Surface]SurfaceLease{}}
	s := New(Config{Now: clock.Now, PersistSurface: records.persist})
	surface := Surface{Kind: SurfaceTerminal, ID: "shell", Incarnation: "one"}
	held := acquireTestSurface(t, s, "run", surface, assistantOf, "card")

	s = records.restart(t, clock)
	if status, ok := s.SurfaceStatus("run", surface); ok {
		t.Fatalf("restored Assistant lease = %+v", status)
	}
	if err := s.AdmitSurface("run", surface, assistantOf, "card", held.Generation, allowSurface); !errors.Is(err, ErrStale) {
		t.Fatalf("Assistant step after a restart = %v, want stale", err)
	}
	human := Principal{Kind: PrincipalMember, MemberID: "member"}
	next, _, err := s.AcquireSurface("run", surface, human, "tab", false, 0, allowSurface)
	if err != nil || next.Generation <= held.Generation {
		t.Fatalf("person after a restart = %+v, %v; want a generation above %d", next, err, held.Generation)
	}
}
