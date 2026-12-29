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
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workerstart"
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
	const above = "cloudfield-t.slice"
	slice := func(team teamkey.Key) string { return "cloudfield-t-" + team.String() + ".slice" }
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
	// Each team has an open VM and one with egress control.
	heldVM, otherVM := held.String()+"-run-wrk", other.String()+"-run-wrk"
	heldGuarded, otherGuarded := held.String()+"-run-wrkg", other.String()+"-run-wrkg"
	probeVM(t, e, heldVM, false)
	probeVM(t, e, otherVM, false)
	probeVM(t, e, heldGuarded, true)
	probeVM(t, e, otherGuarded, true)
	// inventory fails the test unless each VM's record reads and names a
	// tap that is on the machine: a hold that names no tap holds nothing.
	inventory := func(of *engine, when string) {
		t.Helper()
		for _, key := range []string{heldVM, otherVM, heldGuarded, otherGuarded} {
			rec, err := of.load(key)
			if err != nil {
				t.Fatalf("%s, the record of %s cannot be read: %v", when, key, err)
			}
			if _, err = net.InterfaceByName(tapName(rec.Net, rec.Egress)); err != nil {
				t.Fatalf("%s, the tap of %s is not on the machine: %v", when, key, err)
			}
		}
	}
	inventory(e, "before the start")
	splitRoutes(t)
	if err := e.ensureNetwork(t.Context()); err != nil {
		t.Fatal(err)
	}

	// The server beyond the machine answers at two addresses. One stands
	// for a controller being retired that no order names: only the
	// verified set holds it. The other is in no set, and is what a VM
	// that runs free reaches throughout.
	const beyond, free = "198.51.100.1", "198.51.100.129"
	through, control := beyond+":8080", free+":8080"
	machine := netip.AddrPortFrom(proxyAddr, egress.Port).String()
	for _, key := range []string{heldVM, otherVM} {
		for _, server := range []string{through, control} {
			if got := probe(t, e, key, "dial "+server); !strings.HasPrefix(got, "connected:") {
				t.Fatalf("before the start %s does not reach %s beyond the machine: %q", key, server, got)
			}
		}
	}
	service := []netip.Addr{netip.MustParseAddr("203.0.113.1")}
	verified := []netip.Addr{netip.MustParseAddr(beyond), netip.MustParseAddr("203.0.113.50")}
	orders := []workerstart.Controller{{Team: held, Address: "203.0.113.10:443"}, {Team: other, Address: "203.0.113.20:443"}}
	// No name is resolved: every controller is at an address.
	resolve := func(_ context.Context, host string) ([]netip.Addr, error) {
		addr, err := netip.ParseAddr(host)
		if err != nil {
			return nil, err
		}
		return []netip.Addr{addr}, nil
	}

	group := filepath.Join(e.cgroupRoot, runtime.SessionSlice, above)
	// frozen reads what the kernel says of the slice above the teams, not
	// what was asked of it.
	frozen := func() bool {
		t.Helper()
		events, err := os.ReadFile(filepath.Join(group, "cgroup.events"))
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(events)) {
			if state, ok := strings.CutPrefix(strings.TrimSpace(line), "frozen "); ok {
				return state == "1"
			}
		}
		t.Fatalf("%s names no frozen state:\n%s", filepath.Join(group, "cgroup.events"), events)
		return false
	}
	// freeze asks for the slice to be frozen or let run, and waits until
	// it is.
	freeze := func(on bool) {
		t.Helper()
		ask := "0"
		if on {
			ask = "1"
		}
		if err := os.WriteFile(filepath.Join(group, "cgroup.freeze"), []byte(ask), 0o600); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); frozen() != on; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the slice above the teams reads frozen %v ten seconds after it was asked to be %v", !on, on)
			}
		}
	}
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(group, "cgroup.freeze"), []byte("0"), 0o600) })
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
	ws := &domain.Workspace{ID: "ws-wrk", Environment: domain.WorkspaceEnvironment{Egress: domain.EgressPolicy{On: true, Hosts: []string{beyond, free}}}}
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
				freeze(false)
				return nil
			})
	}
	// proxied is what a VM with egress control is answered when it asks the
	// proxy for server.
	proxied := func(key, server string) string {
		t.Helper()
		return probe(t, e, key, "connect "+machine+" "+server)
	}
	// runs fails the test unless team's VMs reach what a team that runs
	// free reaches, and are kept off the retiring controller: the proxy
	// serves the one and refuses the other, and so does the firewall.
	runs := func(when string, guarded, plain string) {
		t.Helper()
		if got := proxied(guarded, control); !strings.Contains(got, " 200 ") {
			t.Errorf("%s, the proxy did not connect %s to a server in no set: %q", when, guarded, got)
		}
		if got := proxied(guarded, through); !strings.Contains(got, " 403 ") {
			t.Errorf("%s, the proxy did not refuse %s the retiring controller: %q", when, guarded, got)
		}
		if got := probe(t, e, plain, "dial "+control); !strings.HasPrefix(got, "connected:") {
			t.Errorf("%s, %s does not reach a server in no set: %q", when, plain, got)
		}
		if got := probe(t, e, plain, "dial "+through); !strings.HasPrefix(got, "error:") {
			t.Errorf("%s, %s was not refused the retiring controller: %q", when, plain, got)
		}
	}
	// cut fails the test unless team's VMs are told they reach nothing:
	// neither the proxy nor a server in no set. A probe that says nothing
	// is no such answer.
	cut := func(when string, guarded, plain string) {
		t.Helper()
		if got := proxied(guarded, control); !strings.HasPrefix(got, "error:") {
			t.Errorf("%s, %s was not refused at the proxy: %q", when, guarded, got)
		}
		if got := probe(t, e, plain, "dial "+control); !strings.HasPrefix(got, "error:") {
			t.Errorf("%s, %s was not refused a server in no set: %q", when, plain, got)
		}
	}

	freeze(true)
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
		netip.MustParseAddr(beyond), netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("203.0.113.10"),
		netip.MustParseAddr("203.0.113.20"), netip.MustParseAddr("203.0.113.50"),
	}
	if frozen() || !slices.Equal(kept(), first) {
		t.Fatalf("after the start the slice above the teams is frozen: %v, with %v written down, want %v", frozen(), kept(), first)
	}
	// Both teams are held still: the lift above them let neither run free.
	cut("after the start", heldGuarded, heldVM)
	cut("after the start", otherGuarded, otherVM)

	if err = taps.Restore(other); err != nil {
		t.Fatal(err)
	}
	runs("let run beside a held team", otherGuarded, otherVM)
	cut("beside a team let run", heldGuarded, heldVM)

	dialed, err := apart.Dialing(t.Context(), workerstart.Controller{Team: other, Address: "203.0.113.30:443"})
	grown := slices.Insert(slices.Clone(first), 4, netip.MustParseAddr("203.0.113.30"))
	if err != nil || dialed != "203.0.113.30:443" || !slices.Equal(kept(), grown) {
		t.Fatalf("the dial of a new controller = %q, %v, with %v written down, want %v", dialed, err, kept(), grown)
	}
	runs("after the set grew", otherGuarded, otherVM)
	cut("after the set grew", heldGuarded, heldVM)

	// The service stops and starts: the slice is frozen again, a new
	// process holds nothing in memory, fewer addresses are verified and
	// no order is held.
	stop()
	stop = func() {}
	freeze(true)
	again := newEngine(e.cfg, SystemdUnits{}, dialHelper)
	inventory(again, "at the next start")
	restarted, _, err := start(again, func() ([]netip.Addr, error) { return verified[1:], nil }, nil)
	if err != nil {
		t.Fatalf("the next start: %v", err)
	}
	if frozen() || !slices.Equal(kept(), grown) {
		t.Fatalf("after the next start the slice above the teams is frozen: %v, with %v written down, want %v", frozen(), kept(), grown)
	}
	cut("after the next start", heldGuarded, heldVM)
	cut("after the next start", otherGuarded, otherVM)
	if err = restarted.Restore(other); err != nil {
		t.Fatal(err)
	}
	runs("let run after the next start", otherGuarded, otherVM)
	cut("beside a team let run after the next start", heldGuarded, heldVM)
	// The held team, let run last, reaches what the other does: its VMs
	// answered nothing before because they were held, not because they
	// could not.
	if err = restarted.Restore(held); err != nil {
		t.Fatal(err)
	}
	runs("let run last", heldGuarded, heldVM)
}

// TestKVMWorkerHeldWake saves and wakes the VMs of a held team beside a
// team that runs, on real VMs, the machine's one holder of taps and a real
// egress proxy, with synthetic addresses only.
//
// A wake brings a VM's tap up again. The woken VMs' taps must be in the
// rules that cut their team before either is asked anything, and the VMs
// must still be told they reach nothing, while the other team's VMs reach
// what a team that runs free reaches before the save, while the VMs are
// saved and after the wake. Each woken guest is the one that was saved: it
// has the boot ID and the file in memory it had before. Let run last, the
// woken VMs reach what the other team does.
//
// No slice is frozen, and no fleet link, order or controller connection
// is made.
func TestKVMWorkerHeldWake(t *testing.T) {
	e := kvmEngine(t)
	links, err := net.Interfaces()
	if err != nil {
		t.Fatalf("read the machine's links, to see that no other VM runs: %v", err)
	}
	for _, l := range links {
		if strings.HasPrefix(l.Name, tapPrefix) {
			t.Fatalf("VM tap %s is up: this test replaces the host's VM firewall, so it needs a host where no other VM runs", l.Name)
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
	slice := func(team teamkey.Key) string { return "cloudfield-t-" + team.String() + ".slice" }
	e.cfg.Teams = &TeamLayout{
		Root:  filepath.Join(dataDir, "teams"),
		Slice: slice,
		Cgroup: func(cgroupRoot string, team teamkey.Key) string {
			return filepath.Join(cgroupRoot, runtime.SessionSlice, "cloudfield-t.slice", slice(team))
		},
		SameFilesystem: disk.SameFilesystem,
	}
	if err = e.cfg.Teams.check(dataDir); err != nil {
		t.Fatal(err)
	}
	const held, other = teamkey.Key("tkvmwakaaaa22"), teamkey.Key("tkvmwakbbbb22")
	if !held.Valid() || !other.Valid() {
		t.Fatalf("%s or %s is no team key", held, other)
	}
	heldVM, otherVM := held.String()+"-run-wak", other.String()+"-run-wak"
	heldGuarded, otherGuarded := held.String()+"-run-wakg", other.String()+"-run-wakg"
	probeVM(t, e, heldVM, false)
	probeVM(t, e, otherVM, false)
	probeVM(t, e, heldGuarded, true)
	probeVM(t, e, otherGuarded, true)
	splitRoutes(t)
	if err = e.ensureNetwork(t.Context()); err != nil {
		t.Fatal(err)
	}

	// The server beyond the machine answers at two addresses: one is kept
	// from the VMs, the other is in no set.
	const beyond, free = "198.51.100.1", "198.51.100.129"
	through, control := beyond+":8080", free+":8080"
	machine := netip.AddrPortFrom(proxyAddr, egress.Port).String()
	ws := &domain.Workspace{ID: "ws-wak", Environment: domain.WorkspaceEnvironment{Egress: domain.EgressPolicy{On: true, Hosts: []string{beyond, free}}}}
	taps, err := (&Host{e: e}).TeamTaps()
	if err != nil {
		t.Fatal(err)
	}
	proxy := egress.New(&Runtime{vms: e}, probeStore{domain.RunID(heldGuarded): ws, domain.RunID(otherGuarded): ws}, probeBus{})
	if err = taps.SetAddresses(t.Context(), proxy, []netip.Addr{netip.MustParseAddr(beyond), netip.MustParseAddr("203.0.113.1")}); err != nil {
		t.Fatal(err)
	}
	if _, err = proxy.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Close() })

	proxied := func(key, server string) string {
		t.Helper()
		return probe(t, e, key, "connect "+machine+" "+server)
	}
	// runs fails the test unless a team's VMs reach a server in no set and
	// are refused the kept address, by the proxy and by the firewall.
	runs := func(when string, guarded, plain string) {
		t.Helper()
		if got := proxied(guarded, control); !strings.Contains(got, " 200 ") {
			t.Errorf("%s, the proxy did not connect %s to a server in no set: %q", when, guarded, got)
		}
		if got := proxied(guarded, through); !strings.Contains(got, " 403 ") {
			t.Errorf("%s, the proxy did not refuse %s the kept address: %q", when, guarded, got)
		}
		if got := probe(t, e, plain, "dial "+control); !strings.HasPrefix(got, "connected:") {
			t.Errorf("%s, %s does not reach a server in no set: %q", when, plain, got)
		}
		if got := probe(t, e, plain, "dial "+through); !strings.HasPrefix(got, "error:") {
			t.Errorf("%s, %s was not refused the kept address: %q", when, plain, got)
		}
	}
	// cut fails the test unless a team's VMs are told they reach nothing.
	// A probe that says nothing is no such answer.
	cut := func(when string, guarded, plain string) {
		t.Helper()
		if got := proxied(guarded, control); !strings.HasPrefix(got, "error:") {
			t.Errorf("%s, %s was not refused at the proxy: %q", when, guarded, got)
		}
		if got := probe(t, e, plain, "dial "+control); !strings.HasPrefix(got, "error:") {
			t.Errorf("%s, %s was not refused a server in no set: %q", when, plain, got)
		}
	}
	// guest is the boot a VM is on and what it holds in memory.
	const marker = "/dev/shm/held-wake"
	guest := func(key string) string {
		t.Helper()
		out, code := vmRun(t, e, key, "cat /proc/sys/kernel/random/boot_id "+marker)
		if code != 0 {
			t.Fatalf("read the boot and the file in memory of %s: %s", key, out)
		}
		return out
	}

	// Both teams run free first: what the held team's VMs are refused
	// later, they are refused by the hold.
	runs("before the hold", heldGuarded, heldVM)
	runs("before the hold", otherGuarded, otherVM)
	if err = taps.Cut(held); err != nil {
		t.Fatal(err)
	}
	cut("held", heldGuarded, heldVM)
	runs("beside a held team", otherGuarded, otherVM)

	before := map[string]string{}
	for _, key := range []string{heldVM, heldGuarded} {
		if out, code := vmRun(t, e, key, "head -c 16 /dev/urandom | od -An -tx1 >"+marker); code != 0 {
			t.Fatalf("write the file in memory of %s: %s", key, out)
		}
		before[key] = guest(key)
		if err = e.save(t.Context(), key); err != nil {
			t.Fatalf("save %s while its team is held: %v", key, err)
		}
		rec, loadErr := e.load(key)
		if loadErr != nil {
			t.Fatalf("after its save the record of %s cannot be read: %v", key, loadErr)
		}
		st, stateErr := e.units.State(t.Context(), unitName(key))
		if stateErr != nil {
			t.Fatalf("after its save the unit of %s cannot be read: %v", key, stateErr)
		}
		if !rec.Saved || st.Active {
			t.Fatalf("after its save %s is saved: %v, with its unit active: %v", key, rec.Saved, st.Active)
		}
	}
	runs("beside a held team's saved VMs", otherGuarded, otherVM)

	for _, key := range []string{heldVM, heldGuarded} {
		if err = e.restore(t.Context(), key); err != nil {
			t.Fatalf("wake %s while its team is held: %v", key, err)
		}
		// The rules are read before the VM is asked anything: a tap that
		// came up outside them was open until a probe found it.
		rec, loadErr := e.load(key)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		tap := tapName(rec.Net, rec.Egress)
		if _, err = net.InterfaceByName(tap); err != nil {
			t.Fatalf("after its wake the tap of %s is not on the machine: %v", key, err)
		}
		rules, listErr := exec.Command("nft", "list", "table", "inet", teamTable).CombinedOutput()
		if listErr != nil {
			t.Fatalf("read the rules that hold the teams: %v: %s", listErr, rules)
		}
		drops := 0
		for line := range strings.Lines(string(rules)) {
			if !strings.Contains(line, " drop") {
				continue
			}
			drops++
			if !strings.Contains(line, `"`+tap+`"`) {
				t.Fatalf("after its wake the tap %s of %s is not cut by %q", tap, key, strings.TrimSpace(line))
			}
		}
		if drops != 2 {
			t.Fatalf("the rules that hold the teams cut in %d places, want 2:\n%s", drops, rules)
		}
		if got := guest(key); got != before[key] {
			t.Fatalf("after its wake %s is not the guest that was saved: %q, was %q", key, got, before[key])
		}
	}
	cut("woken while held", heldGuarded, heldVM)
	runs("beside a held team's woken VMs", otherGuarded, otherVM)

	if err = taps.Restore(held); err != nil {
		t.Fatal(err)
	}
	runs("woken and let run", heldGuarded, heldVM)
	runs("beside the team let run", otherGuarded, otherVM)
}
