// Package hostprobe reads the settings of a machine that decide whether it
// may run session VMs: simultaneous multithreading, nested virtualization,
// page merging, swap, the kernel's mitigations, the CPU's microcode and the
// encryption under the data directory. A worker probes itself before it
// reports ready and before it starts a VM. docs/machines.md lists what each
// profile refuses.
package hostprobe

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Profile says which checks refuse a machine.
type Profile string

const (
	// ProfileShared is a machine that runs the session VMs of more than one
	// server, and ProfileControl one that holds servers' lasting data: both
	// refuse on every check.
	ProfileShared  Profile = "shared"
	ProfileControl Profile = "control"
	// ProfileCell is a machine of one server run by someone else: it
	// refuses on nested virtualization, page merging and swap.
	ProfileCell Profile = "cell"
	// ProfileOwn is a machine its owner runs for themselves: no check
	// refuses it.
	ProfileOwn Profile = "own"
)

// ParseProfile returns the profile named s.
func ParseProfile(s string) (Profile, error) {
	switch p := Profile(s); p {
	case ProfileShared, ProfileControl, ProfileCell, ProfileOwn:
		return p, nil
	}
	return "", fmt.Errorf("unknown host profile %q: want shared, control, cell or own", s)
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

func (p Profile) enforces(c Check) bool {
	switch p {
	case ProfileShared, ProfileControl:
		return true
	case ProfileCell:
		return c == NestedVirtualization || c == PageMerging || c == Swap
	}
	return false
}

// Policy is what a machine is held to.
type Policy struct {
	Profile Profile
	// DataDir is the directory whose filesystem must sit on encrypted
	// block devices.
	DataDir string
	// MinMicrocode is the lowest microcode revision allowed for each CPU,
	// keyed as CPUKey writes it. With an empty table no revision is
	// required; with any entry, a CPU the table does not name fails.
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
		enforced := p.Profile.enforces(c.check)
		if c.check == Microcode && len(p.MinMicrocode) == 0 {
			enforced = false
		}
		findings = append(findings, Finding{Check: c.check, Pass: pass, Enforced: enforced, Detail: detail})
	}
	return findings
}

// Refusal is nil when no enforced finding failed, and otherwise one error
// that names every one that did.
func Refusal(findings []Finding) error {
	var failed []string
	for _, f := range findings {
		if f.Enforced && !f.Pass {
			failed = append(failed, string(f.Check)+": "+f.Detail)
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return errors.New("this machine starts no session VM: " + strings.Join(failed, "; "))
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
	return false, fmt.Sprintf("hyperthreading is on: %s reads %s; turn it off in the firmware or boot with nosmt", smtActive, v)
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
			return false, fmt.Sprintf("nested virtualization is on: %s reads %s; load %s with nested=0", name, v, module)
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
	return false, fmt.Sprintf("page merging is on: %s reads %s; write 2 to it", ksmRun, v)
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
	return false, fmt.Sprintf("swap is on: %s; run swapoff -a and remove it from /etc/fstab", strings.Join(devices, ", "))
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
	return false, fmt.Sprintf("the kernel command line turns mitigations off: %s; remove it and reboot", strings.Join(off, " "))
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
		if field["microcode"] == "" {
			continue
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
			return false, fmt.Sprintf("this machine has two CPU models, %s and %s", key, k)
		} else if uint32(rev) < lowest {
			lowest = uint32(rev)
		}
	}
	if !found {
		return false, "cannot read the CPU's microcode revision: /proc/cpuinfo names none"
	}
	if len(minimum) == 0 {
		return true, fmt.Sprintf("CPU %s has microcode %#x; no minimum is set", key, lowest)
	}
	want, listed := minimum[key]
	switch {
	case !listed:
		return false, fmt.Sprintf("CPU %s is not in the list of microcode minimums", key)
	case lowest < want:
		return false, fmt.Sprintf("CPU %s has microcode %#x and the minimum is %#x; update the microcode package and reboot", key, lowest, want)
	}
	return true, fmt.Sprintf("CPU %s has microcode %#x, minimum %#x", key, lowest, want)
}

func (h Host) diskEncryption(dataDir string) (bool, string) {
	if dataDir == "" {
		return false, "no data directory to check"
	}
	dir, err := filepath.Abs(dataDir)
	if err != nil {
		return false, fmt.Sprintf("cannot tell whether %s is encrypted: %v", dataDir, err)
	}
	dev, mount, err := h.mountDevice(dir)
	if err != nil {
		return false, fmt.Sprintf("cannot tell whether %s is encrypted: %v", dir, err)
	}
	plain, err := h.unencrypted(dev, 0)
	switch {
	case err != nil:
		return false, fmt.Sprintf("cannot tell whether %s is encrypted: %v", dir, err)
	case plain != "":
		return false, fmt.Sprintf("%s is not encrypted: the filesystem at %s reaches block device %s with no dm-crypt device above it", dir, mount, plain)
	}
	return true, fmt.Sprintf("the filesystem at %s sits on dm-crypt devices only", mount)
}

// mountDevice returns the major:minor of the filesystem that holds dir and
// where it is mounted.
func (h Host) mountDevice(dir string) (dev, mount string, err error) {
	v, err := h.read("/proc/self/mountinfo")
	if err != nil {
		return "", "", err
	}
	for _, line := range strings.Split(v, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		point := unescapeMount(fields[4])
		inside := dir == point || point == "/" || strings.HasPrefix(dir, point+"/")
		// A later mount at the same point covers the earlier one.
		if inside && len(point) >= len(mount) {
			dev, mount = fields[2], point
		}
	}
	if mount == "" {
		return "", "", fmt.Errorf("no mount holds %s", dir)
	}
	return dev, mount, nil
}

// unescapeMount undoes the octal escapes mountinfo writes for space, tab,
// newline and backslash.
func unescapeMount(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// maxDeviceDepth bounds the walk down a stack of block devices.
const maxDeviceDepth = 16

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
	if strings.HasPrefix(uuid, "CRYPT-") {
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
