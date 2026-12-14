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
)

func TestFairOrderTakesFromTheMemberUsingTheMostFirst(t *testing.T) {
	t.Parallel()
	type candidate struct {
		member domain.MemberID
		name   string
	}
	given := []candidate{{"c", "c1"}, {"b", "b1"}, {"a", "a1"}, {"b", "b2"}, {"a", "a2"}}
	for _, tc := range []struct {
		name    string
		use     map[domain.MemberID]int64
		want    []string
		skipped bool
	}{
		{"no measure", nil, []string{"c1", "b1", "a1", "b2", "a2"}, false},
		{"equal use", map[domain.MemberID]int64{"a": 4, "b": 4, "c": 4}, []string{"c1", "b1", "a1", "b2", "a2"}, false},
		{"below the average left alone", map[domain.MemberID]int64{"a": 6, "b": 4, "c": 2}, []string{"a1", "a2", "b1", "b2"}, true},
		{"unmeasured member left alone", map[domain.MemberID]int64{"a": 6, "b": 6}, []string{"b1", "a1", "b2", "a2"}, true},
		{"one member", map[domain.MemberID]int64{"a": 1}, []string{"a1", "a2"}, true},
	} {
		fair, skipped := fairOrder(given, func(c candidate) domain.MemberID { return c.member }, tc.use)
		var got []string
		for _, c := range fair {
			got = append(got, c.name)
		}
		if !slices.Equal(got, tc.want) || skipped != tc.skipped {
			t.Errorf("%s: got %v skipped %t, want %v skipped %t", tc.name, got, skipped, tc.want, tc.skipped)
		}
	}
}

// newMembersEnv gives sessions sandbox sizes and members, as the disk
// guard measures them.
func newMembersEnv(t *testing.T) (*testEnv, *saveRuntime, func(run domain.RunID, member domain.MemberID, size int64)) {
	t.Helper()
	var rt *savedDiskRuntime
	e, _, sr := newSaveEnv(t, false, func(cfg *Config) {
		sr := cfg.Runtime.(*saveRuntime)
		rt = &savedDiskRuntime{saveRuntime: sr, disks: &diskRuntime{acpRuntime: sr.acpRuntime, use: map[runtime.ID]int64{}, held: map[runtime.ID]bool{}}}
		cfg.Runtime = rt
	})
	assign := func(run domain.RunID, member domain.MemberID, size int64) {
		rt.disks.mu.Lock()
		rt.disks.use[e.cid(t, run)] = size
		rt.disks.mu.Unlock()
		e.sched.mu.Lock()
		e.sched.runs[run].memberID = member
		e.sched.mu.Unlock()
		e.sched.vmDiskMu.Lock()
		e.sched.limitDisks(t.Context())
		e.sched.vmDiskMu.Unlock()
	}
	return e, sr, assign
}

// A pass that must release a sandbox takes one of the member using the most
// disk, not the largest single sandbox, asleep longest, of a member below
// the average use, whose saved memory it keeps too.
func TestTheHostSweepReleasesASandboxOfTheMemberUsingTheMostDisk(t *testing.T) {
	t.Parallel()
	e, sr, assign := newMembersEnv(t)
	other := e.asleepACP(t)
	heavy := []domain.RunID{e.asleepACP(t), e.asleepACP(t), e.asleepACP(t)}
	assign(other, "member-b", 5<<30)
	for _, run := range heavy {
		assign(run, e.member.ID, 3<<30)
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
	e, sr, assign := newMembersEnv(t)
	other, first, second := e.asleepACP(t), e.asleepACP(t), e.asleepACP(t)
	assign(other, "member-b", 2<<30)
	assign(first, e.member.ID, 3<<30)
	assign(second, e.member.ID, 3<<30)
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
	e, sr, assign := newMembersEnv(t)
	awake := e.launchACP(t, "say pong").ID
	waitItems(t, e.sched, awake, "the task's turn", turnEnded("end_turn", 1))
	release, err := e.sched.HoldRunAwake(t.Context(), awake)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	other := e.asleepACP(t)
	assign(awake, e.member.ID, 9<<30)
	assign(other, "member-b", 2<<30)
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
