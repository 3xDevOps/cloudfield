// Package hostprobe reads the settings of a machine that decide whether it
// may run session VMs: simultaneous multithreading, nested virtualization,
// page merging, swap, the kernel's mitigations, the CPU's microcode and the
// encryption under the data directory. A worker probes itself before it
// reports ready and before it starts a VM. engineering/joined-machines.md lists what each
// profile refuses.
package hostprobe

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Profile says which checks refuse a machine.
type Profile string

const (
	// ProfileShared is a machine that runs the session VMs of more than one
	// server, and ProfileControl one that holds servers' lasting data: both
	// refuse on every check.
	ProfileShared  Profile = "shared"
	ProfileControl Profile = "control"
	// ProfileOwn is a machine its owner runs for themselves: no check
	// refuses it.
	ProfileOwn Profile = "own"
)

// ParseProfile returns the profile named s.
func ParseProfile(s string) (Profile, error) {
	switch p := Profile(s); p {
	case ProfileShared, ProfileControl, ProfileOwn:
		return p, nil
	}
	return "", fmt.Errorf("unknown host profile %q: want shared, control or own", s)
}

// Check names one setting of the machine.
type Check string

// The checks, in the order Probe returns them.
const (
	Hyperthreading       Check = "hyperthreading"
	NestedVirtualization Check = "nested-virtualization"
	PageMerging          Check = "page-merging"
	Swap                 Check = "swap"
	Mitigations          Check = "mitigations"
	Microcode            Check = "microcode"
	DiskEncryption       Check = "disk-encryption"
)

// enforces is true for every profile but ProfileOwn, so that a profile
// this build does not know holds a machine to every check.
func (p Profile) enforces() bool { return p != ProfileOwn }

// Policy is what a machine is held to.
type Policy struct {
	Profile Profile
	// DataDir is the directory whose filesystem must sit on encrypted
	// block devices.
	DataDir string
	// MinMicrocode is the lowest microcode revision allowed for each CPU,
	// keyed as CPUKey writes it. A CPU the table does not name fails, so
	// an empty table fails every machine.
	MinMicrocode map[string]uint32
}

// Finding is the result of one check. A machine is refused for a finding
// that is enforced and did not pass; Detail says what was read, either way.
type Finding struct {
	Check    Check
	Pass     bool
	Enforced bool
	Detail   string
}

// Host is the machine to probe: Root is where its /proc and /sys are
// found, and empty for the machine this process runs on.
type Host struct {
	Root string
	// Device replaces the package's Device in tests.
	Device func(dir string) (string, error)
}

func (h Host) path(name string) string { return filepath.Join(h.Root, name) }

func (h Host) read(name string) (string, error) {
	b, err := os.ReadFile(h.path(name))
	return strings.TrimSpace(string(b)), err
}

// Probe runs every check and returns one finding for each, in a fixed
// order. It changes nothing on the machine. A setting that cannot be read
// does not pass.
func (h Host) Probe(p Policy) []Finding {
	checks := []struct {
		check Check
		run   func() (bool, string)
	}{
		{Hyperthreading, h.hyperthreading},
		{NestedVirtualization, h.nested},
		{PageMerging, h.pageMerging},
		{Swap, h.swap},
		{Mitigations, h.mitigations},
		{Microcode, func() (bool, string) { return h.microcode(p.MinMicrocode) }},
		{DiskEncryption, func() (bool, string) { return h.diskEncryption(p.DataDir) }},
	}
	findings := make([]Finding, 0, len(checks))
	for _, c := range checks {
		pass, detail := c.run()
		findings = append(findings, Finding{Check: c.check, Pass: pass, Enforced: p.Profile.enforces(), Detail: detail})
	}
	return findings
}

// Refused is why a machine starts no session VM: the enforced findings
// that did not pass.
type Refused struct {
	Failed []Finding
}

func (r *Refused) Error() string {
	failed := make([]string, len(r.Failed))
	for i, f := range r.Failed {
		failed[i] = string(f.Check) + ": " + f.Detail
	}
	return "this machine starts no session VM: " + strings.Join(failed, "; ")
}

// Checks are the checks that refused the machine, in Probe's order.
func (r *Refused) Checks() []Check {
	checks := make([]Check, len(r.Failed))
	for i, f := range r.Failed {
		checks[i] = f.Check
	}
	return checks
}

// Refusal is nil when no enforced finding failed, and otherwise a *Refused
// that names every one that did.
func Refusal(findings []Finding) error {
	var failed []Finding
	for _, f := range findings {
		if f.Enforced && !f.Pass {
			failed = append(failed, f)
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return &Refused{Failed: failed}
}

const smtActive = "/sys/devices/system/cpu/smt/active"

func (h Host) hyperthreading() (bool, string) {
	v, err := h.read(smtActive)
	switch {
	case err != nil:
		return false, fmt.Sprintf("cannot tell whether hyperthreading is on: %v", err)
	case v == "0":
		return true, "hyperthreading is off"
	}
	return false, fmt.Sprintf("hyperthreading is on (%s reads %s) and must be off", smtActive, v)
}

func (h Host) nested() (bool, string) {
	loaded := false
	for _, module := range []string{"kvm_intel", "kvm_amd"} {
		name := "/sys/module/" + module + "/parameters/nested"
		v, err := h.read(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, fmt.Sprintf("cannot tell whether nested virtualization is on: %v", err)
		}
		loaded = true
		if v != "0" && v != "N" {
			return false, fmt.Sprintf("nested virtualization is on (%s reads %s) and must be off", name, v)
		}
	}
	if !loaded {
		return true, "neither kvm_intel nor kvm_amd is loaded"
	}
	return true, "nested virtualization is off"
}

const ksmRun = "/sys/kernel/mm/ksm/run"

func (h Host) pageMerging() (bool, string) {
	v, err := h.read(ksmRun)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return true, "this kernel has no page merging"
	case err != nil:
		return false, fmt.Sprintf("cannot tell whether page merging is on: %v", err)
	case v == "0" || v == "2":
		return true, "page merging is off"
	}
	return false, fmt.Sprintf("page merging is on (%s reads %s) and must be off", ksmRun, v)
}

func (h Host) swap() (bool, string) {
	v, err := h.read("/proc/swaps")
	if err != nil {
		return false, fmt.Sprintf("cannot tell whether swap is on: %v", err)
	}
	var devices []string
	for i, line := range strings.Split(v, "\n") {
		// The first line names the columns.
		if fields := strings.Fields(line); i > 0 && len(fields) > 0 {
			devices = append(devices, fields[0])
		}
	}
	if len(devices) == 0 {
		return true, "swap is off"
	}
	return false, fmt.Sprintf("swap is on (%s) and must be off", strings.Join(devices, ", "))
}

// mitigationSwitches are the kernel command-line options that turn a CPU
// mitigation off or down. An option=value entry matches that exact value.
var mitigationSwitches = map[string]bool{
	"mitigations=off":                   true,
	"nopti":                             true,
	"pti=off":                           true,
	"nospectre_v1":                      true,
	"nospectre_v2":                      true,
	"spectre_v2=off":                    true,
	"spectre_v2_user=off":               true,
	"spectre_bhi=off":                   true,
	"nospec_store_bypass_disable":       true,
	"spec_store_bypass_disable=off":     true,
	"l1tf=off":                          true,
	"mds=off":                           true,
	"tsx_async_abort=off":               true,
	"mmio_stale_data=off":               true,
	"retbleed=off":                      true,
	"srbds=off":                         true,
	"spec_rstack_overflow=off":          true,
	"gather_data_sampling=off":          true,
	"reg_file_data_sampling=off":        true,
	"indirect_target_selection=off":     true,
	"kvm-intel.vmentry_l1d_flush=never": true,
	"kvm_intel.vmentry_l1d_flush=never": true,
	"kvm.nx_huge_pages=off":             true,
}

func (h Host) mitigations() (bool, string) {
	v, err := h.read("/proc/cmdline")
	if err != nil {
		return false, fmt.Sprintf("cannot tell whether the kernel's mitigations are at their defaults: %v", err)
	}
	var off []string
	for _, option := range strings.Fields(v) {
		if mitigationSwitches[option] {
			off = append(off, option)
		}
	}
	if len(off) == 0 {
		return true, "the kernel command line turns no mitigation off"
	}
	return false, fmt.Sprintf("the kernel command line turns mitigations off (%s) and must turn none off", strings.Join(off, " "))
}

// CPUKey is how Policy.MinMicrocode names a CPU model.
func CPUKey(vendor string, family, model, stepping int) string {
	return fmt.Sprintf("%s-%d-%d-%d", vendor, family, model, stepping)
}

func (h Host) microcode(minimum map[string]uint32) (bool, string) {
	v, err := h.read("/proc/cpuinfo")
	if err != nil {
		return false, fmt.Sprintf("cannot read the CPU's microcode revision: %v", err)
	}
	var key string
	var lowest uint32
	found := false
	for _, block := range strings.Split(v, "\n\n") {
		field := map[string]string{}
		for _, line := range strings.Split(block, "\n") {
			if name, value, ok := strings.Cut(line, ":"); ok {
				field[strings.TrimSpace(name)] = strings.TrimSpace(value)
			}
		}
		if _, processor := field["processor"]; !processor {
			continue
		}
		if field["microcode"] == "" {
			return false, fmt.Sprintf("cannot read the microcode revision of processor %s: /proc/cpuinfo names none", field["processor"])
		}
		rev, err := strconv.ParseUint(field["microcode"], 0, 32)
		if err != nil {
			return false, fmt.Sprintf("cannot read the CPU's microcode revision %q: %v", field["microcode"], err)
		}
		family, _ := strconv.Atoi(field["cpu family"])
		model, _ := strconv.Atoi(field["model"])
		stepping, _ := strconv.Atoi(field["stepping"])
		if k := CPUKey(field["vendor_id"], family, model, stepping); !found {
			key, lowest, found = k, uint32(rev), true
		} else if k != key {
			return false, fmt.Sprintf("this machine has two CPU models, %s and %s, and must have one", key, k)
		} else if uint32(rev) < lowest {
			lowest = uint32(rev)
		}
	}
	if !found {
		return false, "cannot read the CPU's microcode revision: /proc/cpuinfo names none"
	}
	want, listed := minimum[key]
	switch {
	case !listed:
		return false, fmt.Sprintf("CPU %s has microcode %#x and must be in the list of microcode minimums, which does not name it", key, lowest)
	case lowest < want:
		return false, fmt.Sprintf("CPU %s has microcode %#x, below the minimum of %#x", key, lowest, want)
	}
	return true, fmt.Sprintf("CPU %s has microcode %#x, minimum %#x", key, lowest, want)
}

// Device is the major:minor of the block device that holds dir, as the
// kernel resolves it: through every symbolic link on the way.
func Device(dir string) (string, error) {
	var st unix.Stat_t
	if err := unix.Stat(dir, &st); err != nil {
		return "", fmt.Errorf("stat %s: %w", dir, err)
	}
	return fmt.Sprintf("%d:%d", unix.Major(st.Dev), unix.Minor(st.Dev)), nil
}

func (h Host) diskEncryption(dataDir string) (bool, string) {
	if dataDir == "" {
		return false, "no data directory to check"
	}
	device := h.Device
	if device == nil {
		device = Device
	}
	dev, err := device(dataDir)
	if err != nil {
		return false, fmt.Sprintf("cannot tell whether %s is encrypted: %v", dataDir, err)
	}
	plain, err := h.unencrypted(dev, 0)
	switch {
	case err != nil:
		return false, fmt.Sprintf("cannot tell whether %s is encrypted: %v", dataDir, err)
	case plain != "":
		return false, fmt.Sprintf("%s is on block device %s, which reaches block device %s with no dm-crypt device above it, and must be encrypted", dataDir, dev, plain)
	}
	return true, fmt.Sprintf("%s is on block device %s, which sits on dm-crypt devices only", dataDir, dev)
}

// maxDeviceDepth bounds the walk down a stack of block devices.
const maxDeviceDepth = 16

// encrypting are the prefixes of the device-mapper UUIDs that cryptsetup
// gives a dm-crypt device. Its other CRYPT- devices, dm-integrity and
// dm-verity among them, do not encrypt: they and a type not named here
// are walked through as any other layer.
var encrypting = []string{"CRYPT-LUKS1-", "CRYPT-LUKS2-", "CRYPT-PLAIN-"}

// unencrypted walks down from the block device dev and returns the first
// device it reaches without passing a dm-crypt device, or "" when every
// path down passes one.
func (h Host) unencrypted(dev string, depth int) (string, error) {
	if depth > maxDeviceDepth {
		return "", fmt.Errorf("block device %s is stacked more than %d deep", dev, maxDeviceDepth)
	}
	base := "/sys/dev/block/" + dev
	if _, err := os.Stat(h.path(base)); err != nil {
		return "", fmt.Errorf("block device %s: %w", dev, err)
	}
	uuid, err := h.read(base + "/dm/uuid")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if slices.ContainsFunc(encrypting, func(prefix string) bool { return strings.HasPrefix(uuid, prefix) }) {
		return "", nil
	}
	slaves, err := os.ReadDir(h.path(base + "/slaves"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if len(slaves) == 0 {
		return dev, nil
	}
	for _, s := range slaves {
		below, err := h.read("/sys/class/block/" + s.Name() + "/dev")
		if err != nil {
			return "", fmt.Errorf("block device %s under %s: %w", s.Name(), dev, err)
		}
		if plain, err := h.unencrypted(below, depth+1); err != nil || plain != "" {
			return plain, err
		}
	}
	return "", nil
}
