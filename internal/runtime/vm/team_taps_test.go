package vm

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// nftLog stands in for nft: it keeps each table it loaded, and loads none
// while told to fail.
type nftLog struct {
	mu           sync.Mutex
	failTeam     error
	failFirewall error
	failIptables error
	team         []string
	firewall     []string
	other        int
	// onLoad runs before a table is loaded, with the file's name.
	onLoad func(file string)
}

func watchNft(e *engine) *nftLog {
	l := &nftLog{}
	e.run = func(_ context.Context, name string, args ...string) error {
		if name == "iptables" {
			l.mu.Lock()
			defer l.mu.Unlock()
			return l.failIptables
		}
		if name != "nft" {
			return nil
		}
		path := args[len(args)-1]
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.onLoad != nil {
			l.onLoad(filepath.Base(path))
		}
		switch filepath.Base(path) {
		case teamFile:
			if l.failTeam != nil {
				return l.failTeam
			}
			l.team = append(l.team, string(data))
		case firewallFile:
			if l.failFirewall != nil {
				return l.failFirewall
			}
			l.firewall = append(l.firewall, string(data))
		default:
			l.other++
		}
		return nil
	}
	return l
}

func (l *nftLog) fail(team, firewall error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failTeam, l.failFirewall = team, firewall
}

func (l *nftLog) loads() (team, firewall, other int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.team), len(l.firewall), l.other
}

// held is the taps the team table loaded last blocks and cuts, each as the
// rules list them.
func (l *nftLog) held(t *testing.T) (blocked, cut string) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.team) == 0 {
		t.Fatal("no team table was loaded")
	}
	return heldTaps(t, l.team[len(l.team)-1])
}

var (
	tapDrop  = regexp.MustCompile(`(?m)^\t\t(iifname|oifname) \{ (.*) \} drop$`)
	tapBlock = regexp.MustCompile(`(?m)^\t\tiifname \{ (.*) \} ct state new reject with icmpx admin-prohibited$`)
)

func heldTaps(t *testing.T, rules string) (blocked, cut string) {
	t.Helper()
	const head = "table inet cloudfield_vm_team\ndelete table inet cloudfield_vm_team\n"
	if !strings.HasPrefix(rules, head) {
		t.Fatalf("the team table is not replaced whole:\n%s", rules)
	}
	drops, blocks := tapDrop.FindAllStringSubmatch(rules, -1), tapBlock.FindAllStringSubmatch(rules, -1)
	switch {
	case len(drops) == 0:
	case len(drops) != 2 || drops[0][1] != "iifname" || drops[1][1] != "oifname" || drops[0][2] != drops[1][2] ||
		!strings.Contains(rules, "type filter hook prerouting priority raw; policy accept;\n\t\tiifname") ||
		!strings.Contains(rules, "type filter hook postrouting priority filter; policy accept;\n\t\toifname"):
		t.Fatalf("a cut does not drop the same taps on the way in and on the way out:\n%s", rules)
	default:
		cut = drops[0][2]
	}
	switch {
	case len(blocks) == 0:
	case len(blocks) != 2 || blocks[0][1] != blocks[1][1] ||
		!strings.Contains(rules, "type filter hook input priority filter - 2; policy accept;\n\t\tiifname") ||
		!strings.Contains(rules, "type filter hook forward priority filter - 2; policy accept;\n\t\tiifname"):
		t.Fatalf("a block does not reject the same taps' new connections to the machine and through it:\n%s", rules)
	default:
		blocked = blocks[0][1]
	}
	if n := strings.Count(rules, "iifname") + strings.Count(rules, "oifname"); n != len(drops)+len(blocks) {
		t.Fatalf("the team table has a rule that is neither a cut nor a block:\n%s", rules)
	}
	if blocked == "" && cut == "" && rules != head {
		t.Fatalf("a table that holds nothing still has chains:\n%s", rules)
	}
	return blocked, cut
}

func tapOf(t *testing.T, e *engine, key string) string {
	t.Helper()
	rec := mustLoad(t, e, key)
	return strconv.Quote(tapName(rec.Net, rec.Egress))
}

func tapSet(taps ...string) string { return strings.Join(taps, ", ") }

func teamTaps(t *testing.T, e *engine) *TeamTaps {
	t.Helper()
	taps, err := (&Host{e: e}).TeamTaps()
	if err != nil {
		t.Fatal(err)
	}
	return taps
}

func expectHeld(t *testing.T, l *nftLog, what, blocked, cut string) {
	t.Helper()
	if gotBlocked, gotCut := l.held(t); gotBlocked != blocked || gotCut != cut {
		t.Errorf("%s: blocked { %s }, cut { %s }; want blocked { %s }, cut { %s }", what, gotBlocked, gotCut, blocked, cut)
	}
}

// Only a machine that keeps teams apart has a holder of taps, and it has
// one. A machine that never asked for it loads no table of its own, with a
// team layout or without.
func TestTeamTapsAreOneHolderOfAMachineThatKeepsTeamsApart(t *testing.T) {
	plain := newHarness(t)
	if taps, err := (&Host{e: plain.engine}).TeamTaps(); err == nil || taps != nil {
		t.Fatalf("a machine with no team layout gave %v, %v", taps, err)
	}
	for name, h := range map[string]*harness{"no team layout": plain, "a team layout": newTeamHarness(t)} {
		l := watchNft(h.engine)
		h.createStarted("run-a", sessionSpec("run-a"))
		if err := h.engine.blockNewConnections(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		if team, firewall, other := l.loads(); team != 0 || firewall != 1 || other != 1 {
			t.Errorf("%s: a boot and a block loaded %d team tables, %d firewalls and %d others", name, team, firewall, other)
		}
		if exists(t, filepath.Join(h.engine.root, teamFile)) {
			t.Errorf("%s: the machine wrote a team table nobody asked for", name)
		}
	}
	h := newTeamHarness(t)
	l := watchNft(h.engine)
	first, second := teamTaps(t, h.engine), teamTaps(t, h.engine)
	if first != second {
		t.Error("one engine gave two holders")
	}
	if team, firewall, other := l.loads(); team+firewall+other != 0 {
		t.Errorf("asking for the holder loaded %d, %d and %d tables", team, firewall, other)
	}
	for _, key := range []teamkey.Key{"", "run", "taaaaaaaaaaa", teamA + "-run-a"} {
		for name, hold := range map[string]func(teamkey.Key) error{"BlockNew": first.BlockNew, "Cut": first.Cut, "Restore": first.Restore} {
			if err := hold(key); err == nil {
				t.Errorf("%s took %q for a team", name, key)
			}
		}
	}
	if team, _, _ := l.loads(); team != 0 || len(first.holds) != 0 {
		t.Errorf("a key that is no team's loaded %d tables and left the holds %v", team, first.holds)
	}
}

// Two teams run a session of the same name beside a session of no team:
// a hold names the taps of its team's VMs alone, a cut drops both ways and
// a block rejects only new connections, a restore lifts its own team's
// hold alone, and neither the VM firewall nor the host's own block of new
// connections is loaded again or lifted.
func TestTeamTapsHoldOneTeamsTapsOnly(t *testing.T) {
	h, _, keys := threeVMs(t)
	e := h.engine
	l := watchNft(e)
	if err := e.blockNewConnections(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	link, err := os.ReadFile(filepath.Join(e.root, linkFile))
	if err != nil {
		t.Fatal(err)
	}
	taps := teamTaps(t, e)
	none, a, b := tapOf(t, e, keys[0]), tapOf(t, e, keys[1]), tapOf(t, e, keys[2])
	if none == a || a == b || none == b {
		t.Fatalf("the three VMs share a tap: %s, %s, %s", none, a, b)
	}
	steps := []struct {
		what         string
		do           func(teamkey.Key) error
		team         teamkey.Key
		blocked, cut string
	}{
		{"team A blocked", taps.BlockNew, teamA, a, ""},
		{"team A blocked twice", taps.BlockNew, teamA, a, ""},
		{"team B cut beside it", taps.Cut, teamB, a, b},
		{"a block does not weaken team B's cut", taps.BlockNew, teamB, a, b},
		{"team A restored, team B still cut", taps.Restore, teamA, "", b},
		{"team A cut from open", taps.Cut, teamA, "", tapSet(a, b)},
		{"team B restored, team A still cut", taps.Restore, teamB, "", a},
		{"team B restored twice", taps.Restore, teamB, "", a},
		{"team B blocked beside team A's cut", taps.BlockNew, teamB, b, a},
		{"team A restored", taps.Restore, teamA, b, ""},
		{"a team with no VM cut", taps.Cut, "tcccccccccccc", b, ""},
		{"team B restored", taps.Restore, teamB, "", ""},
	}
	for _, s := range steps {
		if err = s.do(s.team); err != nil {
			t.Fatalf("%s: %v", s.what, err)
		}
		expectHeld(t, l, s.what, s.blocked, s.cut)
	}
	if err = taps.Restore("tcccccccccccc"); err != nil {
		t.Fatal(err)
	}
	if team, firewall, other := l.loads(); team != len(steps)+1 || firewall != 0 || other != 1 {
		t.Errorf("%d holds loaded %d team tables, %d firewalls and %d other tables", len(steps)+1, team, firewall, other)
	}
	if now, readErr := os.ReadFile(filepath.Join(e.root, linkFile)); readErr != nil || string(now) != string(link) || !strings.Contains(string(now), "ct state new reject") {
		t.Errorf("the host's own block of new connections changed: %v\n%s", readErr, now)
	}
	for _, rules := range l.team {
		if strings.Contains(rules, none) {
			t.Errorf("a hold named the tap of a session of no team:\n%s", rules)
		}
	}
}

// A hold that could not be loaded: a block and a restore leave the team as
// it was, so the next boot loads nothing the caller was not told of, and a
// cut stays owed, so the next boot loads it. Each is done by its retry.
func TestTeamTapsAfterAFailedLoad(t *testing.T) {
	h, _, keys := threeVMs(t)
	e := h.engine
	l := watchNft(e)
	taps := teamTaps(t, e)
	a, b := tapOf(t, e, keys[1]), tapOf(t, e, keys[2])
	boot := func() {
		t.Helper()
		if err := e.ensureNetwork(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	broken := errors.New("nft is broken")

	l.fail(broken, nil)
	if err := taps.BlockNew(teamA); !errors.Is(err, broken) {
		t.Fatalf("a block that was not loaded = %v", err)
	}
	l.fail(nil, nil)
	boot()
	expectHeld(t, l, "a boot after a block that failed", "", "")
	if err := taps.BlockNew(teamA); err != nil {
		t.Fatal(err)
	}
	expectHeld(t, l, "the block's retry", a, "")

	l.fail(broken, nil)
	if err := taps.Restore(teamA); !errors.Is(err, broken) {
		t.Fatalf("a restore that was not loaded = %v", err)
	}
	if err := taps.Cut(teamB); !errors.Is(err, broken) {
		t.Fatalf("a cut that was not loaded = %v", err)
	}
	if err := e.ensureNetwork(t.Context()); !errors.Is(err, broken) {
		t.Fatalf("a boot whose team table was not loaded = %v", err)
	}
	spec := sessionSpec(teamB + "-run-b")
	if _, err := e.create(t.Context(), spec.CreationKey, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	if err := e.start(t.Context(), spec.CreationKey); !errors.Is(err, broken) {
		t.Fatalf("the start of a VM whose team's hold was not loaded = %v", err)
	}
	if up, err := e.running(t.Context(), spec.CreationKey); err != nil || up {
		t.Fatalf("a VM runs whose tap no rule holds: %t, %v", up, err)
	}
	l.fail(nil, nil)
	boot()
	expectHeld(t, l, "a boot after a restore and a cut that failed", a, tapSet(b, tapOf(t, e, spec.CreationKey)))
	if err := taps.Restore(teamA); err != nil {
		t.Fatal(err)
	}
	if err := taps.Restore(teamB); err != nil {
		t.Fatal(err)
	}
	expectHeld(t, l, "both restored", "", "")
}

// A held team's VM whose record cannot be read: a block is refused whole
// and changes nothing, a cut is loaded for the taps that read and still
// answers with the error, and neither stops another team's hold. A VM that
// stops reading while its team is cut keeps the tap the rules had until it
// reads again and is destroyed: no new VM is given its network, and a
// record that names it all the same starts no VM and lifts nothing. Once
// the VM is destroyed its network is the next VM's.
func TestTeamTapsWithAnUnreadableRecord(t *testing.T) {
	h := newTeamHarness(t)
	e := h.engine
	for _, key := range []string{teamA + "-run-a", teamA + "-run-b", teamB + "-run-a"} {
		h.createStarted(key, sessionSpec(key))
	}
	l := watchNft(e)
	taps := teamTaps(t, e)
	a1, a2, b := tapOf(t, e, teamA+"-run-a"), tapOf(t, e, teamA+"-run-b"), tapOf(t, e, teamB+"-run-a")
	lost := mustLoad(t, e, teamA+"-run-b")
	record, err := os.ReadFile(e.recordPath(lost.Key))
	if err != nil {
		t.Fatal(err)
	}
	spoil := func() {
		t.Helper()
		if writeErr := os.WriteFile(e.recordPath(lost.Key), []byte("{"), 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}

	spoil()
	if err = taps.BlockNew(teamA); err == nil || !strings.Contains(err.Error(), lost.Key) {
		t.Fatalf("a block of a team with an unreadable VM = %v", err)
	}
	if team, _, _ := l.loads(); team != 0 {
		t.Fatalf("a refused block loaded %d tables", team)
	}
	if err = taps.BlockNew(teamB); err != nil {
		t.Fatalf("team A's unreadable VM stopped team B's block: %v", err)
	}
	expectHeld(t, l, "team B blocked", b, "")
	if err = taps.Cut(teamA); err == nil || !strings.Contains(err.Error(), lost.Key) {
		t.Fatalf("a cut of a team with an unreadable VM = %v", err)
	}
	expectHeld(t, l, "a cut with an unreadable VM", b, a1)
	if err = taps.Restore(teamB); err != nil {
		t.Fatalf("team A's unreadable VM stopped team B's restore: %v", err)
	}
	expectHeld(t, l, "team B restored", "", a1)

	if err = os.WriteFile(e.recordPath(lost.Key), record, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = taps.Cut(teamA); err != nil {
		t.Fatal(err)
	}
	expectHeld(t, l, "the cut's retry", "", tapSet(a1, a2))
	spoil()
	if err = taps.BlockNew(teamB); err != nil {
		t.Fatal(err)
	}
	both := tapSet(strconv.Quote(tapName(lost.Net, false)), strconv.Quote(tapName(lost.Net, true)))
	expectHeld(t, l, "a VM that stopped reading while cut", b, tapSet(a1, both))
	if err = e.ensureNetwork(t.Context()); err != nil {
		t.Fatal(err)
	}
	expectHeld(t, l, "a boot beside it", b, tapSet(a1, both))

	// The allocator skips a record it cannot read, but not the network the
	// rules hold for its VM: team B's next VM takes another. No VM starts
	// beside a record that cannot be read, and the table loaded for the boot
	// still cuts the unreadable VM's network.
	next := sessionSpec(teamB + "-run-b")
	if _, err = e.create(t.Context(), next.CreationKey, next, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	own := mustLoad(t, e, next.CreationKey).Net
	if own == lost.Net {
		t.Fatalf("team B's VM took network %d, which the rules hold for the unreadable VM", own)
	}
	b2 := tapOf(t, e, next.CreationKey)
	if err = e.start(t.Context(), next.CreationKey); err == nil || !strings.Contains(err.Error(), lost.Key) {
		t.Fatalf("a start beside an unreadable VM = %v", err)
	}
	if up, runErr := e.running(t.Context(), next.CreationKey); runErr != nil || up {
		t.Fatalf("a VM runs beside an unreadable one: %t, %v", up, runErr)
	}
	expectHeld(t, l, "a start refused beside an unreadable VM", tapSet(b, b2), tapSet(a1, both))

	// A record that names the held network all the same: the boot loads the
	// cut as it was and starts nothing, and a cut of either team says why.
	claim := mustLoad(t, e, next.CreationKey)
	claim.Net = lost.Net
	if err = e.store(claim); err != nil {
		t.Fatal(err)
	}
	if err = e.ensureNetwork(t.Context()); err == nil || !strings.Contains(err.Error(), lost.Key) || !strings.Contains(err.Error(), next.CreationKey) {
		t.Fatalf("a boot with a held network recorded for another VM = %v", err)
	}
	expectHeld(t, l, "a held network recorded for another VM", b, tapSet(a1, both))
	if err = e.start(t.Context(), next.CreationKey); err == nil {
		t.Fatal("a VM started on a network held for another")
	}
	if up, runErr := e.running(t.Context(), next.CreationKey); runErr != nil || up {
		t.Fatalf("a VM runs on a network held for another: %t, %v", up, runErr)
	}
	for _, team := range []teamkey.Key{teamA, teamB} {
		if err = taps.Cut(team); err == nil || !strings.Contains(err.Error(), next.CreationKey) {
			t.Fatalf("a cut of team %s with a held network recorded for another VM = %v", team, err)
		}
	}
	expectHeld(t, l, "both teams cut over it", "", tapSet(a1, a2, b, strconv.Quote(tapName(lost.Net, true))))
	if err = taps.Restore(teamB); err != nil {
		t.Fatalf("team A's unreadable VM stopped team B's restore: %v", err)
	}
	expectHeld(t, l, "team B restored over it", "", tapSet(a1, both))
	claim = mustLoad(t, e, next.CreationKey)
	claim.Net = own
	if err = e.store(claim); err != nil {
		t.Fatal(err)
	}
	if err = taps.BlockNew(teamB); err != nil {
		t.Fatal(err)
	}
	expectHeld(t, l, "the record names its own network again", tapSet(b, b2), tapSet(a1, both))

	// The VM reads again and is destroyed: team B's VM starts, and the one
	// after it takes the network.
	if err = os.WriteFile(e.recordPath(lost.Key), record, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = e.destroy(t.Context(), lost.Key); err != nil {
		t.Fatal(err)
	}
	if err = e.start(t.Context(), next.CreationKey); err != nil {
		t.Fatal(err)
	}
	if up, runErr := e.running(t.Context(), next.CreationKey); runErr != nil || !up {
		t.Fatalf("team B's VM runs: %t, %v", up, runErr)
	}
	expectHeld(t, l, "team B's VM beside a destroyed one", tapSet(b, b2), a1)
	reuse := teamB + "-run-c"
	h.createStarted(reuse, sessionSpec(reuse))
	if got := mustLoad(t, e, reuse).Net; got != lost.Net {
		t.Fatalf("team B's VM took network %d, want the destroyed VM's %d", got, lost.Net)
	}
	expectHeld(t, l, "team B's VM on the destroyed VM's network", tapSet(a2, b, b2), a1)
}

// A list of VMs that cannot be read holds nothing and says so: a block is
// refused, a cut is owed and loaded once the list reads.
func TestTeamTapsWithAnUnreadableList(t *testing.T) {
	h, _, keys := threeVMs(t)
	e := h.engine
	l := watchNft(e)
	taps := teamTaps(t, e)
	other := filepath.Join(e.cfg.Teams.Root, "tcccccccccccc")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(other, "vm")); err != nil {
		t.Fatal(err)
	}
	for name, hold := range map[string]func(teamkey.Key) error{"block": taps.BlockNew, "cut": taps.Cut} {
		if err := hold(teamA); err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Fatalf("a %s with a list that cannot be read = %v", name, err)
		}
	}
	if err := taps.Restore(teamB); err == nil {
		t.Fatal("a restore with a list that cannot be read answered nil")
	}
	if team, _, _ := l.loads(); team != 0 {
		t.Fatalf("%d tables were loaded from a list that cannot be read", team)
	}
	if err := os.Remove(filepath.Join(other, "vm")); err != nil {
		t.Fatal(err)
	}
	if err := e.ensureNetwork(t.Context()); err != nil {
		t.Fatal(err)
	}
	expectHeld(t, l, "a boot once the list reads", "", tapOf(t, e, keys[1]))
}

// A network goes from a held team's destroyed VM to another team's new
// one: the table is loaded before the new VM's unit starts, without the
// tap. A held team's own new VM has its tap held before its unit starts.
func TestTeamTapsFollowANetworkToItsNextVM(t *testing.T) {
	h := newTeamHarness(t)
	e := h.engine
	h.createStarted(teamA+"-run-a", sessionSpec(teamA+"-run-a"))
	l := watchNft(e)
	taps := teamTaps(t, e)
	first := mustLoad(t, e, teamA+"-run-a")
	tap := tapOf(t, e, first.Key)
	if err := taps.Cut(teamA); err != nil {
		t.Fatal(err)
	}
	expectHeld(t, l, "team A cut", "", tap)
	if err := e.destroy(t.Context(), first.Key); err != nil {
		t.Fatal(err)
	}

	// Each load of the table notes whether the VM about to boot already runs.
	var next string
	var loadedWhileUp bool
	l.mu.Lock()
	l.onLoad = func(file string) {
		if up, err := e.running(context.Background(), next); file == teamFile && (err != nil || up) {
			loadedWhileUp = true
		}
	}
	l.mu.Unlock()
	next = teamB + "-run-a"
	before, _, _ := l.loads()
	h.createStarted(next, sessionSpec(next))
	if got := mustLoad(t, e, next); got.Net != first.Net {
		t.Fatalf("team B's VM took network %d, want team A's old %d", got.Net, first.Net)
	}
	if after, _, _ := l.loads(); after != before+1 || loadedWhileUp {
		t.Fatalf("the boot loaded %d team tables, while its VM ran: %t", after-before, loadedWhileUp)
	}
	expectHeld(t, l, "team B's VM on team A's old network", "", "")

	next = teamA + "-run-b"
	h.createStarted(next, sessionSpec(next))
	if loadedWhileUp {
		t.Fatal("the held team's new VM ran before the table named its tap")
	}
	expectHeld(t, l, "the held team's new VM", "", tapOf(t, e, next))
	if strings.Contains(tapOf(t, e, next), tap) {
		t.Fatalf("team A's new VM has the tap %s, which team B's VM holds", tap)
	}

	// The same VM, moved to the other team under its session's name.
	if err := e.destroy(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	next = teamB + "-run-b"
	h.createStarted(next, sessionSpec(next))
	expectHeld(t, l, "the session moved to team B", "", "")
	if err := taps.Cut(teamB); err != nil {
		t.Fatal(err)
	}
	expectHeld(t, l, "team B cut", "", tapSet(tapOf(t, e, teamB+"-run-a"), tapOf(t, e, teamB+"-run-b")))
}

// A new process over VMs that outlived the last: it loads nothing until it
// is asked, then holds a team's taps by the records it finds.
func TestTeamTapsOfARestartedProcess(t *testing.T) {
	h, _, keys := threeVMs(t)
	old := watchNft(h.engine)
	if err := teamTaps(t, h.engine).Cut(teamB); err != nil {
		t.Fatal(err)
	}
	expectHeld(t, old, "the last process", "", tapOf(t, h.engine, keys[2]))

	e := h.newEngine(h.engine.cfg.DataDir)
	e.cfg.Teams = h.engine.cfg.Teams
	l := watchNft(e)
	taps := teamTaps(t, e)
	if team, firewall, other := l.loads(); team+firewall+other != 0 {
		t.Fatalf("a new holder loaded %d, %d and %d tables", team, firewall, other)
	}
	var blocked [][]netip.Addr
	addrs := []netip.Addr{netip.MustParseAddr("192.0.2.7")}
	if err := taps.setAddresses(t.Context(), func(a []netip.Addr) { blocked = append(blocked, a) }, addrs); err != nil {
		t.Fatal(err)
	}
	if len(l.firewall) != 1 || !strings.Contains(l.firewall[0], `iifname "cfdvm*" ip daddr { 192.0.2.7 } reject with icmpx admin-prohibited`) || !slices.Equal(blocked[len(blocked)-1], addrs) {
		t.Errorf("the new process did not protect %v on the VMs it found: proxy %v\n%s", addrs, blocked, strings.Join(l.firewall, "\n"))
	}
	for _, team := range []teamkey.Key{teamA, teamB} {
		if err := taps.Cut(team); err != nil {
			t.Fatal(err)
		}
	}
	expectHeld(t, l, "both teams cut again", "", tapSet(tapOf(t, e, keys[1]), tapOf(t, e, keys[2])))
	if err := taps.Restore(teamA); err != nil {
		t.Fatal(err)
	}
	expectHeld(t, l, "team A thawed", "", tapOf(t, e, keys[2]))
}

// Holds of two teams, boots and address changes at once: no load names a
// tap of a session of no team or cuts the team that is only ever blocked,
// and each team ends where its own last call left it.
func TestTeamTapsChangedAtOnce(t *testing.T) {
	h, _, keys := threeVMs(t)
	e := h.engine
	l := watchNft(e)
	taps := teamTaps(t, e)
	none, a, b := tapOf(t, e, keys[0]), tapOf(t, e, keys[1]), tapOf(t, e, keys[2])
	const rounds = 25
	var wg sync.WaitGroup
	each := func(do func(i int) error) {
		wg.Go(func() {
			for i := range rounds {
				if err := do(i); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	each(func(int) error {
		return errors.Join(taps.BlockNew(teamA), taps.Cut(teamA), taps.Restore(teamA), taps.Cut(teamA))
	})
	each(func(int) error { return errors.Join(taps.BlockNew(teamB), taps.Restore(teamB)) })
	each(func(int) error { return e.ensureNetwork(t.Context()) })
	each(func(i int) error {
		addr := netip.AddrFrom4([4]byte{192, 0, 2, byte(1 + i%2)})
		return taps.setAddresses(t.Context(), func([]netip.Addr) {}, []netip.Addr{addr})
	})
	wg.Wait()
	expectHeld(t, l, "after every change", "", a)
	for _, rules := range l.team {
		blocked, cut := heldTaps(t, rules)
		if strings.Contains(rules, none) || strings.Contains(cut, b) || blocked != "" && blocked != a && blocked != b && blocked != tapSet(a, b) {
			t.Fatalf("a load held blocked { %s }, cut { %s }", blocked, cut)
		}
	}
	if err := e.ensureNetwork(t.Context()); err != nil {
		t.Fatal(err)
	}
	if last := l.firewall[len(l.firewall)-1]; !strings.Contains(last, "ip daddr { 192.0.2.1 } reject") {
		t.Errorf("a boot after every change does not reject the address set last:\n%s", last)
	}
}

// The controllers' addresses change: both guards hold the old and the new
// set while the firewall is loaded and only the new set after it; a load
// that fails leaves both sets on both guards, at the next boot too, until
// the retry; and a set with no address, or one that is none, changes
// neither guard. The teams' holds stay as they were throughout.
func TestTeamTapsSetAddresses(t *testing.T) {
	h, _, keys := threeVMs(t)
	e := h.engine
	l := watchNft(e)
	taps := teamTaps(t, e)
	if err := taps.Cut(teamA); err != nil {
		t.Fatal(err)
	}
	parse := func(addrs ...string) []netip.Addr {
		out := make([]netip.Addr, len(addrs))
		for i, a := range addrs {
			out[i] = netip.MustParseAddr(a)
		}
		return out
	}
	var proxy []netip.Addr
	var proxyAtLoad [][]netip.Addr
	block := func(addrs []netip.Addr) { proxy = addrs }
	l.mu.Lock()
	l.onLoad = func(file string) {
		if file == firewallFile {
			proxyAtLoad = append(proxyAtLoad, proxy)
		}
	}
	l.mu.Unlock()
	rejects := func(rules string, addrs ...string) bool {
		if len(addrs) == 0 {
			return strings.Count(rules, "reject") == 3
		}
		return strings.Contains(rules, `iifname "cfdvm*" ip daddr { `+strings.Join(addrs, ", ")+` } reject with icmpx admin-prohibited`)
	}
	lastFirewall := func() string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(e.root, firewallFile))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	for name, addrs := range map[string][]netip.Addr{"no address": nil, "an address that is none": {netip.MustParseAddr("192.0.2.7"), {}}} {
		if err := taps.setAddresses(t.Context(), block, addrs); err == nil {
			t.Errorf("%s was taken for the controllers' addresses", name)
		}
	}
	if err := taps.SetAddresses(t.Context(), nil, parse("192.0.2.7")); err == nil {
		t.Error("the addresses were set with no proxy to refuse them")
	}
	if _, firewall, _ := l.loads(); firewall != 0 || proxy != nil || e.primary != nil {
		t.Fatalf("a refused set loaded %d firewalls, told the proxy %v and kept %v", firewall, proxy, e.primary)
	}

	first := parse("198.51.100.4", "::ffff:192.0.2.7", "2001:db8::1", "192.0.2.7")
	if err := taps.setAddresses(t.Context(), block, first); err != nil {
		t.Fatal(err)
	}
	if want := parse("192.0.2.7", "198.51.100.4", "2001:db8::1"); !slices.Equal(proxy, want) || !slices.Equal(proxyAtLoad[0], want) {
		t.Errorf("the proxy refuses %v, and %v while the firewall loaded; want %v", proxy, proxyAtLoad[0], want)
	}
	if !rejects(lastFirewall(), "192.0.2.7", "198.51.100.4") {
		t.Errorf("the firewall does not reject the first set:\n%s", lastFirewall())
	}

	// A controller is replaced: its old address is still given, as retiring.
	if err := taps.setAddresses(t.Context(), block, parse("203.0.113.9", "192.0.2.7")); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(proxyAtLoad[1], parse("192.0.2.7", "198.51.100.4", "203.0.113.9", "2001:db8::1")) || !slices.Equal(proxy, parse("192.0.2.7", "203.0.113.9")) {
		t.Errorf("the proxy refused %v while the firewall loaded and %v after", proxyAtLoad[1], proxy)
	}
	if !rejects(lastFirewall(), "192.0.2.7", "203.0.113.9") {
		t.Errorf("the firewall does not reject the current and the retiring address alone:\n%s", lastFirewall())
	}

	// The retiring address is withdrawn, and the firewall does not load.
	broken := errors.New("nft is broken")
	l.fail(nil, broken)
	if err := taps.setAddresses(t.Context(), block, parse("203.0.113.10")); !errors.Is(err, broken) {
		t.Fatalf("a set whose firewall did not load = %v", err)
	}
	union := parse("192.0.2.7", "203.0.113.9", "203.0.113.10")
	if !slices.Equal(proxy, union) || !slices.Equal(e.primary, union) {
		t.Errorf("after a failed set the proxy refuses %v and the next boot rejects %v, want %v", proxy, e.primary, union)
	}
	l.fail(nil, nil)
	h.createStarted(teamB+"-run-b", sessionSpec(teamB+"-run-b"))
	if !rejects(lastFirewall(), "192.0.2.7", "203.0.113.9", "203.0.113.10") {
		t.Errorf("a boot after a failed set does not reject both sets:\n%s", lastFirewall())
	}
	if err := taps.setAddresses(t.Context(), block, parse("203.0.113.10")); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(proxy, parse("203.0.113.10")) || !rejects(lastFirewall(), "203.0.113.10") {
		t.Errorf("after the retry the proxy refuses %v:\n%s", proxy, lastFirewall())
	}
	h.createStarted(teamA+"-run-b", sessionSpec(teamA+"-run-b"))
	if !rejects(lastFirewall(), "203.0.113.10") {
		t.Errorf("a later boot does not reject the addresses:\n%s", lastFirewall())
	}

	// A set of IPv6 addresses alone is the proxy's to refuse.
	if err := taps.setAddresses(t.Context(), block, parse("2001:db8::2")); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(proxy, parse("2001:db8::2")) || !rejects(lastFirewall()) {
		t.Errorf("an IPv6 set: the proxy refuses %v:\n%s", proxy, lastFirewall())
	}
	if err := taps.SetAddresses(t.Context(), egress.New(nil, nil, nil), parse("192.0.2.7")); err != nil {
		t.Fatal(err)
	}
	if !rejects(lastFirewall(), "192.0.2.7") {
		t.Errorf("with a proxy the firewall does not reject the address:\n%s", lastFirewall())
	}
	expectHeld(t, l, "team A's cut through every change", "", tapSet(tapOf(t, e, keys[1]), tapOf(t, e, teamA+"-run-b")))
}

// A change of the controllers' addresses that fails, step by step: the
// firewall that is loaded, whatever a later boot would load, rejects every
// address it rejected before the call, and the new ones from the load that
// took them. Only a firewall that could not be loaded at all is without
// the new ones, and then no VM starts. An address is given up by the last
// load of a call, which leaves both sets when it fails. The proxy refuses
// both sets and team A stays cut throughout.
func TestTeamTapsSetAddressesAfterAFailedStep(t *testing.T) {
	h, _, keys := threeVMs(t)
	e := h.engine
	l := watchNft(e)
	taps := teamTaps(t, e)
	if err := taps.Cut(teamA); err != nil {
		t.Fatal(err)
	}
	var proxy []netip.Addr
	set := func(addr string) error {
		return taps.setAddresses(t.Context(), func(addrs []netip.Addr) { proxy = addrs }, []netip.Addr{netip.MustParseAddr(addr)})
	}
	const first, second, third = "192.0.2.7", "203.0.113.9", "203.0.113.10"
	const notLoaded = "keeps the set it loaded last"
	broken := errors.New("the step is broken")
	expect := func(what string, loads int, loaded string, refused ...string) {
		t.Helper()
		if len(l.firewall) != loads {
			t.Fatalf("%s: %d firewalls were loaded, want %d", what, len(l.firewall), loads)
		}
		if last := l.firewall[loads-1]; !strings.Contains(last, `iifname "cfdvm*" ip daddr { `+loaded+` } reject with icmpx admin-prohibited`) {
			t.Errorf("%s: the loaded firewall does not reject { %s } alone:\n%s", what, loaded, last)
		}
		want := make([]netip.Addr, len(refused))
		for i, a := range refused {
			want[i] = netip.MustParseAddr(a)
		}
		if !slices.Equal(proxy, want) {
			t.Errorf("%s: the proxy refuses %v, want %v", what, proxy, want)
		}
		expectHeld(t, l, what, "", tapOf(t, e, keys[1]))
	}
	failed := func(what string, err error, firewallLoaded bool) {
		t.Helper()
		if !errors.Is(err, broken) || strings.Contains(err.Error(), notLoaded) == firewallLoaded {
			t.Fatalf("%s = %v", what, err)
		}
	}

	if err := set(first); err != nil {
		t.Fatal(err)
	}
	expect("the first set", 1, first, first)

	// The first address is withdrawn, and a step after the firewall fails.
	l.fail(broken, nil)
	failed("a set whose team table did not load", set(second), true)
	expect("a set whose team table did not load", 2, first+", "+second, first, second)
	l.fail(nil, nil)
	l.mu.Lock()
	l.failIptables = broken
	l.mu.Unlock()
	failed("a set whose iptables rule was not added", set(second), true)
	expect("a set whose iptables rule was not added", 3, first+", "+second, first, second)
	l.mu.Lock()
	l.failIptables = nil
	l.mu.Unlock()

	// The firewall takes no new address: it keeps the last load, and no VM
	// starts.
	l.fail(nil, broken)
	failed("a set whose firewall did not load", set(third), false)
	expect("a set whose firewall did not load", 3, first+", "+second, first, second, third)
	spec := sessionSpec(teamB + "-run-b")
	if _, err := e.create(t.Context(), spec.CreationKey, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	if err := e.start(t.Context(), spec.CreationKey); !errors.Is(err, broken) {
		t.Fatalf("the start of a VM while the firewall does not load = %v", err)
	}
	if up, err := e.running(t.Context(), spec.CreationKey); err != nil || up {
		t.Fatalf("a VM runs behind a firewall without the new address: %t, %v", up, err)
	}
	l.fail(nil, nil)

	// The firewall takes both sets, and not the new set alone.
	firewalls := 0
	l.mu.Lock()
	l.onLoad = func(file string) {
		if file != firewallFile {
			return
		}
		if firewalls++; firewalls == 2 {
			l.failFirewall = broken
		}
	}
	l.mu.Unlock()
	all := first + ", " + second + ", " + third
	failed("a set whose last load failed", set(third), true)
	expect("a set whose last load failed", 4, all, first, second, third)
	l.mu.Lock()
	l.onLoad, l.failFirewall = nil, nil
	l.mu.Unlock()
	if err := e.ensureNetwork(t.Context()); err != nil {
		t.Fatal(err)
	}
	expect("a boot after it", 5, all, first, second, third)

	if err := set(third); err != nil {
		t.Fatal(err)
	}
	expect("the retry", 7, third, third)
}

// A VM whose record stopped reading keeps its network, whatever its team's
// hold: no VM is given a network while the one that VM may still run on is
// not known, and another team's hold names that team's taps alone.
func TestTeamTapsLeaveTheNetworkOfAnUnreadableRecord(t *testing.T) {
	spoils := map[string]func(path string) error{
		"a record that does not decode": func(path string) error {
			return os.WriteFile(path, []byte("{"), 0o600)
		},
		"a record that cannot be looked for": func(path string) error {
			if err := os.Remove(path); err != nil {
				return err
			}
			return os.Symlink(filepath.Base(path), path)
		},
	}
	for name, spoil := range spoils {
		t.Run(name, func(t *testing.T) {
			h := newTeamHarness(t)
			e := h.engine
			for _, key := range []string{teamA + "-run-a", teamB + "-run-a"} {
				h.createStarted(key, sessionSpec(key))
			}
			lost := mustLoad(t, e, teamA+"-run-a")
			b := tapOf(t, e, teamB+"-run-a")
			path := e.recordPath(lost.Key)
			record, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err = spoil(path); err != nil {
				t.Fatal(err)
			}
			next := sessionSpec(teamB + "-run-b")
			declined := func(when string) {
				t.Helper()
				_, createErr := e.create(t.Context(), next.CreationKey, next, options{Kind: vmkind.Session})
				if createErr == nil {
					t.Fatalf("%s: team B's VM was given network %d beside team A's VM on network %d, whose record cannot be read", when, mustLoad(t, e, next.CreationKey).Net, lost.Net)
				}
				if !strings.Contains(createErr.Error(), lost.Key) {
					t.Fatalf("%s: a create beside an unreadable record = %v, want it to name %s", when, createErr, lost.Key)
				}
			}
			declined("before any hold")

			l := watchNft(e)
			taps := teamTaps(t, e)
			if err = taps.BlockNew(teamB); err != nil {
				t.Fatalf("team A's unreadable VM stopped team B's block: %v", err)
			}
			expectHeld(t, l, "team B blocked", b, "")
			declined("with team B blocked")
			if err = e.ensureNetwork(t.Context()); err != nil {
				t.Fatal(err)
			}
			expectHeld(t, l, "a boot beside it", b, "")

			if err = os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path, record, 0o600); err != nil {
				t.Fatal(err)
			}
			h.createStarted(next.CreationKey, next)
			if got := mustLoad(t, e, next.CreationKey).Net; got == lost.Net {
				t.Fatalf("team B's VM took network %d, which team A's VM holds", got)
			}
			expectHeld(t, l, "the record reads again", tapSet(b, tapOf(t, e, next.CreationKey)), "")
		})
	}
}

// Records of one team that name one network hold each tap they name, once,
// whichever record is read first.
func TestTeamTapsHoldEachTapRecordedForANetwork(t *testing.T) {
	for name, egressFirst := range map[string]bool{"the plain tap first": false, "the egress tap first": true} {
		t.Run(name, func(t *testing.T) {
			h := newTeamHarness(t)
			e := h.engine
			keys := []string{teamA + "-run-a", teamA + "-run-b", teamA + "-run-c", teamB + "-run-a"}
			for _, key := range keys {
				h.createStarted(key, sessionSpec(key))
			}
			index := mustLoad(t, e, keys[0]).Net
			for i, key := range keys[:3] {
				rec := mustLoad(t, e, key)
				rec.Net, rec.Egress = index, (i == 0) == egressFirst
				if err := e.store(rec); err != nil {
					t.Fatal(err)
				}
			}
			l := watchNft(e)
			taps := teamTaps(t, e)
			both := tapSet(strconv.Quote(tapName(index, false)), strconv.Quote(tapName(index, true)))
			if err := taps.Cut(teamA); err != nil {
				t.Fatal(err)
			}
			expectHeld(t, l, "team A cut", "", both)
			if err := taps.Restore(teamA); err != nil {
				t.Fatal(err)
			}
			if err := taps.BlockNew(teamA); err != nil {
				t.Fatal(err)
			}
			expectHeld(t, l, "team A blocked", both, "")
		})
	}
}

// A VM whose record an earlier release kept and this server refuses has
// only its last launch to name its network. A cold boot's launch names the
// tap, and a hold names the network of a VM it read; a launch that woke the
// VM names none, so with no hold no VM is given a network beside it.
func TestTeamTapsLeaveTheNetworkOfAWokenVMWithARefusedRecord(t *testing.T) {
	cases := map[string]struct {
		woken, held, declined bool
	}{
		"woken":           {woken: true, declined: true},
		"woken and held":  {woken: true, held: true},
		"booted":          {},
		"booted and held": {held: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newTeamHarness(t)
			e := h.engine
			for _, key := range []string{teamA + "-run-a", teamB + "-run-a"} {
				h.createStarted(key, sessionSpec(key))
			}
			lost := mustLoad(t, e, teamA+"-run-a")
			if c.woken {
				// As loadSaved writes it: no disks, processors, memory or network.
				booted, err := readLaunch(e.dir(lost.Key))
				if err != nil {
					t.Fatal(err)
				}
				booted.Args = []string{
					"--api-socket", "path=" + e.path(lost.Key, apiSocket), "--event-monitor", "path=" + e.path(lost.Key, eventsFile),
					"--restore", "source_url=file://" + e.path(lost.Key, snapshotDir) + ",memory_restore_mode=copyonwrite",
				}
				data, err := json.Marshal(booted)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(e.path(lost.Key, launchFile), data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if c.held {
				watchNft(e)
				if err := teamTaps(t, e).Cut(teamA); err != nil {
					t.Fatal(err)
				}
			}
			kept := e.path(lost.Key, recordFile)
			if err := errors.Join(os.Remove(e.recordPath(lost.Key)), os.Remove(kept), os.Symlink(launchFile, kept)); err != nil {
				t.Fatal(err)
			}
			if _, err := e.load(lost.Key); !errors.Is(err, errRecordRefused) {
				t.Fatalf("the record of %s reads %v, want it refused", lost.Key, err)
			}

			next := sessionSpec(teamB + "-run-b")
			_, err := e.create(t.Context(), next.CreationKey, next, options{Kind: vmkind.Session})
			if c.declined {
				if err == nil {
					t.Fatalf("team B's VM was given network %d beside team A's VM on network %d, whose record is refused and whose last launch names no network", mustLoad(t, e, next.CreationKey).Net, lost.Net)
				}
				if !strings.Contains(err.Error(), lost.Key) {
					t.Fatalf("a create beside a refused record = %v, want it to name %s", err, lost.Key)
				}
				return
			}
			if err != nil {
				t.Fatalf("a create beside a refused record whose network is known = %v", err)
			}
			if got := mustLoad(t, e, next.CreationKey).Net; got == lost.Net {
				t.Fatalf("team B's VM took network %d, which team A's VM holds", got)
			}
		})
	}
}
