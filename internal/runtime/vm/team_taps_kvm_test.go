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

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// TestKVMTeamTaps holds the taps of one of two teams that run sessions of
// the same names: a block rejects that team's new connections to the
// machine and through it while a connection it had open goes on, a cut
// stops that one too, a restore lifts both, and the other team's VMs reach
// what they reached throughout. A network that goes from the held team's VM
// to the other team's next one is not held. The controllers' addresses are
// rejected from an open VM and refused by the proxy to a VM with egress
// control, and reached again once a later set leaves them out.
//
// A VM reaches the machine only where the VM firewall lets it, whatever the
// machine's own input policy: a VM with egress control at the proxy's port,
// where a listener of the test's stands until the proxy takes the port for
// the address checks. Through the machine an open VM reaches the server
// splitRoutes puts behind a link of the machine's own.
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
	slice := func(team teamkey.Key) string { return "cloudfield-t-" + team.String() + ".slice" }
	e.cfg.Teams = &TeamLayout{
		Root:  filepath.Join(dataDir, "teams"),
		Slice: slice,
		Cgroup: func(cgroupRoot string, team teamkey.Key) string {
			return filepath.Join(cgroupRoot, runtime.SessionSlice, "cloudfield-t.slice", slice(team))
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
	// Each team has an open VM and one with egress control.
	heldVM, otherVM := held.String()+"-run-vmtap", other.String()+"-run-vmtap"
	heldGuarded, otherGuarded := held.String()+"-run-vmtapg", other.String()+"-run-vmtapg"
	probeVM(t, e, heldVM, false)
	probeVM(t, e, otherVM, false)
	probeVM(t, e, heldGuarded, true)
	probeVM(t, e, otherGuarded, true)
	splitRoutes(t)
	// The link splitRoutes added is one the firewall lets open VMs out by
	// from the next load on, as at the next VM boot.
	if err = e.ensureNetwork(t.Context()); err != nil {
		t.Fatal(err)
	}
	const beyond = "198.51.100.1"
	through := beyond + ":8080"
	if got := dial(through); !strings.HasPrefix(got, "connected:") {
		t.Fatalf("the machine does not reach the server behind its own link: %s", got)
	}

	// The machine's own service: it greets, hangs up on a client that sends
	// nothing back, and keeps the connection of one that asks it to.
	machine := netip.AddrPortFrom(proxyAddr, egress.Port).String()
	service, err := net.Listen("tcp", machine)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	kept := make(chan keptConn)
	go func() {
		for c, acceptErr := service.Accept(); acceptErr == nil; c, acceptErr = service.Accept() {
			go func() {
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				_, _ = fmt.Fprintln(c, "hello from the host")
				r := bufio.NewReader(c)
				if line, _ := r.ReadString('\n'); strings.TrimSpace(line) != "keep" {
					_ = c.Close()
					return
				}
				select {
				case kept <- keptConn{c, r}:
				case <-t.Context().Done():
					_ = c.Close()
				}
			}()
		}
	}()
	// open has key's guest connect to the service, ask it to keep the
	// connection and send back each line it reads there, for as long as the
	// connection lasts.
	open := func(key string) keptConn {
		t.Helper()
		script := fmt.Sprintf(`setsid bash -c 'exec 3<>/dev/tcp/%s/%d; read -r greeting <&3; echo keep >&3; while read -r line <&3; do echo "$line" >&3; done' </dev/null >/dev/null 2>&1 &`, proxyAddr, egress.Port)
		if out, code := vmRun(t, e, key, script); code != 0 {
			t.Fatalf("open a connection from %s: %s", key, out)
		}
		select {
		case c := <-kept:
			t.Cleanup(func() { _ = c.Close() })
			return c
		case <-time.After(10 * time.Second):
			t.Fatalf("%s opened no connection to the host", key)
			return keptConn{}
		}
	}
	answers := func(c keptConn, word string) error {
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, writeErr := fmt.Fprintln(c, word); writeErr != nil {
			return writeErr
		}
		line, readErr := c.lines.ReadString('\n')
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
	// What a team's VMs reach: the machine's own service from the one with
	// egress control, and a server beyond the machine from the open one.
	reaches := func(when, guarded, plain string, want bool) {
		t.Helper()
		expect(when+", "+guarded+" reaches the host", probe(t, e, guarded, "dial "+machine), want)
		expect(when+", "+plain+" reaches a server beyond the host", probe(t, e, plain, "dial "+through), want)
	}

	reaches("before any hold", heldGuarded, heldVM, true)
	reaches("before any hold", otherGuarded, otherVM, true)
	heldConn, otherConn := open(heldGuarded), open(otherGuarded)
	for key, c := range map[string]keptConn{heldGuarded: heldConn, otherGuarded: otherConn} {
		if err = answers(c, "open"); err != nil {
			t.Fatalf("the connection %s opened does not answer: %v", key, err)
		}
	}

	if err = taps.BlockNew(held); err != nil {
		t.Fatal(err)
	}
	reaches("blocked", heldGuarded, heldVM, false)
	if err = answers(heldConn, "blocked"); err != nil {
		t.Errorf("a block ended a connection the team had open: %v", err)
	}
	reaches("beside a blocked team", otherGuarded, otherVM, true)

	if err = taps.Cut(held); err != nil {
		t.Fatal(err)
	}
	if err = answers(heldConn, "cut"); err == nil {
		t.Error("a cut team's open connection still answers")
	}
	reaches("cut", heldGuarded, heldVM, false)
	reaches("beside a cut team", otherGuarded, otherVM, true)
	if err = answers(otherConn, "beside"); err != nil {
		t.Errorf("a cut ended the other team's connection: %v", err)
	}

	if err = taps.Restore(held); err != nil {
		t.Fatal(err)
	}
	reaches("restored", heldGuarded, heldVM, true)
	if err = answers(open(heldGuarded), "restored"); err != nil {
		t.Errorf("a restored team's new connection does not answer: %v", err)
	}
	reaches("beside a restored team", otherGuarded, otherVM, true)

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
	expect("on a cut team's old network, "+next+" reaches a server beyond the host", probe(t, e, next, "dial "+through), true)
	expect("cut, "+heldGuarded+" reaches the host", probe(t, e, heldGuarded, "dial "+machine), false)
	if err = taps.Restore(held); err != nil {
		t.Fatal(err)
	}

	// The proxy takes its port from the test's listener. A workspace allows
	// the server by its address, which the proxy then checks as it checks
	// the addresses a name resolves to.
	if err = service.Close(); err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{ID: "ws-vmtap", Environment: domain.WorkspaceEnvironment{Egress: domain.EgressPolicy{On: true, Hosts: []string{beyond}}}}
	proxy := egress.New(&Runtime{vms: e}, probeStore{domain.RunID(otherGuarded): ws}, probeBus{})
	if _, err = proxy.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Close() })
	proxied := func() string {
		return probe(t, e, otherGuarded, "connect "+machine+" "+through)
	}
	if got := proxied(); !strings.Contains(got, " 200 ") {
		t.Fatalf("the proxy refused a host the workspace allows: %s", got)
	}
	controller := []netip.Addr{netip.MustParseAddr(beyond)}
	if err = taps.SetAddresses(t.Context(), proxy, controller); err != nil {
		t.Fatal(err)
	}
	if got := proxied(); !strings.Contains(got, " 403 ") {
		t.Errorf("the proxy connected a VM to a controller's address: %s", got)
	}
	expect("an open VM reaches a controller's address", probe(t, e, otherVM, "dial "+through), false)
	// A VM booted after the set is held to it too.
	late := held.String() + "-run-vmtap4"
	probeVM(t, e, late, false)
	expect("a VM booted later reaches a controller's address", probe(t, e, late, "dial "+through), false)
	if err = taps.SetAddresses(t.Context(), proxy, []netip.Addr{netip.MustParseAddr("192.0.2.99")}); err != nil {
		t.Fatal(err)
	}
	if got := proxied(); !strings.Contains(got, " 200 ") {
		t.Errorf("the proxy still refuses an address a later set left out: %s", got)
	}
	expect("an open VM reaches an address a later set left out", probe(t, e, otherVM, "dial "+through), true)
}

// keptConn is a connection the test's listener kept, with what it has read
// of it.
type keptConn struct {
	net.Conn
	lines *bufio.Reader
}
