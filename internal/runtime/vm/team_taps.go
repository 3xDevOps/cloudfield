package vm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

const (
	teamTable = "cloudfield_vm_team"
	teamFile  = "team.nft"
	// teamTapsTimeout bounds one change of a team's hold, whose caller
	// gives no context.
	teamTapsTimeout = 10 * time.Second
)

type tapHold int

const (
	tapsOpen tapHold = iota
	tapsBlocked
	tapsCut
)

// TeamTaps holds the network taps of one team's VMs and no other's, on a
// machine that keeps teams apart. A hold is a table of its own beside the
// VM firewall and the host's block of new connections, neither of which it
// changes. The table is written whole from the VM records at every change
// of a hold and before every VM boot or restore, so a network a VM gave
// up is held for its last team no longer than until another VM takes it.
// A network held for a VM whose record stopped reading is no other VM's
// until that VM reads again or is gone. Nothing is kept across a restart of
// this process: the rules a last one loaded stay until the first change
// here.
type TeamTaps struct {
	e *engine
	// holds and the fields below are under e.netMu.
	holds map[teamkey.Key]tapHold
	// nets is the network of each VM whose tap the rules loaded last name.
	nets map[string]int
	// addrs is what SetAddresses protected last, with what a failed call
	// could not yet give up.
	addrs []netip.Addr
}

// TeamTaps returns the machine's one holder of its teams' taps. A machine
// with no team layout has none.
func (h *Host) TeamTaps() (*TeamTaps, error) {
	e := h.e
	if e.cfg.Teams == nil {
		return nil, errors.New("vm runtime: only a machine that keeps teams apart holds a team's taps")
	}
	e.netMu.Lock()
	defer e.netMu.Unlock()
	if e.teamTaps == nil {
		e.teamTaps = &TeamTaps{e: e, holds: map[teamkey.Key]tapHold{}}
	}
	return e.teamTaps, nil
}

// BlockNew rejects every new connection from the taps of team's VMs, to the
// machine's own services too; open ones go on. An error leaves the team's
// hold as it was, and a team whose VMs cannot all be read is not blocked.
func (t *TeamTaps) BlockNew(team teamkey.Key) error { return t.set(team, tapsBlocked) }

// Cut drops everything to and from the taps of team's VMs. The cut is owed
// from the call on, whatever it returns: after an error every later change
// and every VM boot applies it again, until Restore.
func (t *TeamTaps) Cut(team teamkey.Key) error { return t.set(team, tapsCut) }

// Restore lifts what BlockNew and Cut did to team's taps, and nothing
// else. An error leaves the hold as it was.
func (t *TeamTaps) Restore(team teamkey.Key) error { return t.set(team, tapsOpen) }

func (t *TeamTaps) set(team teamkey.Key, want tapHold) error {
	if !team.Valid() {
		return fmt.Errorf("vm runtime: hold the taps of team %q: not a team key", team)
	}
	ctx, cancel := context.WithTimeout(context.Background(), teamTapsTimeout)
	defer cancel()
	t.e.netMu.Lock()
	defer t.e.netMu.Unlock()
	was := t.holds[team]
	if want == tapsBlocked && was == tapsCut {
		want = tapsCut
	}
	t.hold(team, want)
	inv, err := t.inventory()
	if err == nil {
		// Only a cut is loaded for the taps that read when some do not.
		if err = inv.unread[team]; err == nil || want == tapsCut {
			err = errors.Join(t.load(ctx, inv), err)
		}
	}
	if err != nil && want != tapsCut {
		t.hold(team, was)
	}
	if err != nil {
		return fmt.Errorf("vm runtime: hold the taps of team %s: %w", team, err)
	}
	return nil
}

func (t *TeamTaps) hold(team teamkey.Key, hold tapHold) {
	if hold == tapsOpen {
		delete(t.holds, team)
		return
	}
	t.holds[team] = hold
}

// tapInventory is the taps the rules name, and what could not be read.
type tapInventory struct {
	blocked, cut []string
	nets         map[string]int
	// unread is why a held team's taps may not all be named.
	unread map[teamkey.Key]error
	// contested is the records that name a network the rules hold for a VM
	// whose record cannot be read.
	contested error
}

// inventory reads each held team's taps from the VM records, for a caller
// holding netMu: a VM is its team's by the place of its key, and its tap
// is the one its record's network names; records of one team that name one
// network hold each tap they name. A VM whose record cannot be read
// keeps the tap the last rules held for it until it reads again or its
// folder is gone: its unit may still run. A record that reads and names
// that network takes nothing from the hold, which then is the stricter of
// the two teams', and is in contested. A network recorded for VMs of two
// teams that read is held for neither.
func (t *TeamTaps) inventory() (tapInventory, error) {
	e := t.e
	inv := tapInventory{nets: map[string]int{}, unread: map[teamkey.Key]error{}}
	keys, err := e.folders()
	if err != nil {
		return inv, err
	}
	type claim struct {
		keys  []string
		teams []teamkey.Key
		taps  []string
	}
	claims := map[int]*claim{}
	var kept []string
	for _, key := range keys {
		team := e.place(key).team
		rec, loadErr := e.load(key)
		if errors.Is(loadErr, runtime.ErrNotFound) {
			// A folder with no record never launched, or is being removed.
			continue
		}
		if loadErr != nil {
			if t.holds[team] != tapsOpen {
				inv.unread[team] = errors.Join(inv.unread[team], loadErr)
				kept = append(kept, key)
			}
			continue
		}
		if rec.Net == offline {
			continue
		}
		c := claims[rec.Net]
		if c == nil {
			c = &claim{}
			claims[rec.Net] = c
		}
		c.keys = append(c.keys, key)
		if tap := tapName(rec.Net, rec.Egress); !slices.Contains(c.taps, tap) {
			c.taps = append(c.taps, tap)
		}
		if !slices.Contains(c.teams, team) {
			c.teams = append(c.teams, team)
		}
	}
	add := func(hold tapHold, tap string) {
		if hold == tapsCut {
			inv.cut = append(inv.cut, tap)
		} else {
			inv.blocked = append(inv.blocked, tap)
		}
	}
	retained := map[int]tapHold{}
	for _, key := range kept {
		index, held := t.nets[key]
		if !held {
			continue
		}
		team := e.place(key).team
		retained[index] = max(retained[index], t.holds[team])
		inv.nets[key] = index
		c := claims[index]
		if c == nil {
			continue
		}
		claimed := fmt.Errorf("network %d is held for %s, whose record cannot be read, and recorded for %s", index, key, strings.Join(c.keys, ", "))
		inv.contested = errors.Join(inv.contested, claimed)
		inv.unread[team] = errors.Join(inv.unread[team], claimed)
		for _, other := range c.teams {
			retained[index] = max(retained[index], t.holds[other])
			if other != team && t.holds[other] != tapsOpen {
				inv.unread[other] = errors.Join(inv.unread[other], claimed)
			}
		}
	}
	for _, index := range slices.Sorted(maps.Keys(retained)) {
		// The record's own tap is not known: both names of the network go in.
		add(retained[index], tapName(index, false))
		add(retained[index], tapName(index, true))
	}
	for _, index := range slices.Sorted(maps.Keys(claims)) {
		c := claims[index]
		if _, held := retained[index]; held {
			continue
		}
		if len(c.teams) > 1 {
			for _, team := range c.teams {
				if t.holds[team] != tapsOpen {
					inv.unread[team] = errors.Join(inv.unread[team], fmt.Errorf("network %d is recorded for VMs of more than one team: %s", index, strings.Join(c.keys, ", ")))
				}
			}
			continue
		}
		if t.holds[c.teams[0]] == tapsOpen {
			continue
		}
		for _, tap := range c.taps {
			add(t.holds[c.teams[0]], tap)
		}
		for _, key := range c.keys {
			inv.nets[key] = index
		}
	}
	slices.Sort(inv.blocked)
	slices.Sort(inv.cut)
	return inv, nil
}

// teamRules is one nft transaction that replaces the table whole, as the
// VM firewall's is. The taps are named one by one: a rule holds a tap by
// the name the guest cannot change. A cut drops what a tap sends before
// any other table reads it, and what would leave by it last.
var teamRules = template.Must(template.New("team").Parse(`table inet {{.Table}}
delete table inet {{.Table}}
{{- if or .Blocked .Cut}}
table inet {{.Table}} {
{{- if .Cut}}
	chain prerouting {
		type filter hook prerouting priority raw; policy accept;
		iifname { {{.Cut}} } drop
	}
	chain postrouting {
		type filter hook postrouting priority filter; policy accept;
		oifname { {{.Cut}} } drop
	}
{{- end}}
{{- if .Blocked}}
	chain input {
		type filter hook input priority filter - 2; policy accept;
		iifname { {{.Blocked}} } ct state new reject with icmpx admin-prohibited
	}
	chain forward {
		type filter hook forward priority filter - 2; policy accept;
		iifname { {{.Blocked}} } ct state new reject with icmpx admin-prohibited
	}
{{- end}}
}
{{- end}}
`))

// load replaces the table with inv's taps, for a caller holding netMu.
func (t *TeamTaps) load(ctx context.Context, inv tapInventory) error {
	e := t.e
	quoted := func(taps []string) string {
		if len(taps) == 0 {
			return ""
		}
		return `"` + strings.Join(taps, `", "`) + `"`
	}
	var rules strings.Builder
	if err := teamRules.Execute(&rules, map[string]string{"Table": teamTable, "Blocked": quoted(inv.blocked), "Cut": quoted(inv.cut)}); err != nil {
		return fmt.Errorf("vm runtime: write the teams' tap rules: %w", err)
	}
	if err := os.MkdirAll(e.root, 0o700); err != nil {
		return fmt.Errorf("vm runtime: %w", err)
	}
	path := filepath.Join(e.root, teamFile)
	if err := writeFileAtomic(e.root, path, []byte(rules.String())); err != nil {
		return err
	}
	if err := e.run(ctx, "nft", "-f", path); err != nil {
		return err
	}
	t.nets = inv.nets
	return nil
}

// reload loads the holds again as they stand, for ensureNetwork: the tap a
// boot or a restore is about to make is its VM's team's before it exists,
// and no longer the team's that last had its network. With a contested
// network the holds are loaded and the caller starts no VM.
func (t *TeamTaps) reload(ctx context.Context) error {
	inv, err := t.inventory()
	if err != nil {
		return fmt.Errorf("vm runtime: read the held teams' taps: %w", err)
	}
	for team, unread := range inv.unread {
		slog.Warn("vm runtime: a held team's taps could not all be read", "team", team, "error", unread)
	}
	if err = t.load(ctx, inv); err != nil {
		return err
	}
	if inv.contested != nil {
		return fmt.Errorf("vm runtime: no VM starts while a held network is recorded for another VM; destroy one of the two: %w", inv.contested)
	}
	return nil
}

// SetAddresses makes addrs, every controller and service address of every
// team, the current ones and those still being retired, what no VM of the
// machine reaches: the VM firewall rejects them from every tap and proxy
// refuses them, closing the connections it holds to them. The caller gives
// the whole set before the first link opens and at every change, one call
// at a time.
//
// Proxy refuses the last set and addrs from the call on, and addrs alone
// once the call succeeds. The firewall is loaded with both sets first and
// with addrs alone last, after everything else a boot sets up: no step
// that can fail follows the load that gives an address up. An error is then
// one of two. If the firewall did not take both sets, it keeps the table it
// loaded last, which need not reject addrs, and in a process that loaded
// none may not be there: the caller opens no link until a call succeeds.
// If a later step failed, the firewall rejects both sets. After either,
// proxy keeps both sets and every boot loads both before its VM starts, or
// starts none, until a call succeeds.
func (t *TeamTaps) SetAddresses(ctx context.Context, proxy *egress.Proxy, addrs []netip.Addr) error {
	if proxy == nil {
		return errors.New("vm runtime: set the controllers' addresses: no egress proxy to refuse them")
	}
	return t.setAddresses(ctx, proxy.Block, addrs)
}

func (t *TeamTaps) setAddresses(ctx context.Context, block func([]netip.Addr), addrs []netip.Addr) error {
	if len(addrs) == 0 {
		return errors.New("vm runtime: set the controllers' addresses: none given")
	}
	next := make([]netip.Addr, len(addrs))
	for i, a := range addrs {
		if !a.IsValid() {
			return fmt.Errorf("vm runtime: set the controllers' addresses: address %d of %d is not one", i+1, len(addrs))
		}
		next[i] = a.Unmap()
	}
	slices.SortFunc(next, netip.Addr.Compare)
	next = slices.Compact(next)
	// VMs have no IPv6, so the firewall takes only IPv4 addresses.
	ipv4 := func(all []netip.Addr) []netip.Addr {
		return slices.DeleteFunc(slices.Clone(all), func(a netip.Addr) bool { return !a.Is4() })
	}
	e := t.e
	e.netMu.Lock()
	defer e.netMu.Unlock()
	both := slices.Concat(t.addrs, e.primary, next)
	slices.SortFunc(both, netip.Addr.Compare)
	both = slices.Compact(both)
	block(both)
	t.addrs = both
	e.primary = ipv4(both)
	if err := e.loadFirewallLocked(ctx); err != nil {
		return fmt.Errorf("vm runtime: set the controllers' addresses: the VM firewall keeps the set it loaded last: %w", err)
	}
	if err := e.finishNetworkLocked(ctx); err != nil {
		return fmt.Errorf("vm runtime: set the controllers' addresses: the VM firewall rejects the last set too: %w", err)
	}
	if only := ipv4(next); !slices.Equal(only, e.primary) {
		e.primary = only
		if err := e.loadFirewallLocked(ctx); err != nil {
			e.primary = ipv4(both)
			return fmt.Errorf("vm runtime: set the controllers' addresses: the VM firewall rejects the last set too: %w", err)
		}
	}
	block(next)
	t.addrs = next
	return nil
}
