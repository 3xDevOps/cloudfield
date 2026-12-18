package twoteam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/sharedhost"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

const (
	teamA teamkey.Key = "taaaaaaaaaaaa"
	teamB teamkey.Key = "tbbbbbbbbbbbb"
)

var g7 = []ruleCase{
	{name: "staged-content-is-per-team", run: func(t *testing.T) {
		stage := map[teamkey.Key]string{}
		for _, key := range []teamkey.Key{teamA, teamB} {
			dir, err := sharedhost.StageDir("/data", key)
			own, ownErr := teamslice.Dir("/data", key)
			if err != nil || ownErr != nil || !strings.HasPrefix(dir, own+"/") {
				t.Fatalf("control: %s stages in %q (%v), its folder is %q (%v)", key, dir, err, own, ownErr)
			}
			stage[key] = dir
		}
		if rel, err := filepath.Rel(stage[teamA], stage[teamB]); err != nil || !strings.HasPrefix(rel, "..") {
			t.Errorf("team B stages at %q inside team A's %q", stage[teamB], stage[teamA])
		}
		for _, key := range []teamkey.Key{"", "../" + teamB, teamB + "/../" + teamA, "TAAAAAAAAAAAA"} {
			if dir, err := sharedhost.StageDir("/data", key); err == nil {
				t.Errorf("the key %q stages in %q", key, dir)
			}
		}
	}},
	{name: "create-names-bytes-by-digest", run: func(t *testing.T) {
		digest := "sha256:" + strings.Repeat("0a", 32)
		if err := sharedhost.ByDigest(digest, []string{digest}); err != nil {
			t.Fatalf("control: an image and a pack by digest: %v", err)
		}
		theirs, _ := sharedhost.StageDir("/data", teamB)
		for _, name := range []string{"", "base:latest", theirs + "/pack", "../" + teamB.String() + "/stage/pack", strings.Repeat("0a", 32)} {
			if err := sharedhost.ByDigest(name, nil); err == nil {
				t.Errorf("an image named %q was taken", name)
			}
			if err := sharedhost.ByDigest(digest, []string{digest, name}); err == nil {
				t.Errorf("a pack named %q was taken", name)
			}
		}
	}},
	{name: "other-teams-staged-content-on-a-worker", pending: needsWorker},
}

var g9 = []ruleCase{
	{name: "planted-secret-is-found-outside-disks", run: func(t *testing.T) {
		root := t.TempDir()
		secret := "planted-value-0123456789"
		dirA, _ := teamslice.Dir(root, teamA)
		dirB, _ := teamslice.Dir(root, teamB)
		write(t, filepath.Join(dirA, "vms", "s1", "disks", "data.raw"), "x"+secret)
		write(t, filepath.Join(dirB, "vms", "s1", "record.json"), `{"env":[]}`)
		disks := func(rel string) bool { return filepath.Base(rel) == "disks" }
		found, err := sharedhost.FindSecret(root, [][]byte{[]byte(secret)}, disks)
		if err != nil || len(found) != 0 {
			t.Fatalf("a secret only in its session's disk: found %q, %v", found, err)
		}
		write(t, filepath.Join(dirA, "vms", "s1", "record.json"), `{"env":["TOKEN=`+secret+`"]}`)
		write(t, filepath.Join(dirB, "stage", "pack"), strings.Repeat("y", 1<<20+3)+secret)
		found, err = sharedhost.FindSecret(root, [][]byte{[]byte(secret)}, disks)
		relA, _ := filepath.Rel(root, filepath.Join(dirA, "vms", "s1", "record.json"))
		relB, _ := filepath.Rel(root, filepath.Join(dirB, "stage", "pack"))
		if err != nil || !slices.Equal(found, []string{relA, relB}) {
			t.Errorf("found %q, %v; want %q and %q", found, err, relA, relB)
		}
	}},
	{name: "search-of-a-worker-after-a-session", pending: needsWorker},
}

func passingHost() []sharedhost.HostCheck {
	var host []sharedhost.HostCheck
	for _, name := range hostChecks {
		host = append(host, sharedhost.HostCheck{Name: name, OK: true})
	}
	return host
}

// hostChecks is the rule's own list.
var hostChecks = []string{
	sharedhost.CheckHyperthreading, sharedhost.CheckNestedVirt, sharedhost.CheckPageMerging, sharedhost.CheckSwap,
	sharedhost.CheckMitigations, sharedhost.CheckMicrocode, sharedhost.CheckDiskEncryption,
}

func launchOf(root string, key teamkey.Key) sharedhost.Launch {
	dir, _ := teamslice.Dir(root, key)
	vm := filepath.Join(dir, "vms", "s1")
	return sharedhost.Launch{
		Devices: []string{sharedhost.DeviceDisk, sharedhost.DeviceNet, sharedhost.DeviceShare, sharedhost.DeviceBalloon, sharedhost.DeviceVsock, sharedhost.DeviceSerial},
		Disks: []vmimage.Disk{
			{Path: filepath.Join(vm, "root.qcow2"), Format: vmimage.FormatQcow2, Backing: filepath.Join(root, "images", "base", "abc.raw")},
			{Path: filepath.Join(vm, "data.raw"), Format: vmimage.FormatRaw},
		},
		Dir:      vm,
		BaseDirs: []string{filepath.Join(root, "images", "base")},
	}
}

var g19 = []ruleCase{
	{name: "each-host-check-flipped", run: func(t *testing.T) {
		launch := launchOf("/data", teamA)
		for _, profile := range []sharedhost.Profile{sharedhost.Shared, sharedhost.Control} {
			if warnings, err := sharedhost.StartVM(profile, passingHost(), launch); err != nil || len(warnings) != 0 {
				t.Fatalf("control: %s with every check passing: %q, %v", profile, warnings, err)
			}
		}
		for i, name := range hostChecks {
			failed := passingHost()
			failed[i].OK = false
			unmade := slices.Delete(passingHost(), i, i+1)
			for what, host := range map[string][]sharedhost.HostCheck{"failed": failed, "not made": unmade} {
				for _, profile := range []sharedhost.Profile{sharedhost.Shared, sharedhost.Control} {
					_, err := sharedhost.StartVM(profile, host, launch)
					if err == nil || !strings.Contains(err.Error(), name+": ") {
						t.Errorf("%s with %s %s: %v; want a refusal that names it", profile, name, what, err)
						continue
					}
					for _, other := range hostChecks {
						if other != name && strings.Contains(err.Error(), other+": ") {
							t.Errorf("%s with %s %s also names %s: %v", profile, name, what, other, err)
						}
					}
				}
				if warnings, err := sharedhost.StartVM(sharedhost.Own, host, launch); err != nil || len(warnings) != 1 {
					t.Errorf("a self-hosted machine with %s %s: %q, %v; want one warning", name, what, warnings, err)
				}
			}
		}
	}},
	{name: "devices-and-disks", run: func(t *testing.T) {
		theirs := launchOf("/data", teamB)
		for what, change := range map[string]func(*sharedhost.Launch){
			"a device outside the list":       func(l *sharedhost.Launch) { l.Devices = append(l.Devices, "pmem") },
			"a disk with no stated format":    func(l *sharedhost.Launch) { l.Disks[1].Format = "" },
			"a raw disk with a backing file":  func(l *sharedhost.Launch) { l.Disks[1].Backing = l.Disks[0].Backing },
			"team B's disk as a backing file": func(l *sharedhost.Launch) { l.Disks[0].Backing = theirs.Disks[1].Path },
			"team B's disk as its own":        func(l *sharedhost.Launch) { l.Disks[1].Path = theirs.Disks[1].Path },
			"team B's disk reached by ..": func(l *sharedhost.Launch) {
				l.Disks[1].Path = l.Dir + "/../../../" + teamB.String() + "/vms/s1/data.raw"
			},
		} {
			l := launchOf("/data", teamA)
			change(&l)
			if _, err := sharedhost.StartVM(sharedhost.Shared, passingHost(), l); err == nil {
				t.Errorf("a VM started with %s", what)
			}
		}
		if _, err := sharedhost.StartVM(sharedhost.Shared, passingHost(), theirs); err != nil {
			t.Errorf("control: team B's own launch: %v", err)
		}
	}},
	{name: "probes-on-a-worker", pending: "the machine's own probes are not on this branch; flipping each needs a real worker"},
}

func network() sharedhost.Network {
	return sharedhost.Network{
		Taps: "aethervm", Subnet: netip.MustParsePrefix("10.200.0.0/16"),
		Proxy: netip.MustParseAddr("10.200.0.1"), DNSUDP: 5353, DNSTCP: 5354, ProxyPort: 3128,
		Own:    []netip.Addr{netip.MustParseAddr("203.0.113.7")},
		Fleet:  []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")},
		Limits: sharedhost.Limits{NewConnPerSecond: 50, Connections: 4096, BytesPerSecond: 12500000, SMTPPerMinute: 6},
	}
}

var g20 = []ruleCase{
	{name: "firewall-text", run: func(t *testing.T) {
		rules, err := sharedhost.Firewall(network())
		if err != nil {
			t.Fatalf("control: a network with every value set: %v", err)
		}
		// Another VM's address, the machine's own and the operator's
		// machines are all in the set a VM's packets are dropped to.
		blocked := rules[strings.Index(rules, "elements = {"):]
		blocked = blocked[:strings.Index(blocked, "}")]
		for _, want := range []string{"10.200.0.0/16", "203.0.113.7", "198.51.100.0/24", "169.254.0.0/16"} {
			if !strings.Contains(blocked, want) {
				t.Errorf("the blocked set lacks %s: %s", want, blocked)
			}
		}
		for _, want := range []string{
			`iifname "aethervm*" ip daddr @blocked drop`,
			`iifname "aethervm*" meta nfproto ipv6 drop`,
			`iifname "aethervm*" tcp dport { 25, 465 } drop`,
		} {
			if !strings.Contains(rules, want) {
				t.Errorf("the rules lack %q", want)
			}
		}
		input := rules[strings.Index(rules, "chain input"):strings.Index(rules, "chain forward")]
		if !strings.Contains(input, `iifname "aethervm*" drop`) || strings.Count(input, "dport") != 2 {
			t.Errorf("the machine answers a VM on more than its relay and its proxy:\n%s", input)
		}
		for what, change := range map[string]func(*sharedhost.Network){
			"no address of its own": func(n *sharedhost.Network) { n.Own = nil },
			"no subnet":             func(n *sharedhost.Network) { n.Subnet = netip.Prefix{} },
			"a quote in the taps":   func(n *sharedhost.Network) { n.Taps = `x" accept; iifname "` },
		} {
			n := network()
			change(&n)
			if _, err := sharedhost.Firewall(n); err == nil {
				t.Errorf("a firewall was drawn for a machine with %s", what)
			}
		}
	}},
	{name: "canary-vm-on-a-worker", pending: needsWorker},
}

// sink is where a machine's records and events go. While down it takes
// nothing, and remembers the batches it was offered.
type sink struct {
	mu      sync.Mutex
	down    bool
	refused []string
	taken   []string
	flows   []sharedhost.FlowRecord
	events  []sharedhost.Event
}

func take[T any](s *sink, b sharedhost.Batch, into *[]T) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		s.refused = append(s.refused, b.ID)
		return errors.New("the link is down")
	}
	var got []T
	if err := json.Unmarshal(b.Body, &got); err != nil || len(got) != b.Count {
		return fmt.Errorf("batch %s: %d of %d read: %w", b.ID, len(got), b.Count, err)
	}
	s.taken = append(s.taken, b.ID)
	*into = append(*into, got...)
	return nil
}

func (s *sink) Flows(_ context.Context, b sharedhost.Batch) error  { return take(s, b, &s.flows) }
func (s *sink) Events(_ context.Context, b sharedhost.Batch) error { return take(s, b, &s.events) }

// outbox is a machine with team A's session s1 on tap aethervm1 and team
// B's session s1 on aethervm2.
func outbox(t *testing.T) (*sharedhost.Outbox, *sink) {
	t.Helper()
	s := &sink{}
	o, err := sharedhost.NewOutbox(sharedhost.OutboxConfig{
		Sink: s,
		Owner: func(tap string) (teamkey.Key, string, bool) {
			switch tap {
			case "aethervm1":
				return teamA, "s1", true
			case "aethervm2":
				return teamB, "s1", true
			}
			return "", "", false
		},
		MaxRecords: 64, MaxEvents: 16, SendTimeout: time.Second, EventGap: time.Minute, Window: time.Minute, DistinctDst: 100, DistinctPorts: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	return o, s
}

func flow(team teamkey.Key, dst string, port uint16) sharedhost.FlowRecord {
	return sharedhost.FlowRecord{Team: team, Session: "s1", Protocol: "tcp", Dst: netip.MustParseAddr(dst), DstPort: port}
}

func named(events []sharedhost.Event) []string {
	var out []string
	for _, e := range events {
		out = append(out, e.Kind+" "+e.Team.String()+" "+e.Session)
	}
	return out
}

var g21 = []ruleCase{
	{name: "limits-are-per-vm", run: func(t *testing.T) {
		rules, err := sharedhost.Firewall(network())
		if err != nil {
			t.Fatal(err)
		}
		// Each limit is metered by the tap a packet came in on, so one VM's
		// use is never counted against another's.
		for _, want := range []string{
			"{ iifname limit rate over 50/second }",
			"{ iifname ct count over 4096 }",
			"{ iifname limit rate over 12500000 bytes/second }",
			"{ iifname limit rate over 6/minute }",
		} {
			if !strings.Contains(rules, want) {
				t.Errorf("the rules lack the per-VM limit %q", want)
			}
		}
		for what, change := range map[string]func(*sharedhost.Limits){
			"connection rate": func(l *sharedhost.Limits) { l.NewConnPerSecond = 0 },
			"connection cap":  func(l *sharedhost.Limits) { l.Connections = 0 },
			"byte rate":       func(l *sharedhost.Limits) { l.BytesPerSecond = 0 },
			"mail rate":       func(l *sharedhost.Limits) { l.SMTPPerMinute = 0 },
		} {
			n := network()
			change(&n.Limits)
			if _, err := sharedhost.Firewall(n); err == nil {
				t.Errorf("a firewall was drawn with no %s", what)
			}
		}
	}},
	{name: "scan-raises-an-event-for-its-vm-only", run: func(t *testing.T) {
		o, s := outbox(t)
		// Team B's VM tries five ports of one address; team A's makes one
		// connection.
		o.Record(flow(teamA, "203.0.113.9", 443))
		for port := uint16(1); port <= 5; port++ {
			o.Record(flow(teamB, "203.0.113.9", port))
		}
		o.Dropped("aether-vm net.flood ", "aethervm2")
		o.Dropped("aether-vm net.flood ", "aethervm9")
		o.Dropped("not a limit's prefix", "aethervm1")
		if err := o.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
		want := []string{sharedhost.EventScan + " " + teamB.String() + " s1", sharedhost.EventFlood + " " + teamB.String() + " s1"}
		if got := named(s.events); !slices.Equal(got, want) {
			t.Errorf("events %q, want %q", got, want)
		}
		o.Dropped("aether-vm net.rate ", "aethervm1")
		if err := o.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := named(s.events[len(want):]); !slices.Equal(got, []string{sharedhost.EventRate + " " + teamA.String() + " s1"}) {
			t.Errorf("control: team A's own drop raised %q", got)
		}
	}},
	{name: "clamped-scan-on-a-worker", pending: needsWorker},
}

var g22 = []ruleCase{
	{name: "records-wait-for-the-sink", run: func(t *testing.T) {
		o, s := outbox(t)
		sent := []sharedhost.FlowRecord{flow(teamA, "203.0.113.9", 443), flow(teamB, "203.0.113.10", 443), flow(teamA, "203.0.113.11", 22)}
		s.down = true
		o.Record(sent[0])
		o.Record(sent[1])
		if err := o.Flush(context.Background()); err == nil {
			t.Fatal("control: a flush to a sink that is down reported no error")
		}
		o.Record(sent[2])
		s.mu.Lock()
		s.down = false
		s.mu.Unlock()
		if err := o.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(s.flows, sent) {
			t.Errorf("the sink holds %+v, want every record in order: %+v", s.flows, sent)
		}
		// The batch that was refused is the batch that came again: whoever
		// gets it twice can tell.
		if len(s.refused) != 1 || len(s.taken) != 2 || s.taken[0] != s.refused[0] || s.taken[1] == s.taken[0] {
			t.Errorf("refused batches %v, taken %v; want the refused one first, then a new one", s.refused, s.taken)
		}
		if records, events := o.Lost(); records != 0 || events != 0 {
			t.Errorf("lost %d records and %d events", records, events)
		}
		if err := o.Flush(context.Background()); err != nil || len(s.flows) != len(sent) {
			t.Errorf("a second flush sent records again: %d, %v", len(s.flows), err)
		}
	}},
	{name: "power-cut-on-a-worker", pending: needsWorker},
}

func confined() []string {
	return []string{
		"NoNewPrivileges=yes", "DevicePolicy=closed", "DeviceAllow=/dev/kvm rw",
		"SystemCallFilter=~ptrace bpf", "TemporaryFileSystem=/data:ro",
		"CapabilityBoundingSet=CAP_SETUID CAP_SETGID",
	}
}

var g23 = []ruleCase{
	{name: "unit-confinement", run: func(t *testing.T) {
		const userA, userB = 70001, 70002
		if err := sharedhost.CheckUnit(confined(), "/data", userA, []uint32{userB}); err != nil {
			t.Fatalf("control: a confined unit: %v", err)
		}
		without := func(prefix string, add ...string) []string {
			kept := slices.DeleteFunc(confined(), func(p string) bool { return strings.HasPrefix(p, prefix) })
			return append(kept, add...)
		}
		for what, c := range map[string]struct {
			properties []string
			uid        uint32
		}{
			"the user of team B's VM":    {confined(), userB},
			"root":                       {confined(), 0},
			"the data directory in view": {without("TemporaryFileSystem=/data"), userA},
			"no system call filter":      {without("SystemCallFilter"), userA},
			"devices open":               {without("DevicePolicy"), userA},
			"privilege gained by exec":   {without("NoNewPrivileges", "NoNewPrivileges=no"), userA},
			"the network-admin right":    {without("\x00", "CapabilityBoundingSet=CAP_NET_ADMIN"), userA},
			"a file capability":          {without("\x00", "CapabilityBoundingSet=CAP_DAC_OVERRIDE"), userA},
			"no bounding set":            {without("CapabilityBoundingSet"), userA},
		} {
			if err := sharedhost.CheckUnit(c.properties, "/data", c.uid, []uint32{userB}); err == nil {
				t.Errorf("a unit with %s was taken", what)
			}
		}
	}},
	{name: "escape-attempts-on-a-worker", pending: needsWorker},
}

var g31 = []ruleCase{
	{name: "no-key-at-rest", run: func(t *testing.T) {
		if err := sharedhost.KeyAtRest("# <name> <device> <key> <options>\narray UUID=0000 none luks,noauto\n"); err != nil {
			t.Fatalf("control: a key served to the running machine: %v", err)
		}
		for _, crypttab := range []string{
			"array UUID=0000 /etc/keys/array.key luks\n",
			"array UUID=0000 none luks,noauto\nsecond /dev/sdd /root/key\n",
		} {
			if err := sharedhost.KeyAtRest(crypttab); err == nil {
				t.Errorf("a key kept on the machine was taken:\n%s", crypttab)
			}
		}
	}},
	{name: "rescue-boot-and-denied-reboot-on-a-worker", pending: needsWorker},
}
