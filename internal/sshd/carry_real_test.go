package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/forgewrite"
	githubservice "github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// directMerge is the owner's own run.pr.merge of the run's pull request.
func (e realCarryEnv) directMerge(t *testing.T, params map[string]any) protocol.RunPRMergeResult {
	t.Helper()
	params["run_id"] = string(e.run.ID)
	value, perr := e.srv.dispatch(e.person(t), e.member.ID, protocol.MethodRunPRMerge, repoParams(t, params))
	if perr != nil {
		t.Fatalf("run.pr.merge: %+v", perr)
	}
	var result protocol.RunPRMergeResult
	if err := json.Unmarshal(value, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

// TestLiftedMergeRefusesChangedWorkspaceOrigin: once the workspace origin is
// another GitHub repository, or none, no route merges or asks to merge the
// pull request recorded for the old one.
func TestLiftedMergeRefusesChangedWorkspaceOrigin(t *testing.T) {
	gone := reason.ErrTargetGone.Error()
	routes := []struct {
		name string
		// before runs while the origin is still acme/app; route runs after it
		// changed and returns the error the route gave.
		before func(*testing.T, realCarryEnv) string
		route  func(*testing.T, realCarryEnv, string) string
	}{
		{"session ask", func(*testing.T, realCarryEnv) string { return "" }, func(t *testing.T, e realCarryEnv, _ string) string {
			_, perr := e.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{})
			if perr == nil {
				return ""
			}
			return perr.Message
		}},
		{"lifted merge", func(t *testing.T, e realCarryEnv) string {
			if err := e.svc.Lift(e.person(t), e.run.ID, carry.Caller{Member: e.member.ID, Device: "dev-laptop", Person: true}, nil); err != nil {
				t.Fatal(err)
			}
			return ""
		}, func(t *testing.T, e realCarryEnv, _ string) string {
			_, perr := e.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{})
			if perr == nil {
				return ""
			}
			return perr.Message
		}},
		{"direct owner merge", func(*testing.T, realCarryEnv) string { return "" }, func(t *testing.T, e realCarryEnv, _ string) string {
			result := e.directMerge(t, map[string]any{"expected_head": carryHead})
			if result.Merged {
				return ""
			}
			return result.Error
		}},
		{"tap", func(t *testing.T, e realCarryEnv) string { return e.ask(t) }, func(t *testing.T, e realCarryEnv, id string) string {
			decided, err := e.tap(t, id)
			if err != nil {
				t.Fatalf("tap: %v", err)
			}
			if decided.State != carry.RequestWithdrawn {
				return ""
			}
			return decided.Result
		}},
	}
	for _, origin := range []string{"https://github.com/acme/other.git", "https://git.example.com/acme/app.git"} {
		for _, route := range routes {
			t.Run(route.name+" to "+origin, func(t *testing.T) {
				e := newRealCarryEnv(t)
				id := route.before(t, e)
				if err := e.store.SetWorkspaceOrigin(t.Context(), e.ws.ID, origin); err != nil {
					t.Fatal(err)
				}
				if got := route.route(t, e, id); !strings.Contains(got, gone) {
					t.Fatalf("after the origin moved the route gave %q; want %q", got, gone)
				}
				if made := e.forge.made(); len(made) != 0 {
					t.Fatalf("merged after the origin moved: %v", made)
				}
				if waiting := e.waiting(t, carry.RequestMerge); len(waiting) != 0 {
					t.Fatalf("asked to merge after the origin moved: %+v", waiting)
				}
			})
		}
	}
}

// TestCarryCreateChecksForwardRepoAndLiveTip: a pull request opens only for
// a head forwarded to the workspace's own GitHub repository, at that head,
// and a branch on the forge at another commit opens nothing.
func TestCarryCreateChecksForwardRepoAndLiveTip(t *testing.T) {
	create := protocol.CarryPRCreateParams{Head: carryHead, Title: "Fix it", Body: "What changed"}
	for _, tc := range []struct {
		name, forwardedTo string
		forgeErr          error
		want              string
	}{
		{"forwarded to another repository", "acme/other", nil, "push first"},
		{"kept on the server", "", nil, "push first"},
		{"branch on the forge at another commit", "acme/app", fmt.Errorf("cloudfield/run-x-do-things is at %s on github.com, not %s: %w",
			strings.Repeat("4", 40), carryHead, forgewrite.ErrHeadNotPushed), "push first"},
		{"forwarded here", "acme/app", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newRealCarryEnv(t)
			if err := e.db.PutCarryForward(t.Context(), store.CarryForward{RunID: e.run.ID, WorkspaceID: e.ws.ID, Branch: "cloudfield/run-x-do-things",
				Repository: tc.forwardedTo, Head: carryHead, ForwardedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			e.forge.err = tc.forgeErr
			opened, perr := e.session(t, protocol.MethodCarryPRCreate, create)
			made := e.forge.made()
			if tc.want == "" {
				if perr != nil || !opened.Created || len(made) != 1 || e.forge.targets[0].Head != carryHead {
					t.Fatalf("create: %+v, %+v, %v", opened, perr, made)
				}
				return
			}
			if perr == nil || perr.Code != protocol.CodeInvalidState || !strings.Contains(perr.Message, tc.want) {
				t.Fatalf("create: %+v, %+v; want %q", opened, perr, tc.want)
			}
			if tc.forgeErr == nil && len(made) != 0 {
				t.Fatalf("a head forwarded elsewhere reached the forge: %v", made)
			}
			if tc.forgeErr != nil && (len(made) != 1 || e.forge.targets[0].Head != carryHead) {
				t.Fatalf("the forge was asked %v with %+v; want one create at the forwarded head", made, e.forge.targets)
			}
		})
	}
}

// meet holds each of two callers until both arrived, or a short wait
// passed for a caller that waits alone.
type meet struct {
	mu  sync.Mutex
	n   int
	all chan struct{}
}

func newMeet() *meet { return &meet{all: make(chan struct{})} }

func (m *meet) arrive() {
	m.mu.Lock()
	m.n++
	if m.n == 2 {
		close(m.all)
	}
	m.mu.Unlock()
	select {
	case <-m.all:
	case <-time.After(300 * time.Millisecond):
	}
}

// meetingCarry is the real service with each caller's merge lookup, the
// start of its raise and the end of its raise meeting the other caller's.
// A meet that already closed lets a later arrival through at once. A raise
// waits for gate, when set, before it starts.
type meetingCarry struct {
	*carry.Service
	looked, raised *meet
	gate           <-chan struct{}
}

// allowedGate is the service's sessions, closing allowed once request id
// is stored allowed: the service reads a member's name next after it
// stores an answer.
type allowedGate struct {
	carry.Sessions
	read    func(ctx context.Context, id string) (*store.CarryRequest, error)
	id      string
	once    sync.Once
	allowed chan struct{}
}

func (g *allowedGate) open() { g.once.Do(func() { close(g.allowed) }) }

func (g *allowedGate) Name(ctx context.Context, member domain.MemberID) (string, error) {
	if r, err := g.read(ctx, g.id); err == nil && carry.RequestState(r.State) == carry.RequestAllowed {
		g.open()
	}
	return g.Sessions.Name(ctx, member)
}

func (m meetingCarry) Waiting(ctx context.Context, run domain.RunID) ([]carry.Request, error) {
	waiting, err := m.Service.Waiting(ctx, run)
	if m.looked != nil {
		m.looked.arrive()
	}
	return waiting, err
}

func (m meetingCarry) RequestMerge(ctx context.Context, run domain.Run, ws domain.WorkspaceID, r carry.Request) (string, error) {
	if m.looked != nil {
		m.looked.arrive()
	}
	if m.gate != nil {
		<-m.gate
	}
	id, err := m.Service.RequestMerge(ctx, run, ws, r)
	if m.raised != nil {
		m.raised.arrive()
	}
	return id, err
}

// TestConcurrentCarryMergeAsksLeaveOneWaiting: two asks for one pull
// request at once, two session asks or a tap's stored answer with its ask
// again and then a session ask, leave exactly one merge request waiting.
// A tap on a request a session ask already replaced is refused as
// replaced, and one merge request still waits.
func TestConcurrentCarryMergeAsksLeaveOneWaiting(t *testing.T) {
	ask := func(e realCarryEnv) func() error {
		return func() error {
			run, err := e.store.GetRun(context.Background(), e.run.ID)
			if err != nil {
				return err
			}
			_, err = e.srv.SessionPR(context.Background(), *run, protocol.MethodCarryPRMerge, json.RawMessage(`{"method":"merge"}`))
			return err
		}
	}
	for _, tc := range []struct {
		name  string
		calls func(*testing.T, realCarryEnv, meetingCarry) []func() error
	}{
		{"two session asks", func(_ *testing.T, e realCarryEnv, m meetingCarry) []func() error {
			m.looked = newMeet()
			e.srv.cfg.Services.Carry = m
			return []func() error{ask(e), ask(e)}
		}},
		{"a tap's answer, then a session ask", func(t *testing.T, e realCarryEnv, m meetingCarry) []func() error {
			id := e.ask(t)
			e.github.snap.BaseRef = "dev"
			gate := &allowedGate{Sessions: e.sessions, read: e.db.GetCarryRequest, id: id, allowed: make(chan struct{})}
			e.svc.SetSessions(gate)
			m.gate, m.raised = gate.allowed, nil
			e.srv.cfg.Services.Carry = m
			return []func() error{ask(e), func() error {
				defer gate.open()
				_, err := e.svc.Decide(e.person(t), e.run.ID, id, true, carry.Caller{Member: e.member.ID, Device: "dev-laptop", Person: true})
				return err
			}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newRealCarryEnv(t)
			calls := tc.calls(t, e, meetingCarry{Service: e.svc, raised: newMeet()})
			errs := make([]error, len(calls))
			var wg sync.WaitGroup
			for i, call := range calls {
				wg.Go(func() { errs[i] = call() })
			}
			wg.Wait()
			if err := errors.Join(errs...); err != nil {
				t.Fatal(err)
			}
			if waiting := e.waiting(t, carry.RequestMerge); len(waiting) != 1 {
				t.Fatalf("%d merge requests wait, want 1: %+v", len(waiting), waiting)
			}
		})
	}
	t.Run("a session ask, then a tap on the request it replaced", func(t *testing.T) {
		e := newRealCarryEnv(t)
		id := e.ask(t)
		e.github.snap.BaseRef = "dev"
		if err := ask(e)(); err != nil {
			t.Fatal(err)
		}
		if _, err := e.tap(t, id); !errors.Is(err, carry.ErrNotWaiting) || !strings.Contains(err.Error(), "was replaced by a newer request") {
			t.Fatalf("tap on the replaced request = %v, want it refused as replaced", err)
		}
		if waiting := e.waiting(t, carry.RequestMerge); len(waiting) != 1 || waiting[0].ID == id {
			t.Fatalf("merge requests waiting %+v, want the newer one only", waiting)
		}
	})
}

// TestCarryMergeRetryAfterMergeDoesNotAsk: once GitHub shows the pull
// request merged, no route asks to merge it; the waiting requests for it
// end as merged.
func TestCarryMergeRetryAfterMergeDoesNotAsk(t *testing.T) {
	mergedNow := func(e realCarryEnv) {
		e.github.mu.Lock()
		defer e.github.mu.Unlock()
		e.github.snap.State = "merged"
	}
	t.Run("session ask", func(t *testing.T) {
		e := newRealCarryEnv(t)
		e.ask(t)
		mergedNow(e)
		again, perr := e.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{Method: "merge"})
		if perr != nil || again.Requested != "" || again.State != "merged" {
			t.Fatalf("asked after the merge: %+v, %+v", again, perr)
		}
		if waiting := e.waiting(t, carry.RequestMerge); len(waiting) != 0 {
			t.Fatalf("waiting after the merge: %+v", waiting)
		}
	})
	t.Run("tap after a conflict", func(t *testing.T) {
		e := newRealCarryEnv(t)
		id := e.ask(t)
		e.forge.err = fmt.Errorf("#12 changed before the merge: %w: %w", &forgewrite.Error{Status: 409, Message: "Head branch was modified"}, forgewrite.ErrShownChanged)
		e.forge.onMerge = func() { mergedNow(e) }
		decided, err := e.tap(t, id)
		if err != nil || decided.State != carry.RequestWithdrawn || !strings.Contains(decided.Result, reason.ErrAlreadyMerged.Error()) {
			t.Fatalf("tap: %+v, %v", decided, err)
		}
		if waiting := e.waiting(t, carry.RequestMerge); len(waiting) != 0 {
			t.Fatalf("asked again after the merge: %+v", waiting)
		}
	})
	t.Run("direct owner merge", func(t *testing.T) {
		e := newRealCarryEnv(t)
		e.ask(t)
		mergedNow(e)
		if result := e.directMerge(t, map[string]any{"expected_head": carryHead}); !result.Merged || result.Error != "" {
			t.Fatalf("merge of a merged pull request: %+v", result)
		}
		if made := e.forge.made(); len(made) != 0 {
			t.Fatalf("merged again: %v", made)
		}
		if waiting := e.waiting(t, carry.RequestMerge); len(waiting) != 0 {
			t.Fatalf("waiting after the merge: %+v", waiting)
		}
	})
}

// TestCarryReadWithoutActiveGitHubAccountAsksOwner: an owner with no usable
// gh login, missing or unusable alike, is asked to connect GitHub, by a read
// and by a tap's merge.
func TestCarryReadWithoutActiveGitHubAccountAsksOwner(t *testing.T) {
	for name, login := range map[string]error{
		"no active account": fmt.Errorf("%w: no active github.com account in native gh credentials; run cloudfield github connect", githubservice.ErrNoLogin),
		"no token":          fmt.Errorf("github: native gh credentials have no token; connect GitHub: %w", githubservice.ErrLoginUnusable),
	} {
		t.Run(name+", read", func(t *testing.T) {
			e := newRealCarryEnv(t)
			e.github.err = login
			_, perr := e.session(t, protocol.MethodCarryPRView, protocol.CarryPRViewParams{})
			if perr == nil || !strings.Contains(perr.Message, "asked to connect GitHub") {
				t.Fatalf("view: %+v", perr)
			}
			if logins := e.waiting(t, carry.RequestGitHubLogin); len(logins) != 1 {
				t.Fatalf("login requests = %+v", logins)
			}
		})
		t.Run(name+", tap", func(t *testing.T) {
			e := newRealCarryEnv(t)
			id := e.ask(t)
			e.forge.err = &forgewrite.LoginError{Err: login}
			if _, err := e.tap(t, id); err != nil {
				t.Fatalf("tap: %v", err)
			}
			if logins := e.waiting(t, carry.RequestGitHubLogin); len(logins) != 1 {
				t.Fatalf("login requests = %+v", logins)
			}
		})
	}
}

// TestExtraRepoPRLoginRequestNamesExtraBranch: a login that cannot be used
// on a read of an extra repository's pull request asks the owner to connect
// GitHub for that repository and branch, one request per branch.
func TestExtraRepoPRLoginRequestNamesExtraBranch(t *testing.T) {
	e := newRealCarryEnv(t)
	ctx := t.Context()
	var extras []domain.RunRepo
	for _, name := range []string{"lib", "tools"} {
		ws := &domain.Workspace{Name: name, BaseBranch: "main"}
		if err := e.db.CreateWorkspace(ctx, ws); err != nil {
			t.Fatal(err)
		}
		if err := e.db.SetWorkspaceOrigin(ctx, ws.ID, "https://github.com/acme/"+name+".git"); err != nil {
			t.Fatal(err)
		}
		extras = append(extras, domain.RunRepo{WorkspaceID: ws.ID, Name: name, Path: "/repos/" + name, Branch: "cloudfield/run-x-" + name, BaseBranch: "main"})
	}
	if err := e.db.SetRunRepos(ctx, e.run.ID, extras); err != nil {
		t.Fatal(err)
	}
	for i, extra := range extras {
		if err := e.db.RecordRunPullRequest(ctx, &store.RunPullRequest{RunID: e.run.ID, RepoWorkspace: extra.WorkspaceID, Repository: "acme/" + extra.Name,
			Number: 20 + i, URL: "https://github.com/acme/" + extra.Name + "/pull/1", State: "open", ObservedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	e.github.err = fmt.Errorf("github: no active github.com account in native gh credentials; connect GitHub: %w", githubservice.ErrLoginUnusable)
	for _, extra := range extras {
		if _, perr := e.session(t, protocol.MethodCarryPRView, protocol.CarryPRViewParams{Repo: string(extra.WorkspaceID)}); perr == nil ||
			!strings.Contains(perr.Message, "asked to connect GitHub") {
			t.Fatalf("view %s: %+v", extra.Name, perr)
		}
	}
	logins := e.waiting(t, carry.RequestGitHubLogin)
	if len(logins) != len(extras) {
		t.Fatalf("login requests = %+v; want one per extra branch", logins)
	}
	for i, extra := range extras {
		if logins[i].WorkspaceID != extra.WorkspaceID || logins[i].Ref != "refs/heads/"+extra.Branch {
			t.Fatalf("login request %d = %+v; want %s on %s", i, logins[i], extra.Branch, extra.WorkspaceID)
		}
	}
}
