package vm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// share is one host path the monitor binds into the VM's virtio-fs share
// directory, at share/<index>.
type share = home.Share

// firstSocketPort leaves 1024 to the helper's own API.
const firstSocketPort = 1025

type plan struct {
	// shares go over virtio-fs: only the checkouts, until they move onto
	// the VM's own disk.
	shares []share
	// home is every other host path, served by the file service.
	home      []home.Share
	mounts    []guest.Mount
	sockets   []guest.Socket
	loopbacks []guest.Loopback
	// links maps each vsock.sock_<port> to the host socket Cloud Hypervisor
	// connects to for that port.
	links map[string]string
	// remoteHome is the socket that reaches the file service of another
	// machine, which serves remoteShares shares in place of home.
	remoteHome   string
	remoteShares int
}

// planMounts reads the host once per boot. Checkouts go over virtio-fs;
// scratch space and caches live on the VM's own disks; the server binary
// is the helper's own; every other host path goes through the file
// service, so it survives a save and restore. A unix socket cannot cross
// either, so sockets at the top of a shared directory are forwarded, and a
// directory holding nothing but sockets is not shared at all: the helper
// makes it on the guest's /run. Only a directory only root can write is
// trusted: Cloud Hypervisor connects by path with CAP_DAC_OVERRIDE, so a
// socket a guest could replace with a symlink would reach any host socket.
func planMounts(checkouts, mounts []runtime.Mount, nestedDocker bool, dir string, trusted func(dir string) bool) (plan, error) {
	p := plan{links: map[string]string{}}
	vsock := filepath.Join(dir, vsockSocket)
	forward := func(host, target string) {
		port := firstSocketPort + len(p.sockets)
		p.sockets = append(p.sockets, guest.Socket{Port: uint32(port), Path: target})
		p.links[vsock+"_"+strconv.Itoa(port)] = host
	}
	for _, m := range checkouts {
		p.mounts = append(p.mounts, guest.Mount{Volume: guest.VolumeShare, Source: strconv.Itoa(len(p.shares)), Target: m.ContainerPath, ReadOnly: m.ReadOnly})
		p.shares = append(p.shares, share{Source: m.HostPath, Subpath: m.Subpath, ReadOnly: m.ReadOnly})
	}
	for _, m := range mounts {
		switch m.Kind {
		case runtime.MountScratch:
			p.mounts = append(p.mounts, guest.Mount{Volume: guest.VolumeData, Source: strings.TrimPrefix(m.ContainerPath, "/"), Target: m.ContainerPath})
			continue
		case runtime.MountCache:
			p.mounts = append(p.mounts, guest.Mount{Volume: guest.VolumeCache, Source: ".", Target: m.ContainerPath})
			continue
		case runtime.MountState:
			p.mounts = append(p.mounts, guest.Mount{Volume: guest.VolumeState, Source: m.Subpath, Target: m.ContainerPath})
			continue
		case runtime.MountSeed:
			if err := p.seed(m.ContainerPath); err != nil {
				return plan{}, err
			}
			continue
		case runtime.MountRootFile:
			continue
		case runtime.MountServerBinary:
			p.mounts = append(p.mounts, guest.Mount{Volume: guest.VolumeHelper, Source: ".", Target: m.ContainerPath, ReadOnly: true})
			continue
		case runtime.MountRemoteHome, runtime.MountRemoteOverlay, runtime.MountRemotePinned:
			info, err := os.Stat(m.HostPath)
			switch {
			case err != nil:
				return plan{}, fmt.Errorf("vm runtime: the socket of the home at %s: %w", m.ContainerPath, err)
			case info.Mode()&fs.ModeSocket == 0 || !trusted(filepath.Dir(m.HostPath)):
				return plan{}, fmt.Errorf("vm runtime: the home at %s is not reached by a socket in a directory only root writes", m.ContainerPath)
			case p.remoteHome != "" && p.remoteHome != m.HostPath:
				return plan{}, fmt.Errorf("vm runtime: the home at %s is served by a second file service", m.ContainerPath)
			}
			p.mounts = append(p.mounts, guest.Mount{
				Volume: guest.VolumeHome, Source: strconv.Itoa(p.remoteShares), Target: m.ContainerPath, ReadOnly: m.ReadOnly,
				Overlay: m.Kind == runtime.MountRemoteOverlay, Pinned: m.Kind == runtime.MountRemotePinned,
			})
			p.remoteHome, p.remoteShares = m.HostPath, p.remoteShares+1
			continue
		}
		f, err := forwardedOf(m, trusted)
		if err != nil {
			return plan{}, err
		}
		for i, host := range f.hosts {
			forward(host, f.targets[i])
		}
		if f.dir && m.Port != 0 {
			if len(f.hosts) != 1 {
				return plan{}, fmt.Errorf("vm runtime: mount %s with a loopback port holds %d sockets, not one", m.HostPath, len(f.hosts))
			}
			p.loopbacks = append(p.loopbacks, guest.Loopback{Port: m.Port, Path: f.targets[0]})
		}
		if f.whole {
			continue
		}
		overlay := m.Overlay != ""
		pinned := m.Kind == runtime.MountPinned && m.Subpath != "" && !m.ReadOnly && !overlay
		p.mounts = append(p.mounts, guest.Mount{Volume: guest.VolumeHome, Source: strconv.Itoa(len(p.home)), Target: m.ContainerPath, ReadOnly: m.ReadOnly, Overlay: overlay, Pinned: pinned})
		p.home = append(p.home, home.Share{Source: m.HostPath, Subpath: m.Subpath, ReadOnly: m.ReadOnly || overlay, NoSymlinks: m.NoSymlinks, Hidden: m.Hidden})
	}
	switch {
	case p.remoteHome != "" && len(p.home) > 0:
		return plan{}, errors.New("vm runtime: a VM's home is served by this machine or by another, not by both")
	case p.remoteHome != "":
		p.links[vsock+"_"+strconv.Itoa(home.Port)] = p.remoteHome
	case len(p.home) > 0:
		p.links[vsock+"_"+strconv.Itoa(home.Port)] = filepath.Join(dir, homeSocket)
	}
	if nestedDocker {
		p.mounts = append(p.mounts, guest.Mount{Volume: guest.VolumeData, Source: "docker", Target: "/var/lib/docker"})
	}
	return p, nil
}

// forwarded is the unix sockets of one mount that are forwarded, each
// host path with where the VM sees it.
type forwarded struct {
	hosts, targets []string
	// dir is a mount that is a trusted directory.
	dir bool
	// whole is a mount with nothing left to share.
	whole bool
}

func forwardedOf(m runtime.Mount, trusted func(dir string) bool) (forwarded, error) {
	if m.Subpath != "" {
		return forwarded{}, nil
	}
	info, err := os.Stat(m.HostPath)
	if err != nil {
		return forwarded{}, fmt.Errorf("vm runtime: mount %s at %s: %w", m.HostPath, m.ContainerPath, err)
	}
	if info.Mode()&fs.ModeSocket != 0 && trusted(filepath.Dir(m.HostPath)) {
		return forwarded{hosts: []string{m.HostPath}, targets: []string{m.ContainerPath}, whole: true}, nil
	}
	if !info.IsDir() || !trusted(m.HostPath) {
		return forwarded{}, nil
	}
	sockets, others, err := topSockets(m.HostPath)
	if err != nil {
		return forwarded{}, err
	}
	f := forwarded{dir: true, whole: len(sockets) > 0 && !others}
	for _, name := range sockets {
		f.hosts = append(f.hosts, filepath.Join(m.HostPath, name))
		f.targets = append(f.targets, filepath.Join(m.ContainerPath, name))
	}
	return f, nil
}

func rootOnly(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0 && info.Mode().Perm()&0o022 == 0
}

func topSockets(dir string) (sockets []string, others bool, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false, fmt.Errorf("vm runtime: read mount %s: %w", dir, err)
	}
	for _, entry := range entries {
		if entry.Type()&fs.ModeSocket != 0 {
			sockets = append(sockets, entry.Name())
		} else {
			others = true
		}
	}
	return sockets, others, nil
}

func linkSockets(dir string, links map[string]string) error {
	old, err := filepath.Glob(filepath.Join(dir, vsockSocket+"_*"))
	if err != nil {
		return err
	}
	for _, path := range old {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("vm runtime: remove socket link: %w", err)
		}
	}
	for link, target := range links {
		if err := os.Symlink(target, link); err != nil {
			return fmt.Errorf("vm runtime: link socket %s: %w", target, err)
		}
	}
	return nil
}

// seed has the state mount nearest above file, planned before it, copy
// file in at every boot.
func (p *plan) seed(file string) error {
	for i := len(p.mounts) - 1; i >= 0; i-- {
		m := &p.mounts[i]
		if m.Volume != guest.VolumeState {
			continue
		}
		if rel, ok := strings.CutPrefix(file, m.Target+"/"); ok {
			m.Seed = append(m.Seed, rel)
			return nil
		}
	}
	return fmt.Errorf("vm runtime: no state mount covers the seed %s", file)
}
