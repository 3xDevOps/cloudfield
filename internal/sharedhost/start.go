// Package sharedhost holds what a machine checks and sets before it runs
// the VMs of more than one team: the conditions of a VM start, the
// confinement of a VM's unit, the firewall of its taps, and where a
// team's staged content lives.
//
// Each check takes what the caller found and says whether it may go on.
// None reads the machine itself.
package sharedhost

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

// Profile says what a machine is for, and so how strict it is.
type Profile string

const (
	// Own is a self-hosted machine: one team, its own operator. A failed
	// check is a warning.
	Own Profile = "own"
	// Shared is a machine that may hold several teams.
	Shared Profile = "shared"
	// Control is a machine that holds teams' lasting data.
	Control Profile = "control"
)

// The host checks a strict profile needs before any VM starts.
const (
	CheckHyperthreading = "hyperthreading"
	CheckNestedVirt     = "nested-virtualization"
	CheckPageMerging    = "page-merging"
	CheckSwap           = "swap"
	CheckMitigations    = "mitigations"
	CheckMicrocode      = "microcode"
	CheckArrayEncrypted = "array-encrypted"
)

var hostChecks = []string{
	CheckHyperthreading, CheckNestedVirt, CheckPageMerging, CheckSwap,
	CheckMitigations, CheckMicrocode, CheckArrayEncrypted,
}

// HostCheck is the outcome of one check of the machine. Detail says what
// was found when it failed.
type HostCheck struct {
	Name   string
	OK     bool
	Detail string
}

// The devices a VM may have. Anything else widens what a guest can reach
// of the hypervisor.
const (
	DeviceDisk    = "disk"
	DeviceNet     = "net"
	DeviceShare   = "fs"
	DeviceBalloon = "balloon"
	DeviceVsock   = "vsock"
	DeviceSerial  = "serial"
)

var devices = []string{DeviceDisk, DeviceNet, DeviceShare, DeviceBalloon, DeviceVsock, DeviceSerial}

// Launch is what one VM is about to be started with.
type Launch struct {
	// Devices names the kind of each device, a kind once.
	Devices []string
	Disks   []vmimage.Disk
	// Dir is the VM's own directory: its disks are files in it.
	Dir string
	// BaseDirs hold the machine's read-only base disks, the only files a
	// VM's disk may read through.
	BaseDirs []string
}

// StartVM decides whether a VM may start. On Shared and Control it is an
// error that names every item that failed: a host check that failed or
// was not made, a device outside the fixed list, a disk whose format is
// not stated, or one that reads through anything but a base disk. On Own
// the same items come back as warnings and the VM starts.
func StartVM(profile Profile, host []HostCheck, l Launch) (warnings []string, err error) {
	if !slices.Contains([]Profile{Own, Shared, Control}, profile) {
		return nil, fmt.Errorf("shared host: no profile %q", profile)
	}
	failed := slices.Concat(hostFailures(host), l.failures())
	if len(failed) == 0 || profile == Own {
		return failed, nil
	}
	return nil, fmt.Errorf("shared host: profile %s starts no VM: %s", profile, strings.Join(failed, "; "))
}

func hostFailures(host []HostCheck) []string {
	var failed []string
	for _, name := range hostChecks {
		i := slices.IndexFunc(host, func(c HostCheck) bool { return c.Name == name })
		switch {
		case i < 0:
			failed = append(failed, name+": not checked")
		case !host[i].OK:
			failed = append(failed, name+": "+host[i].Detail)
		}
	}
	return failed
}

func (l Launch) failures() []string {
	var failed []string
	for _, d := range l.Devices {
		if !slices.Contains(devices, d) {
			failed = append(failed, fmt.Sprintf("device %q is not one a VM may have", d))
		}
	}
	for _, d := range l.Disks {
		if err := l.checkDisk(d); err != nil {
			failed = append(failed, err.Error())
		}
	}
	return failed
}

func (l Launch) checkDisk(d vmimage.Disk) error {
	if !within(d.Path, l.Dir) {
		return fmt.Errorf("disk %s is outside the VM's directory", d.Path)
	}
	switch d.Format {
	case vmimage.FormatRaw:
		if d.Backing != "" {
			return fmt.Errorf("raw disk %s names a backing file", d.Path)
		}
	case vmimage.FormatQcow2:
		if d.Backing != "" && !slices.ContainsFunc(l.BaseDirs, func(dir string) bool { return within(d.Backing, dir) }) {
			return fmt.Errorf("disk %s reads through %s, which is not a base disk", d.Path, d.Backing)
		}
	default:
		return fmt.Errorf("disk %s has no stated format (%q)", d.Path, d.Format)
	}
	return nil
}

// within reports whether path is a clean absolute path strictly below dir.
func within(path, dir string) bool {
	if dir == "" || !filepath.IsAbs(path) || !filepath.IsAbs(dir) || filepath.Clean(path) != path {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), path)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

// outsideCaps are the capabilities with which a process acts on more than
// its own files and sockets.
var outsideCaps = []string{
	"CAP_NET_ADMIN", "CAP_NET_RAW", "CAP_SYS_ADMIN", "CAP_SYS_PTRACE", "CAP_SYS_MODULE",
	"CAP_SYS_RAWIO", "CAP_SYS_BOOT", "CAP_DAC_OVERRIDE", "CAP_DAC_READ_SEARCH",
	"CAP_FOWNER", "CAP_BPF", "CAP_PERFMON", "CAP_MKNOD", "CAP_SETFCAP",
}

// CheckUnit decides whether a VM's unit confines its hypervisor to that
// VM. uid is the user its processes run as and uidsInUse the users of the
// other VMs' units; properties are the unit's systemd properties. It
// wants a user of its own, no privilege gained by exec, a system call
// filter, no device but those allowed, dataDir hidden, and no capability
// that acts outside the VM. The error names every item that is missing or
// too wide.
func CheckUnit(properties []string, dataDir string, uid uint32, uidsInUse []uint32) error {
	values := make(map[string][]string)
	for _, p := range properties {
		name, value, _ := strings.Cut(p, "=")
		values[name] = append(values[name], value)
	}
	last := func(name string) string {
		if v := values[name]; len(v) > 0 {
			return v[len(v)-1]
		}
		return ""
	}
	var failed []string
	switch {
	case uid == 0:
		failed = append(failed, "the unit runs as root")
	case slices.Contains(uidsInUse, uid):
		failed = append(failed, fmt.Sprintf("user %d runs another VM", uid))
	}
	if last("NoNewPrivileges") != "yes" {
		failed = append(failed, "NoNewPrivileges is not yes")
	}
	if last("SystemCallFilter") == "" {
		failed = append(failed, "SystemCallFilter is not set")
	}
	if last("DevicePolicy") != "closed" {
		failed = append(failed, "DevicePolicy is not closed")
	}
	if !slices.Contains(values["TemporaryFileSystem"], dataDir+":ro") {
		failed = append(failed, "TemporaryFileSystem does not hide "+dataDir)
	}
	if v, set := values["AmbientCapabilities"]; set && strings.TrimSpace(strings.Join(v, "")) != "" {
		failed = append(failed, "AmbientCapabilities is set")
	}
	bounding, set := values["CapabilityBoundingSet"]
	switch caps := strings.Fields(strings.Join(bounding, " ")); {
	case !set:
		failed = append(failed, "CapabilityBoundingSet is not set")
	case slices.ContainsFunc(caps, func(c string) bool { return strings.HasPrefix(c, "~") }):
		failed = append(failed, "CapabilityBoundingSet is a deny list")
	default:
		for _, c := range caps {
			if slices.Contains(outsideCaps, c) {
				failed = append(failed, "CapabilityBoundingSet holds "+c)
			}
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return errors.New("shared host: the VM's unit is not confined: " + strings.Join(failed, "; "))
}
