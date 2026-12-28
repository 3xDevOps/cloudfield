package hostvm

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// Running is vm.Host's read of whether a VM runs: an error for a VM that
// is neither up nor stopped whole.
func (e *quarantiningEngine) Running(_ context.Context, key string) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	v := e.vms[key]
	switch {
	case v == nil:
		return false, fmt.Errorf("no VM %s: %w", key, runtime.ErrNotFound)
	case v.UnitActive && !v.Exited:
		return true, nil
	case !v.Exited || v.Saved:
		return false, fmt.Errorf("VM %s has not stopped", key)
	}
	return false, nil
}

// Running answers for the VM of exactly one generation of one team's
// session, with no link, and opens no team's journal to do so. A VM a
// quarantine has begun on is no longer read as stopped or running.
func TestRunningReadsOneGenerationOfOneTeamAndOpensNoJournal(t *testing.T) {
	f, e, _ := newQuarantineFixture(t)
	f.stopped(teamA)
	f.start(teamB, "image/b:1")
	ctx := t.Context()
	read := func(when string) {
		t.Helper()
		if running, err := f.teams.Running(ctx, teamA, "run-1", 1); err != nil || running {
			t.Fatalf("%s: the stopped VM: running %t, %v", when, running, err)
		}
		if running, err := f.teams.Running(ctx, teamB, "run-1", 1); err != nil || !running {
			t.Fatalf("%s: the running VM: running %t, %v", when, running, err)
		}
		for _, call := range []struct {
			why        string
			team       teamkey.Key
			run        string
			generation int64
		}{
			{"another generation", teamA, "run-1", 2},
			{"no generation", teamA, "run-1", 0},
			{"a session with no VM", teamA, "run-2", 1},
			{"a session that is a path", teamA, "../run-1", 1},
			{"a team that is none", "No/Team", "run-1", 1},
			{"a team with nothing here", "tcccccccccccc", "run-1", 1},
		} {
			if running, err := f.teams.Running(ctx, call.team, call.run, call.generation); err == nil {
				t.Fatalf("%s: %s was read as running %t", when, call.why, running)
			}
		}
	}
	read("with each team's journal open")

	// After a start no team has had a call: its files are read as they are.
	f.over(e, nil)
	read("after a start")
	f.teams.mu.Lock()
	opened := len(f.teams.of)
	f.teams.mu.Unlock()
	if opened != 0 {
		t.Fatalf("reading opened %d teams' journals", opened)
	}

	e.cutAtClaim = errors.New("the machine stopped")
	if err := f.teams.Quarantine(ctx, teamA, "run-1", 1, heldA); !errors.Is(err, e.cutAtClaim) {
		t.Fatalf("a quarantine cut short = %v", err)
	}
	if running, err := f.teams.Running(ctx, teamA, "run-1", 1); err == nil {
		t.Fatalf("a VM a quarantine began on was read as running %t", running)
	}
	if running, err := f.teams.Running(ctx, teamB, "run-1", 1); err != nil || !running {
		t.Fatalf("the other team's VM: running %t, %v", running, err)
	}
}
