//go:build integration

package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A mirror that accepts connections and never answers costs stock apt minutes
// a file, and apt fails over one file at a time. So apt gives up on a mirror
// after 5 s without data, and the mirrors that serve InRelease come first.
const systemdImageDockerfile = `FROM ubuntu:24.04
RUN printf 'Acquire::Retries "0";\nAcquire::http::Timeout "5";\n' > /etc/apt/apt.conf.d/99mirror-failover \
 && up='' down='' \
 && for mirror in http://archive.ubuntu.com/ubuntu/ http://azure.archive.ubuntu.com/ubuntu/ http://mirrors.edge.kernel.org/ubuntu/; do \
      if /usr/lib/apt/apt-helper download-file "${mirror}dists/noble/InRelease" /tmp/InRelease; then up="$up$mirror\n"; else down="$down$mirror\n"; fi; \
      rm -f /tmp/InRelease; \
    done \
 && printf "$up$down" | awk '{ print $0 "\tpriority:" NR }' > /etc/apt/mirrors.txt \
 && sed -i -E 's#http://(archive|security).ubuntu.com/ubuntu/?#mirror+file:/etc/apt/mirrors.txt#' /etc/apt/sources.list.d/ubuntu.sources \
 && apt-get update && apt-get install -y --no-install-recommends systemd sudo && rm -rf /var/lib/apt/lists/*
`

// Installing any package that pulls in systemd runs its postinst, which runs
// systemd-tmpfiles --create. One container's root doing that must leave the
// home every container of the member mounts at /root to the member.
func TestDockerSystemdTmpfilesLeavesTheSharedHome(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("handing the home to uid 1000 requires root; run this scenario with sudo")
	}
	t.Parallel()
	d := newTestDocker(t)
	image := fmt.Sprintf("cloudfield-it-systemd:%d", os.Getpid())
	// The build downloads package lists from the public archive, which has
	// taken over three minutes on CI, so it does not share the scenario's limit.
	buildCtx, cancelBuild := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancelBuild()
	build := exec.CommandContext(buildCtx, "docker", "build", "-t", image, "-")
	// docker build runs buildx as a child that inherits the output pipes, so
	// killing docker alone leaves CombinedOutput waiting on them.
	build.WaitDelay = 10 * time.Second
	build.Stdin = strings.NewReader(systemdImageDockerfile)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", image, errors.Join(err, buildCtx.Err()), out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "-f", image).Run() })
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()

	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "login"), []byte("signed in\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{home, filepath.Join(home, "login")} {
		if err := os.Chown(p, 1000, 1000); err != nil {
			t.Fatal(err)
		}
	}
	session := func(name string, sudo bool) ID {
		id := createContainer(t, d, Spec{
			Name:    fmt.Sprintf("it-home-%s-%d", name, time.Now().UnixNano()),
			Image:   image,
			User:    "1000:1000",
			Env:     map[string]string{"HOME": "/root"},
			Mounts:  []Mount{{HostPath: home, ContainerPath: "/root"}},
			Sudo:    sudo,
			Command: []string{"sleep", "infinity"},
		})
		if err := d.Start(ctx, id); err != nil {
			t.Fatalf("Start(%s) error: %v", name, err)
		}
		return id
	}
	root, other := session("root", true), session("other", false)

	code, out, _, err := d.execCombined(ctx, root, []string{"sudo", "systemd-tmpfiles", "--create"}, "", "1000:1000")
	if err != nil {
		t.Fatalf("systemd-tmpfiles: %v", err)
	}
	t.Logf("systemd-tmpfiles --create exited %d: %s", code, out)

	info, err := os.Stat(home)
	if err != nil {
		t.Fatal(err)
	}
	if st := info.Sys().(*syscall.Stat_t); st.Uid != 1000 || st.Gid != 1000 {
		t.Fatalf("home owner = %d:%d after systemd-tmpfiles in another container, want 1000:1000", st.Uid, st.Gid)
	}
	code, out, _, err = d.execCombined(ctx, other, []string{"cat", "/root/login"}, "", "1000:1000")
	if err != nil || code != 0 || out != "signed in\n" {
		t.Fatalf("other session reading its home: code %d, %q, %v", code, out, err)
	}

	// Naming the shipped file bypasses the mask, so the home must change:
	// otherwise the check above proves nothing.
	if _, out, _, err = d.execCombined(ctx, root, []string{"sudo", "systemd-tmpfiles", "--create", "/usr/lib/tmpfiles.d/provision.conf"}, "", "1000:1000"); err != nil {
		t.Fatalf("unmasked systemd-tmpfiles: %v: %s", err, out)
	}
	if info, err = os.Stat(home); err != nil {
		t.Fatal(err)
	}
	if st := info.Sys().(*syscall.Stat_t); st.Uid != 0 {
		t.Fatalf("home owner = %d:%d after the unmasked provision.conf, want uid 0: the scenario did not reach the home", st.Uid, st.Gid)
	}
}
