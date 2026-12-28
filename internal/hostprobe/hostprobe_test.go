package hostprobe

import (
	"errors"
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
		"sys/dev/block/8:2/dev":                  "8:2\n",
		"sys/dev/block/253:0/dm/uuid":            "CRYPT-LUKS2-0123456789abcdef-data\n",
		"sys/dev/block/253:0/slaves/md0":         "",
		"sys/class/block/md0/dev":                "9:0\n",
		"sys/dev/block/9:0/slaves/nvme0n1p1":     "",
		"sys/dev/block/9:0/slaves/nvme1n1p1":     "",
		"sys/class/block/nvme0n1p1/dev":          "259:1\n",
		"sys/class/block/nvme1n1p1/dev":          "259:3\n",
		"sys/dev/block/259:1/dev":                "259:1\n",
		"sys/dev/block/259:3/dev":                "259:3\n",
	}
	h := Host{Root: root, Device: func(dir string) (string, error) {
		switch dir {
		case "/var/lib/cloudfield":
			return "253:0", nil
		case "/mnt/anonymous":
			return "0:51", nil
		}
		return "8:2", nil
	}}
	for name, body := range files {
		write(t, h, name, body)
	}
	return h, Policy{Profile: ProfileShared, DataDir: "/var/lib/cloudfield", MinMicrocode: map[string]uint32{cpuKey: 0x2b000603}}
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
		}, "0x2b000603, below the minimum of 0x2b000604"},
		{"one CPU below the minimum", Microcode, func(t *testing.T, h Host, _ *Policy) {
			write(t, h, "proc/cpuinfo", strings.Replace(cpuinfo, "0x2b000603", "0x2b000111", 1))
		}, "0x2b000111"},
		{"CPU not in the list", Microcode, func(_ *testing.T, _ Host, p *Policy) {
			p.MinMicrocode = map[string]uint32{"AuthenticAMD-25-17-1": 1}
		}, "must be in the list of microcode minimums, which does not name it"},
		{"no list of minimums", Microcode, func(_ *testing.T, _ Host, p *Policy) {
			p.MinMicrocode = nil
		}, "must be in the list of microcode minimums, which does not name it"},
		{"data directory on a plain partition", DiskEncryption, func(_ *testing.T, _ Host, p *Policy) {
			p.DataDir = "/srv/cloudfield"
		}, "block device 8:2"},
		{"one array member outside dm-crypt", DiskEncryption, func(t *testing.T, h Host, _ *Policy) {
			remove(t, h, "sys/dev/block/253:0/dm/uuid")
		}, "block device 259:1"},
		{"a dm device that is not dm-crypt", DiskEncryption, func(t *testing.T, h Host, _ *Policy) {
			write(t, h, "sys/dev/block/253:0/dm/uuid", "LVM-abcdef\n")
		}, "block device 259:1"},
		{"a processor with no revision", Microcode, func(t *testing.T, h Host, _ *Policy) {
			write(t, h, "proc/cpuinfo", cpuinfo+"\nprocessor\t: 2\nvendor_id\t: GenuineIntel\n")
		}, "processor 2"},
		{"no block device for the filesystem", DiskEncryption, func(_ *testing.T, _ Host, p *Policy) {
			p.DataDir = "/mnt/anonymous"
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
			var refused *Refused
			if err := Refusal(findings); !errors.As(err, &refused) {
				t.Fatalf("Refusal = %v, want a *Refused", err)
			}
			if got := refused.Checks(); len(got) != 1 || got[0] != tc.check {
				t.Errorf("refused for %v, want %s alone", got, tc.check)
			}
			if msg := refused.Error(); !strings.Contains(msg, string(tc.check)+": ") || !strings.Contains(msg, tc.detail) {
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
	p.DataDir = "/srv/cloudfield"
	return h, p
}

func TestProfilesEnforceTheirOwnChecks(t *testing.T) {
	for profile, enforced := range map[Profile][]Check{
		ProfileShared:  {Hyperthreading, NestedVirtualization, PageMerging, Swap, Mitigations, Microcode, DiskEncryption},
		ProfileControl: {Hyperthreading, NestedVirtualization, PageMerging, Swap, Mitigations, Microcode, DiskEncryption},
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

// TestTheDataDirectoryIsResolvedThroughLinks: a data directory that is a
// link from an encrypted filesystem to a plain one is on the plain one.
func TestTheDataDirectoryIsResolvedThroughLinks(t *testing.T) {
	encrypted, plain := t.TempDir(), "/dev/shm"
	encryptedDev, err := Device(encrypted)
	if err != nil {
		t.Fatal(err)
	}
	plainDev, err := Device(plain)
	if err != nil || plainDev == encryptedDev {
		t.Skipf("needs %s on another filesystem than %s: %v", plain, encrypted, err)
	}
	target, err := os.MkdirTemp(plain, "hostprobe-test-")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(target) })
	link := filepath.Join(encrypted, "data")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	h := Host{Root: t.TempDir()}
	write(t, h, "sys/dev/block/"+encryptedDev+"/dm/uuid", "CRYPT-LUKS2-0123456789abcdef-data\n")
	write(t, h, "sys/dev/block/"+plainDev+"/dev", plainDev+"\n")
	if pass, detail := h.diskEncryption(encrypted); !pass {
		t.Fatalf("the directory on the encrypted filesystem: %s", detail)
	}
	if pass, detail := h.diskEncryption(link); pass || !strings.Contains(detail, "block device "+plainDev) {
		t.Fatalf("the link into the plain filesystem: pass = %v, %s", pass, detail)
	}
}

func TestAnUnknownProfileEnforcesEveryCheck(t *testing.T) {
	h, p := badHost(t)
	for _, profile := range []Profile{"", "cell", "lenient"} {
		p.Profile = profile
		var refused *Refused
		if !errors.As(Refusal(h.Probe(p)), &refused) || len(refused.Failed) != 7 {
			t.Errorf("profile %q: refused = %+v, want all seven checks", profile, refused)
		}
	}
}

func TestParseProfile(t *testing.T) {
	for _, name := range []string{"shared", "control", "own"} {
		if p, err := ParseProfile(name); err != nil || string(p) != name {
			t.Errorf("ParseProfile(%q) = %q, %v", name, p, err)
		}
	}
	for _, name := range []string{"cell", "lan", ""} {
		if _, err := ParseProfile(name); err == nil {
			t.Errorf("ParseProfile(%q) = nil error", name)
		}
	}
}
