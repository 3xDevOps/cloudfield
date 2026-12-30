//go:build linux

package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// sessionRows is a controller's worker sessions over a real store, with
// nothing that reaches a worker, and what packs each base.
type sessionRows struct {
	t      *testing.T
	s      *workerSessions
	db     *store.DB
	ws     domain.WorkspaceID
	member domain.MemberID
	packed []string
}

func newSessionRows(t *testing.T) *sessionRows {
	t.Helper()
	db, err := storetest.OpenDurable(StorePath(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	rows := rowsForSessions(t, &workerSessions{db: db, packs: &checkoutPacks{dir: t.TempDir()}})
	rows.s.basePack = func(_ context.Context, ws domain.WorkspaceID, base string, w io.Writer) error {
		rows.packed = append(rows.packed, string(ws)+" "+base)
		_, writeErr := w.Write([]byte("pack of " + base))
		return writeErr
	}
	return rows
}

func rowsForSessions(t *testing.T, s *workerSessions) *sessionRows {
	t.Helper()
	db := s.db
	ws := &domain.Workspace{Name: "proj"}
	if err := db.CreateWorkspace(t.Context(), ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err := db.CreateMember(t.Context(), member); err != nil {
		t.Fatal(err)
	}
	return &sessionRows{t: t, db: db, s: s, ws: ws.ID, member: member.ID}
}

// run stores a session and returns its row as the store reads it.
func (r *sessionRows) run(change func(*domain.Run)) *domain.Run {
	r.t.Helper()
	run := &domain.Run{WorkspaceID: r.ws, MemberID: r.member, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued,
		Branch: "work", BaseBranch: "main", BaseCommit: "c1"}
	if change != nil {
		change(run)
	}
	if err := r.db.CreateRun(r.t.Context(), run); err != nil {
		r.t.Fatal(err)
	}
	return r.row(run.ID)
}

func (r *sessionRows) row(id domain.RunID) *domain.Run {
	r.t.Helper()
	row, err := r.db.GetRun(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return row
}

func (rows *sessionRows) joinMachine() *domain.Host {
	t := rows.t
	t.Helper()
	ctx := t.Context()
	if err := rows.db.SetHostJoinCode(ctx, "hash", time.Now().Add(time.Hour), 1, ""); err != nil {
		t.Fatal(err)
	}
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	host := &domain.Host{Name: "rack", PublicKey: string(ssh.MarshalAuthorizedKey(key))}
	if err := rows.db.JoinHost(ctx, "hash", host, time.Now()); err != nil {
		t.Fatal(err)
	}
	on := domain.HostOn
	if _, err := rows.db.UpdateHost(ctx, host.ID, domain.HostChange{Mode: &on}, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	return host
}

// Once a machine joined, a session from before stays on this server for
// ever: after its sandbox was released, when it is resumed after its end
// and when it moves to another account. Only the session a launch gave to
// the machine goes there.
func TestAnEarlierSessionNeverMovesToAJoinedMachine(t *testing.T) {
	t.Parallel()
	rows := newSessionRows(t)
	rows.s.joined = true
	ctx := t.Context()
	earlier := rows.run(nil)
	host := rows.joinMachine()
	other := &domain.Member{DisplayName: "Bo", TailnetLogin: "bo@example.test", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := rows.db.CreateMember(ctx, other); err != nil {
		t.Fatal(err)
	}
	stays := func(when string, row *domain.Run) {
		t.Helper()
		if machine, err := rows.s.Session(ctx, row); err != nil || machine != "" || rows.row(earlier.ID).Machine != "" {
			t.Fatalf("%s, Session = %q, %v and its row is on %q; want this server", when, machine, err, rows.row(earlier.ID).Machine)
		}
	}
	stays("after the machine joined", rows.row(earlier.ID))
	released := rows.row(earlier.ID)
	at := time.Now()
	released.SandboxReleasedAt = &at
	stays("after its sandbox was released", released)
	ended := rows.row(earlier.ID)
	ended.Status, ended.FinishedAt = domain.RunCompleted, &at
	stays("resumed after its end", ended)
	moved := rows.row(earlier.ID)
	moved.AccountMemberID = other.ID
	stays("moved to another account", moved)

	given := rows.run(func(r *domain.Run) { r.ChosenMachine = host.ID })
	if machine, err := rows.s.Session(ctx, given); err != nil || machine != store.WorkersNone {
		t.Fatalf("Session of a session given to the machine = %q, %v; want %q", machine, err, store.WorkersNone)
	}
}

// A new session with no machine becomes a session on workers once, and
// answers its worker while one holds its sandbox. A session of a joined
// machine is left as it is, and one no worker can make is refused and
// stays unassigned: nothing falls back to this server.
func TestANewSessionGoesOnWorkers(t *testing.T) {
	t.Parallel()
	rows := newSessionRows(t)
	ctx := t.Context()
	run := rows.run(nil)
	if _, _, err := rows.s.Placed(ctx, run.ID); !errors.Is(err, store.ErrNotFound) || rows.row(run.ID).Machine != "" {
		t.Fatalf("Placed of a session that is not on workers = %v, row on %q", err, rows.row(run.ID).Machine)
	}
	for range 2 {
		machine, err := rows.s.Session(ctx, rows.row(run.ID))
		if err != nil || machine != store.WorkersNone {
			t.Fatalf("Session = %q, %v; want %q", machine, err, store.WorkersNone)
		}
	}
	if row := rows.row(run.ID); row.Machine != store.WorkersNone {
		t.Fatalf("the session's row is on %q", row.Machine)
	}
	if _, err := rows.db.ReserveWorkerGeneration(ctx, run.ID, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	if machine, err := rows.s.Session(ctx, rows.row(run.ID)); err != nil || machine != store.WorkersNone {
		t.Fatalf("Session of a session that is placing = %q, %v", machine, err)
	}
	if worker, generation, err := rows.s.Placed(ctx, run.ID); err != nil || worker != "" || generation != 1 {
		t.Fatalf("Placed of a session that is placing = %q, %d, %v; want no worker at generation 1", worker, generation, err)
	}
	if err := rows.db.PlaceRunOnWorker(ctx, run.ID, 1, "worker-a", time.Now()); err != nil {
		t.Fatal(err)
	}
	if machine, err := rows.s.Session(ctx, rows.row(run.ID)); err != nil || machine != "worker-a" {
		t.Fatalf("Session of a placed session = %q, %v; want worker-a", machine, err)
	}
	if worker, generation, err := rows.s.Placed(ctx, run.ID); err != nil || worker != "worker-a" || generation != 1 {
		t.Fatalf("Placed of a placed session = %q, %d, %v; want worker-a at generation 1", worker, generation, err)
	}

	joined := rows.run(func(r *domain.Run) { r.Machine = "host-a" })
	if machine, err := rows.s.Session(ctx, joined); err != nil || machine != "" || rows.row(joined.ID).Machine != "host-a" {
		t.Fatalf("Session of a joined machine's session = %q, %v, row on %q", machine, err, rows.row(joined.ID).Machine)
	}
	for name, change := range map[string]func(*domain.Run){
		"no base commit":    func(r *domain.Run) { r.BaseCommit = "" },
		"no base branch":    func(r *domain.Run) { r.BaseBranch = "" },
		"its base's branch": func(r *domain.Run) { r.Branch = "main" },
	} {
		refused := rows.run(change)
		machine, err := rows.s.Session(ctx, refused)
		if err == nil || machine != "" {
			t.Fatalf("a session with %s was taken: %q", name, machine)
		}
		if _, err = rows.db.WorkerPlacement(ctx, refused.ID); !errors.Is(err, store.ErrNotFound) || rows.row(refused.ID).Machine != "" {
			t.Fatalf("a refused session with %s was assigned: %v, row on %q", name, err, rows.row(refused.ID).Machine)
		}
	}
}

func TestAJoinedMachineGetsTheCheckoutOriginChosenAtLaunch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rows := newSessionRows(t)
	rows.s.workers = &workers[*sshd.HostConn]{placer: newWorkerSite(t).placer}
	rows.s.joined = true
	engine, err := gitengine.New(gitengine.Config{ReposDir: t.TempDir(), CheckoutsDir: t.TempDir(), VM: &gitengine.VM{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	rows.s.git = func() *gitengine.Engine { return engine }
	repo, err := engine.InitWorkspaceRepo(ctx, rows.ws)
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = repo
		cmd.Env = []string{"HOME=" + repo, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Fatalf("git %v: %v: %s", args, runErr, out)
		}
		return strings.TrimSpace(string(out))
	}
	base := git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit-tree", git("mktree"), "-m", "initial")
	git("update-ref", "refs/heads/main", base)
	run := rows.run(func(r *domain.Run) { r.BaseCommit = base })
	const origin = "https://example.org/team/repo.git"
	if _, _, err = engine.CreateNamedRunCheckoutAt(ctx, rows.ws, run.ID, base, "main", run.Branch, origin, false); err != nil {
		t.Fatal(err)
	}
	if err = rows.db.SetWorkspaceOrigin(ctx, rows.ws, "https://example.org/team/later.git"); err != nil {
		t.Fatal(err)
	}
	hosts := workerHosts{s: rows.s}
	stage, err := hosts.Checkout(ctx, string(run.ID), 1)
	if err != nil {
		t.Fatal(err)
	}
	if stage.GetOrigin() != origin {
		t.Error("the checkout did not keep its launch origin")
	}
	stage.Target = "/work"
	if err = rows.s.packs.name(string(run.ID), 1, stage); err != nil {
		t.Fatal(err)
	}
	saved, err := (&checkoutPacks{dir: rows.s.packs.dir}).named(string(run.ID), 1)
	if err != nil || saved.GetOrigin() != origin {
		t.Errorf("the recorded checkout lost its origin: %v", err)
	}
	rows.s.joined = false
	hosted, err := hosts.Checkout(ctx, string(run.ID), 2)
	if err != nil || hosted.GetOrigin() != "" {
		t.Errorf("unexpected hosted checkout origin or error: %v", err)
	}
}

// A create's checkout is answered from the session's own row and packed
// once, and a create is taken only when its spec names exactly that
// checkout: nothing reaches the lifecycle otherwise.
func TestACreateNamesTheCheckoutThisServerAnswered(t *testing.T) {
	t.Parallel()
	rows := newSessionRows(t)
	ctx := t.Context()
	run := rows.run(nil)
	rows.s.workers = &workers[*sshd.HostConn]{placer: newWorkerSite(t).placer}
	rows.s.state.Target = "/state"
	hosts := workerHosts{s: rows.s}
	if hosts.StateTarget() != "/state" {
		t.Fatalf("the state disk's place is %q; want the configured one", hosts.StateTarget())
	}
	var answered *hostpb.CheckoutStage
	for range 2 {
		var err error
		if answered, err = hosts.Checkout(ctx, string(run.ID), 1); err != nil {
			t.Fatal(err)
		}
	}
	if len(rows.packed) != 1 || rows.packed[0] != string(rows.ws)+" c1" {
		t.Fatalf("the packs written are %q; want one of the session's base in its workspace", rows.packed)
	}
	if answered.GetCommit() != "c1" || answered.GetBranch() != "work" || answered.GetBaseBranch() != "main" || answered.GetPackDigest() == "" {
		t.Fatalf("the checkout is %v", answered)
	}
	noBase := rows.run(func(r *domain.Run) { r.BaseCommit = "" })
	if _, err := hosts.Checkout(ctx, string(noBase.ID), 1); err == nil {
		t.Fatal("a checkout was answered for a session with no recorded base")
	}
	if _, err := hosts.Checkout(ctx, "run-none", 1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Checkout of a session that is not stored = %v", err)
	}

	create := func(checkouts ...*hostpb.CheckoutStage) error {
		_, err := hosts.Call(ctx, "", &hostpb.CallRequest{Op: "create", RunId: string(run.ID), Generation: 1, Spec: &hostpb.HostSpec{Checkouts: checkouts}})
		return err
	}
	other := &hostpb.CheckoutStage{PackDigest: "sha256:00", Commit: "c1", Branch: "work", BaseBranch: "main", Target: "/work"}
	if err := create(); err == nil {
		t.Fatal("a create with no checkout was taken")
	}
	if err := create(other); err == nil || !strings.Contains(err.Error(), "names a checkout this server did not answer") {
		t.Fatalf("a create that names a pack this server did not answer: %v", err)
	}
	if err := create(answered, answered); err == nil {
		t.Fatal("a create with two checkouts was taken")
	}
	if _, err := rows.s.packs.named(string(run.ID), 1); err == nil {
		t.Fatal("a refused create left a checkout to stage")
	}
}

// evidenceSite is a real controller's worker sessions over a workerSite's
// view and selection service, with synthetic evidence of one build: the
// artifact is this test binary's own digest, and w1 is the one worker a
// create may be staged on. w1's link is open on the controller's own
// links with no connection behind it: nothing here sends.
type evidenceSite struct {
	s     *workerSessions
	fleet string
	shown map[string]WorkerEvidence
	// given is the evidence the server was started with, as its caller
	// still holds it.
	given *WorkerBuild
	site  *workerSite
	// dir is the server's data directory and objects its recovery
	// storage.
	dir     string
	objects *artifact.Folder
}

// open opens worker's link on the controller's own links, with no
// connection behind it.
func (e *evidenceSite) open(t *testing.T, worker string) {
	t.Helper()
	p := e.site.presentsAs(worker)
	var err error
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
		if _, err = e.s.control.Open(p, nil, func() {}); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s's link did not open: %v", worker, err)
		}
	}
}

func newEvidenceSite(t *testing.T) (*evidenceSite, workerplacement.Reservation) {
	return configuredEvidenceSite(t, nil)
}

func configuredEvidenceSite(t *testing.T, configure func(*WorkerSessions)) (*evidenceSite, workerplacement.Reservation) {
	t.Helper()
	site := newWorkerSite(t)
	site.allow(1, 8<<30, false)
	dir := t.TempDir()
	block, err := ssh.MarshalPrivateKey(site.host, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(HostKeyPath(dir)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(HostKeyPath(dir), pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := storetest.OpenDurable(StorePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	objects, err := artifact.OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	running, err := fleetlink.BinarySHA256()
	if err != nil {
		t.Fatal(err)
	}
	e := &evidenceSite{site: site, dir: dir, objects: objects, fleet: running, shown: map[string]WorkerEvidence{"w1": {Build: running, StateDir: "state", StateTarget: "/state"}}}
	cfg := site.cfg
	cfg.Mark, cfg.StateDir, cfg.StateTarget, cfg.Class, cfg.Lifetime = workerrelease.LocalDisk, "state", "/state", "std", time.Hour
	cfg.Build = &WorkerBuild{
		Artifact: running,
		Fleet:    func(context.Context) (string, error) { return e.fleet, nil },
		Eligible: []string{"w1"},
		Worker: func(_ context.Context, worker string) (WorkerEvidence, error) {
			shown, ok := e.shown[worker]
			if !ok {
				return WorkerEvidence{}, errors.New("no evidence")
			}
			return shown, nil
		},
	}
	e.given = cfg.Build
	if configure != nil {
		configure(&cfg)
	}
	links, err := startWorkerSessions(cfg, dir, site.policy, db, objects, func() *gitengine.Engine { return nil }, &streamTestHomes{})
	if err != nil {
		t.Fatal(err)
	}
	e.s = links.(*workerSessions)
	ctx := t.Context()
	go e.s.run(ctx)
	e.open(t, "w1")
	want, spec := session("run-1", 1.5)
	r, err := e.s.placer.Select(ctx, want, spec)
	if err != nil || r.Worker != "w1" {
		t.Fatalf("the selection is %+v, %v; want w1", r, err)
	}
	return e, r
}

// A create is staged only on a worker of the fixed set that is shown to
// run the one recorded build with this server's state mapping. With all
// of it shown, a stage gets as far as the checkout its create names.
// Missing or unequal evidence, a worker left out of what is shown, and a
// selected worker outside the set each stop it before anything is bound,
// and what the evidence happens to list makes no worker eligible.
func TestACreateIsStagedOnlyOnAWorkerShownToRunTheBuild(t *testing.T) {
	e, r := newEvidenceSite(t)
	ctx := t.Context()
	s := e.s
	hosts := s.hosts().(workerHosts)
	good := e.shown["w1"]
	// bound is a stage that passed every check of its worker and stopped
	// only because no create named a checkout yet.
	bound := func() bool {
		err := s.stage(ctx, "run-1", r)
		return err != nil && strings.Contains(err.Error(), "was asked for with a checkout")
	}
	if err := hosts.SameBuild(ctx); err != nil {
		t.Fatal(err)
	}
	if !bound() {
		t.Fatalf("with all evidence shown the stage stopped at %v", s.stage(ctx, "run-1", r))
	}

	for name, change := range map[string]func(){
		"no evidence of the worker": func() { delete(e.shown, "w1") },
		"another build": func() {
			e.shown["w1"] = WorkerEvidence{Build: strings.Repeat("0", 64), StateDir: good.StateDir, StateTarget: good.StateTarget}
		},
		"no build": func() { e.shown["w1"] = WorkerEvidence{StateDir: good.StateDir, StateTarget: good.StateTarget} },
		"another state directory": func() {
			e.shown["w1"] = WorkerEvidence{Build: good.Build, StateDir: "other", StateTarget: good.StateTarget}
		},
		"another state target": func() {
			e.shown["w1"] = WorkerEvidence{Build: good.Build, StateDir: good.StateDir, StateTarget: "/other"}
		},
		"another fleet build":      func() { e.fleet = strings.Repeat("0", 64) },
		"no fleet build":           func() { e.fleet = "" },
		"another artifact":         func() { s.build.Artifact = strings.Repeat("0", 64) },
		"an artifact of no digest": func() { s.build.Artifact = "latest" },
	} {
		artifact, fleet := s.build.Artifact, e.fleet
		change()
		if err := hosts.SameBuild(ctx); err == nil {
			t.Fatalf("with %s the build passed as the same", name)
		}
		if err := s.stage(ctx, "run-1", r); err == nil || bound() {
			t.Fatalf("with %s a stage was bound: %v", name, err)
		}
		s.build.Artifact, e.fleet, e.shown["w1"] = artifact, fleet, good
	}

	// A second eligible worker with nothing shown of it stops every create.
	s.build.Eligible = []string{"w1", "w2"}
	if err := hosts.SameBuild(ctx); err == nil {
		t.Fatal("the build passed with an eligible worker nothing is shown of")
	}
	// Evidence of a worker outside the set makes it no worker of the set.
	e.shown["w3"] = good
	if err := s.eligible(ctx, "w3"); err == nil {
		t.Fatal("a worker outside the set passed because evidence lists it")
	}
	// The set no longer holds the selected worker: its stage is refused
	// though every worker of the set is shown.
	s.build.Eligible, e.shown["w2"] = []string{"w2"}, good
	if err := hosts.SameBuild(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.stage(ctx, "run-1", r); err == nil || bound() {
		t.Fatalf("a stage was bound on a worker outside the set: %v", err)
	}
	// A create that was selected before, as one sent before a restart is,
	// does not leave again for a worker outside the set: it stops before
	// the lifecycle is asked.
	answered, err := s.packs.stage("run-1", 1, "c1", "work", "main", func(w io.Writer) (string, error) {
		_, writeErr := w.Write([]byte("pack"))
		return "", writeErr
	})
	if err != nil {
		t.Fatal(err)
	}
	answered.Target = "/work"
	_, err = hosts.Call(ctx, "", &hostpb.CallRequest{Op: "create", RunId: "run-1", Generation: 1, Spec: &hostpb.HostSpec{Checkouts: []*hostpb.CheckoutStage{answered}}})
	if err == nil || !strings.Contains(err.Error(), "is not one a create may be staged on") {
		t.Fatalf("a create for a worker outside the set was not stopped by its worker: %v", err)
	}
	// A boot is checked on the worker the lifecycle names from the
	// session's own record, whatever generation its caller gave: nothing
	// is served and the pack stays.
	for _, generation := range []int64{0, 1, 7} {
		if err = s.routed(ctx, "run-1", "w1", generation); err == nil || !strings.Contains(err.Error(), "is not one a create may be staged on") {
			t.Fatalf("a boot at generation %d on a worker outside the set was not stopped by its worker: %v", generation, err)
		}
	}
	if _, _, err = s.packs.open("run-1", 1, answered.GetPackDigest()); err != nil {
		t.Fatalf("a refused boot removed the pack: %v", err)
	}
	// Back in the set, the worker passes and the boot stops only at the
	// streams, which serve nothing for the session yet.
	s.build.Eligible = []string{"w1", "w2"}
	if err = s.routed(ctx, "run-1", "w1", 1); err == nil || strings.Contains(err.Error(), "may be staged on") {
		t.Fatalf("a boot on a worker of the set: %v; want only the streams' refusal", err)
	}
	if _, _, err = s.packs.open("run-1", 1, answered.GetPackDigest()); err != nil {
		t.Fatalf("a boot the streams refused removed the pack: %v", err)
	}
	s.build.Eligible = []string{"w2"}
	// With no evidence at all nothing passes.
	s.build = nil
	if err := hosts.SameBuild(ctx); err == nil || bound() {
		t.Fatalf("a controller with no evidence passed: %v", err)
	}
}

// The set of workers and the evidence are the server's own from its
// start: what its caller changes afterwards reaches neither.
func TestTheEligibleSetIsFixedAtStart(t *testing.T) {
	e, r := newEvidenceSite(t)
	ctx := t.Context()
	hosts := e.s.hosts().(workerHosts)
	e.shown["w2"] = e.shown["w1"]
	e.given.Eligible[0] = "w2"
	e.given.Eligible = append(e.given.Eligible, "w3")
	e.given.Artifact = strings.Repeat("0", 64)
	e.given.Worker = func(context.Context, string) (WorkerEvidence, error) { return WorkerEvidence{}, errors.New("changed") }
	if err := hosts.SameBuild(ctx); err != nil {
		t.Fatalf("a change of the caller's evidence reached the server: %v", err)
	}
	if err := e.s.eligible(ctx, r.Worker); err != nil {
		t.Fatalf("the selected worker left the set with the caller's change: %v", err)
	}
	if err := e.s.eligible(ctx, "w2"); err == nil {
		t.Fatal("a worker the caller added after the start is in the set")
	}
}

// A create asked again keeps the end its reservation was stored with,
// through the runtime's own call and the lifecycle: at a later clock the
// adapter's create reaches the stage again, while the same create without
// the adapter is refused by the placer for its new end.
func TestACreateAskedAgainKeepsItsEnd(t *testing.T) {
	e, _ := newEvidenceSite(t)
	ctx := t.Context()
	s := e.s
	s.basePack = func(_ context.Context, _ domain.WorkspaceID, base string, w io.Writer) error {
		_, err := w.Write([]byte("pack of " + base))
		return err
	}
	ws := &domain.Workspace{Name: "proj"}
	if err := s.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err := s.db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchTUI, Status: domain.RunQueued,
		Branch: "work", BaseBranch: "main", BaseCommit: "c1"}
	if err := s.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	id := string(run.ID)
	if machine, err := s.Session(ctx, run); err != nil || machine != store.WorkersNone {
		t.Fatalf("Session = %q, %v", machine, err)
	}
	hosts := s.hosts().(workerHosts)
	checkout, err := hosts.Checkout(ctx, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	checkout.Target, checkout.Uid, checkout.Gid = "/work", 1000, 1000
	// With its pack gone the create stops at its stage, after the worker
	// was selected and before anything is sent.
	if err = s.packs.drop(id, 1); err != nil {
		t.Fatal(err)
	}
	req := &hostpb.CallRequest{OpId: "op-1", Op: "create", RunId: id, Generation: 1, Spec: &hostpb.HostSpec{
		Image: "cloudfield/standard:1", CpuLimit: 1.5, MemoryLimitBytes: 2 << 30, Checkouts: []*hostpb.CheckoutStage{checkout},
	}}
	staged := func(err error) bool { return err != nil && strings.Contains(err.Error(), "the pack of session") }
	if _, err = hosts.Call(ctx, "", req); !staged(err) {
		t.Fatalf("the first create = %v; want it stopped at its stage", err)
	}
	first, ok, err := s.placer.Reservation(id, 1)
	if err != nil || !ok || first.Worker != "w1" {
		t.Fatalf("the reservation after the first create is %+v, %v, %v", first, ok, err)
	}
	// Check the mismatch at the placer. The lifecycle would give up the
	// reservation we need for the retry.
	hosts.EndBy = func(time.Time) time.Time { return first.Request.EndBy.Add(time.Second) }
	want := workerplacement.Want{Session: id, Generation: 1, Class: hosts.Class, EndBy: hosts.EndBy(time.Now())}
	if _, err = s.placer.Select(ctx, want, req.Spec); !errors.Is(err, workerplacement.ErrReserved) {
		t.Fatalf("the create asked again with an end counted anew = %v; want the placer's refusal", err)
	}
	if _, err = hosts.Call(ctx, "", req); !staged(err) || errors.Is(err, workerplacement.ErrReserved) {
		t.Fatalf("the create asked again through the adapter = %v; want it at its stage again", err)
	}
	again, ok, err := s.placer.Reservation(id, 1)
	if err != nil || !ok || again.Request.CreateID != first.Request.CreateID || !again.Request.EndBy.Equal(first.Request.EndBy.Time) || again.Revision != first.Revision {
		t.Fatalf("the reservation after the retries is %+v, %v, %v; want it as it was", again, ok, err)
	}
}

func TestACheckoutExportFailureCanReturnToTheServer(t *testing.T) {
	e, _ := newEvidenceSite(t)
	ctx := t.Context()
	s := e.s
	s.joined = true
	rows := rowsForSessions(t, s)
	host := rows.joinMachine()
	run := rows.run(func(r *domain.Run) { r.ChosenMachine = host.ID })
	if at, err := s.Session(ctx, run); err != nil || at != store.WorkersNone {
		t.Fatalf("session: %q, %v", at, err)
	}
	failed := errors.New("cannot pack base")
	s.basePack = func(context.Context, domain.WorkspaceID, string, io.Writer) error { return failed }
	hosts := s.hosts().(workerHosts)
	_, generation, readErr := hosts.Machine(ctx, string(run.ID))
	if readErr != nil || generation != 1 {
		t.Fatalf("generation before checkout: %d, %v", generation, readErr)
	}
	if _, err := hosts.Checkout(ctx, string(run.ID), generation); !errors.Is(err, failed) {
		t.Fatalf("checkout: %v", err)
	}
	if err := s.BackToServer(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.WorkerPlacement(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("placement after returning: %v", err)
	}
	local := rows.row(run.ID)
	if at, err := s.Session(ctx, local); err != nil || at != "" || local.Machine != "" || local.ChosenMachine != "" {
		t.Fatalf("session after returning: %q, %v, machine %q, choice %q", at, err, local.Machine, local.ChosenMachine)
	}
	if _, err := os.Stat(filepath.Join(s.packs.dir, string(run.ID), "1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkout after returning: %v", err)
	}
}
