package hostprobe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cpuinfo = `processor	: 0
vendor_id	: GenuineIntel
cpu family	: 6
model		: 143
stepping	: 8
microcode	: 0x2b000603

processor	: 1
vendor_id	: GenuineIntel
cpu family	: 6
model		: 143
stepping	: 8
microcode	: 0x2b000603
`

const cpuKey = "GenuineIntel-6-143-8"

// goodHost is a machine every profile accepts: its data directory is on a
// filesystem over a dm-crypt device over a RAID array of two partitions.
func goodHost(t *testing.T) (Host, Policy) {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"sys/devices/system/cpu/smt/active":      "0\n",
		"sys/module/kvm_intel/parameters/nested": "N\n",
		"sys/kernel/mm/ksm/run":                  "0\n",
		"proc/swaps":                             "Filename\t\t\t\tType\t\tSize\t\tUsed\t\tPriority\n",
		"proc/cmdline":                           "BOOT_IMAGE=/vmlinuz root=/dev/mapper/data ro quiet\n",
		"proc/cpuinfo":                           cpuinfo,
		"proc/self/mountinfo": "22 1 8:2 / / rw,relatime - ext4 /dev/sda2 rw\n" +
			"40 22 253:0 / /var/lib/aether rw,relatime - xfs /dev/mapper/data rw\n",
		"sys/dev/block/8:2/dev":              "8:2\n",
		"sys/dev/block/253:0/dm/uuid":        "CRYPT-LUKS2-0123456789abcdef-data\n",
		"sys/dev/block/253:0/slaves/md0":     "",
		"sys/class/block/md0/dev":            "9:0\n",
		"sys/dev/block/9:0/slaves/nvme0n1p1": "",
		"sys/dev/block/9:0/slaves/nvme1n1p1": "",
		"sys/class/block/nvme0n1p1/dev":      "259:1\n",
		"sys/class/block/nvme1n1p1/dev":      "259:3\n",
		"sys/dev/block/259:1/dev":            "259:1\n",
		"sys/dev/block/259:3/dev":            "259:3\n",
	}
	h := Host{Root: root}
	for name, body := range files {
		write(t, h, name, body)
	}
	return h, Policy{Profile: ProfileShared, DataDir: "/var/lib/aether", MinMicrocode: map[string]uint32{cpuKey: 0x2b000603}}
}

func write(t *testing.T, h Host, name, body string) {
	t.Helper()
	path := h.path(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGoodHostPasses(t *testing.T) {
	h, p := goodHost(t)
	findings := h.Probe(p)
	want := []Check{Hyperthreading, NestedVirtualization, PageMerging, Swap, Mitigations, Microcode, DiskEncryption}
	if len(findings) != len(want) {
		t.Fatalf("got %d findings, want %d", len(findings), len(want))
	}
	for i, f := range findings {
		if f.Check != want[i] || !f.Pass || !f.Enforced || f.Detail == "" {
			t.Errorf("finding %d = %+v, want %s passing and enforced", i, f, want[i])
		}
	}
	if err := Refusal(findings); err != nil {
		t.Fatalf("Refusal = %v, want nil", err)
	}
}

// TestEachFlipRefusesAndNamesIt turns one setting at a time away from what
// a shared machine needs.
func TestEachFlipRefusesAndNamesIt(t *testing.T) {
	flips := []struct {
		name   string
		check  Check
		flip   func(t *testing.T, h Host, p *Policy)
		detail string
	}{
		{"hyperthreading on", Hyperthreading, func(t *testing.T, h Host, _ *Policy) {
			write(t, h, "sys/devices/system/cpu/smt/active", "1\n")
		}, "hyperthreading is on"},
		{"hyperthreading unreadable", Hyperthreading, func(t *testing.T, h Host, _ *Policy) {
			remove(t, h, "sys/devices/system/cpu/smt/active")
		}, "cannot tell whether hyperthreading is on"},
		{"nested on, Intel", NestedVirtualization, func(t *testing.T, h Host, _ *Policy) {
			write(t, h, "sys/module/kvm_intel/parameters/nested", "Y\n")
		}, "kvm_intel"},
		{"nested on, AMD", NestedVirtualization, func(t *testing.T, h Host, _ *Policy) {
			write(t, h, "sys/module/kvm_amd/parameters/nested", "1\n")
		}, "kvm_amd"},
		{"page merging on", PageMerging, func(t *testing.T, h Host, _ *Policy) {
			write(t, h, "sys/kernel/mm/ksm/run", "1\n")
		}, "page merging is on"},
		{"swap on", Swap, func(t *testing.T, h Host, _ *Policy) {
			write(t, h, "proc/swaps", "Filename\tType\tSize\tUsed\tPriority\n/dev/sda3\tpartition\t1048572\t0\t-2\n")
		}, "/dev/sda3"},
		{"mitigations off", Mitigations, func(t *testing.T, h Host, _ *Policy) {
			write(t, h, "proc/cmdline", "root=/dev/mapper/data ro mitigations=off\n")
		}, "mitigations=off"},
		{"one mitigation off", Mitigations, func(t *testing.T, h Host, _ *Policy) {
			write(t, h, "proc/cmdline", "root=/dev/mapper/data ro nospectre_v2\n")
		}, "nospectre_v2"},
		{"microcode below the minimum", Microcode, func(_ *testing.T, _ Host, p *Policy) {
			p.MinMicrocode = map[string]uint32{cpuKey: 0x2b000604}
		}, "0x2b000603 and the minimum is 0x2b000604"},
		{"one CPU below the minimum", Microcode, func(t *testing.T, h Host, _ *Policy) {
			write(t, h, "proc/cpuinfo", strings.Replace(cpuinfo, "0x2b000603", "0x2b000111", 1))
		}, "0x2b000111"},
		{"CPU not in the list", Microcode, func(_ *testing.T, _ Host, p *Policy) {
			p.MinMicrocode = map[string]uint32{"AuthenticAMD-25-17-1": 1}
		}, cpuKey + " is not in the list"},
		{"data directory on a plain partition", DiskEncryption, func(_ *testing.T, _ Host, p *Policy) {
			p.DataDir = "/srv/aether"
		}, "block device 8:2"},
		{"one array member outside dm-crypt", DiskEncryption, func(t *testing.T, h Host, _ *Policy) {
			remove(t, h, "sys/dev/block/253:0/dm/uuid")
		}, "block device 259:1"},
		{"a dm device that is not dm-crypt", DiskEncryption, func(t *testing.T, h Host, _ *Policy) {
			write(t, h, "sys/dev/block/253:0/dm/uuid", "LVM-abcdef\n")
		}, "block device 259:1"},
		{"no block device for the mount", DiskEncryption, func(t *testing.T, h Host, _ *Policy) {
			write(t, h, "proc/self/mountinfo", "40 22 0:51 / /var/lib/aether rw - btrfs /dev/sdb rw\n")
		}, "block device 0:51"},
	}
	for _, tc := range flips {
		t.Run(tc.name, func(t *testing.T) {
			h, p := goodHost(t)
			tc.flip(t, h, &p)
			findings := h.Probe(p)
			for _, f := range findings {
				if f.Pass == (f.Check == tc.check) {
					t.Errorf("%s: pass = %v (%s)", f.Check, f.Pass, f.Detail)
				}
			}
			err := Refusal(findings)
			if err == nil {
				t.Fatal("Refusal = nil, want a refusal")
			}
			if msg := err.Error(); !strings.Contains(msg, string(tc.check)+": ") || !strings.Contains(msg, tc.detail) {
				t.Errorf("Refusal = %q, want it to name %s and say %q", msg, tc.check, tc.detail)
			}
		})
	}
}

func remove(t *testing.T, h Host, name string) {
	t.Helper()
	if err := os.Remove(h.path(name)); err != nil {
		t.Fatal(err)
	}
}

// badHost fails every check.
func badHost(t *testing.T) (Host, Policy) {
	t.Helper()
	h, p := goodHost(t)
	write(t, h, "sys/devices/system/cpu/smt/active", "1\n")
	write(t, h, "sys/module/kvm_intel/parameters/nested", "Y\n")
	write(t, h, "sys/kernel/mm/ksm/run", "1\n")
	write(t, h, "proc/swaps", "Filename\tType\n/swapfile\tfile\n")
	write(t, h, "proc/cmdline", "ro mitigations=off\n")
	p.MinMicrocode = map[string]uint32{cpuKey: 0x2b000700}
	p.DataDir = "/srv/aether"
	return h, p
}

func TestProfilesEnforceTheirOwnChecks(t *testing.T) {
	for profile, enforced := range map[Profile][]Check{
		ProfileShared:  {Hyperthreading, NestedVirtualization, PageMerging, Swap, Mitigations, Microcode, DiskEncryption},
		ProfileControl: {Hyperthreading, NestedVirtualization, PageMerging, Swap, Mitigations, Microcode, DiskEncryption},
		ProfileCell:    {NestedVirtualization, PageMerging, Swap},
		ProfileOwn:     nil,
	} {
		t.Run(string(profile), func(t *testing.T) {
			h, p := badHost(t)
			p.Profile = profile
			var got []Check
			for _, f := range h.Probe(p) {
				if f.Pass {
					t.Errorf("%s passed on a machine that fails it", f.Check)
				}
				if f.Enforced {
					got = append(got, f.Check)
				}
			}
			if strings.Join(checkNames(got), ",") != strings.Join(checkNames(enforced), ",") {
				t.Errorf("enforced %v, want %v", got, enforced)
			}
			err := Refusal(h.Probe(p))
			if (err == nil) != (len(enforced) == 0) {
				t.Fatalf("Refusal = %v with %d enforced checks", err, len(enforced))
			}
			for _, c := range enforced {
				if !strings.Contains(err.Error(), string(c)+": ") {
					t.Errorf("Refusal %q does not name %s", err, c)
				}
			}
		})
	}
}

func checkNames(checks []Check) []string {
	names := make([]string, len(checks))
	for i, c := range checks {
		names[i] = string(c)
	}
	return names
}

func TestNoMicrocodeMinimumIsNotEnforced(t *testing.T) {
	h, p := goodHost(t)
	p.MinMicrocode = nil
	for _, f := range h.Probe(p) {
		if f.Check == Microcode && (f.Enforced || !f.Pass || !strings.Contains(f.Detail, "0x2b000603")) {
			t.Errorf("microcode with no minimum = %+v, want it passing, not enforced, with the revision read", f)
		}
	}
}

func TestAcceptedOffStates(t *testing.T) {
	h, p := goodHost(t)
	remove(t, h, "sys/module/kvm_intel/parameters/nested")
	remove(t, h, "sys/kernel/mm/ksm/run")
	if err := Refusal(h.Probe(p)); err != nil {
		t.Fatalf("no KVM module and no page merging in the kernel: %v", err)
	}
	write(t, h, "sys/module/kvm_amd/parameters/nested", "0\n")
	write(t, h, "sys/kernel/mm/ksm/run", "2\n")
	if err := Refusal(h.Probe(p)); err != nil {
		t.Fatalf("nested=0 and ksm run=2: %v", err)
	}
}

func TestMountDevicePicksTheDeepestAndLatestMount(t *testing.T) {
	h := Host{Root: t.TempDir()}
	write(t, h, "proc/self/mountinfo", "1 0 8:1 / / rw - ext4 /dev/sda1 rw\n"+
		"2 1 8:2 / /var/lib rw - ext4 /dev/sda2 rw\n"+
		"3 2 8:3 / /var/lib/aether\\040data rw - xfs /dev/sda3 rw\n"+
		"4 2 8:4 / /var/lib/aether\\040data rw - xfs /dev/sda4 rw\n")
	for dir, want := range map[string]string{
		"/var/lib/aether data/vm": "8:4",
		"/var/lib/aether":         "8:2",
		"/var/library":            "8:1",
		"/":                       "8:1",
	} {
		dev, _, err := h.mountDevice(dir)
		if err != nil || dev != want {
			t.Errorf("mountDevice(%q) = %q, %v; want %q", dir, dev, err, want)
		}
	}
}

func TestParseProfile(t *testing.T) {
	for _, name := range []string{"shared", "control", "cell", "own"} {
		if p, err := ParseProfile(name); err != nil || string(p) != name {
			t.Errorf("ParseProfile(%q) = %q, %v", name, p, err)
		}
	}
	if _, err := ParseProfile("lan"); err == nil {
		t.Error("ParseProfile(\"lan\") = nil error")
	}
}
