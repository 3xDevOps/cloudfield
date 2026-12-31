package sshd

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type fetchingMirrors struct {
	*mirrorRPCFake
	fetch func()
}

func (f fetchingMirrors) WarmAhead(context.Context, domain.WorkspaceID) error {
	f.fetch()
	return nil
}

func TestCloseCheckDoesNotApplyAPreviousBranchesMerge(t *testing.T) {
	e := newTestEnv(t, nil)
	r := &domain.Run{Branch: "backup", WorkingBranch: "new-feature", BaseBranch: "develop", BaseCommit: "base", LastCommit: "local"}
	prior := &store.RunPullRequest{State: "merged", HeadBranch: "old-feature"}
	if merged, _ := e.srv.workMerged(t.Context(), r, []*store.RunPullRequest{prior}, false); merged {
		t.Fatal("a different branch's PR suggested closing this work as merged")
	}
}

func TestCloseCheckStartingPRMergeNeedsEvidenceOfLocalWork(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	merged := time.Now().UTC()
	r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "continue PR", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning,
		Branch: "backup", WorkingBranch: "feature", BaseBranch: "main", BaseCommit: "original", BaseCheckedAt: merged.Add(-2 * time.Hour), LastCommit: "fix", LastCommitAt: merged.Add(-time.Hour),
		StartPR: &domain.BranchPR{Repository: "acme/api", Number: 42, HeadRepository: "fork/api", HeadBranch: "feature", BaseBranch: "main"}}
	if err := e.db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := e.db.ObserveRunPullRequest(ctx, &store.RunPullRequest{RunID: r.ID, Repository: "acme/api", Number: 42, State: "merged", HeadBranch: "feature",
		URL: "https://github.com/acme/api/pull/42", MergedAt: &merged, ObservedAt: merged}); err != nil {
		t.Fatal(err)
	}
	warnings, landed, err := e.srv.workWarnings(ctx, e.srv.cfg.Carry.Reads(carry.Person(e.member.ID)), r, "")
	if err != nil || landed || len(warnings) != 1 || warnings[0].Kind != protocol.CloseWarningUnmergedWork {
		t.Fatalf("PR merged without local fix: warnings=%+v landed=%v err=%v", warnings, landed, err)
	}
	e.git.land("fix")
	warnings, landed, err = e.srv.workWarnings(ctx, e.srv.cfg.Carry.Reads(carry.Person(e.member.ID)), r, "")
	if err != nil || !landed || len(warnings) != 0 {
		t.Fatalf("base now holds local fix: warnings=%+v landed=%v err=%v", warnings, landed, err)
	}
}

func TestRunCloseCheckKinds(t *testing.T) {
	t.Parallel()
	var fetch func()
	e := newTestEnv(t, func(c *Config) {
		c.Services.Mirrors = fetchingMirrors{&mirrorRPCFake{}, func() { fetch() }}
	})
	// The merge of "dddd" reaches the server's repository only with a fetch.
	fetch = func() { e.git.land("dddd") }
	ctx := context.Background()
	db := e.db
	committed := time.Now().Add(-2 * time.Hour)
	observed := time.Date(2026, 11, 3, 18, 20, 0, 0, time.UTC)
	newRun := func(title string, mod func(*domain.Run)) *domain.Run {
		r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: title, Title: title, Harness: "claude",
			Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/run-" + title}
		if mod != nil {
			mod(r)
		}
		if err := db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	finished := func(r *domain.Run) { r.Status = domain.RunCompleted }
	pushed := func(r *domain.Run) { r.BaseCommit, r.LastCommit, r.LastCommitAt = "aaaa", "bbbb", committed }
	pr := func(r *domain.Run, number int, state string, merged *time.Time) {
		if err := db.RecordRunPullRequest(ctx, &store.RunPullRequest{RunID: r.ID, Repository: "acme/api", Number: number,
			URL: fmt.Sprintf("https://github.com/acme/api/pull/%d", number), State: state, MergedAt: merged, ObservedAt: observed}); err != nil {
			t.Fatal(err)
		}
	}
	mail := func(from, to *domain.Run, at time.Time) {
		if err := db.AppendRunMessage(ctx, &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: from.ID, ToRun: to.ID, Body: "hi",
			Kind: store.RunMessageKindMessage, CreatedAt: at}, 100); err != nil {
			t.Fatal(err)
		}
	}
	reply := func(from, to *domain.Run) {
		if err := db.AppendRunMessage(ctx, &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: from.ID, ToRun: to.ID, Body: "done",
			Kind: store.RunMessageKindReply, CorrelationID: "q-1", CreatedAt: time.Now().Add(-2 * time.Hour)}, 100); err != nil {
			t.Fatal(err)
		}
	}
	read := func(to *domain.Run) {
		_, token, _, err := db.DeliverRunMessages(ctx, to.ID, "", 100)
		if err == nil {
			_, _, _, err = db.DeliverRunMessages(ctx, to.ID, token, 100)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	await := func(owner, target *domain.Run) {
		now := time.Now()
		key := "wait-" + string(owner.ID)
		spec := "run:" + string(target.ID) + ":finished"
		if _, err := db.RecordWaitingReport(ctx, &store.CoordStateReport{RunID: owner.ID, IdempotencyKey: key, Outcome: protocol.CoordOutcomeWaiting,
			WaitingFor: "agents", Until: []string{spec}}, []*store.RunWait{{
			Watch: store.Watch{MemberID: owner.MemberID, WorkspaceID: owner.WorkspaceID, TargetKind: protocol.WatchTargetRun, TargetTitle: spec,
				Conditions: []string{protocol.WaitKindRunFinished}, Source: protocol.WatchSourceAgent, CreatedAt: now, UpdatedAt: now,
				ExpiresAt: now.Add(time.Hour), NextCheckAt: &now},
			Spec: spec, Kind: protocol.WaitKindRunFinished, TargetRun: target.ID}}); err != nil {
			t.Fatal(err)
		}
		if err := db.MarkCoordStateReportApplied(ctx, owner.ID, key); err != nil {
			t.Fatal(err)
		}
	}
	child := func(parent *domain.Run, title string, status domain.RunStatus) *domain.Run {
		c, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: parent.ID, RootRunID: parent.ID,
			TreeKey: string(parent.ID), WorkspaceID: e.ws.ID, OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude",
			Mode: domain.LaunchTUI, Purpose: "help", Task: "help", IdempotencyKey: title, RequestHash: "h"})
		if err != nil {
			t.Fatal(err)
		}
		r := &domain.Run{ID: c.RunID, WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: title, Title: title, Harness: "claude",
			Mode: domain.LaunchTUI, Status: status, Branch: "cloudfield/run-" + title}
		if err := db.CreateRunWithID(ctx, r); err != nil {
			t.Fatal(err)
		}
		if err := db.SetChildState(ctx, c.RunID, domain.ChildStarted, "", domain.ChildQueued, domain.ChildLaunching); err != nil {
			t.Fatal(err)
		}
		return r
	}

	quiet := newRun("quiet", finished)
	protected := newRun("protected", func(r *domain.Run) { r.Protected = true })
	openPR := newRun("open-pr", pushed)
	pr(openPR, 7, "open", nil)
	unmerged := newRun("unmerged", pushed)
	pr(unmerged, 8, "closed", nil)
	mergedBefore := committed.Add(-time.Hour)
	stale := newRun("stale-merge", pushed)
	pr(stale, 9, "merged", &mergedBefore)
	mergedAfter := committed.Add(time.Hour)
	shipped := newRun("shipped", pushed)
	pr(shipped, 10, "merged", &mergedAfter)
	if err := db.ObserveRunPullRequest(ctx, &store.RunPullRequest{RunID: shipped.ID, Repository: "acme/api", Number: 10, State: "merged", HeadSHA: shipped.LastCommit, ObservedAt: observed}); err != nil {
		t.Fatal(err)
	}
	// No pull request is recorded: the base branch holds the commit.
	squashed := newRun("squashed", func(r *domain.Run) {
		r.BaseBranch, r.BaseCommit, r.LastCommit, r.LastCommitAt = "main", "aaaa", "cccc", committed
	})
	e.git.land("cccc")
	behind := newRun("behind", func(r *domain.Run) {
		r.BaseBranch, r.BaseCommit, r.LastCommit, r.LastCommitAt = "main", "aaaa", "dddd", committed
	})
	ahead := newRun("ahead", func(r *domain.Run) {
		r.BaseBranch, r.BaseCommit, r.LastCommit, r.LastCommitAt = "main", "aaaa", "eeee", committed
	})
	unreadable := newRun("unreadable", func(r *domain.Run) {
		r.BaseBranch, r.BaseCommit, r.LastCommit, r.LastCommitAt = "main", "aaaa", "unreadable", committed
	})
	mailed := newRun("mailed", finished)
	mail(quiet, mailed, time.Now().Add(-5*time.Minute))
	read(mailed)
	mail(quiet, mailed, time.Now().Add(-2*time.Hour))
	mail(quiet, quiet, time.Now())
	mail(quiet, shipped, time.Now().Add(-2*time.Hour))
	read(shipped)
	awaited := newRun("awaited", finished)
	coordinator := newRun("coordinator", nil)
	await(coordinator, awaited)
	ended := newRun("ended", func(r *domain.Run) { r.Status = domain.RunAbandoned })
	await(ended, quiet)
	parent := newRun("parent", nil)
	kid := child(parent, "kid", domain.RunRunning)
	child(parent, "done-kid", domain.RunMerged)
	accepted := child(parent, "accepted-kid", domain.RunCompleted)
	if _, _, err := db.SetRunReview(ctx, accepted.ID, domain.ReviewAccepted, ""); err != nil {
		t.Fatal(err)
	}
	// A stopped subsession closes with its parent but is no longer open:
	// it is listed, not counted, for its open pull request.
	stopped := child(parent, "stopped-kid", domain.RunCompleted)
	pr(stopped, 13, "open", nil)
	endedKids := newRun("ended-kids", nil)
	gone := child(endedKids, "gone-kid", domain.RunCompleted)
	pr(gone, 14, "open", nil)
	child(endedKids, "idle-kid", domain.RunCompleted)
	extra := newRun("extra-merge", pushed)
	if err := db.RecordRunPullRequest(ctx, &store.RunPullRequest{RunID: extra.ID, RepoWorkspace: "ws-other", Repository: "acme/web", Number: 3,
		URL: "https://github.com/acme/web/pull/3", State: "merged", MergedAt: &mergedAfter, ObservedAt: observed}); err != nil {
		t.Fatal(err)
	}
	family := newRun("family", nil)
	member := child(family, "family-kid", domain.RunRunning)
	mail(family, member, time.Now().Add(-5*time.Minute))
	read(member)
	reply(quiet, member)
	lead := newRun("lead", nil)
	worker := child(lead, "worker", domain.RunRunning)
	pr(worker, 11, "open", nil)
	queued, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: lead.ID, RootRunID: lead.ID, TreeKey: string(lead.ID),
		WorkspaceID: e.ws.ID, OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: "later",
		Task: "later", IdempotencyKey: "queued", RequestHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	helper := child(worker, "helper", domain.RunRunning)
	pr(helper, 12, "open", nil)
	await(helper, worker)
	await(worker, lead)
	if err := db.SetRunProtected(ctx, helper.ID, true); err != nil {
		t.Fatal(err)
	}
	watcher := newRun("watcher", nil)
	await(watcher, worker)
	await(lead, worker)

	t.Run("fetches the base branch", func(t *testing.T) {
		// The merge reaches the server's repository only with the fetch.
		var res protocol.RunCloseCheckResult
		if err := controlClient(t, e).Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{string(behind.ID)}}, &res); err != nil {
			t.Fatal(err)
		}
		if len(res.Runs) != 1 || !res.Runs[0].MergedPullRequest || len(res.Runs[0].Warnings) != 0 {
			t.Errorf("run.close_check after the fetch = %+v, want merged with no warning", res.Runs)
		}
	})
	for _, c := range []struct {
		run     *domain.Run
		outcome string
		want    []protocol.CloseWarning
	}{
		{quiet, "", nil},
		{protected, "", []protocol.CloseWarning{{Kind: "protected", Detail: "Protected: only its owner or an admin can steer, message or close it"}}},
		{openPR, "", []protocol.CloseWarning{{Kind: "pull_request", Detail: "Pull request acme/api#7 was open, not merged, when Cloudfield last checked 2026-11-03T18:20:00Z. Closing leaves it open", URL: "https://github.com/acme/api/pull/7", Number: 7, ObservedAt: "2026-11-03T18:20:00Z"}}},
		{unmerged, "", []protocol.CloseWarning{{Kind: "unmerged_work", Detail: "Commits on cloudfield/run-unmerged are not merged into its base branch. The branch stays; merge it or open a pull request"}}},
		{unmerged, "merged", nil},
		{stale, "", []protocol.CloseWarning{{Kind: "unmerged_work", Detail: "Commits on cloudfield/run-stale-merge are not merged into its base branch. The branch stays; merge it or open a pull request"}}},
		{shipped, "", nil},
		{squashed, "", nil},
		{behind, "", nil},
		{ahead, "", []protocol.CloseWarning{{Kind: "unmerged_work", Detail: "Commits on cloudfield/run-ahead are not merged into main. The branch stays; merge it or open a pull request"}}},
		{unreadable, "", []protocol.CloseWarning{{Kind: "unmerged_work", Unconfirmed: true, Detail: "Could not confirm that commits on cloudfield/run-unreadable are merged into main. The branch stays. Check again"}}},
		{extra, "", []protocol.CloseWarning{{Kind: "unmerged_work", Detail: "Commits on cloudfield/run-extra-merge are not merged into its base branch. The branch stays; merge it or open a pull request"}}},
		{mailed, "", []protocol.CloseWarning{{Kind: "messages", Count: 2, RunIDs: []string{string(quiet.ID)},
			Detail: "2 messages from " + string(quiet.ID) + " (quiet) are unread or arrived in the last 30 minutes. Closing means the agent never reads any still unread"}}},
		{member, "", nil},
		{awaited, "", []protocol.CloseWarning{{Kind: "awaited", RunIDs: []string{string(coordinator.ID)},
			Detail: "Waiting for it to finish: " + string(coordinator.ID) + " (coordinator). Closing wakes them with its outcome"}}},
		{parent, "", []protocol.CloseWarning{{Kind: "subsessions", Count: 1, RunIDs: []string{string(kid.ID), string(stopped.ID)}, EndedRunIDs: []string{string(stopped.ID)},
			Detail: "2 subsessions close with it: " + string(kid.ID) + " (kid), " + string(stopped.ID) + " (stopped-kid)"},
			{Kind: "pull_request", Subsession: string(stopped.ID), URL: "https://github.com/acme/api/pull/13", Number: 13, ObservedAt: "2026-11-03T18:20:00Z",
				Detail: "Pull request acme/api#13 was open, not merged, when Cloudfield last checked 2026-11-03T18:20:00Z. Closing leaves it open"}}},
		{endedKids, "", []protocol.CloseWarning{{Kind: "subsessions", RunIDs: []string{string(gone.ID)}, EndedRunIDs: []string{string(gone.ID)},
			Detail: "1 subsession close with it: " + string(gone.ID) + " (gone-kid)"},
			{Kind: "pull_request", Subsession: string(gone.ID), URL: "https://github.com/acme/api/pull/14", Number: 14, ObservedAt: "2026-11-03T18:20:00Z",
				Detail: "Pull request acme/api#14 was open, not merged, when Cloudfield last checked 2026-11-03T18:20:00Z. Closing leaves it open"}}},
		{lead, "", []protocol.CloseWarning{
			{Kind: "subsessions", Count: 3, RunIDs: []string{string(worker.ID), string(queued.RunID), string(helper.ID)},
				Detail: "3 subsessions close with it: " + string(worker.ID) + " (worker), " + string(queued.RunID) + " (queued), " + string(helper.ID) + " (helper)"},
			{Kind: "pull_request", Subsession: string(worker.ID), URL: "https://github.com/acme/api/pull/11", Number: 11, ObservedAt: "2026-11-03T18:20:00Z",
				Detail: "Pull request acme/api#11 was open, not merged, when Cloudfield last checked 2026-11-03T18:20:00Z. Closing leaves it open"},
			{Kind: "awaited", Subsession: string(worker.ID), RunIDs: []string{string(watcher.ID)},
				Detail: "Waiting for it to finish: " + string(watcher.ID) + " (watcher). Closing wakes them with its outcome"},
			{Kind: "pull_request", Subsession: string(helper.ID), URL: "https://github.com/acme/api/pull/12", Number: 12, ObservedAt: "2026-11-03T18:20:00Z",
				Detail: "Pull request acme/api#12 was open, not merged, when Cloudfield last checked 2026-11-03T18:20:00Z. Closing leaves it open"},
			{Kind: "protected", Subsession: string(helper.ID), Detail: "Protected: only its owner or an admin can steer, message or close it"},
		}},
	} {
		t.Run(c.run.Title+"/"+c.outcome, func(t *testing.T) {
			var res protocol.RunCloseCheckResult
			if err := controlClient(t, e).Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{string(c.run.ID)}, Outcome: c.outcome}, &res); err != nil {
				t.Fatal(err)
			}
			want := c.want
			if want == nil {
				want = []protocol.CloseWarning{}
			}
			if len(res.Runs) != 1 || res.Runs[0].RunID != string(c.run.ID) || res.Runs[0].Error != nil || !reflect.DeepEqual(res.Runs[0].Warnings, want) {
				t.Errorf("run.close_check = %+v, want warnings %+v", res.Runs, want)
			}
		})
	}
	t.Run("merged pull request", func(t *testing.T) {
		ids := []string{string(shipped.ID), string(stale.ID), string(extra.ID), string(unmerged.ID), string(squashed.ID), string(ahead.ID)}
		var res protocol.RunCloseCheckResult
		if err := controlClient(t, e).Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: ids}, &res); err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, check := range res.Runs {
			got[check.RunID] = check.MergedPullRequest
		}
		want := map[string]bool{string(shipped.ID): true, string(stale.ID): false, string(extra.ID): false, string(unmerged.ID): false,
			string(squashed.ID): true, string(ahead.ID): false}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("merged_pull_request = %v, want %v (the base branch holds the last commit, or a merged pull request of the run's own repository does)", got, want)
		}
	})

	t.Run("idle since", func(t *testing.T) {
		quietSince := time.Now().UTC().Truncate(time.Second)
		if _, err := db.UpdateRunStatus(ctx, quiet.ID, domain.RunNeedsAttention, "agent replied", domain.ActivityAnswered, nil, nil); err != nil {
			t.Fatal(err)
		}
		var res protocol.RunCloseCheckResult
		if err := controlClient(t, e).Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{string(quiet.ID)}}, &res); err != nil {
			t.Fatal(err)
		}
		since, err := time.Parse(time.RFC3339, res.Runs[0].IdleSince)
		if err != nil || since.Before(quietSince) || since.After(time.Now().Add(time.Second)) {
			t.Errorf("idle_since = %q (%v), want the time of its last change, about %s", res.Runs[0].IdleSince, err, quietSince)
		}

		used := quietSince.Add(-36 * time.Hour)
		if err = db.SetRunsLastUsed(ctx, map[domain.RunID]time.Time{quiet.ID: used}); err != nil {
			t.Fatal(err)
		}
		if err = controlClient(t, e).Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{string(quiet.ID)}}, &res); err != nil {
			t.Fatal(err)
		}
		if want := used.Format(time.RFC3339); res.Runs[0].IdleSince != want {
			t.Errorf("idle_since = %q, want %s, when a person last used it", res.Runs[0].IdleSince, want)
		}
	})
}

// run.close_check reads like run.get: any approved member checks any run,
// even another's protected one; an id that names no run fails alone.
func TestRunCloseCheckAuthorization(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	if err := e.store.SetRunProtected(context.Background(), e.run.ID, true); err != nil {
		t.Fatal(err)
	}
	bob, _ := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	c := controlAs(t, e, bob)
	var res protocol.RunCloseCheckResult
	if err := c.Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{string(e.run.ID), "run-missing", string(e.run.ID)}}, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Runs) != 2 || res.Runs[0].Error != nil || len(res.Runs[0].Warnings) != 1 || res.Runs[0].Warnings[0].Kind != protocol.CloseWarningProtected {
		t.Fatalf("a collaborator's check of a protected run = %+v", res.Runs)
	}
	if got := res.Runs[1]; got.Error == nil || got.Error.Code != protocol.CodeNotFound || len(got.Warnings) != 0 {
		t.Fatalf("a check of a missing run = %+v, want a not-found error for it alone", got)
	}

	pending, _ := addMember(t, e, "Pat", domain.RoleCollaborator, true)
	var pe *protocol.Error
	if err := controlAs(t, e, pending).Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{string(e.run.ID)}}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("a pending member's check = %v, want CodeDenied", err)
	}
	ids := make([]string, protocol.MaxCloseCheckRuns+1)
	for i := range ids {
		ids[i] = string(e.run.ID)
	}
	if err := c.Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: ids}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidParams {
		t.Fatalf("a check of %d runs = %v, want CodeInvalidParams", len(ids), err)
	}
}

type childReadFails struct {
	store.Store
	store.IdentityStore
	fail domain.RunID
}

func (s childReadFails) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if id == s.fail {
		return nil, errors.New("store: get session: disk I/O error")
	}
	return s.Store.GetRun(ctx, id)
}

// A subsession that cannot be read fails the check for its parent rather
// than leaving out what closing it would affect.
func TestRunCloseCheckChildReadFails(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	db := e.db
	c, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: e.run.ID, RootRunID: e.run.ID, TreeKey: string(e.run.ID),
		WorkspaceID: e.ws.ID, OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: "help",
		Task: "help", IdempotencyKey: "kid", RequestHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRunWithID(ctx, &domain.Run{ID: c.RunID, WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "kid", Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/run-kid"}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetChildState(ctx, c.RunID, domain.ChildStarted, "", domain.ChildQueued, domain.ChildLaunching); err != nil {
		t.Fatal(err)
	}
	e.srv.cfg.Store = childReadFails{Store: e.store, IdentityStore: e.db, fail: c.RunID}
	var res protocol.RunCloseCheckResult
	if err := controlClient(t, e).Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{string(e.run.ID)}}, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Runs) != 1 || res.Runs[0].Error == nil || !strings.Contains(res.Runs[0].Error.Message, "disk I/O error") {
		t.Fatalf("a check whose subsession cannot be read = %+v, want its error", res.Runs)
	}
}

type runGone struct {
	store.Store
	store.IdentityStore
	gone domain.RunID
}

func (s runGone) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	if id == s.gone {
		return nil, fmt.Errorf("store: get session %s: %w", id, store.ErrNotFound)
	}
	return s.Store.GetRun(ctx, id)
}

// A sender deleted after the check listed it is counted, not named: only a
// subsession may be missing because it is still queued.
func TestRunCloseCheckLeavesOutADeletedSender(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	sender := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "sender", Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/run-sender"}
	if err := e.db.CreateRun(ctx, sender); err != nil {
		t.Fatal(err)
	}
	if err := e.db.AppendRunMessage(ctx, &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: sender.ID, ToRun: e.run.ID, Body: "hi",
		Kind: store.RunMessageKindMessage, CreatedAt: time.Now()}, 100); err != nil {
		t.Fatal(err)
	}
	e.srv.cfg.Store = runGone{Store: e.store, IdentityStore: e.db, gone: sender.ID}
	var res protocol.RunCloseCheckResult
	if err := controlClient(t, e).Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{string(e.run.ID)}}, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Runs) != 1 {
		t.Fatalf("close check = %+v", res.Runs)
	}
	for _, w := range res.Runs[0].Warnings {
		if w.Kind == protocol.CloseWarningMessages && (len(w.RunIDs) != 0 || strings.Contains(w.Detail, string(sender.ID))) {
			t.Fatalf("messages warning = %+v, want the deleted sender counted, not named", w)
		}
	}
}

func TestWorkMergedKeepsToItsTimeAndItsFetches(t *testing.T) {
	t.Parallel()
	git := &fakeGit{}
	git.land("cccc")
	s := &Server{cfg: Config{Git: git, closeLimits: roomyCloseLimits}}
	run := &domain.Run{ID: "run-1", WorkspaceID: "ws-1", BaseBranch: "main", BaseCommit: "aaaa", LastCommit: "cccc"}
	if merged, _ := s.workMerged(context.Background(), run, nil, true); !merged {
		t.Fatal("a commit the base branch holds reads as not merged")
	}
	spent := context.WithValue(context.Background(), landedByKey{}, time.Now().Add(-time.Second))
	if merged, doubt := s.workMerged(spent, run, nil, true); merged || doubt != mergeNotInTime {
		t.Fatalf("a request past its time = merged %v, %q, want %q", merged, doubt, mergeNotInTime)
	}
	run.LastCommit = "dddd"
	if merged, doubt := s.workMerged(context.Background(), run, nil, true); merged || doubt != "" {
		t.Fatalf("a commit no branch holds, read in time = merged %v, %q, want not merged and no doubt", merged, doubt)
	}
	run.LastCommit = "unreadable"
	if merged, doubt := s.workMerged(context.Background(), run, nil, true); merged || doubt != mergeNotRead {
		t.Fatalf("a repository that fails = merged %v, %q, want %q", merged, doubt, mergeNotRead)
	}

	if !s.claimLandedRefresh("ws-1") || s.claimLandedRefresh("ws-1") {
		t.Fatal("want the first fetch of a workspace claimed and the next one refused")
	}
	// A refused check does not push the next fetch back.
	started := time.Now().Add(-landedRefreshEvery + 5*time.Second)
	s.landedRefreshed["ws-1"] = started
	if s.claimLandedRefresh("ws-1") || !s.landedRefreshed["ws-1"].Equal(started) {
		t.Fatal("a check inside the window claimed a fetch or moved the window")
	}
	s.landedRefreshed["ws-1"] = time.Now().Add(-landedRefreshEvery)
	if !s.claimLandedRefresh("ws-1") {
		t.Fatal("no fetch once the last one is old")
	}
}

func TestCloseCheckNeedsTheMergedHead(t *testing.T) {
	e := newTestEnv(t, nil)
	run := &domain.Run{WorkspaceID: e.ws.ID, BaseBranch: "main", BaseCommit: "base", LastCommit: "saved", LastCommitAt: time.Now().Add(-time.Hour)}
	merged := time.Now()
	pr := &store.RunPullRequest{State: "merged", MergedAt: &merged}
	if landed, _ := e.srv.workMerged(t.Context(), run, []*store.RunPullRequest{pr}, false); landed {
		t.Fatal("merge time alone covered a commit saved after the last push")
	}
	pr.HeadSHA = "pushed"
	if landed, _ := e.srv.workMerged(t.Context(), run, []*store.RunPullRequest{pr}, false); landed {
		t.Fatal("a different merged head covered a workspace-only commit")
	}
	pr.HeadSHA = run.LastCommit
	if landed, _ := e.srv.workMerged(t.Context(), run, []*store.RunPullRequest{pr}, false); !landed {
		t.Fatal("matching merged head did not cover the commit")
	}
}

// Mail a subsession sends its lead is stored quiet and wakes no lead whose
// success stands, so it stays unread on a finished lead.
func TestRunCloseCheckHeldSubsessionMail(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	db := e.db
	newRun := func(title string) *domain.Run {
		r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: title, Title: title, Harness: "claude",
			Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/run-" + title}
		if err := db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	succeeded := func(r *domain.Run) {
		if _, err := db.UpdateRunStatus(ctx, r.ID, domain.RunRunning, "agent reported success", domain.ActivityFinished, nil, nil); err != nil {
			t.Fatal(err)
		}
		if _, _, err := db.SetRunReview(ctx, r.ID, domain.ReviewReady, ""); err != nil {
			t.Fatal(err)
		}
	}
	child := func(parent *domain.Run, title string, status domain.RunStatus) *domain.Run {
		c, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: parent.ID, RootRunID: parent.ID,
			TreeKey: string(parent.ID), WorkspaceID: e.ws.ID, OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude",
			Mode: domain.LaunchTUI, Purpose: "help", Task: "help", IdempotencyKey: title, RequestHash: "h"})
		if err != nil {
			t.Fatal(err)
		}
		r := &domain.Run{ID: c.RunID, WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: title, Title: title, Harness: "claude",
			Mode: domain.LaunchTUI, Status: status, Branch: "cloudfield/run-" + title}
		if err = db.CreateRunWithID(ctx, r); err != nil {
			t.Fatal(err)
		}
		if err = db.SetChildState(ctx, c.RunID, domain.ChildStarted, "", domain.ChildQueued, domain.ChildLaunching); err != nil {
			t.Fatal(err)
		}
		return r
	}
	mail := func(from, to *domain.Run, quiet bool) {
		if err := db.AppendRunMessage(ctx, &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: from.ID, ToRun: to.ID, Body: "ended",
			Kind: store.RunMessageKindMessage, Quiet: quiet, CreatedAt: time.Now()}, 100); err != nil {
			t.Fatal(err)
		}
	}
	check := func(r *domain.Run) []protocol.CloseWarning {
		t.Helper()
		var res protocol.RunCloseCheckResult
		if err := controlClient(t, e).Call(protocol.MethodRunCloseCheck, protocol.RunCloseCheckParams{RunIDs: []string{string(r.ID)}}, &res); err != nil {
			t.Fatal(err)
		}
		if len(res.Runs) != 1 || res.Runs[0].Error != nil {
			t.Fatalf("run.close_check = %+v", res.Runs)
		}
		return res.Runs[0].Warnings
	}
	messages := func(r *domain.Run) string {
		return "1 message from " + string(r.ID) + " (" + r.Title + ") is unread or arrived in the last 30 minutes. Closing means the agent never reads any still unread"
	}

	t.Run("finished lead, ended subsessions", func(t *testing.T) {
		lead := newRun("lead")
		for _, title := range []string{"one", "two"} {
			mail(child(lead, title, domain.RunCompleted), lead, true)
		}
		succeeded(lead)
		if got := check(lead); len(got) != 0 {
			t.Fatalf("warnings = %+v, want none: the subsessions' end mail is held from waking the lead", got)
		}
		peer := newRun("peer")
		mail(peer, lead, false)
		want := []protocol.CloseWarning{{Kind: protocol.CloseWarningMessages, Count: 1, RunIDs: []string{string(peer.ID)}, Detail: messages(peer)}}
		if got := check(lead); !reflect.DeepEqual(got, want) {
			t.Fatalf("warnings = %+v, want only the peer's message %+v", got, want)
		}
	})
	t.Run("working lead, ended subsession", func(t *testing.T) {
		lead := newRun("working-lead")
		done := child(lead, "done", domain.RunCompleted)
		mail(done, lead, true)
		want := []protocol.CloseWarning{{Kind: protocol.CloseWarningMessages, Count: 1, RunIDs: []string{string(done.ID)}, Detail: messages(done)}}
		if got := check(lead); !reflect.DeepEqual(got, want) {
			t.Fatalf("warnings = %+v, want the unread report %+v", got, want)
		}
	})
	t.Run("finished lead, open subsession", func(t *testing.T) {
		lead := newRun("waiting-lead")
		open := child(lead, "open", domain.RunRunning)
		mail(open, lead, true)
		succeeded(lead)
		want := []protocol.CloseWarning{
			{Kind: protocol.CloseWarningMessages, Count: 1, RunIDs: []string{string(open.ID)}, Detail: messages(open)},
			{Kind: protocol.CloseWarningSubsessions, Count: 1, RunIDs: []string{string(open.ID)},
				Detail: "1 subsession close with it: " + string(open.ID) + " (open)"},
		}
		if got := check(lead); !reflect.DeepEqual(got, want) {
			t.Fatalf("warnings = %+v, want %+v", got, want)
		}
	})
}
