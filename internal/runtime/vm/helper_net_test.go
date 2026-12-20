package vm

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// commands records what the engine runs on the host from here on.
func (h *harness) commands() *[]string {
	var calls []string
	h.engine.run = func(_ context.Context, name string, args ...string) error {
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))
		return nil
	}
	return &calls
}

func egressSpec(key string) runtime.Spec {
	spec := sessionSpec(key)
	spec.Egress = true
	return spec
}

// A helper beside a session with egress control gets an address of its own
// that the host reaches by its VM's tap alone. The address names the
// helper's run to the egress proxy, also for a server that starts later,
// and the VM's own address still names its session. A VM without egress
// control gets none.
func TestAHelpersAddressNamesItsRun(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-open", sessionSpec("run-open"))
	h.createStarted("run-a", egressSpec("run-a"))
	h.createStarted("run-b", egressSpec("run-b"))
	calls := h.commands()
	rt := &Runtime{vms: h.engine}
	ctx := t.Context()
	if addr, err := rt.HelperAddress(ctx, "run-open", "run-x"); err != nil || addr.IsValid() || len(*calls) != 0 {
		t.Fatalf("the helper of a VM without egress control got %s, %v and the host ran %v; want no address and no route", addr, err, *calls)
	}
	first, err := rt.HelperAddress(ctx, "run-a", "run-c")
	if err != nil || !helperSubnet.Contains(first) {
		t.Fatalf("address of run-c = %s, %v; want one of %s", first, err, helperSubnet)
	}
	second, err := rt.HelperAddress(ctx, "run-b", "run-d")
	if err != nil || !helperSubnet.Contains(second) || second == first {
		t.Fatalf("address of run-d = %s, %v; want one of %s that is not run-c's %s", second, err, helperSubnet, first)
	}
	if again, againErr := rt.HelperAddress(ctx, "run-a", "run-c"); againErr != nil || again != first {
		t.Errorf("a repeat for run-c = %s, %v; want %s again", again, againErr, first)
	}
	_, guestA := netAddrs(2)
	_, guestB := netAddrs(3)
	want := []string{
		"ip route replace " + first.String() + "/32 via " + guestA.String() + " dev aethervme2",
		"ip route replace " + second.String() + "/32 via " + guestB.String() + " dev aethervme3",
		"ip route replace " + first.String() + "/32 via " + guestA.String() + " dev aethervme2",
	}
	if !slices.Equal(*calls, want) {
		t.Errorf("the host ran\n%s\nwant\n%s", strings.Join(*calls, "\n"), strings.Join(want, "\n"))
	}
	later := h.newEngine(filepath.Dir(h.engine.root))
	for addr, key := range map[netip.Addr]string{first: "run-c", second: "run-d", guestA: "run-a", guestB: "run-b"} {
		if got, keyErr := later.egressKey(addr); keyErr != nil || got != key {
			t.Errorf("%s names %q, %v; want %s", addr, got, keyErr, key)
		}
	}
	if got, keyErr := later.egressKey(second.Next()); !errors.Is(keyErr, runtime.ErrNotFound) {
		t.Errorf("an address no helper has names %q, %v", got, keyErr)
	}
}

// The firewall drops what a tap sends from an address the host does not
// route to that tap, so a helper's address is taken only from its own VM.
func TestTheFirewallTakesAnAddressOnlyFromTheTapItIsRoutedTo(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", egressSpec("run-a"))
	rules, err := os.ReadFile(filepath.Join(h.engine.root, firewallFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		`iifname "aethervm*" fib saddr . iif oif missing drop`,
		`iifname "aethervme*" ip daddr 10.200.0.1 tcp dport 3128 meta mark set meta mark | 0x1000000 accept`,
		`iifname "aethervme*" reject`,
	} {
		if !strings.Contains(string(rules), line) {
			t.Errorf("the firewall lacks %q:\n%s", line, rules)
		}
	}
	if strings.Contains(string(rules), helperSubnet.Addr().String()) {
		t.Errorf("the firewall names the helpers' range, which only routes hold:\n%s", rules)
	}
}

// An address a helper left names nobody, its route is removed, and the
// next helper gets another one.
func TestAForgottenHelpersAddressIsNotGivenToTheNext(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", egressSpec("run-a"))
	rt := &Runtime{vms: h.engine}
	ctx := t.Context()
	first, err := rt.HelperAddress(ctx, "run-a", "run-c")
	if err != nil {
		t.Fatal(err)
	}
	calls := h.commands()
	if err = rt.ForgetHelper(HelperID("run-a", guest.HelperRef{Run: "run-c", Incarnation: "life"})); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ip route del " + first.String() + "/32 dev aethervme1"}; !slices.Equal(*calls, want) {
		t.Errorf("forgetting the helper ran %v, want %v", *calls, want)
	}
	if got, keyErr := h.engine.egressKey(first); !errors.Is(keyErr, runtime.ErrNotFound) {
		t.Errorf("a forgotten helper's address names %q, %v; want nobody", got, keyErr)
	}
	next, err := rt.HelperAddress(ctx, "run-a", "run-d")
	if err != nil || !next.IsValid() || next == first {
		t.Fatalf("the next helper got %s, %v; want another address than %s", next, err, first)
	}
	// The route of a VM that stopped went with its tap: nothing is left to
	// remove, and the address is freed all the same.
	if err = h.engine.stop(ctx, "run-a", 0); err != nil {
		t.Fatal(err)
	}
	*calls = nil
	if err = rt.ForgetHelper(HelperID("run-a", guest.HelperRef{Run: "run-d", Incarnation: "life"})); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(*calls, func(call string) bool { return strings.HasPrefix(call, "ip route del") }) {
		t.Errorf("forgetting the helper of a stopped VM ran %v, want no route removed", *calls)
	}
	if got, keyErr := h.engine.egressKey(next); !errors.Is(keyErr, runtime.ErrNotFound) {
		t.Errorf("the address of a helper forgotten while its VM is stopped names %q, %v; want nobody", got, keyErr)
	}
}

// A forget whose write of the record fails says so and leaves the address
// naming its run; the next one frees it.
func TestAHelpersAddressStaysRecordedWhenItsForgetFails(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", egressSpec("run-a"))
	rt := &Runtime{vms: h.engine}
	addr, err := rt.HelperAddress(t.Context(), "run-a", "run-c")
	if err != nil {
		t.Fatal(err)
	}
	id := HelperID("run-a", guest.HelperRef{Run: "run-c", Incarnation: "life"})
	// The record's copy in the VM's directory is written first, and no
	// file is renamed over a directory.
	kept := h.engine.path("run-a", recordFile)
	if err = errors.Join(os.Remove(kept), os.Mkdir(kept, 0o700)); err != nil {
		t.Fatal(err)
	}
	if err = rt.ForgetHelper(id); err == nil || !strings.Contains(err.Error(), "forget the address of helper run-c in VM run-a") {
		t.Fatalf("a forget whose write fails = %v, want its error with the helper and the VM", err)
	}
	if got, keyErr := h.engine.egressKey(addr); keyErr != nil || got != "run-c" {
		t.Fatalf("after the forget that failed %s names %q, %v; want run-c", addr, got, keyErr)
	}
	if err = os.Remove(kept); err != nil {
		t.Fatal(err)
	}
	if err = rt.ForgetHelper(id); err != nil {
		t.Fatalf("the next forget = %v", err)
	}
	if got, keyErr := h.engine.egressKey(addr); !errors.Is(keyErr, runtime.ErrNotFound) {
		t.Errorf("after the next forget %s names %q, %v; want nobody", addr, got, keyErr)
	}
}

// A helper gets no address while another VM's record cannot be read, since
// the addresses that record holds would count as free; the error names
// that VM. A record this server refuses names nobody to the proxy either,
// and is passed over.
func TestAHelperAddressIsNotGivenBesideARecordThatCannotBeRead(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", egressSpec("run-a"))
	h.createStarted("run-b", egressSpec("run-b"))
	rt := &Runtime{vms: h.engine}
	ctx := t.Context()
	if err := os.WriteFile(h.engine.recordPath("run-b"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	addr, err := rt.HelperAddress(ctx, "run-a", "run-c")
	if err == nil || !strings.Contains(err.Error(), "run-b") || addr.IsValid() {
		t.Fatalf("beside a record that does not decode the helper got %s, %v; want no address and an error that names run-b", addr, err)
	}
	// A record whose path does not open stops it as well.
	if err = errors.Join(os.Remove(h.engine.recordPath("run-b")), os.Symlink(h.engine.recordPath("run-b"), h.engine.recordPath("run-b"))); err != nil {
		t.Fatal(err)
	}
	if addr, err = rt.HelperAddress(ctx, "run-a", "run-c"); err == nil || !strings.Contains(err.Error(), "run-b") || addr.IsValid() {
		t.Fatalf("beside a record that does not open the helper got %s, %v; want no address and an error that names run-b", addr, err)
	}
	// With no record of its own, the copy in the VM's directory is read,
	// and a link there is refused.
	kept := h.engine.path("run-b", recordFile)
	if err = errors.Join(os.Remove(h.engine.recordPath("run-b")), os.Remove(kept), os.Symlink(h.engine.path("run-a", recordFile), kept)); err != nil {
		t.Fatal(err)
	}
	if _, err = h.engine.load("run-b"); !errors.Is(err, errRecordRefused) {
		t.Fatalf("the record of run-b reads %v, want it refused", err)
	}
	if addr, err = rt.HelperAddress(ctx, "run-a", "run-c"); err != nil || !helperSubnet.Contains(addr) {
		t.Errorf("beside a refused record the helper got %s, %v; want an address", addr, err)
	}
}

// The tap of a boot or a wake is a new one, so the host routes the
// addresses of the VM's helpers to it again.
func TestAHelpersAddressIsRoutedAgainAfterABootAndAWake(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", egressSpec("run-a"))
	ctx := t.Context()
	addr, err := (&Runtime{vms: h.engine}).HelperAddress(ctx, "run-a", "run-c")
	if err != nil {
		t.Fatal(err)
	}
	_, guestAddr := netAddrs(1)
	route := "ip route replace " + addr.String() + "/32 via " + guestAddr.String() + " dev aethervme1"
	calls := h.commands()
	if err = h.engine.save(ctx, "run-a"); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.restore(ctx, "run-a"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(*calls, route) {
		t.Errorf("a wake ran no %q:\n%s", route, strings.Join(*calls, "\n"))
	}
	*calls = nil
	if err = h.engine.stop(ctx, "run-a", 0); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.start(ctx, "run-a"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(*calls, route) {
		t.Errorf("a boot ran no %q:\n%s", route, strings.Join(*calls, "\n"))
	}
}
