package sshd

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/overlap"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// TestSessionReadsStayBoundedAsHistoryGrows ages a server the way a busy
// one ages: finished sessions with long tasks pile up in more and more
// workspaces, and the open ones change more and more of the same files.
// What a dashboard reads when it loads (run.list and run.overlaps, as
// hydrate in web/src/store/sync.ts issues them) and what one overlap change
// stores must not grow with it.
func TestSessionReadsStayBoundedAsHistoryGrows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	logPath := filepath.Join(t.TempDir(), "events.db")
	log, err := events.OpenSQLiteLog(logPath)
	if err != nil {
		t.Fatalf("event log: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })
	// The stored bytes, which a read of the log through its payload type
	// would shorten.
	stored, err := sql.Open("sqlite", "file:"+logPath+"?mode=ro")
	if err != nil {
		t.Fatalf("open event log: %v", err)
	}
	t.Cleanup(func() { _ = stored.Close() })
	bus, err := events.NewInProc(ctx, log)
	if err != nil {
		t.Fatalf("bus: %v", err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	var idx *overlap.Index
	e := newTestEnv(t, func(c *Config) {
		c.Bus = bus
		idx = overlap.NewIndex(bus, c.Store, log)
		c.Services.Overlaps = idx
	})
	if err = idx.Start(ctx); err != nil {
		t.Fatalf("index start: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })

	const open = 12
	task := strings.Repeat("Port the billing export to the new ledger tables and keep the nightly job green.\n", 60)
	live := []domain.RunID{e.run.ID}
	for i := 1; i < open; i++ {
		r := &domain.Run{
			WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: task, Harness: "claude",
			Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: fmt.Sprintf("cloudfield/open-%d", i),
		}
		if err = e.store.CreateRun(ctx, r); err != nil {
			t.Fatalf("create open session: %v", err)
		}
		live = append(live, r.ID)
	}
	finished := 0
	workspaces := []domain.WorkspaceID{e.ws.ID}
	age := func(sessions, files, spread int) {
		t.Helper()
		for len(workspaces) < spread {
			w := &domain.Workspace{Name: fmt.Sprintf("billing-%d", len(workspaces)), BaseBranch: "main"}
			if err = e.store.CreateWorkspace(ctx, w); err != nil {
				t.Fatalf("create workspace: %v", err)
			}
			workspaces = append(workspaces, w.ID)
		}
		for ; finished < sessions; finished++ {
			at := time.Now().UTC()
			r := &domain.Run{
				WorkspaceID: workspaces[finished%len(workspaces)], MemberID: e.member.ID, Task: task, Harness: "claude",
				Mode: domain.LaunchTUI, Status: domain.RunMerged, Branch: fmt.Sprintf("cloudfield/done-%d", finished),
				FinishedAt: &at,
			}
			if err = e.store.CreateRun(ctx, r); err != nil {
				t.Fatalf("create finished session: %v", err)
			}
		}
		changed := make([]events.FileDiffStat, files)
		for i := range changed {
			changed[i] = events.FileDiffStat{Path: fmt.Sprintf("internal/billing/ledger/export_%05d.go", i), Additions: 1}
		}
		for _, id := range live {
			if _, err = bus.Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: id, Payload: events.RunDiffPayload{Files: changed}}); err != nil {
				t.Fatalf("publish diff: %v", err)
			}
		}
	}

	c := controlClient(t, e)
	read := func(method string) json.RawMessage {
		t.Helper()
		var raw json.RawMessage
		if cerr := c.Call(method, struct{}{}, &raw); cerr != nil {
			t.Fatalf("%s: %v", method, cerr)
		}
		return raw
	}
	// The radar has caught up once every open session sees every other one
	// on all the files of this round.
	settled := func(files int) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			entries, oerr := idx.Overlaps(ctx)
			if oerr != nil {
				t.Fatalf("overlaps: %v", oerr)
			}
			done := len(entries) == open
			for _, entry := range entries {
				done = done && len(entry.With) == open-1
				for _, p := range entry.With {
					done = done && len(p.Files) == files
				}
			}
			if done {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the radar did not settle on %d shared files", files)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	type sizes struct{ load, event int }
	measure := func(sessions, files, spread int) sizes {
		t.Helper()
		age(sessions, files, spread)
		settled(files)
		got := sizes{load: len(read(protocol.MethodRunList)) + len(read(protocol.MethodRunOverlaps))}
		if rerr := stored.QueryRowContext(ctx, `SELECT COALESCE(MAX(length(CAST(payload AS BLOB))), 0) FROM events WHERE type = ?`,
			events.TypeRunOverlap).Scan(&got.event); rerr != nil {
			t.Fatalf("read event log: %v", rerr)
		}
		if got.event == 0 {
			t.Fatal("no run.overlap event was stored")
		}
		return got
	}

	const (
		loadBound  = 512 << 10
		eventBound = 8 << 10
	)
	small := measure(1500, 400, 3)
	large := measure(3000, 800, 24)
	t.Logf("dashboard load %d then %d bytes, largest run.overlap event %d then %d bytes", small.load, large.load, small.event, large.event)
	for name, got := range map[string]sizes{"1500 finished sessions in 3 workspaces, 400 shared files": small, "3000 finished sessions in 24 workspaces, 800 shared files": large} {
		if got.load > loadBound {
			t.Errorf("dashboard load with %s = %d bytes, want at most %d", name, got.load, loadBound)
		}
		if got.event > eventBound {
			t.Errorf("largest run.overlap event with %s = %d bytes, want at most %d", name, got.event, eventBound)
		}
	}
	if grown := large.load - small.load; grown > small.load/20 {
		t.Errorf("dashboard load grew %d bytes (%d to %d) when the history doubled and its workspaces grew eightfold, want it to stay put", grown, small.load, large.load)
	}

	// One pair's own read still names every shared file.
	var all, one protocol.RunOverlapsResult
	if err = c.Call(protocol.MethodRunOverlaps, struct{}{}, &all); err != nil {
		t.Fatalf("run.overlaps: %v", err)
	}
	first := all.Overlaps[0]
	if peer := first.With[0]; len(peer.Files) != events.OverlapSampleFiles || peer.FileCount != 800 || first.FileCount != 800 {
		t.Fatalf("run.overlaps peer = %d files of %d, session %d; want %d of 800 and 800", len(peer.Files), peer.FileCount, first.FileCount, events.OverlapSampleFiles)
	}
	pair := protocol.RunOverlapsParams{RunID: first.RunID, PeerRunID: first.With[0].RunID}
	if err = c.Call(protocol.MethodRunOverlaps, pair, &one); err != nil {
		t.Fatalf("run.overlaps for one pair: %v", err)
	}
	if len(one.Overlaps) != 1 || len(one.Overlaps[0].With) != 1 || len(one.Overlaps[0].With[0].Files) != 800 {
		t.Fatalf("run.overlaps for one pair = %d sessions, want that pair with its 800 files", len(one.Overlaps))
	}
}

// TestRunListPagesFinishedSessions walks what a client can still reach now
// that run.list answers one page of finished sessions: every finished
// session through before, the archived ones, one by words, any by ID, and
// the whole task through run.get.
func TestRunListPagesFinishedSessions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newTestEnv(t, nil)
	c := controlClient(t, e)
	list := func(p protocol.RunListParams) protocol.RunListResult {
		t.Helper()
		var res protocol.RunListResult
		if err := c.Call(protocol.MethodRunList, p, &res); err != nil {
			t.Fatalf("run.list %+v: %v", p, err)
		}
		return res
	}

	const finished = 2*protocol.RunListPage + 30
	task := strings.Repeat("é", protocol.RunListTaskBytes)
	base := time.Now().UTC().Add(-time.Hour)
	var ids []string
	for i := range finished {
		at := base.Add(time.Duration(i) * time.Second)
		r := &domain.Run{
			WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: task, Title: fmt.Sprintf("ledger export #%03d", i), Harness: "claude",
			Mode: domain.LaunchTUI, Status: domain.RunMerged, Branch: fmt.Sprintf("cloudfield/done-%d", i), FinishedAt: &at,
		}
		if err := e.store.CreateRun(ctx, r); err != nil {
			t.Fatalf("create finished session: %v", err)
		}
		ids = append(ids, string(r.ID))
	}
	archivedAt := time.Now().UTC()
	if _, err := e.store.SetRunArchived(ctx, domain.RunID(ids[0]), &archivedAt); err != nil {
		t.Fatalf("archive: %v", err)
	}

	got := list(protocol.RunListParams{})
	if len(got.History) != 1 {
		t.Fatalf("run.list history = %+v, want the one workspace", got.History)
	}
	h := got.History[0]
	if h.WorkspaceID != string(e.ws.ID) || h.Finished != finished-1 || h.FinishedMine != finished-1 || h.Archived != 1 || h.ArchivedMine != 1 || h.NextBefore == "" {
		t.Fatalf("run.list history = %+v, want %d finished and 1 archived, all the caller's, and a next page", h, finished-1)
	}
	if len(got.Runs) != 1+protocol.RunListPage || got.Runs[0].ID != string(e.run.ID) || got.Runs[1].ID != ids[finished-1] {
		t.Fatalf("run.list = %d sessions starting %s then %s, want the open one then the %d newest finished", len(got.Runs), got.Runs[0].ID, got.Runs[1].ID, protocol.RunListPage)
	}
	if row := got.Runs[1]; row.TaskBytes != len(task) || len(row.Task) > protocol.RunListTaskBytes || !strings.HasPrefix(task, row.Task) || row.Task == "" {
		t.Errorf("run.list task = %d bytes of %d, want a whole-character start of at most %d", len(row.Task), row.TaskBytes, protocol.RunListTaskBytes)
	}
	var whole protocol.RunResult
	if err := c.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: ids[5]}, &whole); err != nil || whole.Run.Task != task || whole.Run.TaskBytes != 0 {
		t.Errorf("run.get task = %d bytes, %v; want the whole task", len(whole.Run.Task), err)
	}

	seen := map[string]bool{}
	for _, r := range got.Runs[1:] {
		seen[r.ID] = true
	}
	for next := h.NextBefore; next != ""; {
		page := list(protocol.RunListParams{WorkspaceID: string(e.ws.ID), Before: next})
		if len(page.Runs) == 0 || len(page.Runs) > protocol.RunListPage || len(page.History) != 1 {
			t.Fatalf("run.list before %s = %d sessions, history %+v", next, len(page.Runs), page.History)
		}
		for _, r := range page.Runs {
			if seen[r.ID] {
				t.Fatalf("run.list before %s answered %s twice", next, r.ID)
			}
			seen[r.ID] = true
		}
		next = page.History[0].NextBefore
	}
	if len(seen) != finished-1 || seen[ids[0]] {
		t.Errorf("paging reached %d finished sessions, want the %d not archived", len(seen), finished-1)
	}

	if archived := list(protocol.RunListParams{Archived: true}); len(archived.Runs) != 1 || archived.Runs[0].ID != ids[0] {
		t.Errorf("run.list archived = %+v, want the one archived session", archived.Runs)
	}
	found := list(protocol.RunListParams{Query: "EXPORT #007 proj"})
	if len(found.Runs) != 1 || found.Runs[0].ID != ids[7] || found.History[0].Finished != 1 {
		t.Errorf("run.list query = %d sessions, history %+v; want only the old session its words name", len(found.Runs), found.History)
	}
	// A search ranks instead: the session holding two of the words leads
	// the ones holding one.
	ranked := list(protocol.RunListParams{Query: "export #007 zebra export", Any: true})
	if len(ranked.Runs) != protocol.RunListPage || ranked.Runs[0].ID != ids[7] || ranked.Runs[1].ID != ids[finished-1] || len(ranked.History) != 0 {
		t.Errorf("run.list any = %d sessions led by %s then %s, history %+v; want a page led by the best match, then the newest", len(ranked.Runs), ranked.Runs[0].ID, ranked.Runs[1].ID, ranked.History)
	}
	byID := list(protocol.RunListParams{IDs: []string{ids[0], ids[3], string(e.run.ID), "run-missing"}})
	if len(byID.Runs) != 3 || len(byID.History) != 0 {
		t.Errorf("run.list ids = %d sessions, want the three that exist", len(byID.Runs))
	}
	if open := list(protocol.RunListParams{ActiveOnly: true}); len(open.Runs) != 1 || len(open.History) != 0 {
		t.Errorf("run.list active_only = %d sessions, history %+v; want the open one alone", len(open.Runs), open.History)
	}
	var refused protocol.RunListResult
	if err := c.Call(protocol.MethodRunList, protocol.RunListParams{WorkspaceID: string(e.ws.ID), Before: "nonsense"}, &refused); err == nil {
		t.Error("run.list took a before it never answered")
	}
}

// TestRunListKeepsFinishedSessionsThatAreNotHistory covers the finished
// sessions a dashboard still shows as current: a success its owner has yet
// to mark complete heads Finished, and one whose end has not removed its
// sandbox yet shows that end. run.list answers both however many sessions
// finished after them. A subsession's success waits on its parent alone,
// and a removed sandbox holds nothing: those page like the rest.
func TestRunListKeepsFinishedSessionsThatAreNotHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newTestEnv(t, nil)
	c := controlClient(t, e)
	create := func(status domain.RunStatus, reason string, review domain.RunReview) string {
		t.Helper()
		r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "port the ledger", Harness: "claude", Mode: domain.LaunchTUI, Status: status, Reason: reason}
		if err := e.store.CreateRun(ctx, r); err != nil {
			t.Fatalf("create session: %v", err)
		}
		if review != "" {
			if _, _, err := e.store.SetRunReview(ctx, r.ID, review, ""); err != nil {
				t.Fatalf("set review: %v", err)
			}
		}
		return string(r.ID)
	}
	want := map[string]string{
		string(e.run.ID): "the open session",
		create(domain.RunCompleted, domain.ReportedSuccessReason, domain.ReviewLater):                                 "a review put off for later",
		create(domain.RunCompleted, domain.ReportedSuccessReason, domain.ReviewReady):                                 "a review not answered",
		create(domain.RunAbandoned, "closed", ""):                                                                     "a closed session whose sandbox is still being removed",
		create(domain.RunFailed, domain.ReportedFailureReason+"; evidence unavailable: session checkout missing", ""): "a sandbox still being removed, with a cleanup note",
	}
	// The scheduler's ownership is the record of an end under way, under
	// whatever reason the end wrote.
	pending := create(domain.RunCompleted, "agent exited; results committed", domain.ReviewAccepted)
	want[pending] = "an exit whose cleanup is pending"
	e.runs.mu.Lock()
	e.runs.owned = []domain.RunID{domain.RunID(pending)}
	for id, what := range want {
		if strings.Contains(what, "sandbox") {
			e.runs.owned = append(e.runs.owned, domain.RunID(id))
		}
	}
	e.runs.mu.Unlock()
	history := map[string]string{
		create(domain.RunCompleted, domain.ReportedSuccessReason, domain.ReviewAccepted): "a success marked complete",
		create(domain.RunMerged, "closed", ""):                                           "a session whose sandbox is gone",
	}
	reserved, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{
		ParentRunID: e.run.ID, RootRunID: e.run.ID, TreeKey: string(e.run.ID), WorkspaceID: e.ws.ID,
		OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude", Mode: domain.LaunchTUI, Task: "subtask",
		IdempotencyKey: "child", RequestHash: "child",
	})
	if err != nil {
		t.Fatalf("reserve subsession: %v", err)
	}
	child := &domain.Run{ID: reserved.RunID, WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "subtask", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunCompleted, Reason: domain.ReportedSuccessReason}
	if err = e.db.CreateRunWithID(ctx, child); err != nil {
		t.Fatalf("create subsession: %v", err)
	}
	if _, _, err = e.store.SetRunReview(ctx, child.ID, domain.ReviewReady, ""); err != nil {
		t.Fatalf("set subsession review: %v", err)
	}
	history[string(child.ID)] = "a subsession's success, which its parent reads"
	for range protocol.RunListPage {
		create(domain.RunMerged, "closed", "")
	}
	// Still current and among the newest finished: answered once.
	newest := create(domain.RunMerged, "closed", "")
	want[newest] = "a sandbox still being removed, on the newest page"
	e.runs.mu.Lock()
	e.runs.owned = append(e.runs.owned, domain.RunID(newest))
	e.runs.mu.Unlock()

	var got protocol.RunListResult
	if err = c.Call(protocol.MethodRunList, protocol.RunListParams{}, &got); err != nil {
		t.Fatalf("run.list: %v", err)
	}
	answered := map[string]int{}
	for _, r := range got.Runs {
		answered[r.ID]++
	}
	for id, what := range want {
		if answered[id] != 1 {
			t.Errorf("run.list answered %s %d times, want once: %s", id, answered[id], what)
		}
	}
	for id, what := range history {
		if answered[id] != 0 {
			t.Errorf("run.list answered %s past %d newer finished sessions, want it paged: %s", id, protocol.RunListPage, what)
		}
	}
	if len(got.Runs) != len(want)+protocol.RunListPage-1 {
		t.Errorf("run.list = %d sessions, want the %d current and the %d newest finished, one of them both", len(got.Runs), len(want), protocol.RunListPage)
	}
	finished := len(want) - 1 + len(history) + protocol.RunListPage
	if len(got.History) != 1 || got.History[0].Finished != finished || got.History[0].NextBefore == "" {
		t.Errorf("run.list history = %+v, want all %d finished sessions counted and a next page", got.History, finished)
	}

	// The store's rule and the domain's agree on every session here.
	all, err := e.db.ListRunsByWorkspace(ctx, e.ws.ID)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	owned, err := e.runs.Owned()
	if err != nil {
		t.Fatalf("owned sessions: %v", err)
	}
	current, err := e.db.ListCurrentRuns(ctx, store.RunFilter{}, false, owned)
	if err != nil {
		t.Fatalf("list current sessions: %v", err)
	}
	kept := map[domain.RunID]bool{}
	for _, r := range current {
		kept[r.ID] = true
	}
	for _, r := range all {
		if is := r.Status.Live() || r.AwaitsReview(false) || slices.Contains(owned, r.ID); is != kept[r.ID] {
			t.Errorf("session %s (%s, review %q, reason %q): current in the store = %t, by its fields = %t", r.ID, r.Status, r.Review, r.Reason, kept[r.ID], is)
		}
	}

	var open protocol.RunListResult
	if err = c.Call(protocol.MethodRunList, protocol.RunListParams{ActiveOnly: true}, &open); err != nil {
		t.Fatalf("run.list active_only: %v", err)
	}
	if len(open.Runs) != 1 || open.Runs[0].ID != string(e.run.ID) {
		t.Errorf("run.list active_only = %d sessions, want the open one alone", len(open.Runs))
	}
}

// TestRunListCountsTheSubsessionsItLeavesOut gives a lead session the
// history a long-lived one has: hundreds of finished subsessions, some two
// levels down, one archived and one handed to another member. A list that
// pages by what it shows leaves the subsessions out, so the lead's row has
// to count them exactly, and a read of the lead has to reach each one.
func TestRunListCountsTheSubsessionsItLeavesOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newTestEnv(t, nil)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	c := controlClient(t, e)
	list := func(p protocol.RunListParams) protocol.RunListResult {
		t.Helper()
		var res protocol.RunListResult
		if err := c.Call(protocol.MethodRunList, p, &res); err != nil {
			t.Fatalf("run.list %+v: %v", p, err)
		}
		return res
	}
	base := time.Now().UTC().Add(-time.Hour)
	made := 0
	create := func(parent domain.RunID, status domain.RunStatus) domain.RunID {
		t.Helper()
		made++
		at := base.Add(time.Duration(made) * time.Second)
		r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "port the ledger", Harness: "claude", Mode: domain.LaunchTUI, Status: status}
		if status.Terminal() {
			r.FinishedAt = &at
		}
		if parent == "" {
			if err := e.store.CreateRun(ctx, r); err != nil {
				t.Fatalf("create session: %v", err)
			}
			return r.ID
		}
		key := fmt.Sprintf("child-%d", made)
		reserved, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{
			ParentRunID: parent, RootRunID: e.run.ID, TreeKey: string(e.run.ID), WorkspaceID: e.ws.ID,
			OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude", Mode: domain.LaunchTUI, Task: "subtask",
			IdempotencyKey: key, RequestHash: key,
		})
		if err != nil {
			t.Fatalf("reserve subsession: %v", err)
		}
		r.ID = reserved.RunID
		if err = e.db.CreateRunWithID(ctx, r); err != nil {
			t.Fatalf("create subsession: %v", err)
		}
		return r.ID
	}
	lead := e.run.ID
	below := map[string]bool{}
	failed := 0
	for i := range 230 {
		status := domain.RunMerged
		switch i % 10 {
		case 0:
			status, failed = domain.RunFailed, failed+1
		case 1:
			status, failed = domain.RunInterrupted, failed+1
		}
		below[string(create(lead, status))] = true
	}
	mid := create(lead, domain.RunCompleted)
	below[string(mid)] = true
	for range 5 {
		below[string(create(mid, domain.RunMerged))] = true
	}
	working := create(lead, domain.RunRunning)
	for range 2 {
		below[string(create(working, domain.RunMerged))] = true
	}
	archived := create(lead, domain.RunMerged)
	at := time.Now().UTC()
	if _, err := e.store.SetRunArchived(ctx, archived, &at); err != nil {
		t.Fatalf("archive: %v", err)
	}
	handed := create(lead, domain.RunMerged)
	if err := e.db.TransferRun(ctx, handed, bob.ID); err != nil {
		t.Fatalf("hand a subsession to another member: %v", err)
	}
	const alone = 130
	for range alone {
		create("", domain.RunMerged)
	}
	rows := func(res protocol.RunListResult) map[string]protocol.Run {
		out := map[string]protocol.Run{}
		for _, r := range res.Runs {
			out[r.ID] = r
		}
		return out
	}
	counts := func(r protocol.Run) protocol.RunSubsessions {
		if r.Subsessions == nil {
			return protocol.RunSubsessions{}
		}
		return protocol.RunSubsessions{Finished: r.Subsessions.Finished, Failed: r.Subsessions.Failed}
	}

	top := list(protocol.RunListParams{TopLevel: true})
	listed := rows(top)
	if got, want := counts(listed[string(lead)]), (protocol.RunSubsessions{Finished: len(below), Failed: failed}); got != want {
		t.Errorf("the lead's row counts %+v finished subsessions, want %+v", got, want)
	}
	if got := counts(listed[string(working)]); got.Finished != 2 {
		t.Errorf("the working subsession's row counts %d finished subsessions, want its own 2", got.Finished)
	}
	seen := map[string]bool{}
	for next := top; ; {
		for _, r := range next.Runs {
			if below[r.ID] {
				t.Fatalf("a top-level page answered subsession %s", r.ID)
			}
			if domain.RunStatus(r.Status).Terminal() {
				if seen[r.ID] {
					t.Fatalf("top-level pages answered %s twice", r.ID)
				}
				seen[r.ID] = true
			}
		}
		if len(next.History) != 1 || next.History[0].Finished != alone+1 || next.History[0].Archived != 1 {
			t.Fatalf("top-level history = %+v, want %d finished (the sessions on their own and the one handed over) and 1 archived", next.History, alone+1)
		}
		before := next.History[0].NextBefore
		if before == "" {
			break
		}
		next = list(protocol.RunListParams{WorkspaceID: string(e.ws.ID), TopLevel: true, Before: before})
	}
	if len(seen) != alone+1 || !seen[string(handed)] {
		t.Errorf("top-level pages reached %d finished sessions, want %d with the one handed over", len(seen), alone+1)
	}
	if every := list(protocol.RunListParams{}); every.History[0].Finished != alone+1+len(below) {
		t.Errorf("run.list without top_level counts %d finished sessions, want all %d", every.History[0].Finished, alone+1+len(below))
	}

	reached := map[string]bool{}
	for before, pages := "", 0; ; pages++ {
		page := list(protocol.RunListParams{Parents: []string{string(lead)}, Before: before})
		parent, ok := rows(page)[string(lead)]
		if !ok || counts(parent).Finished != len(below) {
			t.Fatalf("a read of the lead's subsessions answered the lead as %+v, want it with %d counted", parent.Subsessions, len(below))
		}
		got := 0
		for _, r := range page.Runs {
			if !domain.RunStatus(r.Status).Terminal() {
				continue
			}
			if !below[r.ID] || reached[r.ID] {
				t.Fatalf("the lead's subsessions answered %s (below it: %t, already answered: %t)", r.ID, below[r.ID], reached[r.ID])
			}
			reached[r.ID] = true
			got++
		}
		if got > protocol.RunListPage || pages > len(below) {
			t.Fatalf("one read of the lead's subsessions answered %d on page %d, want at most %d a page", got, pages, protocol.RunListPage)
		}
		if before = parent.Subsessions.NextBefore; before == "" {
			break
		}
	}
	if len(reached) != len(below) {
		t.Errorf("paging the lead's subsessions reached %d, want all %d", len(reached), len(below))
	}

	// A subsession read on its own comes with the sessions it sits under
	// when asked, so a tree is never drawn without its top.
	deep := ""
	for id := range below {
		if r, err := e.db.GetRun(ctx, domain.RunID(id)); err != nil {
			t.Fatalf("get subsession: %v", err)
		} else if r.ParentRunID == mid {
			deep = id
		}
	}
	if alone := list(protocol.RunListParams{IDs: []string{deep}}); len(alone.Runs) != 1 {
		t.Errorf("run.list ids = %d sessions, want the one asked for", len(alone.Runs))
	}
	if with := rows(list(protocol.RunListParams{IDs: []string{deep}, Ancestors: true})); len(with) != 3 || counts(with[string(lead)]).Finished != len(below) || counts(with[string(mid)]).Finished != 5 {
		t.Errorf("run.list ids with ancestors = %d sessions, want the subsession, its parent and the lead, each with its count", len(with))
	}

	// Archived with its own subsessions, mid leaves the lead's tree and
	// heads one in the Archived list.
	for id := range below {
		r, err := e.db.GetRun(ctx, domain.RunID(id))
		if err != nil {
			t.Fatalf("get subsession: %v", err)
		}
		if r.ID == mid || r.ParentRunID == mid {
			if _, err = e.store.SetRunArchived(ctx, r.ID, &at); err != nil {
				t.Fatalf("archive: %v", err)
			}
		}
	}
	if got := counts(rows(list(protocol.RunListParams{TopLevel: true}))[string(lead)]); got.Finished != len(below)-6 {
		t.Errorf("the lead's row counts %d finished subsessions after 6 were archived, want %d", got.Finished, len(below)-6)
	}
	shelf := list(protocol.RunListParams{TopLevel: true, Archived: true})
	if len(shelf.Runs) != 2 || shelf.History[0].Archived != 2 || counts(rows(shelf)[string(mid)]).Finished != 5 {
		t.Errorf("archived top-level = %d sessions, history %+v, mid counting %+v; want the two archived under the lead, mid with its 5", len(shelf.Runs), shelf.History, rows(shelf)[string(mid)].Subsessions)
	}
}

// rowCounter counts the session rows a handler reads from the store.
type rowCounter struct {
	storetest.Unscoped
	rows atomic.Int64
}

func (c *rowCounter) ListRunsByWorkspace(ctx context.Context, id domain.WorkspaceID) ([]*domain.Run, error) {
	runs, err := c.Unscoped.ListRunsByWorkspace(ctx, id)
	c.rows.Add(int64(len(runs)))
	return runs, err
}

func (c *rowCounter) ListCurrentRuns(ctx context.Context, f store.RunFilter, liveOnly bool, kept []domain.RunID) ([]*domain.Run, error) {
	runs, err := c.Unscoped.ListCurrentRuns(ctx, f, liveOnly, kept)
	c.rows.Add(int64(len(runs)))
	return runs, err
}

// TestAttentionListReadsNoHistory checks that what needs a member is found
// without reading the sessions that finished: attention.list runs on every
// phone and assistant refresh, and a finished session can only ask for its
// owner's review.
func TestAttentionListReadsNoHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var counted *rowCounter
	e := newTestEnv(t, func(c *Config) {
		counted = &rowCounter{Unscoped: c.Store.(storetest.Unscoped)}
		c.Store = counted
	})
	create := func(status domain.RunStatus, review domain.RunReview) domain.RunID {
		t.Helper()
		r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "port the ledger", Harness: "claude", Mode: domain.LaunchTUI, Status: status, Reason: domain.ReportedSuccessReason}
		if err := e.store.CreateRun(ctx, r); err != nil {
			t.Fatalf("create session: %v", err)
		}
		if review != "" {
			if _, _, err := e.store.SetRunReview(ctx, r.ID, review, ""); err != nil {
				t.Fatalf("set review: %v", err)
			}
		}
		return r.ID
	}
	for range 100 {
		create(domain.RunCompleted, domain.ReviewReady)
	}
	if got := attentionResult(t, e, e.member.ID); len(got.Items) != 0 {
		t.Fatalf("after 100 successful sessions: %+v", got.Items)
	}
	const finished = 400
	for range finished {
		create(domain.RunCompleted, domain.ReviewAccepted)
	}
	asks := create(domain.RunRunning, "")
	if _, err := e.store.UpdateRunStatus(ctx, asks, domain.RunNeedsAttention, "needs input: which ledger?", domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatalf("park session: %v", err)
	}

	counted.rows.Store(0)
	items := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})
	if len(items) != 1 || items[asks].Kind != protocol.AttentionKindNeedsInput {
		t.Fatalf("attention.list = %+v, want only the session that asks", items)
	}
	if read := counted.rows.Load(); read > 10 {
		t.Errorf("attention.list read %d session rows with %d finished sessions and 100 awaiting review, want it to read no history", read, finished)
	}
}

// TestRunListRowsASubsessionWhoseParentTheReaderCannotReach: a lead with a
// repository in a workspace a member cannot reach is no session of theirs,
// so its finished subsessions in the workspace they do reach are rows of
// their own for that member, paged and counted like any other. A member
// who reaches the lead finds them under it.
func TestRunListRowsASubsessionWhoseParentTheReaderCannotReach(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newScopeWorld(t)
	reserved, _, err := w.e.db.ReserveChild(ctx, &domain.ChildReservation{
		ParentRunID: w.runA.ID, RootRunID: w.runA.ID, TreeKey: string(w.runA.ID), WorkspaceID: w.wsA.ID,
		OwnerID: w.u.ID, AccountID: w.u.ID, Harness: "claude", Mode: domain.LaunchTUI, Task: "subtask",
		IdempotencyKey: "child", RequestHash: "child",
	})
	if err != nil {
		t.Fatalf("reserve subsession: %v", err)
	}
	at := time.Now().UTC()
	child := &domain.Run{ID: reserved.RunID, WorkspaceID: w.wsA.ID, MemberID: w.u.ID, Task: "subtask", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunMerged, FinishedAt: &at}
	if err = w.e.db.CreateRunWithID(ctx, child); err != nil {
		t.Fatalf("create subsession: %v", err)
	}
	list := func(who string, p protocol.RunListParams) (map[string]protocol.Run, protocol.RunHistory) {
		t.Helper()
		var res protocol.RunListResult
		if err := w.call(t, who, protocol.MethodRunList, p, &res); err != nil {
			t.Fatalf("%s run.list %+v: %v", who, p, err)
		}
		rows := map[string]protocol.Run{}
		for _, r := range res.Runs {
			rows[r.ID] = r
		}
		for _, h := range res.History {
			if h.WorkspaceID == string(w.wsA.ID) {
				return rows, h
			}
		}
		return rows, protocol.RunHistory{}
	}
	top := protocol.RunListParams{TopLevel: true, Ancestors: true}

	rows, h := list("U", top)
	if _, ok := rows[string(child.ID)]; !ok || h.Finished != 2 || h.FinishedMine != 2 {
		t.Errorf("U's rows hold the subsession: %t, history %+v; want it a row beside U's other finished session, both counted", ok, h)
	}
	if _, ok := rows[string(w.runA.ID)]; ok {
		t.Error("U was answered the lead, which has a repository in a workspace U cannot reach")
	}
	if under, _ := list("U", protocol.RunListParams{Parents: []string{string(w.runA.ID)}}); len(under) != 0 {
		t.Errorf("U read %d sessions below a lead U cannot reach, want none: the subsession is a row", len(under))
	}

	rows, h = list("S", top)
	lead, ok := rows[string(w.runA.ID)]
	if _, row := rows[string(child.ID)]; row || !ok || lead.Subsessions == nil || lead.Subsessions.Finished != 1 || h.Finished != 1 {
		t.Errorf("S's rows: subsession a row %t, lead %+v, history %+v; want it counted under the lead S reaches", row, lead.Subsessions, h)
	}
}

// TestRunListPagesInTheOrderListsShow: a dashboard list puts the sessions
// that failed first and the archived ones by when they were archived, so a
// top-level page is the head of that list and a failure is never behind
// "Show older" while a success is on screen. The failed counts cover every
// depth, since a view that draws subsessions as cards counts those too.
func TestRunListPagesInTheOrderListsShow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newTestEnv(t, nil)
	c := controlClient(t, e)
	list := func(p protocol.RunListParams) protocol.RunListResult {
		t.Helper()
		var res protocol.RunListResult
		if err := c.Call(protocol.MethodRunList, p, &res); err != nil {
			t.Fatalf("run.list %+v: %v", p, err)
		}
		return res
	}
	base := time.Now().UTC().Add(-time.Hour)
	made := 0
	create := func(parent domain.RunID, status domain.RunStatus) string {
		t.Helper()
		made++
		at := base.Add(time.Duration(made) * time.Second)
		r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "port the ledger", Harness: "claude", Mode: domain.LaunchTUI, Status: status, FinishedAt: &at}
		if parent == "" {
			if err := e.store.CreateRun(ctx, r); err != nil {
				t.Fatalf("create session: %v", err)
			}
			return string(r.ID)
		}
		key := fmt.Sprintf("child-%d", made)
		reserved, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{
			ParentRunID: parent, RootRunID: e.run.ID, TreeKey: string(e.run.ID), WorkspaceID: e.ws.ID,
			OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "claude", Mode: domain.LaunchTUI, Task: "subtask",
			IdempotencyKey: key, RequestHash: key,
		})
		if err != nil {
			t.Fatalf("reserve subsession: %v", err)
		}
		r.ID = reserved.RunID
		if err = e.db.CreateRunWithID(ctx, r); err != nil {
			t.Fatalf("create subsession: %v", err)
		}
		return string(r.ID)
	}
	// The failures are the oldest sessions: by time alone they are the last page.
	const failures, successes = protocol.RunListPage + 20, protocol.RunListPage + 50
	failed := map[string]bool{}
	for i := range failures {
		status := domain.RunFailed
		if i%2 == 1 {
			status = domain.RunInterrupted
		}
		failed[create("", status)] = true
	}
	var merged []string
	for range successes {
		merged = append(merged, create("", domain.RunMerged))
	}
	failedBelow := map[string]bool{}
	for i := range protocol.RunListPage + 10 {
		if i < 3 {
			failedBelow[create(e.run.ID, domain.RunFailed)] = true
			continue
		}
		create(e.run.ID, domain.RunMerged)
	}
	shelved := []string{create("", domain.RunFailed), merged[0], merged[successes-1]}
	for i, id := range shelved {
		at := time.Now().UTC().Add(time.Duration(i) * time.Second)
		if _, err := e.store.SetRunArchived(ctx, domain.RunID(id), &at); err != nil {
			t.Fatalf("archive: %v", err)
		}
	}

	var order []protocol.Run
	first := list(protocol.RunListParams{TopLevel: true})
	h := first.History[0]
	if h.Failed != failures+len(failedBelow) || h.FailedMine != h.Failed || h.ArchivedFailed != 1 || h.ArchivedFailedMine != 1 || h.Finished != failures+successes-2 {
		t.Errorf("history = %+v; want %d failed with the subsessions', 1 archived failed and %d finished rows", h, failures+len(failedBelow), failures+successes-2)
	}
	for page := first; ; {
		for _, r := range page.Runs {
			if domain.RunStatus(r.Status).Terminal() {
				order = append(order, r)
			}
		}
		before := page.History[0].NextBefore
		if before == "" {
			break
		}
		page = list(protocol.RunListParams{WorkspaceID: string(e.ws.ID), TopLevel: true, Before: before})
	}
	if len(order) != failures+successes-2 {
		t.Fatalf("top-level pages reached %d finished rows, want %d", len(order), failures+successes-2)
	}
	seen := map[string]bool{}
	for i, r := range order {
		if seen[r.ID] {
			t.Fatalf("top-level pages answered %s twice", r.ID)
		}
		seen[r.ID] = true
		if failed[r.ID] != (i < failures) {
			t.Fatalf("row %d is %s (%s); want the %d failures first, then the rest", i, r.ID, r.Status, failures)
		}
		if i > 0 && i != failures && *order[i-1].StatusChangedAt < *r.StatusChangedAt {
			t.Fatalf("row %d changed status at %s, after row %d at %s; want the newest first among the failures and among the rest", i, *r.StatusChangedAt, i-1, *order[i-1].StatusChangedAt)
		}
	}

	under := list(protocol.RunListParams{Parents: []string{string(e.run.ID)}})
	if len(under.Runs) != 1+protocol.RunListPage {
		t.Fatalf("a read of the lead's subsessions = %d sessions, want the lead and a page", len(under.Runs))
	}
	for i, r := range under.Runs[1:] {
		if failedBelow[r.ID] != (i < len(failedBelow)) {
			t.Fatalf("subsession %d is %s (%s); want the %d failures first", i, r.ID, r.Status, len(failedBelow))
		}
	}

	// The session archived last heads the Archived list, whenever it finished.
	shelf := list(protocol.RunListParams{TopLevel: true, Archived: true})
	if got := []string{shelf.Runs[0].ID, shelf.Runs[1].ID, shelf.Runs[2].ID}; !slices.Equal(got, []string{shelved[2], shelved[1], shelved[0]}) {
		t.Errorf("archived rows = %v, want the last archived first: %v", got, []string{shelved[2], shelved[1], shelved[0]})
	}

	// A list of every session keeps to time alone.
	if every := list(protocol.RunListParams{}); failed[every.Runs[1].ID] || every.History[0].Failed != failures+len(failedBelow) {
		t.Errorf("run.list without top_level starts with %s, history %+v; want the newest finished session and the same failed count", every.Runs[1].ID, every.History[0])
	}
}

// TestRunListCountsEachOwnersSessions: history splits its counts by the
// member who owns each session, so a dashboard filters its lists by anyone,
// and the _mine counts stay the caller's share for older dashboards. A
// member whose only finished session counts toward nothing has no entry.
func TestRunListCountsEachOwnersSessions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newTestEnv(t, nil)
	_, bob := addMember(t, e, "bob", domain.RoleCollaborator, false)
	_, cy := addMember(t, e, "cy", domain.RoleCollaborator, false)
	at := time.Now().UTC()
	finish := func(owner domain.MemberID, status domain.RunStatus, child string) domain.RunID {
		t.Helper()
		r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: owner, Task: "port the ledger", Harness: "claude", Mode: domain.LaunchTUI, Status: status, FinishedAt: &at}
		if child == "" {
			if err := e.store.CreateRun(ctx, r); err != nil {
				t.Fatalf("create session: %v", err)
			}
			return r.ID
		}
		reserved, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{
			ParentRunID: e.run.ID, RootRunID: e.run.ID, TreeKey: string(e.run.ID), WorkspaceID: e.ws.ID,
			OwnerID: owner, AccountID: owner, Harness: "claude", Mode: domain.LaunchTUI, Task: "subtask",
			IdempotencyKey: child, RequestHash: child,
		})
		if err != nil {
			t.Fatalf("reserve subsession: %v", err)
		}
		r.ID = reserved.RunID
		if err = e.db.CreateRunWithID(ctx, r); err != nil {
			t.Fatalf("create subsession: %v", err)
		}
		return r.ID
	}
	finish(e.member.ID, domain.RunMerged, "")
	finish(e.member.ID, domain.RunFailed, "")
	finish(bob.ID, domain.RunMerged, "")
	if _, err := e.store.SetRunArchived(ctx, finish(bob.ID, domain.RunInterrupted, ""), &at); err != nil {
		t.Fatalf("archive: %v", err)
	}
	finish(bob.ID, domain.RunFailed, "bob-child")
	finish(cy.ID, domain.RunMerged, "cy-child")

	var res protocol.RunListResult
	if err := controlClient(t, e).Call(protocol.MethodRunList, protocol.RunListParams{TopLevel: true}, &res); err != nil || len(res.History) != 1 {
		t.Fatalf("run.list history = %+v, %v; want the one workspace", res.History, err)
	}
	h := res.History[0]
	own := protocol.RunOwnerCounts{MemberID: string(e.member.ID), Finished: 2, Failed: 1}
	want := []protocol.RunOwnerCounts{own, {MemberID: string(bob.ID), Finished: 1, Archived: 1, Failed: 1, ArchivedFailed: 1}}
	slices.SortFunc(want, func(a, b protocol.RunOwnerCounts) int { return strings.Compare(a.MemberID, b.MemberID) })
	if !slices.Equal(h.Owners, want) || h.Finished != 3 || h.Archived != 1 || h.Failed != 2 || h.ArchivedFailed != 1 {
		t.Errorf("history = %+v; want 3 finished rows, 1 archived, 2 failed with bob's subsession, 1 archived failed, owners %+v", h, want)
	}
	mine := protocol.RunOwnerCounts{MemberID: string(e.member.ID), Finished: h.FinishedMine, Archived: h.ArchivedMine, Failed: h.FailedMine, ArchivedFailed: h.ArchivedFailedMine}
	if mine != own {
		t.Errorf("history _mine counts = %+v, want the caller's owners entry %+v", mine, own)
	}
}

func TestRunListIncludesReportsOnRequest(t *testing.T) {
	e := newTestEnv(t, nil)
	c := controlClient(t, e)
	list := func(include bool) *protocol.RunReportSummary {
		t.Helper()
		var res protocol.RunListResult
		if err := c.Call(protocol.MethodRunList, protocol.RunListParams{IDs: []string{string(e.run.ID)}, IncludeReports: include}, &res); err != nil {
			t.Fatal(err)
		}
		return res.Runs[0].LatestReport
	}
	if got := list(true); got == nil || got.Outcome != "" {
		t.Fatalf("without a report: %+v", got)
	}
	want := addReport(t, e, e.ws.ID, e.run.ID, "own", "body")
	if got := list(false); got != nil {
		t.Fatal(got)
	}
	if got := list(true); got == nil || got.Outcome != "blocked" || got.Summary != want.Summary {
		t.Fatalf("report: %+v", got)
	}
}
