//go:build integration

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/watch"
)

// inboxPrompt is in every prompt that tells an agent it has mail.
const inboxPrompt = "unacknowledged inbox item"

// wakeSweep is how often these servers retry a wake a session is owed, in
// place of 30 seconds, and wakeQuiet five of those retries. waitPoll is how
// often they read a pull request, in place of a minute.
const (
	wakeSweep = 2 * time.Second
	wakeQuiet = 5 * wakeSweep
	waitPoll  = 4 * time.Second
)

// wakeRefused outlasts the retries a refused wake gets on its own, 1, 2, 4
// and 8 seconds apart (coord's enhancedWakeRetries), so that only the
// periodic retry is left to land it.
const wakeRefused = 20 * time.Second

// wakeLimit covers the three minutes a wake may take.
const wakeLimit = 4 * time.Minute

// stagedPR is a pull request source whose pull requests, named
// "<owner>/<repo>#<n>", have one running check until pass, and are open
// until merge.
type stagedPR struct {
	pullRequest
	mu             sync.Mutex
	passed, merged map[string]bool
}

func (p *stagedPR) pass(pr string)  { p.set(&p.passed, pr) }
func (p *stagedPR) merge(pr string) { p.set(&p.merged, pr) }

func (p *stagedPR) set(m *map[string]bool, pr string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if *m == nil {
		*m = map[string]bool{}
	}
	(*m)[pr] = true
}

func (p *stagedPR) Snapshot(_ context.Context, _ domain.MemberID, repo string, number int, _, _ bool) (github.Snapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pr, at := fmt.Sprintf("%s#%d", repo, number), time.Now()
	run := github.CheckRun{ID: 1, Name: "test", Status: "in_progress", SuiteID: 9, App: "GitHub Actions"}
	if p.passed[pr] {
		run.Status, run.Conclusion, run.CompletedAt = "completed", "success", &at
	}
	snap := github.Snapshot{Repo: repo, Number: number, State: "open", HeadSHA: "1111111111111111111111111111111111111111",
		URL: fmt.Sprintf("https://github.com/%s/pull/%d", repo, number), CheckRuns: []github.CheckRun{run}}
	if p.merged[pr] {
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
	// since is when it fell asleep.
	since string
}

func (r *realAgents) sleeper(ctx context.Context, t *testing.T, marker, spec string) *sleeper {
	t.Helper()
	a := &realAgentRun{srv: r.srv, ctrl: r.ctrl, model: r.model, workspace: string(r.e.ws.ID), agent: "claude", mode: domain.LaunchACP, marker: marker}
	r.model.script(marker, step{command: coordtransport.CLIPath + " report --outcome waiting --for ci --until '" + spec + "' --summary '" + marker + "'"})
	r.launch(t, a, tagged(marker)+" do the scripted step.")
	s := &sleeper{realAgentRun: a, t: t, spec: spec}
	s.since = *s.until(ctx, 3*time.Minute, "the session asleep with its condition pending", func(run protocol.Run) bool {
		return run.AsleepSince != nil && s.pending(run)
	}).AsleepSince
	return s
}

func (s *sleeper) pending(run protocol.Run) bool {
	return len(run.WaitConditions) == 1 && run.WaitConditions[0].State == protocol.WaitPending
}

// undisturbed requires the session never to have woken since it fell
// asleep, with its condition pending and no prompt.
func (s *sleeper) undisturbed() {
	s.t.Helper()
	if run := s.get(s.t); run.AsleepSince == nil || *run.AsleepSince != s.since || run.Waking || !s.pending(run) || s.prompts() != 0 {
		s.t.Fatalf("%s was prompted %d times, want it asleep since %s and waiting; a person sees: %s", s.marker, s.prompts(), s.since, seen(run))
	}
}

// prompted reports whether a request of the agent's own turn carried the
// inbox prompt to the model.
func (s *sleeper) prompted() bool {
	for _, body := range s.model.bodies(tagged(s.marker)) {
		if strings.Contains(body, inboxPrompt) {
			return true
		}
	}
	return false
}

// once requires one start of the session's container and one inbox prompt,
// with the wake's message still unread: nothing took it from the agent.
func (s *sleeper) once(ctx context.Context) {
	s.t.Helper()
	page, err := s.srv.srv.sched.ACPHistory(domain.RunID(s.run.ID), 0, 0)
	if err != nil {
		s.t.Fatal(err)
	}
	wakes := 0
	for _, it := range page.Items {
		if it.Kind == acphost.KindNotice && it.Notice.Title == "Woke from sleep" {
			wakes++
		}
	}
	if n := s.prompts(); n != 1 || wakes != 1 {
		s.t.Errorf("%s was woken %d times and prompted for its inbox %d times, want once each\nsession items:\n%s", s.marker, wakes, n, s.items(s.t, 30))
	}
	unread, err := s.srv.srv.Store().(store.UnackedRunMessageIDsStore).ListUnackedRunMessageIDs(ctx, domain.RunID(s.run.ID), 10)
	if err != nil {
		s.t.Fatal(err)
	}
	if len(unread) != 1 {
		s.t.Errorf("%s has %d unread messages, want the wake's own, which this agent never reads", s.marker, len(unread))
	}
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

// woken waits for the wake to reach the model in the session's own
// conversation, lets the server's next retries pass with the wake's mail
// still unread, and then requires one prompt, an awake session and the one
// inbox message saying what resolved.
func (s *sleeper) woken(ctx context.Context, outcome string) {
	s.t.Helper()
	s.waitFor(ctx, s.t, "the agent's request carrying the wake", s.prompted)
	run := domain.RunID(s.run.ID)
	time.Sleep(wakeQuiet)
	// A retry that started the container again has finished before the count.
	s.until(ctx, wakeLimit, "no wake in flight", func(r protocol.Run) bool { return !r.Waking })
	// A session woken again and again never goes quiet.
	if n := s.prompts(); n != 1 {
		s.t.Fatalf("%s was prompted for its inbox %d times by one wake, want once\nsession items:\n%s", s.marker, n, s.items(s.t, 30))
	}
	quiet, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	quiesce(quiet, s.t, s.srv.srv, run)
	// The first wait began inside the wake's turn; retries pass with the
	// session quiet before the count.
	time.Sleep(wakeQuiet)
	s.until(ctx, wakeLimit, "no wake in flight", func(r protocol.Run) bool { return !r.Waking })
	quiesce(quiet, s.t, s.srv.srv, run)
	s.once(ctx)
	r := s.get(s.t)
	if r.WakeError != "" {
		s.t.Errorf("%s after its wake: wake_error %q", s.marker, r.WakeError)
	}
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
		"waking": r.Waking, "wake_error": r.WakeError, "wake_error_since": r.WakeErrorSince, "wait": r.Wait, "wait_conditions": r.WaitConditions,
	})
	return string(raw)
}

func sleepy(cfg *Config) {
	cfg.PollInterval, cfg.RunSleepAfter = time.Second, 5*time.Second
	cfg.WakeSweep, cfg.WaitPoll = wakeSweep, waitPoll
}

// A Claude Code session reports waiting --until a pull request's checks,
// another until another pull request merges, and both fall asleep. When the
// first condition resolves the server starts that session's container again
// and prompts it once, with an inbox message saying what resolved, and
// leaves the other asleep; the second follows when its own resolves.
func TestIntegrationWaitWakesASleeper(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	pr := &stagedPR{}
	r := startRealAgentsWith(ctx, t, sleepy, pr.use)
	onChecks := r.sleeper(ctx, t, "sleeper-checks", "pr:acme/app#7:checks")
	onMerge := r.sleeper(ctx, t, "sleeper-merged", "pr:acme/app#8:merged")

	onChecks.undisturbed()
	resolved := time.Now()
	pr.pass("acme/app#7")
	onChecks.until(ctx, wakeLimit, "the wake's prompt", func(protocol.Run) bool { return onChecks.prompts() > 0 })
	t.Logf("%s was prompted within %s of its condition resolving", onChecks.marker, time.Since(resolved).Round(time.Second))
	onChecks.woken(ctx, "passed")
	onMerge.undisturbed()

	resolved = time.Now()
	pr.merge("acme/app#8")
	onMerge.until(ctx, wakeLimit, "the wake's prompt", func(protocol.Run) bool { return onMerge.prompts() > 0 })
	t.Logf("%s was prompted within %s of its condition resolving", onMerge.marker, time.Since(resolved).Round(time.Second))
	onMerge.woken(ctx, "merged")
	onChecks.once(ctx)
}

// The same wait resolves while the host has no memory to start the sleeping
// session's container, so the wake is refused. Once memory is back the
// session is woken, once, without anyone asking.
func TestIntegrationRefusedWakeIsKept(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	pr, rt := &stagedPR{}, &pressedDocker{}
	r := startRealAgentsWith(ctx, t, func(cfg *Config) {
		sleepy(cfg)
		rt.Docker = cfg.Runtime.(*runtime.Docker)
		cfg.Runtime = rt
	}, pr.use)
	s := r.sleeper(ctx, t, "sleeper-refused", "pr:acme/app#7:checks")

	s.undisturbed()
	rt.short.Store(true)
	pr.pass("acme/app#7")
	refused := s.until(ctx, wakeLimit, "the refused wake", func(run protocol.Run) bool { return run.WakeError != "" })
	if !strings.Contains(refused.WakeError, scheduler.ErrMemoryPressure.Error()) || refused.AsleepSince == nil {
		t.Fatalf("want the session asleep and its wake refused for memory; a person sees: %s", seen(refused))
	}
	t.Logf("when the wake is first refused a person sees: %s", seen(refused))

	time.Sleep(wakeRefused)
	still := s.get(t)
	if still.AsleepSince == nil || *still.AsleepSince != s.since || s.prompts() != 0 {
		t.Fatalf("with no memory the session was prompted %d times, want it asleep and unprompted; a person sees: %s", s.prompts(), seen(still))
	}
	// What the wait row reads as "Written to the inbox; the session has not
	// started yet".
	written := false
	if w := still.WaitConditions; len(w) == 1 && w[0].State == protocol.WaitResolved && w[0].DeliveryAttempts > 0 {
		delivered, err := time.Parse(time.RFC3339Nano, w[0].DeliveredAt)
		asleep, asleepErr := time.Parse(time.RFC3339Nano, s.since)
		written = err == nil && asleepErr == nil && !delivered.Before(asleep)
	}
	if !written || still.WakeError == "" || still.WakeErrorSince == nil {
		t.Fatalf("want the wake's message written to the inbox after the session fell asleep and the wake's error with its start; a person sees: %s", seen(still))
	}

	room := time.Now()
	rt.short.Store(false)
	s.until(ctx, wakeLimit, "the wake's prompt once memory is back", func(protocol.Run) bool { return s.prompts() > 0 })
	t.Logf("the session was prompted %s after memory came back", time.Since(room).Round(time.Second))
	s.woken(ctx, "passed")
}
