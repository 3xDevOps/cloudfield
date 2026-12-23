package children

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/ctxlock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fallback"
	agentharness "github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/quota"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type fakeRuns struct {
	// discarded is each parent and the subsession whose kept checkout it
	// discarded.
	discarded []domain.RunID
	// spare is the session ID of the spare session that waits for a
	// subsession, and dropped those removed. A launch misses the spare
	// while missed is set, which AwaitSpare clears after awaitGone.
	spare   domain.RunID
	dropped []domain.RunID
	// finalized are the sessions whose branch name FinalizeBranch made
	// final.
	finalized []domain.RunID
	// reserved are the launches a spare was asked for, and startLogin the
	// login a subsession that inherits none starts on.
	reserved   []reservedLaunch
	startLogin domain.LoginID
	missed     bool
	awaitGone  func()
	db         *store.DB
	// inflight counts launches still running: repairStarted can mark a
	// child started once its row exists, before its launch has finished.
	inflight atomic.Int32
	mu       sync.Mutex
	launched []domain.LaunchOptions
	// ordered are the starts the last StartOrder was given, and orderQueue
	// the queue it named.
	ordered    []domain.RunID
	orderQueue string
	accounts   []domain.MemberID
	killed     []domain.RunID
	closed     []domain.RunID
	paused     map[domain.RunID]bool
	// helpers are the subsessions that run beside their parent, and
	// helpersPublished those PublishHelper published.
	helpers          map[domain.RunID]bool
	helpersPublished []domain.RunID
	// helperAsked runs as PublishHelper is asked about a subsession.
	helperAsked func(domain.RunID)
	// keptOpen is why a return keeps a subsession open, and savedGone why
	// its saved commits are no longer there.
	keptOpen  map[domain.RunID]string
	commits   map[domain.RunID]string
	keptCheck bool
	savedGone error
	// sandboxes are what Sandbox answers, none for any other session.
	sandboxes map[domain.RunID]protocol.RunSandbox
	// returning runs while a return checks its subsession.
	returning func(run domain.RunID)
	// full is the capacity refusal every launch gets while set, and
	// attempts counts the launches asked for.
	full     error
	attempts int
	// beside is how many times HelperPlacement answers that the
	// subsession runs beside its parent, before it answers with a reason.
	beside int
	// ownVM is that reason; empty is a server that runs no subsession
	// beside its session.
	ownVM string
	// placed are the accounts HelperPlacement was asked about, in order.
	placed []domain.Account
	// childRefusal is what ChildLogin refuses with, when set.
	childRefusal error
	// payerReads counts LoginPayer's calls.
	payerReads atomic.Int32
	// payer is what LoginPayer answers, and perUse what LoginUsageUnknown
	// does.
	payer  string
	perUse bool
	// beforeClose runs as a close on a parent's say-so starts.
	beforeClose func(run domain.RunID)
	// newCLI are the runs whose container has the command's new name.
	newCLI map[domain.RunID]bool
}

var (
	errNoRoom      = errors.New("scheduler: insufficient host memory headroom")
	errSpareMissed = errors.New("scheduler: the spare session it was reserved under is being removed")
)

func (f *fakeRuns) tried() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts
}

func (f *fakeRuns) ReturnToParent(ctx context.Context, run, _ domain.RunID, report string, adopt bool, still func([]domain.SavedCheckout) error) error {
	if err := still(f.saved(run)); err != nil {
		return err
	}
	f.mu.Lock()
	kept, returning := f.keptOpen[run], f.returning
	f.mu.Unlock()
	if returning != nil {
		returning(run)
	}
	if kept != "" {
		return &domain.KeptOpenError{Reason: kept, Check: f.keptCheck}
	}
	now := time.Now().UTC()
	if _, err := f.db.FinishRunReturned(ctx, run, report, domain.ReportedSuccessReason, f.saved(run), adopt, now); err != nil {
		return err
	}
	return f.db.SetRunSandboxReleased(ctx, run, now)
}

func (f *fakeRuns) ReturnReport(_ context.Context, run, _ domain.RunID, _ string) ([]domain.SavedCheckout, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if kept := f.keptOpen[run]; kept != "" {
		return nil, &domain.KeptOpenError{Reason: kept}
	}
	return []domain.SavedCheckout{{Key: run, Commit: cmp.Or(f.commits[run], "c")}}, nil
}

func (f *fakeRuns) saved(run domain.RunID) []domain.SavedCheckout {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []domain.SavedCheckout{{Key: run, Commit: cmp.Or(f.commits[run], "c")}}
}

func (f *fakeRuns) CheckSaved(context.Context, *domain.Run, []domain.SavedCheckout) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.savedGone == nil, f.savedGone
}

func (f *fakeRuns) Sandbox(run domain.RunID) protocol.RunSandbox {
	f.mu.Lock()
	defer f.mu.Unlock()
	if sandbox, ok := f.sandboxes[run]; ok {
		return sandbox
	}
	return protocol.RunSandbox{State: protocol.SandboxNone}
}

func (f *fakeRuns) BesideParent(domain.RunID) bool { return false }

func (f *fakeRuns) CapacityRefused(err error) bool { return errors.Is(err, errNoRoom) }

func (f *fakeRuns) AwakeSettings(ctx context.Context) (domain.AwakeSettings, error) {
	return f.db.AwakeSettings(ctx)
}

func (f *fakeRuns) StartOrder(_ context.Context, queue string, asks []domain.StartAsk) ([]domain.RunID, error) {
	ids := make([]domain.RunID, len(asks))
	for i, ask := range asks {
		ids[i] = ask.Run
	}
	f.mu.Lock()
	f.orderQueue, f.ordered = queue, ids
	f.mu.Unlock()
	return ids, nil
}

func (f *fakeRuns) RunCLI(_ context.Context, run domain.RunID) string {
	if f.newCLI[run] {
		return coordhooks.NewCLI
	}
	return coordhooks.OldCLI
}

func (f *fakeRuns) LaunchWithOptions(ctx context.Context, ws domain.WorkspaceID, member, account domain.MemberID, task, harness string, mode domain.LaunchMode, opts domain.LaunchOptions) (*domain.Run, error) {
	f.inflight.Add(1)
	defer f.inflight.Add(-1)
	f.mu.Lock()
	f.attempts++
	full := f.full
	if f.missed {
		full = errSpareMissed
	}
	f.mu.Unlock()
	if full != nil {
		return nil, full
	}
	r := &domain.Run{ID: opts.ReservedRunID, WorkspaceID: ws, MemberID: member, AccountMemberID: account, Task: task, Harness: harness,
		Mode: mode, Model: opts.Model, Status: domain.RunRunning, BaseCommit: opts.FromCommit}
	if err := f.db.CreateRunWithID(ctx, r); err != nil {
		return nil, err
	}
	if _, err := f.db.UpdateRunStatus(ctx, r.ID, domain.RunRunning, "", domain.ActivityWorking, nil, nil); err != nil {
		return nil, err
	}
	opts.Created(r.ID)
	opts.Admitted()
	f.mu.Lock()
	f.launched = append(f.launched, opts)
	f.accounts = append(f.accounts, account)
	f.mu.Unlock()
	return r, nil
}

func (f *fakeRuns) SettleForParent(ctx context.Context, run, parent domain.RunID, attached func() error) error {
	return f.StopForParent(ctx, run, parent, attached)
}

func (f *fakeRuns) StopForParent(ctx context.Context, run, parent domain.RunID, attached func() error) error {
	if err := attached(); err != nil {
		return err
	}
	if r, err := f.db.GetRun(ctx, run); err != nil || r.Status.Terminal() {
		return err
	}
	f.mu.Lock()
	f.killed = append(f.killed, run)
	f.mu.Unlock()
	now := time.Now()
	_, err := f.db.UpdateRunStatus(ctx, run, domain.RunCompleted, "stopped by parent session "+string(parent), "", nil, &now)
	return err
}

func (f *fakeRuns) Paused(run domain.RunID) bool { return f.paused[run] }

func (f *fakeRuns) PublishHelper(_ context.Context, run domain.RunID) (bool, error) {
	if f.helperAsked != nil {
		f.helperAsked(run)
	}
	if f.helpers[run] {
		f.helpersPublished = append(f.helpersPublished, run)
	}
	return f.helpers[run], nil
}

func (f *fakeRuns) WakeRefusal(agent string, mode domain.LaunchMode) error {
	return agentharness.WakeRefusal(agent, mode)
}

func (f *fakeRuns) CloseForParent(ctx context.Context, run domain.RunID, _ domain.MemberID, outcome domain.RunStatus, attached func() error) error {
	if f.beforeClose != nil {
		f.beforeClose(run)
	}
	if err := attached(); err != nil {
		return err
	}
	f.mu.Lock()
	f.closed = append(f.closed, run)
	f.mu.Unlock()
	if outcome != domain.RunCompleted {
		now := time.Now()
		_, err := f.db.UpdateRunStatus(ctx, run, outcome, "closed", "", nil, &now)
		return err
	}
	if r, err := f.db.GetRun(ctx, run); err == nil && r.Status.Terminal() && r.Status != domain.RunCompleted {
		return errors.New("a final run cannot be marked complete")
	}
	_, _, err := f.db.SetRunReview(ctx, run, domain.ReviewAccepted, "")
	return err
}

func (f *fakeRuns) DiscardKeptForParent(_ context.Context, run, parent domain.RunID, attached func() error) ([]protocol.ChildKept, error) {
	if err := attached(); err != nil {
		return nil, err
	}
	f.discarded = append(f.discarded, parent+" discards "+run)
	return []protocol.ChildKept{{Branch: "cloudfield/review", Reason: "a stash"}}, nil
}

func (f *fakeRuns) DefaultMode(_ context.Context, _, _ domain.MemberID, agent string) (domain.LaunchMode, error) {
	if agent == "antigravity" {
		return domain.LaunchTUI, nil
	}
	return domain.LaunchACP, nil
}

func (f *fakeRuns) FallbackLaunchable(context.Context, domain.MemberID, domain.MemberID, domain.Account, string, domain.LaunchMode, domain.Permission) (bool, error) {
	return true, nil
}

func (f *fakeRuns) LoginPayer(context.Context, domain.WorkspaceID, domain.MemberID, string, domain.LaunchMode) (string, error) {
	f.payerReads.Add(1)
	return f.payer, nil
}

func (f *fakeRuns) LoginUsageUnknown(context.Context, domain.MemberID, domain.Account, string) (bool, error) {
	return f.perUse, nil
}

type reservedLaunch struct {
	account domain.MemberID
	opts    domain.LaunchOptions
}

func (f *fakeRuns) ReserveSpare(_ context.Context, _ domain.WorkspaceID, _ domain.MemberID, _, _ string, _ domain.LaunchMode, launch func() (domain.MemberID, domain.LaunchOptions, error)) domain.RunID {
	account, opts, err := launch()
	if err != nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reserved = append(f.reserved, reservedLaunch{account, opts})
	return f.spare
}

func (f *fakeRuns) HelperPlacement(_ context.Context, _ *domain.Run, _ domain.MemberID, account domain.Account, _ string, _ domain.LaunchMode, _ domain.Permission, _ int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.placed = append(f.placed, account)
	if f.beside > 0 {
		f.beside--
		return ""
	}
	if f.ownVM != "" {
		return f.ownVM
	}
	return domain.HelpersOff
}

func (f *fakeRuns) DropReservedSpare(_ domain.MemberID, run domain.RunID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dropped = append(f.dropped, run)
}

func (f *fakeRuns) FinalizeBranch(_ context.Context, run domain.RunID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finalized = append(f.finalized, run)
	return nil
}

func (f *fakeRuns) drops() []domain.RunID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.dropped)
}

func (f *fakeRuns) SpareMissed(err error) bool { return errors.Is(err, errSpareMissed) }

func (f *fakeRuns) AwaitSpare(context.Context, domain.RunID) {
	f.awaitGone()
	f.mu.Lock()
	f.missed = false
	f.mu.Unlock()
}

// ChildLogin inherits an added login and starts on the default otherwise.
func (f *fakeRuns) ChildLogin(_ context.Context, _ domain.WorkspaceID, _, _ domain.MemberID, inherited domain.LoginID, _ string, _ domain.LaunchMode, _ domain.Permission) (domain.LoginID, error) {
	if f.childRefusal != nil {
		return "", f.childRefusal
	}
	if inherited.Added() {
		return inherited, nil
	}
	return f.startLogin, nil
}

func (f *fakeRuns) AgentModels(context.Context, domain.MemberID, domain.MemberID, string, bool) (protocol.AgentModelsResult, error) {
	return protocol.AgentModelsResult{Models: []protocol.AgentModel{{ID: "gpt-5-codex"}}}, nil
}

// fakeGit publishes every branch at head; keptErr is what publishing an
// ended session's kept checkout fails with. published, when set, runs as a
// live branch is published, and fetches counts the parent's fetches.
type fakeGit struct {
	head          string
	keptErr       error
	published     func()
	fetches       int
	fetchCaptured func(domain.WorkspaceID, artifact.Receipt, domain.RunID, string) (string, error)
}

func (g *fakeGit) PublishRunBranch(context.Context, domain.RunID) (string, error) {
	if g.published != nil {
		g.published()
	}
	return g.head, nil
}
func (g *fakeGit) PublishKeptBranch(context.Context, domain.RunID) error { return g.keptErr }
func (g *fakeGit) FetchRunBranch(context.Context, domain.WorkspaceID, string, domain.RunID, string) (string, error) {
	g.fetches++
	return g.head, nil
}

func (g *fakeGit) FetchSaved(_ context.Context, saved domain.SavedCheckout, _ domain.RunID, ref string) (string, error) {
	return saved.Commit, nil
}

func (g *fakeGit) FetchCaptured(_ context.Context, ws domain.WorkspaceID, tree artifact.Receipt, into domain.RunID, ref string) (string, error) {
	return g.fetchCaptured(ws, tree, into, ref)
}

// fakeAgents signs every member in to every agent except those in missing,
// and cannot list the agents on an account in broken. more follows claude
// and codex on every account.
type fakeAgents struct {
	missing, broken map[domain.MemberID]bool
	more            []protocol.AgentInfo
}

func (a fakeAgents) ListAgents(_ context.Context, _, account domain.MemberID) ([]protocol.AgentInfo, error) {
	if a.broken[account] {
		return nil, errors.New("decode harness definition: boom")
	}
	found := !a.missing[account]
	var out []protocol.AgentInfo
	for _, name := range []string{"claude", "codex"} {
		out = append(out, protocol.AgentInfo{Name: name, Installed: true, EnhancedInstalled: true, LoginFound: &found})
	}
	return append(out, a.more...), nil
}

type mail struct {
	from, to domain.RunID
	body     string
}

// fakeMail dedupes by key, or, with db set, appends to the real mailbox and
// keeps the errors it returns.
type fakeMail struct {
	mu   sync.Mutex
	sent []mail
	keys map[string]bool
	fail bool
	db   *store.DB
	errs []error
	// stored counts the notices sent as ones that start no sandbox.
	stored int
}

func (m *fakeMail) Notify(ctx context.Context, from, to domain.RunID, body, _, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("inbox full")
	}
	if m.db != nil {
		target, err := m.db.GetRun(ctx, to)
		if err != nil {
			return err
		}
		created, err := m.db.AppendRunMessageCreated(ctx, &store.RunMessage{WorkspaceID: target.WorkspaceID, FromRun: from, ToRun: to,
			Kind: store.RunMessageKindMessage, Body: body, IdempotencyKey: key}, protocol.CoordMaxUnread)
		if err != nil {
			m.errs = append(m.errs, err)
			return err
		}
		if created {
			m.sent = append(m.sent, mail{from, to, body})
		}
		return nil
	}
	if m.keys[key] {
		return nil
	}
	m.keys[key] = true
	m.sent = append(m.sent, mail{from, to, body})
	return nil
}

func (m *fakeMail) NotifyStored(ctx context.Context, from, to domain.RunID, body, correlation, key string) error {
	m.mu.Lock()
	m.stored++
	m.mu.Unlock()
	return m.Notify(ctx, from, to, body, correlation, key)
}

type harness struct {
	t      *testing.T
	ctx    context.Context
	db     *store.DB
	svc    *Service
	runs   *fakeRuns
	mail   *fakeMail
	now    time.Time
	agents *fakeAgents
	git    *fakeGit
	ws     *domain.Workspace
	ada    *domain.Member
	bob    *domain.Member
	// path is the database file.
	path string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessUsing(t, store.Open)
}

func newHarnessUsing(t *testing.T, open func(string) (*store.DB, error)) *harness {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "aether.db")
	db, err := open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	h := &harness{t: t, ctx: ctx, db: db, path: path, runs: &fakeRuns{db: db, paused: map[domain.RunID]bool{}}, mail: &fakeMail{keys: map[string]bool{}}, agents: &fakeAgents{missing: map[domain.MemberID]bool{}, broken: map[domain.MemberID]bool{}}, git: &fakeGit{head: strings.Repeat("a", 40)}}
	h.now = time.Now()
	h.ws = &domain.Workspace{Name: "app"}
	if err = db.CreateWorkspace(ctx, h.ws); err != nil {
		t.Fatal(err)
	}
	h.ada, h.bob = h.member("Ada", domain.RoleAdmin), h.member("Bob", domain.RoleCollaborator)
	var mu ctxlock.Mutex
	h.svc, err = New(Config{
		Store: db, Runs: h.runs, Git: h.git,
		Agents: func() Agents { return h.agents },
		Authorize: func(ctx context.Context, st store.Store, actor domain.MemberID, account string, workspaces []domain.WorkspaceID) (domain.MemberID, error) {
			return fallback.ResolveLaunchAccountIn(ctx, st, actor, account, workspaces)
		},
		AuthorizationMu: &mu,
		Now:             func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.svc.SetMailer(h.mail)
	return h
}

func (h *harness) member(name string, role domain.Role) *domain.Member {
	h.t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		h.t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		h.t.Fatal(err)
	}
	m := &domain.Member{DisplayName: name, PublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), Role: role}
	if err := h.db.CreateMember(h.ctx, m); err != nil {
		h.t.Fatal(err)
	}
	return m
}

func (h *harness) run(owner domain.MemberID, mode domain.LaunchMode, task string) *domain.Run {
	h.t.Helper()
	r := &domain.Run{WorkspaceID: h.ws.ID, MemberID: owner, Task: task, Harness: "claude", Mode: mode, Status: domain.RunRunning}
	if err := h.db.CreateRun(h.ctx, r); err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.db.UpdateRunStatus(h.ctx, r.ID, domain.RunRunning, "", domain.ActivityWorking, nil, nil); err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *harness) enable(member domain.MemberID, p protocol.ChildSettingsParams) {
	h.t.Helper()
	if _, err := h.svc.SetSettings(h.ctx, member, p); err != nil {
		h.t.Fatal(err)
	}
}

func on() *bool { t := true; return &t }

func (h *harness) start(parent domain.RunID, p protocol.ChildStartParams) (protocol.ChildReceipt, error) {
	if p.Purpose == "" {
		p.Purpose = "adversarial review"
	}
	if p.Task == "" {
		p.Task = "review the last commit"
	}
	if p.IdempotencyKey == "" {
		p.IdempotencyKey = fmt.Sprintf("k-%d", time.Now().UnixNano())
	}
	raw, _ := json.Marshal(p)
	out, err := h.svc.HandleAgent(h.ctx, parent, protocol.MethodChildStart, raw)
	if err != nil {
		return protocol.ChildReceipt{}, err
	}
	return out.(protocol.ChildReceipt), nil
}

func (h *harness) mustStart(parent domain.RunID, p protocol.ChildStartParams) protocol.ChildReceipt {
	h.t.Helper()
	out, err := h.start(parent, p)
	if err != nil {
		h.t.Fatalf("subsession start: %v", err)
	}
	return out
}

// settle runs reconcile passes until two in a row find no launch pending.
func (h *harness) settle() {
	h.t.Helper()
	var launching []*domain.ChildReservation
	var inflight int32
	var held int
	idle := false
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		h.svc.reconcile(h.ctx)
		var err error
		launching, err = h.db.ChildrenInState(h.ctx, domain.ChildLaunching)
		if err != nil {
			h.t.Fatal(err)
		}
		inflight = h.runs.inflight.Load()
		h.svc.mu.Lock()
		held = len(h.svc.inFlight)
		h.svc.mu.Unlock()
		if len(launching) == 0 && inflight == 0 && held == 0 {
			if idle {
				return
			}
			idle = true
			continue
		}
		idle = false
		time.Sleep(20 * time.Millisecond)
	}
	h.t.Fatalf("subsessions still launching after 30s: %d launching, %d launches in the fake, %d held in flight", len(launching), inflight, held)
}

func code(err error) int {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	return 0
}

func TestOnByDefaultAndOffRefuses(t *testing.T) {
	h := newHarness(t)
	parent := h.run(h.ada.ID, domain.LaunchACP, "fix login")
	settings, _ := h.svc.Settings(h.ctx, h.ada.ID)
	if !settings.Enabled {
		t.Fatalf("default settings = %+v, want subsessions on", settings)
	}
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "review"})
	off := false
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: &off})
	_, err := h.start(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "again"})
	if code(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "Settings → Subsessions") {
		t.Fatalf("start with subsessions off = %v, want a denial pointing at Settings", err)
	}
	if bob, _ := h.svc.Settings(h.ctx, h.bob.ID); !bob.Enabled {
		t.Fatal("one member's setting changed another's")
	}
}

func TestRunSettingOverridesOnlyWhileItsSetterOwnsTheRun(t *testing.T) {
	h := newHarness(t)
	parent := h.run(h.ada.ID, domain.LaunchACP, "fix login")
	if _, err := h.svc.Allow(h.ctx, h.bob, parent.ID, domain.ChildrenOn); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("a teammate allowing another's run = %v, want denied", err)
	}
	if _, err := h.svc.Allow(h.ctx, h.ada, parent.ID, domain.ChildrenOn); err != nil {
		t.Fatal(err)
	}
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"})
	off := false
	h.enable(h.bob.ID, protocol.ChildSettingsParams{Enabled: &off})
	if err := h.db.TransferRun(h.ctx, parent.ID, h.bob.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.start(parent.ID, protocol.ChildStartParams{Harness: "codex"}); code(err) != protocol.CodeDenied {
		t.Fatalf("after a handoff to a member with subsessions off = %v, want denied", err)
	}
}

// A subsession starts from its parent's branch by the name it has once
// the start made that name final, not the one it read before.
func TestASubsessionStartsFromTheParentsFinalBranchName(t *testing.T) {
	h := newHarness(t)
	parent := h.run(h.ada.ID, domain.LaunchACP, "fix login")
	h.git.published = func() {
		if err := h.db.SetRunBranch(h.ctx, parent.ID, "cloudfield/fix-login", domain.BranchByAgent); err != nil {
			t.Error(err)
		}
	}
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"})
	children, err := h.db.ListChildren(h.ctx, parent.ID)
	if err != nil || len(children) != 1 {
		t.Fatalf("children = %v, %v; want one", children, err)
	}
	if children[0].BaseBranch != "cloudfield/fix-login" {
		t.Fatalf("subsession's base branch = %q, want cloudfield/fix-login", children[0].BaseBranch)
	}
	h.runs.mu.Lock()
	defer h.runs.mu.Unlock()
	if !slices.Equal(h.runs.finalized, []domain.RunID{parent.ID}) {
		t.Fatalf("branch names made final = %v, want the parent's", h.runs.finalized)
	}
}

// A subsession is reserved under the session ID of the spare session that
// waits for one of its kind, so its launch claims that spare.
func TestStartReservesTheSubsessionUnderItsSparesID(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	a := h.run(h.ada.ID, domain.LaunchACP, "parent a")
	h.runs.spare = "run-spare"
	if got := h.mustStart(a.ID, protocol.ChildStartParams{Harness: "codex", IdempotencyKey: "review-1"}); got.RunID != "run-spare" || len(h.runs.drops()) != 0 {
		t.Fatalf("started %s and dropped %v, want the subsession under the spare's ID", got.RunID, h.runs.drops())
	}
}

// start asks for a spare with the launch its dispatch then makes: the same
// account, login and options, also for a subsession that inherits no login
// and starts on its account's first, an added one no spare stands in for.
func TestStartReservesASpareWithTheLaunchItsDispatchMakes(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	a := h.run(h.ada.ID, domain.LaunchACP, "parent a")
	h.runs.startLogin = "lgn-work000000"
	h.mustStart(a.ID, protocol.ChildStartParams{Harness: "codex", Model: "gpt-5-codex", IdempotencyKey: "review-1"})
	h.settle()
	h.runs.mu.Lock()
	defer h.runs.mu.Unlock()
	if len(h.runs.reserved) != 1 || len(h.runs.launched) != 1 {
		t.Fatalf("asked for a spare %d times and launched %d times, want once each", len(h.runs.reserved), len(h.runs.launched))
	}
	launched := h.runs.launched[0]
	launched.ReservedRunID, launched.Admitted, launched.Created = "", nil, nil
	launched.Unattended, launched.AskedAt = false, time.Time{}
	if got := h.runs.reserved[0]; got.account != h.runs.accounts[0] || got.opts.AccountLogin != h.runs.startLogin || !reflect.DeepEqual(got.opts, launched) {
		t.Fatalf("asked for a spare for a launch on %s with %+v, and launched on %s with %+v", got.account, got.opts, h.runs.accounts[0], launched)
	}
}

// A subsession that runs beside its parent needs no VM, so it takes no
// spare, and its launch names the session whose VM it runs in.
func TestASubsessionBesideItsParentTakesNoSpare(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	a := h.run(h.ada.ID, domain.LaunchACP, "parent a")
	h.runs.spare = "run-spare"
	h.runs.beside = 2
	if got := h.mustStart(a.ID, protocol.ChildStartParams{Harness: "codex", IdempotencyKey: "review-1"}); got.RunID == "run-spare" {
		t.Fatal("a subsession that runs beside its parent was reserved under the spare")
	}
	h.settle()
	h.runs.mu.Lock()
	defer h.runs.mu.Unlock()
	if len(h.runs.reserved) != 0 || len(h.runs.launched) != 1 || h.runs.launched[0].HelperHost != a.ID {
		t.Fatalf("asked for a spare %d times and launched %+v, want no spare and a launch beside %s", len(h.runs.reserved), h.runs.launched, a.ID)
	}
}

// What the launch decides is what holds: a subsession that could run beside
// its parent when it was accepted, and no longer can when it launches, takes
// a VM of its own.
func TestASubsessionsLaunchDecidesWhereItRuns(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	a := h.run(h.ada.ID, domain.LaunchACP, "parent a")
	h.runs.beside = 1
	h.mustStart(a.ID, protocol.ChildStartParams{Harness: "codex", IdempotencyKey: "review-1"})
	h.settle()
	h.runs.mu.Lock()
	defer h.runs.mu.Unlock()
	if len(h.runs.launched) != 1 || h.runs.launched[0].HelperHost != "" {
		t.Fatalf("launched %+v, want one launch in a VM of its own", h.runs.launched)
	}
}

// The login a subsession's launch ends on is the one its place is decided
// with and the one it is launched on. When the answer is a reason, such as
// another login than the parent's, the launch names no session to run
// beside.
func TestASubsessionsPlaceIsDecidedWithTheLoginItsLaunchEndsOn(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	a := h.run(h.ada.ID, domain.LaunchACP, "parent a")
	h.runs.startLogin = "lgn-work000000"
	h.runs.ownVM = "another login than the parent's"
	h.mustStart(a.ID, protocol.ChildStartParams{Harness: "codex", IdempotencyKey: "review-1"})
	h.settle()
	h.runs.mu.Lock()
	defer h.runs.mu.Unlock()
	if len(h.runs.launched) != 1 || len(h.runs.accounts) != 1 || len(h.runs.placed) == 0 {
		t.Fatalf("launched %d times and asked for the place %d times, want one launch and its place asked for", len(h.runs.launched), len(h.runs.placed))
	}
	asked, launched := h.runs.placed[len(h.runs.placed)-1], h.runs.launched[0]
	if want := (domain.Account{Member: h.runs.accounts[0], Login: h.runs.startLogin}); asked != want || launched.AccountLogin != want.Login || launched.HelperHost != "" {
		t.Fatalf("the place was decided for %+v and the launch made on login %q beside %q; want both on %+v and no session to run beside", asked, launched.AccountLogin, launched.HelperHost, want)
	}
}

// A subsession that waits for one of its lead's to finish is reserved under
// no spare: it would keep that spare from the member's other leads until
// then.
func TestASubsessionThatWillQueueIsReservedUnderNoSpare(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	one := 1
	if _, err := h.svc.SetLimits(h.ctx, protocol.WorkspaceChildLimitsParams{WorkspaceID: string(h.ws.ID), MaxLive: &one}); err != nil {
		t.Fatal(err)
	}
	a := h.run(h.ada.ID, domain.LaunchACP, "parent a")
	h.mustStart(a.ID, protocol.ChildStartParams{Harness: "codex", IdempotencyKey: "review-1"})
	h.settle()
	h.runs.spare = "run-spare"
	if got := h.mustStart(a.ID, protocol.ChildStartParams{Harness: "codex", IdempotencyKey: "review-2"}); got.RunID == "run-spare" {
		t.Fatal("a subsession that waits for its lead's limit was reserved under the spare")
	}
}

// A subsession that misses the spare it was reserved under waits for the
// spare's removal with the launch lock released, so every other launch on
// the server goes on, and then starts under the same ID.
func TestASubsessionThatMissesItsSpareWaitsWithoutTheLaunchLock(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	free := false
	h.runs.spare, h.runs.missed = "run-spare", true
	h.runs.awaitGone = func() {
		if free = h.svc.cfg.AuthorizationMu.TryLock(); free {
			h.svc.cfg.AuthorizationMu.Unlock()
		}
	}
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"})
	h.settle()
	child, err := h.db.GetChild(h.ctx, "run-spare")
	if err != nil || child.State != domain.ChildStarted || !free || h.runs.tried() != 2 {
		t.Fatalf("the subsession = %+v, %v after %d launches, the launch lock free while its spare went = %v; want it started by the second launch, and the lock free", child, err, h.runs.tried(), free)
	}
}

// A spare whose subsession ends before it started is removed: it would
// stay reserved, and keep its lead from another.
func TestASpareIsDroppedWhenItsSubsessionNeverStarts(t *testing.T) {
	for name, end := range map[string]func(h *harness, parent domain.RunID){
		"cancelled while it waits for room": func(h *harness, parent domain.RunID) {
			h.runs.full = errNoRoom
			h.mustStart(parent, protocol.ChildStartParams{Harness: "codex"})
			h.settle()
			if _, err := h.svc.HandleAgent(h.ctx, parent, protocol.MethodChildCancel, json.RawMessage(`{"run_id":"run-spare"}`)); err != nil {
				t.Fatal(err)
			}
		},
		"refused": func(h *harness, parent domain.RunID) {
			h.mustStart(parent, protocol.ChildStartParams{Harness: "codex"})
			h.runs.childRefusal = errors.New("the login was turned off for shares")
			h.settle()
		},
		"its parent ended": func(h *harness, parent domain.RunID) {
			h.mustStart(parent, protocol.ChildStartParams{Harness: "codex"})
			now := time.Now()
			if _, err := h.db.UpdateRunStatus(h.ctx, parent, domain.RunAbandoned, "closed", "", nil, &now); err != nil {
				t.Fatal(err)
			}
			h.settle()
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
			parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
			h.runs.spare = "run-spare"
			end(h, parent.ID)
			if child, err := h.db.GetChild(h.ctx, "run-spare"); err != nil || child.State != domain.ChildCancelled && child.State != domain.ChildRefused {
				t.Fatalf("the subsession = %+v, %v; want it ended before it started", child, err)
			}
			if got := h.runs.drops(); !slices.Equal(got, []domain.RunID{"run-spare"}) {
				t.Fatalf("dropped %v, want the spare the subsession was reserved under", got)
			}
		})
	}
}

func TestStartIsIdempotentAndQueuesBeyondTheLimit(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	two := 2
	if _, err := h.svc.SetLimits(h.ctx, protocol.WorkspaceChildLimitsParams{WorkspaceID: string(h.ws.ID), MaxLive: &two}); err != nil {
		t.Fatal(err)
	}
	a := h.run(h.ada.ID, domain.LaunchACP, "parent a")
	first := h.mustStart(a.ID, protocol.ChildStartParams{Harness: "codex", IdempotencyKey: "review-1"})
	again := h.mustStart(a.ID, protocol.ChildStartParams{Harness: "codex", IdempotencyKey: "review-1"})
	if first.RunID != again.RunID {
		t.Fatalf("retry started %s, first %s", again.RunID, first.RunID)
	}
	if _, err := h.start(a.ID, protocol.ChildStartParams{Harness: "claude", IdempotencyKey: "review-1"}); code(err) != protocol.CodeConflict {
		t.Fatalf("same key, other inputs = %v, want conflict", err)
	}
	for i := range 3 {
		h.mustStart(a.ID, protocol.ChildStartParams{Harness: "codex", Task: fmt.Sprintf("review part %d", i)})
	}
	h.settle()
	counts, _ := h.db.ChildCounts(h.ctx, a.ID)
	if counts.Busy != 2 || counts.Queued != 2 {
		t.Fatalf("counts = %+v, want 2 busy, 2 queued", counts)
	}
	kids, _ := h.db.ListChildren(h.ctx, a.ID)
	if _, err := h.db.UpdateRunStatus(h.ctx, kids[0].RunID, domain.RunNeedsAttention, "agent reported success", domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.settle()
	counts, _ = h.db.ChildCounts(h.ctx, a.ID)
	if counts.Busy != 2 || counts.Queued != 1 {
		t.Fatalf("after one subsession reported: %+v, want a queued subsession started", counts)
	}
	for _, opts := range h.runs.launched {
		if opts.FromCommit != strings.Repeat("a", 40) || opts.ReservedRunID == "" {
			t.Fatalf("launch options = %+v, want the parent's commit and a reserved id", opts)
		}
	}
}

func TestAChildCannotStartChildren(t *testing.T) {
	h := newHarness(t)
	root := h.run(h.ada.ID, domain.LaunchACP, "root")
	child := h.mustStart(root.ID, protocol.ChildStartParams{Harness: "codex"})
	h.settle()
	_, err := h.start(domain.RunID(child.RunID), protocol.ChildStartParams{Harness: "claude", Task: "grandchild"})
	if code(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "subsessions go one level deep") {
		t.Fatalf("a grandchild = %v, want the one-level refusal", err)
	}
}

func TestBackgroundParentsCannotDelegate(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchHeadless, "one turn")
	if _, err := h.start(parent.ID, protocol.ChildStartParams{Harness: "codex"}); code(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "Background") {
		t.Fatalf("start from Background = %v", err)
	}
}

func TestParentEndCascadesAndChildEndNotifiesOnce(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	kept := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "keep"})
	stopped := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "stop"})
	h.settle()
	if err := h.svc.ValidateReport(h.ctx, parent.ID, store.CoordOutcomeSuccess); code(err) != protocol.CodeInvalidState {
		t.Fatalf("success with unfinished subsessions = %v, want refused", err)
	}
	// Handing a subsession to another member detaches it from its parent.
	if err := h.db.TransferRun(h.ctx, domain.RunID(kept.RunID), h.bob.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildCancel, json.RawMessage(`{"run_id":"`+stopped.RunID+`"}`)); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.settle()
	if err := h.svc.ValidateReport(h.ctx, parent.ID, store.CoordOutcomeSuccess); err != nil {
		t.Fatalf("success after cancel and detach = %v", err)
	}
	ended := 0
	for _, m := range h.mail.sent {
		if m.from == domain.RunID(stopped.RunID) && strings.Contains(m.body, "with no new final report") {
			ended++
		}
	}
	if ended != 1 {
		t.Fatalf("parent got %d ended notices, want 1: %+v", ended, h.mail.sent)
	}
	now := time.Now()
	if _, err := h.db.UpdateRunStatus(h.ctx, parent.ID, domain.RunFailed, "killed", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	h.settle()
	k, _ := h.db.GetRun(h.ctx, domain.RunID(kept.RunID))
	if k.Status.Terminal() {
		t.Fatal("a detached subsession was stopped with its parent")
	}
	attached := h.mustStartAfterEnd(parent.ID)
	if attached {
		t.Fatal("an ended parent started a subsession")
	}
}

func (h *harness) mustStartAfterEnd(parent domain.RunID) bool {
	_, err := h.start(parent, protocol.ChildStartParams{Harness: "codex", Task: "late"})
	return err == nil
}

func TestTreeUsageCountsEachRunOnceOnThePayingAccount(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	metered := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "claude", Task: "metered"})
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "unmetered"})
	h.settle()
	for _, c := range []*store.RunCost{
		{RunID: parent.ID, WorkspaceID: h.ws.ID, MemberID: h.ada.ID, CostUSD: 1, InputTokens: 10, Metered: true},
		{RunID: domain.RunID(metered.RunID), WorkspaceID: h.ws.ID, MemberID: h.ada.ID, CostUSD: 0.5, InputTokens: 5, Metered: true},
	} {
		if err := h.db.PutRunCost(h.ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	out, err := h.svc.Children(h.ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	u := out.Usage
	if u.Runs != 3 || u.MeteredRuns != 2 || u.UnmeteredRuns != 1 || u.CostUSD != 1.5 || u.InputTokens != 15 ||
		len(u.ByAccount) != 1 || u.ByAccount[0].Runs != 2 {
		t.Fatalf("usage = %+v", u)
	}
	for _, c := range out.Children {
		if c.Purpose == "" || (c.RunID == metered.RunID && (c.CostUSD == nil || *c.CostUSD != 0.5)) {
			t.Fatalf("subsession %+v", c)
		}
	}
}

func TestSubsessionsRunOnTheParentsOrASharedAccount(t *testing.T) {
	h := newHarness(t)
	carol := h.member("Carol", domain.RoleCollaborator)
	if _, err := h.db.ShareAccount(h.ctx, h.bob.ID, h.ada.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.db.GrantWorkspace(h.ctx, h.ws.ID, h.bob.ID, ""); err != nil {
		t.Fatal(err)
	}
	h.agents.missing[h.ada.ID] = true
	parent := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, AccountMemberID: h.bob.ID, Task: "parent", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := h.db.CreateRun(h.ctx, parent); err != nil {
		t.Fatal(err)
	}

	raw, _ := json.Marshal(protocol.ChildOptionsParams{})
	out, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildOptions, raw)
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]string{}
	for _, c := range out.(protocol.ChildOptionsResult).Choices {
		listed[c.AccountMemberID+"/"+c.Harness] = c.Status
	}
	if len(listed) != 4 || listed[string(h.bob.ID)+"/claude"] != choiceReady || listed[string(h.ada.ID)+"/claude"] != choiceNotSignedIn {
		t.Fatalf("options = %v, want claude and codex on Ada's and Bob's accounts only, Ada's not signed in", listed)
	}

	same := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "claude", Task: "same agent"})
	shared := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", AccountMemberID: string(h.bob.ID), Task: "named"})
	if same.AccountMemberID != string(h.bob.ID) || shared.AccountMemberID != string(h.bob.ID) {
		t.Fatalf("accounts = %s, %s, want Bob's parent account and the named shared account", same.AccountMemberID, shared.AccountMemberID)
	}
	if _, err := h.start(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "other agent"}); code(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "Ada is not signed in to codex") {
		t.Fatalf("another agent with no account = %v, want the owner's own account refused as not signed in", err)
	}
	if _, err := h.start(parent.ID, protocol.ChildStartParams{Harness: "codex", AccountMemberID: string(carol.ID), Task: "unshared"}); code(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "has not shared their account") {
		t.Fatalf("an account not shared with the owner = %v, want denied", err)
	}
	h.settle()
	if len(h.runs.accounts) != 2 || h.runs.accounts[0] != h.bob.ID || h.runs.accounts[1] != h.bob.ID {
		t.Fatalf("launched on %v, want Bob's account twice", h.runs.accounts)
	}

	handed := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, HomeMemberID: h.bob.ID, AccountMemberID: h.bob.ID, Task: "handed", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := h.db.CreateRun(h.ctx, handed); err != nil {
		t.Fatal(err)
	}
	if _, err := h.start(handed.ID, protocol.ChildStartParams{Harness: "claude", Task: "after a handoff"}); code(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "handed to you") {
		t.Fatalf("subsession from a handed session = %v, want it refused", err)
	}
}

// A subsession its parent's agent starts on an account shared with the
// owner is the owner's own session in the parent's carried tree: it is
// marked and writes under the tree's owner.
func TestASubsessionOnASharedAccountIsOfItsCarriedTree(t *testing.T) {
	h := newHarness(t)
	h.db.SetCarryLaunch(h.db.LaunchRule(time.Now))
	if _, err := h.db.ShareAccount(h.ctx, h.bob.ID, h.ada.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.db.GrantWorkspace(h.ctx, h.ws.ID, h.bob.ID, ""); err != nil {
		t.Fatal(err)
	}
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	if _, err := h.db.AdoptCarriedTrees(h.ctx, h.ada.ID, []domain.RunID{parent.ID}, "dev-test", time.Now()); err != nil {
		t.Fatal(err)
	}
	shared := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "claude", AccountMemberID: string(h.bob.ID), Task: "on Bob's account"})
	h.settle()
	child, err := h.db.GetRun(h.ctx, domain.RunID(shared.RunID))
	if err != nil {
		t.Fatal(err)
	}
	if child.AccountMember() != h.bob.ID || child.MemberID != h.ada.ID || child.HomeMember() != h.ada.ID {
		t.Fatalf("the subsession is %s's on %s's account in %s's home; want Ada's on Bob's account in Ada's home", child.MemberID, child.AccountMember(), child.HomeMember())
	}
	if marked, err := h.db.Marked(h.ctx, child.ID); err != nil || !marked {
		t.Errorf("the subsession on a shared account is marked %v, %v; want it marked by its carried tree", marked, err)
	}
	if writer, err := h.db.WroteCarried(h.ctx, child.ID); err != nil || writer != h.ada.ID {
		t.Errorf("the subsession on a shared account writes as carried for %q, %v; want Ada", writer, err)
	}
}

func TestOwnersTurnSubsessionAgentsOff(t *testing.T) {
	h := newHarness(t)
	carol := h.member("Carol", domain.RoleCollaborator)
	if _, err := h.db.ShareAccount(h.ctx, h.bob.ID, h.ada.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.db.GrantWorkspace(h.ctx, h.ws.ID, h.bob.ID, ""); err != nil {
		t.Fatal(err)
	}
	turn := func(harness string, account domain.MemberID, on bool) (protocol.ChildSettings, error) {
		return h.svc.SetSettings(h.ctx, h.ada.ID, protocol.ChildSettingsParams{Choice: &protocol.ChildChoiceSetting{Harness: harness, AccountMemberID: string(account), On: on}})
	}
	if _, err := turn("claude", h.ada.ID, false); err != nil {
		t.Fatal(err)
	}
	settings, err := turn("codex", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.Off) != 2 || len(settings.Choices) != 4 || !settings.Enabled {
		t.Fatalf("settings = %+v, want claude on Ada's account and codex everywhere off, with claude and codex on Ada's and Bob's accounts listed", settings)
	}
	if _, unshared := turn("claude", carol.ID, false); !errors.Is(unshared, permissions.ErrDenied) {
		t.Fatalf("turning off an account not shared with Ada = %v, want denied", unshared)
	}
	if _, bad := turn("bad name!", "", false); code(bad) != protocol.CodeInvalidParams {
		t.Fatalf("turning off an invalid agent name = %v, want invalid params", bad)
	}

	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.runs.newCLI = map[domain.RunID]bool{parent.ID: true}
	raw, _ := json.Marshal(protocol.ChildOptionsParams{})
	out, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildOptions, raw)
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, c := range out.(protocol.ChildOptionsResult).Choices {
		states[c.AccountMemberID+"/"+c.Harness] = c.Status
	}
	if states[string(h.ada.ID)+"/claude"] != choiceOff || states[string(h.bob.ID)+"/codex"] != choiceOff || states[string(h.bob.ID)+"/claude"] != choiceReady {
		t.Fatalf("options = %v, want Ada's claude and every codex off, Bob's claude ready", states)
	}
	if _, own := h.start(parent.ID, protocol.ChildStartParams{Harness: "claude", AccountMemberID: string(h.ada.ID), Task: "own"}); code(own) != protocol.CodeDenied ||
		!strings.Contains(own.Error(), "off for subsessions") || !strings.Contains(own.Error(), "cloudfield subsessions on --agent claude --account "+string(h.ada.ID)) {
		t.Fatalf("claude on Ada's own account = %v, want denied as off, naming the command that turns that account back on", own)
	}
	if _, codex := h.start(parent.ID, protocol.ChildStartParams{Harness: "codex", AccountMemberID: string(h.bob.ID), Task: "codex"}); code(codex) != protocol.CodeDenied ||
		!strings.HasSuffix(strings.SplitN(codex.Error(), "(", 2)[1], "cloudfield subsessions on --agent codex); cloudfield-internal subsession options lists the agents and accounts that are on") {
		t.Fatalf("codex on Bob's account = %v, want denied: codex is off on every account, turned back on without --account", codex)
	}
	onBob := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "claude", Task: "bob"})
	if onBob.AccountMemberID != string(h.bob.ID) {
		t.Fatal("automatic launch did not try the enabled share")
	}

	if _, err = turn("claude", h.bob.ID, false); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if queued, getErr := h.db.GetChild(h.ctx, domain.RunID(onBob.RunID)); getErr != nil || queued.State != domain.ChildRefused || !strings.Contains(queued.Error, "turned off for subsessions after this one was queued") {
		t.Fatalf("queued subsession after its account was turned off = %+v, %v; want refused", queued, getErr)
	}
	if settings, err = turn("codex", "", true); err != nil || len(settings.Off) != 2 {
		t.Fatalf("turning codex back on = %+v, %v; want only the two claude entries left", settings, err)
	}

	h.agents.broken[h.bob.ID] = true
	if settings, err = h.svc.Settings(h.ctx, h.ada.ID); err != nil || !settings.Enabled || len(settings.Choices) != 2 ||
		!strings.Contains(settings.ChoicesError, "list the agents on account "+string(h.bob.ID)+": decode harness definition: boom") {
		t.Fatalf("settings while Bob's agents cannot be listed = %+v, %v; want Ada's choices and the error, not a failed read", settings, err)
	}
}

func TestAdminOffStopsChildrenAndHandoffDetaches(t *testing.T) {
	h := newHarness(t)
	h.enable(h.bob.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.bob.ID, domain.LaunchACP, "parent")
	owner := *h.ada
	owner.Access.Owned = map[domain.WorkspaceID]bool{h.ws.ID: true}
	if _, err := h.svc.Allow(h.ctx, &owner, parent.ID, domain.ChildrenOff); err != nil {
		t.Fatal(err)
	}
	if _, err := h.start(parent.ID, protocol.ChildStartParams{Harness: "codex"}); code(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "off for this session;") {
		t.Fatalf("start after an admin turned subsessions off = %v, want denied naming the session's setting", err)
	}
	if _, err := h.svc.Allow(h.ctx, h.bob, parent.ID, ""); err != nil {
		t.Fatal(err)
	}
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"})
	h.settle()
	if err := h.db.TransferRun(h.ctx, domain.RunID(child.RunID), h.ada.ID); err != nil {
		t.Fatal(err)
	}
	if related, _ := h.svc.Related(h.ctx, parent.ID, domain.RunID(child.RunID)); related {
		t.Fatal("a subsession handed to another member still messages its old parent outside the usual rules")
	}
	_, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildCancel, json.RawMessage(`{"run_id":"`+child.RunID+`"}`))
	if code(err) != protocol.CodeDenied {
		t.Fatalf("the old parent cancelling a handed-off subsession = %v, want denied", err)
	}
	if err := h.svc.ValidateReport(h.ctx, parent.ID, store.CoordOutcomeSuccess); err != nil {
		t.Fatalf("a handed-off subsession still holds its old parent's success: %v", err)
	}
}

func TestSettleForgetsEndedTrees(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"})
	h.settle()
	now := time.Now()
	if _, err := h.db.UpdateRunStatus(h.ctx, parent.ID, domain.RunFailed, "killed", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.settle()
	left, err := h.db.ChildrenToSettle(h.ctx)
	if err != nil || len(left) != 0 {
		t.Fatalf("subsessions left to settle = %d, %v; want none once the tree ended", len(left), err)
	}
}

func TestNoticesSurviveAFailedDelivery(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	zero := 1
	if _, err := h.svc.SetLimits(h.ctx, protocol.WorkspaceChildLimitsParams{WorkspaceID: string(h.ws.ID), MaxLive: &zero}); err != nil {
		t.Fatal(err)
	}
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	first := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "first"})
	h.settle()
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "second"})
	h.mail.fail = true
	now := time.Now()
	if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(first.RunID), domain.RunFailed, "agent exited 1", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.mail.fail = false
	h.settle()
	notices := 0
	for _, m := range h.mail.sent {
		if strings.Contains(m.body, first.RunID) && strings.Contains(m.body, "with no new final report") {
			notices++
		}
	}
	if notices != 1 {
		t.Fatalf("parent got %d ended notices after a failed delivery, want 1", notices)
	}
}

func TestRefusalNoticeComesFromTheParent(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"})
	off := false
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: &off})
	h.settle()
	if len(h.mail.sent) != 1 || h.mail.sent[0].from != parent.ID || !strings.Contains(h.mail.sent[0].body, "did not start") {
		t.Fatalf("refusal notices = %+v, want one from the parent, which exists", h.mail.sent)
	}
}

// A subsession that already reported stays with a completed parent its
// owner has not accepted yet, to close with it, and its outcome stays for
// the parent only. Under a parent that ended for good it is stopped, since
// nobody can close that parent.
func TestFinishedChildrenStayWithAParentThatCanStillClose(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status domain.RunStatus
		reason string
		kept   bool
	}{
		{"completed, not accepted", domain.RunCompleted, "agent reported success", true},
		{"failed", domain.RunFailed, "agent failed", false},
		{"killed", domain.RunAbandoned, "killed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
			parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
			done := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "done"})
			busy := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "busy"})
			h.settle()
			if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(done.RunID), domain.RunNeedsAttention, "agent reported success", domain.ActivityFinished, nil, nil); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			if _, err := h.db.UpdateRunStatus(h.ctx, parent.ID, tc.status, tc.reason, "", nil, &now); err != nil {
				t.Fatal(err)
			}
			h.settle()
			kept, _ := h.db.GetRun(h.ctx, domain.RunID(done.RunID))
			stopped, _ := h.db.GetRun(h.ctx, domain.RunID(busy.RunID))
			if kept.Status.Terminal() == tc.kept || kept.Detached || !kept.OutcomeHeld() || !stopped.Status.Terminal() {
				t.Fatalf("finished subsession %s detached=%v, busy subsession %s; want the finished one kept=%v under its parent and the busy one stopped",
					kept.Status, kept.Detached, stopped.Status, tc.kept)
			}
		})
	}
}

// A lead's success is refused while a subsession owes it a result, and names
// that one: an answer is none, and one that reported success owes nothing,
// open or not. A restarted server over the same store answers the same. The
// close check counts the one that would close with the lead, and lists the
// finished one whose work is not checked yet as staying open.
func TestALeadsSuccessIsRefusedUntilItsSubsessionsReport(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	lead := h.run(h.ada.ID, domain.LaunchACP, "lead")
	reported := domain.RunID(h.mustStart(lead.ID, protocol.ChildStartParams{Harness: "codex", Task: "review"}).RunID)
	answered := domain.RunID(h.mustStart(lead.ID, protocol.ChildStartParams{Harness: "codex", Task: "research"}).RunID)
	h.settle()
	if err := h.db.AppendCoordReport(h.ctx, &store.CoordReport{WorkspaceID: h.ws.ID, RunID: reported, Outcome: store.CoordOutcomeSuccess,
		Summary: "done", IdempotencyKey: "success"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.UpdateRunStatus(h.ctx, reported, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.UpdateRunStatus(h.ctx, answered, domain.RunNeedsAttention, "answered", domain.ActivityAnswered, nil, nil); err != nil {
		t.Fatal(err)
	}
	restarted := func() *Service {
		svc, err := New(h.svc.cfg)
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	open := func(svc *Service, want int) {
		t.Helper()
		err := svc.ValidateReport(h.ctx, lead.ID, store.CoordOutcomeSuccess)
		if want == 0 && err != nil {
			t.Fatalf("success with no open subsession = %v; want it accepted", err)
		}
		if want > 0 && (code(err) != protocol.CodeInvalidState || strings.Contains(err.Error(), string(reported)) ||
			!strings.Contains(err.Error(), string(answered)) || !strings.Contains(err.Error(), "subsession cancel --run-id")) {
			t.Fatalf("success with an unreported subsession open = %v; want it refused, naming that one alone and how to end it", err)
		}
		for _, outcome := range []store.CoordOutcome{store.CoordOutcomeFailure, store.CoordOutcomeBlocked} {
			if err = svc.ValidateReport(h.ctx, lead.ID, outcome); err != nil {
				t.Fatalf("%s report = %v; want it accepted", outcome, err)
			}
		}
		deps, err := h.db.CloseDependents(h.ctx, lead.ID, time.Now(), false)
		if err != nil || len(deps.Live) != want {
			t.Fatalf("open subsessions the close check counts = %v, %v; want %d", deps.Live, err, want)
		}
		if !slices.Equal(deps.Kept, []domain.RunID{reported}) {
			t.Fatalf("subsessions that outlive the close = %v; want %s", deps.Kept, reported)
		}
	}
	open(h.svc, 1)
	open(restarted(), 1)
	for _, id := range []domain.RunID{answered} {
		if _, err := h.svc.HandleAgent(h.ctx, lead.ID, protocol.MethodChildCancel, json.RawMessage(`{"run_id":"`+string(id)+`"}`)); err != nil {
			t.Fatalf("cancel %s: %v", id, err)
		}
		if r, err := h.db.GetRun(h.ctx, id); err != nil || !r.Status.Terminal() || r.FinishedAt == nil {
			t.Fatalf("cancelled subsession %s = %+v, %v; want it ended with an end time", id, r, err)
		}
	}
	open(h.svc, 0)
	open(restarted(), 0)
}

func TestClosedParentClosesItsChildren(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	done := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "finished"})
	live := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "live"})
	h.settle()
	now := time.Now()
	if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(done.RunID), domain.RunCompleted, "agent reported success", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.UpdateRunStatus(h.ctx, parent.ID, domain.RunMerged, "closed", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.settle()
	for _, id := range []string{done.RunID, live.RunID} {
		r, _ := h.db.GetRun(h.ctx, domain.RunID(id))
		if r.Status != domain.RunMerged {
			t.Fatalf("subsession %s = %s, want merged with its parent", id, r.Status)
		}
	}
}

// A subsession handed to another member after its closed parent's children
// were listed, and before its close, is left as it is.
func TestClosedParentLeavesASubsessionHandedOffBeforeItsClose(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		t.Run(fmt.Sprintf("parent accepted %v", accepted), func(t *testing.T) {
			h := newHarness(t)
			h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
			parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
			child := domain.RunID(h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"}).RunID)
			h.settle()
			now := time.Now()
			if accepted {
				if _, err := h.db.UpdateRunStatus(h.ctx, child, domain.RunCompleted, "agent reported success", "", nil, &now); err != nil {
					t.Fatal(err)
				}
				if _, err := h.db.UpdateRunStatus(h.ctx, parent.ID, domain.RunCompleted, "agent reported success", "", nil, &now); err != nil {
					t.Fatal(err)
				}
				if _, _, err := h.db.SetRunReview(h.ctx, parent.ID, domain.ReviewAccepted, ""); err != nil {
					t.Fatal(err)
				}
			} else if _, err := h.db.UpdateRunStatus(h.ctx, parent.ID, domain.RunMerged, "closed", "", nil, &now); err != nil {
				t.Fatal(err)
			}
			h.runs.beforeClose = func(run domain.RunID) {
				if err := h.db.TransferRun(h.ctx, run, h.bob.ID); err != nil {
					t.Error(err)
				}
			}
			h.settle()
			r, err := h.db.GetRun(h.ctx, child)
			if err != nil {
				t.Fatal(err)
			}
			if r.Status == domain.RunMerged || r.Review == domain.ReviewAccepted {
				t.Fatalf("handed-off subsession = %s, review %q; want it left as it was", r.Status, r.Review)
			}
		})
	}
}

// settleHookStore runs reported as settle reads whether a child reported,
// after it listed the children to settle and before it acts on one.
type settleHookStore struct {
	Store
	reported func(domain.RunID)
}

func (s settleHookStore) ChildReported(ctx context.Context, run domain.RunID) (bool, error) {
	s.reported(run)
	return s.Store.ChildReported(ctx, run)
}

// A queued subsession whose ended parent is handed to another member after
// settle listed it, and before settle cancels it, stays queued.
func TestEndedParentLeavesAQueuedSubsessionDetachedBeforeItsCancel(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	h.enable(h.bob.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := domain.RunID(h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"}).RunID)
	now := time.Now()
	if _, err := h.db.UpdateRunStatus(h.ctx, parent.ID, domain.RunFailed, "agent failed", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	h.svc.cfg.Store = settleHookStore{Store: h.db, reported: func(domain.RunID) {
		if err := h.db.TransferRun(h.ctx, parent.ID, h.bob.ID); err != nil {
			t.Error(err)
		}
	}}
	if err := h.svc.settle(h.ctx); err != nil {
		t.Fatal(err)
	}
	c, err := h.db.GetChild(h.ctx, child)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != domain.ChildQueued || !c.Detached {
		t.Fatalf("subsession detached=%v in state %s; want it detached and still queued", c.Detached, c.State)
	}
}

// cancelHookStore runs before as a queued subsession's cancel is written.
type cancelHookStore struct {
	Store
	before func()
}

func (s cancelHookStore) SetChildState(ctx context.Context, run domain.RunID, to domain.ChildState, errText string, from ...domain.ChildState) error {
	s.before()
	return s.Store.SetChildState(ctx, run, to, errText, from...)
}

func (s cancelHookStore) SetAttachedChildState(ctx context.Context, run domain.RunID, to domain.ChildState, errText string, from ...domain.ChildState) error {
	s.before()
	return s.Store.SetAttachedChildState(ctx, run, to, errText, from...)
}

// A queued subsession handed to another member after its parent's cancel
// read the relation, and before the cancel is written, stays queued, and
// the parent is refused.
func TestCancelOfAQueuedSubsessionHandedOffBeforeItsWriteIsRefused(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	h.enable(h.bob.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := domain.RunID(h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"}).RunID)
	h.svc.cfg.Store = cancelHookStore{Store: h.db, before: func() {
		if err := h.db.TransferRun(h.ctx, parent.ID, h.bob.ID); err != nil {
			t.Error(err)
		}
	}}
	_, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildCancel, json.RawMessage(`{"run_id":"`+child+`"}`))
	if code(err) != protocol.CodeDenied {
		t.Fatalf("cancel of a subsession handed off before its write = %v, want denied", err)
	}
	c, err := h.db.GetChild(h.ctx, child)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != domain.ChildQueued || !c.Detached {
		t.Fatalf("subsession detached=%v in state %s; want it detached and still queued", c.Detached, c.State)
	}
}

// The check a parent's stop leaves for the scheduler to ask again reads
// the relation after the parent's call has ended.
func TestStillAttachedOutlivesTheCall(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := domain.RunID(h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"}).RunID)
	ended, cancel := context.WithCancel(h.ctx)
	cancel()
	if err := h.svc.stillAttached(ended, child)(); err != nil {
		t.Fatalf("check of an attached subsession after its call ended = %v, want nil", err)
	}
}

// A subsession the server closed a day after its success report keeps the
// state its parent knows, finished. Its entry says when its session ended,
// so the parent need not message it to learn that it reads no mail.
func TestAClosedSubsessionListsAsFinishedAndEnded(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	done := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "finished"})
	h.settle()
	if err := h.db.AppendCoordReport(h.ctx, &store.CoordReport{WorkspaceID: h.ws.ID, RunID: domain.RunID(done.RunID), Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "done"}); err != nil {
		t.Fatal(err)
	}
	listed := func() map[string]any {
		t.Helper()
		raw, _ := json.Marshal(protocol.ChildListParams{RunID: done.RunID})
		result, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildList, raw)
		if err != nil {
			t.Fatal(err)
		}
		wire, _ := json.Marshal(result.(protocol.ChildListResult).Children[0])
		var entry map[string]any
		if err := json.Unmarshal(wire, &entry); err != nil {
			t.Fatal(err)
		}
		return entry
	}
	if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(done.RunID), domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	if entry := listed(); entry["state"] != protocol.ChildFinished || entry["ended_at"] != nil {
		t.Fatalf("an open subsession that reported success lists as %v, want finished and not ended", entry)
	}
	closed := time.Now().UTC().Truncate(time.Second)
	if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(done.RunID), domain.RunCompleted, "closed; retained container", "", nil, &closed); err != nil {
		t.Fatal(err)
	}
	if entry := listed(); entry["state"] != protocol.ChildFinished || entry["ended_at"] != closed.Format(time.RFC3339) {
		t.Fatalf("a subsession closed after its success report lists as %v, want finished and ended at %s", entry, closed.Format(time.RFC3339))
	}
}

func TestKilledParentKeepsItsFinishedChildrenForReview(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	done := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "finished"})
	h.settle()
	now := time.Now()
	if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(done.RunID), domain.RunCompleted, "agent reported success", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.UpdateRunStatus(h.ctx, parent.ID, domain.RunAbandoned, "killed", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.settle()
	if r, _ := h.db.GetRun(h.ctx, domain.RunID(done.RunID)); r.Status != domain.RunCompleted {
		t.Fatalf("subsession of a killed parent = %s, want it left completed for review", r.Status)
	}
	if left, err := h.db.ChildrenToSettle(h.ctx); err != nil || len(left) != 0 {
		t.Fatalf("subsessions left to settle = %d, %v", len(left), err)
	}
}

func TestClosedParentSettlesAChildStoppedWhileProvisioning(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "slow"})
	h.settle()
	now := time.Now()
	if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(child.RunID), domain.RunAbandoned, "stopped by parent session "+string(parent.ID), "", nil, &now); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.UpdateRunStatus(h.ctx, parent.ID, domain.RunCompleted, "agent reported success", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.db.SetRunReview(h.ctx, parent.ID, domain.ReviewAccepted, ""); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.settle()
	if left, err := h.db.ChildrenToSettle(h.ctx); err != nil || len(left) != 0 {
		t.Fatalf("subsessions left to settle = %d, %v; want none", len(left), err)
	}
}

func TestChildChecksOutItsParentsExtraRepositories(t *testing.T) {
	h := newHarness(t)
	parent := h.run(h.ada.ID, domain.LaunchACP, "fix login")
	var extra []domain.WorkspaceID
	for _, name := range []string{"lib", "docs"} {
		w := &domain.Workspace{Name: name, BaseBranch: "main"}
		if err := h.db.CreateWorkspace(h.ctx, w); err != nil {
			t.Fatal(err)
		}
		extra = append(extra, w.ID)
	}
	repos := []domain.RunRepo{
		{WorkspaceID: extra[0], Name: "lib", Path: "/repos/lib", BaseBranch: "main", BaseCommit: "abc"},
		{WorkspaceID: extra[1], Name: "docs", Path: "/repos/docs", BaseBranch: "main", BaseCommit: "abc"},
	}
	if err := h.db.SetRunRepos(h.ctx, parent.ID, repos); err != nil {
		t.Fatal(err)
	}
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"})
	h.settle()
	h.runs.mu.Lock()
	defer h.runs.mu.Unlock()
	if len(h.runs.launched) != 1 || !slices.Equal(h.runs.launched[0].ExtraWorkspaces, extra) {
		t.Fatalf("subsession launch = %+v, want the parent's extra repositories %v", h.runs.launched, extra)
	}
}

func TestParentIsToldOncePerIdleSpell(t *testing.T) {
	h := newHarness(t)
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	waiter := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "watch ci", Task: "w"})
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "x"})
	paused := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "y"})
	h.settle()
	h.mail.db = h.db
	park := func(id string, reason string, activity domain.RunActivity) {
		t.Helper()
		if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(id), domain.RunNeedsAttention, reason, activity, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	idle := func() (n int) {
		for _, m := range h.mail.sent {
			if m.from == domain.RunID(waiter.RunID) && strings.Contains(m.body, "has been") {
				n++
			}
		}
		return n
	}
	park(waiter.RunID, "checks pending", domain.ActivityWaitingCI)
	park(paused.RunID, "checks pending", domain.ActivityWaitingCI)
	h.runs.paused[domain.RunID(paused.RunID)] = true
	h.now = h.now.Add(59 * time.Minute)
	h.settle()
	if len(h.mail.sent) != 0 {
		t.Fatalf("notices before an hour = %+v, want none", h.mail.sent)
	}
	h.now = h.now.Add(2 * time.Minute)
	h.settle()
	h.settle()
	if idle() != 1 || len(h.mail.sent) != 1 {
		t.Fatalf("notices = %+v, want one for the waiting child only (not the working or paused one)", h.mail.sent)
	}
	body := h.mail.sent[0].body
	for _, want := range []string{waiter.RunID, "watch ci", "waiting-ci", "checks pending", "aether-internal send --to " + waiter.RunID, "aether-internal subsession cancel --run-id " + waiter.RunID} {
		if !strings.Contains(body, want) {
			t.Fatalf("notice %q lacks %q", body, want)
		}
	}
	if h.mail.sent[0].to != parent.ID {
		t.Fatalf("notice went to %s, want the parent", h.mail.sent[0].to)
	}

	// A reason change and more time inside the spell are the same spell.
	park(waiter.RunID, "still pending", domain.ActivityWaitingCI)
	h.now = h.now.Add(5 * time.Minute)
	h.settle()
	if idle() != 1 || len(h.mail.errs) != 0 {
		t.Fatalf("later passes in the spell sent %+v, errors %v; want the one notice", h.mail.sent, h.mail.errs)
	}

	// Work resets the spell; a second hour of quiet is told again.
	park(waiter.RunID, "", domain.ActivityWorking)
	h.settle()
	park(waiter.RunID, "turn ended without a report", domain.ActivityWaiting)
	h.now = time.Now().Add(30 * time.Minute)
	h.settle()
	if idle() != 1 {
		t.Fatalf("a fresh spell was told before an hour: %+v", h.mail.sent)
	}
	h.now = time.Now().Add(61 * time.Minute)
	h.settle()
	if idle() != 2 || len(h.mail.errs) != 0 {
		t.Fatalf("notices after a second spell = %+v, errors %v; want 2", h.mail.sent, h.mail.errs)
	}
}

// What a parent is told names the command its own container has, and
// keeps the text it quotes as written.
func TestParentIsToldTheCommandItsContainerHas(t *testing.T) {
	h := newHarness(t)
	one := 1
	if _, err := h.svc.SetLimits(h.ctx, protocol.WorkspaceChildLimitsParams{WorkspaceID: string(h.ws.ID), MaxLive: &one}); err != nil {
		t.Fatal(err)
	}
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.runs.newCLI = map[domain.RunID]bool{parent.ID: true}
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "x"})
	queued := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "y"})
	if !strings.Contains(queued.Next, "(cloudfield-internal subsession options shows the limits)") {
		t.Fatalf("queued receipt: %q", queued.Next)
	}
	if err := h.svc.ValidateReport(h.ctx, parent.ID, store.CoordOutcomeSuccess); err == nil || !strings.Contains(err.Error(), "cloudfield-internal subsession cancel --run-id") {
		t.Fatalf("success with unfinished subsessions = %v", err)
	}
	h.settle()
	question := "may I run aether-internal status?"
	h.svc.NeedsInput(h.ctx, domain.RunID(child.RunID), question)
	if len(h.mail.sent) != 1 {
		t.Fatalf("notices = %+v, want the question", h.mail.sent)
	}
	body := h.mail.sent[0].body
	if !strings.Contains(body, "asks its owner: "+question) || !strings.HasSuffix(body, "reply with cloudfield-internal send --to "+child.RunID+".") {
		t.Fatalf("notice to a parent with the new name: %q", body)
	}
}

func TestParentIsToldWhenASubsessionStops(t *testing.T) {
	h := newHarness(t)
	if err := h.db.SetWorkspaceChildLimits(h.ctx, h.ws.ID, domain.ChildLimits{MaxLive: 16}); err != nil {
		t.Fatal(err)
	}
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.runs.newCLI = map[domain.RunID]bool{parent.ID: true}
	crashed := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "review", Task: "c"})
	refused := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "fix", Task: "r"})
	reported := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "f"})
	asked := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "q"})
	paused := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "p"})
	interrupted := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "port", Task: "i"})
	limited := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "claude", Mode: "standard", Purpose: "docs", Task: "l"})
	broken := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "ci", Task: "b"})
	prompted := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "a permission prompt"})
	behind := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "port2", Task: "m"})
	unqueued := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "ship", Task: "u"})
	delivered := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "d"})
	h.settle()
	if err := h.db.AppendCoordReport(h.ctx, &store.CoordReport{WorkspaceID: h.ws.ID, RunID: domain.RunID(delivered.RunID), Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "done"}); err != nil {
		t.Fatal(err)
	}
	h.mail.db = h.db
	park := func(id, reason string, activity domain.RunActivity) {
		t.Helper()
		if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(id), domain.RunNeedsAttention, reason, activity, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	notices := func(id string) (bodies []string) {
		for _, m := range h.mail.sent {
			if m.from == domain.RunID(id) && strings.Contains(m.body, "stopped") {
				bodies = append(bodies, m.body)
			}
		}
		return bodies
	}
	exited := "enhanced session ended: the agent's ACP server exited with code 137"
	signedOut := `enhanced turn failed: acphost: session/prompt: {"code":-32000,"message":"Authentication required"}` + domain.MergeOrQueueIt
	park(crashed.RunID, exited, domain.ActivityDisconnected)
	park(refused.RunID, signedOut, domain.ActivityFailed)
	park(reported.RunID, domain.ReportedFailureReason, domain.ActivityFailed)
	park(asked.RunID, domain.NeedsInputReasonPrefix+"which branch?", domain.ActivityNeedsYou)
	park(paused.RunID, exited, domain.ActivityDisconnected)
	h.runs.paused[domain.RunID(paused.RunID)] = true
	park(interrupted.RunID, domain.InterruptedReason, domain.ActivityNeedsYou)
	vendorLimit := "You've hit your usage limit · resets 3pm"
	park(limited.RunID, vendorLimit, domain.ActivityNeedsYou)
	waitBroken := domain.WaitBrokenReasonPrefix + "pr:acme/app#7:checks resolved, wake undelivered"
	park(broken.RunID, waitBroken, domain.ActivityNeedsYou)
	park(prompted.RunID, "", domain.ActivityNeedsYou)
	park(behind.RunID, domain.BehindTurnReasonPrefix+"a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress"+domain.InterruptOrWait, domain.ActivityNeedsYou)
	park(unqueued.RunID, domain.WaitBrokenReasonPrefix+"a pull request this session waits on can merge and is not queued"+domain.MergeOrQueueIt, domain.ActivityNeedsYou)
	park(delivered.RunID, exited, domain.ActivityDisconnected)

	h.settle()
	if len(h.mail.sent) != 0 {
		t.Fatalf("notices before a minute = %+v, want none", h.mail.sent)
	}
	h.now = h.now.Add(2 * time.Minute)
	h.settle()
	h.settle()
	for _, c := range []protocol.ChildReceipt{crashed, refused, interrupted, limited, broken} {
		if len(notices(c.RunID)) != 1 {
			t.Fatalf("notices = %+v, want one for %s (%s)", h.mail.sent, c.RunID, c.Purpose)
		}
	}
	// A pull request nobody queued is not a stop: the merge wakes it.
	var merge []string
	for _, m := range h.mail.sent {
		if m.from == domain.RunID(unqueued.RunID) {
			merge = append(merge, m.body)
		}
	}
	// A failed turn whose error ends with the same words did stop.
	if told := notices(refused.RunID); len(told) != 1 || !strings.Contains(told[0], "does not continue on its own") {
		t.Fatalf("notices for a failed turn = %q, want the one for a stopped subsession", told)
	}
	if len(merge) != 1 || strings.Contains(merge[0], "does not continue on its own") || !strings.Contains(merge[0], "merge or queue it") ||
		!strings.Contains(merge[0], "ship") || !strings.Contains(merge[0], "cloudfield-internal send --to "+unqueued.RunID) ||
		!strings.Contains(merge[0], "cloudfield-internal subsession cancel --run-id "+unqueued.RunID) {
		t.Fatalf("notices for a pull request nobody queued = %q, want one that says to merge or queue it", merge)
	}
	// A message would wait behind the same turn: the parent is not told to send one.
	var quiet []string
	for _, m := range h.mail.sent {
		if m.from == domain.RunID(behind.RunID) {
			quiet = append(quiet, m.body)
		}
	}
	if len(quiet) != 1 || strings.Contains(quiet[0], "send --to") || !strings.Contains(quiet[0], "behind a turn that shows no progress") ||
		!strings.Contains(quiet[0], "port2") || !strings.Contains(quiet[0], "cloudfield-internal subsession cancel --run-id "+behind.RunID) {
		t.Fatalf("notices for a message behind a quiet turn = %q, want one that tells the parent no message helps", quiet)
	}
	if len(h.mail.sent) != 7 {
		t.Fatalf("notices = %+v, want none for a reported failure, a question, a paused, a prompted or a delivered subsession", h.mail.sent)
	}
	for id, want := range map[string][]string{
		crashed.RunID:     {"review", "disconnected", exited, "Retry Enhanced", "cloudfield-internal subsession cancel --run-id " + crashed.RunID},
		refused.RunID:     {"fix", "failed", "Authentication required", "cloudfield-internal send --to " + refused.RunID, "cloudfield-internal subsession cancel --run-id " + refused.RunID},
		interrupted.RunID: {"port", "needs-you", domain.InterruptedReason, "cloudfield-internal send --to " + interrupted.RunID},
		limited.RunID:     {"docs", vendorLimit},
		broken.RunID:      {"ci", waitBroken, "cloudfield-internal send --to " + broken.RunID},
	} {
		body := notices(id)[0]
		for _, w := range append(want, id) {
			if !strings.Contains(body, w) {
				t.Fatalf("notice %q lacks %q", body, w)
			}
		}
	}
	for _, m := range h.mail.sent {
		if m.to != parent.ID || strings.Contains(m.body, coordhooks.OldCLI) {
			t.Fatalf("notice to %s names the old command or goes to another session than the parent: %q", m.to, m.body)
		}
	}

	raw, _ := json.Marshal(protocol.ChildListParams{RunID: crashed.RunID})
	listed, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildList, raw)
	if err != nil {
		t.Fatal(err)
	}
	if c := listed.(protocol.ChildListResult).Children[0]; c.State != protocol.ChildDisconnected || c.Error != exited {
		t.Fatalf("listed as %q with error %q, want %q with %q", c.State, c.Error, protocol.ChildDisconnected, exited)
	}

	// The spell goes on through a reason or activity change.
	park(crashed.RunID, signedOut, domain.ActivityFailed)
	h.now = h.now.Add(5 * time.Minute)
	h.settle()
	if len(notices(crashed.RunID)) != 1 || len(h.mail.errs) != 0 {
		t.Fatalf("later passes in the spell sent %+v, errors %v; want the one notice", h.mail.sent, h.mail.errs)
	}

	// Work ends the spell; stopping again is told again.
	park(crashed.RunID, "", domain.ActivityWorking)
	h.settle()
	park(crashed.RunID, exited, domain.ActivityDisconnected)
	h.now = time.Now().Add(2 * time.Minute)
	h.settle()
	if len(notices(crashed.RunID)) != 2 || len(h.mail.errs) != 0 {
		t.Fatalf("notices after a second stop = %+v, errors %v; want 2", h.mail.sent, h.mail.errs)
	}
}

func TestEndNoticeSavedWithAnOlderBodyCounts(t *testing.T) {
	h := newHarness(t)
	h.mail.db = h.db
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"})
	h.settle()
	if _, err := h.db.AppendRunMessageCreated(h.ctx, &store.RunMessage{WorkspaceID: parent.WorkspaceID, FromRun: domain.RunID(child.RunID), ToRun: parent.ID,
		Kind: store.RunMessageKindMessage, Body: "an earlier server's wording", IdempotencyKey: "child-ended:" + child.RunID}, protocol.CoordMaxUnread); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(child.RunID), domain.RunFailed, "agent exited 1", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	h.settle()
	c, err := h.db.GetChild(h.ctx, domain.RunID(child.RunID))
	if err != nil {
		t.Fatal(err)
	}
	if !c.EndNotified {
		t.Fatal("an end notice saved under the same key with an older body is retried forever")
	}
}

func TestHandedSessionCannotStartSubsessionUntilRelaunch(t *testing.T) {
	h := newHarness(t)
	h.enable(h.bob.ID, protocol.ChildSettingsParams{Enabled: on()})
	// A session launched by Bob and handed to Bob's own account (home == owner)
	// may start a subsession.
	own := h.run(h.bob.ID, domain.LaunchACP, "own session")
	h.mustStart(own.ID, protocol.ChildStartParams{Harness: "codex", Task: "fine"})
	// A session whose home member differs from its current owner (a handoff)
	// must refuse subsessions until the new owner launches a session of their own.
	handed := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.bob.ID, HomeMemberID: h.ada.ID, Task: "handed", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := h.db.CreateRun(h.ctx, handed); err != nil {
		t.Fatal(err)
	}
	if _, err := h.start(handed.ID, protocol.ChildStartParams{Harness: "codex", Task: "nope"}); code(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "handed to you") {
		t.Fatalf("subsession from a handed session = %v, want it refused", err)
	}
}

func TestSubsessionInheritsTheParentsLinearIssue(t *testing.T) {
	h := newHarness(t)
	parent := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, Task: "fix login", Harness: "claude", Mode: domain.LaunchACP,
		Status: domain.RunRunning, LinearIssueURL: "https://linear.app/acme/issue/ENG-1"}
	if err := h.db.CreateRun(h.ctx, parent); err != nil {
		t.Fatal(err)
	}
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "review it"})
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "see https://linear.app/acme/issue/ENG-2/other"})
	h.settle()
	h.runs.mu.Lock()
	defer h.runs.mu.Unlock()
	var got []string
	for _, opts := range h.runs.launched {
		got = append(got, opts.LinearIssueURL)
	}
	slices.Sort(got)
	want := []string{"https://linear.app/acme/issue/ENG-1", "https://linear.app/acme/issue/ENG-2"}
	if !slices.Equal(got, want) {
		t.Fatalf("subsession Linear issues = %v, want %v", got, want)
	}
}

// A subsession that will run on its parent's added login is not refused,
// nor listed as not signed in, because the account's default login is
// signed out.
func TestASubsessionOnAnAddedLoginIgnoresASignedOutDefault(t *testing.T) {
	h := newHarness(t)
	h.agents.missing[h.ada.ID] = true
	h.addLogin(h.ada.ID, "lgn-work000000", "work")
	parent := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, AccountMemberID: h.ada.ID, AccountLogin: "lgn-work000000", Task: "parent", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := h.db.CreateRun(h.ctx, parent); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(protocol.ChildOptionsParams{})
	out, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildOptions, raw)
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]string{}
	for _, c := range out.(protocol.ChildOptionsResult).Choices {
		listed[c.Harness] = c.Status
	}
	if listed["claude"] != choiceReady || listed["codex"] != choiceNotSignedIn {
		t.Fatalf("options = %v; want claude ready on the parent's login, codex not signed in", listed)
	}
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "claude", Task: "on work"})
	if _, err := h.start(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "on the default"}); code(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "Ada is not signed in to codex") {
		t.Fatalf("a subsession on Ada's signed-out default = %v, want refused", err)
	}
}

func (h *harness) addLogin(member domain.MemberID, id domain.LoginID, name string) {
	h.t.Helper()
	if _, err := h.db.AddAgentLogin(h.ctx, domain.AgentLogin{MemberID: member, Agent: "claude", ID: id, Name: name, Shared: true, CreatedAt: time.Now()}, ""); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) options(parent domain.RunID) map[string]protocol.ChildChoice {
	h.t.Helper()
	raw, _ := json.Marshal(protocol.ChildOptionsParams{})
	out, err := h.svc.HandleAgent(h.ctx, parent, protocol.MethodChildOptions, raw)
	if err != nil {
		h.t.Fatal(err)
	}
	listed := map[string]protocol.ChildChoice{}
	for _, c := range out.(protocol.ChildOptionsResult).Choices {
		if c.AccountMemberID == string(h.ada.ID) {
			listed[c.Harness] = c
		}
	}
	return listed
}

// usageByLogin reports each login's used share of its Claude five-hour
// window.
type usageByLogin map[domain.Account]float64

func (u usageByLogin) Read(ctx context.Context, account domain.MemberID, refresh bool) ([]quota.Provider, error) {
	return u.ReadLogin(ctx, domain.AccountOf(account), refresh)
}

func (u usageByLogin) ReadLogin(_ context.Context, account domain.Account, _ bool) ([]quota.Provider, error) {
	resets := time.Now().Add(time.Hour)
	return []quota.Provider{{Provider: "claude", Status: "ok", Windows: []quota.Window{{ID: "five_hour", UsedPercent: u[account], ResetsAt: &resets}}}}, nil
}

// Where the account's owner keeps logins, a subsession is listed and
// refused as dispatch would launch it: a default login the files show
// signed out but that a login choice serves (one an apiKeyHelper signs in)
// is ready, an account none of whose logins serves is not, and a spent
// first login with a second that has usage left is not exhausted.
func TestSubsessionOptionsJudgeTheLoginDispatchUses(t *testing.T) {
	h := newHarness(t)
	h.agents.missing[h.ada.ID] = true
	h.addLogin(h.ada.ID, "lgn-work000000", "work")
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	if got := h.options(parent.ID)["claude"]; got.Status != choiceReady {
		t.Fatalf("claude on Ada's account = %s (%s); want ready on the login a launch chooses", got.Status, got.Detail)
	}
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "claude", Task: "on the default"})
	if got := h.options(parent.ID)["codex"]; got.Status != choiceNotSignedIn {
		t.Fatalf("codex, for which Ada keeps no logins = %s; want not signed in, as before", got.Status)
	}

	h.runs.childRefusal = errors.New("no login of this account can start a session unnamed: default is automatic off; work is automatic off")
	if got := h.options(parent.ID)["claude"]; got.Status != choiceNotSignedIn || !strings.Contains(got.Detail, "automatic off") {
		t.Fatalf("claude with every login automatic off = %s (%s); want refused with the reason", got.Status, got.Detail)
	}
	if _, err := h.start(parent.ID, protocol.ChildStartParams{Harness: "claude", Task: "refused"}); code(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "automatic off") {
		t.Fatalf("a subsession with every login automatic off = %v; want refused", err)
	}
	h.runs.childRefusal = nil

	work := domain.Account{Member: h.ada.ID, Login: "lgn-work000000"}
	h.svc.cfg.Usage = usageByLogin{domain.AccountOf(h.ada.ID): 100, work: 10}
	if got := h.options(parent.ID)["claude"]; got.Status != choiceReady {
		t.Fatalf("claude with the default spent and work at 10%% = %s (%s); want ready", got.Status, got.Detail)
	}
	h.svc.cfg.Usage = usageByLogin{domain.AccountOf(h.ada.ID): 100, work: 100}
	if got := h.options(parent.ID)["claude"]; got.Status != choiceExhausted {
		t.Fatalf("claude with both logins spent = %s (%s); want exhausted", got.Status, got.Detail)
	}

	for _, id := range []domain.LoginID{domain.DefaultLogin, work.Login} {
		if err := h.db.SetAgentLoginUsageLimit(h.ctx, h.ada.ID, "claude", id, 60); err != nil {
			t.Fatal(err)
		}
	}
	h.svc.cfg.Usage = usageByLogin{domain.AccountOf(h.ada.ID): 70, work: 70}
	if got := h.options(parent.ID)["claude"]; got.Status != choiceExhausted || got.Detail != "Ada's claude usage is at its 60% usage limit" {
		t.Fatalf("claude with both logins at their usage limit = %s (%s); want exhausted at 60%%", got.Status, got.Detail)
	}
}

// Dispatching a subsession for an owner who keeps no logins reads nothing
// of who would pay instead of an added login: there is none to choose.
func TestDispatchWithoutLoginsReadsNoPayer(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "claude"})
	h.settle()
	if len(h.runs.launched) != 1 {
		t.Fatalf("%d subsessions launched; want 1", len(h.runs.launched))
	}
	if n := h.runs.payerReads.Load(); n != 0 {
		t.Fatalf("LoginPayer read %d times; want none", n)
	}
}

// A subsession whose start is billed per use because something outside the
// login signs the agent in stays on its owner's unspent account, and is
// listed by that account's usage: that payer pays on a teammate's account
// too.
func TestDispatchWhereAPayerSignsInStaysOnTheOwnersAccount(t *testing.T) {
	h := newHarness(t)
	h.addLogin(h.ada.ID, "lgn-work000000", "work")
	if _, err := h.db.ShareAccount(h.ctx, h.bob.ID, h.ada.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.db.GrantWorkspace(h.ctx, h.ws.ID, h.bob.ID, ""); err != nil {
		t.Fatal(err)
	}
	h.svc.cfg.Usage = usageByLogin{domain.AccountOf(h.ada.ID): 10, domain.AccountOf(h.bob.ID): 10}
	h.runs.perUse, h.runs.payer = true, "apiKeyHelper in ~/.claude/settings.json signs the agent in"
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "claude"})
	h.settle()
	if len(h.runs.accounts) != 1 || h.runs.accounts[0] != h.ada.ID {
		t.Fatalf("subsessions launched on %v; want one on Ada's own account", h.runs.accounts)
	}
	h.svc.cfg.Usage = usageByLogin{domain.AccountOf(h.ada.ID): 100, domain.AccountOf(h.bob.ID): 10}
	if got := h.options(parent.ID)["claude"]; got.Status != choiceExhausted {
		t.Fatalf("claude on Ada's spent account = %s (%s); want exhausted, as its usage reads", got.Status, got.Detail)
	}
}

// A subsession the server has no room for is not lost: it returns to the
// queue with the refusal, its parent is told once, one waiting subsession
// is tried again no sooner than capacityRetryEvery, and each starts when
// there is room.
func TestSubsessionWithNoRoomWaitsAndStartsLater(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent, other := h.run(h.ada.ID, domain.LaunchACP, "parent"), h.run(h.ada.ID, domain.LaunchACP, "other parent")
	refusal := fmt.Errorf("%w: 100 available bytes; reserve 200 bytes", errNoRoom)
	h.runs.full = refusal
	h.mail.db = h.db
	first := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "first"})
	h.settle()
	second := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "second"})
	h.settle()
	third := h.mustStart(other.ID, protocol.ChildStartParams{Harness: "codex", Task: "third"})
	h.settle()
	h.settle()
	child, err := h.db.GetChild(h.ctx, domain.RunID(first.RunID))
	if err != nil || child.State != domain.ChildQueued || child.Error != refusal.Error() {
		t.Fatalf("subsession with no room = %+v, %v; want it queued with the refusal", child, err)
	}
	if got := h.runs.tried(); got != 2 {
		t.Fatalf("launch attempts inside the retry time = %d, want 2: the first one's and the other parent's, not its younger sibling's", got)
	}
	for _, m := range h.mail.sent {
		if !strings.Contains(m.body, "is waiting to start") || !strings.Contains(m.body, refusal.Error()) {
			t.Fatalf("notice = %+v, want only waiting notices with the refusal", m)
		}
	}
	if len(h.mail.sent) != 2 {
		t.Fatalf("waiting notices = %d, want one for each subsession tried", len(h.mail.sent))
	}

	// The next refusal names other figures; the parent is not told again,
	// and only the oldest waiting subsession was tried.
	h.runs.mu.Lock()
	h.runs.full = fmt.Errorf("%w: 150 available bytes; reserve 200 bytes", errNoRoom)
	h.runs.mu.Unlock()
	h.now = h.now.Add(capacityRetryEvery)
	h.settle()
	h.settle()
	if child, err = h.db.GetChild(h.ctx, domain.RunID(first.RunID)); err != nil || !strings.Contains(child.Error, "150 available") {
		t.Fatalf("subsession refused again = %+v, %v; want the latest refusal", child, err)
	}
	if got := h.runs.tried(); got != 3 {
		t.Fatalf("launch attempts after the retry time = %d, want 3: one more, for the oldest", got)
	}
	if len(h.mail.errs) != 0 || len(h.mail.sent) != 2 {
		t.Fatalf("notices = %d, refused by the mailbox %v; want none sent twice", len(h.mail.sent), h.mail.errs)
	}

	// With room again, one start lets the next waiting one follow at once.
	h.runs.mu.Lock()
	h.runs.full = nil
	h.runs.mu.Unlock()
	h.now = h.now.Add(capacityRetryEvery)
	// Each start lets the next one follow in a later pass.
	for range 3 {
		h.settle()
	}
	for _, id := range []string{first.RunID, second.RunID, third.RunID} {
		child, err = h.db.GetChild(h.ctx, domain.RunID(id))
		if err != nil || child.State != domain.ChildStarted || child.Error != "" {
			t.Fatalf("subsession once there is room = %+v, %v; want it started with no error", child, err)
		}
	}
	if len(h.runs.launched) != 3 {
		t.Fatalf("started %d sessions, want 3", len(h.runs.launched))
	}
	// The second subsession never met a refusal of its own, so two waited.
	counts, err := h.db.CapacityCounts(h.ctx, h.now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, c := range counts {
		got[c.Kind+" "+c.Op+" "+c.Cause] += c.Count
		if c.Kind == domain.CapacityWaitEnd && c.MaxWaited < capacityRetryEvery {
			t.Fatalf("longest wait counted = %s, want at least a retry time", c.MaxWaited)
		}
	}
	if want := map[string]int64{"wait subsession ": 2, "wait-end subsession started": 2}; !maps.Equal(got, want) {
		t.Fatalf("counted waits = %v, want %v", got, want)
	}
}

// Room that comes after the start wait is over starts the subsession no
// more: it is refused, and its parent was told the wait the server keeps.
func TestRoomAfterTheStartWaitDoesNotStartASubsession(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	if err := h.db.SetAwakeSettings(h.ctx, "", domain.AwakeSettings{StartWait: 5 * time.Second}); err != nil {
		t.Fatal(err)
	}
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.runs.full = errNoRoom
	c := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"})
	h.settle()
	if notice := h.mail.sent[len(h.mail.sent)-1].body; !strings.Contains(notice, "within 5 seconds of your request") {
		t.Fatalf("notice of the wait = %q; want the server's start wait of 5 seconds", notice)
	}
	tried := h.runs.tried()
	h.runs.mu.Lock()
	h.runs.full = nil
	h.runs.mu.Unlock()
	h.now = h.now.Add(capacityRetryEvery)
	h.settle()
	h.settle()
	child, err := h.db.GetChild(h.ctx, domain.RunID(c.RunID))
	if want := "no room within 5 seconds; the last refusal: " + errNoRoom.Error(); err != nil || child.State != domain.ChildRefused || child.Error != want {
		t.Fatalf("subsession whose room came after its wait = %+v, %v; want it refused with %q", child, err, want)
	}
	if got := h.runs.tried(); got != tried || len(h.runs.launched) != 0 {
		t.Fatalf("launch attempts after the wait = %d, started %d; want none", got-tried, len(h.runs.launched))
	}
}

// A wait that ends while the subsession's try waits for the admission lock
// starts it no more: the wait is read again once the try holds the lock.
func TestAWaitThatEndsBeforeAdmissionDoesNotStartASubsession(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	if err := h.db.SetAwakeSettings(h.ctx, "", domain.AwakeSettings{StartWait: capacityRetryEvery + time.Second}); err != nil {
		t.Fatal(err)
	}
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.runs.full = errNoRoom
	c := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"})
	h.settle()
	tried := h.runs.tried()
	h.runs.mu.Lock()
	h.runs.full = nil
	h.runs.mu.Unlock()
	// The try begins a second before the wait ends, and two seconds pass
	// between its first look at the wait and the admission lock.
	var late atomic.Bool
	h.svc.cfg.Cost = func() Admitter {
		late.Store(true)
		return nil
	}
	h.svc.cfg.Now = func() time.Time {
		if late.Load() {
			return h.now.Add(2 * time.Second)
		}
		return h.now
	}
	h.now = h.now.Add(capacityRetryEvery)
	h.settle()
	child, err := h.db.GetChild(h.ctx, domain.RunID(c.RunID))
	if want := "no room within 31 seconds; the last refusal: " + errNoRoom.Error(); err != nil || child.State != domain.ChildRefused || child.Error != want {
		t.Fatalf("subsession whose wait ended before admission = %+v, %v; want it refused with %q", child, err, want)
	}
	if got := h.runs.tried(); got != tried || len(h.runs.launched) != 0 {
		t.Fatalf("launch attempts after the wait = %d, started %d; want none", got-tried, len(h.runs.launched))
	}
}

// After the default start wait a capacity refusal is final, as it was at once
// before subsessions waited.
func TestSubsessionWithNoRoomIsRefusedAfterADay(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.runs.full = errNoRoom
	c := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"})
	h.settle()
	h.now = h.now.Add(domain.DefaultStartWait + time.Minute)
	h.settle()
	child, err := h.db.GetChild(h.ctx, domain.RunID(c.RunID))
	if want := "no room within 24 hours; the last refusal: " + errNoRoom.Error(); err != nil || child.State != domain.ChildRefused || child.Error != want {
		t.Fatalf("subsession with no room for a day = %+v, %v; want it refused with %q", child, err, want)
	}
	if last := h.mail.sent[len(h.mail.sent)-1]; !strings.Contains(last.body, "did not start") {
		t.Fatalf("last notice = %q, want the refusal", last.body)
	}
}

// A reservation left launching with no launch holding it, as when the
// database could not record how its attempt ended, returns to the queue
// and starts.
func TestReservationNoLaunchHoldsReturnsToTheQueue(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.runs.full = errNoRoom
	c := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"})
	h.settle()
	launching := func() {
		t.Helper()
		if err := h.db.SetChildState(h.ctx, domain.RunID(c.RunID), domain.ChildLaunching, errNoRoom.Error(), domain.ChildQueued); err != nil {
			t.Fatal(err)
		}
	}
	// A restart returns it to the queue with the refusal it waited on.
	launching()
	if err := h.svc.recover(h.ctx); err != nil {
		t.Fatal(err)
	}
	if child, err := h.db.GetChild(h.ctx, domain.RunID(c.RunID)); err != nil || child.State != domain.ChildQueued || child.Error != errNoRoom.Error() {
		t.Fatalf("reservation recovered after a restart = %+v, %v; want it queued with its refusal", child, err)
	}
	launching()
	h.runs.mu.Lock()
	h.runs.full = nil
	h.runs.mu.Unlock()
	h.now = h.now.Add(capacityRetryEvery)
	h.settle()
	if child, err := h.db.GetChild(h.ctx, domain.RunID(c.RunID)); err != nil || child.State != domain.ChildStarted {
		t.Fatalf("reservation left launching = %+v, %v; want it started", child, err)
	}
}

// A subsession of a member at their live session limit waits as one the
// server has no room for, with the limit's words, and starts once the
// limit allows it.
func TestSubsessionAtTheLiveSessionLimitWaits(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	if err := h.db.SetMaxLiveSessionsPerMember(h.ctx, "", 1); err != nil {
		t.Fatal(err)
	}
	h.mail.db = h.db
	c := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "one more"})
	h.settle()
	const want = "Ada has 1 live session, the limit; close one or ask a super admin"
	child, err := h.db.GetChild(h.ctx, domain.RunID(c.RunID))
	if err != nil || child.State != domain.ChildQueued || child.Error != want {
		t.Fatalf("subsession at the limit = %+v, %v; want it queued with %q", child, err, want)
	}
	if len(h.mail.sent) != 1 || !strings.Contains(h.mail.sent[0].body, "is waiting to start: "+want) ||
		!strings.HasSuffix(h.mail.sent[0].body, "To stop waiting: aether-internal subsession cancel --run-id "+c.RunID) {
		t.Fatalf("notices = %+v; want one waiting notice with the limit and the command that stops it", h.mail.sent)
	}

	if err = h.db.SetMaxLiveSessionsPerMember(h.ctx, "", 2); err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(capacityRetryEvery)
	h.settle()
	if child, err = h.db.GetChild(h.ctx, domain.RunID(c.RunID)); err != nil || child.State != domain.ChildStarted {
		t.Fatalf("subsession once the limit allows it = %+v, %v; want it started", child, err)
	}
}

// A subsession waiting on its owner's live session limit takes no retry
// that another member's subsession, waiting for room, needs: it is not
// tried while its owner is at the limit, and starts once they are under.
func TestSubsessionAtTheLimitLeavesOthersTheirRetry(t *testing.T) {
	h := newHarness(t)
	cy := h.member("Cy", domain.RoleAdmin)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	h.enable(cy.ID, protocol.ChildSettingsParams{Enabled: on()})
	h.mail.db = h.db
	adaParent := h.run(h.ada.ID, domain.LaunchACP, "ada parent")
	adaOther := h.run(h.ada.ID, domain.LaunchACP, "ada other")
	cyParent := h.run(cy.ID, domain.LaunchACP, "cy parent")
	if err := h.db.SetMaxLiveSessionsPerMember(h.ctx, "", 2); err != nil {
		t.Fatal(err)
	}
	adaChild := h.mustStart(adaParent.ID, protocol.ChildStartParams{Harness: "codex", Task: "ada child"})
	h.settle()
	h.runs.mu.Lock()
	h.runs.full = errNoRoom
	h.runs.mu.Unlock()
	cyChild := h.mustStart(cyParent.ID, protocol.ChildStartParams{Harness: "codex", Task: "cy child"})
	h.settle()
	state := func(id string) *domain.ChildReservation {
		t.Helper()
		c, err := h.db.GetChild(h.ctx, domain.RunID(id))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if a, c := state(adaChild.RunID), state(cyChild.RunID); a.State != domain.ChildQueued || c.State != domain.ChildQueued {
		t.Fatalf("before room returns: ada %s (%q), cy %s (%q); want both queued", a.State, a.Error, c.State, c.Error)
	}

	h.runs.mu.Lock()
	h.runs.full = nil
	h.runs.mu.Unlock()
	h.now = h.now.Add(capacityRetryEvery)
	h.settle()
	h.settle()
	if c := state(cyChild.RunID); c.State != domain.ChildStarted {
		t.Fatalf("cy's subsession once there is room = %s (%q); want started while ada waits on her limit", c.State, c.Error)
	}
	if got := h.runs.tried(); got != 3 {
		t.Fatalf("launch attempts = %d; want 3: ada's first, cy's first and cy's retry, none for ada at her limit", got)
	}

	if _, err := h.db.UpdateRunStatus(h.ctx, adaOther.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(capacityRetryEvery)
	h.settle()
	if a := state(adaChild.RunID); a.State != domain.ChildStarted {
		t.Fatalf("ada's subsession once she is under her limit = %s (%q); want started", a.State, a.Error)
	}
}

// A subsession waiting for room whose owner reaches their limit meanwhile
// shows the limit as what it waits on, without being tried.
func TestSubsessionWaitingForRoomShowsTheLimitItReached(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	h.mail.db = h.db
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	if err := h.db.SetMaxLiveSessionsPerMember(h.ctx, "", 3); err != nil {
		t.Fatal(err)
	}
	h.runs.mu.Lock()
	h.runs.full = errNoRoom
	h.runs.mu.Unlock()
	c := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "one more"})
	h.settle()
	if err := h.db.SetMaxLiveSessionsPerMember(h.ctx, "", 1); err != nil {
		t.Fatal(err)
	}
	h.runs.mu.Lock()
	h.runs.full = nil
	h.runs.mu.Unlock()
	tried := h.runs.tried()
	h.now = h.now.Add(capacityRetryEvery)
	h.settle()
	const want = "Ada has 1 live session, the limit; close one or ask a super admin"
	child, err := h.db.GetChild(h.ctx, domain.RunID(c.RunID))
	if err != nil || child.State != domain.ChildQueued || child.Error != want {
		t.Fatalf("subsession whose owner reached the limit = %+v, %v; want it queued with %q", child, err, want)
	}
	if got := h.runs.tried(); got != tried {
		t.Fatalf("launch attempts = %d, want %d: none while its owner is at the limit", got, tried)
	}
}

// A subsession handed off while its parent's fetch publishes its branch is
// not fetched into the parent's checkout: the parent gets the refusal.
func TestFetchOfASubsessionHandedOffMeanwhileIsRefused(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "big"})
	h.settle()
	h.git.published = func() {
		if err := h.db.TransferRun(h.ctx, domain.RunID(child.RunID), h.bob.ID); err != nil {
			t.Error(err)
		}
	}
	_, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildFetch, json.RawMessage(`{"run_id":"`+child.RunID+`"}`))
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeDenied || h.git.fetches != 0 {
		t.Fatalf("fetch of a subsession handed off meanwhile = %v with %d fetches, want denied with none", err, h.git.fetches)
	}
}

func TestFetchOfASubsessionBesideItsParentPublishesWhatItsTreeHolds(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "big"})
	h.settle()
	id := domain.RunID(child.RunID)
	h.runs.helpers = map[domain.RunID]bool{id: true}
	h.git.published = func() { t.Error("the git engine was asked to publish from a checkout the subsession does not have") }
	if _, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildFetch, json.RawMessage(`{"run_id":"`+child.RunID+`"}`)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.runs.helpersPublished, []domain.RunID{id}) || h.git.fetches != 1 {
		t.Fatalf("published %v with %d fetches, want %s published and one fetch", h.runs.helpersPublished, h.git.fetches, id)
	}
}

// A subsession whose tree was removed from its parent's sandbox stays open
// with no place there: the scheduler answers that it is not beside its
// parent, and the fetch is that of any subsession with no sandbox.
func TestFetchOfASubsessionWithNoPlaceBesideItsParentReadsItsBranch(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "big"})
	h.settle()
	id := domain.RunID(child.RunID)
	if err := h.db.SetRunSandboxReleased(h.ctx, id, h.now); err != nil {
		t.Fatal(err)
	}
	h.git.published = func() { t.Error("the git engine was asked to publish from a sandbox the subsession does not have") }
	fetch := func() error {
		_, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildFetch, json.RawMessage(`{"run_id":"`+child.RunID+`"}`))
		return err
	}
	h.git.keptErr = errors.New("the kept commits are not published")
	if err := fetch(); err == nil || !strings.Contains(err.Error(), h.git.keptErr.Error()) || h.git.fetches != 0 {
		t.Fatalf("fetch while its kept commits are refused = %v with %d fetches, want that refusal and no fetch", err, h.git.fetches)
	}
	h.git.keptErr = nil
	if err := fetch(); err != nil || h.git.fetches != 1 || len(h.runs.helpersPublished) != 0 {
		t.Fatalf("fetch = %v with %d fetches and %v published beside; want one fetch of the branch", err, h.git.fetches, h.runs.helpersPublished)
	}
}

// A cleanup that removes a subsession's tree between the fetch's read of
// its run and its question to the scheduler leaves a session with no
// sandbox: the fetch reads the run again and fetches its published branch.
func TestFetchOfASubsessionWhoseTreeIsRemovedMeanwhileReadsItsBranch(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "big"})
	h.settle()
	h.runs.helperAsked = func(id domain.RunID) {
		if err := h.db.SetRunSandboxReleased(h.ctx, id, h.now); err != nil {
			t.Error(err)
		}
	}
	h.git.published = func() { t.Error("the git engine was asked to publish from a sandbox the subsession does not have") }
	_, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildFetch, json.RawMessage(`{"run_id":"`+child.RunID+`"}`))
	if err != nil || h.git.fetches != 1 {
		t.Fatalf("fetch = %v with %d fetches, want one fetch of the branch", err, h.git.fetches)
	}
}

// getRunHookStore runs read as a fetch reads the subsession's run, after
// its ownership check and before any Git call.
type getRunHookStore struct {
	Store
	read func(domain.RunID)
}

func (s getRunHookStore) GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	s.read(id)
	return s.Store.GetRun(ctx, id)
}

// A subsession handed off before its parent's fetch reaches Git has
// nothing published for the refused fetch.
func TestFetchOfASubsessionHandedOffBeforeGitPublishesNothing(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "big"})
	h.settle()
	handedOff := false
	h.svc.cfg.Store = getRunHookStore{Store: h.db, read: func(id domain.RunID) {
		if id != domain.RunID(child.RunID) || handedOff {
			return
		}
		handedOff = true
		if err := h.db.TransferRun(h.ctx, id, h.bob.ID); err != nil {
			t.Error(err)
		}
	}}
	published := 0
	h.git.published = func() { published++ }
	_, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildFetch, json.RawMessage(`{"run_id":"`+child.RunID+`"}`))
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeDenied || published != 0 {
		t.Fatalf("fetch of a subsession handed off before Git = %v with %d publishes, want denied with none", err, published)
	}
}

// Fetching an ended subsession whose kept checkout holds commits its
// publish refused fails, saying why, rather than return its branch without
// them.
func TestFetchingAnEndedSubsessionWithUnpublishedCommitsFails(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "big"})
	h.settle()
	now := time.Now()
	if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(child.RunID), domain.RunCompleted, "", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	h.git.keptErr = errors.New("its new commits are over this workspace's bound")
	_, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildFetch, json.RawMessage(`{"run_id":"`+child.RunID+`"}`))
	if err == nil || !strings.Contains(err.Error(), "over this workspace's bound") {
		t.Fatalf("fetch of an ended subsession with refused commits = %v, want the refusal", err)
	}
}

func TestNamedCodexChildNeedsAnInheritedLogin(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	h.agents.missing[h.ada.ID] = true
	if _, err := h.db.AddAgentLogin(h.ctx, domain.AgentLogin{MemberID: h.ada.ID, Agent: "codex", ID: "lgn-work000000", Name: "work", CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	parent := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, AccountMemberID: h.ada.ID, Task: "parent", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := h.db.CreateRun(h.ctx, parent); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(protocol.ChildOptionsParams{})
	out, err := h.svc.HandleAgent(h.ctx, parent.ID, protocol.MethodChildOptions, raw)
	if err != nil {
		t.Fatal(err)
	}
	var status string
	for _, c := range out.(protocol.ChildOptionsResult).Choices {
		if c.Harness == "codex" {
			status = c.Status
		}
	}
	if status != choiceNotSignedIn {
		t.Errorf("unsigned default listed as %q", status)
	}
	if _, startErr := h.start(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "child"}); code(startErr) != protocol.CodeDenied {
		t.Errorf("unsigned default started: %v", startErr)
	}
}

func TestNamedCodexChild(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	const id = "lgn-work000000"
	if _, err := h.db.AddAgentLogin(h.ctx, domain.AgentLogin{MemberID: h.ada.ID, Agent: "codex", ID: id, Name: "work", CreatedAt: time.Now()}, ""); err != nil {
		t.Fatal(err)
	}
	parent := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, AccountMemberID: h.ada.ID, AccountLogin: id, Task: "parent", Harness: "codex", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := h.db.CreateRun(h.ctx, parent); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.ShareAccount(h.ctx, h.bob.ID, h.ada.ID); err != nil {
		t.Fatal(err)
	}
	h.runs.perUse = true
	h.agents.missing[h.ada.ID] = true
	h.svc.cfg.Usage = usageByLogin{domain.AccountOf(h.bob.ID): 1, domain.AccountOf(h.ada.ID): 10}
	req := protocol.ChildStartParams{Harness: "codex", Task: "child", AccountMemberID: string(h.bob.ID)}
	if _, err := h.start(parent.ID, req); code(err) != protocol.CodeDenied {
		t.Fatal("child switched account")
	}
	req.AccountMemberID = string(h.ada.ID)
	h.runs.childRefusal = errors.New("refresh in progress")
	if _, err := h.start(parent.ID, req); code(err) != protocol.CodeDenied || !strings.Contains(err.Error(), "refresh") {
		t.Fatal("child not refused before dispatch")
	}
	h.runs.childRefusal = nil
	h.mustStart(parent.ID, req)
	h.settle()
	if len(h.runs.launched) != 1 || h.runs.accounts[0] != h.ada.ID || h.runs.launched[0].AccountLogin != id || !h.runs.launched[0].Fallback.Disabled {
		t.Fatal("lost inherited login")
	}
}

// A queued subsession the dispatcher cannot try, here one whose parent has
// no free slot, takes no place in the order of starts: another parent's
// subsession that waits for room is the only one named.
func TestASubsessionThatCannotBeTriedTakesNoPlaceInTheStartOrder(t *testing.T) {
	h := newHarness(t)
	cy := h.member("Cy", domain.RoleAdmin)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	h.enable(cy.ID, protocol.ChildSettingsParams{Enabled: on()})
	one := 1
	if _, err := h.svc.SetLimits(h.ctx, protocol.WorkspaceChildLimitsParams{WorkspaceID: string(h.ws.ID), MaxLive: &one}); err != nil {
		t.Fatal(err)
	}
	adaParent := h.run(h.ada.ID, domain.LaunchACP, "ada parent")
	cyParent := h.run(cy.ID, domain.LaunchACP, "cy parent")
	h.mustStart(adaParent.ID, protocol.ChildStartParams{Harness: "codex", Task: "ada first"})
	h.settle()
	blocked := h.mustStart(adaParent.ID, protocol.ChildStartParams{Harness: "codex", Task: "ada second"})
	h.settle()
	h.runs.mu.Lock()
	h.runs.full = errNoRoom
	h.runs.mu.Unlock()
	waits := h.mustStart(cyParent.ID, protocol.ChildStartParams{Harness: "codex", Task: "cy first"})
	h.settle()
	for id, want := range map[string]domain.ChildState{blocked.RunID: domain.ChildQueued, waits.RunID: domain.ChildQueued} {
		if c, err := h.db.GetChild(h.ctx, domain.RunID(id)); err != nil || c.State != want {
			t.Fatalf("subsession %s = %+v, %v; want it %s", id, c, err, want)
		}
	}

	h.settle()
	h.runs.mu.Lock()
	queue, ordered := h.runs.orderQueue, slices.Clone(h.runs.ordered)
	h.runs.mu.Unlock()
	if queue != "subsessions" || !slices.Equal(ordered, []domain.RunID{domain.RunID(waits.RunID)}) {
		t.Fatalf("StartOrder(%q) was given %v; want only %s, which can be tried: %s waits on its parent's limit", queue, ordered, waits.RunID, blocked.RunID)
	}
}
