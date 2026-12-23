package children

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// returned starts a subsession of a new parent, has it report success with
// its report in the parent's inbox, and returns both.
func (h *harness) returned() (parent, child domain.RunID) {
	h.t.Helper()
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent = h.run(h.ada.ID, domain.LaunchACP, "parent").ID
	child = domain.RunID(h.mustStart(parent, protocol.ChildStartParams{Harness: "codex"}).RunID)
	h.settle()
	report := &store.CoordReport{WorkspaceID: h.ws.ID, RunID: child, Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "done"}
	if err := h.db.AppendCoordReport(h.ctx, report); err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.db.FinishRunReported(h.ctx, child, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
		h.t.Fatal(err)
	}
	h.pass()
	if h.get(child).Status.Terminal() {
		h.t.Fatal("a subsession ended before its report reached its parent")
	}
	if err := h.db.MarkCoordReportPublished(h.ctx, report.ID, store.CoordReportEventID(report.ID)); err != nil {
		h.t.Fatal(err)
	}
	return parent, child
}

// pass runs one reconcile pass and the pass over returns it starts.
func (h *harness) pass() {
	h.svc.reconcile(h.ctx)
	h.svc.passes.Wait()
}

func (h *harness) get(run domain.RunID) *domain.Run {
	h.t.Helper()
	r, err := h.db.GetRun(h.ctx, run)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *harness) resumeFor(parent, child domain.RunID) {
	h.t.Helper()
	if _, err := h.db.AppendResumeMessage(h.ctx, &store.RunMessage{WorkspaceID: h.ws.ID, FromRun: parent, ToRun: child,
		Kind: store.RunMessageKindMessage, Body: "fix it", IdempotencyKey: "fix"}, protocol.CoordMaxUnread); err != nil {
		h.t.Fatal(err)
	}
}

func TestASubsessionAMemberControlsIsNotReturned(t *testing.T) {
	h := newHarness(t)
	held := true
	h.svc.cfg.Controlled = func(domain.RunID) bool { return held }
	_, child := h.returned()
	h.pass()
	if r := h.get(child); r.Status.Terminal() || r.KeptOpen != "" {
		t.Fatalf("a controlled subsession = %s, kept %q; want it left alone", r.Status, r.KeptOpen)
	}
	held = false
	h.pass()
	if r := h.get(child); r.Status != domain.RunCompleted {
		t.Fatalf("once control ended = %s, want completed", r.Status)
	}
}

func TestAnEarlierSuccessIsNeverReturned(t *testing.T) {
	h := newHarness(t)
	_, child := h.returned()
	// What a server from before returns left: the report and no row.
	if _, err := h.db.RecheckChild(h.ctx, child); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SupersedeCoordTerminalReport(h.ctx, child); err != nil {
		t.Fatal(err)
	}
	h.pass()
	if r := h.get(child); r.Status.Terminal() {
		t.Fatal("a subsession whose report no longer stands was ended")
	}
}

func TestAResumeWaitsForRoomAndAFailedOneTellsTheParent(t *testing.T) {
	h := newHarness(t)
	var refusal error
	tries := 0
	h.svc.cfg.Reopen = func(_ context.Context, _ *domain.Run, _ domain.RunID, check bool) error {
		if check {
			return nil
		}
		tries++
		return refusal
	}
	parent, child := h.returned()
	h.pass()
	if h.get(child).Status != domain.RunCompleted {
		t.Fatal("the subsession did not end")
	}
	h.resumeFor(parent, child)
	sent := len(h.mail.sent)
	refusal = errNoRoom
	for range maxResumeTries + 2 {
		h.pass()
	}
	if r, err := h.db.ChildReturn(h.ctx, child); err != nil || r.State != domain.ChildReturnResuming || tries != maxResumeTries+2 || len(h.mail.sent) != sent {
		t.Fatalf("a resume with no room = %+v, %v after %d tries and %d notices; want it still waiting, unannounced", r, err, tries, len(h.mail.sent)-sent)
	}
	refusal, tries = domain.ErrReturnLater, 0
	for range maxResumeTries + 2 {
		h.pass()
	}
	if r, err := h.db.ChildReturn(h.ctx, child); err != nil || r.State != domain.ChildReturnResuming || tries != maxResumeTries+2 {
		t.Fatalf("a resume while the end still runs = %+v, %v after %d tries; want it still waiting", r, err, tries)
	}
	refusal = errors.New("the conversation file is damaged")
	for range maxResumeTries {
		h.pass()
	}
	r, err := h.db.ChildReturn(h.ctx, child)
	if err != nil || r.State != domain.ChildReturnReturned {
		t.Fatalf("a resume that failed = %+v, %v; want the subsession returned again", r, err)
	}
	if n, countErr := h.db.CountUnackedRunMessages(h.ctx, child); countErr != nil || n != 0 {
		t.Fatalf("%d messages still wait, %v; want the undelivered one retired", n, countErr)
	}
	last := h.mail.sent[len(h.mail.sent)-1]
	if len(h.mail.sent) != sent+1 || last.to != parent || !strings.Contains(last.body, "the conversation file is damaged") || !strings.Contains(last.body, "never received") {
		t.Fatalf("notices = %+v; want one to the parent with the reason", h.mail.sent[sent:])
	}
	tries = 0
	h.pass()
	if tries != 0 {
		t.Fatal("a resume given up was tried again")
	}

	refusal = denied("Ada may not start sessions here")
	if _, err = h.db.AppendResumeMessage(h.ctx, &store.RunMessage{WorkspaceID: h.ws.ID, FromRun: parent, ToRun: child,
		Kind: store.RunMessageKindMessage, Body: "again", IdempotencyKey: "again"}, protocol.CoordMaxUnread); err != nil {
		t.Fatal(err)
	}
	h.pass()
	if tries != 1 || len(h.mail.sent) != sent+2 {
		t.Fatalf("a denied resume was tried %d times with %d notices; want one of each", tries, len(h.mail.sent)-sent-1)
	}
}

func TestAReviewedReturnEndsOnlyWhatThePlanStillDescribes(t *testing.T) {
	h := newHarness(t)
	h.runs.commits, h.runs.keptOpen = map[domain.RunID]string{}, map[domain.RunID]string{}
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent").ID
	child := map[string]domain.RunID{}
	names := []string{"saved", "moved", "reported again", "unsaved", "later unsaved"}
	for _, name := range names {
		child[name] = domain.RunID(h.mustStart(parent, protocol.ChildStartParams{Harness: "codex", Task: name}).RunID)
		h.settle()
	}
	// A pass still running would return a success before its row is forgotten.
	h.svc.passes.Wait()
	succeed := func(name, key string) {
		t.Helper()
		report := &store.CoordReport{WorkspaceID: h.ws.ID, RunID: child[name], Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: key}
		if err := h.db.AppendCoordReport(h.ctx, report); err != nil {
			t.Fatal(err)
		}
		if err := h.db.MarkCoordReportPublished(h.ctx, report.ID, store.CoordReportEventID(report.ID)); err != nil {
			t.Fatal(err)
		}
		if _, err := h.db.FinishRunReported(h.ctx, child[name], domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
			t.Fatal(err)
		}
		h.forgetReturn(child[name])
	}
	for _, name := range names {
		succeed(name, "done")
	}
	h.runs.keptOpen[child["unsaved"]] = "notes.txt is on no branch"
	h.pass()
	plan, err := h.svc.ReturnPlan(h.ctx)
	if err != nil || len(plan) != len(names) {
		t.Fatalf("plan = %+v, %v; want all %d", plan, err, len(names))
	}
	for name, id := range child {
		if h.get(id).Status.Terminal() {
			t.Fatalf("the dry run or a pass ended %q", name)
		}
	}
	h.runs.commits[child["moved"]] = "d"
	if err = h.db.SupersedeCoordTerminalReport(h.ctx, child["reported again"]); err != nil {
		t.Fatal(err)
	}
	succeed("reported again", "again")
	h.runs.keptOpen[child["later unsaved"]] = "late.txt is on no branch"
	var audited []domain.RunID
	done, err := h.svc.ReturnReviewed(h.ctx, plan, func(r ReviewedReturn) error {
		audited = append(audited, r.Run)
		return nil
	})
	if err != nil || len(done) != len(names) || len(audited) != 1 || audited[0] != child["saved"] {
		t.Fatalf("applied %+v, audited %v, %v; want %s alone", done, audited, err, child["saved"])
	}
	for _, r := range done {
		if ended := h.get(r.Run).Status.Terminal(); ended != (r.Run == child["saved"]) || ended == (r.Skip != "") {
			t.Fatalf("%s ended %v with skip %q", r.Run, ended, r.Skip)
		}
	}
	if left, err := h.svc.ReturnReviewed(h.ctx, plan[:1], func(ReviewedReturn) error { return errors.New("audited twice") }); err != nil || left[0].Skip == "" {
		t.Fatalf("a second apply = %+v, %v; want a skip", left, err)
	}
}

// forgetReturn leaves run as a server from before returns were recorded did.
func (h *harness) forgetReturn(run domain.RunID) {
	h.t.Helper()
	raw, err := sql.Open("sqlite", h.path)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err = raw.ExecContext(h.ctx, `DELETE FROM child_returns WHERE run_id = ?`, run); err != nil {
		h.t.Fatal(err)
	}
}

func TestAKeptSubsessionsNoticeSaysWhatHelps(t *testing.T) {
	for _, tc := range []struct {
		reason     string
		check      bool
		want, lack string
	}{
		{"it has work that is on no branch: notes", true, "To have it save what matters", "still reads"},
		{"it is protected", false, "It still reads your messages", "save what matters"},
	} {
		h := newHarness(t)
		parent, child := h.returned()
		h.runs.keptOpen = map[domain.RunID]string{child: tc.reason}
		h.runs.keptCheck = tc.check
		h.pass()
		last := h.mail.sent[len(h.mail.sent)-1]
		if last.to != parent || !strings.Contains(last.body, tc.reason) || !strings.Contains(last.body, tc.want) || strings.Contains(last.body, tc.lack) {
			t.Fatalf("notice for %q = %q", tc.reason, last.body)
		}
	}
}

func TestFetchBringsTheSavedCommitOnceItsBranchIsGone(t *testing.T) {
	h := newHarness(t)
	parent, child := h.returned()
	h.pass()
	h.runs.savedGone = errors.New("branch is gone")
	out, err := h.svc.HandleAgent(h.ctx, parent, protocol.MethodChildFetch, []byte(`{"run_id":"`+string(child)+`"}`))
	if err != nil || out.(protocol.ChildFetchResult).Commit != "c" {
		t.Fatalf("fetch = %+v, %v; want the saved commit", out, err)
	}
}

func TestAParentHearsWhichIgnoredFilesACheckoutIsKeptFor(t *testing.T) {
	h := newHarness(t)
	parent, child := h.returned()
	h.pass()
	files := domain.KeptIgnored + `"web/node_modules/", ".env"`
	h.keep(child, child, files)
	if err := h.db.SetPublishRefusal(h.ctx, domain.PublishRefusal{Run: child, Key: child, Workspace: h.ws.ID, Branch: "cloudfield/" + string(child),
		Outcome: domain.PublishCheckoutKept, Failure: files, Size: 800157696, Whole: true, UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	h.settle()
	last := h.mail.sent[len(h.mail.sent)-1]
	want := "Subsession " + string(child) + " (adversarial review) reported success and ended. All its commits are on a branch. Cloudfield removed its sandbox and keeps its checkout for the files git ignores.\n" +
		"A message opens it again in the same conversation, with those files: aether-internal send --to " + string(child) + " --body <text>\n" +
		"To delete the checkout with those files, which cannot be undone: aether-internal subsession discard --run-id " + string(child) + "\n" +
		"Branch cloudfield/" + string(child) + ", 763.1 MiB on the server: " + files
	if last.to != parent || last.body != want {
		t.Fatalf("the notice reads\n%s\nwant\n%s", last.body, want)
	}

	listed, err := h.svc.HandleAgent(h.ctx, parent, protocol.MethodChildList, nil)
	if err != nil {
		t.Fatal(err)
	}
	if kids := listed.(protocol.ChildListResult).Children; len(kids) != 1 || len(kids[0].KeptCheckouts) != 1 || kids[0].KeptCheckouts[0].Bytes == nil || *kids[0].KeptCheckouts[0].Bytes != 800157696 {
		t.Fatalf("the list shows %+v, want the checkout with its size", kids)
	}

	// Its checkout, kept for the files alone, does not stand in the way of
	// its commits.
	h.git.keptErr = errors.New("which holds work its branch lacks")
	if _, err := h.svc.HandleAgent(h.ctx, parent, protocol.MethodChildFetch, []byte(`{"run_id":"`+string(child)+`"}`)); err != nil {
		t.Fatalf("fetch = %v", err)
	}
}
