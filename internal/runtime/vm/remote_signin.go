package vm

import (
	"bytes"
	"errors"
	"fmt"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// SignInHosts is a Hosts whose machines also run sign-ins, whose VMs it
// makes and removes by itself.
type SignInHosts interface {
	// OnSignIns gives it what has the runtime reach the VM of the sign-in
	// called name, which host runs at generation, by the ID it answers,
	// and what has the runtime forget that VM once it is gone.
	OnSignIns(reach func(name string, host domain.HostID, generation int64) runtime.ID, forget func(name string))
}

// SignInSpec is the spec another machine takes for the VM of a sign-in,
// and the files of its home, which this server serves. It names no path
// of this server. A sign-in has a home and the managed settings file,
// which its machine gives it by itself, and is refused with anything else.
func SignInSpec(spec runtime.Spec) (*hostpb.HostSpec, *home.Config, error) {
	return signInSpec(spec, rootOnly)
}

func signInSpec(spec runtime.Spec, trusted func(dir string) bool) (*hostpb.HostSpec, *home.Config, error) {
	plain := spec
	plain.Mounts = nil
	hs, err := hostSpec(plain)
	if err != nil {
		return nil, nil, err
	}
	files := &home.Config{}
	if _, err = fmt.Sscanf(spec.User, "%d:%d", &files.UID, &files.GID); err != nil || spec.User != fmt.Sprintf("%d:%d", files.UID, files.GID) {
		return nil, nil, errors.New("vm runtime: the user of a sign-in on another machine is a numeric uid:gid")
	}
	settings := false
	for _, mount := range spec.Mounts {
		switch mount.Kind {
		case "", runtime.MountPinned:
		case runtime.MountRootFile:
			data, readErr := os.ReadFile(mount.HostPath)
			if readErr != nil {
				return nil, nil, fmt.Errorf("vm runtime: read the file a sign-in gets at %s: %w", mount.ContainerPath, readErr)
			}
			if settings || mount.ContainerPath != runtime.SessionSettingsTarget || !bytes.Equal(data, runtime.SessionSettings()) {
				return nil, nil, fmt.Errorf("vm runtime: a sign-in on another machine gets no file written as root at %s", mount.ContainerPath)
			}
			settings = true
			continue
		default:
			return nil, nil, fmt.Errorf("vm runtime: a sign-in on another machine gets nothing of kind %q at %s", mount.Kind, mount.ContainerPath)
		}
		f, forwardErr := forwardedOf(mount, trusted)
		if forwardErr != nil {
			return nil, nil, forwardErr
		}
		if len(f.hosts) > 0 || mount.Port != 0 {
			return nil, nil, fmt.Errorf("vm runtime: a sign-in on another machine gets no socket at %s", mount.ContainerPath)
		}
		share, file := homeShare(mount)
		hs.Home, files.Shares = append(hs.Home, share), append(files.Shares, file)
	}
	if !settings || len(files.Shares) == 0 {
		return nil, nil, errors.New("vm runtime: a sign-in on another machine has a home and the managed settings file")
	}
	return hs, files, nil
}

// homeShare is mount as a part of the home its machine is told of, and as
// the file service here serves it. As planMounts has them: an overlaid
// share is served read-only, and only a writable file of its own is
// pinned.
func homeShare(mount runtime.Mount) (*hostpb.HomeShare, home.Share) {
	overlay := mount.Overlay != ""
	pinned := mount.Kind == runtime.MountPinned && mount.Subpath != "" && !mount.ReadOnly && !overlay
	return &hostpb.HomeShare{Target: mount.ContainerPath, ReadOnly: mount.ReadOnly, Overlay: overlay, Pinned: pinned},
		home.Share{Source: mount.HostPath, Subpath: mount.Subpath, ReadOnly: mount.ReadOnly || overlay, NoSymlinks: mount.NoSymlinks, Hidden: mount.Hidden}
}

// reachSignIn has every later call on the answered ID go to the VM of the
// sign-in called name on host.
func (m *remote) reachSignIn(name string, host domain.HostID, generation int64) runtime.ID {
	m.moved(name, host, generation)
	return runtime.ID(idPrefix + name)
}
