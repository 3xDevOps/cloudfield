package sharedhost

import (
	"bytes"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

const (
	teamA teamkey.Key = "taaaaaaaaaaaa"
	teamB teamkey.Key = "tbbbbbbbbbbbb"
)

func passingHost() []HostCheck {
	var host []HostCheck
	for _, name := range hostChecks {
		host = append(host, HostCheck{Name: name, OK: true})
	}
	return host
}

func goodLaunch() Launch {
	return Launch{
		Devices: []string{DeviceDisk, DeviceNet, DeviceShare, DeviceBalloon, DeviceVsock, DeviceSerial},
		Disks: []vmimage.Disk{
			{Path: "/data/teams/taaaaaaaaaaaa/vms/s1/root.qcow2", Format: vmimage.FormatQcow2, Backing: "/data/images/base/abc.raw"},
			{Path: "/data/teams/taaaaaaaaaaaa/vms/s1/data.raw", Format: vmimage.FormatRaw},
		},
		Dir:      "/data/teams/taaaaaaaaaaaa/vms/s1",
		BaseDirs: []string{"/data/images/base"},
	}
}

func TestStartVMPasses(t *testing.T) {
	for _, profile := range []Profile{Own, Shared, Control} {
		warnings, err := StartVM(profile, passingHost(), goodLaunch())
		if err != nil || len(warnings) != 0 {
			t.Errorf("%s: %q, %v", profile, warnings, err)
		}
	}
}

// Flip each host check in turn: a strict profile refuses and names it, a
// self-hosted machine warns and starts.
func TestStartVMNamesEachFailedHostCheck(t *testing.T) {
	for i, name := range hostChecks {
		failed := passingHost()
		failed[i] = HostCheck{Name: name, Detail: "found on"}
		missing := slices.Delete(passingHost(), i, i+1)
		for _, host := range [][]HostCheck{failed, missing} {
			for _, profile := range []Profile{Shared, Control} {
				_, err := StartVM(profile, host, goodLaunch())
				if err == nil || !strings.Contains(err.Error(), name+": ") {
					t.Errorf("%s with %s failed: %v", profile, name, err)
				}
			}
			warnings, err := StartVM(Own, host, goodLaunch())
			if err != nil || len(warnings) != 1 || !strings.HasPrefix(warnings[0], name+": ") {
				t.Errorf("own with %s failed: %q, %v", name, warnings, err)
			}
		}
	}
	_, err := StartVM(Shared, nil, goodLaunch())
	for _, name := range hostChecks {
		if err == nil || !strings.Contains(err.Error(), name+": not checked") {
			t.Fatalf("no host checks at all: %v", err)
		}
	}
}

func TestStartVMRefusesAnUnknownProfile(t *testing.T) {
	for _, profile := range []Profile{"", "cell", "SHARED"} {
		if _, err := StartVM(profile, nil, Launch{}); err == nil {
			t.Errorf("profile %q: no error", profile)
		}
	}
}

func TestStartVMChecksTheLaunch(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*Launch)
		want   string
	}{
		"an extra device":           {func(l *Launch) { l.Devices = append(l.Devices, "pmem") }, `device "pmem"`},
		"no stated format":          {func(l *Launch) { l.Disks[1].Format = "" }, "no stated format"},
		"an unknown format":         {func(l *Launch) { l.Disks[1].Format = "vhdx" }, "no stated format"},
		"a raw disk with a backing": {func(l *Launch) { l.Disks[1].Backing = "/data/images/base/abc.raw" }, "names a backing file"},
		"another VM's disk as base": {func(l *Launch) { l.Disks[0].Backing = "/data/teams/tbbbbbbbbbbbb/vms/s1/data.raw" }, "not a base disk"},
		"a base reached by ..":      {func(l *Launch) { l.Disks[0].Backing = "/data/images/base/../../teams/tbbbbbbbbbbbb/x" }, "not a base disk"},
		"the base directory itself": {func(l *Launch) { l.Disks[0].Backing = "/data/images/base" }, "not a base disk"},
		"a relative backing":        {func(l *Launch) { l.Disks[0].Backing = "abc.raw" }, "not a base disk"},
		"a disk outside its VM":     {func(l *Launch) { l.Disks[1].Path = "/data/teams/tbbbbbbbbbbbb/vms/s1/data.raw" }, "outside the VM's directory"},
		"a disk reached by ..":      {func(l *Launch) { l.Disks[1].Path = l.Dir + "/../s2/data.raw" }, "outside the VM's directory"},
		"no VM directory":           {func(l *Launch) { l.Dir = "" }, "outside the VM's directory"},
	} {
		l := goodLaunch()
		c.change(&l)
		if _, err := StartVM(Shared, passingHost(), l); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		if warnings, err := StartVM(Own, passingHost(), l); err != nil || len(warnings) == 0 {
			t.Errorf("%s on own: %q, %v", name, warnings, err)
		}
	}
}

func confined() []string {
	return []string{
		"NoNewPrivileges=yes", "DevicePolicy=closed", "DeviceAllow=/dev/kvm rw",
		"SystemCallFilter=~ptrace bpf", "TemporaryFileSystem=/data:ro", "TemporaryFileSystem=/tmp:ro",
		"CapabilityBoundingSet=CAP_SETUID CAP_SETGID",
	}
}

func TestCheckUnit(t *testing.T) {
	if err := CheckUnit(confined(), "/data", 70001, []uint32{70002}); err != nil {
		t.Fatal(err)
	}
	replace := func(prefix, with string) []string {
		var out []string
		for _, p := range confined() {
			if !strings.HasPrefix(p, prefix) {
				out = append(out, p)
			}
		}
		if with != "" {
			out = append(out, with)
		}
		return out
	}
	for name, c := range map[string]struct {
		properties []string
		uid        uint32
		want       string
	}{
		"root":                    {confined(), 0, "runs as root"},
		"another VM's user":       {confined(), 70002, "user 70002 runs another VM"},
		"privilege by exec":       {replace("NoNewPrivileges", "NoNewPrivileges=no"), 70001, "NoNewPrivileges"},
		"no filter":               {replace("SystemCallFilter", ""), 70001, "SystemCallFilter"},
		"open devices":            {replace("DevicePolicy", ""), 70001, "DevicePolicy"},
		"the data directory seen": {replace("TemporaryFileSystem=/data", ""), 70001, "does not hide /data"},
		"an ambient capability":   {append(confined(), "AmbientCapabilities=CAP_NET_BIND_SERVICE"), 70001, "AmbientCapabilities"},
		"no bounding set":         {replace("CapabilityBoundingSet", ""), 70001, "CapabilityBoundingSet is not set"},
		"a deny list":             {replace("CapabilityBoundingSet", "CapabilityBoundingSet=~CAP_SYS_BOOT"), 70001, "deny list"},
		"network admin":           {append(confined(), "CapabilityBoundingSet=CAP_NET_ADMIN"), 70001, "holds CAP_NET_ADMIN"},
		"a file capability":       {append(confined(), "CapabilityBoundingSet=CAP_DAC_OVERRIDE"), 70001, "holds CAP_DAC_OVERRIDE"},
		"system admin":            {append(confined(), "CapabilityBoundingSet=CAP_SYS_ADMIN"), 70001, "holds CAP_SYS_ADMIN"},
	} {
		if err := CheckUnit(c.properties, "/data", c.uid, []uint32{70002}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

func testNetwork() Network {
	return Network{
		Taps: "aethervm", Subnet: netip.MustParsePrefix("10.200.0.0/16"),
		Proxy: netip.MustParseAddr("10.200.0.1"), DNSUDP: 5353, DNSTCP: 5354, ProxyPort: 3128,
		Own:      []netip.Addr{netip.MustParseAddr("203.0.113.7"), netip.MustParseAddr("10.0.5.9")},
		Fleet:    []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")},
		LogGroup: 9,
		Limits:   Limits{NewConnPerSecond: 50, Connections: 4096, BytesPerSecond: 12500000, SMTPPerMinute: 6},
	}
}

func TestFirewall(t *testing.T) {
	rules, err := Firewall(testNetwork())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"table inet aether_vm_shared\ndelete table inet aether_vm_shared\n",
		"elements = { 10.200.0.0/16, 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10, 169.254.0.0/16, 127.0.0.0/8, 224.0.0.0/4, 240.0.0.0/4, 168.63.129.16/32, 203.0.113.7, 10.0.5.9, 198.51.100.0/24 }",
		`iifname "aethervm*" meta nfproto ipv6 drop`,
		`iifname "aethervm*" ip daddr @blocked drop`,
		`iifname "aethervm*" tcp dport { 25, 465 } drop`,
		`iifname "aethervm*" tcp dport 587 ct state new add @smtp { iifname limit rate over 6/minute } log prefix "aether-vm net.smtp " group 9 drop`,
		`iifname "aethervm*" ct state new add @newconn { iifname limit rate over 50/second } log prefix "aether-vm net.flood " group 9 drop`,
		`iifname "aethervm*" ct state new add @conns { iifname ct count over 4096 } log prefix "aether-vm net.flood " group 9 drop`,
		`iifname "aethervm*" add @rate { iifname limit rate over 12500000 bytes/second } log prefix "aether-vm net.rate " group 9 drop`,
		`iifname "aethervm*" ip daddr 10.200.0.1 udp dport 5353 accept`,
		`iifname "aethervm*" ip daddr 10.200.0.1 tcp dport { 5354, 3128 } accept`,
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("the rules lack %q", want)
		}
	}
	// On the machine itself a VM reaches the relay and the proxy and
	// nothing else: the last input rule drops what the two before it did
	// not accept.
	input := rules[strings.Index(rules, "chain input"):strings.Index(rules, "chain forward")]
	lines := strings.Split(strings.TrimSpace(input), "\n")
	if got := strings.TrimSpace(lines[len(lines)-2]); got != `iifname "aethervm*" drop` {
		t.Fatalf("the input chain ends with %q", got)
	}
	if strings.Count(input, "accept") != 4 {
		t.Fatalf("the input chain accepts more than the relay, the proxy and replies:\n%s", input)
	}
	// The mail ports are dropped before any rule that could pass them.
	if strings.Index(rules, "{ 25, 465 } drop") > strings.Index(rules, "dport 587") {
		t.Fatal("port 587's rule comes before the drop of 25 and 465")
	}
}

// A value nobody set must refuse: a limit of 0 would be no limit.
func TestFirewallRefusesAnUnsetValue(t *testing.T) {
	for name, change := range map[string]func(*Network){
		"no taps":            func(n *Network) { n.Taps = "" },
		"a quote in taps":    func(n *Network) { n.Taps = `x" accept; iifname "` },
		"no subnet":          func(n *Network) { n.Subnet = netip.Prefix{} },
		"no proxy":           func(n *Network) { n.Proxy = netip.Addr{} },
		"no relay port":      func(n *Network) { n.DNSUDP = 0 },
		"no own address":     func(n *Network) { n.Own = nil },
		"an IPv6 address":    func(n *Network) { n.Own = []netip.Addr{netip.MustParseAddr("2001:db8::1")} },
		"an IPv6 fleet":      func(n *Network) { n.Fleet = []netip.Prefix{netip.MustParsePrefix("2001:db8::/32")} },
		"no connection rate": func(n *Network) { n.Limits.NewConnPerSecond = 0 },
		"no connection cap":  func(n *Network) { n.Limits.Connections = 0 },
		"no byte rate":       func(n *Network) { n.Limits.BytesPerSecond = 0 },
		"no SMTP rate":       func(n *Network) { n.Limits.SMTPPerMinute = 0 },
	} {
		n := testNetwork()
		change(&n)
		if rules, err := Firewall(n); err == nil {
			t.Errorf("%s: no error:\n%s", name, rules)
		}
	}
}

func TestEventOf(t *testing.T) {
	for prefix, want := range map[string]string{
		"aether-vm net.smtp ":  EventSMTP,
		"aether-vm net.flood ": EventFlood,
		"aether-vm net.rate":   EventRate,
	} {
		if got, ok := EventOf(prefix); !ok || got != want {
			t.Errorf("EventOf(%q) = %q, %v", prefix, got, ok)
		}
	}
	for _, prefix := range []string{"", "net.smtp", "aether-vm net.other", "aether-vm "} {
		if got, ok := EventOf(prefix); ok {
			t.Errorf("EventOf(%q) = %q", prefix, got)
		}
	}
}

func TestFlowRecordLineHoldsNoNameAndNoPayload(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	line, err := FlowRecord{
		Time: at, Team: teamA, Session: "s1", Protocol: "tcp", SourcePort: 40001,
		Dst: netip.MustParseAddr("203.0.113.9"), DstPort: 443, Bytes: 1200, End: at.Add(time.Second),
	}.Line()
	if err != nil {
		t.Fatal(err)
	}
	want := `{"time":"2026-01-02T03:04:05Z","team":"taaaaaaaaaaaa","session":"s1","protocol":"tcp","source_port":40001,"dst":"203.0.113.9","dst_port":443,"bytes":1200,"end":"2026-01-02T03:04:06Z"}` + "\n"
	if string(line) != want {
		t.Fatalf("line = %s", line)
	}
}

func TestFanout(t *testing.T) {
	now := time.Unix(10000, 0)
	var records []FlowRecord
	add := func(team teamkey.Key, session string, age time.Duration, dst string) {
		records = append(records, FlowRecord{Time: now.Add(-age), Team: team, Session: session, Dst: netip.MustParseAddr(dst)})
	}
	for i := range 4 {
		add(teamA, "s1", time.Second, netip.AddrFrom4([4]byte{203, 0, 113, byte(i)}).String())
	}
	for range 10 {
		add(teamA, "s2", time.Second, "203.0.113.1")
	}
	for i := range 3 {
		add(teamB, "s1", time.Second, netip.AddrFrom4([4]byte{203, 0, 113, byte(i)}).String())
	}
	for i := range 9 {
		add(teamB, "s3", 2*time.Minute, netip.AddrFrom4([4]byte{203, 0, 113, byte(i)}).String())
	}
	over := Fanout(records, now, time.Minute, 3)
	if len(over) != 1 || over[0].Team != teamA || over[0].Session != "s1" {
		t.Fatalf("over = %+v", over)
	}
}

func TestStageDirIsPerTeam(t *testing.T) {
	a, err := StageDir("/data", teamA)
	if err != nil || a != "/data/teams/taaaaaaaaaaaa/stage" {
		t.Fatalf("StageDir = %q, %v", a, err)
	}
	b, _ := StageDir("/data", teamB)
	if strings.HasPrefix(b, a) || strings.HasPrefix(a, b) {
		t.Fatalf("%s and %s share a path", a, b)
	}
	if dir, err := StageDir("/data", "../"+teamB); err == nil {
		t.Fatalf("an invalid key gave %q", dir)
	}
}

func TestByDigest(t *testing.T) {
	digest := "sha256:" + strings.Repeat("ab", 32)
	if err := ByDigest(digest, []string{digest}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "ubuntu:24.04", "latest", strings.Repeat("ab", 32), "sha256:" + strings.Repeat("AB", 32), "sha256:abc", digest + "\n", "../" + digest} {
		if err := ByDigest(name, nil); err == nil {
			t.Errorf("image %q: no error", name)
		}
		if err := ByDigest(digest, []string{digest, name}); err == nil {
			t.Errorf("staged %q: no error", name)
		}
	}
}

// A planted value is found wherever it rests outside the paths skipped,
// also across the edge of a read.
func TestFindSecret(t *testing.T) {
	root := t.TempDir()
	secret := []byte("planted-value-0123456789")
	write := func(rel string, content []byte) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The first read takes a block and the longest value's length: the
	// value starts 7 bytes before that read ends.
	edge := append(bytes.Repeat([]byte{'x'}, 1<<20+len(secret)-7), secret...)
	write("teams/taaaaaaaaaaaa/vms/s1/disks/data.raw", secret)
	write("teams/taaaaaaaaaaaa/vms/s1/record.json", append([]byte(`{"env":["TOKEN=`), append(secret, `"]}`...)...))
	write("teams/taaaaaaaaaaaa/vms/s1/console.log", edge)
	write("teams/taaaaaaaaaaaa/vms/s1/clean.log", bytes.Repeat([]byte("planted-value-"), 1000))
	write("teams/tbbbbbbbbbbbb/vms/s1/record.json", []byte(`{"env":[]}`))
	if err := os.Symlink(filepath.Join(root, "teams/taaaaaaaaaaaa/vms/s1/disks/data.raw"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	disks := func(rel string) bool { return filepath.Base(rel) == "disks" }
	found, err := FindSecret(root, [][]byte{[]byte("another-value"), secret}, disks)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"teams/taaaaaaaaaaaa/vms/s1/console.log", "teams/taaaaaaaaaaaa/vms/s1/record.json"}
	if !slices.Equal(found, want) {
		t.Fatalf("found %q\nwant  %q", found, want)
	}
	if _, err := FindSecret(root, [][]byte{{}}, disks); err == nil {
		t.Fatal("an empty value: no error")
	}
}

func TestKeyAtRest(t *testing.T) {
	served := "# <name> <device> <key> <options>\n\narray UUID=0000 none luks,noauto\nscratch /dev/sdb -\nold /dev/sdc\n"
	if err := KeyAtRest(served); err != nil {
		t.Fatal(err)
	}
	for _, crypttab := range []string{
		"array UUID=0000 /etc/keys/array.key luks\n",
		served + "second /dev/sdd /root/key\n",
		"array UUID=0000 /dev/urandom swap",
	} {
		if err := KeyAtRest(crypttab); err == nil {
			t.Errorf("no error for:\n%s", crypttab)
		}
	}
}
