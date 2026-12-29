//go:build integration

package server

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// pressureAgent is the deterministic agent both pressure scenarios run. It
// announces itself, then loops on stdin instead of exiting after one line:
// the stall scenario needs an agent that goes quiet, answers a steer, and is
// still there afterwards to be killed - an agent that exits on the steer
// would finalize the run instead of coming back to running. "finish" is the
// disk scenario's way of ending a run cleanly.
//
// The run's task arrives as $1 with the server's co-author rule appended to
// it, so the dispatch matches on the task prefix. deafTask selects the hung
// agent the stall scenario's second half needs: it never reads stdin and
// never writes, so a steer lands on a process that cannot answer.
const pressureAgent = `sleep 1
echo agent-ready
case "$1" in
"hang on me"*)
  while :; do sleep 60; done
  ;;
esac
while read line; do
  echo "got:$line"
  if [ "$line" = "finish" ]; then
    printf 'hello-from-agent\n' > result.txt
    exit 0
  fi
done
`

// deafTask is the task string pressureAgent dispatches its hung agent on;
// it doubles as the fallback runtime's script key.
const deafTask = "hang on me"

// TestIntegrationChaosDiskPressure drives the failure table's "Disk
// pressure" row on the surfaces an operator actually sees: a session's end
// removes its checkout once its work is on its branch, and a restart brings
// none back; the dashboard's gauge covers the directories that grow without
// bound and follows the removal; new sessions are refused once free space
// drops under the floor, and so is a Resume, which builds a new sandbox,
// until there is room again.
func TestIntegrationChaosDiskPressure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	env := newPressureEnv(ctx, t, Config{})

	// Load: several runs through the whole lifecycle, each end removing a
	// checkout whose work its branch holds.
	const runs = 4
	type finished struct{ id, branch string }
	done := make([]finished, 0, runs)
	for i := range runs {
		var launched protocol.RunResult
		if err := env.ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
			WorkspaceID: string(env.ws.ID), Task: fmt.Sprintf("gc load %d", i), Harness: "fake",
			Mode: string(domain.LaunchHeadless),
		}, &launched); err != nil {
			t.Fatalf("run.launch %d: %v", i, err)
		}
		// Finish through the controlling attach; run.inject queues a delayed room request.
		att := openAttach(t, env.client, launched.Run.ID)
		waitOutput(t, att, "agent-ready")
		if _, writeErr := att.stdin.Write([]byte("finish\r")); writeErr != nil {
			t.Fatalf("finish load run %d: %v", i, writeErr)
		}
		waitOutput(t, att, "got:finish")
		att.close()
		env.waitStatus(t, launched.Run.ID, domain.RunCompleted)
		if err := env.ctrl.Call(protocol.MethodRunClose, protocol.RunCloseParams{
			RunID: launched.Run.ID, Outcome: string(domain.RunMerged),
		}, nil); err != nil {
			t.Fatalf("run.close %d: %v", i, err)
		}
		done = append(done, finished{launched.Run.ID, launched.Run.Branch})
	}
	for _, f := range done {
		env.waitCheckoutsReclaimed(t, f.id)
		if got := env.branchFile(t, f.branch, "result.txt"); got != "hello-from-agent\n" {
			t.Errorf("branch %s holds result.txt %q once its session's checkout is gone, want the agent's work", f.branch, got)
		}
	}

	// One TUI session stays open, so the gauge has a checkout to see. A
	// clean harness exit enters the supervisor's reusable login-shell loop;
	// it does not complete the TUI run.
	const fixtureTask = "disk resume"
	env.tuiFallback(t, fixtureTask)
	var fixture protocol.RunResult
	if err := env.ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(env.ws.ID), Task: fixtureTask, Harness: "fake",
		Mode: string(domain.LaunchTUI),
	}, &fixture); err != nil {
		t.Fatalf("run.launch TUI fixture: %v", err)
	}
	fixtureID := fixture.Run.ID
	fixtureCheckout := filepath.Join(env.dataDir, "checkouts", fixtureID)
	fixtureAtt := openAttach(t, env.client, fixtureID)
	waitOutput(t, fixtureAtt, "agent-ready")
	if _, err := fixtureAtt.stdin.Write([]byte("finish\n")); err != nil {
		t.Fatalf("finish TUI fixture: %v", err)
	}
	waitOutput(t, fixtureAtt, "got:finish")
	waitOutput(t, fixtureAtt, "[cloudfield] the agent exited with code 0")
	if _, err := fixtureAtt.stdin.Write([]byte("printf 'pressure-login-shell-ready\\n'\n")); err != nil {
		t.Fatalf("type in the fixture's login shell: %v", err)
	}
	waitOutput(t, fixtureAtt, "pressure-login-shell-ready")
	fixtureAtt.close()
	if got := env.run(t, fixtureID); domain.RunStatus(got.Status).Terminal() {
		t.Fatalf("TUI fixture after the agent's exit = %q, want it open in the login-shell loop", got.Status)
	}
	// On a server of containers the disk limit starts the gauge's walk at
	// its first check, and the gauge answers from that walk for 5 minutes,
	// so it can predate the fixture; the first walk after a restart sees it.
	env.restart(t, Config{})

	// The gauge has to see the four directories that grow without bound,
	// not just the filesystem total: worktrees, transcripts, the persisted
	// event log's database, and the bare workspace repos.
	before := env.disk(t)
	if before.TotalBytes == 0 {
		t.Fatal("disk gauge reports no filesystem total")
	}
	if before.WorktreeBytes == 0 || !diskHasCheckout(before, fixtureID) {
		t.Errorf("disk gauge reports %d worktree bytes and entries %+v with session %s open; the gauge must cover "+
			"the checkouts sessions work in", before.WorktreeBytes, before.Entries, fixtureID)
	}
	if before.TranscriptBytes == 0 {
		t.Error("disk gauge reports no transcript bytes after five runs; transcripts grow unbounded " +
			"and the gauge must cover them")
	}
	if before.DatabaseBytes == 0 {
		t.Error("disk gauge reports no database bytes; the persisted event log grows unbounded and " +
			"the gauge must cover it")
	}
	if before.RepoBytes == 0 {
		t.Error("disk gauge reports no repo bytes after five runs; the bare workspace repos keep " +
			"every push and run branch and nothing reclaims them, so the gauge must cover them")
	}

	if err := env.ctrl.Call(protocol.MethodRunClose, protocol.RunCloseParams{
		RunID: fixtureID, Outcome: string(domain.RunMerged),
	}, nil); err != nil {
		t.Fatalf("run.close TUI fixture: %v", err)
	}
	env.waitEnded(t, fixtureID)
	if _, err := os.Stat(fixtureCheckout); !os.IsNotExist(err) {
		t.Fatalf("the TUI fixture's checkout after its end: %v, want it removed", err)
	}
	fixtureBranch := fixture.Run.Branch
	if got := env.branchFile(t, fixtureBranch, "result.txt"); got != "hello-from-agent\n" {
		t.Fatalf("branch %s holds result.txt %q after its session's end, want the agent's work", fixtureBranch, got)
	}

	// A restart brings back no checkout an end removed, and its first
	// reading of the gauge no longer counts one.
	env.restart(t, Config{})
	for _, id := range []string{done[0].id, done[1].id, done[2].id, done[3].id, fixtureID} {
		if _, err := os.Stat(filepath.Join(env.dataDir, "checkouts", id)); !os.IsNotExist(err) {
			t.Errorf("checkout for ended run %s after a restart: %v, want it gone", id, err)
		}
	}
	if after := env.disk(t); diskHasCheckout(after, fixtureID) {
		t.Errorf("disk gauge still lists the checkout of session %s after its end: %+v", fixtureID, after.Entries)
	}

	// The floor: a server that cannot promise the configured headroom
	// refuses new work instead of filling the disk out from under the runs
	// already on it.
	env.restart(t, Config{MinFreeDiskBytes: math.MaxInt64})
	var refused protocol.RunResult
	err := env.ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(env.ws.ID), Task: "over the floor", Harness: "fake",
		Mode: string(domain.LaunchHeadless),
	}, &refused)
	if err == nil {
		t.Fatalf("run.launch (run %s) succeeded below the free-space floor; new runs must be refused",
			refused.Run.ID)
	}
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeUnavailable {
		t.Fatalf("run.launch below the floor = %v, want a %d (unavailable) error", err, protocol.CodeUnavailable)
	}
	if !strings.Contains(strings.ToLower(perr.Message), "disk") {
		t.Errorf("refusal message = %q, want it to name the disk so an operator knows what to fix",
			perr.Message)
	}
	// The refusal leaves no wreckage: a refused launch never becomes a row.
	var list protocol.RunListResult
	if err = env.ctrl.Call(protocol.MethodRunList, protocol.RunListParams{}, &list); err != nil {
		t.Fatalf("run.list: %v", err)
	}
	for _, r := range list.Runs {
		if r.Task == "over the floor" {
			t.Errorf("refused launch left run %s behind in %s", r.ID, r.Status)
		}
	}

	// Resume builds a new sandbox and checkout, so it needs the room a
	// launch does; refused, the session stays as it ended.
	err = env.ctrl.Call(protocol.MethodRunResume, protocol.RunResumeParams{RunID: fixtureID}, nil)
	if !errors.As(err, &perr) || perr.Code != protocol.CodeUnavailable || !strings.Contains(strings.ToLower(perr.Message), "disk") {
		t.Fatalf("run.resume below the floor = %v, want a %d (unavailable) error naming the disk", err, protocol.CodeUnavailable)
	}
	if got := env.run(t, fixtureID); got.Status != string(domain.RunMerged) {
		t.Fatalf("TUI fixture after a resume refused below the floor = %q, want it merged as it ended", got.Status)
	}
	if _, err = os.Stat(fixtureCheckout); !os.IsNotExist(err) {
		t.Fatalf("a resume refused below the floor left a checkout: %v", err)
	}

	// With room again, Resume gives the session a new sandbox and a new
	// checkout at its branch's tip, and the next end removes both again.
	env.restart(t, Config{})
	var resumed protocol.RunResult
	if err = env.ctrl.Call(protocol.MethodRunResume, protocol.RunResumeParams{RunID: fixtureID}, &resumed); err != nil {
		t.Fatalf("run.resume with room again: %v", err)
	}
	if resumed.Run.ID != fixtureID || resumed.Run.Status != string(domain.RunNeedsAttention) {
		t.Fatalf("resumed fixture = ID %q status %q, want same ID %q needs-attention",
			resumed.Run.ID, resumed.Run.Status, fixtureID)
	}
	env.waitRun(t, fixtureID, "a new sandbox", func(r protocol.Run) bool { return r.Sandbox != nil && r.Sandbox.State == protocol.SandboxAwake })
	if work, readErr := os.ReadFile(filepath.Join(fixtureCheckout, "result.txt")); readErr != nil || string(work) != "hello-from-agent\n" {
		t.Fatalf("the resumed session's checkout holds result.txt %q, %v; want its branch's work", work, readErr)
	}
	if err = env.ctrl.Call(protocol.MethodRunClose, protocol.RunCloseParams{
		RunID: fixtureID, Outcome: string(domain.RunAbandoned),
	}, nil); err != nil {
		t.Fatalf("run.close resumed fixture: %v", err)
	}
	env.waitEnded(t, fixtureID)
	if got := env.run(t, fixtureID); got.Status != string(domain.RunAbandoned) {
		t.Fatalf("resumed fixture after its close = %q, want abandoned", got.Status)
	}
	if _, err = os.Stat(fixtureCheckout); !os.IsNotExist(err) {
		t.Fatalf("the resumed fixture's checkout after its end: %v, want it removed", err)
	}
}

// TestIntegrationChaosStallUX drives the failure table's "Agent crashes or
// hangs" row down its notification path: a silent agent parks the run at
// needs-attention with a reason that says why, the transition reaches the
// dashboard on the SPA's own event wire and the CLI's own run listing,
// steering an agent that answers brings it back to running, and steering
// one that does not leaves it parked.
func TestIntegrationChaosStallUX(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	const stallThreshold = 2 * time.Second
	env := newPressureEnv(ctx, t, Config{
		StallThreshold: stallThreshold,
		PollInterval:   250 * time.Millisecond,
	})
	const stallTask = "stall me"
	env.parkOnStdin(t, stallTask)

	sub := env.subscribe(t)
	var launched protocol.RunResult
	if err := env.ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(env.ws.ID), Task: stallTask, Harness: "fake",
		Mode: string(domain.LaunchTUI),
	}, &launched); err != nil {
		t.Fatalf("run.launch: %v", err)
	}
	runID := domain.RunID(launched.Run.ID)

	// The agent parks on stdin: no PTY output, no file changes, so the
	// stall threshold expires under it.
	var seen []events.Event
	stall := waitEvent(t, sub, &seen, "run.status needs-attention", func(e events.Event) bool {
		p, ok := e.Payload.(events.RunStatusPayload)
		return ok && e.RunID == runID && p.To == domain.RunNeedsAttention
	})
	reason := stall.Payload.(events.RunStatusPayload).Reason
	if !strings.HasPrefix(reason, "stalled:") {
		t.Fatalf("stall transition reason = %q, want it to lead with \"stalled:\" so the badge and "+
			"the CLI can say why", reason)
	}

	// The CLI's own listing call sees it.
	var list protocol.RunListResult
	if err := env.ctrl.Call(protocol.MethodRunList, protocol.RunListParams{}, &list); err != nil {
		t.Fatalf("run.list: %v", err)
	}
	found := false
	for _, r := range list.Runs {
		if r.ID == string(runID) {
			found = true
			if r.Status != string(domain.RunNeedsAttention) {
				t.Errorf("run.list shows %s as %q, want needs-attention", r.ID, r.Status)
			}
		}
	}
	if !found {
		t.Fatalf("run %s missing from run.list", runID)
	}

	// Steering it clears the stall: the same loop that parked it puts it
	// back once the agent is talking again.
	if err := env.ctrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
		RunID: string(runID), Message: "wake", IdempotencyKey: "pressure-wake",
	}, nil); err != nil {
		t.Fatalf("run.inject: %v", err)
	}
	// The transition has to be the return from needs-attention: the launch's
	// own provisioning -> running event is already in seen, and matching on
	// the destination alone would pass on that one without the stall ever
	// having cleared.
	waitEvent(t, sub, &seen, "run.status back to running", func(e events.Event) bool {
		p, ok := e.Payload.(events.RunStatusPayload)
		return ok && e.RunID == runID && p.From == domain.RunNeedsAttention && p.To == domain.RunRunning
	})

	if err := env.ctrl.Call(protocol.MethodRunKill, protocol.RunIDParams{RunID: string(runID)}, nil); err != nil {
		t.Fatalf("run.kill: %v", err)
	}
	env.waitStatus(t, string(runID), domain.RunAbandoned)

	// The companion case: an agent that never answers. A steer puts the
	// banner, and the terminal's echo of the steered line, on the same PTY
	// stream the stall detector watches - counting either as agent output
	// would flip the run back to running and hide the hang for another
	// whole threshold.
	env.hangOnSteer(t, deafTask)
	var deaf protocol.RunResult
	if err := env.ctrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(env.ws.ID), Task: deafTask, Harness: "fake",
		Mode: string(domain.LaunchTUI),
	}, &deaf); err != nil {
		t.Fatalf("run.launch hung agent: %v", err)
	}
	deafID := domain.RunID(deaf.Run.ID)
	waitEvent(t, sub, &seen, "hung run.status needs-attention", func(e events.Event) bool {
		p, ok := e.Payload.(events.RunStatusPayload)
		return ok && e.RunID == deafID && p.To == domain.RunNeedsAttention
	})
	// A multi-line steer, which is what the dashboard's textarea sends: the
	// line discipline echoes every newline back as CRLF, so the expectation
	// has to cover the interior one as well as the trailing carriage return.
	if err := env.ctrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
		RunID: string(deafID), Message: "wake\nup", IdempotencyKey: "pressure-deaf-wake",
	}, nil); err != nil {
		t.Fatalf("run.inject hung agent: %v", err)
	}
	// Watch for longer than the threshold, so the window covers both the
	// poll right after the steer and a full re-stall cycle after it.
	env.expectStillParked(t, sub, &seen, deafID, 3*stallThreshold)

	if err := env.ctrl.Call(protocol.MethodRunKill, protocol.RunIDParams{RunID: string(deafID)}, nil); err != nil {
		t.Fatalf("run.kill hung agent: %v", err)
	}
	env.waitStatus(t, string(deafID), domain.RunAbandoned)
}

// pressureEnv is an in-process server on a stable data directory that the
// disk and stall scenarios restart with different tuning. Unlike the reboot
// scenarios these need no process to kill, only knobs to turn.
type pressureEnv struct {
	ctx     context.Context
	dataDir string
	image   string
	rt      runtime.Runtime
	keyPath string
	signer  ssh.Signer
	ws      *domain.Workspace

	srv    *Server
	addr   string
	ctrl   *protocol.Client
	client *ssh.Client
	stop   func()
}

func newPressureEnv(ctx context.Context, t *testing.T, cfg Config) *pressureEnv {
	t.Helper()
	requireBinary(t, "git")
	rt, image, _ := pickRuntime(t)
	e := &pressureEnv{
		ctx:     ctx,
		dataDir: filepath.Join(shortTempDir(t), "data"),
		image:   image,
		rt:      rt,
	}
	e.keyPath, e.signer = writeClientKey(t)
	// The task rides in argv so the fallback runtime can key a scripted
	// agent off it; the committed script itself dispatches on stdin.
	t.Setenv("CLOUDFIELD_FAKE_AGENT", "sh /workspace/agent.sh {task}")
	e.boot(t, cfg)

	member := &domain.Member{
		DisplayName: "Pressure Tester",
		Color:       "#4363d8",
		Role:        domain.RoleSuperAdmin,
	}
	if err := storetest.GitHubMember(ctx, e.srv.db, member, e.signer.PublicKey()); err != nil {
		t.Fatalf("seed member: %v", err)
	}
	e.ws = &domain.Workspace{
		Name:        "pressure",
		Environment: domain.WorkspaceEnvironment{},
		BaseBranch:  domain.DefaultBaseBranch,
	}
	if err := e.srv.Store().CreateWorkspace(ctx, e.ws); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	e.seedRepo(t)
	e.connect(t)
	return e
}

// boot starts a server on the shared data directory, filling in the fields
// every scenario needs. cfg carries only the tuning under test.
func (e *pressureEnv) boot(t *testing.T, cfg Config) {
	t.Helper()
	cfg.DataDir = e.dataDir
	cfg.Addr = "127.0.0.1:0"
	cfg.Runtime = e.rt
	srv, err := New(e.ctx, cfg)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	runCtx, cancel := context.WithCancel(e.ctx)
	done := make(chan error, 1)
	go func() { done <- srv.Run(runCtx) }()
	e.srv = srv
	e.addr = waitSSHAddr(t, srv)
	e.stop = sync.OnceFunc(func() {
		cancel()
		select {
		case rerr := <-done:
			if rerr != nil {
				t.Errorf("server.Run: %v", rerr)
			}
		case <-time.After(30 * time.Second):
			t.Error("server did not shut down")
		}
	})
	t.Cleanup(func() { e.stop() })
}

// parkOnStdin teaches the fallback runtime the parked agent pressureAgent
// gives the real one: its default in-process agent exits after echoing its
// first injected line, which finalizes the run instead of returning it to
// running - the transition the stall scenario exists to prove. A no-op on
// the Docker path, where the agent script does the parking itself.
func (e *pressureEnv) parkOnStdin(t *testing.T, task string) {
	t.Helper()
	fake, ok := e.rt.(*e2eRuntime)
	if !ok {
		return
	}
	fake.script(task, func(c *e2eContainer) {
		for {
			line, ok := c.readStdinLine()
			if !ok {
				return
			}
			c.output("got:" + line + "\r\n")
		}
	})
}

// tuiFallback models the Docker TUI supervisor for the no-Docker runtime:
// the fake harness handles "finish", exits normally into a persistent shell
// phase, and answers the shell probe without claiming a container exit.
func (e *pressureEnv) tuiFallback(t *testing.T, task string) {
	t.Helper()
	fake, ok := e.rt.(*e2eRuntime)
	if !ok {
		return
	}
	fake.script(task, func(c *e2eContainer) {
		for {
			line, ok := c.readStdinLine()
			if !ok {
				return
			}
			c.output("got:" + line + "\r\n")
			if line != "finish" {
				continue
			}
			_ = os.WriteFile(filepath.Join(c.spec.WorktreeHostPath, "result.txt"),
				[]byte("hello-from-agent\n"), 0o644)
			c.output("[cloudfield] the agent exited with code 0\r\n")
			for {
				line, ok := c.readStdinLine()
				if !ok {
					return
				}
				if line == "printf 'pressure-login-shell-ready\\n'" {
					c.output("pressure-login-shell-ready\r\n")
				}
			}
		}
	})
}

// hangOnSteer teaches the fallback runtime the hung agent pressureAgent's
// deafTask branch gives the real one: a steer reaches it and it answers
// nothing, so the run has no output and no file change to un-park it. It
// drains stdin where the real script ignores it, because the fake's stdin
// is an io.Pipe that blocks the writer until someone reads - a real PTY
// buffers instead. A no-op on the Docker path.
func (e *pressureEnv) hangOnSteer(t *testing.T, task string) {
	t.Helper()
	fake, ok := e.rt.(*e2eRuntime)
	if !ok {
		return
	}
	fake.script(task, func(c *e2eContainer) {
		for {
			if _, ok := c.readStdinLine(); !ok {
				return
			}
		}
	})
}

// expectStillParked fails if run leaves needs-attention inside window. The
// stall loop is the only thing that would move it, so a transition here
// means something the agent never wrote counted as its output.
func (e *pressureEnv) expectStillParked(t *testing.T, sub events.Subscription, seen *[]events.Event, run domain.RunID, window time.Duration) {
	t.Helper()
	deadline := time.After(window)
	for {
		select {
		case ev, ok := <-sub.Events():
			if !ok {
				t.Fatalf("bus subscription closed watching run %s: %v", run, sub.Err())
			}
			*seen = append(*seen, ev)
			p, isStatus := ev.Payload.(events.RunStatusPayload)
			if isStatus && ev.RunID == run && p.From == domain.RunNeedsAttention {
				t.Fatalf("run %s went %s -> %s (%q) after a steer its agent never answered; "+
					"the banner and its echo are the server's bytes, not the agent's",
					run, p.From, p.To, p.Reason)
			}
		case <-deadline:
			return
		}
	}
}

func (e *pressureEnv) restart(t *testing.T, cfg Config) {
	t.Helper()
	e.stop()
	e.boot(t, cfg)
	e.connect(t)
}

// connect redials the control channel; it is per-server, so every restart
// needs a new one.
func (e *pressureEnv) connect(t *testing.T) {
	t.Helper()
	e.client = dialSSH(t, e.addr, e.signer)
	e.ctrl = openControl(t, e.client)
}

func (e *pressureEnv) subscribe(t *testing.T) events.Subscription {
	t.Helper()
	sub, err := e.srv.Bus().Subscribe(e.ctx, events.SubscribeOptions{Buffer: 4096})
	if err != nil {
		t.Fatalf("subscribe bus: %v", err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	return sub
}

func (e *pressureEnv) gitEnv() []string {
	return append(os.Environ(),
		"GIT_SSH_COMMAND=ssh -i "+e.keyPath+
			" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes")
}

func (e *pressureEnv) repoURL() string {
	return fmt.Sprintf("ssh://cloudfield@%s/%s.git", e.addr, e.ws.ID)
}

func (e *pressureEnv) seedRepo(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	env := e.gitEnv()
	runGit(t, dir, env, "init", "-q", "-b", "main")
	runGit(t, dir, env, "config", "user.name", "E2E")
	runGit(t, dir, env, "config", "user.email", "e2e@localhost")
	runGit(t, dir, env, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(dir, "README.md"), "# pressure seed\n")
	writeFile(t, filepath.Join(dir, "agent.sh"), pressureAgent)
	runGit(t, dir, env, "add", "-A")
	runGit(t, dir, env, "commit", "-q", "-m", "seed")
	runGit(t, dir, env, "push", "-q", e.repoURL(), "main")
}

// branchFile fetches a published run branch over the same git-over-SSH
// transport a member pulls with and returns file name at its tip. A branch
// removed with the checkout would fail the fetch outright.
func (e *pressureEnv) branchFile(t *testing.T, branch, name string) string {
	t.Helper()
	dir := t.TempDir()
	env := e.gitEnv()
	runGit(t, dir, env, "init", "-q", "-b", "scratch")
	runGit(t, dir, env, "fetch", "-q", e.repoURL(), branch)
	return runGit(t, dir, env, "show", "FETCH_HEAD:"+name)
}

// diskHasCheckout reports whether the gauge attributes a checkout to run.
func diskHasCheckout(u protocol.ServerDiskResult, run string) bool {
	return slices.ContainsFunc(u.Entries, func(e protocol.ServerDiskEntry) bool {
		return e.Kind == "checkout" && e.OwnerID == run
	})
}

// disk reads the server's gauge over the SSH control channel, which is
// the only place it is served. It waits out the first walk of the data
// directory, which a server process starts on its first reading or, on a
// server of containers, at the disk limit's first check, as the
// dashboard's next poll would.
func (e *pressureEnv) disk(t *testing.T) protocol.ServerDiskResult {
	t.Helper()
	measuring := "server.disk: " + disk.ErrMeasuring.Error()
	for deadline := time.Now().Add(30 * time.Second); ; {
		var got protocol.ServerDiskResult
		err := e.ctrl.Call(protocol.MethodServerDisk, nil, &got)
		if err == nil {
			return got
		}
		var perr *protocol.Error
		if !errors.As(err, &perr) || perr.Message != measuring || time.Now().After(deadline) {
			t.Fatalf("server.disk: %v", err)
		}
	}
}

func (e *pressureEnv) run(t *testing.T, runID string) protocol.Run {
	t.Helper()
	var got protocol.RunResult
	if err := e.ctrl.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: runID}, &got); err != nil {
		t.Fatalf("run.get: %v", err)
	}
	return got.Run
}

// waitRun polls run.get for up to two minutes until done accepts the run,
// whose state want names.
func (e *pressureEnv) waitRun(t *testing.T, runID, want string, done func(protocol.Run) bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	var last protocol.Run
	for time.Now().Before(deadline) {
		if last = e.run(t, runID); done(last) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("run %s stayed %q with sandbox %+v, want %s", runID, last.Status, last.Sandbox, want)
}

func (e *pressureEnv) waitStatus(t *testing.T, runID string, want domain.RunStatus) {
	t.Helper()
	e.waitRun(t, runID, string(want), func(r protocol.Run) bool { return r.Status == string(want) })
}

// waitEnded waits for run's end to finish: its status written and its
// sandbox removed.
func (e *pressureEnv) waitEnded(t *testing.T, runID string) {
	t.Helper()
	e.waitRun(t, runID, "ended with no sandbox", func(r protocol.Run) bool {
		return domain.RunStatus(r.Status).Terminal() && r.Sandbox != nil && r.Sandbox.State == protocol.SandboxNone
	})
}

// waitCheckoutsReclaimed waits for a session's end to remove its checkout,
// which it does after the session's status is written.
func (e *pressureEnv) waitCheckoutsReclaimed(t *testing.T, runID string) {
	t.Helper()
	path := filepath.Join(e.dataDir, "checkouts", runID)
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("checkout %s was never removed after its session ended", path)
}
