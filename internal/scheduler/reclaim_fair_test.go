package scheduler

import (
	"bytes"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func TestFairOrderTakesFromTheMemberUsingTheMostFirst(t *testing.T) {
	t.Parallel()
	given := []domain.RunID{"c1", "b1", "a1", "b2", "a2"}
	for _, tc := range []struct {
		name    string
		rank    map[domain.RunID]int64
		want    []string
		skipped bool
	}{
		{"no measure", nil, []string{"c1", "b1", "a1", "b2", "a2"}, false},
		{"equal use", map[domain.RunID]int64{"a1": 4, "a2": 4, "b1": 4, "b2": 4, "c1": 4}, []string{"c1", "b1", "a1", "b2", "a2"}, false},
		{"below the average left alone", map[domain.RunID]int64{"a1": 6, "a2": 6, "b1": 4, "b2": 4, "c1": -1}, []string{"a1", "a2", "b1", "b2"}, true},
		{"unmeasured after the measured", map[domain.RunID]int64{"a1": 6, "b2": 6, "c1": -1}, []string{"a1", "b2", "b1", "a2"}, true},
	} {
		fair, skipped := fairOrder(given, func(r domain.RunID) domain.RunID { return r }, tc.rank)
		var got []string
		for _, r := range fair {
			got = append(got, string(r))
		}
		if !slices.Equal(got, tc.want) || skipped != tc.skipped {
			t.Errorf("%s: got %v skipped %t, want %v skipped %t", tc.name, got, skipped, tc.want, tc.skipped)
		}
	}
}

// newMembersEnv returns a second member, and gives sessions sandbox sizes
// as the disk guard measures them.
func newMembersEnv(t *testing.T) (*testEnv, *saveRuntime, domain.MemberID, func(run domain.RunID, size int64)) {
	t.Helper()
	var rt *savedDiskRuntime
	e, _, sr := newSaveEnv(t, false, func(cfg *Config) {
		sr := cfg.Runtime.(*saveRuntime)
		rt = &savedDiskRuntime{saveRuntime: sr, disks: &diskRuntime{acpRuntime: sr.acpRuntime, use: map[runtime.ID]int64{}, held: map[runtime.ID]bool{}}}
		cfg.Runtime = rt
	})
	other := &domain.Member{DisplayName: "Bo", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	measure := func(run domain.RunID, size int64) {
		rt.disks.mu.Lock()
		rt.disks.use[e.cid(t, run)] = size
		rt.disks.mu.Unlock()
		e.sched.vmDiskMu.Lock()
		e.sched.limitDisks(t.Context())
		e.sched.vmDiskMu.Unlock()
	}
	return e, sr, other.ID, measure
}

// handTo hands run's session to member, which keeps its sandbox and home.
func handTo(t *testing.T, e *testEnv, run domain.RunID, member domain.MemberID) {
	t.Helper()
	if err := e.db.TransferRunWithHandoff(t.Context(), &store.HandoffOutbox{
		ID: "handoff-" + string(run), WorkspaceID: e.ws.ID, RunID: run, ActorID: e.member.ID,
		FromMemberID: e.member.ID, ToMemberID: member,
		EvidenceState: store.HandoffEvidencePending, PublicationState: store.HandoffPublicationPending,
	}); err != nil {
		t.Fatal(err)
	}
}

// A pass that must release a sandbox takes one of the member using the most
// disk, not the largest single sandbox, asleep longest, of a member below
// the average use, whose saved memory it keeps too.
func TestTheHostSweepReleasesASandboxOfTheMemberUsingTheMostDisk(t *testing.T) {
	t.Parallel()
	e, sr, b, measure := newMembersEnv(t)
	other := e.asleepACP(t)
	heavy := []domain.RunID{e.asleepACP(t), e.asleepACP(t), e.asleepACP(t)}
	handTo(t, e, other, b)
	measure(other, 5<<30)
	for _, run := range heavy {
		measure(run, 3<<30)
	}
	var free atomic.Uint64
	free.Store(512 << 20)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	if due := releasesDue(e.sched); !maps.Equal(due, map[domain.RunID]bool{heavy[0]: true}) || !sr.isSaved(e.cid(t, other)) {
		t.Fatalf("sandboxes due %v, the other member's memory saved %t; want only %s due and the other member's memory kept",
			due, sr.isSaved(e.cid(t, other)), heavy[0])
	}
}

// Saved memory goes from the member using the most disk first, and the
// pass stops once that is enough, keeping the memory of a session asleep
// longer.
func TestTheHostSweepDropsSavedMemoryOfTheMemberUsingTheMostDiskFirst(t *testing.T) {
	t.Parallel()
	e, sr, b, measure := newMembersEnv(t)
	other, first, second := e.asleepACP(t), e.asleepACP(t), e.asleepACP(t)
	handTo(t, e, other, b)
	measure(other, 2<<30)
	measure(first, 3<<30)
	measure(second, 3<<30)
	firstCID := e.cid(t, first)
	e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
		free := uint64(80 << 30)
		if sr.isSaved(firstCID) {
			free = 512 << 20
		}
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: free}, nil
	}
	e.sched.reclaimDisk(t.Context(), "")
	if sr.isSaved(firstCID) || !sr.isSaved(e.cid(t, other)) || !sr.isSaved(e.cid(t, second)) || len(releasesDue(e.sched)) != 0 {
		t.Fatalf("saved: first %t, second %t, other member's %t, due %v; want only the first's memory dropped",
			sr.isSaved(firstCID), sr.isSaved(e.cid(t, second)), sr.isSaved(e.cid(t, other)), releasesDue(e.sched))
	}
}

// With nothing left to take from the member using the most disk, a member
// below the average use keeps their saved memory and sandbox, and the log
// says so once.
func TestTheHostSweepLeavesMembersBelowTheAverageUseAlone(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	e, sr, b, measure := newMembersEnv(t)
	awake := heldAwake(t, e)
	other := e.asleepACP(t)
	handTo(t, e, other, b)
	measure(awake, 9<<30)
	measure(other, 2<<30)
	var free atomic.Uint64
	free.Store(512 << 20)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	e.sched.reclaimDisk(t.Context(), "")
	if !sr.isSaved(e.cid(t, other)) || len(releasesDue(e.sched)) != 0 {
		t.Fatalf("the other member's memory saved %t, due %v; want it kept and nothing due", sr.isSaved(e.cid(t, other)), releasesDue(e.sched))
	}
	if n := strings.Count(logs.String(), "left the sandboxes of members below the average use alone"); n != 1 ||
		!strings.Contains(logs.String(), "heaviest_member="+string(e.member.ID)+" heaviest_use_bytes=9663676416") {
		t.Fatalf("the log says %d times that members below the average were left alone, want once naming %s:\n%s", n, e.member.ID, logs.String())
	}
}

// A sandbox marked for the shortage still asleep is that shortage's
// release: a later pass that finds another member using more marks none.
func TestTheHostSweepMarksOneSandboxForAShortage(t *testing.T) {
	t.Parallel()
	e, _, b, measure := newMembersEnv(t)
	first, other := e.asleepACP(t), e.asleepACP(t)
	handTo(t, e, other, b)
	measure(first, 12<<30)
	measure(other, 10<<30)
	var free atomic.Uint64
	free.Store(512 << 20)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	measure(first, 7<<30)
	e.sched.reclaimDisk(t.Context(), "")
	if due := releasesDue(e.sched); !maps.Equal(due, map[domain.RunID]bool{first: true}) {
		t.Fatalf("sandboxes due %v, want only %s", due, first)
	}
}

// heldAwake launches a session and keeps it awake.
func heldAwake(t *testing.T, e *testEnv) domain.RunID {
	t.Helper()
	awake := e.launchACP(t, "say pong").ID
	waitItems(t, e.sched, awake, "the task's turn", turnEnded("end_turn", 1))
	release, err := e.sched.HoldRunAwake(t.Context(), awake)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	return awake
}

// A sandbox the disk guard has not measured yet may go as before, whoever
// uses the most disk.
func TestTheHostSweepReleasesAnUnmeasuredSandbox(t *testing.T) {
	t.Parallel()
	e, sr, b, measure := newMembersEnv(t)
	awake := heldAwake(t, e)
	other := e.asleepACP(t)
	handTo(t, e, other, b)
	measure(awake, 9<<30)
	var free atomic.Uint64
	free.Store(512 << 20)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	if due := releasesDue(e.sched); !maps.Equal(due, map[domain.RunID]bool{other: true}) || sr.isSaved(e.cid(t, other)) {
		t.Fatalf("sandboxes due %v, the unmeasured sandbox's memory saved %t; want it dropped and only %s due", due, sr.isSaved(e.cid(t, other)), other)
	}
}

// A pass that found nothing to take runs again once a change of use makes
// another member's sandbox one it may take.
func TestTheHostSweepRunsAgainWhenAMemberFallsBelowTheAverage(t *testing.T) {
	t.Parallel()
	e, _, b, measure := newMembersEnv(t)
	awake := heldAwake(t, e)
	other := e.asleepACP(t)
	handTo(t, e, other, b)
	measure(awake, 9<<30)
	measure(other, 8<<30)
	var free atomic.Uint64
	free.Store(512 << 20)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	if due := releasesDue(e.sched); len(due) != 0 {
		t.Fatalf("sandboxes due %v with the other member below the average, want none", due)
	}
	measure(awake, 7<<30)
	e.sched.reclaimDisk(t.Context(), "")
	if due := releasesDue(e.sched); !maps.Equal(due, map[domain.RunID]bool{other: true}) {
		t.Fatalf("sandboxes due %v, want only %s", due, other)
	}
}
