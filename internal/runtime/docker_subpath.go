package runtime

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
)

// checkSubpathMounts confirms the container sees each subpath mount's own
// file or directory at its target, by mount point and inode, never content.
// A mount the engine or container runtime leaves out, or that was detached,
// shows the container whatever the parent mount holds there instead: for a
// shared account's login, the launcher's own.
func (d *Docker) checkSubpathMounts(ctx context.Context, id ID, mounts []mount.Mount, namedCodex bool) error {
	for _, m := range mounts {
		if m.Type != mount.TypeVolume || m.VolumeOptions == nil || m.VolumeOptions.Subpath == "" || m.VolumeOptions.DriverConfig == nil {
			continue
		}
		base, sub := m.VolumeOptions.DriverConfig.Options["device"], m.VolumeOptions.Subpath
		want, err := subpathInode(base, sub)
		if err != nil {
			return fmt.Errorf("runtime: check the mount at %s: %w", m.Target, err)
		}
		code, output, cut, err := d.execCombined(ctx, id, []string{"/bin/sh", "-c", mountCheckScript, "cloudfield-mount-check", m.Target}, "", "0:0")
		if err != nil {
			return fmt.Errorf("runtime: check the mount at %s: %w", m.Target, err)
		}
		lines := strings.Split(strings.TrimSpace(output), "\n")
		fields := strings.Fields(lines[0])
		if namedCodex {
			if code == 1 {
				return fmt.Errorf("runtime: cannot inspect the mount at %s with ls (exit 1)", m.Target)
			}
			if code != 0 {
				return fmt.Errorf("runtime: check the mount at %s: exit %d", m.Target, code)
			}
			if cut || len(lines) != 2 || len(fields) == 0 {
				return fmt.Errorf("runtime: invalid mount check output at %s", m.Target)
			}
			if _, err = strconv.ParseUint(fields[0], 10, 64); err != nil {
				return fmt.Errorf("runtime: invalid mount inode at %s", m.Target)
			}
		} else if code != 0 || len(lines) != 2 || len(fields) == 0 {
			return fmt.Errorf("runtime: check the mount at %s: exit %d: %s", m.Target, code, strings.TrimSpace(output))
		}
		if lines[1] != "mounted" {
			return fmt.Errorf("runtime: %s is not a mount point in the container; %s", m.Target, d.mountListed(ctx, id, m.Target))
		}
		if fields[0] != strconv.FormatUint(want, 10) {
			return fmt.Errorf("runtime: %s in the container is inode %s, not %s in %s (inode %d); %s",
				m.Target, fields[0], sub, base, want, d.mountListed(ctx, id, m.Target))
		}
	}
	return nil
}

// mountCheckScript prints $1's inode, then whether the container's mount
// table has a mount point at $1: an inode number alone can repeat on
// another filesystem. The engine mounts where the image's links lead, and
// the table lists that path.
const mountCheckScript = `ls -di -- "$1" || exit 1
real=$(readlink -f -- "$1" 2>/dev/null) || real=$1
while read -r _ _ _ _ point _; do
	if [ "$point" = "$1" ] || [ "$point" = "$real" ]; then
		echo mounted
		exit 0
	fi
done < /proc/self/mountinfo
echo unmounted`

// subpathInode reads sub's inode without following a symlink out of base.
func subpathInode(base, sub string) (uint64, error) {
	root, err := os.OpenRoot(base)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(sub)
	if err != nil {
		return 0, err
	}
	return fileInode(info)
}

// mountListed says whether Docker recorded the mount, which tells an engine
// that never made it from a container runtime that did not apply it.
func (d *Docker) mountListed(ctx context.Context, id ID, target string) string {
	info, err := d.cli.ContainerInspect(ctx, string(id), client.ContainerInspectOptions{})
	if err != nil {
		return "inspect the container: " + err.Error()
	}
	engine := info.Container.HostConfig.Runtime
	for _, m := range info.Container.Mounts {
		if m.Destination == target {
			return fmt.Sprintf("Docker lists the mount, so container runtime %q did not apply it", engine)
		}
	}
	return fmt.Sprintf("Docker did not mount it (container runtime %q)", engine)
}

// CheckCodexHome also runs before reusing a sandbox. A volume's name alone
// cannot prove that the home still covers the default login.
func (d *Docker) CheckCodexHome(ctx context.Context, id ID, base, target string) error {
	info, err := d.cli.ContainerInspect(ctx, string(id), client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	if info.Container.Config.Labels[labelCodexLogin] != base || EnvValue(info.Container.Config.Env, "CODEX_HOME") != target {
		return errors.New("runtime: wrong Codex home on the retained container")
	}
	if err = d.checkCodexHome(ctx, id, base, target, info.Container.HostConfig.Mounts); err != nil {
		return err
	}
	return memberhome.CheckCodexSetup(base)
}

func (d *Docker) checkCodexHome(ctx context.Context, id ID, base, target string, mounts []mount.Mount) error {
	for _, m := range mounts {
		if m.Target != target || m.Type != mount.TypeVolume || m.ReadOnly || m.VolumeOptions == nil || m.VolumeOptions.Subpath != ".codex" || m.VolumeOptions.DriverConfig == nil || m.VolumeOptions.DriverConfig.Options["device"] != base {
			continue
		}
		if err := d.checkSubpathMounts(ctx, id, []mount.Mount{m}, true); err != nil {
			return err
		}
		return probeCodexHome(filepath.Join(base, ".codex"), target, func(argv []string) error {
			code, _, _, err := d.Exec(ctx, id, argv, "")
			if err != nil {
				return err
			}
			return codexProbeError(code)
		})
	}
	return errors.New("runtime: missing writable Codex home mount")
}

func codexProbeError(code int) error {
	switch code {
	case 0:
		return nil
	case 10:
		return errors.New("runtime: remove project or system Codex configuration before using a named login")
	case 20:
		return errors.New("runtime: remove conflicting Codex home or provider variables from the environment image")
	case 21:
		return errors.New("runtime: cannot enter the Codex home mount")
	case 22:
		return errors.New("runtime: the Codex home mount is not writable")
	case 23:
		return errors.New("runtime: cannot open the server probe lock in the Codex home mount")
	case 24:
		return errors.New("runtime: the Codex home check requires flock and mv in the image")
	case 25:
		return errors.New("runtime: the Codex home does not support shared file locking")
	case 26:
		return errors.New("runtime: the Codex home rename check failed")
	default:
		return fmt.Errorf("runtime: Codex home check exited %d", code)
	}
}

const codexProbe = `for f in /etc/codex/config.toml /etc/codex/managed_config.toml /etc/codex/requirements.toml "$PWD/.codex/config.toml"; do
    if [ "$f" != "$1/config.toml" ] && { [ -e "$f" ] || [ -L "$f" ]; }; then exit 10; fi
done
cd "$1" || exit 21
test "$CODEX_HOME" = "$1" || exit 20
test -z "$CODEX_API_KEY$OPENAI_API_KEY$OPENAI_BASE_URL$CODEX_SQLITE_HOME$CODEX_AUTH_JSON$CODEX_REFRESH_TOKEN_URL_OVERRIDE$CODEX_LOGIN_BASE_URL" || exit 20
command -v flock >/dev/null && command -v mv >/dev/null || exit 24
umask 077
set -C
{
    flock -n 7
    test "$?" -eq 1 || exit 25
} 7< "$4" || exit 23
{
    flock -n 9 || exit 25
    ( : ) > "$3" || exit 22
    mv -f "$2" "$3" || exit 26
    {
        flock -n 8
        test "$?" -eq 1 || exit 25
        exec 9>&-
        flock -n 8 || exit 25
    } 8< "$3" || exit 26
} 9> "$2" || exit 22`

func probeCodexHome(dir, target string, exec func([]string) error) (err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	src, dst, lock := ".probe-"+rand.Text(), ".probe-"+rand.Text(), ".probe-"+rand.Text()
	file, err := root.OpenFile(lock, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	defer func() {
		for _, name := range []string{src, dst, lock} {
			if e := root.Remove(name); e != nil && !errors.Is(e, os.ErrNotExist) {
				err = errors.Join(err, e)
			}
		}
	}()
	if err = file.Chmod(0644); err != nil {
		return err
	}
	if err = lockCodexProbe(file); err != nil {
		return fmt.Errorf("runtime: acquire the Codex home probe lock on the server: %w", err)
	}
	if err = exec([]string{"/bin/sh", "-c", codexProbe, "cloudfield-codex-check", target, src, dst, lock}); err != nil {
		return err
	}
	info, err := root.Lstat(dst)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("runtime: Codex home rename not visible on the server")
	}
	return nil
}
