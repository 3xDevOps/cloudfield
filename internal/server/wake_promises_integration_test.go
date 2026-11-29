//go:build integration

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/github"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/watch"
)

// inboxPrompt is in every prompt that tells an agent it has mail.
const inboxPrompt = "unacknowledged inbox item"

// stagedPR is a pull request source whose pull requests have one running
// check until pass, and are open until merge.
type stagedPR struct {
	pullRequest
	mu             sync.Mutex
	passed, merged map[int]bool
}

func (p *stagedPR) pass(n int)  { p.set(&p.passed, n) }
func (p *stagedPR) merge(n int) { p.set(&p.merged, n) }

func (p *stagedPR) set(m *map[int]bool, n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if *m == nil {
		*m = map[int]bool{}
	}
	(*m)[n] = true
}

func (p *stagedPR) Snapshot(_ context.Context, _ domain.MemberID, repo string, number int, _, _ bool) (github.Snapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	at := time.Now()
	run := github.CheckRun{ID: 1, Name: "test", Status: "in_progress", SuiteID: 9, App: "GitHub Actions"}
	if p.passed[number] {
		run.Status, run.Conclusion, run.CompletedAt = "completed", "success", &at
	}
	snap := github.Snapshot{Repo: repo, Number: number, State: "open", HeadSHA: "1111111111111111111111111111111111111111",
		URL: "https://github.com/acme/app/pull/7", CheckRuns: []github.CheckRun{run}}
	if p.merged[number] {
		snap.State, snap.MergedAt, snap.ClosedAt = "closed", &at, &at
	}
	return snap, nil
}

func (p *stagedPR) use(srv *Server) {
	for _, n := range srv.services {
		if w, ok := n.svc.(*watch.Service); ok {
			w.UsePRSource(p)
		}
	}
}

// pressedDocker is the Docker runtime on a host that, while short, has no
// available memory.
type pressedDocker struct {
	*runtime.Docker
	short atomic.Bool
}

func (d *pressedDocker) Capacity(ctx context.Context) (runtime.HostCapacity, error) {
	capacity, err := d.Docker.Capacity(ctx)
	if d.short.Load() {
		capacity.MemoryAvailableBytes = 0
	}
	return capacity, err
}

// sleeper is a real Enhanced Claude Code session that reported waiting
// --until spec and fell asleep with the condition pending.
type sleeper struct {
	*realAgentRun
	t    *testing.T
	spec string
}

func (r *realAgents) sleeper(ctx context.Context, t *testing.T, marker, spec string) *sleeper {
	t.Helper()
	a := &realAgentRun{srv: r.srv, ctrl: r.ctrl, model: r.model, workspace: string(r.e.ws.ID), agent: "claude", mode: domain.LaunchACP, marker: marker}
	r.model.script(marker, step{command: coordtransport.CLIPath + " report --outcome waiting --for ci --until '" + spec + "' --summary '" + marker + "'"})
	r.launch(t, a, tagged(marker)+" do the scripted step.")
	s := &sleeper{realAgentRun: a, t: t, spec: spec}
	s.until(ctx, 3*time.Minute, "the session asleep with its condition pending", func(run protocol.Run) bool {
		return run.AsleepSince != nil && len(run.WaitConditions) == 1 && run.WaitConditions[0].State == protocol.WaitPending
	})
	return s
}

func (s *sleeper) until(ctx context.Context, limit time.Duration, what string, ok func(protocol.Run) bool) protocol.Run {
	s.t.Helper()
	deadline := time.Now().Add(limit)
	for {
		r := s.get(s.t)
		if ok(r) {
			return r
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			s.t.Fatalf("%s: timed out after %s waiting for %s; a person sees: %s\nsession items:\n%s", s.marker, limit, what, seen(r), s.items(s.t, 12))
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func (s *sleeper) prompts() int {
	s.t.Helper()
	return countPrompts(s.t, s.srv.srv, domain.RunID(s.run.ID), inboxPrompt)
}

// woken checks the session after its wake: prompted once, with the one
// inbox message saying what resolved.
func (s *sleeper) woken(ctx context.Context, outcome string) {
	s.t.Helper()
	run := domain.RunID(s.run.ID)
	quiesce(ctx, s.t, s.srv.srv, run)
	if n := s.prompts(); n != 1 {
		s.t.Errorf("%s was prompted for its inbox %d times, want once\nsession items:\n%s", s.marker, n, s.items(s.t, 30))
	}
	r := s.get(s.t)
	if w := r.WaitConditions; len(w) != 1 || w[0].State != protocol.WaitResolved || w[0].DeliveredAt == "" {
		s.t.Errorf("%s wait_conditions = %+v, want resolved and delivered", s.marker, w)
	}
	page, err := s.srv.srv.Store().ListRunMessages(ctx, store.RunMessageFilter{WorkspaceID: domain.WorkspaceID(s.workspace), RunID: run, Limit: 10})
	if err != nil {
		s.t.Fatal(err)
	}
	if want := s.spec + " resolved: " + outcome; len(page.Items) != 1 || !strings.Contains(page.Items[0].Body, want) {
		s.t.Errorf("%s inbox = %d messages, want one saying %q", s.marker, len(page.Items), want)
	}
}

// seen is what run.get tells a person about a session's wait and wake.
func seen(r protocol.Run) string {
	raw, _ := json.Marshal(map[string]any{
		"status": r.Status, "activity": r.Activity, "cause": r.Cause, "reason": r.Reason, "asleep": r.AsleepSince != nil,
		"waking": r.Waking, "wake_error": r.WakeError, "wait": r.Wait, "wait_conditions": r.WaitConditions,
	})
	return string(raw)
}

func sleepy(cfg *Config) { cfg.PollInterval, cfg.RunSleepAfter = time.Second, 5*time.Second }

// A Claude Code session reports waiting --until a pull request's checks,
// another until a pull request merges, and both fall asleep. When each
// condition resolves the server starts the session's container again and
// prompts it once, and its inbox says what resolved.
func TestIntegrationWaitWakesASleeper(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Minute)
	defer cancel()
	pr := &stagedPR{}
	r := startRealAgentsWith(ctx, t, sleepy, pr.use)
	onChecks := r.sleeper(ctx, t, "sleeper-checks", "pr:acme/app#7:checks")
	onMerge := r.sleeper(ctx, t, "sleeper-merged", "pr:acme/app#8:merged")

	resolved := time.Now()
	pr.pass(7)
	pr.merge(8)
	for s, outcome := range map[*sleeper]string{onChecks: "passed", onMerge: "merged"} {
		s.until(ctx, 4*time.Minute, "the wake's prompt", func(protocol.Run) bool { return s.prompts() > 0 })
		t.Logf("%s was prompted within %s of its condition resolving", s.marker, time.Since(resolved).Round(time.Second))
		s.woken(ctx, outcome)
	}
}

// The same wait resolves while the host has no memory to start the sleeping
// session's container, so the wake is refused. Once memory is back the
// session is woken, once, without anyone asking.
func TestIntegrationRefusedWakeIsKept(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Minute)
	defer cancel()
	pr, rt := &stagedPR{}, &pressedDocker{}
	r := startRealAgentsWith(ctx, t, func(cfg *Config) {
		sleepy(cfg)
		rt.Docker = cfg.Runtime.(*runtime.Docker)
		cfg.Runtime = rt
	}, pr.use)
	s := r.sleeper(ctx, t, "sleeper-refused", "pr:acme/app#7:checks")

	rt.short.Store(true)
	pr.pass(7)
	refused := s.until(ctx, 4*time.Minute, "the refused wake", func(run protocol.Run) bool { return run.WakeError != "" })
	if !strings.Contains(refused.WakeError, scheduler.ErrMemoryPressure.Error()) || refused.AsleepSince == nil {
		t.Fatalf("want the session asleep and its wake refused for memory; a person sees: %s", seen(refused))
	}
	t.Logf("when the wake is first refused a person sees: %s", seen(refused))

	// Longer than the 30 seconds between the server's own retries.
	time.Sleep(45 * time.Second)
	still := s.get(t)
	if still.AsleepSince == nil || s.prompts() != 0 {
		t.Fatalf("with no memory the session was prompted %d times, want it asleep and unprompted; a person sees: %s", s.prompts(), seen(still))
	}
	t.Logf("45s into the refusal a person sees: %s", seen(still))

	room := time.Now()
	rt.short.Store(false)
	s.until(ctx, 3*time.Minute, "the wake's prompt once memory is back", func(protocol.Run) bool { return s.prompts() > 0 })
	t.Logf("the session was prompted %s after memory came back", time.Since(room).Round(time.Second))
	s.woken(ctx, "passed")
}

// A plain message to a session whose turn ended with background work still
// running starts a turn: nothing the stand-in agent left running holds it
// back.
func TestIntegrationMessageAfterTurnEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	s := startEnhancedServerWith(ctx, t, func(cfg *Config) {
		// Claude Code's profile, for its background tasks.
		cfg.Harnesses["claude"] = cfg.Harnesses["fake"]
	}, nil)
	defer s.stop(t)
	ada, err := s.srv.Store().GetMemberByTailnetLogin(ctx, "ada@example.com")
	if err != nil {
		t.Fatal(err)
	}

	for _, leftRunning := range []string{acpmock.PromptHold, acpmock.PromptDevServer, acpmock.PromptBackgroundAgents} {
		run := launchEnhanced(t, s, "claude", leftRunning)
		waitTurns(ctx, t, s.srv, run, 1)
		inject, _ := json.Marshal(protocol.RunInjectParams{RunID: string(run), Message: "say pong", IdempotencyKey: "pong-1"})
		var posted protocol.RunRoomPostResult
		if status := postJSON(t, s.web+"/api/v1/run.inject", string(inject), &posted); status != http.StatusOK {
			t.Fatalf("%q: run.inject status %d %+v", leftRunning, status, posted)
		}
		t.Logf("%q: the message's receipt is %q, outcome %q", leftRunning, posted.Receipt, posted.Outcome)
		deadline := time.Now().Add(time.Minute)
		for !strings.Contains(assistantText(history(t, s.srv, run)), "pong") {
			if time.Now().After(deadline) {
				t.Errorf("%q: the message was not answered within a minute; the session's last items: %s", leftRunning, lastItems(t, s.srv, run, 6))
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if err := s.srv.sched.Kill(ctx, run, ada.ID); err != nil {
			t.Fatalf("kill %s: %v", run, err)
		}
		waitDestroyed(ctx, t, s.srv, run)
	}
}

func launchEnhanced(t *testing.T, s *enhancedServer, harness, task string) domain.RunID {
	t.Helper()
	var raw json.RawMessage
	params, _ := json.Marshal(protocol.RunLaunchParams{WorkspaceID: string(s.ws.ID), Task: task, Harness: harness, Mode: string(domain.LaunchACP)})
	if status := postJSON(t, s.web+"/api/v1/run.launch", string(params), &raw); status != http.StatusOK {
		t.Fatalf("run.launch status %d: %s", status, raw)
	}
	var launched protocol.RunResult
	if err := json.Unmarshal(raw, &launched); err != nil {
		t.Fatal(err)
	}
	return domain.RunID(launched.Run.ID)
}

func history(t *testing.T, srv *Server, run domain.RunID) []acphost.Item {
	t.Helper()
	page, err := srv.sched.ACPHistory(run, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return page.Items
}

func lastItems(t *testing.T, srv *Server, run domain.RunID, n int) string {
	t.Helper()
	items := history(t, srv, run)
	if len(items) > n {
		items = items[len(items)-n:]
	}
	raw, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
