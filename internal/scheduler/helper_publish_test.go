package scheduler

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	rt.fakeRuntime.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if len(argv) > 2 && argv[2] == helperCommitScript {
			commits = append(commits, argv[len(argv)-1])
		}
		return 0, "", nil
	}
	rt.fakeRuntime.mu.Unlock()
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
	// The first turns' ends name the branches with git in both trees; that
	// is over before the fetch's commands are recorded.
	e.waitBranchSettled(t, parent.ID)
	e.waitBranchSettled(t, child.ID)
	var startedMu sync.Mutex
	var started [][]string
	rt.fakeRuntime.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		startedMu.Lock()
		defer startedMu.Unlock()
		started = append(started, argv)
		return 0, "", nil
	}
	rt.fakeRuntime.mu.Unlock()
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
	startedMu.Lock()
	defer startedMu.Unlock()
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
	if got, want := e.helperPublished(), []string{string(child.ID) + " from " + string(parent.ID) + " at 0a1b2c3"}; !slices.Equal(got, want) {
		t.Fatalf("the session's end published %v, want %v", got, want)
	}
	waitFor(t, "the session's end", func() bool {
		got, err := e.db.GetRun(t.Context(), parent.ID)
		return err == nil && got.Status.Terminal()
	})
	e.git.mu.Lock()
	discarded := e.git.discarded[child.ID]
	e.git.mu.Unlock()
	if !discarded {
		t.Fatal("the record the subsession's branch was published by stays after its session's end")
	}
}

// A subsession that ended and kept its place is not opened again while its
// session's end publishes its branch: the record that end then discards
// would be the reopened session's.
func TestASubsessionIsNotOpenedAgainWhileItsSessionsEndPublishesIt(t *testing.T) {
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
	if err := e.sched.FinishReported(t.Context(), child.ID, "report-1", domain.RunCompleted, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the subsession to end", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[child.ID] == nil
	})
	var resumeErr error
	asked := false
	e.git.mu.Lock()
	e.git.onHelperPublish = func(domain.RunID, domain.RunID) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
		defer cancel()
		asked = true
		_, resumeErr = e.sched.ResumeSession(ctx, child.ID, e.member.ID, ResumeOptions{})
	}
	e.git.mu.Unlock()

	if err := e.sched.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the session's end to end the place", func() bool { return e.slot(t, child.ID).State == store.HelperRemoved })
	waitFor(t, "the session's end", func() bool {
		got, err := e.db.GetRun(t.Context(), parent.ID)
		return err == nil && got.Status.Terminal()
	})
	e.git.mu.Lock()
	discarded := e.git.discarded[child.ID]
	e.git.mu.Unlock()
	if !asked || !errors.Is(resumeErr, ErrInvalidTransition) || !discarded {
		t.Fatalf("a resume during the publish: asked %v, answered %v; record discarded %v; want it refused as %v and the record discarded", asked, resumeErr, discarded, ErrInvalidTransition)
	}
	// Opened again after that end, it has a checkout that stays.
	if _, err := e.sched.ResumeSession(t.Context(), child.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("the subsession is not opened again after its session's end: %v", err)
	}
	waitFor(t, "the reopened subsession's checkout", func() bool {
		_, err := os.Stat(e.git.checkoutPath(child.ID))
		return err == nil
	})
	if err := e.sched.Kill(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
}

// The record a subsession's branch is published by goes with the end that
// runs last: the subsession's own, which kept its place, or its session's,
// which began while the server still held the subsession. Both wait for the
// subsession's lifecycle lock here, in each order.
func TestTheRecordOfASubsessionThatKeptItsPlaceGoesWithTheEndThatRunsLast(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"its own end", "its session's end"} {
		t.Run(first+" waits first", func(t *testing.T) {
			t.Parallel()
			e, _, vms, parent, child := withHelper(t)
			vms.guest.mu.Lock()
			vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
			vms.guest.mu.Unlock()
			entry, host := e.entry(child.ID), e.entry(parent.ID)
			if err := entry.lockLifecycle(t.Context()); err != nil {
				t.Fatal(err)
			}
			killed := make(chan error, 1)
			ends := map[string]func(){
				"its own end": func() {
					if _, err := e.sched.startEnd(entry, endIntent{Outcome: domain.RunInterrupted, Reason: "held still and did not start again", KeepPlace: true}, nil); err != nil {
						t.Error(err)
					}
				},
				"its session's end": func() {
					go func() { killed <- e.sched.Kill(context.WithoutCancel(t.Context()), parent.ID, e.member.ID) }()
					waitFor(t, "the session's end to begin", func() bool {
						e.sched.mu.Lock()
						defer e.sched.mu.Unlock()
						return host.endingLocked()
					})
				},
			}
			ends[first]()
			time.Sleep(100 * time.Millisecond)
			delete(ends, first)
			for _, second := range ends {
				second()
			}
			time.Sleep(100 * time.Millisecond)
			entry.lifecycleMu.Unlock()
			if err := <-killed; err != nil {
				t.Fatal(err)
			}
			waitFor(t, "both ends", func() bool {
				e.sched.mu.Lock()
				dropped := e.sched.runs[child.ID] == nil
				e.sched.mu.Unlock()
				return dropped && e.slot(t, child.ID).State == store.HelperRemoved
			})
			if got, want := e.helperPublished(), []string{string(child.ID) + " from " + string(parent.ID) + " at 0a1b2c3"}; !slices.Equal(got, want) {
				t.Fatalf("the session's end published %v, want %v", got, want)
			}
			e.git.mu.Lock()
			discarded := e.git.discarded[child.ID]
			e.git.mu.Unlock()
			if !discarded {
				t.Fatal("the record the subsession's branch was published by stays after both ends")
			}
		})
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

// runsOn reports a run that has not ended and has no end recorded.
func (e *testEnv) runsOn(run domain.RunID) bool {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	entry := e.sched.runs[run]
	return entry != nil && entry.end == nil && !entry.status.Terminal()
}

// commitsIn records the commit messages of the commits started in a
// helper's tree.
func commitsIn(rt *acpRuntime) func() []string {
	var commits []string
	rt.fakeRuntime.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if len(argv) > 2 && argv[2] == helperCommitScript {
			commits = append(commits, argv[len(argv)-1])
		}
		return 0, "", nil
	}
	rt.fakeRuntime.mu.Unlock()
	return func() []string {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return slices.Clone(commits)
	}
}

// A fetch whose caller goes away while the subsession is held still thaws
// it all the same.
func TestAFetchWhoseCallerLeavesThawsTheSubsession(t *testing.T) {
	t.Parallel()
	for _, leaves := range []string{"quiesce", "park"} {
		t.Run(leaves, func(t *testing.T) {
			t.Parallel()
			e, _, vms, _, child := withHelper(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			tree := string(child.ID)
			vms.guest.mu.Lock()
			vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
			vms.guest.fail = func(call string, _ int) error {
				if strings.HasPrefix(call, leaves) {
					cancel()
				}
				return nil
			}
			vms.guest.mu.Unlock()
			before := len(vms.guest.made())
			slots := &boundedSlots{HelperSlotStore: e.sched.cfg.HelperSlots}
			e.sched.cfg.HelperSlots = slots

			_, _ = e.sched.PublishHelper(ctx, child.ID)
			vms.guest.mu.Lock()
			still := vms.guest.quiesced
			vms.guest.mu.Unlock()
			if got, want := vms.guest.made()[before:], []string{"quiesce", "park " + tree, "thaw"}; !slices.Equal(got, want) || still {
				t.Fatalf("guest calls of the fetch = %v, held still after them = %v; want %v and a subsession that runs", got, still, want)
			}
			if !e.runsOn(child.ID) {
				t.Fatal("the subsession ends after a fetch whose caller left")
			}
			// The fake guest answers no call of a caller that is gone, and
			// the store none either: the park, the thaw and the row's write
			// each went on without the caller.
			if slot := e.slot(t, child.ID); slot.Head != "0a1b2c3" {
				t.Fatalf("slot after the fetch = %+v, want the parked commit on it", slot)
			}
			if !slots.bounded.Load() {
				t.Fatal("the write of the parked commit has no limit of its own")
			}
		})
	}
}

// A server that stops ends a park under way, and the subsession is still
// thawed: the stop does not wait out the park's limit.
func TestAServersStopEndsAPublishsParkAndThawsTheSubsession(t *testing.T) {
	t.Parallel()
	e, _, vms, _, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.hang = func(call string, _ int) bool {
		if !strings.HasPrefix(call, "park") {
			return false
		}
		e.sched.superCancel()
		return true
	}
	vms.guest.mu.Unlock()
	before := len(vms.guest.made())
	began := time.Now()

	_, err := e.sched.PublishHelper(t.Context(), child.ID)
	if took := time.Since(began); err == nil || took > defaultHelperLimits.Park/2 {
		t.Fatalf("a publish whose server stopped in the park = %v after %s, want a failure as the stop comes", err, took)
	}
	vms.guest.mu.Lock()
	still := vms.guest.quiesced
	vms.guest.mu.Unlock()
	if got, want := vms.guest.made()[before:], []string{"quiesce", "park " + string(child.ID), "thaw"}; !slices.Equal(got, want) || still {
		t.Fatalf("guest calls of the publish = %v, held still after them = %v; want %v and a subsession that runs", got, still, want)
	}
}

// A pause of the session, and whatever else takes its lifecycle lock,
// waits behind a publish, so a guest that does not answer the quiesce or
// the park is asked once, and the thaw, whose failure ends the subsession,
// is asked again.
func TestAPublishAsksAGuestThatDoesNotAnswerOnce(t *testing.T) {
	t.Parallel()
	for _, unanswered := range []string{"quiesce", "park"} {
		t.Run(unanswered, func(t *testing.T) {
			t.Parallel()
			e, _, vms, _, child := withHelper(t)
			tree := string(child.ID)
			calls := []string{"quiesce", "thaw", "thaw"}
			if unanswered == "park" {
				calls = []string{"quiesce", "park " + tree, "thaw", "thaw"}
			}
			vms.guest.mu.Lock()
			vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
			vms.guest.fail = func(call string, made int) error {
				if strings.HasPrefix(call, unanswered) || call == "thaw" && made == 0 {
					return status.Error(codes.Unavailable, "guest: no answer")
				}
				return nil
			}
			vms.guest.mu.Unlock()
			before := len(vms.guest.made())

			if _, err := e.sched.PublishHelper(t.Context(), child.ID); status.Code(err) != codes.Unavailable {
				t.Fatalf("the fetch = %v, want the guest's %v", err, codes.Unavailable)
			}
			if got := vms.guest.made()[before:]; !slices.Equal(got, calls) {
				t.Fatalf("guest calls of the fetch = %v, want %v", got, calls)
			}
			if !e.runsOn(child.ID) {
				t.Fatal("the subsession ends after a fetch its guest did not answer")
			}
		})
	}
}

// boundedSlots notes whether the write of a parked commit has a deadline.
type boundedSlots struct {
	store.HelperSlotStore
	bounded atomic.Bool
}

func (b *boundedSlots) SetHelperSlotParked(ctx context.Context, run domain.RunID, incarnation, head, keptRef string, leftBehind bool, now time.Time) error {
	_, ok := ctx.Deadline()
	b.bounded.Store(ok)
	return b.HelperSlotStore.SetHelperSlotParked(ctx, run, incarnation, head, keptRef, leftBehind, now)
}

// A park the session's checkout did not take publishes nothing and fails
// the fetch, and only the guest's refusal to park a tree as it is makes
// the park that skips its checks.
func TestAFetchTheCheckoutDidNotTakeFails(t *testing.T) {
	t.Parallel()
	refusal := status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
	for name, c := range map[string]struct {
		parked guest.Parked
		park   error
		calls  []string
	}{
		"dropped":         {guest.Parked{Dropped: true}, refusal, []string{"quiesce", "park", "park-discard", "thaw"}},
		"no head":         {guest.Parked{}, nil, []string{"quiesce", "park", "thaw"}},
		"another failure": {guest.Parked{Head: "0a1b2c3"}, errors.New("guest: the checkout disk is full"), []string{"quiesce", "park", "thaw"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _, vms, _, child := withHelper(t)
			tree := string(child.ID)
			vms.guest.mu.Lock()
			vms.guest.parked = c.parked
			vms.guest.fail = func(call string, _ int) error {
				if call == "park "+tree {
					return c.park
				}
				return nil
			}
			vms.guest.mu.Unlock()
			before := len(vms.guest.made())

			beside, err := e.sched.PublishHelper(t.Context(), child.ID)
			if !beside || err == nil {
				t.Fatalf("PublishHelper = %v, %v; want a subsession beside its session and an error", beside, err)
			}
			var made []string
			for _, call := range vms.guest.made()[before:] {
				made = append(made, strings.TrimSuffix(call, " "+tree))
			}
			if !slices.Equal(made, c.calls) {
				t.Fatalf("guest calls of the fetch = %v, want %v", made, c.calls)
			}
			if got := e.helperPublished(); len(got) != 0 {
				t.Fatalf("published %v, want nothing", got)
			}
			if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced || slot.Head != "" {
				t.Fatalf("slot after the fetch = %+v, want placed with no parked commit", slot)
			}
		})
	}
}

// The commit of a report belongs to the turn that made it. A publish that
// starts only after the subsession's next turn began, or after its next
// report, commits nothing: it publishes what the branch holds.
func TestAReportsPublishMadeLaterCommitsOnlyForItsOwnTurn(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		next    func(t *testing.T, e *testEnv, child domain.RunID)
		commits int
		publish int
	}{
		"next turn": {func(t *testing.T, e *testEnv, child domain.RunID) {
			if _, err := e.sched.Inject(t.Context(), child, e.member.ID, domain.AgentPrompt{Text: "go on"}, false, nil); err != nil {
				t.Fatal(err)
			}
			entry := e.entry(child)
			waitFor(t, "the subsession's next turn", func() bool {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				return entry.idleReason == ""
			})
		}, 0, 1},
		"next report": {func(t *testing.T, e *testEnv, child domain.RunID) {
			if err := e.sched.FinishReported(t.Context(), child, "report-2", domain.RunCompleted, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
		}, 1, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt, vms, _, child := withHelper(t)
			vms.guest.mu.Lock()
			vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
			vms.guest.mu.Unlock()
			commits := commitsIn(rt)
			entry := e.entry(child.ID)
			if err := entry.lockLifecycle(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := e.sched.FinishReported(t.Context(), child.ID, "report-1", domain.RunCompleted, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			c.next(t, e, child.ID)
			entry.lifecycleMu.Unlock()
			waitFor(t, "the publishes of the reports", func() bool { return len(e.helperPublished()) == c.publish })
			if got := commits(); len(got) != c.commits {
				t.Fatalf("commits in the subsession's tree = %q, want %d", got, c.commits)
			}
		})
	}
}

// A turn that begins while a report's publish looks for the guest gets no
// file of its own into that report's commit.
func TestAReportsPublishCommitsNothingOfATurnBegunWhileItFoundTheGuest(t *testing.T) {
	t.Parallel()
	e, rt, vms, _, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	commits := commitsIn(rt)
	entry := e.entry(child.ID)
	var once sync.Once
	vms.down = func(domain.RunID) bool {
		once.Do(func() {
			if _, err := e.sched.Inject(context.WithoutCancel(t.Context()), child.ID, e.member.ID, domain.AgentPrompt{Text: "go on"}, false, nil); err != nil {
				t.Error(err)
			}
			waitFor(t, "the subsession's next turn", func() bool {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				return entry.idleReason == ""
			})
		})
		return false
	}
	if err := e.sched.FinishReported(t.Context(), child.ID, "report-1", domain.RunCompleted, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the publish of the report", func() bool { return len(e.helperPublished()) == 1 })
	if got := commits(); len(got) != 0 {
		t.Fatalf("commits in the subsession's tree = %q, want none", got)
	}
}

// A pause of the session waits for a publish that holds a subsession beside
// it still, which thaws it first and does not end it.
func TestAPauseOfASessionWaitsForAPublishBesideIt(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	tree := string(child.ID)
	entered, release := make(chan struct{}), make(chan struct{})
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.fail = func(call string, _ int) error {
		switch call {
		case "park " + tree:
			close(entered)
			<-release
		case "thaw":
			c := rt.byName(string(parent.ID))
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.state == "paused" {
				return status.Error(codes.FailedPrecondition, "fake vm runtime: it is paused")
			}
		}
		return nil
	}
	vms.guest.mu.Unlock()
	inRepo := make(chan struct{})
	e.git.mu.Lock()
	e.git.onHelperPublish = func(domain.RunID, domain.RunID) { <-inRepo }
	e.git.mu.Unlock()
	published, paused := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := e.sched.PublishHelper(context.WithoutCancel(t.Context()), child.ID)
		published <- err
	}()
	<-entered
	go func() { paused <- e.sched.Pause(context.WithoutCancel(t.Context()), parent.ID, e.member.ID) }()
	// A pause that does not wait is made within this time.
	select {
	case err := <-paused:
		close(release)
		t.Fatalf("the pause did not wait for the subsession to run again: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	// The pause waits for the thaw alone, not for the publish to the
	// workspace's repository.
	select {
	case err := <-paused:
		if err != nil {
			t.Fatalf("the pause: %v", err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the pause waits for the publish to the workspace's repository")
	}
	close(inRepo)
	if err := <-published; err != nil {
		t.Fatalf("the publish beside a session being paused: %v", err)
	}
	if !e.runsOn(child.ID) {
		t.Fatal("the subsession ends after its session was paused during a publish")
	}
}

// A session paused once its subsession was thawed answers no read of the
// branch. The read ends at its limit in the git engine; the report's
// publish then says so on the subsession and holds nothing.
func TestAReportsPublishThatFailsBesideASessionPausedAfterTheThawHoldsNothing(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	paused := make(chan error, 1)
	e.git.mu.Lock()
	e.git.onHelperPublish = func(domain.RunID, domain.RunID) {
		paused <- e.sched.Pause(context.WithoutCancel(t.Context()), parent.ID, e.member.ID)
		e.git.mu.Lock()
		e.git.helperPublishErr = errors.Join(errors.New("gitengine: read the branch in the session's checkout"), context.DeadlineExceeded)
		e.git.mu.Unlock()
	}
	e.git.mu.Unlock()
	sub := e.subscribe(t)
	if err := e.sched.FinishReported(t.Context(), child.ID, "report-1", domain.RunCompleted, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := <-paused; err != nil {
		t.Fatalf("a pause of the session once its subsession was thawed: %v", err)
	}
	note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
	if !strings.Contains(note, "not published") || !strings.Contains(note, "deadline exceeded") {
		t.Fatalf("note on the subsession = %q, want one that says its work was not published and why", note)
	}
	for _, run := range []domain.RunID{parent.ID, child.ID} {
		entry := e.entry(run)
		waitFor(t, "the publish to let go of "+string(run), func() bool {
			if !entry.lifecycleMu.TryLock() {
				return false
			}
			entry.lifecycleMu.Unlock()
			return true
		})
	}
	if !e.runsOn(child.ID) || e.slot(t, child.ID).State != store.HelperPlaced {
		t.Fatal("the subsession lost its place after a publish that failed beside its paused session")
	}
}

// A publish of a subsession whose earlier publish is still being received
// gives up at its limit, so the session's lifecycle lock it holds is free
// again: a pause of the session goes through while the first receives.
func TestASecondPublishGivesUpWhileAnEarlierOneIsStillReceived(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	receiving, release := make(chan struct{}), make(chan struct{})
	held := sync.OnceFunc(func() {
		close(receiving)
		<-release
	})
	e.git.mu.Lock()
	e.git.onHelperPublish = func(domain.RunID, domain.RunID) { held() }
	e.git.mu.Unlock()
	ctx := context.WithoutCancel(t.Context())
	first, second, paused := make(chan error, 1), make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := e.sched.PublishHelper(ctx, child.ID)
		first <- err
	}()
	<-receiving
	go func() {
		_, err := e.sched.PublishHelper(ctx, child.ID)
		second <- err
	}()
	waitFor(t, "the second publish to hold the session's lock", func() bool {
		host := e.entry(parent.ID)
		if host.lifecycleMu.TryLock() {
			host.lifecycleMu.Unlock()
			return false
		}
		return true
	})
	go func() { paused <- e.sched.Pause(ctx, parent.ID, e.member.ID) }()
	limit := time.After(defaultHelperLimits.Reach + waitTimeout)
	select {
	case err := <-second:
		if err == nil || !strings.Contains(err.Error(), "still being received") {
			t.Fatalf("the second publish = %v, want it to say an earlier one is still being received", err)
		}
	case <-limit:
		close(release)
		t.Fatal("the second publish waits for the first one's receive")
	}
	select {
	case err := <-paused:
		if err != nil {
			t.Fatalf("the pause: %v", err)
		}
	case <-limit:
		close(release)
		t.Fatal("the pause waits for the first publish's receive")
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatalf("the first publish: %v", err)
	}
}

// A publish beside a paused session says so and holds nothing still.
func TestAPublishBesideAPausedSessionHoldsNothingStill(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	if err := e.sched.Pause(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	before := len(vms.guest.made())
	_, err := e.sched.PublishHelper(t.Context(), child.ID)
	if err == nil || !strings.Contains(err.Error(), "is paused") {
		t.Fatalf("PublishHelper beside a paused session = %v, want it to say the session is paused", err)
	}
	if got := vms.guest.made()[before:]; len(got) != 0 {
		t.Fatalf("guest calls = %v, want none", got)
	}
	if !e.runsOn(child.ID) {
		t.Fatal("the subsession ends after a publish beside its paused session")
	}
}

// A fetch that waited while the subsession's end was recorded leaves the
// helper to that end.
func TestAFetchThatWaitedForASubsessionsEndTouchesNothing(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	for name, took := range map[string]func(t *testing.T, e *testEnv, entry *supervised, slot *store.HelperSlot){
		"an end of the subsession": func(t *testing.T, e *testEnv, entry *supervised, _ *store.HelperSlot) {
			if _, err := e.sched.startEnd(entry, endIntent{Outcome: domain.RunInterrupted, Reason: "ended while a fetch waited", KeepPlace: true}, nil); err != nil {
				t.Fatal(err)
			}
		},
		"a place that is ending": func(t *testing.T, e *testEnv, _ *supervised, slot *store.HelperSlot) {
			if err := e.db.MoveHelperSlot(t.Context(), slot.Run, slot.Incarnation, store.HelperEnding, now, store.HelperPlaced); err != nil {
				t.Fatal(err)
			}
		},
		"another life of the place": func(t *testing.T, e *testEnv, _ *supervised, slot *store.HelperSlot) {
			err := e.db.MoveHelperSlot(t.Context(), slot.Run, slot.Incarnation, store.HelperRemoved, now, store.HelperPlaced)
			if err == nil {
				_, err = e.db.PlaceHelper(t.Context(), slot.Run, slot.Host, slot.Generation, "another-life", 4, now)
			}
			if err == nil {
				err = e.db.MoveHelperSlot(t.Context(), slot.Run, "another-life", store.HelperPlaced, now, store.HelperStarting)
			}
			if err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _, vms, parent, child := withHelper(t)
			entry, host := e.entry(child.ID), e.entry(parent.ID)
			if err := entry.lockLifecycle(t.Context()); err != nil {
				t.Fatal(err)
			}
			before := len(vms.guest.made())
			published := make(chan error, 1)
			go func() {
				_, err := e.sched.PublishHelper(context.WithoutCancel(t.Context()), child.ID)
				published <- err
			}()
			// The fetch has read the place once it holds the session's lock.
			waitFor(t, "the fetch to wait for the subsession's lock", func() bool {
				try, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
				defer cancel()
				if host.lockLifecycle(try) != nil {
					return true
				}
				host.lifecycleMu.Unlock()
				return false
			})
			took(t, e, entry, e.slot(t, child.ID))
			entry.lifecycleMu.Unlock()
			if err := <-published; !errors.Is(err, errHelperTaken) {
				t.Fatalf("the fetch = %v, want %v", err, errHelperTaken)
			}
			if got := vms.guest.made()[before:]; len(got) != 0 {
				t.Fatalf("guest calls = %v, want none", got)
			}
		})
	}
}

// Once a subsession's helper is removed, nothing keeps its environment: it
// is forgotten before the publish, which may take long or fail.
func TestASubsessionsEndForgetsItsEnvironmentBeforeItPublishes(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	slot := e.slot(t, child.ID)
	id := vms.HelperID(parent.ID, guest.HelperRef{Run: string(slot.Run), Generation: slot.Generation, Incarnation: slot.Incarnation})
	if kept, err := vms.HelperEnvKept(id); err != nil || !kept {
		t.Fatalf("the environment of a helper that runs is kept = %v, %v", kept, err)
	}
	var atPublish []bool
	e.git.mu.Lock()
	e.git.onHelperPublish = func(domain.RunID, domain.RunID) {
		kept, _ := vms.HelperEnvKept(id)
		atPublish = append(atPublish, kept)
	}
	e.git.mu.Unlock()
	if err := e.sched.Kill(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the end's publish", func() bool { return len(e.helperPublished()) == 1 })
	e.git.mu.Lock()
	defer e.git.mu.Unlock()
	if !slices.Equal(atPublish, []bool{false}) {
		t.Fatalf("the environment was kept at the publish = %v, want one publish with it forgotten", atPublish)
	}
}

// If the helper never thaws after a fetch, the session's end spends its
// tries on plain parks before it parks with discard and says what was
// left behind. If the helper thaws, the commit takes those files.
func TestASessionsEndSaysWhatAFetchsParkLeftBehind(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ thawsAtTheEnd, clearFails bool }{
		"the helper does not thaw":                            {},
		"the helper thaws at the end":                         {thawsAtTheEnd: true},
		"the helper thaws and the row's write fails at a try": {thawsAtTheEnd: true, clearFails: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			thawsAtTheEnd := tc.thawsAtTheEnd
			e, rt, vms, parent, child := withHelper(t)
			slots := &clearFails{HelperSlotStore: e.sched.cfg.HelperSlots}
			e.sched.cfg.HelperSlots = slots
			tree := string(child.ID)
			var held, thaws, takes atomic.Bool
			vms.guest.mu.Lock()
			vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
			vms.guest.fail = func(call string, _ int) error {
				switch {
				case call == "park "+tree && !takes.Load():
					return status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
				case call == "park-discard "+tree:
					held.Store(true)
				case call == "thaw" && !thaws.Load():
					return status.Error(codes.Unavailable, "the helper does not thaw")
				case call == "thaw":
					held.Store(false)
					takes.Store(true)
				}
				return nil
			}
			vms.guest.mu.Unlock()
			rt.fakeRuntime.mu.Lock()
			rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
				if slices.Contains(argv, helperCommitScript) && held.Load() {
					return 0, "", status.Error(codes.FailedPrecondition, "the helper is held still")
				}
				return 0, "", nil
			}
			rt.fakeRuntime.mu.Unlock()
			if _, err := e.sched.PublishHelper(t.Context(), child.ID); err == nil {
				t.Fatal("a fetch whose helper did not thaw succeeded")
			}
			waitFor(t, "the subsession to end", func() bool {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				return e.sched.runs[child.ID] == nil
			})
			if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced || !slot.LeftBehind || slot.Head != "0a1b2c3" {
				t.Fatalf("slot after the fetch = %+v, want it placed with the commit and what the park left behind", slot)
			}
			thaws.Store(thawsAtTheEnd)
			sub := e.subscribe(t)
			slots.armed.Store(tc.clearFails)
			before := len(vms.guest.made())
			_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
			if !thawsAtTheEnd {
				waitFor(t, "the first refused park to count", func() bool {
					e.sched.mu.Lock()
					defer e.sched.mu.Unlock()
					entry := e.sched.runs[parent.ID]
					return entry != nil && entry.endDone == nil && entry.end != nil && entry.end.Unsaved == 1 && entry.end.UnsavedOf == child.ID
				})
				for try := 2; try <= captureTries; try++ {
					if end := e.endAgain(t, parent.ID); end == nil || end.Unsaved != try || end.UnsavedOf != child.ID {
						t.Fatalf("session's end after try %d = %+v, want that many refusals for %s", try, end, child.ID)
					}
				}
				if got := vms.guest.made()[before:]; slices.Contains(got, "park-discard "+tree) {
					t.Fatalf("guest calls before the tries were spent = %v, want no park with discard", got)
				}
				before = len(vms.guest.made())
				e.endAgain(t, parent.ID)
				got, want := vms.guest.made()[before:], []string{"park " + tree, "park-discard " + tree, "copy", "remove"}
				if len(got) < len(want) || !slices.Equal(got[len(got)-len(want):], want) {
					t.Fatalf("guest calls after the tries were spent = %v, want them to end with %v", got, want)
				}
			}
			if tc.clearFails {
				waitFor(t, "the try whose write failed", func() bool { return !slots.armed.Load() && e.endAgain(t, parent.ID) == nil })
				if got, want := vms.guest.made()[before:], []string{"thaw", "thaw", "quiesce", "park " + tree, "copy", "remove"}; !slices.Equal(got, want) {
					t.Fatalf("guest calls of the session's end = %v, want %v", got, want)
				}
			}
			waitFor(t, "the session's end to end the place", func() bool { return e.slot(t, child.ID).State == store.HelperRemoved })
			var note string
			for !strings.Contains(note, "commit 0a1b2c3") {
				note = waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
			}
			if slot := e.slot(t, child.ID); slot.LeftBehind == thawsAtTheEnd || strings.Contains(note, "was not kept") == thawsAtTheEnd {
				t.Fatalf("after the session's end the row says left_behind = %v and the note = %q, want what was not kept said = %v", slot.LeftBehind, note, !thawsAtTheEnd)
			}
		})
	}
}
