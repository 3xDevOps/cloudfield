package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// subsession launches an attached Enhanced subsession of parent for purpose
// and waits for its task's turn to end.
func subsession(t *testing.T, e *testEnv, parent *domain.Run, agent, purpose, task string) *domain.Run {
	t.Helper()
	reserved, _, err := e.db.ReserveChild(t.Context(), &domain.ChildReservation{
		ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
		OwnerID: e.member.ID, AccountID: e.member.ID, Harness: agent, Mode: domain.LaunchACP,
		Purpose: purpose, Task: task, IdempotencyKey: purpose, RequestHash: purpose,
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, agent, domain.LaunchACP,
		domain.LaunchOptions{ReservedRunID: reserved.RunID})
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, child.ID, "the task's turn", turnEnded("end_turn", 1))
	return child
}

func reportSuccess(t *testing.T, e *testEnv, run domain.RunID) {
	t.Helper()
	if err := e.sched.FinishReported(t.Context(), run, "success-"+string(run), domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the reported success shown", func() bool {
		row, err := e.db.GetRun(t.Context(), run)
		return err == nil && row.Activity == domain.ActivityFinished
	})
}

// A subsession that reported success stayed open, with its VM's disks, until
// the 7 day idle close: one lead's 70 to 80 subsessions a day held 124 GB.
// It is closed 24 idle hours after its report, as its owner's Close would,
// unless something still runs in it or waits on it.
func TestAFinishedSubsessionIsClosedAfterADayIdle(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, false)
	parent := e.launchACP(t, "lead")
	waitItems(t, e.sched, parent.ID, "the lead's turn", turnEnded("end_turn", 1))
	reportSuccess(t, e, parent.ID)

	done := subsession(t, e, parent, "fake", "finished and asleep", "say pong")
	reportSuccess(t, e, done.ID)
	asking := subsession(t, e, parent, "fake", "asks its owner", "say pong")
	reportSuccess(t, e, asking.ID)
	if _, err := e.sched.Inject(t.Context(), asking.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptAskPermission}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the permission request", func() bool {
		sess := e.sched.acp.session(asking.ID)
		return sess != nil && len(sess.State().Pending) > 0
	})
	// A save keeps a VM's processes, so only a background task that uses
	// the CPU keeps its VM awake.
	building := subsession(t, e, parent, "claude", "builds in the background", acpmock.PromptDevServer)
	reportSuccess(t, e, building.ID)
	busy := e.cid(t, building.ID)
	e.rt.mu.Lock()
	e.rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		switch {
		case !slices.Contains(argv, guestCPUScript):
			return 0, "", nil
		case id == busy:
			return 0, "150\n", nil
		}
		return 0, "0\n", nil
	}
	e.rt.mu.Unlock()
	served := subsession(t, e, parent, "claude", "left a dev server", acpmock.PromptDevServer)
	reportSuccess(t, e, served.ID)
	waiting := subsession(t, e, parent, "fake", "waits for CI", "say pong")
	reportSuccess(t, e, waiting.ID)
	if err := e.sched.ReportWaiting(t.Context(), waiting.ID, "waiting-ci", protocol.CoordWaitingForCI, "CI on PR 12", time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the wait shown", func() bool {
		row, err := e.db.GetRun(t.Context(), waiting.ID)
		return err == nil && row.Activity == domain.ActivityWaitingCI
	})
	capture := newSchedulerEvidenceCapture(e.ws.ID)
	e.sched.UseEvidence(capture)
	uncaptured := subsession(t, e, parent, "fake", "cannot be captured", "say pong")
	reportSuccess(t, e, uncaptured.ID)
	capture.gitErr = func(run domain.RunID) error {
		if run == uncaptured.ID {
			return errors.New("evidence: retain git state: guest: stage: read-only file system")
		}
		return nil
	}
	for _, run := range []*domain.Run{done, served, uncaptured, parent} {
		e.sleepRun(t, run.ID)
	}
	commits, published := len(e.git.commitsFor(done.ID)), e.git.publishedCount(done.ID)
	sub, told := e.subscribe(t), e.subscribe(t)
	live := func(run *domain.Run) bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return row.Status.Live()
	}

	e.sched.closeIdleRuns(t.Context(), time.Now().UTC().Add(finishedCloseAfter-time.Hour))
	if !live(done) {
		t.Fatal("a subsession that reported success 23 idle hours ago was closed")
	}
	e.sched.closeIdleRuns(t.Context(), time.Now().UTC().Add(finishedCloseAfter+time.Hour))
	got, err := e.db.GetRun(t.Context(), done.ID)
	if err != nil || got.Status != domain.RunCompleted || got.Reason != retainedCloseReason || !retentionValid(got.Mode, got.Status, got.Reason) {
		t.Fatalf("the subsession that reported success 25 idle hours ago = %+v, %v; want closed with its sandbox kept for Relaunch", got, err)
	}
	if len(e.git.commitsFor(done.ID)) != commits+1 || e.git.publishedCount(done.ID) <= published {
		t.Fatalf("the close made %d commits and %d publications of its branch, want its work committed and published",
			len(e.git.commitsFor(done.ID))-commits, e.git.publishedCount(done.ID)-published)
	}
	if sr.isSaved(e.cid(t, done.ID)) || containerState(e.container(t, done.ID)) != "stopped" {
		t.Fatal("the closed VM was not stopped without saved memory, as a closed session is")
	}
	note := timelineNote(t, sub, done.ID, "Closed 24 hours after it reported success")
	if !strings.Contains(note, "Relaunch reopens it while its sandbox is kept") {
		t.Fatalf("the close's note does not say how to go on: %q", note)
	}
	if live(served) {
		t.Fatal("a subsession asleep on disk for 25 hours stayed open for a background shell that no longer ran")
	}
	if live(uncaptured) {
		t.Fatal("a subsession whose evidence capture fails at its close stayed open")
	}
	timelineNote(t, told, uncaptured.ID, "Closed 24 hours after it reported success")
	if !live(parent) {
		t.Fatal("a session that is nobody's subsession was closed a day after its success report")
	}

	e.sched.closeIdleRuns(t.Context(), time.Now().UTC().Add(idleCloseAfter-time.Hour))
	for what, run := range map[string]*domain.Run{"a request waiting for its owner": asking, "a background task running": building, "a wait reported after its success": waiting} {
		if !live(run) {
			t.Errorf("a subsession with %s was closed 6 days after its success report", what)
		}
	}
	if _, err := e.sched.Relaunch(t.Context(), done.ID, e.member.ID); err != nil {
		t.Fatalf("relaunch of the closed subsession: %v", err)
	}
}

// wakeNotedPTY runs noted as a wake is noted in its session's terminal, by
// when the wake has let go of the session.
type wakeNotedPTY struct {
	PTYHost
	noted atomic.Pointer[func(domain.RunID)]
}

func (p *wakeNotedPTY) Annotate(ctx context.Context, key ptyhost.SessionKey, actorName, actorColor, message string) error {
	if noted := p.noted.Load(); noted != nil {
		if run, ok := key.Run(); ok {
			(*noted)(run)
		}
	}
	return p.PTYHost.Annotate(ctx, key, actorName, actorColor, message)
}

// The sweep wakes a sleeping session to commit in it before it closes it. A
// session its owner closed during that wake was noted as closed by the
// server 24 hours after its report, with a commit the server never made.
func TestAnIdleCloseNotesOnlyASessionItClosed(t *testing.T) {
	t.Parallel()
	pty := &wakeNotedPTY{}
	e, _, _ := newSaveEnv(t, false, func(cfg *Config) { pty.PTYHost, cfg.PTY = cfg.PTY, pty })
	parent := e.launchACP(t, "lead")
	waitItems(t, e.sched, parent.ID, "the lead's turn", turnEnded("end_turn", 1))
	child := subsession(t, e, parent, "fake", "closed by its owner", "say pong")
	reportSuccess(t, e, child.ID)
	e.sleepRun(t, child.ID)
	var once sync.Once
	ownerCloses := func(run domain.RunID) {
		if run != child.ID {
			return
		}
		once.Do(func() {
			if err := e.sched.CloseRun(context.Background(), child.ID, e.member.ID, domain.RunMerged); err != nil {
				t.Errorf("the owner's close during the wake: %v", err)
			}
		})
	}
	pty.noted.Store(&ownerCloses)
	sub := e.subscribe(t)

	e.sched.closeIdleRuns(t.Context(), time.Now().UTC().Add(finishedCloseAfter+time.Hour))
	if got, err := e.db.GetRun(t.Context(), child.ID); err != nil || got.Status != domain.RunMerged {
		t.Fatalf("the session its owner closed as merged = %+v, %v", got, err)
	}
	const over = "the sweep is over"
	e.sched.publishTimeline(t.Context(), e.ws.ID, child.ID, "", events.TimelineNote, over)
	for {
		note := timelineNote(t, sub, child.ID, "")
		if note == over {
			break
		}
		if strings.Contains(note, "Closed 24 hours after it reported success") {
			t.Fatalf("a session its owner closed was noted as closed by the server: %q", note)
		}
	}
}
