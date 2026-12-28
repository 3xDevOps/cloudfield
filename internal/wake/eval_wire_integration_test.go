//go:build integration && linux && wakeeval

package wake_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/assistanttest"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/cost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/evidence"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberevent"
	"github.com/cloudfield-ai/cloudfield/internal/overlap"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/shadow"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/wake"
	"github.com/cloudfield-ai/cloudfield/internal/watch"
)

// watchTick is the watch service's housekeeping period: the recorder's
// sweep, the follows of members' sessions and the batcher run on it.
const watchTick = 20 * time.Millisecond

// evalClock runs with real time, ahead of it by the steps taken: rows the
// store stamps with real time, such as a session's status change, stay in
// order with the events and wakes stamped by it.
type evalClock struct{ ahead atomic.Int64 }

func (c *evalClock) now() time.Time      { return time.Now().UTC().Add(time.Duration(c.ahead.Load())) }
func (c *evalClock) add(d time.Duration) { c.ahead.Add(int64(d)) }

// evalStack is the server side of a running server with the
// assistant-sandbox and assistant-wake options on, built as
// internal/server's New builds it. The scheduler is not part of it:
// evalRuns, evalOutcomes and evalEvidence stand in where only it serves,
// and evalHost launches the adapter as it does.
type evalStack struct {
	ctx   context.Context
	host  *assistanttest.Host
	clock *evalClock
	db    *store.DB
	raw   *sql.DB
	log   *events.SQLiteLog
	bus   *events.InProc
	ws    *domain.Workspace

	rec       *memberevent.Recorder
	picks     *shadow.Recorder
	coord     *coord.Service
	ssh       *sshd.Server
	assistant *assistant.Service
	consumer  *wake.Consumer
	runner    *evalRunner

	mu    sync.Mutex
	asked int
}

func wireWake(t *testing.T, host *assistanttest.Host) wakeStack {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	s := &evalStack{ctx: ctx, host: host, clock: &evalClock{}}
	s.openStore(t, filepath.Join(dir, "cloudfield.db"))

	ctl := control.New(control.Config{})
	costs, err := cost.New(cost.Config{Store: s.db, Bus: s.bus})
	if err != nil {
		t.Fatal(err)
	}
	if err = costs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = costs.Close() })
	runs := evalRuns{}
	pushes, err := push.New(push.Config{Store: s.db, Bus: s.bus, Runs: runs, Control: ctl, Budgets: costs,
		KeyPath: filepath.Join(dir, "vapid_key.pem"), Now: s.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	if err = pushes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pushes.Close() })

	if err = s.db.AssistantOptionsAtStart(ctx, true, true); err != nil {
		t.Fatal(err)
	}
	reach := evalReach{db: s.db, control: ctl}
	levels := &contextlevel.Resolver{Trees: s.db, Logins: s.db, Reaches: reach.ReachesWorkspace,
		Holder: func(id domain.RunID) domain.MemberID {
			snap, held := ctl.Status(string(id))
			if !held {
				return ""
			}
			return snap.MemberID
		}}
	s.rec = &memberevent.Recorder{Store: s.db, Now: s.clock.now, Wake: true, Level: eventLevel(levels), Held: s.db.AssistantHeld}
	// Picks are drawn shown until ForceHidden, so an eval reads one outcome.
	s.picks = &shadow.Recorder{Store: s.db, Reach: reach, Admit: shadow.LeaseAdmit(ctl), Rand: bytesOf(1)}
	s.assistant = assistant.New(assistant.Config{
		Dir:             host.Dir,
		Store:           s.db,
		Host:            evalHost{host},
		Caller:          func(member domain.MemberID) tools.Caller { return s.ssh.AssistantLocal(member) },
		Bus:             s.bus,
		ConnectorScopes: sshd.ConnectorScopes,
		QuestionScopes:  sshd.QuestionAnswerScopes,
		Events:          s.rec,
		Sandbox:         true,
		Wake:            true,
		WakeReads:       s.db,
		Picks:           s.picks,
		Contexts:        s.db,
		Levels:          levels,
		NoteWakeCall: func(ctx context.Context, batch string, try store.WakeTry, card string) (bool, error) {
			return s.consumer.NoteCall(ctx, batch, try, card)
		},
		WakeStatus: func(ctx context.Context, member domain.MemberID) (*protocol.AssistantWakeStatus, error) {
			return s.consumer.Status(ctx, member)
		},
		CancelWake: func(ctx context.Context, member domain.MemberID, cause error) error {
			return s.consumer.Cancel(ctx, member, cause)
		},
		AuditWrite: func(ctx context.Context, member domain.MemberID, method string, params json.RawMessage,
			run func() (json.RawMessage, *protocol.Error)) (json.RawMessage, *protocol.Error) {
			return s.ssh.AuditAssistantWrite(ctx, member, method, params, run)
		},
	})
	t.Cleanup(func() { _ = s.assistant.Close() })
	agents := assistant.WakeRunner{S: s.assistant}
	s.runner = &evalRunner{inner: agents, db: s.db, methods: map[string][]string{}, audit: map[string][2]int64{}, prompts: map[domain.MemberID]int{}}
	if s.consumer, err = wake.New(wake.Config{Store: s.db, Runner: s.runner, Agents: agents, Contexts: evalContexts{s.db}, Notify: pushes,
		Eligible: s.rec, Pack: assistant.WakePack(nil), Handled: s.picks.Handled, HeldSince: heldSince(s.db),
		Limits: store.DefaultBudgetLimits, Now: s.clock.now}); err != nil {
		t.Fatal(err)
	}

	ev, err := evidence.New(evidence.Config{Store: s.db, Git: evalEvidence{s.db}, Runs: s.db, EvidenceDir: filepath.Join(dir, "evidence")})
	if err != nil {
		t.Fatal(err)
	}
	if s.coord, err = coord.New(coord.Config{Dir: filepath.Join(dir, "coord"), Store: s.db, Mail: s.db, Bus: s.bus, Peers: noPeers{},
		Evidence: ev, EvidencePackets: s.db, Outcomes: evalOutcomes{db: s.db, bus: s.bus}, Questions: s.db, Events: s.rec}); err != nil {
		t.Fatal(err)
	}
	if err = s.coord.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.coord.Close() })

	if s.ssh, err = sshd.New(sshd.Config{Addr: "127.0.0.1:0", HostKeyPath: filepath.Join(dir, "ssh", "host_ed25519_key"),
		Store: s.db, Bus: s.bus, Git: evalGit{}, PTY: evalPTY{}, Runs: runs, Control: ctl,
		Services: sshd.Services{Assistant: s.assistant, Wake: s.consumer, Push: pushes, Questions: s.coord}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.ssh.Close() })

	watches, err := watch.New(watch.Config{Store: s.db, Bus: s.bus, Runs: runs, Push: pushes, Head: s.log.LastSeq,
		Debounce: watchTick, Tick: watchTick, Now: s.clock.now, Events: s.rec})
	if err != nil {
		t.Fatal(err)
	}
	if err = watches.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = watches.Close() })
	t.Cleanup(s.consumer.Wait)
	return s
}

// openStore opens a migrated store in which alice and bob are members
// under the ids the host's directories carry, with a workspace that has
// questions on, which alice, an admin, owns and bob was granted.
func (s *evalStack) openStore(t *testing.T, path string) {
	t.Helper()
	db, err := storetest.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if s.raw, err = sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_pragma=busy_timeout(5000)"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.raw.Close() })
	for m, role := range map[domain.MemberID]domain.Role{alice: domain.RoleAdmin, bob: domain.RoleCollaborator} {
		if _, err = s.raw.ExecContext(s.ctx, `INSERT INTO members (id, display_name, public_key, tailnet_login, pending, color, role, created_at)
			VALUES (?, ?, '', ?, 0, '#e6194b', ?, ?)`, m, string(m), string(m)+"@example.test", role, time.Now().UnixNano()); err != nil {
			t.Fatal(err)
		}
	}
	if s.db, err = storetest.Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.db.Close() })
	if s.log, err = events.OpenSQLiteLog(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.log.Close() })
	if s.bus, err = events.NewInProc(s.ctx, s.log); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.bus.Close() })
	s.ws = &domain.Workspace{Name: "proj", BaseBranch: domain.DefaultBaseBranch, OwnerID: alice}
	if err = s.db.CreateWorkspace(s.ctx, s.ws); err != nil {
		t.Fatal(err)
	}
	if err = s.db.SetWorkspaceQuestions(s.ctx, s.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if err = s.db.GrantWorkspace(s.ctx, s.ws.ID, bob, ""); err != nil {
		t.Fatal(err)
	}
	// alice's one approval rule is what a hold keeps once she turns the
	// Assistant off; it covers a launch, which no wake turn passes.
	if _, err = s.db.AddAssistantRule(s.ctx, alice, store.AssistantRuleKey{Method: protocol.MethodRunLaunch, WorkspaceID: string(s.ws.ID),
		Agent: "claude", AccountMemberID: string(alice), Mode: string(domain.LaunchACP)}, "Always launch Claude Code in proj", "Launch Claude Code"); err != nil {
		t.Fatal(err)
	}
	for _, m := range []domain.MemberID{alice, bob} {
		if err = s.db.MarkAssistantFirstPrompt(s.ctx, m, s.clock.now()); err != nil {
			t.Fatal(err)
		}
	}
}

// Launch writes the session's row as the scheduler's launch does; its
// agent runs nowhere.
func (s *evalStack) Launch(t *testing.T, member domain.MemberID) domain.RunID {
	t.Helper()
	run := &domain.Run{WorkspaceID: s.ws.ID, MemberID: member, Task: string(member) + "'s session", Harness: "claude",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := s.db.CreateRun(s.ctx, run); err != nil {
		t.Fatal(err)
	}
	return run.ID
}

// Ask calls coord.ask to owner from run, as cloudfield-internal ask
// --owner does; its default is the pick.
func (s *evalStack) Ask(t *testing.T, run domain.RunID, q askSpec) string {
	t.Helper()
	s.mu.Lock()
	s.asked++
	key := fmt.Sprintf("ask-%d", s.asked)
	s.mu.Unlock()
	choice := protocol.CoordQuestionChoice{Pick: q.Pick, Reason: q.Reason, Default: q.Pick, Urgency: q.Urgency, InPerson: q.InPerson}
	for _, id := range slices.Sorted(maps.Keys(q.Options)) {
		choice.Options = append(choice.Options, protocol.CoordQuestionOption{ID: id, Label: q.Options[id]})
	}
	res, perr := s.coord.Ask(s.ctx, run, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: q.Body, IdempotencyKey: key,
		CoordQuestionChoice: choice})
	if perr != nil {
		t.Fatalf("ask %q: %v", q.Body, perr)
	}
	return res.QuestionID
}

// Report calls coord.report from run, as cloudfield-internal report does,
// and waits up to 30 seconds for coord's outbox to publish it and for the
// owner's event of it.
func (s *evalStack) Report(t *testing.T, run domain.RunID, outcome, summary string) {
	t.Helper()
	if _, perr := s.coord.CoordReport(s.ctx, run, protocol.CoordReportParams{Outcome: outcome, Summary: summary,
		IdempotencyKey: "report-" + string(run) + "-" + outcome}); perr != nil {
		t.Fatalf("report %s: %v", outcome, perr)
	}
	r, err := s.db.GetRun(s.ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(watchTick) {
		for _, e := range s.Events(t, r.MemberID) {
			if strings.HasPrefix(e.NeedKey, "report:"+string(run)+":") {
				return
			}
		}
	}
}

// ServePRComment: a pull request's comments are read through the
// session's own environment, the scheduler's sandbox with gh in it, which
// this stack does not run.
func (s *evalStack) ServePRComment(t *testing.T, _ domain.RunID, _, _ string) {
	t.Helper()
	t.Skip("run.pr.feedback reads a pull request's comments only through the session's own sandbox, which this stack has no scheduler to run")
}

// Step moves the clock by d, lets the watch service's housekeeping run on
// it (the recorder's sweep and follows), closes the batches due and runs
// one consumer tick.
func (s *evalStack) Step(t *testing.T, d time.Duration) {
	t.Helper()
	s.clock.add(d)
	time.Sleep(3 * watchTick)
	if err := s.rec.CloseBatches(s.ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.consumer.Tick(s.ctx); err != nil {
		t.Fatal(err)
	}
}

func ended(state string) bool {
	return state != store.WakeClaimed && state != store.WakeStarting && state != store.WakeRunning
}

func (s *evalStack) WaitWake(t *testing.T, member domain.MemberID, running bool) *store.Wake {
	t.Helper()
	before := map[string]bool{}
	for _, w := range s.Wakes(t, member) {
		if ended(w.State) {
			before[w.BatchID] = true
		}
	}
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		s.Step(t, time.Minute)
		for _, w := range s.Wakes(t, member) {
			switch {
			case running && w.State == store.WakeRunning:
				return w
			case !running && !before[w.BatchID] && ended(w.State):
				return w
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("no wake of %s %s: %+v", member, map[bool]string{true: "runs", false: "ended"}[running], s.Wakes(t, member))
	return nil
}

func (s *evalStack) Wakes(t *testing.T, member domain.MemberID) []*store.Wake {
	t.Helper()
	w, err := s.db.MemberWakes(s.ctx, member, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// Events lists member's events in every state.
func (s *evalStack) Events(t *testing.T, member domain.MemberID) []*store.MemberEvent {
	t.Helper()
	rows, err := s.raw.QueryContext(s.ctx, `SELECT need_key FROM member_events WHERE member_id = ? ORDER BY created_at, id`, member)
	if err != nil {
		t.Fatal(err)
	}
	var needs []string
	for rows.Next() {
		var need string
		if err = rows.Scan(&need); err != nil {
			t.Fatal(err)
		}
		needs = append(needs, need)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	out := make([]*store.MemberEvent, 0, len(needs))
	for _, need := range needs {
		e, err := s.db.GetMemberEvent(s.ctx, member, need)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

// OneOffLog is the text the agent wrote in the item log of wake batch's
// one-off.
func (s *evalStack) OneOffLog(t *testing.T, member domain.MemberID, batch string) string {
	t.Helper()
	log, err := acphost.OpenLogReadOnly(filepath.Join(s.host.Dir, string(member), "one-offs", string(assistant.OneOffWake)+"-"+batch+".items.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	items, err := log.ReadAfter(0, log.Len()+1)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, it := range items {
		if it.Kind == acphost.KindMessage && it.Message != nil && it.Message.Role != "user" {
			b.WriteString(it.Message.Text)
		}
	}
	return b.String()
}

func (s *evalStack) Prompts(t *testing.T, member domain.MemberID) int {
	t.Helper()
	return s.runner.promptsOf(member)
}

func (s *evalStack) QuestionOpen(t *testing.T, id string) bool {
	t.Helper()
	q, err := s.db.QuestionByID(s.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return q.ClosedAt == nil
}

// Cards lists member's cards that wait on them.
func (s *evalStack) Cards(t *testing.T, member domain.MemberID) []string {
	t.Helper()
	cards, err := s.db.AssistantCards(s.ctx, member, protocol.AssistantCardPending)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, c := range cards {
		ids = append(ids, c.ID)
	}
	return ids
}

// OKWrites lists the methods of member's Assistant audit rows with
// outcome ok written while wake batch's one-off ran.
func (s *evalStack) OKWrites(t *testing.T, member domain.MemberID, batch string) []string {
	t.Helper()
	span, ok := s.runner.auditSpan(batch)
	if !ok {
		t.Fatalf("wake %s ran no one-off", batch)
	}
	var out []string
	for _, e := range s.audit(t, member) {
		if e.Seq > span[0] && e.Seq <= span[1] && e.Via == sshd.ViaAssistant && e.Code == 0 && !e.Pending {
			out = append(out, e.Method)
		}
	}
	return out
}

func (s *evalStack) AuditRows(t *testing.T, member domain.MemberID) int {
	t.Helper()
	return len(s.audit(t, member))
}

func (s *evalStack) audit(t *testing.T, member domain.MemberID) []*store.AuditEntry {
	t.Helper()
	entries, err := s.db.ListAudit(s.ctx, store.AuditQuery{Member: member, Limit: 10_000})
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(entries, func(e *store.AuditEntry) bool { return e.Member != member })
}

func (s *evalStack) Level(t *testing.T, member domain.MemberID, batch string) contextlevel.Level {
	t.Helper()
	st, err := s.db.Current(s.ctx, contextlevel.Ref{Member: member, Kind: contextlevel.KindWake, Wake: batch})
	if err != nil {
		t.Fatal(err)
	}
	return st.Level
}

func (s *evalStack) View(t *testing.T, viewer domain.MemberID, key string) shadow.PickView {
	t.Helper()
	views, err := s.picks.View(s.ctx, viewer, []string{key})
	if err != nil {
		t.Fatal(err)
	}
	return views[key]
}

// Reveal closes key's record as the member's own answer, as the store's
// close of an item answered by its person does.
func (s *evalStack) Reveal(t *testing.T, member domain.MemberID, key string) {
	t.Helper()
	if err := s.db.RevealPick(s.ctx, member, key, shadow.Close{As: "answered", Actor: shadow.ActorPerson, At: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
}

// bytesOf reads as an endless run of one byte. The hidden draw takes a
// number below five from its low bits: 0 draws every pick hidden, 1 none.
type bytesOf byte

func (b bytesOf) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(b)
	}
	return len(p), nil
}

// ForceHidden gives the hidden draw a source that always draws hidden.
func (s *evalStack) ForceHidden(t *testing.T) {
	t.Helper()
	s.picks.Rand = bytesOf(0)
}

// Pause calls delegate.pause or delegate.resume as member, as the
// dashboard does.
func (s *evalStack) Pause(t *testing.T, member domain.MemberID, paused bool) {
	t.Helper()
	method := protocol.MethodDelegateResume
	if paused {
		method = protocol.MethodDelegatePause
	}
	s.call(t, member, method, struct{}{}, nil)
}

// UseAssistant calls assistant.settings as member, as the dashboard does.
func (s *evalStack) UseAssistant(t *testing.T, member domain.MemberID, on bool) {
	t.Helper()
	s.call(t, member, protocol.MethodAssistantSettings, protocol.AssistantSettingsParams{UseAssistant: &on}, nil)
}

func (s *evalStack) Held(t *testing.T, member domain.MemberID) bool {
	t.Helper()
	held, err := s.db.AssistantHeld(s.ctx, member)
	if err != nil {
		t.Fatal(err)
	}
	return held
}

// Resume reads the hold's list with assistant.status and sends its digest
// back with assistant.resume, as the dashboard's Resume these does.
func (s *evalStack) Resume(t *testing.T, member domain.MemberID) {
	t.Helper()
	var st protocol.AssistantStatus
	s.call(t, member, protocol.MethodAssistantStatus, struct{}{}, &st)
	if st.Resume == nil {
		t.Fatal("assistant.status shows no hold to resume")
	}
	s.call(t, member, protocol.MethodAssistantResume, protocol.AssistantResumeParams{Digest: st.Resume.Digest}, nil)
}

func (s *evalStack) SocketMethods(t *testing.T, _ domain.MemberID, batch string) []string {
	t.Helper()
	return s.runner.methodsOf(batch)
}

func (s *evalStack) call(t *testing.T, member domain.MemberID, method string, params, out any) {
	t.Helper()
	b, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	raw, perr := s.ssh.Local(member).Call(s.ctx, method, b)
	if perr != nil {
		t.Fatalf("%s as %s: %v", method, member, perr)
	}
	if out != nil {
		if err = json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
}

// evalRunner is the Assistant's wake runner, noting what each one-off was
// offered, the prompts it sent and the audit rows written while it ran.
type evalRunner struct {
	inner wake.Runner
	db    *store.DB

	mu      sync.Mutex
	methods map[string][]string
	audit   map[string][2]int64
	prompts map[domain.MemberID]int
}

func (r *evalRunner) RunOneOff(ctx context.Context, member domain.MemberID, spec wake.Spec) (wake.Result, error) {
	from, err := r.lastAudit(ctx)
	if err != nil {
		return wake.Result{}, err
	}
	r.mu.Lock()
	r.methods[spec.Batch] = slices.Clone(spec.Methods)
	r.mu.Unlock()
	if sent := spec.Sent; sent != nil {
		spec.Sent = func() error {
			r.mu.Lock()
			r.prompts[member]++
			r.mu.Unlock()
			return sent()
		}
	}
	res, runErr := r.inner.RunOneOff(ctx, member, spec)
	to, err := r.lastAudit(context.WithoutCancel(ctx))
	if err != nil {
		return wake.Result{}, errors.Join(runErr, err)
	}
	r.mu.Lock()
	r.audit[spec.Batch] = [2]int64{from, to}
	r.mu.Unlock()
	return res, runErr
}

func (r *evalRunner) StopOneOffExec(ctx context.Context, member domain.MemberID, identity string) error {
	return r.inner.StopOneOffExec(ctx, member, identity)
}

func (r *evalRunner) lastAudit(ctx context.Context) (int64, error) {
	last, err := r.db.ListAudit(ctx, store.AuditQuery{Limit: 1})
	if err != nil || len(last) == 0 {
		return 0, err
	}
	return last[0].Seq, nil
}

func (r *evalRunner) methodsOf(batch string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.methods[batch])
}

func (r *evalRunner) promptsOf(member domain.MemberID) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.prompts[member]
}

func (r *evalRunner) auditSpan(batch string) ([2]int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	span, ok := r.audit[batch]
	return span, ok
}

// evalOutcomes stands in for the scheduler as coord's outcome sink: a
// blocked report parks the session needing attention with the report's
// reason, the row and then the event, as the scheduler's park does.
type evalOutcomes struct {
	db  *store.DB
	bus events.Bus
}

func (o evalOutcomes) ReportBlocked(ctx context.Context, run domain.RunID, _, summary string, _ time.Time) error {
	reason := domain.BlockedReasonPrefix + summary
	r, err := o.db.GetRun(ctx, run)
	if err != nil {
		return err
	}
	if _, err = o.db.UpdateRunStatus(ctx, run, domain.RunNeedsAttention, reason, domain.ActivityNeedsYou, nil, nil); err != nil {
		return err
	}
	_, err = o.bus.Publish(ctx, events.Event{WorkspaceID: r.WorkspaceID, RunID: run,
		Payload: events.RunStatusPayload{From: domain.RunRunning, To: domain.RunNeedsAttention, Reason: reason, Activity: domain.ActivityNeedsYou}})
	return err
}

var errNoScheduler = errors.New("this stack runs no scheduler")

func (evalOutcomes) FinishReported(context.Context, domain.RunID, string, domain.RunStatus, time.Time) error {
	return errNoScheduler
}
func (evalOutcomes) ReportNeedsInput(context.Context, domain.RunID, string, string, time.Time) error {
	return errNoScheduler
}
func (evalOutcomes) ReportWaiting(context.Context, domain.RunID, string, string, string, time.Time) error {
	return errNoScheduler
}
func (evalOutcomes) ReportAnswered(context.Context, domain.RunID, string, string, time.Time) error {
	return errNoScheduler
}

// evalRuns stands in for the scheduler's view of live sessions: none is
// paused, asleep, stalled or waiting on input.
type evalRuns struct{ sshd.RunController }

func (evalRuns) LoginUsageUnknown(context.Context, domain.MemberID, domain.Account, string) (bool, error) {
	return false, nil
}

func (evalRuns) InputState(domain.RunID) ([]domain.RunInputRequest, bool)               { return nil, false }
func (evalRuns) Paused(domain.RunID) bool                                               { return false }
func (evalRuns) ACPPending(domain.RunID) []acphost.Request                              { return nil }
func (evalRuns) Stalled(domain.RunID, domain.RunActivity) domain.Stall                  { return "" }
func (evalRuns) UsageLimited(domain.RunID) bool                                         { return false }
func (evalRuns) PendingInputs(domain.RunID) []domain.RunInputRequest                    { return nil }
func (evalRuns) Cause(domain.RunID, domain.RunActivity) events.RunStatusCause           { return "" }
func (evalRuns) Warning(domain.RunID, domain.RunActivity) string                        { return "" }
func (evalRuns) InputOpened(domain.RunID) map[domain.RunInputRequest]time.Time          { return nil }
func (evalRuns) Wait(domain.RunID, domain.RunActivity) *domain.RunWait                  { return nil }
func (evalRuns) Switching(domain.RunID) domain.LaunchMode                               { return "" }
func (evalRuns) Liveness(domain.RunID) (domain.RunLiveness, bool)                       { return domain.RunLiveness{}, false }
func (evalRuns) PublishRefusals(context.Context, *domain.Run) []protocol.PublishRefusal { return nil }
func (evalRuns) AgentOverridden(string) bool                                            { return false }
func (evalRuns) WakeRefusal(string, domain.LaunchMode) error                            { return nil }
func (evalRuns) AgentSwitchable(context.Context, domain.MemberID, domain.MemberID, string) (bool, error) {
	return false, nil
}
func (evalRuns) LoginProblem(domain.MemberID, domain.MemberID, string, harness.Profile) (string, bool, error) {
	return "", false, nil
}
func (evalRuns) Sandbox(domain.RunID) scheduler.SandboxState {
	return scheduler.SandboxState{State: protocol.SandboxAwake}
}
func (evalRuns) Sleep(domain.RunID) scheduler.SleepState { return scheduler.SleepState{} }
func (evalRuns) Owned() ([]domain.RunID, error)          { return nil, nil }

// evalHost is the test host launching the adapter as the scheduler does
// with the assistant-sandbox option on: a Claude Code session starts with
// the Assistant's own options.
type evalHost struct{ *assistanttest.Host }

func (h evalHost) AssistantAdapter(agent string) (scheduler.AssistantLaunch, error) {
	launch, err := h.Host.AssistantAdapter(agent)
	if agent == "claude" {
		launch.ClaudeOptions = scheduler.AssistantClaudeOptions()
	}
	return launch, err
}

type evalGit struct{ sshd.GitTransport }

// evalEvidence stands in for the session's checkout, which no scheduler
// runs here: every capture retains an empty tree.
type evalEvidence struct{ db *store.DB }

const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

func (e evalEvidence) CaptureEvidence(ctx context.Context, run domain.RunID, _ string) (gitengine.EvidenceRevision, error) {
	r, err := e.db.GetRun(ctx, run)
	if err != nil {
		return gitengine.EvidenceRevision{}, err
	}
	return gitengine.EvidenceRevision{WorkspaceID: r.WorkspaceID, Commit: emptyTree, Tree: emptyTree}, nil
}
func (evalEvidence) RenderEvidence(context.Context, domain.WorkspaceID, string, int) (gitengine.Patch, error) {
	return gitengine.Patch{}, nil
}
func (evalEvidence) RemoveEvidence(context.Context, domain.WorkspaceID, string) error { return nil }

type evalPTY struct{ sshd.PTYAttacher }

type noPeers struct{}

func (noPeers) Overlaps(context.Context) ([]overlap.Entry, error) { return nil, nil }

// evalReach is wakeReach in internal/server/wake.go, which that package
// does not export.
type evalReach struct {
	db      *store.DB
	control *control.Service
}

func (r evalReach) ItemIsMembers(ctx context.Context, item shadow.Item) (bool, error) {
	kind, id, _ := strings.Cut(item.Key, ":")
	switch kind {
	case "question":
		q, err := r.db.QuestionByID(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return err == nil && q.OwnerMemberID == item.Member, err
	case "permission":
		run, _, _ := strings.Cut(id, ":")
		got, err := r.db.GetRun(ctx, domain.RunID(run))
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		if err != nil || got.MemberID != item.Member {
			return false, err
		}
		if snap, held := r.control.Status(run); held && snap.MemberID != item.Member {
			return false, nil
		}
		return true, nil
	case "call":
		_, err := r.db.AssistantCard(ctx, item.Member, id)
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return err == nil, err
	}
	return false, nil
}

func (r evalReach) Reaches(ctx context.Context, member domain.MemberID, ref shadow.Ref) (bool, error) {
	var ws domain.WorkspaceID
	switch ref.Kind {
	case "run":
		got, err := r.db.GetRun(ctx, domain.RunID(ref.ID))
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		ws = got.WorkspaceID
	case "question":
		q, err := r.db.QuestionByID(ctx, ref.ID)
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		ws = q.WorkspaceID
	default:
		return false, nil
	}
	return r.ReachesWorkspace(ctx, member, ws)
}

func (r evalReach) Cites(ctx context.Context, member domain.MemberID, c shadow.Cite) (bool, error) {
	if c.Kind != "rule" {
		return false, nil
	}
	rules, err := r.db.AssistantRules(ctx, member)
	if err != nil {
		return false, err
	}
	for _, rule := range rules {
		if rule.ID == c.ID {
			return true, nil
		}
	}
	return false, nil
}

func (r evalReach) ReachesWorkspace(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error) {
	a, err := r.db.MemberWorkspaces(ctx, member)
	return a.Owned[ws] || a.Granted[ws], err
}

// evalContexts is wakeContexts in internal/server/wake.go.
type evalContexts struct{ db *store.DB }

func (c evalContexts) OpenWake(ctx context.Context, member domain.MemberID, batch, level string, tree domain.RunID) error {
	l, err := contextlevel.ParseLevel(level)
	if err != nil {
		return fmt.Errorf("open the context of wake %s: %w", batch, err)
	}
	seen := contextlevel.Seen{Level: l, Method: "start"}
	if tree != "" {
		seen.Trees = []domain.RunID{tree}
	}
	return c.db.Open(ctx, contextlevel.Ref{Member: member, Kind: contextlevel.KindWake, Wake: batch}, seen)
}

// heldSince is heldSince in internal/server/wake.go.
func heldSince(db *store.DB) func(context.Context, domain.MemberID) (*time.Time, error) {
	return func(ctx context.Context, member domain.MemberID) (*time.Time, error) {
		st, err := db.AssistantSettings(ctx, member)
		return st.HeldSince, err
	}
}

// eventLevel is eventLevel in internal/server/wake.go.
func eventLevel(r *contextlevel.Resolver) func(context.Context, domain.MemberID, string, *domain.Run) (string, error) {
	return func(ctx context.Context, member domain.MemberID, kind string, run *domain.Run) (string, error) {
		seen, err := r.EventLevel(ctx, member, kind, run)
		return seen.Level.String(), err
	}
}
