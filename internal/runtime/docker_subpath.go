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

	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
)

// checkSubpathMounts confirms the container sees each subpath mount's own
// file or directory at its target, by mount point and inode, never content.
// A mount the engine or container runtime leaves out, or that was detached,
// shows the container whatever the parent mount holds there instead: for a
// shared account's login, the launcher's own.
func (d *Docker) checkSubpathMounts(ctx context.Context, id ID, mounts []mount.Mount) error {
	for _, m := range mounts {
		if m.Type != mount.TypeVolume || m.VolumeOptions == nil || m.VolumeOptions.Subpath == "" || m.VolumeOptions.DriverConfig == nil {
			continue
		}
		base, sub := m.VolumeOptions.DriverConfig.Options["device"], m.VolumeOptions.Subpath
		want, err := subpathInode(base, sub)
		if err != nil {
			return fmt.Errorf("runtime: check the mount at %s: %w", m.Target, err)
		}
		code, output, _, err := d.execCombined(ctx, id, []string{"/bin/sh", "-c", mountCheckScript, "aether-mount-check", m.Target}, "", "0:0")
		if err != nil {
			return fmt.Errorf("runtime: check the mount at %s: %w", m.Target, err)
		}
		lines := strings.Split(strings.TrimSpace(output), "\n")
		fields := strings.Fields(lines[0])
		if code != 0 || len(lines) != 2 || len(fields) == 0 {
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
	return d.checkCodexHome(ctx, id, base, target, info.Container.HostConfig.Mounts)
}

func (d *Docker) checkCodexHome(ctx context.Context, id ID, base, target string, mounts []mount.Mount) error {
	for _, m := range mounts {
		if m.Target != target || m.Type != mount.TypeVolume || m.ReadOnly || m.VolumeOptions == nil || m.VolumeOptions.Subpath != ".codex" || m.VolumeOptions.DriverConfig == nil || m.VolumeOptions.DriverConfig.Options["device"] != base {
			continue
		}
		if err := d.checkSubpathMounts(ctx, id, []mount.Mount{m}); err != nil {
			return err
		}
		return probeCodexHome(filepath.Join(base, ".codex"), target, func(argv []string) error {
			code, _, _, err := d.Exec(ctx, id, argv, "")
			if err != nil {
				return err
			}
			if code == 10 {
				return errors.New("runtime: remove project or system Codex configuration before using a named login")
			}
			if code == 2 || code == 3 {
				return errors.New("runtime: remove conflicting Codex home or provider variables from the environment image")
			}
			if code != 0 {
				return fmt.Errorf("runtime: Codex home rename and shared lock check exited %d. Use an image with mv and flock and a writable local login directory", code)
			}
			return nil
		})
	}
	return errors.New("runtime: missing writable Codex home mount")
}

const codexProbe = `for f in /etc/codex/config.toml /etc/codex/requirements.toml "$PWD/.codex/config.toml"; do
    if [ "$f" != "$1/config.toml" ] && { [ -e "$f" ] || [ -L "$f" ]; }; then exit 10; fi
done
cd "$1" || exit 1
test "$CODEX_HOME" = "$1" || exit 2
test -z "$CODEX_API_KEY$OPENAI_API_KEY$OPENAI_BASE_URL$CODEX_SQLITE_HOME$CODEX_AUTH_JSON$CODEX_REFRESH_TOKEN_URL_OVERRIDE$CODEX_LOGIN_BASE_URL" || exit 3
umask 077
set -C
exec 7< "$4"
flock -n 7
test "$?" -eq 1 || exit 9
exec 9> "$2"
: > "$3" || exit 4
flock -n 9 || exit 5
mv -f "$2" "$3" || exit 6
exec 8< "$3"
if flock -n 8; then exit 7; fi
exec 9>&-
flock -n 8 || exit 8`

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
		return err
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
