//go:build kvm

package vm

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/egress"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workerstart"
)

// TestKVMWorkerStart runs the start of a machine that makes session VMs,
// in the order and with the code its service uses (workerstart.Thaw and
// workerstart.Apart), on real VMs of two teams, the machine's one holder of
// taps and a real egress proxy, with synthetic addresses only.
//
// The slice above both teams is frozen as it is when the service starts. A
// start whose verified set of addresses cannot be read fails with that
// slice still frozen and no address set; made again, it holds both teams,
// sets the whole set, starts the proxy and only then lets the slice run.
// One team is then let run beside the other's hold: its VM is refused the
// address of a controller no order names, by the proxy and by the
// firewall, and the held team's VM reaches nothing. The set grows before a
// new controller is dialed. A second process over the same data freezes
// the slice, starts with fewer addresses verified and no order, and keeps
// the VMs off every address the first one covered.
//
// It stands in for the service's own parts with the least it can: the
// teams are held by cutting their taps, as the fence does first, and the
// slice above them is frozen and thawed by its cgroup file, not by the
// host's freeze unit or its watchdog, none of which runs here. No fleet
// link, order or controller connection is made.
func TestKVMWorkerStart(t *testing.T) {
	e := kvmEngine(t)
	if links, err := net.Interfaces(); err == nil {
		for _, l := range links {
			if strings.HasPrefix(l.Name, tapPrefix) {
				t.Fatalf("VM tap %s is up: this test replaces the host's VM firewall, so it needs a host where no other VM runs", l.Name)
			}
		}
	}
	t.Cleanup(func() {
		for _, table := range []string{teamTable, firewallTable} {
			_ = exec.Command("nft", "delete", "table", "inet", table).Run()
		}
		_ = exec.Command("ip", "link", "del", proxyLink).Run()
		for _, chain := range []string{"INPUT", "FORWARD"} {
			_ = exec.Command("iptables", "-D", chain, "-m", "mark", "--mark", "0x1000000/0x1000000", "-j", "ACCEPT").Run()
		}
	})
	dataDir := filepath.Dir(e.root)
	const above = "aether-t.slice"
	slice := func(team teamkey.Key) string { return "aether-t-" + team.String() + ".slice" }
	e.cfg.Teams = &TeamLayout{
		Root:  filepath.Join(dataDir, "teams"),
		Slice: slice,
		Cgroup: func(cgroupRoot string, team teamkey.Key) string {
			return filepath.Join(cgroupRoot, runtime.SessionSlice, above, slice(team))
		},
		SameFilesystem: disk.SameFilesystem,
	}
	if err := e.cfg.Teams.check(dataDir); err != nil {
		t.Fatal(err)
	}
	const held, other = teamkey.Key("tkvmwrkaaaa22"), teamkey.Key("tkvmwrkbbbb22")
	if !held.Valid() || !other.Valid() {
		t.Fatalf("%s or %s is no team key", held, other)
	}
	// Each team has a VM with egress control, and the team that is let run
	// an open one too.
	heldGuarded, otherGuarded, otherVM := held.String()+"-run-wrkg", other.String()+"-run-wrkg", other.String()+"-run-wrk"
	probeVM(t, e, heldGuarded, true)
	probeVM(t, e, otherGuarded, true)
	probeVM(t, e, otherVM, false)
	splitRoutes(t)
	if err := e.ensureNetwork(t.Context()); err != nil {
		t.Fatal(err)
	}

	// The server beyond the machine stands for a controller being retired
	// that no order names: only the verified set holds its address.
	const beyond = "198.51.100.1"
	through := beyond + ":8080"
	machine := netip.AddrPortFrom(proxyAddr, egress.Port).String()
	if got := probe(t, e, otherVM, "dial "+through); !strings.HasPrefix(got, "connected:") {
		t.Fatalf("before the start an open VM does not reach the server beyond the machine: %s", got)
	}
	service := []netip.Addr{netip.MustParseAddr("192.0.2.1")}
	verified := []netip.Addr{netip.MustParseAddr(beyond), netip.MustParseAddr("192.0.2.50")}
	orders := []workerstart.Controller{{Team: held, Address: "192.0.2.10:443"}, {Team: other, Address: "192.0.2.20:443"}}
	// No name is resolved: every controller is at an address.
	resolve := func(_ context.Context, host string) ([]netip.Addr, error) {
		addr, err := netip.ParseAddr(host)
		if err != nil {
			return nil, err
		}
		return []netip.Addr{addr}, nil
	}

	frozenFile := filepath.Join(e.cgroupRoot, runtime.SessionSlice, above, "cgroup.freeze")
	freeze := func(on string) {
		t.Helper()
		if err := os.WriteFile(frozenFile, []byte(on), 0o600); err != nil {
			t.Fatalf("write %s: %v", frozenFile, err)
		}
	}
	frozen := func() bool {
		t.Helper()
		state, err := os.ReadFile(frozenFile)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(state)) == "1"
	}
	t.Cleanup(func() { _ = os.WriteFile(frozenFile, []byte("0"), 0o600) })
	written := filepath.Join(dataDir, "host", "kept-apart.json")
	t.Cleanup(func() { _ = os.Remove(written) })
	kept := func() []netip.Addr {
		t.Helper()
		raw, err := os.ReadFile(written)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		var addrs []netip.Addr
		if err == nil {
			err = json.Unmarshal(raw, &addrs)
		}
		if err != nil {
			t.Fatal(err)
		}
		return addrs
	}
	ws := &domain.Workspace{ID: "ws-wrk", Environment: domain.WorkspaceEnvironment{Egress: domain.EgressPolicy{On: true, Hosts: []string{beyond}}}}
	store := probeStore{domain.RunID(heldGuarded): ws, domain.RunID(otherGuarded): ws}

	// start is one start of the machine's service over of, as hostWorkerServe
	// makes it, with the holder, the keeper and the proxy it made. A proxy
	// that started is closed by stop, as when the service stops.
	stop := func() {}
	t.Cleanup(func() { stop() })
	start := func(of *engine, whole func() ([]netip.Addr, error), controllers []workerstart.Controller) (*TeamTaps, *workerstart.Apart, error) {
		t.Helper()
		taps, err := (&Host{e: of}).TeamTaps()
		if err != nil {
			t.Fatal(err)
		}
		proxy := egress.New(&Runtime{vms: of}, store, probeBus{})
		apart, err := workerstart.OpenApart(written,
			func(ctx context.Context, addrs []netip.Addr) error { return taps.SetAddresses(ctx, proxy, addrs) }, resolve)
		if err != nil {
			t.Fatal(err)
		}
		return taps, apart, workerstart.Thaw(t.Context(),
			func(context.Context) error { return errors.Join(taps.Cut(held), taps.Cut(other)) },
			func(ctx context.Context) error { return apart.Starting(ctx, whole, service, controllers) },
			func(ctx context.Context) error {
				_, prepareErr := proxy.Prepare(ctx)
				if prepareErr == nil {
					stop = func() { _ = proxy.Close() }
				}
				return prepareErr
			},
			func(context.Context) error {
				freeze("0")
				return nil
			})
	}
	// proxied is what a VM with egress control is answered when it asks the
	// proxy for the server beyond the machine.
	proxied := func(key string) string {
		t.Helper()
		return probe(t, e, key, "connect "+machine+" "+through)
	}
	apartFromBoth := func(when string) {
		t.Helper()
		if got := proxied(otherGuarded); !strings.Contains(got, " 403 ") {
			t.Errorf("%s, the proxy did not refuse the running team's VM the retiring controller: %s", when, got)
		}
		if got := probe(t, e, otherVM, "dial "+through); !strings.HasPrefix(got, "error:") {
			t.Errorf("%s, the running team's open VM reaches the retiring controller: %s", when, got)
		}
		if got := proxied(heldGuarded); strings.Contains(got, " 200 ") || strings.Contains(got, " 403 ") {
			t.Errorf("%s, the held team's VM reached the proxy: %s", when, got)
		}
	}

	freeze("1")
	unread := errors.New("the verified set cannot be read")
	if _, _, err := start(e, func() ([]netip.Addr, error) { return nil, unread }, orders); !errors.Is(err, unread) {
		t.Fatalf("a start with no verified set = %v", err)
	}
	if !frozen() || kept() != nil {
		t.Fatalf("after a start that failed the slice above the teams is frozen: %v, with %v written down", frozen(), kept())
	}
	taps, apart, err := start(e, func() ([]netip.Addr, error) { return verified, nil }, orders)
	if err != nil {
		t.Fatalf("the start made again: %v", err)
	}
	first := []netip.Addr{
		netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.20"),
		netip.MustParseAddr("192.0.2.50"), netip.MustParseAddr(beyond),
	}
	if frozen() || !slices.Equal(kept(), first) {
		t.Fatalf("after the start the slice above the teams is frozen: %v, with %v written down, want %v", frozen(), kept(), first)
	}
	// Both teams are held still: the lift above them let neither run free.
	if got := proxied(otherGuarded); strings.Contains(got, " 200 ") || strings.Contains(got, " 403 ") {
		t.Errorf("a team that is held reached the proxy after the start: %s", got)
	}

	if err = taps.Restore(other); err != nil {
		t.Fatal(err)
	}
	apartFromBoth("with one team let run")

	dialed, err := apart.Dialing(t.Context(), workerstart.Controller{Team: other, Address: "192.0.2.30:443"})
	grown := slices.Insert(slices.Clone(first), 3, netip.MustParseAddr("192.0.2.30"))
	if err != nil || dialed != "192.0.2.30:443" || !slices.Equal(kept(), grown) {
		t.Fatalf("the dial of a new controller = %q, %v, with %v written down, want %v", dialed, err, kept(), grown)
	}
	apartFromBoth("after the set grew")

	// The service stops and starts: the slice is frozen again, a new
	// process holds nothing in memory, fewer addresses are verified and
	// no order is held.
	stop()
	stop = func() {}
	freeze("1")
	again := newEngine(e.cfg, SystemdUnits{}, dialHelper)
	restarted, _, err := start(again, func() ([]netip.Addr, error) { return verified[1:], nil }, nil)
	if err != nil {
		t.Fatalf("the next start: %v", err)
	}
	if frozen() || !slices.Equal(kept(), grown) {
		t.Fatalf("after the next start the slice above the teams is frozen: %v, with %v written down, want %v", frozen(), kept(), grown)
	}
	if err = restarted.Restore(other); err != nil {
		t.Fatal(err)
	}
	apartFromBoth("after the next start")
	if err = restarted.Restore(held); err != nil {
		t.Fatal(err)
	}
}
