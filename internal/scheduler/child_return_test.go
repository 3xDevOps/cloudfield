package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// child launches a real session as a started subsession of the lead.
func (r *returnEnv) child(t *testing.T) *domain.Run {
	t.Helper()
	const purpose = "Review the cart"
	ctx := t.Context()
	run := r.launchACP(t, "say pong")
	waitItems(t, r.sched, run.ID, "the subsession's first turn", turnEnded("end_turn", 1))
	r.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if _, _, err := r.db.ReserveChild(ctx, &domain.ChildReservation{RunID: run.ID,
		ParentRunID: r.lead, RootRunID: r.lead, TreeKey: string(r.lead), WorkspaceID: r.ws.ID,
		OwnerID: r.member.ID, AccountID: r.member.ID, Harness: "fake", Mode: domain.LaunchACP, Purpose: purpose, Task: purpose,
		IdempotencyKey: purpose, RequestHash: purpose,
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.db.SetChildState(ctx, run.ID, domain.ChildStarted, "", domain.ChildQueued); err != nil {
		t.Fatal(err)
	}
	return run
}

// succeed has run report success as its agent does: stored, handed to the
// scheduler and published to its parent.
func (r *returnEnv) succeed(t *testing.T, run domain.RunID) {
	t.Helper()
	ctx := t.Context()
	report := &store.CoordReport{WorkspaceID: r.ws.ID, RunID: run, Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "done-" + time.Now().String()}
	if err := r.db.AppendCoordReport(ctx, report); err != nil {
		t.Fatal(err)
	}
	if err := r.sched.FinishReported(ctx, run, report.ID, domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.db.MarkCoordReportPublished(ctx, report.ID, store.CoordReportEventID(report.ID)); err != nil {
		t.Fatal(err)
	}
}

func (r *returnEnv) row(t *testing.T, run domain.RunID) *domain.Run {
	t.Helper()
	row, err := r.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func (r *returnEnv) ended(t *testing.T, run domain.RunID) {
	t.Helper()
	waitFor(t, "the subsession ended with its sandbox gone", func() bool {
		row := r.row(t, run)
		return row.Status == domain.RunCompleted && row.SandboxReleasedAt != nil
	})
}

func (r *returnEnv) send(t *testing.T, to domain.RunID, body, key string) (protocol.CoordSendResult, *protocol.Error) {
	t.Helper()
	return r.svc.Send(t.Context(), r.lead, protocol.CoordSendParams{ToRunID: string(to), Body: body, IdempotencyKey: key})
}

// noticesOf are the bodies of the mail from from in the lead's inbox.
func (r *returnEnv) noticesOf(t *testing.T, from domain.RunID) []string {
	t.Helper()
	ids, err := r.db.ListUnackedRunMessageIDs(t.Context(), r.lead, protocol.CoordMaxUnread)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, id := range ids {
		if m, err := r.db.GetRunMessage(t.Context(), id); err != nil {
			t.Fatal(err)
		} else if m.FromRun == from {
			out = append(out, m.Body)
		}
	}
	return out
}

func wokenTurns(items []acphost.Item) (n int) {
	for _, it := range items {
		if it.Kind == acphost.KindMessage && it.Message.Role == "user" && strings.Contains(it.Message.Text, "unacknowledged inbox item") {
			n++
		}
	}
	return n
}

func TestASavedSubsessionEndsAndItsParentsMessageOpensItAgain(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	child := r.child(t)
	r.start(t)
	before := r.row(t, child.ID)
	r.succeed(t, child.ID)
	r.ended(t, child.ID)
	if done := r.row(t, child.ID); done.Reason != domain.ReportedSuccessReason || done.Detached || done.HarnessSessionID != before.HarnessSessionID {
		t.Fatalf("returned subsession = %+v", done)
	}
	if got := r.git.publishedCount(child.ID); got == 0 {
		t.Fatal("the end published nothing")
	}
	if _, err := r.sched.Inject(t.Context(), child.ID, r.member.ID, domain.AgentPrompt{Text: "x"}, false, nil); err == nil {
		t.Fatal("an ended subsession took a prompt")
	}

	// Mail from a session that is not its parent opens nothing.
	peer := r.peer(t)
	if _, err := r.svc.Send(t.Context(), peer, protocol.CoordSendParams{ToRunID: string(child.ID), Body: "hello", IdempotencyKey: "peer"}); err == nil {
		t.Fatal("a peer's message to an ended subsession was stored")
	}
	res, perr := r.send(t, child.ID, "fix the typo", "fix-1")
	if perr != nil || res.RecipientStatus != string(domain.RunCompleted) || !strings.Contains(res.Hint, "opens again in the same conversation") {
		t.Fatalf("send = %+v, %v; want the plain status and a hint that says it opens again", res, perr)
	}
	waitFor(t, "the subsession open again", func() bool { return r.row(t, child.ID).Status.Live() })
	items := waitItems(t, r.sched, child.ID, "the woken turn's end", func(items []acphost.Item) bool {
		return wokenTurns(items) == 1 && turnEnded("end_turn", 2)(items)
	})
	if again := r.row(t, child.ID); again.HarnessSessionID != before.HarnessSessionID || again.Branch != before.Branch || again.ParentRunID != r.lead || again.Detached {
		t.Fatalf("opened again as %+v, want conversation %s on %s", again, before.HarnessSessionID, before.Branch)
	}
	if _, err := r.db.ChildReturn(t.Context(), child.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the open subsession still has a return: %v", err)
	}
	// The same key again is the same message.
	if _, perr = r.send(t, child.ID, "fix the typo", "fix-1"); perr != nil {
		t.Fatal(perr)
	}
	n, err := r.db.CountUnackedRunMessages(t.Context(), child.ID)
	if err != nil || n != 1 || wokenTurns(items) != 1 {
		t.Fatalf("%d messages (%v) and %d wakes, want one of each", n, err, wokenTurns(items))
	}
	// Its next success, once it has read the message, returns it again.
	if _, token, _, err := r.db.DeliverRunMessages(t.Context(), child.ID, "", 10); err != nil {
		t.Fatal(err)
	} else if _, _, err = r.db.AckRunMessages(t.Context(), child.ID, token); err != nil {
		t.Fatal(err)
	}
	r.succeed(t, child.ID)
	r.ended(t, child.ID)
}

func TestAnUnsavedSubsessionStaysOpenUntilItsWorkIsSaved(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	child := r.child(t)
	r.git.proveSaved(func(domain.RunID) error { return &gitengine.UnsavedError{Reason: "notes.txt is on no branch"} })
	paused := false
	r.rt.mu.Lock()
	r.rt.pauseHook = func() { paused = true }
	r.rt.mu.Unlock()
	r.start(t)
	r.succeed(t, child.ID)
	waitFor(t, "the reason it stays open", func() bool { return strings.Contains(r.row(t, child.ID).KeptOpen, "notes.txt is on no branch") })
	if r.git.publishedCount(child.ID) != 0 || len(r.git.commitsFor(child.ID)) != 0 || paused {
		t.Fatal("keeping a subsession open published, committed or froze it")
	}
	waitFor(t, "the parent's notice", func() bool { return len(r.noticesOf(t, child.ID)) == 1 })
	if lead := r.row(t, r.lead); lead.OpenSubsessions != 0 {
		t.Fatalf("the lead waits for %d subsessions, want none: the one kept open reported", lead.OpenSubsessions)
	}
	if err := r.kids.ValidateReport(t.Context(), r.lead, store.CoordOutcomeSuccess); err != nil {
		t.Fatalf("the lead's success beside a kept subsession = %v", err)
	}
	r.sched.mu.Lock()
	entry := r.sched.runs[child.ID]
	r.sched.mu.Unlock()
	if done, err := r.sched.startRelease(entry, "", nil); err == nil || done != nil {
		t.Fatal("an idle release took the sandbox of a kept subsession")
	}

	// The parent ends and is accepted: the subsession is not closed with it.
	now := time.Now().UTC()
	if _, err := r.db.UpdateRunStatus(t.Context(), r.lead, domain.RunMerged, "closed", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	r.kids.Kick()
	time.Sleep(300 * time.Millisecond)
	if row := r.row(t, child.ID); !row.Status.Live() || row.KeptOpen == "" {
		t.Fatalf("closing the parent moved the kept subsession to %s, kept %q", row.Status, row.KeptOpen)
	}

	r.git.proveSaved(nil)
	if _, err := r.bus.Publish(t.Context(), events.Event{WorkspaceID: r.ws.ID, RunID: child.ID, Payload: events.GitBranchPayload{Branch: child.Branch}}); err != nil {
		t.Fatal(err)
	}
	r.ended(t, child.ID)
	if n := len(r.noticesOf(t, child.ID)); n != 1 {
		t.Fatalf("the parent has %d notices, want one", n)
	}
}

// The last proof runs on a frozen sandbox. Work found then, or a message
// stored then, leaves the subsession running as it was.
func TestAReturnThatChangesUnderItsProofRunsTheSubsessionOn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		found func(t *testing.T, r *returnEnv, child domain.RunID) error
		kept  bool
	}{
		{"unsaved work", func(*testing.T, *returnEnv, domain.RunID) error {
			return &gitengine.UnsavedError{Reason: "late.txt is on no branch"}
		}, true},
		{"a parent's message", func(t *testing.T, r *returnEnv, child domain.RunID) error {
			if _, perr := r.send(t, child, "one more thing", "racing"); perr != nil {
				t.Errorf("a message during the proof = %v", perr)
			}
			return nil
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newReturnEnv(t)
			child := r.child(t)
			cid := r.cid(t, child.ID)
			proofs := 0
			r.git.proveSaved(func(run domain.RunID) error {
				if run != child.ID {
					return nil
				}
				if proofs++; proofs != 2 {
					return nil
				}
				if info, err := r.rt.Inspect(context.Background(), cid); err != nil || !info.Paused {
					t.Errorf("the last proof ran on a sandbox with paused %v, %v", info.Paused, err)
				}
				return tc.found(t, r, child.ID)
			})
			r.start(t)
			r.succeed(t, child.ID)
			if tc.kept {
				waitFor(t, "the reason it stays open", func() bool { return strings.Contains(r.row(t, child.ID).KeptOpen, "late.txt") })
			} else {
				waitItems(t, r.sched, child.ID, "the message's turn", func(items []acphost.Item) bool { return wokenTurns(items) == 1 })
			}
			if info, err := r.rt.Inspect(t.Context(), cid); err != nil || info.Paused {
				t.Fatalf("the sandbox is paused %v, %v; want it running", info.Paused, err)
			}
			if row := r.row(t, child.ID); !row.Status.Live() {
				t.Fatalf("the subsession is %s, want it open", row.Status)
			}
			if r.sched.Paused(child.ID) {
				t.Fatal("the subsession reads as paused")
			}
		})
	}
}

func TestARefusedResumeStoresNothingAndSaysWhy(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	child := r.child(t)
	r.start(t)
	r.succeed(t, child.ID)
	r.ended(t, child.ID)
	r.git.mu.Lock()
	r.git.savedErr = errors.New(`branch "x", which held its work at abc, is gone`)
	r.git.mu.Unlock()
	if _, perr := r.send(t, child.ID, "fix it", "fix"); perr == nil || !strings.Contains(perr.Message, "is gone") || !strings.Contains(perr.Message, "not stored") {
		t.Fatalf("send to a subsession whose branch is gone = %v", perr)
	}
	if n, err := r.db.CountUnackedRunMessages(t.Context(), child.ID); err != nil || n != 0 {
		t.Fatalf("%d messages stored, %v; want none", n, err)
	}
	if row := r.row(t, child.ID); row.Status != domain.RunCompleted {
		t.Fatalf("the subsession is %s, want it still ended", row.Status)
	}
}

func TestARestartThawsASubsessionLeftFrozenByItsProof(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	child := r.child(t)
	cid := r.cid(t, child.ID)
	r.sched.mu.Lock()
	entry := r.sched.runs[child.ID]
	entry.proving = true
	err := r.sched.writeSidecar(entry.sidecar())
	r.sched.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	next := r.restartAfter(t, func() {
		if err := r.rt.Pause(context.Background(), cid); err != nil {
			t.Fatal(err)
		}
	})
	waitFor(t, "the sandbox thawed", func() bool {
		info, err := r.rt.Inspect(t.Context(), cid)
		return err == nil && !info.Paused
	})
	if next.Paused(child.ID) {
		t.Fatal("the subsession reads as paused after the restart")
	}
}

// What a session shows says nothing of its agent once a success stands: a
// turn, a prompt on its way or a line in its terminal can come under it, also
// while the last proof runs. None is ended, by the server or by a reviewed
// cleanup, and its sandbox runs on.
func TestAFinishedSubsessionWithSomethingToDoIsNotEnded(t *testing.T) {
	t.Parallel()
	works := func(on bool) func(*returnEnv, *supervised) {
		return func(r *returnEnv, e *supervised) {
			r.sched.mu.Lock()
			defer r.sched.mu.Unlock()
			e.agentReport.State = agentstatus.Idle
			if on {
				e.agentReport.State = agentstatus.Working
			}
		}
	}
	for _, tc := range []struct {
		name string
		do   func(*returnEnv, *supervised)
		// undo lets the subsession end; nil for one that stays open with kept.
		undo func(*returnEnv, *supervised)
		kept string
		// late is set for what only counts once the check began.
		late bool
	}{
		{name: "a turn under the success", do: works(true), undo: works(false)},
		{name: "a prompt sent while it is checked", late: true, do: func(r *returnEnv, e *supervised) { r.sched.NoteUse(e.runID) }, undo: func(*returnEnv, *supervised) {}},
		{name: "a message held for its next agent", do: func(r *returnEnv, e *supervised) {
			r.sched.parkedMu.Lock()
			defer r.sched.parkedMu.Unlock()
			r.sched.parked[e.runID] = &parked{}
		}, undo: func(r *returnEnv, e *supervised) { r.sched.dropEmptyHold(e.runID) }},
		{name: "a line in its terminal", kept: "typed in its terminal", do: func(r *returnEnv, e *supervised) {
			r.sched.mu.Lock()
			defer r.sched.mu.Unlock()
			e.launchMode, e.injectedAt = domain.LaunchTUI, time.Now().Add(time.Minute)
		}},
		{name: "a line in a shell beside it", kept: "typed in its terminal", do: func(r *returnEnv, e *supervised) {
			r.pty.mu.Lock()
			defer r.pty.mu.Unlock()
			r.pty.sessions[ptyhost.RunShellSession(e.runID, "2")] = &fakePTYSession{submitted: time.Now().Add(time.Minute)}
		}},
	} {
		for _, frozen := range []bool{false, true} {
			if tc.late && !frozen {
				continue
			}
			t.Run(fmt.Sprintf("%s, frozen %v", tc.name, frozen), func(t *testing.T) {
				t.Parallel()
				r := newReturnEnv(t)
				child := r.child(t)
				cid := r.cid(t, child.ID)
				r.succeed(t, child.ID)
				waitFor(t, "the reported success", func() bool { return r.row(t, child.ID).Activity == domain.ActivityFinished })
				report, err := r.db.LatestCoordReport(t.Context(), child.ID)
				if err != nil {
					t.Fatal(err)
				}
				entry := r.entryOf(child.ID)
				proofs := 0
				r.git.proveSaved(func(domain.RunID) error {
					if proofs++; frozen && proofs == 2 {
						tc.do(r, entry)
					}
					return nil
				})
				if !frozen {
					tc.do(r, entry)
					if saved, planErr := r.sched.ReturnReport(t.Context(), child.ID, r.lead, report.ID); planErr == nil {
						t.Fatalf("the dry run proves it at %+v", saved)
					}
				}
				back := func() error {
					return r.sched.ReturnToParent(t.Context(), child.ID, r.lead, report.ID, false, func([]domain.SavedCheckout) error { return nil })
				}
				err = back()
				var kept *domain.KeptOpenError
				if tc.kept == "" && !errors.Is(err, domain.ErrReturnLater) || tc.kept != "" && (!errors.As(err, &kept) || !strings.Contains(kept.Reason, tc.kept)) {
					t.Fatalf("return = %v", err)
				}
				if info, inspectErr := r.rt.Inspect(t.Context(), cid); inspectErr != nil || info.Paused || !r.row(t, child.ID).Status.Live() {
					t.Fatalf("after a refused return: paused %v, %v, status %s", info.Paused, inspectErr, r.row(t, child.ID).Status)
				}
				if tc.undo == nil {
					return
				}
				tc.undo(r, entry)
				if err = back(); err != nil {
					t.Fatalf("return once nothing is left to do = %v", err)
				}
				r.ended(t, child.ID)
			})
		}
	}
}

// A line a person sends while the end is being written is either taken, and
// then the subsession runs on with it, or refused by a terminal that ended.
func TestALineTypedDuringTheFinalCheckIsTakenOrRefused(t *testing.T) {
	t.Parallel()
	for _, ends := range []bool{false, true} {
		t.Run(fmt.Sprintf("ends %v", ends), func(t *testing.T) {
			t.Parallel()
			r := newReturnEnv(t)
			child := r.child(t)
			r.succeed(t, child.ID)
			waitFor(t, "the reported success", func() bool { return r.row(t, child.ID).Activity == domain.ActivityFinished })
			report, err := r.db.LatestCoordReport(t.Context(), child.ID)
			if err != nil {
				t.Fatal(err)
			}
			took := make(chan bool, 1)
			calls := 0
			err = r.sched.ReturnToParent(t.Context(), child.ID, r.lead, report.ID, false, func([]domain.SavedCheckout) error {
				if calls++; calls != 2 {
					return nil
				}
				go func() { took <- r.pty.submit(child.ID) }()
				select {
				case <-took:
					t.Error("the terminal took a line during the final check")
				case <-time.After(50 * time.Millisecond):
				}
				if !ends {
					return domain.ErrReturnLater
				}
				return nil
			})
			if ends != (err == nil) {
				t.Fatalf("return = %v", err)
			}
			if got := <-took; got == ends {
				t.Fatalf("the terminal took the line: %v, with the subsession ended: %v", got, ends)
			}
			if ends {
				r.ended(t, child.ID)
				return
			}
			info, err := r.rt.Inspect(t.Context(), r.cid(t, child.ID))
			if err != nil || info.Paused || !r.row(t, child.ID).Status.Live() {
				t.Fatalf("the refused return left the sandbox paused %v, %v", info.Paused, err)
			}
		})
	}
}

// A person's input takes the session's control first and Scheduler.mu under
// it. The end must not wait for that control while it holds anything.
func TestAReturnYieldsToInputThatHoldsTheControl(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	child := r.child(t)
	r.succeed(t, child.ID)
	waitFor(t, "the reported success", func() bool { return r.row(t, child.ID).Activity == domain.ActivityFinished })
	report, err := r.db.LatestCoordReport(t.Context(), child.ID)
	if err != nil {
		t.Fatal(err)
	}
	back := func() error {
		return r.sched.ReturnToParent(t.Context(), child.ID, r.lead, report.ID, false, func([]domain.SavedCheckout) error { return nil })
	}
	if err = r.sched.cfg.Control.AdmitSnapshot(string(child.ID), func(control.Snapshot, bool) error {
		if got := back(); !errors.Is(got, domain.ErrReturnLater) {
			t.Errorf("return beside admitted input = %v", got)
		}
		r.sched.mu.Lock()
		defer r.sched.mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	held, _, err := r.sched.cfg.Control.Acquire(string(child.ID), string(r.member.ID), "tab-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = back(); !errors.Is(err, domain.ErrReturnLater) || !r.row(t, child.ID).Status.Live() {
		t.Fatalf("return while a member controls it = %v", err)
	}
	if err = r.sched.cfg.Control.Release(string(child.ID), r.member.ID, "tab-1", held.Generation); err != nil {
		t.Fatal(err)
	}
	if err = back(); err != nil {
		t.Fatal(err)
	}
	r.ended(t, child.ID)
}

func TestASubsessionWithOnlyIgnoredFilesEndsOnceTheyAreRecorded(t *testing.T) {
	t.Parallel()
	r := newReturnEnv(t)
	child := r.child(t)
	r.succeed(t, child.ID)
	waitFor(t, "the reported success", func() bool { return r.row(t, child.ID).Activity == domain.ActivityFinished })
	report, err := r.db.LatestCoordReport(t.Context(), child.ID)
	if err != nil {
		t.Fatal(err)
	}
	r.git.mu.Lock()
	r.git.ignored, r.git.keepIgnoredErr = []string{"node_modules/"}, errors.New("disk full")
	r.git.mu.Unlock()
	still := func([]domain.SavedCheckout) error { return nil }
	back := func() error {
		return r.sched.ReturnToParent(t.Context(), child.ID, r.lead, report.ID, false, func(saved []domain.SavedCheckout) error { return still(saved) })
	}
	if err = back(); err == nil || !r.row(t, child.ID).Status.Live() {
		t.Fatalf("return without a record of the files = %v", err)
	}
	r.git.mu.Lock()
	r.git.keepIgnoredErr = nil
	r.git.mu.Unlock()
	calls := 0
	still = func([]domain.SavedCheckout) error {
		if calls++; calls == 2 {
			if kept, _ := r.git.IgnoredKept(child.ID); len(kept) != 1 {
				t.Errorf("the end is written with %q recorded", kept)
			}
			return domain.ErrReturnLater
		}
		return nil
	}
	if err = back(); !errors.Is(err, domain.ErrReturnLater) {
		t.Fatalf("return = %v", err)
	}
	if kept, _ := r.git.IgnoredKept(child.ID); kept != nil {
		t.Fatalf("a refused return leaves %q recorded", kept)
	}
	if err = back(); err != nil {
		t.Fatal(err)
	}
	r.ended(t, child.ID)
	if kept, _ := r.git.IgnoredKept(child.ID); len(kept) != 1 {
		t.Fatalf("the ended subsession keeps %q", kept)
	}
	ret, err := r.db.ChildReturn(t.Context(), child.ID)
	if err != nil || len(ret.Saved) != 1 || len(ret.Saved[0].Ignored) != 1 {
		t.Fatalf("return = %+v, %v; want its ignored path", ret, err)
	}
}
