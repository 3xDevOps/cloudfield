//go:build integration

package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// multiAgentScript is the multi-member fake agent, committed to the seed
// repo and dispatched on the prefix of the task the run was launched with -
// the server appends its co-author rule to the prompt: "collab" echoes two
// injected lines before committing a result, "crash" leaves partial work
// behind and dies. The e2eRuntime fallback registers the
// same behaviours per task key.
const multiAgentScript = `sleep 1
echo agent-ready
case "$1" in
collab*)
  read first
  echo "got:$first"
  read second
  echo "got:$second"
  printf 'collab done\n' > result.txt
  ;;
crash*)
  printf 'half-finished\n' > partial.txt
  echo 'crash: database unreachable' >&2
  exit 3
  ;;
esac
`

// stubWhoIs is the tailnet identity seam for the E2E suite: whatever it is
// set to is who the server believes the next connections come from. CI
// needs no real tailnet.
type stubWhoIs struct {
	mu  sync.Mutex
	id  sshd.WhoIsIdentity
	err error
}

func (s *stubWhoIs) set(id sshd.WhoIsIdentity, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.id, s.err = id, err
}

func (s *stubWhoIs) WhoIs(context.Context, string) (sshd.WhoIsIdentity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id, s.err
}

// TestIntegrationMultiMember is the multi-member scenario: three simulated
// clients on one wired server. An unknown tailnet login is refused, Ada
// and Bo sign in by the tailnet logins bound to them, and Cam, a GitHub
// member, connects with their device key while WhoIs is down, after an
// invite code is refused - which also proves the auth fallback (devices
// connect, tailnet-only members are refused with the banner). The workspace
// is administered over the control channel, then the members collaborate
// through the fake agent: Cam steers Bo's run, Bo hands it off to Cam, the
// budget cap refuses a launch until Ada overrides it, and a crashing agent
// lands failed with its partial work committed as wip.
func TestIntegrationMultiMember(t *testing.T) {
	requireBinary(t, "git")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	rt, _, verifyNoLeaks := pickRuntime(t)
	if e2e, ok := rt.(*e2eRuntime); ok {
		registerMultiMemberScripts(e2e)
	}
	t.Setenv("CLOUDFIELD_FAKE_AGENT", "sh /workspace/agent.sh {task}")

	whois := &stubWhoIs{}
	whois.set(sshd.WhoIsIdentity{Login: "ada@example.com", NodeID: "node-ada"}, nil)
	dataDir := filepath.Join(t.TempDir(), "data")
	srv, err := New(ctx, Config{
		DataDir: dataDir, Addr: "127.0.0.1:0", Runtime: rt,
		WhoIs: whois,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	runDone := make(chan error, 1)
	runCtx, stopServer := context.WithCancel(ctx)
	defer stopServer()
	go func() { runDone <- srv.Run(runCtx) }()
	addr := waitSSHAddr(t, srv)

	sub, err := srv.Bus().Subscribe(ctx, events.SubscribeOptions{Buffer: 4096})
	if err != nil {
		t.Fatalf("subscribe bus: %v", err)
	}
	defer func() { _ = sub.Close() }()
	var seen []events.Event

	// A tailnet login no member holds admits nobody, not even on a server
	// this fresh: the banner names the way in.
	var notMember strings.Builder
	if c, derr := dialNoAuth(addr, "ada", &notMember); derr == nil {
		_ = c.Close()
		t.Fatal("an unknown tailnet login signed in")
	}
	if !strings.Contains(notMember.String(), "the tailnet login ada@example.com is not a member of this server") {
		t.Fatalf("unknown tailnet login refusal = %q, want the way in", notMember.String())
	}

	// Ada and Bo set up on the tailnet before GitHub sign-in: their tailnet
	// logins keep signing them in, with no key exchange at all.
	for _, m := range []*domain.Member{
		{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#e6194b", Role: domain.RoleSuperAdmin},
		{DisplayName: "Bo", TailnetLogin: "bo@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator},
	} {
		if createMemberErr := srv.db.CreateMember(ctx, m); createMemberErr != nil {
			t.Fatal(createMemberErr)
		}
	}
	adaClient, err := dialNoAuth(addr, "ada", nil)
	if err != nil {
		t.Fatalf("ada tailnet dial: %v", err)
	}
	t.Cleanup(func() { _ = adaClient.Close() })
	adaCtrl := openControl(t, adaClient)
	if ada := memberInfo(t, adaCtrl); ada.Role != string(domain.RoleSuperAdmin) {
		t.Fatalf("ada = %+v, want the super admin", ada)
	}
	whois.set(sshd.WhoIsIdentity{Login: "bo@example.com", NodeID: "node-bo"}, nil)
	boClient, err := dialNoAuth(addr, "bo", nil)
	if err != nil {
		t.Fatalf("bo tailnet dial: %v", err)
	}
	t.Cleanup(func() { _ = boClient.Close() })
	boCtrl := openControl(t, boClient)
	bo := memberInfo(t, boCtrl)

	// Cam: a GitHub member on a device, driven while WhoIs is unavailable
	// so the same dials prove the degradation contract - devices connect,
	// tailnet-only members are refused with the banner. An invite code, as
	// an older client still offers one, signs nobody in.
	whois.set(sshd.WhoIsIdentity{}, errors.New("tailscaled unreachable"))
	camPath, camSigner := writeClientKey(t)
	var refused strings.Builder
	if c, derr := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            "invite:" + strings.Repeat("ab", 16) + ":Cam",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(camSigner)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		BannerCallback:  func(m string) error { refused.WriteString(m); return nil },
		Timeout:         10 * time.Second,
	}); derr == nil {
		_ = c.Close()
		t.Fatal("an invite code signed in")
	}
	if !strings.Contains(refused.String(), "this server signs people in with GitHub") {
		t.Fatalf("invite code refusal = %q, want the way in", refused.String())
	}
	if gitHubMemberErr := storetest.GitHubMember(ctx, srv.db, &domain.Member{DisplayName: "Cam", Color: "#f58231", Role: domain.RoleCollaborator},
		camSigner.PublicKey()); gitHubMemberErr != nil {
		t.Fatal(gitHubMemberErr)
	}
	camClient := dialSSH(t, addr, camSigner)
	camCtrl := openControl(t, camClient)
	cam := memberInfo(t, camCtrl)
	if cam.Role != string(domain.RoleCollaborator) || cam.DisplayName != "Cam" {
		t.Fatalf("invited member = %+v, want collaborator Cam", cam)
	}
	var banner strings.Builder
	if c, derr := dialNoAuth(addr, "bo", &banner); derr == nil {
		_ = c.Close()
		t.Fatal("tailnet-only member connected while WhoIs is down")
	}
	if !strings.Contains(banner.String(), "tailnet identity unavailable") {
		t.Fatalf("fallback banner = %q, want the whois-failure explanation", banner.String())
	}

	// The working workspace is administered remotely, over the control
	// channel: Ada registers it, base branch and all.
	var addedWS protocol.WorkspaceAddResult
	if callErr := adaCtrl.Call(protocol.MethodWorkspaceAdd, protocol.WorkspaceAddParams{
		Name:        "team",
		Environment: protocol.WorkspaceEnvironment{},
	}, &addedWS); callErr != nil {
		t.Fatalf("workspace.add: %v", callErr)
	}
	wsID := addedWS.Workspace.ID
	if callErr := adaCtrl.Call(protocol.MethodWorkspaceAccessGrant, protocol.WorkspaceAccessGrantParams{
		WorkspaceID: wsID, MemberIDs: []string{bo.ID, cam.ID},
	}, nil); callErr != nil {
		t.Fatalf("workspace.access.grant: %v", callErr)
	}

	// Cam seeds the base branch over the SSH git transport with their key.
	seedDir := t.TempDir()
	repoURL := fmt.Sprintf("ssh://cloudfield@%s/%s.git", addr, addedWS.Workspace.ID)
	gitEnv := append(os.Environ(),
		"GIT_SSH_COMMAND=ssh -i "+camPath+
			" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes")
	runGit(t, seedDir, gitEnv, "init", "-q", "-b", "main")
	runGit(t, seedDir, gitEnv, "config", "user.name", "Cam")
	runGit(t, seedDir, gitEnv, "config", "user.email", "cam@localhost")
	runGit(t, seedDir, gitEnv, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(seedDir, "agent.sh"), multiAgentScript)
	runGit(t, seedDir, gitEnv, "add", "-A")
	runGit(t, seedDir, gitEnv, "commit", "-q", "-m", "seed")
	runGit(t, seedDir, gitEnv, "push", "-q", repoURL, "main")

	// Each member records the identity their commits are authored as.
	for _, who := range []struct {
		ctrl        *protocol.Client
		name, email string
	}{
		{boCtrl, "Bo Ito", "bo@example.com"},
		{camCtrl, "Cam Diaz", "cam@example.com"},
	} {
		var set protocol.MemberGitResult
		if callErr := who.ctrl.Call(protocol.MethodMemberGit, protocol.MemberGitParams{
			Name: who.name, Email: who.email,
		}, &set); callErr != nil {
			t.Fatalf("member.git for %s: %v", who.name, callErr)
		}
		if set.Member.GitName != who.name || set.Member.GitEmail != who.email {
			t.Fatalf("member.git result = %+v, want %s <%s>", set.Member, who.name, who.email)
		}
	}

	// Bo launches; the run shows on Cam's board; Cam watches the terminal
	// and steers Bo's run - collaborators steer each other by default.
	var launched protocol.RunResult
	if callErr := boCtrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: wsID, Task: "collab", Harness: "fake",
		Mode: string(domain.LaunchTUI),
	}, &launched); callErr != nil {
		t.Fatalf("bo run.launch: %v", callErr)
	}
	collab := launched.Run
	var board protocol.RunListResult
	if callErr := camCtrl.Call(protocol.MethodRunList, protocol.RunListParams{WorkspaceID: wsID}, &board); callErr != nil {
		t.Fatalf("cam run.list: %v", callErr)
	}
	if len(board.Runs) != 1 || board.Runs[0].ID != collab.ID {
		t.Fatalf("cam's board = %+v, want bo's run", board.Runs)
	}
	camAtt := openAttach(t, camClient, collab.ID)
	camAtt.waitOutput(t, "agent-ready")
	if callErr := camCtrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
		RunID: collab.ID, Message: "steer-from-cam", IdempotencyKey: "multimember-cam-steer",
	}, nil); callErr != nil {
		t.Fatalf("cam run.inject into bo's run: %v", callErr)
	}
	camAtt.waitOutput(t, "got:steer-from-cam")
	if !strings.Contains(camAtt.output(), "Cam injects") {
		t.Errorf("inject banner not attributed to Cam: %q", camAtt.output())
	}
	waitEvent(t, sub, &seen, "cam's steer entry", func(e events.Event) bool {
		p, ok := e.Payload.(events.TimelinePayload)
		return ok && string(e.RunID) == collab.ID && e.ActorID == domain.MemberID(cam.ID) &&
			p.Kind == events.TimelineSteer && p.Message == "steer-from-cam"
	})

	// Presence: Bo heartbeats, Cam holds the attach; the roster reports
	// Bo online and Cam watching the run.
	if callErr := boCtrl.Call(protocol.MethodPresenceHeartbeat, protocol.PresenceHeartbeatParams{WorkspaceID: wsID}, nil); callErr != nil {
		t.Fatalf("presence.heartbeat: %v", callErr)
	}
	waitRoster(t, adaCtrl, wsID, func(entries []protocol.PresenceEntry) bool {
		var boOnline, camWatching bool
		for _, e := range entries {
			boOnline = boOnline || e.MemberID == bo.ID
			camWatching = camWatching || (e.MemberID == cam.ID && e.State == "watching")
		}
		return boOnline && camWatching
	})

	// Handoff: Bo transfers the run to Cam; ownership and the attributed
	// timeline entry both land.
	if callErr := boCtrl.Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{
		RunID: collab.ID, ToMemberID: cam.ID,
	}, nil); callErr != nil {
		t.Fatalf("run.handoff: %v", callErr)
	}
	var after protocol.RunResult
	if callErr := adaCtrl.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: collab.ID}, &after); callErr != nil {
		t.Fatalf("run.get after handoff: %v", callErr)
	}
	if after.Run.MemberID != cam.ID {
		t.Fatalf("run owner after handoff = %s, want %s", after.Run.MemberID, cam.ID)
	}
	// Ownership changes fence the previous controller generation even when
	// the incoming owner held it. Reattach under the new generation before
	// observing further steering.
	camAtt = waitAttach(t, camClient, collab.ID)
	handoff := waitEvent(t, sub, &seen, "handoff entry", func(e events.Event) bool {
		p, ok := e.Payload.(events.TimelinePayload)
		return ok && string(e.RunID) == collab.ID && e.ActorID == domain.MemberID(bo.ID) &&
			p.Kind == events.TimelineHandoff && p.Message == cam.ID
	})
	// The credit follows the transfer that caused it. Stamped the other way
	// round the feed would say Bo was credited before anyone could see why.
	credit := waitEvent(t, sub, &seen, "co-author entry", func(e events.Event) bool {
		p, ok := e.Payload.(events.TimelinePayload)
		return ok && string(e.RunID) == collab.ID && e.ActorID == domain.MemberID(bo.ID) &&
			p.Kind == events.TimelineCoAuthor
	})
	if credit.Seq <= handoff.Seq {
		t.Fatalf("co-author entry is seq %d, want it after the handoff at seq %d", credit.Seq, handoff.Seq)
	}
	// Giving a run away is itself the credit: Bo has not steered since the
	// handoff, so this is the transfer's line and not a steer's.
	steerers, err := srv.Store().ListRunSteerers(ctx, domain.RunID(collab.ID))
	if err != nil {
		t.Fatalf("list run steerers after handoff: %v", err)
	}
	credited := make([]string, 0, len(steerers))
	for _, m := range steerers {
		credited = append(credited, string(m.ID))
	}
	if !slices.Contains(credited, bo.ID) {
		t.Fatalf("steerers after handoff = %v, want the outgoing owner %s credited", credited, bo.ID)
	}

	// Budget cap: Ada caps the workspace, the adapter meters the running run
	// past it, and the next launch is refused before the scheduler is
	// asked - while the running run is untouched. Ada's override admits
	// the next launch.
	if err := adaCtrl.Call(protocol.MethodBudgetSet, protocol.BudgetSetParams{
		WorkspaceID: wsID, LimitUSD: 1,
	}, nil); err != nil {
		t.Fatalf("budget.set: %v", err)
	}
	if _, err := srv.Bus().Publish(ctx, events.Event{
		WorkspaceID: domain.WorkspaceID(wsID),
		RunID:       domain.RunID(collab.ID),
		Payload:     events.RunCostPayload{InputTokens: 40000, OutputTokens: 2000, CostUSD: 1.25, Metered: true},
	}); err != nil {
		t.Fatalf("publish run cost: %v", err)
	}
	waitBudgetState(t, adaCtrl, wsID, string(events.BudgetExceeded))
	launchErr := boCtrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: wsID, Task: "blocked", Harness: "fake",
	}, nil)
	if launchErr == nil || !strings.Contains(launchErr.Error(), "workspace budget exceeded") {
		t.Fatalf("launch past the cap = %v, want the budget refusal", launchErr)
	}
	if err := adaCtrl.Call(protocol.MethodBudgetSet, protocol.BudgetSetParams{
		WorkspaceID: wsID, LimitUSD: 1, Override: true,
	}, nil); err != nil {
		t.Fatalf("budget.set override: %v", err)
	}

	// The admitted run crashes: the run lands failed with the exit code and
	// its last output line in the reason and its partial work committed as wip (the failure
	// table's agent-crash row).
	var crashed protocol.RunResult
	if err := boCtrl.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: wsID, Task: "crash", Harness: "fake",
		Mode: string(domain.LaunchHeadless),
	}, &crashed); err != nil {
		t.Fatalf("run.launch under override: %v", err)
	}
	ev := waitEvent(t, sub, &seen, "crash run failed", func(e events.Event) bool {
		p, ok := e.Payload.(events.RunStatusPayload)
		return ok && string(e.RunID) == crashed.Run.ID && p.To == domain.RunFailed
	})
	if p := ev.Payload.(events.RunStatusPayload); p.Reason != "agent exited 3: crash: database unreachable" {
		t.Fatalf("failed reason = %q", p.Reason)
	}
	var pull protocol.RunPullResult
	if err := boCtrl.Call(protocol.MethodRunPull, protocol.RunIDParams{RunID: crashed.Run.ID}, &pull); err != nil {
		t.Fatalf("run.pull crashed run: %v", err)
	}
	runGit(t, seedDir, gitEnv, "fetch", "-q", repoURL, pull.Branch)
	if got := runGit(t, seedDir, gitEnv, "show", "FETCH_HEAD:partial.txt"); got != "half-finished\n" {
		t.Fatalf("partial.txt at wip tip = %q", got)
	}
	if got := strings.TrimSpace(runGit(t, seedDir, gitEnv, "log", "-1", "--format=%s", "FETCH_HEAD")); got != "wip: crash" {
		t.Fatalf("crashed branch tip subject = %q", got)
	}

	// Bo steers the run they handed away - still allowed as a
	// collaborator - and the collab agent finishes its turn.
	if err := boCtrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
		RunID: collab.ID, Message: "done", IdempotencyKey: "multimember-bo-done",
	}, nil); err != nil {
		t.Fatalf("bo run.inject after handoff: %v", err)
	}
	camAtt.waitOutput(t, "got:done")
	// TUI clean exit enters the reusable login shell; prove it remains
	// usable before explicitly closing the run. Cam holds control and
	// types there: a message would wait for the agent.
	camAtt.waitOutput(t, "[cloudfield] the agent exited with code 0")
	if _, err := camAtt.stdin.Write([]byte("printf 'multimember-login-shell-%s\\n' ready\n")); err != nil {
		t.Fatalf("type the login-shell probe: %v", err)
	}
	camAtt.waitOutput(t, "multimember-login-shell-ready")
	var active protocol.RunResult
	if err := adaCtrl.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: collab.ID}, &active); err != nil {
		t.Fatalf("run.get after harness exit: %v", err)
	}
	if domain.RunStatus(active.Run.Status).Terminal() {
		t.Fatalf("collab run status after the agent's exit = %q, want it open", active.Run.Status)
	}
	var closed protocol.RunResult
	if err := adaCtrl.Call(protocol.MethodRunClose, protocol.RunCloseParams{
		RunID: collab.ID, Outcome: string(domain.RunMerged),
	}, &closed); err != nil {
		t.Fatalf("run.close collab: %v", err)
	}
	if closed.Run.Status != string(domain.RunMerged) {
		t.Fatalf("closed collab status = %q, want merged", closed.Run.Status)
	}
	camAtt.close()
	waitEvent(t, sub, &seen, "collab run merged", func(e events.Event) bool {
		p, ok := e.Payload.(events.RunStatusPayload)
		return ok && string(e.RunID) == collab.ID && p.To == domain.RunMerged
	})

	// The finished branch credits everyone: authored as Cam, who owns the
	// run after the handoff, committed by Cloudfield, and co-authored by Bo,
	// who steered it. Cam steered it too, but authors are not their own
	// co-authors.
	var collabPull protocol.RunPullResult
	if err := camCtrl.Call(protocol.MethodRunPull, protocol.RunIDParams{RunID: collab.ID}, &collabPull); err != nil {
		t.Fatalf("run.pull collab run: %v", err)
	}
	runGit(t, seedDir, gitEnv, "fetch", "-q", repoURL, collabPull.Branch)
	if got := strings.TrimSpace(runGit(t, seedDir, gitEnv, "log", "-1", "--format=%an <%ae>", "FETCH_HEAD")); got != "Cam Diaz <cam@example.com>" {
		t.Errorf("collab tip author = %q, want the run owner", got)
	}
	if got := strings.TrimSpace(runGit(t, seedDir, gitEnv, "log", "-1", "--format=%cn <%ce>", "FETCH_HEAD")); got != "Cloudfield <cloudfield@localhost>" {
		t.Errorf("collab tip committer = %q, want Cloudfield", got)
	}
	trailers := strings.TrimSpace(runGit(t, seedDir, gitEnv, "log", "-1",
		"--format=%(trailers:key=Co-authored-by,valueonly)", "FETCH_HEAD"))
	if trailers != "Bo Ito <bo@example.com>" {
		t.Errorf("collab tip co-authors = %q, want only Bo", trailers)
	}

	stopServer()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("server.Run: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("server did not shut down")
	}
	verifyNoLeaks(t)
}

// registerMultiMemberScripts mirrors multiAgentScript on the in-process
// runtime, keyed by task.
func registerMultiMemberScripts(rt *e2eRuntime) {
	rt.script("collab", func(c *e2eContainer) {
		for range 2 {
			line, ok := c.readStdinLine()
			if !ok {
				return
			}
			c.output("got:" + line + "\r\n")
		}
		_ = os.WriteFile(filepath.Join(c.spec.WorktreeHostPath, "result.txt"), []byte("collab done\n"), 0o644)
		c.output("[cloudfield] the agent exited with code 0\r\n")
		for {
			line, ok := c.readStdinLine()
			if !ok {
				return
			}
			if line == "printf 'multimember-login-shell-%s\\n' ready" {
				c.output("multimember-login-shell-ready\r\n")
			}
		}
	})
	rt.script("crash", func(c *e2eContainer) {
		_ = os.WriteFile(filepath.Join(c.spec.WorktreeHostPath, "partial.txt"), []byte("half-finished\n"), 0o644)
		c.exitNow(3)
	})
}

// dialNoAuth dials with no auth methods at all - the pure tailnet client
// shape - capturing any auth banner when banner is non-nil.
func dialNoAuth(addr, user string, banner *strings.Builder) (*ssh.Client, error) {
	cfg := &ssh.ClientConfig{
		User:            user,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         10 * time.Second,
	}
	if banner != nil {
		cfg.BannerCallback = func(message string) error {
			banner.WriteString(message)
			return nil
		}
	}
	return ssh.Dial("tcp", addr, cfg)
}

// memberInfo is the caller's own member row, per server.info.
func memberInfo(t *testing.T, ctrl *protocol.Client) protocol.Member {
	t.Helper()
	var info protocol.ServerInfoResult
	if err := ctrl.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
		t.Fatalf("server.info: %v", err)
	}
	return info.Member
}

// waitRoster polls presence.roster until ok accepts the entries; the
// roster is fed asynchronously from the bus.
func waitRoster(t *testing.T, ctrl *protocol.Client, workspace string, ok func([]protocol.PresenceEntry) bool) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	var last protocol.PresenceRosterResult
	for time.Now().Before(deadline) {
		last = protocol.PresenceRosterResult{}
		if err := ctrl.Call(protocol.MethodPresenceRoster, protocol.PresenceRosterParams{WorkspaceID: workspace}, &last); err != nil {
			t.Fatalf("presence.roster: %v", err)
		}
		if ok(last.Members) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("roster never settled; last = %+v", last.Members)
}

// waitBudgetState polls budget.get until the workspace reaches state;
// spend is folded in asynchronously from the bus.
func waitBudgetState(t *testing.T, ctrl *protocol.Client, workspace, state string) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	var last protocol.BudgetResult
	for time.Now().Before(deadline) {
		last = protocol.BudgetResult{}
		if err := ctrl.Call(protocol.MethodBudgetGet, protocol.BudgetGetParams{WorkspaceID: workspace}, &last); err != nil {
			t.Fatalf("budget.get: %v", err)
		}
		if last.State == state {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("budget never reached %q; last = %+v", state, last)
}
