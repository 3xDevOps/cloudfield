package scheduler

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// carryEnv is a scheduler whose carry service shows its requests through
// the scheduler and messages sessions through a coordinator that keeps
// them.
type carryEnv struct {
	*testEnv
	svc     *carry.Service
	notices *noticeCoordinator
}

func newCarryEnv(t *testing.T) *carryEnv {
	t.Helper()
	e := newTestEnv(t, nil)
	c := &noticeCoordinator{fakeCoordinator: &fakeCoordinator{root: filepath.Join(t.TempDir(), "coord")}, notices: map[domain.RunID][]string{}}
	e.sched.UseCoordination(c, filepath.Join(t.TempDir(), "bin"))
	svc := carry.NewService(e.db, &carrytest.Marks{}, &carrytest.Sink{})
	svc.SetSessions(e.sched.CarrySessions())
	svc.SetMerger(&carrytest.Merger{Result: "merged"})
	return &carryEnv{testEnv: e, svc: svc, notices: c}
}

// raise raises a request of kind for run as the part that owns kind does.
func (c *carryEnv) raise(t *testing.T, run *domain.Run, kind carry.RequestKind) string {
	t.Helper()
	ctx := t.Context()
	var id string
	var err error
	switch kind {
	case carry.RequestMerge:
		id, err = c.svc.RequestMerge(ctx, *run, run.WorkspaceID, carry.Request{
			PRNumber: 7, Repository: "acme/widgets", Head: "fix-login-form", Base: "main", Login: "ada-test", MergeMethod: "squash",
		})
	case carry.RequestGitHubLogin:
		id, err = c.svc.RequestLogin(ctx, *run, errors.New("remote: Invalid username or token"))
	default:
		id, err = c.svc.Raise(ctx, carry.Request{
			RunID: run.ID, Kind: kind, Ref: "refs/heads/fix-login-form",
			Old: "1111111111111111111111111111111111111111", New: "2222222222222222222222222222222222222222",
		})
	}
	if err != nil {
		t.Fatalf("raise %s: %v", kind, err)
	}
	return id
}

func (c *carryEnv) shown(run domain.RunID, id string) (domain.RunInputRequest, bool) {
	inputs := c.sched.PendingInputs(run)
	i := slices.IndexFunc(inputs, func(in domain.RunInputRequest) bool { return in.ID == id })
	if i < 0 {
		return domain.RunInputRequest{}, false
	}
	return inputs[i], true
}

func (c *carryEnv) state(t *testing.T, id string) carry.RequestState {
	t.Helper()
	r, err := c.svc.Get(t.Context(), id)
	if err != nil {
		t.Fatalf("read request %s: %v", id, err)
	}
	return r.State
}

// openings counts, per request id, how often run's published pending
// inputs went from not holding it to holding it, up to a note the test
// publishes last.
func openings(t *testing.T, e *testEnv, sub events.Subscription, runs ...domain.RunID) map[string]int {
	t.Helper()
	const last = "the test's last note"
	e.sched.publishTimeline(t.Context(), e.ws.ID, runs[0], "", events.TimelineNote, last)
	open := map[domain.RunID]map[string]bool{}
	count := map[string]int{}
	for {
		select {
		case ev, ok := <-sub.Events():
			if !ok {
				t.Fatal("event stream closed")
			}
			if p, isTL := ev.Payload.(events.TimelinePayload); isTL && p.Kind == events.TimelineNote && p.Message == last {
				return count
			}
			p, isInput := ev.Payload.(events.RunInputPayload)
			if !isInput || !slices.Contains(runs, ev.RunID) {
				continue
			}
			now := map[string]bool{}
			for _, in := range p.PendingInputs {
				if in.SessionID != domain.CarrySessionID {
					continue
				}
				now[in.ID] = true
				if !open[ev.RunID][in.ID] {
					count[in.ID]++
				}
			}
			open[ev.RunID] = now
		case <-t.Context().Done():
			t.Fatal("test ended while reading events")
		}
	}
}

func TestRequestGateWalk(t *testing.T) {
	c := newCarryEnv(t)
	ctx := t.Context()
	sub := c.subscribe(t)
	run, _ := c.launchFake(t, "fix the login form")
	closing := map[carry.RequestKind]*domain.Run{}
	runs := []domain.RunID{run.ID}
	owner := c.member.ID
	person := carry.Caller{Member: owner, Device: "dev-test", Person: true}
	assistant := carry.Caller{Member: owner}
	connector := carry.Caller{Member: owner, Device: "dev-test"}
	var raised []string

	for _, kind := range []carry.RequestKind{carry.RequestForcePush, carry.RequestMerge, carry.RequestGitHubLogin, carry.RequestPublish} {
		t.Run(string(kind), func(t *testing.T) {
			id := c.raise(t, run, kind)
			raised = append(raised, id)
			in, ok := c.shown(run.ID, id)
			if !ok || in.For != owner || in.SessionID != domain.CarrySessionID || in.Kind != "permission" || in.Title == "" {
				t.Fatalf("raised: shown %v as %+v", ok, in)
			}
			for name, by := range map[string]carry.Caller{"Assistant": assistant, "connector": connector} {
				if _, err := c.svc.Decide(ctx, run.ID, id, true, by); !errors.Is(err, carry.ErrNotPerson) {
					t.Fatalf("the %s's answer: %v", name, err)
				}
			}
			if _, ok := c.shown(run.ID, id); !ok || c.state(t, id) != carry.RequestWaiting {
				t.Fatalf("a refused answer closed the request: shown %v, %s", ok, c.state(t, id))
			}

			if _, err := c.svc.Decide(ctx, run.ID, id, false, person); err != nil {
				t.Fatalf("denied: %v", err)
			}
			if _, ok := c.shown(run.ID, id); ok || c.state(t, id) != carry.RequestDenied {
				t.Fatalf("denied: still shown %v, %s", ok, c.state(t, id))
			}

			id = c.raise(t, run, kind)
			raised = append(raised, id)
			want := carry.RequestDone
			switch kind {
			case carry.RequestGitHubLogin:
				if _, err := c.svc.Decide(ctx, run.ID, id, true, person); !errors.Is(err, carry.ErrConnectFirst) {
					t.Fatalf("allow a login request before connecting: %v", err)
				}
				if err := c.svc.LoginWorked(ctx, owner); err != nil {
					t.Fatalf("login worked: %v", err)
				}
			case carry.RequestForcePush:
				if _, err := c.svc.Decide(ctx, run.ID, id, true, person); err != nil {
					t.Fatalf("allowed: %v", err)
				}
				want = carry.RequestAllowed
			default:
				if _, err := c.svc.Decide(ctx, run.ID, id, true, person); err != nil {
					t.Fatalf("allowed: %v", err)
				}
			}
			if _, ok := c.shown(run.ID, id); ok || c.state(t, id) != want {
				t.Fatalf("allowed: still shown %v, %s, want %s", ok, c.state(t, id), want)
			}

			if kind == carry.RequestForcePush {
				id = c.raise(t, run, kind)
				raised = append(raised, id)
				if err := c.svc.Accepted(ctx, run.ID, run.WorkspaceID, "refs/heads/fix-login-form"); err != nil {
					t.Fatalf("stale: %v", err)
				}
				if _, ok := c.shown(run.ID, id); ok || c.state(t, id) != carry.RequestWithdrawn {
					t.Fatalf("stale: still shown %v, %s", ok, c.state(t, id))
				}
			}

			closes, _ := c.launchFake(t, "tidy the docs")
			closing[kind] = closes
			runs = append(runs, closes.ID)
			id = c.raise(t, closes, kind)
			raised = append(raised, id)
			if _, ok := c.shown(closes.ID, id); !ok {
				t.Fatal("raised on the session that closes: not shown")
			}
		})
	}

	// Two requests of one session wait at once: each has its item from the
	// moment it is raised, and either is answered first.
	force, publish := c.raise(t, run, carry.RequestForcePush), c.raise(t, run, carry.RequestPublish)
	raised = append(raised, force, publish)
	for _, id := range []string{force, publish} {
		if _, ok := c.shown(run.ID, id); !ok {
			t.Fatalf("request %s raised beside another is not shown", id)
		}
	}
	if _, err := c.svc.Decide(ctx, run.ID, publish, false, person); err != nil {
		t.Fatalf("answer the second first: %v", err)
	}
	if _, ok := c.shown(run.ID, force); !ok {
		t.Fatal("answering the second request hid the first")
	}
	if _, err := c.svc.Decide(ctx, run.ID, force, false, person); err != nil {
		t.Fatalf("answer the first: %v", err)
	}

	for _, closes := range closing {
		if _, err := c.db.UpdateRunStatus(ctx, closes.ID, domain.RunCompleted, "closed", "", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.svc.ShowWaiting(ctx); err != nil {
		t.Fatalf("show waiting requests: %v", err)
	}
	for kind, closes := range closing {
		c.sched.mu.Lock()
		left := len(c.sched.carry[closes.ID])
		c.sched.mu.Unlock()
		waiting, err := c.svc.Waiting(ctx, closes.ID)
		if left != 0 || err != nil || len(waiting) != 0 {
			t.Errorf("%s withdrawn on close: %d still shown, %d waiting, %v", kind, left, len(waiting), err)
		}
	}

	count := openings(t, c.testEnv, sub, runs...)
	for _, id := range raised {
		if count[id] != 1 {
			t.Errorf("request %s opened %d Needs you entries, want 1", id, count[id])
		}
	}
	if len(count) != len(raised) {
		t.Errorf("%d requests opened entries, %d were raised", len(count), len(raised))
	}
}

func TestCarryRequestsAreShownAgainAfterARestart(t *testing.T) {
	c := newCarryEnv(t)
	ctx := t.Context()
	run, _ := c.launchFake(t, "fix the login form")
	waiting := c.raise(t, run, carry.RequestMerge)
	if err := c.sched.Close(); err != nil {
		t.Fatal(err)
	}
	sub := c.subscribe(t)
	s2 := c.newScheduler(t, c.rt, newFakePTY())
	s2.UseCoordination(c.notices, filepath.Join(t.TempDir(), "bin"))
	svc := carry.NewService(c.db, &carrytest.Marks{}, &carrytest.Sink{})
	svc.SetSessions(s2.CarrySessions())
	// A request raised before its session is recovered shows once it is.
	early, err := svc.Raise(ctx, carry.Request{RunID: run.ID, Kind: carry.RequestPublish, Ref: "refs/heads/fix-login-form", New: "a1"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s2.recoverRuns(ctx); err != nil {
		t.Fatalf("recoverRuns: %v", err)
	}
	if err = svc.ShowWaiting(ctx); err != nil {
		t.Fatalf("show waiting requests: %v", err)
	}
	inputs := s2.PendingInputs(run.ID)
	for _, id := range []string{waiting, early} {
		if !slices.ContainsFunc(inputs, func(in domain.RunInputRequest) bool { return in.ID == id && in.For == c.member.ID }) {
			t.Fatalf("request %s not shown after the restart: %+v", id, inputs)
		}
	}
	s2.publishTimeline(ctx, c.ws.ID, run.ID, "", events.TimelineNote, "the test's last note")
	published := map[string]bool{}
	for {
		ev := <-sub.Events()
		if p, ok := ev.Payload.(events.RunInputPayload); ok && ev.RunID == run.ID {
			for _, in := range p.PendingInputs {
				published[in.ID] = true
			}
		}
		if p, ok := ev.Payload.(events.TimelinePayload); ok && p.Message == "the test's last note" {
			break
		}
	}
	if !published[waiting] || !published[early] {
		t.Fatalf("published after the restart: %v, want %s and %s", published, waiting, early)
	}
}

// TestAReplacedForcePushShowsItsNewCommits holds that a force push asked
// for again with other commits keeps its one item, which shows the new
// commits.
func TestAReplacedForcePushShowsItsNewCommits(t *testing.T) {
	c := newCarryEnv(t)
	run, _ := c.launchFake(t, "fix the login form")
	sub := c.subscribe(t)
	id := c.raise(t, run, carry.RequestForcePush)
	again, err := c.svc.Raise(t.Context(), carry.Request{
		RunID: run.ID, Kind: carry.RequestForcePush, Ref: "refs/heads/fix-login-form",
		Old: "1111111111111111111111111111111111111111", New: "3333333333333333333333333333333333333333",
	})
	if err != nil || again != id {
		t.Fatalf("raise again: %s %v, want %s", again, err, id)
	}
	in, ok := c.shown(run.ID, id)
	if want := "Force-push fix-login-form to GitHub (1111111..3333333, history rewritten)"; !ok || in.Title != want {
		t.Fatalf("shown %+v %v, want title %q", in, ok, want)
	}
	if n := openings(t, c.testEnv, sub, run.ID); n[id] != 1 {
		t.Fatalf("item opened %d times, want once", n[id])
	}
}
