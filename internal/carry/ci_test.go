package carry

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type ciStoreFake struct {
	mu         sync.Mutex
	rows       map[string]store.CarryRepoCI
	runs       map[domain.RunID]*domain.Run
	workspaces map[domain.WorkspaceID]*domain.Workspace
}

func (f *ciStoreFake) GetRun(_ context.Context, id domain.RunID) (*domain.Run, error) {
	if run, ok := f.runs[id]; ok {
		return run, nil
	}
	return nil, store.ErrNotFound
}

func (f *ciStoreFake) GetWorkspace(_ context.Context, id domain.WorkspaceID) (*domain.Workspace, error) {
	if ws, ok := f.workspaces[id]; ok {
		return ws, nil
	}
	return nil, store.ErrNotFound
}

func (f *ciStoreFake) CarryRepoCI(_ context.Context, repository string) (*store.CarryRepoCI, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[repository]
	if !ok {
		return nil, store.ErrNotFound
	}
	return &row, nil
}

func (f *ciStoreFake) row(repository string) store.CarryRepoCI {
	row, ok := f.rows[repository]
	if !ok {
		row = store.CarryRepoCI{Repository: repository, Default: "unknown"}
	}
	return row
}

func (f *ciStoreFake) RecordCarryRepoScan(_ context.Context, repository, baseCommit string, explicitWrite, unparsed bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := f.row(repository)
	row.BaseCommit, row.ExplicitWrite, row.Unparsed = baseCommit, explicitWrite, unparsed
	f.rows[repository] = row
	return nil
}

func (f *ciStoreFake) RecordCarryRepoRead(_ context.Context, repository, workflowDefault string, by domain.MemberID, at time.Time, readErr string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, stored := f.rows[repository]
	row := f.row(repository)
	if readErr == "" || !stored {
		row.Default, row.ReadBy = workflowDefault, by
	}
	row.ReadAt, row.Error = at, readErr
	f.rows[repository] = row
	return nil
}

func (f *ciStoreFake) StateCarryRepoCI(_ context.Context, repository, stated string, by domain.MemberID, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := f.row(repository)
	row.Stated, row.StatedBy, row.StatedAt = stated, by, at
	f.rows[repository] = row
	return nil
}

type treeFake map[string]string

func (f treeFake) TreeAt(_ context.Context, _ domain.WorkspaceID, commit, dir string) ([]gitengine.TreeEntry, error) {
	if commit != "abc123" || dir != ".github/workflows" {
		return nil, errors.New("unexpected tree read")
	}
	var entries []gitengine.TreeEntry
	for name := range f {
		entries = append(entries, gitengine.TreeEntry{Name: name, Kind: "file"})
	}
	return entries, nil
}

func (f treeFake) ReadAt(_ context.Context, _ domain.WorkspaceID, commit, path string, _ int) (gitengine.FileRead, error) {
	if commit != "abc123" {
		return gitengine.FileRead{}, errors.New("unexpected file read")
	}
	return gitengine.FileRead{Content: []byte(f[path[len(".github/workflows/"):]])}, nil
}

// commitTrees is a repository whose workflow files differ by commit.
type commitTrees map[string]treeFake

func (f commitTrees) TreeAt(ctx context.Context, ws domain.WorkspaceID, commit, dir string) ([]gitengine.TreeEntry, error) {
	tree, ok := f[commit]
	if !ok {
		return nil, errors.New("no commit " + commit)
	}
	return tree.TreeAt(ctx, ws, "abc123", dir)
}

func (f commitTrees) ReadAt(ctx context.Context, ws domain.WorkspaceID, commit, path string, maxBytes int) (gitengine.FileRead, error) {
	tree, ok := f[commit]
	if !ok {
		return gitengine.FileRead{}, errors.New("no commit " + commit)
	}
	return tree.ReadAt(ctx, ws, "abc123", path, maxBytes)
}

// TestCarryCIUsesPinnedBase: a start's mode comes from the workflow files at
// the exact commit it starts from, whatever another start scanned.
func TestCarryCIUsesPinnedBase(t *testing.T) {
	clean, writes := strings.Repeat("a", 40), strings.Repeat("b", 40)
	st := &ciStoreFake{rows: map[string]store.CarryRepoCI{}}
	ci := NewCI(st, commitTrees{clean: {"ci.yml": cleanWorkflow}, writes: {"ci.yml": "on: push\npermissions: write-all\n"}}, &readerFake{value: "read"})
	if err := st.RecordCarryRepoRead(t.Context(), "acme/app", "read", "mem-1", time.Now(), ""); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		commit string
		mode   Mode
	}{{clean, ModeConfined}, {writes, ModeFallback}, {clean, ModeConfined}} {
		mode, why, err := ci.CheckMode(t.Context(), "acme/app", "ws-1", step.commit, "mem-1")
		if err != nil || mode != step.mode {
			t.Fatalf("start at %s: %s, %s, %v; want %s", step.commit, mode, why, err, step.mode)
		}
		if row := st.rows["acme/app"]; row.BaseCommit != step.commit {
			t.Fatalf("scan recorded at %s, want %s", row.BaseCommit, step.commit)
		}
	}
	if _, _, err := ci.CheckMode(t.Context(), "acme/app", "ws-1", writes, "mem-1"); err != nil {
		t.Fatal(err)
	}
	if mode, why, err := ci.CIMode(t.Context(), "acme/app"); err != nil || mode != ModeConfined {
		t.Fatalf("a stored scan decided a later read: %s, %s, %v", mode, why, err)
	}
	if _, _, err := ci.CheckMode(t.Context(), "acme/app", "ws-1", "main", "mem-1"); err == nil {
		t.Fatal("a branch name was scanned in place of a commit")
	}
	ci.reads.Wait()
}

type readerFake struct {
	mu    sync.Mutex
	value string
	err   error
	reads int
}

func (f *readerFake) WorkflowPermission(context.Context, domain.MemberID, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.value, f.err
}

const cleanWorkflow = "on: [push, pull_request]\npermissions:\n  contents: read\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps: [{run: make test}]\n"

// TestRepoFallbackGateWalk walks every repository check, the triggers
// that count, the read's failures, the cache age and a repository with no
// GitHub origin.
func TestRepoFallbackGateWalk(t *testing.T) {
	type want struct {
		mode Mode
		why  reason.Reason
	}
	walk := func(t *testing.T, files treeFake, read string, readErr error, stated string) (want, *ciStoreFake, *readerFake) {
		t.Helper()
		st, reader := &ciStoreFake{rows: map[string]store.CarryRepoCI{}}, &readerFake{value: read, err: readErr}
		ci := NewCI(st, files, reader)
		if stated != "" {
			if err := ci.State(t.Context(), "acme/app", stated, "mem-admin"); err != nil {
				t.Fatal(err)
			}
		}
		if err := ci.Check(t.Context(), "acme/app", "ws-1", "main", "abc123", "mem-1"); err != nil {
			t.Fatal(err)
		}
		ci.reads.Wait()
		mode, why, err := ci.CheckMode(t.Context(), "acme/app", "ws-1", "abc123", "mem-1")
		if err != nil {
			t.Fatal(err)
		}
		return want{mode, why}, st, reader
	}
	clean := treeFake{"test.yml": cleanWorkflow}
	for _, tc := range []struct {
		name    string
		files   treeFake
		read    string
		readErr error
		stated  string
		want    want
	}{
		{"read write", clean, "write", nil, "", want{ModeFallback, reason.CIWrite}},
		{"read write over stated read", clean, "write", nil, "read", want{ModeFallback, reason.CIWrite}},
		{"read read", clean, "read", nil, "", want{ModeConfined, ""}},
		{"read read over stated write", clean, "read", nil, "write", want{ModeConfined, ""}},
		{"unknown stated write", clean, "unknown", nil, "write", want{ModeFallback, reason.CIWrite}},
		{"unknown stated read", clean, "unknown", nil, "read", want{ModeConfined, ""}},
		{"unknown nothing stated", clean, "unknown", nil, "", want{unknownWorkflowDefault, reason.CIUnknown}},
		{"network error", clean, "", errors.New("github: API request failed"), "", want{unknownWorkflowDefault, reason.CIUnknown}},
		{"no workflows", treeFake{}, "read", nil, "", want{ModeConfined, ""}},
		{"push write-all", treeFake{"a.yml": "on: push\npermissions: write-all\n"}, "read", nil, "", want{ModeFallback, reason.CIWrite}},
		{"pull_request scope write", treeFake{"a.yaml": "on:\n  pull_request:\n    branches: [main]\npermissions:\n  contents: write\n"}, "read", nil, "", want{ModeFallback, reason.CIWrite}},
		{"pull_request_target job write", treeFake{"a.yml": "on: [pull_request_target]\njobs:\n  label:\n    permissions:\n      pull-requests: write\n"}, "read", nil, "read", want{ModeFallback, reason.CIWrite}},
		{"write on another trigger only", treeFake{"a.yml": "on: workflow_dispatch\npermissions: write-all\n"}, "read", nil, "", want{ModeConfined, ""}},
		{"does not parse", treeFake{"a.yml": "on: [push\npermissions: {"}, "read", nil, "", want{ModeFallback, reason.CIUnparsed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, st, reader := walk(t, tc.files, tc.read, tc.readErr, tc.stated)
			if got != tc.want {
				t.Fatalf("mode = %+v, want %+v", got, tc.want)
			}
			row := st.rows["acme/app"]
			by := domain.MemberID("mem-1")
			if tc.read != "read" && tc.read != "write" {
				by = ""
			}
			if reader.reads != 1 || row.ReadBy != by || row.BaseCommit != "abc123" {
				t.Fatalf("reads = %d, row = %+v", reader.reads, row)
			}
			if tc.readErr != nil && (row.Default != "unknown" || row.Error != tc.readErr.Error()) {
				t.Fatalf("a failed read was stored as %+v", row)
			}
		})
	}

	t.Run("stale cache is read again", func(t *testing.T) {
		st, reader := &ciStoreFake{rows: map[string]store.CarryRepoCI{}}, &readerFake{value: "read"}
		ci := NewCI(st, clean, reader)
		now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
		ci.now = func() time.Time { return now }
		if err := st.RecordCarryRepoRead(t.Context(), "acme/app", "write", "mem-1", now.Add(-23*time.Hour), ""); err != nil {
			t.Fatal(err)
		}
		if err := ci.Check(t.Context(), "acme/app", "ws-1", "main", "abc123", "mem-1"); err != nil {
			t.Fatal(err)
		}
		ci.reads.Wait()
		if reader.reads != 0 {
			t.Fatal("a fresh read was read again")
		}
		now = now.Add(2 * time.Hour)
		if err := ci.Check(t.Context(), "acme/app", "ws-1", "main", "abc123", "mem-1"); err != nil {
			t.Fatal(err)
		}
		ci.reads.Wait()
		if mode, _, _ := ci.CIMode(t.Context(), "acme/app"); reader.reads != 1 || mode != ModeConfined {
			t.Fatalf("stale read: reads = %d, mode = %s", reader.reads, mode)
		}
	})

	for name, reader := range map[string]*readerFake{
		"refused re-read keeps write": {value: "unknown"},
		"failed re-read keeps write":  {value: "", err: errors.New("github: API request failed")},
	} {
		t.Run(name, func(t *testing.T) {
			st := &ciStoreFake{rows: map[string]store.CarryRepoCI{},
				runs:       map[domain.RunID]*domain.Run{"run-1": {ID: "run-1", WorkspaceID: "ws-1"}},
				workspaces: map[domain.WorkspaceID]*domain.Workspace{"ws-1": {ID: "ws-1", Origin: "https://github.com/acme/app.git"}}}
			ci := NewCI(st, clean, reader)
			now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
			ci.now = func() time.Time { return now }
			if err := st.RecordCarryRepoRead(t.Context(), "acme/app", "write", "mem-1", now.Add(-25*time.Hour), ""); err != nil {
				t.Fatal(err)
			}
			if err := ci.Check(t.Context(), "acme/app", "ws-1", "main", "abc123", "mem-2"); err != nil {
				t.Fatal(err)
			}
			ci.reads.Wait()
			row := st.rows["acme/app"]
			if reader.reads != 1 || row.Default != "write" || row.ReadBy != "mem-1" || row.Error == "" || !row.ReadAt.Equal(now) {
				t.Fatalf("reads = %d, row = %+v", reader.reads, row)
			}
			if why, fallback, err := ci.Fallback(t.Context(), "run-1"); err != nil || !fallback || why != reason.CIWrite {
				t.Fatalf("after the failed read: %s, %v, %v", why, fallback, err)
			}
		})
	}

	t.Run("not yet read", func(t *testing.T) {
		ci := NewCI(&ciStoreFake{rows: map[string]store.CarryRepoCI{}}, clean, &readerFake{})
		if mode, why, err := ci.CIMode(t.Context(), "acme/app"); err != nil || mode != unknownWorkflowDefault || why != reason.CIUnknown {
			t.Fatalf("not yet read: %s, %s, %v", mode, why, err)
		}
	})

	t.Run("no GitHub origin", func(t *testing.T) {
		reader := &readerFake{value: "write"}
		ci := NewCI(&ciStoreFake{rows: map[string]store.CarryRepoCI{}}, treeFake{"a.yml": "on: push\npermissions: write-all\n"}, reader)
		if err := ci.Check(t.Context(), "", "ws-1", "main", "abc123", "mem-1"); err != nil {
			t.Fatal(err)
		}
		ci.reads.Wait()
		if mode, why, err := ci.CIMode(t.Context(), ""); err != nil || mode != ModeConfined || why != "" || reader.reads != 0 {
			t.Fatalf("no origin: %s, %s, %v, reads %d", mode, why, err, reader.reads)
		}
	})
	t.Run("a run's extra repository", func(t *testing.T) {
		st := &ciStoreFake{rows: map[string]store.CarryRepoCI{},
			runs: map[domain.RunID]*domain.Run{"run-1": {ID: "run-1", WorkspaceID: "ws-1", Extras: []domain.RunRepo{{WorkspaceID: "ws-2"}}}},
			workspaces: map[domain.WorkspaceID]*domain.Workspace{
				"ws-1": {ID: "ws-1", Origin: "https://github.com/acme/app.git"},
				"ws-2": {ID: "ws-2", Origin: "git@github.com:acme/Lib.git"},
			}}
		ci := NewCI(st, clean, &readerFake{})
		if err := st.RecordCarryRepoRead(t.Context(), "acme/app", "read", "mem-1", time.Now(), ""); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordCarryRepoRead(t.Context(), "acme/lib", "read", "mem-1", time.Now(), ""); err != nil {
			t.Fatal(err)
		}
		if why, fallback, err := ci.Fallback(t.Context(), "run-1"); err != nil || fallback {
			t.Fatalf("both read: %s, %v, %v", why, fallback, err)
		}
		if err := st.RecordCarryRepoRead(t.Context(), "acme/lib", "write", "mem-1", time.Now(), ""); err != nil {
			t.Fatal(err)
		}
		if why, fallback, err := ci.Fallback(t.Context(), "run-1"); err != nil || !fallback || why != reason.CIWrite {
			t.Fatalf("extra writes: %s, %v, %v", why, fallback, err)
		}
		if _, _, err := ci.Fallback(t.Context(), "run-gone"); err == nil {
			t.Fatal("an unreadable run gave an answer")
		}
	})
}
