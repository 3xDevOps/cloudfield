package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// realReturn is a lead's session over a real git engine, with one live
// subsession of it.
type realReturn struct {
	*returnEnv
	child *domain.Run
	repo  string
}

// lateBus is the test environment's bus, which is made after the engine.
type lateBus struct {
	events.Bus
	mu sync.Mutex
}

func (b *lateBus) set(bus events.Bus) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.Bus = bus
}

func (b *lateBus) Publish(ctx context.Context, e events.Event) (events.Event, error) {
	b.mu.Lock()
	bus := b.Bus
	b.mu.Unlock()
	if bus == nil {
		return e, nil
	}
	return bus.Publish(ctx, e)
}

func newRealReturn(t *testing.T) *realReturn {
	t.Helper()
	root := t.TempDir()
	bus := &lateBus{}
	engine, err := gitengine.New(gitengine.Config{Bus: bus, ReposDir: filepath.Join(root, "repos"), CheckoutsDir: filepath.Join(root, "checkouts")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	env := newReturnEnvOver(t, engine)
	bus.set(env.bus)
	r := &realReturn{returnEnv: env, child: env.child(t), repo: filepath.Join(root, "repos", string(env.ws.ID)+".git")}
	r.start(t)
	return r
}

func (r *realReturn) commit(t *testing.T, run domain.RunID, name string) string {
	t.Helper()
	checkout := r.row(t, run).Worktree
	if err := os.WriteFile(filepath.Join(checkout, name), []byte(name), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, checkout, "add", name)
	runGit(t, checkout, "commit", "-q", "-m", name)
	return runGit(t, checkout, "rev-parse", "HEAD")
}

func (r *realReturn) fetch(t *testing.T) string {
	t.Helper()
	out, err := r.kids.HandleAgent(t.Context(), r.lead, protocol.MethodChildFetch, []byte(`{"run_id":"`+string(r.child.ID)+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	return out.(protocol.ChildFetchResult).Commit
}

func (r *realReturn) reopened(t *testing.T) {
	t.Helper()
	waitFor(t, "the subsession open again in a sandbox", func() bool {
		row := r.row(t, r.child.ID)
		return row.Status.Live() && row.Worktree != "" && r.sched.Sandbox(r.child.ID).State == protocol.SandboxAwake
	})
}

func (r *realReturn) refs(t *testing.T) string {
	t.Helper()
	return runGit(t, r.repo, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/", "refs/tags/")
}

// endings are the ways the end of a returned subsession is finished: by its
// own job, by a later server after the job saved but did not remove the
// sandbox, or by one that finds only the session's row ended.
func endings(t *testing.T, test func(t *testing.T, r *realReturn, end func())) {
	for _, how := range []string{"by its job", "after a stop at the removal", "after a stop before the job"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			r := newRealReturn(t)
			child := r.child.ID
			test(t, r, func() {
				t.Helper()
				ctx := t.Context()
				destroy := func(err error) {
					r.rt.mu.Lock()
					defer r.rt.mu.Unlock()
					r.rt.destroyErr = err
				}
				switch how {
				case "by its job":
					r.succeed(t, child)
					r.ended(t, child)
					return
				case "after a stop at the removal":
					destroy(errors.New("the server stops here"))
					r.succeed(t, child)
					waitFor(t, "the end written", func() bool { return r.row(t, child).Status == domain.RunCompleted })
				}
				if err := r.kids.Close(); err != nil {
					t.Fatal(err)
				}
				if how == "after a stop before the job" {
					r.succeed(t, child)
					report, err := r.db.LatestCoordReport(ctx, child)
					if err != nil {
						t.Fatal(err)
					}
					saved, err := r.engine.ProveSaved(ctx, r.row(t, child), r.row(t, r.lead))
					if err != nil {
						t.Fatal(err)
					}
					if err = r.engine.PinSaved(ctx, saved); err != nil {
						t.Fatal(err)
					}
					if _, err = r.db.FinishRunReturned(ctx, child, report.ID, reportedSuccessReason, saved, false, time.Now()); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := r.rt.Inspect(ctx, r.cid(t, child)); err != nil {
					t.Fatalf("the sandbox is gone before the restart: %v", err)
				}
				if err := r.svc.Close(); err != nil {
					t.Fatal(err)
				}
				r.sched = r.restartAfter(t, func() { destroy(nil) })
				r.start(t)
				waitFor(t, "the end finished by the next server", func() bool {
					r.sched.mu.Lock()
					if e := r.sched.runs[child]; e != nil && e.end != nil {
						e.end.RetryAt = time.Time{}
					}
					r.sched.mu.Unlock()
					r.sched.drainOne(ctx)
					return r.row(t, child).SandboxReleasedAt != nil
				})
			})
		})
	}
}

// A subsession that looks at an earlier commit when it reports has all its
// work on its branch. Its end must not move the branch back to that commit.
func TestAReturnedSubsessionsEndLeavesItsBranchWhereItIs(t *testing.T) {
	t.Parallel()
	endings(t, func(t *testing.T, r *realReturn, end func()) {
		r.commit(t, r.child.ID, "first.txt")
		last := r.commit(t, r.child.ID, "second.txt")
		if got := r.fetch(t); got != last {
			t.Fatalf("fetch = %s, want %s", got, last)
		}
		runGit(t, r.row(t, r.child.ID).Worktree, "checkout", "-q", "--detach", "HEAD~1")
		refs := r.refs(t)
		end()
		if after := r.refs(t); after != refs {
			t.Fatalf("the end changed the workspace's branches:\n%s\nwere\n%s", after, refs)
		}
		if _, err := os.Stat(r.child.Worktree); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the checkout is still there: %v", err)
		}
		if got := r.fetch(t); got != last {
			t.Fatalf("fetch after the end = %s, want %s", got, last)
		}
		if _, perr := r.send(t, r.child.ID, "go on", "go-on"); perr != nil {
			t.Fatal(perr)
		}
		r.reopened(t)
		if got := runGit(t, r.row(t, r.child.ID).Worktree, "rev-parse", "HEAD"); got != last {
			t.Fatalf("opened again at %s, want %s", got, last)
		}
	})
}

// Work its parent took over, on the parent's branch alone, is saved. The end
// leaves it there, and the subsession opens again at it without its branch
// moving before it publishes.
func TestAReturnedSubsessionOpensAgainAtWorkOnItsParentsBranch(t *testing.T) {
	t.Parallel()
	endings(t, func(t *testing.T, r *realReturn, end func()) {
		work := r.commit(t, r.child.ID, "work.txt")
		runGit(t, r.row(t, r.child.ID).Worktree, "push", "-q", r.repo, "HEAD:refs/heads/"+r.row(t, r.lead).Branch)
		refs := r.refs(t)
		end()
		if after := r.refs(t); after != refs {
			t.Fatalf("the end changed the workspace's branches:\n%s\nwere\n%s", after, refs)
		}
		if got := r.fetch(t); got != work {
			t.Fatalf("fetch after the end = %s, want %s", got, work)
		}
		if _, perr := r.send(t, r.child.ID, "go on", "go-on"); perr != nil {
			t.Fatal(perr)
		}
		r.reopened(t)
		checkout := r.row(t, r.child.ID).Worktree
		if got := runGit(t, checkout, "rev-parse", "HEAD"); got != work {
			t.Fatalf("opened again at %s, want %s", got, work)
		}
		if got := runGit(t, checkout, "symbolic-ref", "--short", "HEAD"); got != r.child.Branch {
			t.Fatalf("opened again on %q, want %q", got, r.child.Branch)
		}
		if after := r.refs(t); after != refs {
			t.Fatalf("opening it again changed the workspace's branches:\n%s\nwere\n%s", after, refs)
		}
		more := r.commit(t, r.child.ID, "more.txt")
		if got := r.fetch(t); got != more || runGit(t, r.repo, "rev-parse", "refs/heads/"+r.child.Branch) != more {
			t.Fatalf("its next work published %s, want %s on its own branch", got, more)
		}
	})
}

// A subsession that commits and reports with nothing published stays open,
// as its end publishes nothing. Its parent's fetch is all it takes to end it.
func TestAnUnpublishedCommitKeepsASubsessionUntilItsParentFetches(t *testing.T) {
	t.Parallel()
	r := newRealReturn(t)
	last := r.commit(t, r.child.ID, "work.txt")
	refs := r.refs(t)
	r.succeed(t, r.child.ID)
	waitFor(t, "the reason it stays open", func() bool { return strings.Contains(r.row(t, r.child.ID).KeptOpen, last+" is on neither branch") })
	if after := r.refs(t); after != refs {
		t.Fatalf("the check moved branches:\n%s\nwere\n%s", after, refs)
	}
	if got := r.fetch(t); got != last {
		t.Fatalf("fetch = %s, want %s", got, last)
	}
	r.ended(t, r.child.ID)
}
