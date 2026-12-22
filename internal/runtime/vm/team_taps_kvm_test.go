//go:build kvm

package vm

import (
	"bufio"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/egress"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// TestKVMTeamTaps holds the taps of one of two teams that run a session of
// the same name: a block rejects that team's new connections to the
// machine and through it while a connection it had open goes on, a cut
// stops that one too, a restore lifts both, and the other team's VM reaches
// what it reached throughout. A network that goes from the held team's VM
// to the other team's next one is not held. The controllers' addresses are
// rejected from an open VM and refused by the proxy to a VM with egress
// control, and reached again once a later set leaves them out.
func TestKVMTeamTaps(t *testing.T) {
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
	slice := func(team teamkey.Key) string { return "aether-t-" + team.String() + ".slice" }
	e.cfg.Teams = &TeamLayout{
		Root:  filepath.Join(dataDir, "teams"),
		Slice: slice,
		Cgroup: func(cgroupRoot string, team teamkey.Key) string {
			return filepath.Join(cgroupRoot, runtime.SessionSlice, "aether-t.slice", slice(team))
		},
		SameFilesystem: disk.SameFilesystem,
	}
	if err := e.cfg.Teams.check(dataDir); err != nil {
		t.Fatal(err)
	}
	taps, err := (&Host{e: e}).TeamTaps()
	if err != nil {
		t.Fatal(err)
	}
	const held, other = teamkey.Key("tkvmtapaaaa22"), teamkey.Key("tkvmtapbbbb22")
	if !held.Valid() || !other.Valid() {
		t.Fatalf("%s or %s is no team key", held, other)
	}
	heldVM, otherVM := held.String()+"-run-vmtap", other.String()+"-run-vmtap"
	probeVM(t, e, heldVM, false)
	probeVM(t, e, otherVM, false)

	// The machine's own services: one greets and hangs up, one answers each
	// line it is sent on a connection it keeps.
	greeter, err := net.Listen("tcp", proxyAddr.String()+":18090")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = greeter.Close() })
	go func() {
		for c, acceptErr := greeter.Accept(); acceptErr == nil; c, acceptErr = greeter.Accept() {
			_, _ = fmt.Fprintln(c, "hello from the host")
			_ = c.Close()
		}
	}()
	keeper, err := net.Listen("tcp", proxyAddr.String()+":18091")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = keeper.Close() })
	kept := make(chan net.Conn)
	go func() {
		for c, acceptErr := keeper.Accept(); acceptErr == nil; c, acceptErr = keeper.Accept() {
			kept <- c
		}
	}()
	// open has key's guest connect to the keeper and send back each line it
	// reads there, for as long as the connection lasts.
	open := func(key string) net.Conn {
		t.Helper()
		script := fmt.Sprintf(`setsid bash -c 'exec 3<>/dev/tcp/%s/18091; while read -r line <&3; do echo "$line" >&3; done' </dev/null >/dev/null 2>&1 &`, proxyAddr)
		if out, code := vmRun(t, e, key, script); code != 0 {
			t.Fatalf("open a connection from %s: %s", key, out)
		}
		select {
		case c := <-kept:
			t.Cleanup(func() { _ = c.Close() })
			return c
		case <-time.After(10 * time.Second):
			t.Fatalf("%s opened no connection to the host", key)
			return nil
		}
	}
	answers := func(c net.Conn, word string) error {
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, writeErr := fmt.Fprintln(c, word); writeErr != nil {
			return writeErr
		}
		line, readErr := bufio.NewReader(c).ReadString('\n')
		if readErr != nil {
			return readErr
		}
		if strings.TrimSpace(line) != word {
			return fmt.Errorf("sent %q, read %q", word, line)
		}
		return nil
	}
	expect := func(what, got string, want bool) {
		t.Helper()
		prefix := "error:"
		if want {
			prefix = "connected:"
		}
		if !strings.HasPrefix(got, prefix) {
			t.Errorf("%s: %q", what, got)
		} else {
			t.Logf("%s: %s", what, got)
		}
	}
	// What a VM reaches: the machine's own service, and a server beyond the
	// machine where this one has a route to one.
	targets := map[string]string{"the host": proxyAddr.String() + ":18090"}
	var remote []netip.Addr
	if addrs, lookupErr := net.DefaultResolver.LookupNetIP(t.Context(), "ip", "example.com"); lookupErr == nil {
		for _, a := range addrs {
			if a = a.Unmap(); a.Is4() && strings.HasPrefix(dial(netip.AddrPortFrom(a, 80).String()), "connected:") {
				targets["a server beyond the host"] = netip.AddrPortFrom(a, 80).String()
			}
			remote = append(remote, a)
		}
	}
	if targets["a server beyond the host"] == "" {
		t.Log("example.com answers this host on no IPv4 address: the checks through the host are left out")
	}
	reaches := func(when, key string, want bool) {
		t.Helper()
		for what, target := range targets {
			expect(when+", "+key+" reaches "+what, probe(t, e, key, "dial "+target), want)
		}
	}

	reaches("before any hold", heldVM, true)
	reaches("before any hold", otherVM, true)
	heldConn, otherConn := open(heldVM), open(otherVM)
	for key, c := range map[string]net.Conn{heldVM: heldConn, otherVM: otherConn} {
		if err = answers(c, "open"); err != nil {
			t.Fatalf("the connection %s opened does not answer: %v", key, err)
		}
	}

	if err = taps.BlockNew(held); err != nil {
		t.Fatal(err)
	}
	reaches("blocked", heldVM, false)
	if err = answers(heldConn, "blocked"); err != nil {
		t.Errorf("a block ended a connection the team had open: %v", err)
	}
	reaches("beside a blocked team", otherVM, true)

	if err = taps.Cut(held); err != nil {
		t.Fatal(err)
	}
	if err = answers(heldConn, "cut"); err == nil {
		t.Error("a cut team's open connection still answers")
	}
	reaches("cut", heldVM, false)
	reaches("beside a cut team", otherVM, true)
	if err = answers(otherConn, "beside"); err != nil {
		t.Errorf("a cut ended the other team's connection: %v", err)
	}

	if err = taps.Restore(held); err != nil {
		t.Fatal(err)
	}
	reaches("restored", heldVM, true)
	if err = answers(open(heldVM), "restored"); err != nil {
		t.Errorf("a restored team's new connection does not answer: %v", err)
	}
	reaches("beside a restored team", otherVM, true)

	// The cut team's VM goes, and the other team's next VM takes its network.
	rec, err := e.load(heldVM)
	if err != nil {
		t.Fatal(err)
	}
	if err = taps.Cut(held); err != nil {
		t.Fatal(err)
	}
	if err = e.destroy(t.Context(), heldVM); err != nil {
		t.Fatal(err)
	}
	next := other.String() + "-run-vmtap2"
	probeVM(t, e, next, false)
	if got, loadErr := e.load(next); loadErr != nil || got.Net != rec.Net {
		t.Fatalf("the other team's next VM took network %+v, want the cut VM's %d: %v", got, rec.Net, loadErr)
	}
	reaches("on a cut team's old network", next, true)
	if err = taps.Restore(held); err != nil {
		t.Fatal(err)
	}

	if len(remote) == 0 {
		t.Log("example.com does not resolve on this host: the address checks are left out")
		return
	}
	guarded := other.String() + "-run-vmtap3"
	ws := &domain.Workspace{ID: "ws-vmtap", Environment: domain.WorkspaceEnvironment{Egress: domain.EgressPolicy{On: true, Hosts: []string{"example.com"}}}}
	proxy := egress.New(&Runtime{vms: e}, probeStore{domain.RunID(guarded): ws}, probeBus{})
	if _, err = proxy.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Close() })
	probeVM(t, e, guarded, true)
	through := func() string {
		return probe(t, e, guarded, "connect "+proxyAddr.String()+":3128 example.com:443")
	}
	if got := through(); !strings.Contains(got, " 200 ") {
		t.Fatalf("the proxy refused a host the workspace allows: %s", got)
	}
	if err = taps.SetAddresses(t.Context(), proxy, remote); err != nil {
		t.Fatal(err)
	}
	if got := through(); !strings.Contains(got, " 403 ") {
		t.Errorf("the proxy connected a VM to a controller's address: %s", got)
	}
	beyond, routed := targets["a server beyond the host"]
	if routed {
		expect("an open VM reaches a controller's address", probe(t, e, otherVM, "dial "+beyond), false)
	}
	// A VM booted after the set is held to it too.
	late := held.String() + "-run-vmtap4"
	probeVM(t, e, late, false)
	if routed {
		expect("a VM booted later reaches a controller's address", probe(t, e, late, "dial "+beyond), false)
	}
	if err = taps.SetAddresses(t.Context(), proxy, []netip.Addr{netip.MustParseAddr("192.0.2.99")}); err != nil {
		t.Fatal(err)
	}
	if got := through(); !strings.Contains(got, " 200 ") {
		t.Errorf("the proxy still refuses an address a later set left out: %s", got)
	}
	if routed {
		expect("an open VM reaches an address a later set left out", probe(t, e, otherVM, "dial "+beyond), true)
	}
}
