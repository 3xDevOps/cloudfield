package carry_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type lfsOf map[string]bool

func (r lfsOf) UsesLFS(_ context.Context, ws domain.WorkspaceID, commit string) (bool, error) {
	return r[string(ws)+"@"+commit], nil
}

type defaultsOf map[string]string

func (d defaultsOf) DefaultBranch(_ context.Context, _ domain.MemberID, origin string) (string, error) {
	return d[origin], nil
}

type failingWorkspaces struct{ err error }

func (w failingWorkspaces) GetRun(context.Context, domain.RunID) (*domain.Run, error) {
	return nil, w.err
}

func (w failingWorkspaces) GetWorkspace(context.Context, domain.WorkspaceID) (*domain.Workspace, error) {
	return nil, w.err
}

const appOrigin = "https://github.com/acme/app.git"

// confineFixture is a marked run of the fixture's owner on a GitHub
// workspace with one extra repository on another host.
// confineFix is a fixture with the confinement decision over its service.
type confineFix struct {
	*fixture
	conf *carry.Confiner
	ci   *ciChecks
}

// ciChecks records the CI checks a confined start runs; err fails them,
// and modes gives a repository's mode, confined when absent.
type ciChecks struct {
	err     error
	modes   map[string]reason.Reason
	checked []string
}

func (c *ciChecks) CheckMode(_ context.Context, repository string, ws domain.WorkspaceID, commit string, member domain.MemberID) (carry.Mode, reason.Reason, error) {
	c.checked = append(c.checked, repository+"|"+string(ws)+"|"+commit+"|"+string(member))
	if c.err != nil {
		return carry.ModeOff, "", c.err
	}
	if why, ok := c.modes[repository]; ok {
		return carry.ModeFallback, why, nil
	}
	return carry.ModeConfined, "", nil
}

func confineFixture(t *testing.T) (*confineFix, *domain.Run) {
	t.Helper()
	ctx := context.Background()
	f := &confineFix{fixture: newFixture(t), ci: &ciChecks{}}
	f.ws.Origin = appOrigin
	if err := f.db.SetWorkspaceOrigin(ctx, f.ws.ID, appOrigin); err != nil {
		t.Fatal(err)
	}
	lib := &domain.Workspace{Name: "lib", Origin: "git@git.example.test:acme/lib.git"}
	if err := f.db.CreateWorkspace(ctx, lib); err != nil {
		t.Fatal(err)
	}
	run := f.run(t, f.owner.ID)
	run.Branch, run.BaseBranch, run.BaseCommit = "cloudfield/fix-login", "main", "c0ffee"
	run.Extras = []domain.RunRepo{{WorkspaceID: lib.ID, Branch: "cloudfield/fix-login-lib", BaseBranch: "main", BaseCommit: "beef"}}
	f.marks.Mark(run.ID, true)
	f.conf = carry.NewConfiner(f.svc, f.db, lfsOf{}, defaultsOf{appOrigin: "main"}, f.ci)
	return f, run
}

// TestConfinementGateWalk drives every outcome of the confinement decision
// at a sandbox start. None of them waits on a person.
func TestConfinementGateWalk(t *testing.T) {
	ctx := context.Background()
	start := carry.Facts{HasProxy: true}

	t.Run("confined", func(t *testing.T) {
		f, run := confineFixture(t)
		c, err := f.conf.Confine(ctx, run, f.ws, start)
		if err != nil {
			t.Fatal(err)
		}
		if !c.Confined || c.Reason != "" {
			t.Fatalf("got %+v, want confined with no reason", c)
		}
		want := []string{"github.com", "*.github.com", "git.example.test"}
		if !slices.Equal(c.Forge, want) {
			t.Fatalf("forge set %v, want %v", c.Forge, want)
		}
		if c.Branches[run.WorkspaceID] != "cloudfield/fix-login" || c.Branches[run.Extras[0].WorkspaceID] != "cloudfield/fix-login-lib" {
			t.Fatalf("branches %v", c.Branches)
		}
		owner := string(f.owner.ID)
		wantChecks := []string{"acme/app|" + string(run.WorkspaceID) + "|c0ffee|" + owner, "|" + string(run.Extras[0].WorkspaceID) + "|beef|" + owner}
		if !slices.Equal(f.ci.checked, wantChecks) {
			t.Fatalf("CI checks %q, want %q", f.ci.checked, wantChecks)
		}
		if err = f.conf.Record(ctx, run.ID, c); err == nil {
			t.Fatal("recorded a confinement with no sandbox")
		}
		c.Sandbox = "sbx-1"
		if err = f.conf.Record(ctx, run.ID, c); err != nil {
			t.Fatal(err)
		}
		row, err := f.db.NewestCarrySandbox(ctx, run.ID)
		if err != nil || row.Sandbox != "sbx-1" || !row.Confined || row.Reason != "" || !row.StartedAt.Equal(f.now) {
			t.Fatalf("recorded %+v err %v", row, err)
		}
		got, ok, err := f.conf.Sandbox(ctx, run.ID)
		if err != nil || !ok || !got.Confined || !slices.Contains(got.Forge, "github.com") {
			t.Fatalf("Sandbox: %+v ok %v err %v", got, ok, err)
		}
	})

	reasons := []struct {
		name  string
		setup func(f *confineFix, run *domain.Run, facts *carry.Facts)
		want  reason.Reason
	}{
		{"machine", func(_ *confineFix, run *domain.Run, _ *carry.Facts) { run.Machine = "box-2" }, reason.Machine},
		{"no_proxy", func(_ *confineFix, _ *domain.Run, facts *carry.Facts) { facts.HasProxy = false }, reason.NoProxy},
		{"lfs", func(f *confineFix, run *domain.Run, _ *carry.Facts) {
			f.conf = carry.NewConfiner(f.svc, f.db, lfsOf{string(run.Extras[0].WorkspaceID) + "@beef": true}, defaultsOf{}, f.ci)
		}, reason.LFS},
		{"default_branch base", func(_ *confineFix, run *domain.Run, _ *carry.Facts) { run.Branch = "main" }, reason.DefaultBranch},
		{"default_branch forge", func(f *confineFix, _ *domain.Run, _ *carry.Facts) {
			f.conf = carry.NewConfiner(f.svc, f.db, lfsOf{}, defaultsOf{appOrigin: "cloudfield/fix-login"}, f.ci)
		}, reason.DefaultBranch},
		{"account_dir_login", func(_ *confineFix, _ *domain.Run, facts *carry.Facts) {
			facts.Home = func(context.Context) (reason.Reason, string, error) { return reason.AccountDirLogin, "", nil }
		}, reason.AccountDirLogin},
		{"home_links", func(_ *confineFix, _ *domain.Run, facts *carry.Facts) {
			facts.Home = func(context.Context) (reason.Reason, string, error) { return reason.HomeLinks, "", nil }
		}, reason.HomeLinks},
		{"ci_write", func(f *confineFix, _ *domain.Run, _ *carry.Facts) {
			f.ci.modes = map[string]reason.Reason{"acme/app": reason.CIWrite}
		}, reason.CIWrite},
		{"ci_unparsed", func(f *confineFix, _ *domain.Run, _ *carry.Facts) {
			f.ci.modes = map[string]reason.Reason{"acme/app": reason.CIUnparsed}
		}, reason.CIUnparsed},
		{"ci_unknown check failed", func(f *confineFix, _ *domain.Run, _ *carry.Facts) {
			f.ci.err = errors.New("scan the workflows: object not found")
		}, reason.CIUnknown},
	}
	for _, tc := range reasons {
		t.Run(tc.name, func(t *testing.T) {
			f, run := confineFixture(t)
			facts := start
			tc.setup(f, run, &facts)
			c, err := f.conf.Confine(ctx, run, f.ws, facts)
			if err != nil {
				t.Fatal(err)
			}
			if c.Confined || c.Reason != tc.want {
				t.Fatalf("got %+v, want unconfined with reason %q", c, tc.want)
			}
			if !strings.HasPrefix(string(tc.want), "ci_") && len(f.ci.checked) != 0 {
				t.Fatalf("a start that falls back ran the CI check: %q", f.ci.checked)
			}
			c.Sandbox = "sbx-1"
			if err = f.conf.Record(ctx, run.ID, c); err != nil {
				t.Fatal(err)
			}
			row, err := f.db.NewestCarrySandbox(ctx, run.ID)
			if err != nil || row.Confined || row.Reason != string(tc.want) {
				t.Fatalf("recorded %+v err %v, want an unconfined row with reason %q", row, err, tc.want)
			}
			mode, reason, _, _, err := f.svc.ModeOf(ctx, run.ID, true)
			if err != nil || mode != carry.ModeFallback || reason != tc.want {
				t.Fatalf("mode %q reason %q err %v, want fallback with %q", mode, reason, err, tc.want)
			}
			if _, ok, err := f.conf.Sandbox(ctx, run.ID); err != nil || ok {
				t.Fatalf("Sandbox: ok %v err %v, want unconfined", ok, err)
			}
		})
	}

	t.Run("home reason with its detail", func(t *testing.T) {
		f, run := confineFixture(t)
		c, err := f.conf.Confine(ctx, run, f.ws, carry.Facts{HasProxy: true, Home: func(context.Context) (reason.Reason, string, error) {
			return reason.InstallLink, "Detail: made-up link error", nil
		}})
		if err != nil || c.Confined || c.Reason != reason.InstallLink || c.Detail != "Detail: made-up link error" {
			t.Fatalf("got %+v, %v; want install_link with its detail", c, err)
		}
	})

	t.Run("no mark", func(t *testing.T) {
		f, run := confineFixture(t)
		f.marks.Mark(run.ID, false)
		dirAsked := false
		c, err := f.conf.Confine(ctx, run, f.ws, carry.Facts{HasProxy: true, Home: func(context.Context) (reason.Reason, string, error) {
			dirAsked = true
			return "", "", nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		if c.Confined || c.Reason != "" || c.Forge != nil || c.Branches != nil {
			t.Fatalf("got %+v, want the zero Confinement", c)
		}
		if dirAsked {
			t.Fatal("an unmarked run's login was read")
		}
		c.Sandbox = "sbx-1"
		if err = f.conf.Record(ctx, run.ID, c); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.NewestCarrySandbox(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("an unmarked run's start was recorded (err %v)", err)
		}
		if mode, _, _, _, err := f.svc.ModeOf(ctx, run.ID, false); err != nil || mode != carry.ModeOff {
			t.Fatalf("mode %q err %v, want off", mode, err)
		}
	})

	t.Run("mark unreadable", func(t *testing.T) {
		f, run := confineFixture(t)
		f.marks.Err = errors.New("database is locked")
		if _, err := f.conf.Confine(ctx, run, f.ws, start); !errors.Is(err, f.marks.Err) {
			t.Fatalf("got %v, want the store's error", err)
		}
	})

	t.Run("no ci check", func(t *testing.T) {
		f, run := confineFixture(t)
		f.conf = carry.NewConfiner(f.svc, f.db, lfsOf{}, defaultsOf{}, nil)
		if c, err := f.conf.Confine(ctx, run, f.ws, start); err == nil || c.Confined {
			t.Fatalf("got %+v, %v; want an error and no confinement", c, err)
		}
		f.marks.Mark(run.ID, false)
		if _, err := f.conf.Confine(ctx, run, f.ws, start); err != nil {
			t.Fatalf("an unmarked run with no CI check: %v", err)
		}
	})

	t.Run("workspace unreadable", func(t *testing.T) {
		f, run := confineFixture(t)
		read := errors.New("disk I/O error")
		f.conf = carry.NewConfiner(f.svc, failingWorkspaces{read}, lfsOf{}, defaultsOf{}, f.ci)
		if _, err := f.conf.Confine(ctx, run, f.ws, start); !errors.Is(err, read) {
			t.Fatalf("got %v, want the store's error", err)
		}
	})
}

// TestChildOfConfinedSessionIsWanted holds that a session created by a
// confined one is to be confined whoever owns it, and one created by an
// unconfined one is not.
func TestChildOfConfinedSessionIsWanted(t *testing.T) {
	ctx := context.Background()
	f, parent := confineFixture(t)
	f.marks.Mark(parent.ID, false)
	child := &domain.Run{ID: "run-child", WorkspaceID: parent.WorkspaceID, MemberID: f.other.ID, ParentRunID: parent.ID}
	if wanted, err := f.conf.Wanted(ctx, child); err != nil || wanted {
		t.Fatalf("child of a session with no sandbox row: wanted %v err %v", wanted, err)
	}
	if err := f.conf.Record(ctx, parent.ID, carry.Confinement{Confined: true, Sandbox: "sbx-1"}); err != nil {
		t.Fatal(err)
	}
	if wanted, err := f.conf.Wanted(ctx, child); err != nil || !wanted {
		t.Fatalf("child of a confined session: wanted %v err %v", wanted, err)
	}
	f.start(t, parent.ID, "sbx-2", false, reason.Machine)
	if wanted, err := f.conf.Wanted(ctx, child); err != nil || wanted {
		t.Fatalf("child of a session whose newest sandbox is unconfined: wanted %v err %v", wanted, err)
	}
}

// TestASubsessionOfACarriedTreeIsWantedBeforeItIsInserted holds that a
// subsession about to start under a carried tree is to be confined even
// while its parent runs unconfined: before its insert, its own mark reads
// nothing, so its parent's tree decides, and a spare, whose sandbox
// started unconfined, never stands in for it.
func TestASubsessionOfACarriedTreeIsWantedBeforeItIsInserted(t *testing.T) {
	ctx := context.Background()
	f, parent := confineFixture(t)
	f.start(t, parent.ID, "sbx-1", false, reason.Machine)
	child := &domain.Run{WorkspaceID: parent.WorkspaceID, MemberID: parent.MemberID, ParentRunID: parent.ID}
	if wanted, err := f.conf.Wanted(ctx, child); err != nil || !wanted {
		t.Fatalf("a subsession of a carried tree whose root runs unconfined: wanted %v err %v", wanted, err)
	}
	// Once inserted it reads its own mark: one handed to another member is carried for nobody.
	handed := &domain.Run{ID: "run-handed", WorkspaceID: parent.WorkspaceID, MemberID: f.other.ID, ParentRunID: parent.ID}
	if wanted, err := f.conf.Wanted(ctx, handed); err != nil || wanted {
		t.Fatalf("an inserted subsession its own mark leaves unmarked: wanted %v err %v", wanted, err)
	}
	f.marks.Mark(parent.ID, false)
	if wanted, err := f.conf.Wanted(ctx, child); err != nil || wanted {
		t.Fatalf("a subsession of a tree no longer carried: wanted %v err %v", wanted, err)
	}
}

// TestCIChecksReadWithTreeOwnersLogin holds that a confined start reads
// GitHub Actions with the login of its session tree's owner, not of the
// member the session itself belongs to.
func TestCIChecksReadWithTreeOwnersLogin(t *testing.T) {
	ctx := context.Background()
	f, root := confineFixture(t)
	child := f.run(t, f.other.ID)
	if _, _, err := f.db.ReserveChild(ctx, &domain.ChildReservation{
		RunID: child.ID, ParentRunID: root.ID, RootRunID: root.ID, TreeKey: string(root.ID), WorkspaceID: f.ws.ID,
		OwnerID: f.other.ID, AccountID: f.other.ID, Harness: "claude", Mode: domain.LaunchTUI,
		Purpose: "p", Task: "t", IdempotencyKey: "k", RequestHash: "h",
	}); err != nil {
		t.Fatal(err)
	}
	child.Branch, child.BaseBranch, child.BaseCommit = "cloudfield/fix-login-child", "main", "c0ffee"
	f.marks.Mark(child.ID, true)
	c, err := f.conf.Confine(ctx, child, f.ws, carry.Facts{HasProxy: true})
	if err != nil || !c.Confined {
		t.Fatalf("child start: %+v %v", c, err)
	}
	want := []string{"acme/app|" + string(f.ws.ID) + "|c0ffee|" + string(f.owner.ID)}
	if !slices.Equal(f.ci.checked, want) {
		t.Fatalf("CI checks %q, want %q", f.ci.checked, want)
	}
}

// TestCarryRebuiltVMReusesRuntimeID holds that a second start of a run in
// a sandbox of the same id is recorded and read as the newest.
func TestCarryRebuiltVMReusesRuntimeID(t *testing.T) {
	ctx := context.Background()
	f, run := confineFixture(t)
	c, err := f.conf.Confine(ctx, run, f.ws, carry.Facts{HasProxy: true})
	if err != nil || !c.Confined {
		t.Fatalf("marked start: %+v %v", c, err)
	}
	c.Sandbox = "vm-run"
	if err = f.conf.Record(ctx, run.ID, c); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	if err = f.conf.Record(ctx, run.ID, carry.Confinement{Sandbox: "vm-run", Reason: reason.Machine}); err != nil {
		t.Fatalf("second start in the same sandbox: %v", err)
	}
	row, err := f.db.NewestCarrySandbox(ctx, run.ID)
	if err != nil || row.Confined || row.Reason != string(reason.Machine) {
		t.Fatalf("newest row %+v %v, want the second start's fallback", row, err)
	}
	if got, ok, serr := f.conf.Sandbox(ctx, run.ID); serr != nil || ok {
		t.Fatalf("sandbox after the second start: %+v %v %v", got, ok, serr)
	}
}

// TestUnmarkedRestartAfterConfinedStaysConfined holds that a sandbox
// started after the run's tree was unmarked is confined again, as the run
// started confined before, and a run that was never marked gets no row.
func TestUnmarkedRestartAfterConfinedStaysConfined(t *testing.T) {
	ctx := context.Background()
	f, run := confineFixture(t)
	start := carry.Facts{HasProxy: true}
	c, err := f.conf.Confine(ctx, run, f.ws, start)
	if err != nil || !c.Confined {
		t.Fatalf("marked start: %+v %v", c, err)
	}
	c.Sandbox = "sbx-1"
	if err = f.conf.Record(ctx, run.ID, c); err != nil {
		t.Fatal(err)
	}
	f.marks.Mark(run.ID, false)
	c, err = f.conf.Confine(ctx, run, f.ws, start)
	if err != nil || !c.Confined {
		t.Fatalf("unmarked start: %+v %v", c, err)
	}
	c.Sandbox = "sbx-2"
	if err = f.conf.Record(ctx, run.ID, c); err != nil {
		t.Fatal(err)
	}
	if got, ok, serr := f.conf.Sandbox(ctx, run.ID); serr != nil || !ok || got.Sandbox != "sbx-2" {
		t.Fatalf("sandbox after the unmarked start: %+v %v %v", got, ok, serr)
	}
	child := &domain.Run{ID: "run-child", WorkspaceID: run.WorkspaceID, MemberID: f.other.ID, ParentRunID: run.ID}
	if wanted, werr := f.conf.Wanted(ctx, child); werr != nil || !wanted {
		t.Fatalf("child after the unmarked start: wanted %v err %v", wanted, werr)
	}
	never := f.run(t, f.owner.ID)
	if err = f.conf.Record(ctx, never.ID, carry.Confinement{Sandbox: "sbx-3"}); err != nil {
		t.Fatal(err)
	}
	if row, err := f.db.NewestCarrySandbox(ctx, never.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a run never marked has a row %+v (err %v)", row, err)
	}
}

// newestReads counts the newest-sandbox reads a Confiner makes.
type newestReads struct {
	store.CarryStore
	mu sync.Mutex
	n  int
}

func (s *newestReads) NewestCarrySandbox(ctx context.Context, run domain.RunID) (store.CarrySandbox, error) {
	s.mu.Lock()
	s.n++
	s.mu.Unlock()
	return s.CarryStore.NewestCarrySandbox(ctx, run)
}

func (s *newestReads) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

// TestNeverMarkedRunReadsNoSandbox holds that the proxy's and the
// endpoint's question about a run never marked, and the record of its
// sandbox start, read no sandbox row.
func TestNeverMarkedRunReadsNoSandbox(t *testing.T) {
	ctx := context.Background()
	f, run := confineFixture(t)
	reads := &newestReads{CarryStore: f.db}
	conf := carry.NewConfiner(carry.NewService(reads, f.marks, nil), f.db, lfsOf{}, defaultsOf{appOrigin: "main"}, f.ci)
	never := f.run(t, f.owner.ID)
	for range 3 {
		if c, ok, err := conf.Sandbox(ctx, never.ID); err != nil || ok {
			t.Fatalf("sandbox of a run never marked: %+v %v %v", c, ok, err)
		}
	}
	if err := conf.Record(ctx, never.ID, carry.Confinement{Sandbox: "sbx-0"}); err != nil {
		t.Fatal(err)
	}
	if n := reads.count(); n != 0 {
		t.Fatalf("a run never marked made %d sandbox reads, want none", n)
	}
	c, err := conf.Confine(ctx, run, f.ws, carry.Facts{HasProxy: true})
	if err != nil || !c.Confined {
		t.Fatalf("marked start: %+v %v", c, err)
	}
	c.Sandbox = "sbx-1"
	if err = conf.Record(ctx, run.ID, c); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := conf.Sandbox(ctx, run.ID); err != nil || !ok || got.Sandbox != "sbx-1" {
		t.Fatalf("sandbox of the confined run: %+v %v %v", got, ok, err)
	}
}

func TestOriginHost(t *testing.T) {
	for origin, want := range map[string]string{
		"https://github.com/acme/app.git":      "github.com",
		"https://user:pw@GitHub.com./acme/app": "github.com",
		"git@git.example.test:acme/lib.git":    "git.example.test",
		"ssh://git@git.example.test:2222/x":    "git.example.test",
		"git.example.test:acme/lib.git":        "git.example.test",
		"/srv/repos/app.git":                   "",
		"":                                     "",
	} {
		if got := carry.OriginHost(origin); got != want {
			t.Errorf("OriginHost(%q) = %q, want %q", origin, got, want)
		}
	}
}

// TestCarryGitHub443OriginScans holds that an origin naming github.com
// with its port reads as that repository in the GitHub Actions check.
func TestCarryGitHub443OriginScans(t *testing.T) {
	ctx := context.Background()
	f, run := confineFixture(t)
	const origin = "https://github.com:443/acme/app.git"
	f.ws.Origin = origin
	if err := f.db.SetWorkspaceOrigin(ctx, f.ws.ID, origin); err != nil {
		t.Fatal(err)
	}
	f.conf = carry.NewConfiner(f.svc, f.db, lfsOf{}, defaultsOf{origin: "main"}, f.ci)
	c, err := f.conf.Confine(ctx, run, f.ws, carry.Facts{HasProxy: true})
	if err != nil || !c.Confined {
		t.Fatalf("start: %+v %v", c, err)
	}
	if want := "acme/app|" + string(f.ws.ID) + "|c0ffee|" + string(f.owner.ID); len(f.ci.checked) == 0 || f.ci.checked[0] != want {
		t.Fatalf("CI checks %q, want the first %q", f.ci.checked, want)
	}
}

// ownerDefault answers the default branch of origin only to member.
type ownerDefault struct {
	member         domain.MemberID
	origin, branch string
}

func (d ownerDefault) DefaultBranch(_ context.Context, member domain.MemberID, origin string) (string, error) {
	if member != d.member || origin != d.origin {
		return "", nil
	}
	return d.branch, nil
}

// TestDefaultBranchReadWithTreeOwnersLogin holds that the forge's default
// branch is read with the login of the session tree's owner, not the
// subsession's own member.
func TestDefaultBranchReadWithTreeOwnersLogin(t *testing.T) {
	ctx := context.Background()
	f, root := confineFixture(t)
	child := f.run(t, f.other.ID)
	if _, _, err := f.db.ReserveChild(ctx, &domain.ChildReservation{
		RunID: child.ID, ParentRunID: root.ID, RootRunID: root.ID, TreeKey: string(root.ID), WorkspaceID: f.ws.ID,
		OwnerID: f.other.ID, AccountID: f.other.ID, Harness: "claude", Mode: domain.LaunchTUI,
		Purpose: "p", Task: "t", IdempotencyKey: "k", RequestHash: "h",
	}); err != nil {
		t.Fatal(err)
	}
	child.Branch, child.BaseBranch, child.BaseCommit = "trunk", "main", "c0ffee"
	f.marks.Mark(child.ID, true)
	f.conf = carry.NewConfiner(f.svc, f.db, lfsOf{}, ownerDefault{member: f.owner.ID, origin: appOrigin, branch: "trunk"}, f.ci)
	c, err := f.conf.Confine(ctx, child, f.ws, carry.Facts{HasProxy: true})
	if err != nil || c.Confined || c.Reason != reason.DefaultBranch {
		t.Fatalf("child start on the forge's default branch: %+v %v, want fallback for %s", c, err, reason.DefaultBranch)
	}
}

func TestHeldErrorPutsTheDetailOnItsOwnLine(t *testing.T) {
	for _, parent := range []bool{false, true} {
		err := &carry.HeldError{Reason: reason.HomeLinks, Detail: "File: ~/.claude/.credentials.json", Parent: parent}
		sentence, detail, ok := strings.Cut(err.Error(), "\n")
		if !ok || detail != "File: ~/.claude/.credentials.json" || !strings.Contains(sentence, reason.HomeLinks.Words()) {
			t.Errorf("parent %v: %q", parent, err.Error())
		}
		if got := (&carry.HeldError{Reason: reason.HomeLinks, Parent: parent}).Error(); strings.Contains(got, "\n") {
			t.Errorf("parent %v, no detail: %q", parent, got)
		}
	}
}

// TestHeldStartNamesTheHomeFile holds that a start refused for a reason of
// the home carries the line naming the home file that gave it.
func TestHeldStartNamesTheHomeFile(t *testing.T) {
	ctx := context.Background()
	f, run := confineFixture(t)
	c, err := f.conf.Confine(ctx, run, f.ws, carry.Facts{HasProxy: true})
	if err != nil || !c.Confined {
		t.Fatalf("marked start: %+v %v", c, err)
	}
	c.Sandbox = "sbx-1"
	if err = f.conf.Record(ctx, run.ID, c); err != nil {
		t.Fatal(err)
	}
	_, err = f.conf.Confine(ctx, run, f.ws, carry.Facts{HasProxy: true, Home: func(context.Context) (reason.Reason, string, error) {
		return reason.HomeLinks, "File: ~/.bashrc", nil
	}})
	held, ok := errors.AsType[*carry.HeldError](err)
	if !ok || held.Reason != reason.HomeLinks || held.Detail != "File: ~/.bashrc" || !strings.HasSuffix(err.Error(), "\nFile: ~/.bashrc") {
		t.Fatalf("start with a linked .bashrc = %v, want a refusal naming .bashrc", err)
	}
}

// TestCarrySandboxTellsRebuildsApart holds that two confined starts of a
// run in sandboxes of one runtime ID read back with their own start times.
func TestCarrySandboxTellsRebuildsApart(t *testing.T) {
	ctx := context.Background()
	f, run := confineFixture(t)
	var starts []time.Time
	for range 2 {
		c, err := f.conf.Confine(ctx, run, f.ws, carry.Facts{HasProxy: true})
		if err != nil || !c.Confined {
			t.Fatalf("marked start: %+v %v", c, err)
		}
		c.Sandbox = "vm-run"
		if err = f.conf.Record(ctx, run.ID, c); err != nil {
			t.Fatal(err)
		}
		got, ok, err := f.conf.Sandbox(ctx, run.ID)
		if err != nil || !ok || got.Sandbox != "vm-run" || !got.StartedAt.Equal(f.now) {
			t.Fatalf("Sandbox = %+v, %v, %v; want vm-run started at %v", got, ok, err, f.now)
		}
		starts = append(starts, got.StartedAt)
		f.now = f.now.Add(time.Minute)
	}
	if starts[0].Equal(starts[1]) {
		t.Errorf("two starts in one runtime ID read back at the same time %v", starts[0])
	}
}
