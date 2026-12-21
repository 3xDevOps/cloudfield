//go:build kvm && inventorytrial

package trialdisks

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// fileDisks stands in for the image store: a checkout's disk is a file the
// git engine's own calls make at the path they choose. No VM runs here.
type fileDisks struct{}

func (fileDisks) NewCheckoutDisk(_ context.Context, key string, _ int64, _ func(context.Context) (uint64, error), _ func(context.Context, string) error, path string) (string, error) {
	return key, os.WriteFile(path, []byte("a checkout disk over "+key), 0o600)
}

func (fileDisks) KeepCheckoutDisk(context.Context, string, string, string, int64, func(context.Context) (uint64, error), func(context.Context, string) error) error {
	return nil
}

func (fileDisks) KeptCheckoutDisks(string) ([]string, error) { return nil, nil }

func (fileDisks) ForgetCheckoutDisks(string) error { return nil }

// newFiles is a machine's data directory and its provider, with real git
// and no VM engine.
func newFiles(t *testing.T) *machine {
	t.Helper()
	dir := t.TempDir()
	m := &machine{dir: dir, provider: New(dir, fileDisks{}, trialState)}
	t.Cleanup(func() { _ = m.provider.Close() })
	return m
}

// bind prepares the disks of team's session run at generation from the pack
// staged, on a branch of the session's own, writes the state disk the VM
// engine makes at the create, and returns what the machine then holds.
func (m *machine) bind(t *testing.T, team teamkey.Key, run string, generation int64, staged *hostpb.CheckoutStage) Held {
	t.Helper()
	stage := proto.CloneOf(staged)
	stage.Branch = "trial/" + run
	if err := m.provider.Prepare(t.Context(), hostvm.Binding{Team: team, Run: run, Generation: generation, Create: "create-" + run, Checkout: stage}); err != nil {
		t.Fatal(err)
	}
	held, err := m.provider.Held(team, run, generation)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(held.StateDisk, []byte("a state disk of "+run), 0o600); err != nil {
		t.Fatal(err)
	}
	return held
}

// holds fails the test unless the machine holds exactly held for team's
// session run at generation, with both its disks.
func (m *machine) holds(t *testing.T, team teamkey.Key, run string, generation int64, held Held) {
	t.Helper()
	if now, err := m.provider.Held(team, run, generation); err != nil || now != held {
		t.Errorf("session %s of team %s holds %+v, %v; want %+v", run, team, now, err, held)
	}
	for _, path := range []string{held.CheckoutDisk, held.StateDisk} {
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			t.Errorf("session %s of team %s lost its disk %s: %v", run, team, path, err)
		}
	}
}

func TestRemoveTrialRemovesOnlyItsGeneration(t *testing.T) {
	const run = "run-remove"
	m := newFiles(t)
	ours, others := m.stage(t, trialTeam), m.stage(t, otherTeam)
	held := m.bind(t, trialTeam, run, 1, ours)
	neighbour := m.bind(t, trialTeam, "run-stays", 1, ours)
	theirs := m.bind(t, otherTeam, run, 1, others)
	root, err := m.provider.root(trialTeam)
	if err != nil {
		t.Fatal(err)
	}
	// A later generation's state is not this generation's to remove.
	later := filepath.Join(statePath(root, run, 2), stateDisk)
	if err = os.Mkdir(filepath.Dir(later), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(later, []byte("a later generation's state"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err = m.provider.RemoveTrial(t.Context(), trialTeam, run, 1, held); err != nil {
		t.Fatal(err)
	}
	checkout := filepath.Dir(held.CheckoutDisk)
	for _, path := range []string{held.CheckoutDisk, checkout, checkout + checkoutRecord, held.StateDisk, held.StateDir, recordPath(root, run)} {
		if _, err = os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the removal left %s: %v", path, err)
		}
	}
	if now, heldErr := m.provider.Held(trialTeam, run, 1); heldErr == nil {
		t.Errorf("the removed generation still holds %+v", now)
	}
	m.holds(t, trialTeam, "run-stays", 1, neighbour)
	m.holds(t, otherTeam, run, 1, theirs)
	if _, err = os.Lstat(later); err != nil {
		t.Errorf("a later generation's state went with the removed one: %v", err)
	}
	// The team's repository still holds the base every checkout is cut from.
	m.holds(t, trialTeam, "run-next", 1, m.bind(t, trialTeam, "run-next", 1, ours))

	// Nothing vouches for a second removal.
	if err = m.provider.RemoveTrial(t.Context(), trialTeam, run, 1, held); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a second removal = %v; want it refused for its missing binding", err)
	}
	m.holds(t, trialTeam, "run-stays", 1, neighbour)
	m.holds(t, otherTeam, run, 1, theirs)
}

func TestRemoveTrialRefuses(t *testing.T) {
	const run = "run-remove"
	type call struct {
		ctx        context.Context
		team       teamkey.Key
		run        string
		generation int64
		expected   Held
	}
	// rebind rewrites the binding's record, as only another writer of the
	// data directory could.
	rebind := func(t *testing.T, m *machine, change func(*record)) {
		t.Helper()
		root, err := m.provider.root(trialTeam)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(recordPath(root, run))
		if err != nil {
			t.Fatal(err)
		}
		var rec record
		if err = json.Unmarshal(raw, &rec); err != nil {
			t.Fatal(err)
		}
		change(&rec)
		if raw, err = json.Marshal(rec); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(recordPath(root, run), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	beside := func(t *testing.T, held Held, suffix string) {
		t.Helper()
		if err := os.Mkdir(filepath.Dir(held.CheckoutDisk)+suffix, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		arrange func(*testing.T, *machine, *call, Held)
		is      error
	}{
		"a team with no binding": {arrange: func(_ *testing.T, _ *machine, a *call, _ Held) { a.team = "ttrialdiskcc2" }, is: fs.ErrNotExist},
		"another team's session of the same ID": {arrange: func(_ *testing.T, _ *machine, a *call, _ Held) {
			a.team = otherTeam
		}},
		"another session of the team": {arrange: func(_ *testing.T, _ *machine, a *call, _ Held) { a.run = "run-stays" }},
		"a session ID that is a path": {arrange: func(_ *testing.T, _ *machine, a *call, _ Held) { a.run = "../" + run }},
		"a later generation":          {arrange: func(_ *testing.T, _ *machine, a *call, _ Held) { a.generation = 2 }},
		"no generation":               {arrange: func(_ *testing.T, _ *machine, a *call, _ Held) { a.generation = 0 }},
		"another create":              {arrange: func(_ *testing.T, _ *machine, a *call, _ Held) { a.expected.Create = "create-other" }},
		"another checkout disk": {arrange: func(_ *testing.T, _ *machine, a *call, neighbour Held) {
			a.expected.CheckoutDisk = neighbour.CheckoutDisk
		}},
		"another state disk": {arrange: func(_ *testing.T, _ *machine, a *call, neighbour Held) {
			a.expected.StateDir, a.expected.StateDisk = neighbour.StateDir, neighbour.StateDisk
		}},
		"another base": {arrange: func(_ *testing.T, _ *machine, a *call, _ Held) {
			a.expected.Checkout.Base = strings.Repeat("0", 40)
		}},
		"nothing expected": {arrange: func(_ *testing.T, _ *machine, a *call, _ Held) { a.expected = Held{} }},
		"a binding a successor replaced": {arrange: func(t *testing.T, m *machine, _ *call, _ Held) {
			rebind(t, m, func(rec *record) { rec.Generation = 2 })
		}},
		"a binding of another create": {arrange: func(t *testing.T, m *machine, _ *call, _ Held) {
			rebind(t, m, func(rec *record) { rec.Create = "create-other" })
		}},
		"a binding of another checkout key": {arrange: func(t *testing.T, m *machine, _ *call, _ Held) {
			rebind(t, m, func(rec *record) { rec.CheckoutKey = checkoutKey(trialTeam, "run-stays") })
		}},
		"a binding that is not whole": {arrange: func(t *testing.T, m *machine, _ *call, _ Held) {
			root, err := m.provider.root(trialTeam)
			if err == nil {
				err = os.WriteFile(recordPath(root, run), []byte(`{"team":`), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
		}},
		"no state disk": {arrange: func(t *testing.T, _ *machine, a *call, _ Held) {
			if err := os.Remove(a.expected.StateDisk); err != nil {
				t.Fatal(err)
			}
		}, is: fs.ErrNotExist},
		"a state disk that is a link": {arrange: func(t *testing.T, _ *machine, a *call, neighbour Held) {
			if err := os.Remove(a.expected.StateDisk); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(neighbour.StateDisk, a.expected.StateDisk); err != nil {
				t.Fatal(err)
			}
		}},
		"a file beside the state disk": {arrange: func(t *testing.T, _ *machine, a *call, _ Held) {
			if err := os.WriteFile(filepath.Join(a.expected.StateDir, "other.img"), []byte("other"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		"no checkout disk": {arrange: func(t *testing.T, _ *machine, a *call, _ Held) {
			if err := os.Remove(a.expected.CheckoutDisk); err != nil {
				t.Fatal(err)
			}
		}, is: fs.ErrNotExist},
		"a checkout a removal cut short took": {arrange: func(t *testing.T, m *machine, a *call, _ Held) {
			g, _, err := m.provider.git(trialTeam)
			if err == nil {
				err = g.DiscardRunCheckout(t.Context(), domain.RunID(a.expected.Checkout.Key))
			}
			if err != nil {
				t.Fatal(err)
			}
		}, is: fs.ErrNotExist},
		"a checkout of a second repository": {arrange: func(t *testing.T, _ *machine, a *call, _ Held) { beside(t, a.expected, "-r1") }},
		"history kept of the checkout":      {arrange: func(t *testing.T, _ *machine, a *call, _ Held) { beside(t, a.expected, ".diffsnap") }},
		"a cancelled call": {arrange: func(t *testing.T, _ *machine, a *call, _ Held) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			a.ctx = ctx
		}, is: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			m := newFiles(t)
			ours := m.stage(t, trialTeam)
			held := m.bind(t, trialTeam, run, 1, ours)
			neighbour := m.bind(t, trialTeam, "run-stays", 1, ours)
			theirs := m.bind(t, otherTeam, run, 1, m.stage(t, otherTeam))
			root, err := m.provider.root(trialTeam)
			if err != nil {
				t.Fatal(err)
			}
			args := call{ctx: t.Context(), team: trialTeam, run: run, generation: 1, expected: held}
			c.arrange(t, m, &args, neighbour)
			err = m.provider.RemoveTrial(args.ctx, args.team, args.run, args.generation, args.expected)
			if err == nil {
				t.Fatal("the removal was not refused")
			}
			if c.is != nil && !errors.Is(err, c.is) {
				t.Errorf("removal = %v; want %v", err, c.is)
			}
			// Whatever the refusal found, it removed nothing of the session.
			for _, path := range []string{recordPath(root, run), held.StateDir} {
				if _, statErr := os.Lstat(path); statErr != nil {
					t.Errorf("the refusal did not keep %s: %v", path, statErr)
				}
			}
			m.holds(t, trialTeam, "run-stays", 1, neighbour)
			m.holds(t, otherTeam, run, 1, theirs)
		})
	}
}
