package scheduler

import (
	"bytes"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
func newMembersEnv(t *testing.T, mutate ...func(*Config)) (*testEnv, *saveRuntime, domain.MemberID, func(run domain.RunID, size int64)) {
	t.Helper()
	var rt *savedDiskRuntime
	e, _, sr := newSaveEnv(t, false, append([]func(*Config){func(cfg *Config) {
		sr := cfg.Runtime.(*saveRuntime)
		rt = &savedDiskRuntime{saveRuntime: sr, disks: &diskRuntime{acpRuntime: sr.acpRuntime, use: map[runtime.ID]int64{}, held: map[runtime.ID]bool{}}}
		cfg.Runtime = rt
	}}, mutate...)...)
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

// launchedBy launches a session as member and waits for its first turn.
func launchedBy(t *testing.T, e *testEnv, member domain.MemberID) domain.RunID {
	t.Helper()
	run, err := e.sched.Launch(t.Context(), e.ws.ID, member, member, "say pong", "fake", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, run.ID)
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	return run.ID
}

// asleepBy launches a session as member and puts it to sleep.
func asleepBy(t *testing.T, e *testEnv, member domain.MemberID) domain.RunID {
	t.Helper()
	run := launchedBy(t, e, member)
	e.sleepRun(t, run)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	entry.lifecycleMu.Lock()
	entry.lifecycleMu.Unlock() //nolint:staticcheck // only waits for the holder
	return run
}

// A pass that must release a sandbox takes one of the member using the most
// disk, not the largest single sandbox, asleep longest, of a member below
// the average use, whose saved memory it keeps too.
func TestTheHostSweepReleasesASandboxOfTheMemberUsingTheMostDisk(t *testing.T) {
	t.Parallel()
	e, sr, b, measure := newMembersEnv(t)
	other := asleepBy(t, e, b)
	heavy := []domain.RunID{e.asleepACP(t), e.asleepACP(t), e.asleepACP(t)}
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
	other, first, second := asleepBy(t, e, b), e.asleepACP(t), e.asleepACP(t)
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
	awake := heldAwake(t, e, e.member.ID)
	other := asleepBy(t, e, b)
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
	first, other := e.asleepACP(t), asleepBy(t, e, b)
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

// A marked sandbox that a wake holds still answers its shortage: a pass
// meanwhile marks no other.
func TestTheHostSweepMarksOneSandboxForAShortageWhileTheMarkedOneWakes(t *testing.T) {
	t.Parallel()
	e, _, b, measure := newMembersEnv(t)
	first, other := e.asleepACP(t), asleepBy(t, e, b)
	measure(first, 12<<30)
	measure(other, 10<<30)
	var free atomic.Uint64
	free.Store(512 << 20)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	e.sched.mu.Lock()
	entry := e.sched.runs[first]
	entry.waking = make(chan struct{})
	e.sched.mu.Unlock()
	t.Cleanup(func() {
		e.sched.mu.Lock()
		entry.waking = nil
		e.sched.mu.Unlock()
	})
	measure(other, 20<<30)
	e.sched.reclaimDisk(t.Context(), "")
	if due := releasesDue(e.sched); !maps.Equal(due, map[domain.RunID]bool{first: true}) {
		t.Fatalf("sandboxes due %v, want only %s", due, first)
	}
}

// A session handed to another member counts toward the member who launched
// it: the receiving member's own sleeping session is not taken while the
// launching member uses the most.
func TestTheHostSweepCountsASessionTowardTheMemberWhoLaunchedIt(t *testing.T) {
	t.Parallel()
	e, sr, b, measure := newMembersEnv(t)
	handed, own := e.asleepACP(t), asleepBy(t, e, b)
	if err := e.db.TransferRunWithHandoff(t.Context(), &store.HandoffOutbox{
		ID: "handoff-" + string(handed), WorkspaceID: e.ws.ID, RunID: handed, ActorID: e.member.ID,
		FromMemberID: e.member.ID, ToMemberID: b,
		EvidenceState: store.HandoffEvidencePending, PublicationState: store.HandoffPublicationPending,
	}); err != nil {
		t.Fatal(err)
	}
	measure(handed, 9<<30)
	measure(own, 2<<30)
	var free atomic.Uint64
	free.Store(512 << 20)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	if due := releasesDue(e.sched); !maps.Equal(due, map[domain.RunID]bool{handed: true}) || !sr.isSaved(e.cid(t, own)) {
		t.Fatalf("sandboxes due %v, the receiving member's memory saved %t; want it kept and only %s due", due, sr.isSaved(e.cid(t, own)), handed)
	}
}

// A change of use that moves only an awake session above or below the
// average does not run a spent pass again; one that lets a pass take a
// sleeping session does.
func TestTheHostSweepRunsAgainOnlyForAChangeItCanTake(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	e, _, b, measure := newMembersEnv(t)
	c := &domain.Member{DisplayName: "Cy", PublicKey: testPublicKey(t), Color: "#4363d8", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	most, middle := heldAwake(t, e, e.member.ID), heldAwake(t, e, b)
	asleep := asleepBy(t, e, c.ID)
	measure(most, 14<<30)
	measure(middle, 10<<30)
	measure(asleep, 6<<30)
	var free atomic.Uint64
	free.Store(512 << 20)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	for _, size := range []int64{10<<30 - 4096, 10 << 30, 10<<30 - 4096} {
		measure(middle, size)
		e.sched.reclaimDisk(t.Context(), "")
	}
	if n := strings.Count(logs.String(), "left the sandboxes of members below the average use alone"); n != 1 {
		t.Fatalf("the pass ran %d times, want once:\n%s", n, logs.String())
	}
	measure(asleep, 12<<30)
	e.sched.reclaimDisk(t.Context(), "")
	if due := releasesDue(e.sched); !maps.Equal(due, map[domain.RunID]bool{asleep: true}) {
		t.Fatalf("sandboxes due %v, want only %s", due, asleep)
	}
}

// heldAwake launches a session as member and keeps it awake.
func heldAwake(t *testing.T, e *testEnv, member domain.MemberID) domain.RunID {
	t.Helper()
	awake := launchedBy(t, e, member)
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
	awake := heldAwake(t, e, e.member.ID)
	other := asleepBy(t, e, b)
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
	awake := heldAwake(t, e, e.member.ID)
	other := asleepBy(t, e, b)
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
