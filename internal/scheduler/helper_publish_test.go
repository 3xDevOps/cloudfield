package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (e *testEnv) helperPublished() []string {
	e.git.mu.Lock()
	defer e.git.mu.Unlock()
	return slices.Clone(e.git.helperPublished)
}

// A subsession beside its session that reports has its work committed,
// parked and published while it runs on, and a later report parks again.
func TestASubsessionsReportPublishesItsBranchAndItRunsOn(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	var commits []string
	rt.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if len(argv) > 2 && argv[2] == helperCommitScript {
			commits = append(commits, argv[len(argv)-1])
		}
		return 0, "", nil
	}
	rt.mu.Unlock()
	before := len(vms.guest.made())

	if err := e.sched.FinishReported(t.Context(), child.ID, "report-1", domain.RunCompleted, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	want := string(child.ID) + " from " + string(parent.ID) + " at 0a1b2c3"
	waitFor(t, "the subsession's branch to be published", func() bool { return slices.Equal(e.helperPublished(), []string{want}) })
	tree := string(child.ID)
	if got, want := vms.guest.made()[before:], []string{"quiesce", "park " + tree, "thaw"}; !slices.Equal(got, want) {
		t.Fatalf("guest calls of the report = %v, want %v", got, want)
	}
	rt.mu.Lock()
	made := slices.Clone(commits)
	rt.mu.Unlock()
	if len(made) != 1 || !strings.HasPrefix(made[0], completedCommitPrefix) {
		t.Fatalf("commits in the subsession's tree = %q, want one for a completed report", made)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced || slot.Head != "0a1b2c3" {
		t.Fatalf("slot after the report = %+v, want placed with the parked commit", slot)
	}
	if got, err := e.db.GetRun(t.Context(), child.ID); err != nil || got.Status.Terminal() {
		t.Fatalf("subsession = %+v, %v; want one that runs on", got, err)
	}

	// The same report handed over again publishes nothing more.
	if err := e.sched.FinishReported(t.Context(), child.ID, "report-1", domain.RunCompleted, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "4d5e6f7"}
	vms.guest.mu.Unlock()
	if err := e.sched.FinishReported(t.Context(), child.ID, "report-2", domain.RunCompleted, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the second report's publish", func() bool { return len(e.helperPublished()) == 2 })
	if got, want := vms.guest.made()[before:], []string{"quiesce", "park " + tree, "thaw", "quiesce", "park " + tree, "thaw"}; !slices.Equal(got, want) {
		t.Fatalf("guest calls of two reports = %v, want %v", got, want)
	}
}

// A park the checkout refuses at a report leaves the subsession thawed and
// running, with the refusal on it, and nothing of it is left behind.
func TestARefusedParkAtAReportLeavesTheSubsessionRunning(t *testing.T) {
	t.Parallel()
	e, _, vms, _, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.fail = func(call string, _ int) error {
		if strings.HasPrefix(call, "park ") {
			return errors.New("guest: the checkout cannot take the branch")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	before := len(vms.guest.made())
	sub := e.subscribe(t)

	if err := e.sched.FinishReported(t.Context(), child.ID, "report-1", domain.RunCompleted, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
	if !strings.Contains(note, "the checkout cannot take the branch") {
		t.Fatalf("note on the subsession = %q, want the park's refusal", note)
	}
	tree := string(child.ID)
	if got, want := vms.guest.made()[before:], []string{"quiesce", "park " + tree, "thaw"}; !slices.Equal(got, want) {
		t.Fatalf("guest calls of the report = %v, want %v", got, want)
	}
	if got := e.helperPublished(); len(got) != 0 {
		t.Fatalf("published %v, want nothing", got)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced {
		t.Fatalf("slot after the report = %s, want placed", slot.State)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[child.ID]
	ending := entry == nil || entry.end != nil || entry.status.Terminal()
	e.sched.mu.Unlock()
	if ending {
		t.Fatal("the subsession ends after a park its report could not make")
	}
}

// A fetch of a subsession whose agent is at work publishes the commits its
// branch holds: no commit is made in the tree, whose other files stay.
func TestAFetchOfASubsessionAtWorkPublishesItsCommitsAndMakesNone(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	tree := string(child.ID)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.fail = func(call string, _ int) error {
		if call == "park "+tree {
			return status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	var started [][]string
	rt.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		started = append(started, argv)
		return 0, "", nil
	}
	rt.mu.Unlock()
	before := len(vms.guest.made())

	beside, err := e.sched.PublishHelper(t.Context(), child.ID)
	if err != nil || !beside {
		t.Fatalf("PublishHelper = %v, %v; want a subsession beside its session, published", beside, err)
	}
	if got, want := e.helperPublished(), []string{tree + " from " + string(parent.ID) + " at 0a1b2c3"}; !slices.Equal(got, want) {
		t.Fatalf("published = %v, want %v", got, want)
	}
	if got, want := vms.guest.made()[before:], []string{"quiesce", "park " + tree, "park-discard " + tree, "thaw"}; !slices.Equal(got, want) {
		t.Fatalf("guest calls of the fetch = %v, want %v", got, want)
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(started) != 0 {
		t.Fatalf("commands started in the subsession's tree = %q, want none", started)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced || slot.Head != "0a1b2c3" || slot.LeftBehind {
		t.Fatalf("slot after the fetch = %+v, want placed with the published commit and nothing left behind", slot)
	}
}

// A subsession that does not start again after the park is ended: held
// still, it would answer no prompt. Its place and its tree stay as they
// are until its session ends.
func TestASubsessionThatDoesNotThawAfterAReportsParkIsEnded(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.fail = func(call string, made int) error {
		if call == "thaw" && made == 0 {
			return errors.New("guest: the helper's processes did not thaw")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	before := len(vms.guest.made())

	if err := e.sched.FinishReported(t.Context(), child.ID, "report-1", domain.RunCompleted, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the subsession to end", func() bool {
		got, err := e.db.GetRun(t.Context(), child.ID)
		return err == nil && got.Status.Terminal()
	})
	if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced {
		t.Fatalf("slot after the subsession's end = %s, want placed", slot.State)
	}
	if got, want := vms.guest.made()[before:], []string{"quiesce", "park " + string(child.ID), "thaw"}; !slices.Equal(got, want) {
		t.Fatalf("guest calls up to the subsession's end = %v, want %v", got, want)
	}

	if err := e.sched.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the session's end to end the place", func() bool { return e.slot(t, child.ID).State == store.HelperRemoved })
	if made := vms.guest.made()[before:]; slices.Contains(made, "park-discard "+string(child.ID)) {
		t.Fatalf("guest calls of the session's end = %v, want no park that leaves work behind", made)
	}
}

// The end of a subsession publishes the commit its park left in the
// session's checkout, and an end whose publish fails still ends, with the
// failure on the subsession.
func TestASubsessionsEndPublishesItsParkedCommit(t *testing.T) {
	t.Parallel()
	for name, fails := range map[string]bool{"published": false, "publish refused": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _, vms, parent, child := withHelper(t)
			vms.guest.mu.Lock()
			vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
			vms.guest.mu.Unlock()
			if fails {
				e.git.mu.Lock()
				e.git.helperPublishErr = errors.New("its new commits are over this workspace's bound")
				e.git.mu.Unlock()
			}
			sub := e.subscribe(t)
			if err := e.sched.Kill(t.Context(), child.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
			note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
			if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
				t.Fatalf("slot after the end = %s, want removed", slot.State)
			}
			if fails {
				if !strings.Contains(note, "over this workspace's bound") || len(e.helperPublished()) != 0 {
					t.Fatalf("note = %q with %v published, want the publish's failure and nothing published", note, e.helperPublished())
				}
				return
			}
			want := string(child.ID) + " from " + string(parent.ID) + " at 0a1b2c3"
			if !slices.Equal(e.helperPublished(), []string{want}) || !strings.Contains(note, "workspace's repository") {
				t.Fatalf("published %v with note %q, want %s and a note that says so", e.helperPublished(), note, want)
			}
		})
	}
}
