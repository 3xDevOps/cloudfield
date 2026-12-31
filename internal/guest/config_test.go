package guest

import (
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"testing"
)

func TestKernelArgsRoundTrip(t *testing.T) {
	cfg := Config{
		Hostname: "run-abc",
		Network: &Network{
			Address: netip.MustParsePrefix("10.88.0.5/24"),
			Gateway: netip.MustParseAddr("10.88.0.1"),
			DNS:     []netip.Addr{netip.MustParseAddr("10.88.0.1"), netip.MustParseAddr("1.1.1.1")},
			Search:  []string{"corp.example", "tailnet-name.ts.net"},
		},
		Mounts: []Mount{
			{Volume: VolumeShare, Source: "home", Target: "/root"},
			{Volume: VolumeShare, Source: "repos/my repo,v2", Target: "/repos/my repo,v2", ReadOnly: true},
			{Volume: VolumeData, Source: "tmp", Target: "/tmp"},
			{Volume: VolumeHome, Source: "1", Target: "/root/.claude/.credentials.json", Pinned: true},
			{Volume: VolumeState, Source: "0", Target: "/root/.copilot", Seed: []string{"config.json", "cache/on boarding.json"}},
			{Volume: VolumeProgram, Source: "0", Target: "/root/bin/agent", ReadOnly: true},
		},
		Checkouts:   []CheckoutMount{{Serial: "repo0", Key: "run-abc", Target: "/workspace"}, {Serial: "repo1", Key: "run-abc-r1", Target: "/repos/my repo"}},
		Sockets:     []Socket{{Port: 1025, Path: "/run/cloudfield/coord3.sock"}},
		Serves:      []Socket{{Port: 2000, Path: "/run/dictation/engine.sock"}},
		Loopbacks:   []Loopback{{Port: 47630, Path: "/run/cloudfield-omp/broker.sock"}},
		MemoryLimit: 8 << 30, Swap: 2 << 30, Helpers: true, Bare: true, RequireProgram: true,
	}
	line, err := cfg.KernelArgs("console=ttyS0 root=/dev/vda")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(line, "console=ttyS0 root=/dev/vda ") || !strings.HasSuffix(line, " -- guest") {
		t.Fatalf("command line %q must keep the base first and end with the helper's arguments", line)
	}
	if strings.Contains(line, "my repo") || !strings.Contains(line, "/run/cloudfield/coord3.sock") {
		t.Fatalf("command line %q must escape spaces and commas, and only them", line)
	}
	got, err := ParseCmdline(line)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, cfg) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got, cfg)
	}
}

func TestRequiredProgramMount(t *testing.T) {
	cfg := Config{Hostname: "run-abc", RequireProgram: true}
	if err := cfg.Validate(); err == nil {
		t.Fatal("accepted no disk")
	}
	cfg.Mounts = []Mount{{Volume: VolumeProgram, Source: "0", Target: "/root/bin/agent"}}
	if err := cfg.Validate(); err == nil {
		t.Fatal("accepted a writable disk")
	}
	cfg.Mounts[0].ReadOnly = true
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSessionMemoryCeiling(t *testing.T) {
	cfg := Config{MemoryLimit: 16 << 30, Swap: 4 << 30}
	line, err := cfg.KernelArgs("")
	if err != nil || line != "cloudfield.memory=17179869184,4294967296 -- guest" {
		t.Fatalf("ordinary boot: %q, %v", line, err)
	}
	cfg.MemoryCeiling = 24 << 30
	line, err = cfg.KernelArgs("")
	if err != nil {
		t.Fatal(err)
	}
	if got, parseErr := ParseCmdline(line); parseErr != nil || !reflect.DeepEqual(got, cfg) {
		t.Fatalf("memory ceiling round trip: %+v, %v", got, parseErr)
	}
	for _, invalid := range []string{
		"cloudfield.memory_ceiling=25769803776",
		"cloudfield.memory=17179869184,0 cloudfield.memory_ceiling=17179869184",
		"cloudfield.memory=17179869184,0 cloudfield.memory_ceiling=25769803777",
		"cloudfield.memory=17179869184,0 cloudfield.memory_ceiling=25769803776 cloudfield.bare=1",
		"cloudfield.memory_ceiling=34359738368 " + line,
	} {
		if _, err = ParseCmdline(invalid); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
}

func TestConfigRejects(t *testing.T) {
	for name, cfg := range map[string]Config{
		"relative target":   {Mounts: []Mount{{Volume: VolumeShare, Source: "a", Target: "root"}}},
		"escaping source":   {Mounts: []Mount{{Volume: VolumeData, Source: "../etc", Target: "/etc"}}},
		"unknown volume":    {Mounts: []Mount{{Volume: "disk", Source: "a", Target: "/a"}}},
		"api port":          {Sockets: []Socket{{Port: APIPort, Path: "/run/x.sock"}}},
		"served api port":   {Serves: []Socket{{Port: APIPort, Path: "/run/x.sock"}}},
		"loopback port 0":   {Loopbacks: []Loopback{{Port: 0, Path: "/run/x.sock"}}},
		"relative loopback": {Loopbacks: []Loopback{{Port: 47630, Path: "run/x.sock"}}},
		"hostname":          {Hostname: "bad host"},
		"network no prefix": {Network: &Network{Gateway: netip.MustParseAddr("10.0.0.1")}},
		"search domain":     {Network: &Network{Address: netip.MustParsePrefix("10.0.0.2/30"), Gateway: netip.MustParseAddr("10.0.0.1"), Search: []string{"a b"}}},
		"checkout key path": {Checkouts: []CheckoutMount{{Serial: "repo0", Key: "../etc", Target: "/workspace"}}},
		"checkout serial":   {Checkouts: []CheckoutMount{{Serial: "repo0,root", Key: "run", Target: "/workspace"}}},
	} {
		if _, err := cfg.KernelArgs(""); err == nil {
			t.Errorf("%s: accepted %+v", name, cfg)
		}
	}
	long := Config{}
	for range 100 {
		long.Mounts = append(long.Mounts, Mount{Volume: VolumeShare, Source: "some/long/source/path", Target: "/some/long/target/path"})
	}
	if _, err := long.KernelArgs(""); !errors.Is(err, ErrCmdlineTooLong) || !strings.Contains(err.Error(), "limit") {
		t.Errorf("a command line past the kernel's limit: got %v", err)
	}
	if _, err := ParseCmdline("cloudfield.unknown=1 -- guest"); err == nil {
		t.Error("an unknown cloudfield argument must fail rather than be ignored")
	}
}

func TestManyCheckoutDisksFitKernelArgs(t *testing.T) {
	cfg := Config{Hostname: "run-project", Helpers: true}
	for i := range 40 {
		cfg.Checkouts = append(cfg.Checkouts, CheckoutMount{Serial: fmt.Sprintf("repo%d", i), Key: fmt.Sprintf("run-%010d", i), Target: fmt.Sprintf("/repos/platform service-%02d", i)})
	}
	line, err := cfg.KernelArgs("root=/dev/vda ro")
	if err != nil || len(line) > maxCmdline || !strings.HasPrefix(line, "root=/dev/vda ro cloudfield.config=") || !strings.HasSuffix(line, " -- guest") {
		t.Fatalf("kernel arguments = %q, %v", line, err)
	}
	got, err := ParseCmdline(line)
	if err != nil || !reflect.DeepEqual(cfg, got) {
		t.Fatalf("parsed configuration = %+v, %v", got, err)
	}
	if _, err := ParseCmdline("cloudfield.config=bad -- guest"); err == nil {
		t.Fatal("accepted corrupt configuration")
	}
}
