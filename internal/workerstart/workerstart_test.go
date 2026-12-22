package workerstart

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// Before a controller is dialed the VMs are kept off its addresses, with
// the fleet service's and every address covered before still in the set:
// none is given up, whichever team it was of. The address dialed is one
// of those covered. A set already taken is not given again, unless a call
// failed since. An address that cannot be resolved or a set that is not
// taken dials nobody.
func TestAControllerIsKeptFromTheVMsBeforeItIsDialed(t *testing.T) {
	t.Parallel()
	hosts := map[string][]netip.Addr{
		"a.example":     {netip.MustParseAddr("192.0.2.10")},
		"b.example":     {netip.MustParseAddr("192.0.2.21"), netip.MustParseAddr("192.0.2.20")},
		"moved.example": {netip.MustParseAddr("192.0.2.30")},
	}
	var (
		sets   [][]netip.Addr
		refuse error
	)
	kept, openErr := OpenApart(filepath.Join(t.TempDir(), "host", "kept-apart.json"),
		func(_ context.Context, addrs []netip.Addr) error {
			sets = append(sets, slices.Clone(addrs))
			return refuse
		},
		func(_ context.Context, host string) ([]netip.Addr, error) {
			if found, ok := hosts[host]; ok {
				return found, nil
			}
			return nil, errors.New("no such host")
		})
	if openErr != nil {
		t.Fatal(openErr)
	}
	teamA, teamB := teamkey.Key("team-a"), teamkey.Key("team-b")
	addrs := func(of ...string) []netip.Addr {
		var want []netip.Addr
		for _, a := range of {
			want = append(want, netip.MustParseAddr(a))
		}
		return want
	}
	// dial checks one dial: the address it is to use, and the set given
	// for it, nil where none is.
	dial := func(what string, team teamkey.Key, address, to string, set ...string) {
		t.Helper()
		before := len(sets)
		got, err := kept.Dialing(t.Context(), Controller{Team: team, Address: address})
		if err != nil || got != to {
			t.Fatalf("%s: dials %q, %v, want %s", what, got, err, to)
		}
		switch {
		case len(set) == 0 && len(sets) != before:
			t.Fatalf("%s: gave the set %v again", what, sets[len(sets)-1])
		case len(set) != 0 && (len(sets) != before+1 || !slices.Equal(sets[before], addrs(set...))):
			t.Fatalf("%s: gave %v, want %v", what, sets[before:], set)
		}
	}

	if err := kept.Cover(t.Context(), addrs("192.0.2.1")); err != nil || len(sets) != 1 || !slices.Equal(sets[0], addrs("192.0.2.1")) {
		t.Fatalf("the fleet service's addresses: %v, %v", err, sets)
	}
	dial("the first team", teamA, "a.example:443", "192.0.2.10:443", "192.0.2.1", "192.0.2.10")
	dial("the second team", teamB, "b.example:8443", "192.0.2.21:8443", "192.0.2.1", "192.0.2.10", "192.0.2.20", "192.0.2.21")
	dial("the same controller again", teamA, "a.example:443", "192.0.2.10:443")

	given := len(sets)
	for _, address := range []string{"gone.example:443", "a.example"} {
		if got, err := kept.Dialing(t.Context(), Controller{Team: teamA, Address: address}); err == nil || len(sets) != given {
			t.Errorf("%q was dialed as %+v after %d sets", address, got, len(sets)-given)
		}
	}
	refuse = errors.New("the firewall took nothing")
	if _, err := kept.Dialing(t.Context(), Controller{Team: teamA, Address: "moved.example:443"}); !errors.Is(err, refuse) {
		t.Errorf("a dial whose addresses were not kept = %v", err)
	}
	// After a failure the set is given again, with the address that was
	// not taken still in it.
	if _, err := kept.Dialing(t.Context(), Controller{Team: teamB, Address: "b.example:8443"}); !errors.Is(err, refuse) {
		t.Errorf("a set owed after a failure was not given again: %v", err)
	}
	refuse = nil
	all := []string{"192.0.2.1", "192.0.2.10", "192.0.2.20", "192.0.2.21", "192.0.2.30"}
	dial("the set owed", teamB, "b.example:8443", "192.0.2.21:8443", all...)
	dial("the moved controller", teamA, "moved.example:443", "192.0.2.30:443")
	dial("the team's earlier controller", teamA, "a.example:443", "192.0.2.10:443")
}

// A start keeps the VMs off the fleet service and every controller it
// holds an order for in one call. A controller that cannot be resolved
// sets nothing, and a set that is not taken fails the start, which is
// then made again in full.
func TestAStartKeepsEveryControllerFromTheVMsAtOnce(t *testing.T) {
	t.Parallel()
	var (
		sets   [][]netip.Addr
		refuse error
	)
	path := filepath.Join(t.TempDir(), "host", "kept-apart.json")
	resolve := func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "a.example":
			return []netip.Addr{netip.MustParseAddr("192.0.2.10")}, nil
		case "b.example":
			return []netip.Addr{netip.MustParseAddr("192.0.2.20")}, nil
		}
		return nil, errors.New("no such host")
	}
	open := func() *Apart {
		t.Helper()
		opened, err := OpenApart(path, func(_ context.Context, addrs []netip.Addr) error {
			sets = append(sets, slices.Clone(addrs))
			return refuse
		}, resolve)
		if err != nil {
			t.Fatal(err)
		}
		return opened
	}
	kept := open()
	service := []netip.Addr{netip.MustParseAddr("192.0.2.1")}
	// What the fleet verified names a machine of the cell and a
	// controller being retired, which no order this machine holds does.
	verified := []netip.Addr{netip.MustParseAddr("198.51.100.7"), netip.MustParseAddr("198.51.100.9")}
	whole := func() ([]netip.Addr, error) { return verified, nil }
	held := []Controller{
		{Team: "team-a", Address: "a.example:443"}, {Team: "team-b", Address: "b.example:443"},
	}
	unknown := append(slices.Clone(held), Controller{Team: "team-c", Address: "gone.example:443"})
	if err := kept.Starting(t.Context(), whole, service, unknown); err == nil || len(sets) != 0 {
		t.Fatalf("a start with a controller it cannot resolve = %v, after %d sets", err, len(sets))
	}
	refuse = errors.New("the firewall took nothing")
	if err := kept.Starting(t.Context(), whole, service, held); !errors.Is(err, refuse) {
		t.Fatalf("a start whose set was not taken = %v", err)
	}
	refuse = nil
	want := []netip.Addr{
		netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.20"),
		netip.MustParseAddr("198.51.100.7"), netip.MustParseAddr("198.51.100.9"),
	}
	if err := kept.Starting(t.Context(), whole, service, held); err != nil || len(sets) != 2 || !slices.Equal(sets[1], want) {
		t.Fatalf("the start made again = %v, with %v", err, sets)
	}
	// Nothing is left for the first dial to set.
	if got, err := kept.Dialing(t.Context(), held[0]); err != nil || got != "192.0.2.10:443" || len(sets) != 2 {
		t.Errorf("the first dial after the start = %+v, %v, after %d sets", got, err, len(sets))
	}

	// The next start holds an order for team A alone: team B's address,
	// which no order names now, is kept, and set is given it again by
	// this process whatever the last one set.
	// The verified set names one address fewer too: nothing here
	// retires it.
	kept = open()
	fewer := func() ([]netip.Addr, error) { return verified[:1], nil }
	if err := kept.Starting(t.Context(), fewer, service, held[:1]); err != nil || len(sets) != 3 || !slices.Equal(sets[2], want) {
		t.Fatalf("a start after a restart = %v, with %v", err, sets)
	}
	// A start with no verified set, or an empty or invalid one, sets
	// nothing.
	for name, none := range map[string]struct {
		addrs []netip.Addr
		err   error
	}{
		"unread":  {nil, errors.New("the set cannot be read")},
		"empty":   {nil, nil},
		"invalid": {[]netip.Addr{verified[0], {}}, nil},
	} {
		kept = open()
		read := func() ([]netip.Addr, error) { return none.addrs, none.err }
		if err := kept.Starting(t.Context(), read, service, held); err == nil || len(sets) != 3 {
			t.Fatalf("a start with an %s verified set = %v, after %d sets", name, err, len(sets))
		}
	}
	// A name that resolves no longer gives nothing up either.
	kept = open()
	if err := kept.Starting(t.Context(), whole, service, unknown); err == nil || len(sets) != 3 {
		t.Fatalf("a start after a restart with a controller it cannot resolve = %v, after %d sets", err, len(sets))
	}
	kept = open()
	if err := kept.Starting(t.Context(), fewer, nil, nil); err != nil || len(sets) != 4 || !slices.Equal(sets[3], want) {
		t.Fatalf("a start that holds no order = %v, with %v", err, sets)
	}

	// What was written down and cannot be read fails the start, and so
	// does a set that cannot be written down, before anything is set.
	if err := os.WriteFile(path, []byte(`["192.0.2.1", "not an address"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if opened, err := OpenApart(path, nil, resolve); err == nil {
		t.Fatalf("addresses that cannot be read were opened as %+v", opened.known)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Dir(path), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	unwritten, err := OpenApart(path, func(context.Context, []netip.Addr) error {
		t.Error("a set that was not written down was given")
		return nil
	}, resolve)
	if err == nil {
		err = unwritten.Starting(t.Context(), whole, service, held)
	}
	if err == nil {
		t.Error("a start that could not write its addresses down went on")
	}
}

// A start lets the VMs run only after each step before it: a step that
// fails stops the start there, with the group still frozen.
func TestAStartThatFailsLeavesTheVMsFrozen(t *testing.T) {
	t.Parallel()
	names := []string{"hold", "cover", "prepare", "lift"}
	for failing := range len(names) + 1 {
		var ran []string
		step := func(i int) func(context.Context) error {
			return func(context.Context) error {
				ran = append(ran, names[i])
				if i == failing {
					return errors.New(names[i] + " failed")
				}
				return nil
			}
		}
		err := Thaw(t.Context(), step(0), step(1), step(2), step(3))
		if failing == len(names) {
			if err != nil || !slices.Equal(ran, names) {
				t.Errorf("a start with no failure ran %v: %v", ran, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), names[failing]+" failed") || !slices.Equal(ran, names[:failing+1]) {
			t.Errorf("a start whose %s fails ran %v: %v", names[failing], ran, err)
		}
	}
}

type addressTrial struct {
	set                []netip.Addr
	headErr            error
	checked, abandoned bool
}

func (a *addressTrial) Addresses() []netip.Addr { return a.set }
func (a *addressTrial) Abandon()                { a.abandoned = true }
func (a *addressTrial) Lift(ctx context.Context, lift func(context.Context) error) error {
	a.checked = true
	if a.headErr != nil {
		return a.headErr
	}
	return lift(ctx)
}

func TestVerifiedThawRetainsOneAttempt(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "kept.json")
	old, newer := netip.MustParseAddr("192.0.2.4"), netip.MustParseAddr("192.0.2.7")
	before, err := OpenApart(path, func(context.Context, []netip.Addr) error { return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := before.Cover(ctx, []netip.Addr{old}); err != nil {
		t.Fatal(err)
	}
	fail := errors.New("stop")
	// A failed installation or head check must retain the union on restart.
	want := []netip.Addr{old}
	for _, stage := range []string{"hold", "delivery", "install", "prepare", "head", "lift", "ok"} {
		t.Run(stage, func(t *testing.T) {
			held, installed, prepared, lifted := false, false, false, false
			a := &addressTrial{set: []netip.Addr{newer}}
			k, err := OpenApart(path, func(_ context.Context, set []netip.Addr) error {
				if !held || !slices.Equal(set, []netip.Addr{old, newer}) {
					t.Fatalf("held %v, installed %v", held, set)
				}
				want = []netip.Addr{old, newer}
				if stage == "install" {
					return fail
				}
				installed = true
				return nil
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			err = k.ThawVerified(ctx, func(context.Context) error {
				if stage == "hold" {
					return fail
				}
				held = true
				return nil
			}, func(_ context.Context, retained []netip.Addr) (AddressAttempt, error) {
				if !held || !slices.Equal(retained, want) {
					t.Fatalf("held %v, retained %v, want %v", held, retained, want)
				}
				retained[0] = newer
				if stage == "delivery" {
					return nil, fail
				}
				return a, nil
			}, nil, func() []Controller { return nil }, func(context.Context) error {
				if !installed {
					t.Fatal("prepared before installation")
				}
				if stage == "prepare" {
					return fail
				}
				if stage == "head" {
					a.headErr = fail
				}
				prepared = true
				return nil
			}, func(context.Context) error {
				if !prepared || !a.checked || a.abandoned {
					t.Fatal("lift before head check or after abandon")
				}
				if stage == "lift" {
					return fail
				}
				lifted = true
				return nil
			})
			if (stage == "ok" && err != nil) || (stage != "ok" && !errors.Is(err, fail)) ||
				lifted != (stage == "ok") || a.checked != prepared || a.abandoned != (stage != "hold" && stage != "delivery") {
				t.Fatalf("err %v, lifted %v, attempt %+v", err, lifted, a)
			}
		})
	}
}
