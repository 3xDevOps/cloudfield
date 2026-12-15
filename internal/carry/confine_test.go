package carry

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type marksFake struct {
	marked map[domain.RunID]bool
	err    error
}

func (m *marksFake) Marked(_ context.Context, run domain.RunID) (bool, error) {
	return m.marked[run], m.err
}

type storeFake struct {
	runs       map[domain.RunID]*domain.Run
	workspaces map[domain.WorkspaceID]*domain.Workspace
	sandboxes  []store.CarrySandbox
	readErr    error
}

func (s *storeFake) GetRun(_ context.Context, id domain.RunID) (*domain.Run, error) {
	if r, ok := s.runs[id]; ok {
		return r, nil
	}
	return nil, store.ErrNotFound
}

func (s *storeFake) GetWorkspace(_ context.Context, id domain.WorkspaceID) (*domain.Workspace, error) {
	if ws, ok := s.workspaces[id]; ok {
		return ws, nil
	}
	return nil, store.ErrNotFound
}

func (s *storeFake) PutCarrySandbox(_ context.Context, row store.CarrySandbox) error {
	s.sandboxes = append(s.sandboxes, row)
	return nil
}

func (s *storeFake) NewestCarrySandbox(_ context.Context, run domain.RunID) (store.CarrySandbox, error) {
	if s.readErr != nil {
		return store.CarrySandbox{}, s.readErr
	}
	for _, row := range slices.Backward(s.sandboxes) {
		if row.RunID == string(run) {
			return row, nil
		}
	}
	return store.CarrySandbox{}, store.ErrNotFound
}

type reposFake map[string]bool

func (r reposFake) UsesLFS(_ context.Context, ws domain.WorkspaceID, commit string) (bool, error) {
	return r[string(ws)+"@"+commit], nil
}

type forgeFake map[string]string

func (f forgeFake) DefaultBranch(_ context.Context, _ domain.MemberID, origin string) (string, error) {
	return f[origin], nil
}

func confineFixture() (*Service, *marksFake, *storeFake, *domain.Run, *domain.Workspace) {
	ws := &domain.Workspace{ID: "ws-app", Origin: "https://github.com/acme/app.git", BaseBranch: "main"}
	extra := &domain.Workspace{ID: "ws-lib", Origin: "git@git.example.test:acme/lib.git", BaseBranch: "main"}
	run := &domain.Run{
		ID: "run-1", WorkspaceID: ws.ID, MemberID: "mem-ann",
		Branch: "cloudfield/fix-login", BaseBranch: "main", BaseCommit: "c0ffee",
		Extras: []domain.RunRepo{{WorkspaceID: extra.ID, Branch: "cloudfield/fix-login-lib", BaseBranch: "main", BaseCommit: "beef"}},
	}
	marks := &marksFake{marked: map[domain.RunID]bool{run.ID: true}}
	st := &storeFake{
		runs:       map[domain.RunID]*domain.Run{run.ID: run},
		workspaces: map[domain.WorkspaceID]*domain.Workspace{ws.ID: ws, extra.ID: extra},
	}
	s := New(marks, st, reposFake{}, forgeFake{ws.Origin: "main"})
	s.now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	return s, marks, st, run, ws
}

// TestConfinementGateWalk drives every outcome of the confinement decision
// at a sandbox start. None of them waits on a person.
func TestConfinementGateWalk(t *testing.T) {
	ctx := context.Background()
	start := Facts{HasProxy: true}

	t.Run("confined", func(t *testing.T) {
		s, _, _, run, ws := confineFixture()
		c, err := s.Decide(ctx, run, ws, start)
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
		if c.Branches["ws-app"] != "cloudfield/fix-login" || c.Branches["ws-lib"] != "cloudfield/fix-login-lib" {
			t.Fatalf("branches %v", c.Branches)
		}
	})

	reasons := []struct {
		name  string
		setup func(s *Service, run *domain.Run, f *Facts)
		want  Reason
	}{
		{"machine", func(_ *Service, run *domain.Run, _ *Facts) { run.Machine = "box-2" }, ReasonMachine},
		{"no_proxy", func(_ *Service, _ *domain.Run, f *Facts) { f.HasProxy = false }, ReasonNoProxy},
		{"lfs", func(s *Service, _ *domain.Run, _ *Facts) { s.repos = reposFake{"ws-lib@beef": true} }, ReasonLFS},
		{"default_branch base", func(_ *Service, run *domain.Run, _ *Facts) { run.Branch = "main" }, ReasonDefaultBranch},
		{"default_branch forge", func(s *Service, run *domain.Run, _ *Facts) {
			s.forge = forgeFake{"https://github.com/acme/app.git": "cloudfield/fix-login"}
		}, ReasonDefaultBranch},
		{"account_dir_login", func(_ *Service, _ *domain.Run, f *Facts) {
			f.DirLogin = func(context.Context) (bool, error) { return true, nil }
		}, ReasonAccountDirLogin},
	}
	for _, tc := range reasons {
		t.Run(tc.name, func(t *testing.T) {
			s, _, st, run, ws := confineFixture()
			f := start
			tc.setup(s, run, &f)
			c, err := s.Decide(ctx, run, ws, f)
			if err != nil {
				t.Fatal(err)
			}
			if c.Confined || c.Reason != tc.want {
				t.Fatalf("got %+v, want unconfined with reason %q", c, tc.want)
			}
			c.Sandbox = "sbx-1"
			if err = s.Record(ctx, run.ID, c); err != nil {
				t.Fatal(err)
			}
			if len(st.sandboxes) != 1 || st.sandboxes[0].Confined || st.sandboxes[0].Reason != string(tc.want) {
				t.Fatalf("recorded %+v, want one unconfined row with reason %q", st.sandboxes, tc.want)
			}
			if _, ok, err := s.Sandbox(ctx, run.ID); err != nil || ok {
				t.Fatalf("Sandbox: ok %v err %v, want unconfined", ok, err)
			}
		})
	}

	t.Run("no mark", func(t *testing.T) {
		s, marks, st, run, ws := confineFixture()
		marks.marked = nil
		dirAsked := false
		c, err := s.Decide(ctx, run, ws, Facts{HasProxy: true, DirLogin: func(context.Context) (bool, error) {
			dirAsked = true
			return false, nil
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
		if err = s.Record(ctx, run.ID, c); err != nil {
			t.Fatal(err)
		}
		if len(st.sandboxes) != 0 {
			t.Fatalf("recorded %+v for an unmarked run", st.sandboxes)
		}
	})

	t.Run("mark unreadable", func(t *testing.T) {
		s, marks, _, run, ws := confineFixture()
		marks.err = errors.New("database is locked")
		if _, err := s.Decide(ctx, run, ws, start); err == nil || !errors.Is(err, marks.err) {
			t.Fatalf("got %v, want the store's error", err)
		}
	})

	t.Run("parent sandbox unreadable", func(t *testing.T) {
		s, marks, st, run, ws := confineFixture()
		marks.marked = nil
		run.ParentRunID = "run-parent"
		st.readErr = errors.New("disk I/O error")
		if _, err := s.Decide(ctx, run, ws, start); err == nil || !errors.Is(err, st.readErr) {
			t.Fatalf("got %v, want the store's error", err)
		}
	})

	t.Run("record and read back", func(t *testing.T) {
		s, _, st, run, ws := confineFixture()
		c, err := s.Decide(ctx, run, ws, start)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.Record(ctx, run.ID, c); err == nil {
			t.Fatal("recorded a confinement with no sandbox")
		}
		c.Sandbox = "sbx-1"
		if err = s.Record(ctx, run.ID, c); err != nil {
			t.Fatal(err)
		}
		row := st.sandboxes[0]
		if row.RunID != "run-1" || row.Sandbox != "sbx-1" || !row.Confined || !row.StartedAt.Equal(time.Unix(1_800_000_000, 0)) {
			t.Fatalf("recorded %+v", row)
		}
		got, ok, err := s.Sandbox(ctx, run.ID)
		if err != nil || !ok || !got.Confined || !slices.Contains(got.Forge, "github.com") {
			t.Fatalf("Sandbox: %+v ok %v err %v", got, ok, err)
		}
	})
}

// TestChildOfConfinedSessionIsWanted holds that a session created by a
// confined one is confined whoever owns it, and one created by an
// unconfined one is not.
func TestChildOfConfinedSessionIsWanted(t *testing.T) {
	ctx := context.Background()
	s, marks, st, run, _ := confineFixture()
	marks.marked = nil
	child := &domain.Run{ID: "run-child", WorkspaceID: run.WorkspaceID, MemberID: "mem-bob", ParentRunID: run.ID}
	if wanted, err := s.Wanted(ctx, child); err != nil || wanted {
		t.Fatalf("child of a session with no sandbox row: wanted %v err %v", wanted, err)
	}
	st.sandboxes = append(st.sandboxes, store.CarrySandbox{RunID: string(run.ID), Sandbox: "sbx-1", Confined: true})
	if wanted, err := s.Wanted(ctx, child); err != nil || !wanted {
		t.Fatalf("child of a confined session: wanted %v err %v", wanted, err)
	}
	st.sandboxes = append(st.sandboxes, store.CarrySandbox{RunID: string(run.ID), Sandbox: "sbx-2", Reason: string(ReasonMachine)})
	if wanted, err := s.Wanted(ctx, child); err != nil || wanted {
		t.Fatalf("child of a session whose newest sandbox is unconfined: wanted %v err %v", wanted, err)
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
		if got := OriginHost(origin); got != want {
			t.Errorf("OriginHost(%q) = %q, want %q", origin, got, want)
		}
	}
}
