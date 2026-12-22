package vm

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/egress"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// The calls a machine's start makes, in its order, on the one holder and
// one proxy: each team with a VM is held, the whole set of addresses is
// set before any hold is lifted, a set that fails leaves every hold and is
// made again, one team is let run beside the other's hold, the set grows
// before a new controller is dialed, and a process that starts again holds
// both teams and sets what the last one had, an address no order names any
// more among them.
func TestTeamTapsUnderAWorkersStart(t *testing.T) {
	h, host, keys := threeVMs(t)
	e := h.engine
	l := watchNft(e)
	taps, err := host.TeamTaps()
	if err != nil {
		t.Fatal(err)
	}
	proxy := egress.New(nil, nil, nil)
	a, b := tapOf(t, e, keys[1]), tapOf(t, e, keys[2])
	parse := func(addrs ...string) []netip.Addr {
		out := make([]netip.Addr, len(addrs))
		for i, addr := range addrs {
			out[i] = netip.MustParseAddr(addr)
		}
		return out
	}
	rejects := func(of *engine, what string, addrs ...string) {
		t.Helper()
		rules, readErr := os.ReadFile(filepath.Join(of.root, firewallFile))
		want := `iifname "aethervm*" ip daddr { ` + strings.Join(addrs, ", ") + ` } reject with icmpx admin-prohibited`
		if readErr != nil || !strings.Contains(string(rules), want) {
			t.Fatalf("%s: the VM firewall does not reject %v: %v\n%s", what, addrs, readErr, rules)
		}
	}
	hold := func(of *TeamTaps) {
		t.Helper()
		for _, team := range []teamkey.Key{teamA, teamB} {
			if cutErr := of.Cut(team); cutErr != nil {
				t.Fatal(cutErr)
			}
		}
	}
	// A cell machine and a retiring controller no order names, the fleet
	// service, and each team's controller.
	first := []string{"192.0.2.1", "192.0.2.10", "192.0.2.20", "198.51.100.7", "198.51.100.9"}
	grown := []string{"192.0.2.1", "192.0.2.10", "192.0.2.20", "192.0.2.30", "198.51.100.7", "198.51.100.9"}

	hold(taps)
	expectHeld(t, l, "each team held at the start", "", tapSet(a, b))

	broken := errors.New("nft is broken")
	l.fail(nil, broken)
	if err = taps.SetAddresses(t.Context(), proxy, parse(first...)); !errors.Is(err, broken) {
		t.Fatalf("a set the firewall did not take = %v", err)
	}
	expectHeld(t, l, "after a set that failed", "", tapSet(a, b))
	l.fail(nil, nil)
	if err = taps.SetAddresses(t.Context(), proxy, parse(first...)); err != nil {
		t.Fatalf("the same set again: %v", err)
	}
	rejects(e, "the start's set", first...)
	expectHeld(t, l, "after the start's set", "", tapSet(a, b))

	if err = taps.Restore(teamA); err != nil {
		t.Fatal(err)
	}
	expectHeld(t, l, "team A let run beside team B's hold", "", b)
	rejects(e, "after a team was let run", first...)

	if err = taps.SetAddresses(t.Context(), proxy, parse(grown...)); err != nil {
		t.Fatalf("the set before a new controller is dialed: %v", err)
	}
	rejects(e, "the grown set", grown...)
	expectHeld(t, l, "after the grown set", "", b)

	again := h.newEngine(e.cfg.DataDir)
	again.cfg.Teams = e.cfg.Teams
	later := watchNft(again)
	restarted, err := (&Host{e: again}).TeamTaps()
	if err != nil {
		t.Fatal(err)
	}
	hold(restarted)
	expectHeld(t, later, "each team held at the next start", "", tapSet(a, b))
	if err = restarted.SetAddresses(t.Context(), egress.New(nil, nil, nil), parse(grown...)); err != nil {
		t.Fatalf("the next start's set: %v", err)
	}
	rejects(again, "the next start's set", grown...)
	if err = restarted.Restore(teamA); err != nil {
		t.Fatal(err)
	}
	expectHeld(t, later, "team A let run after the next start", "", b)
}
