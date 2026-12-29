//go:build kvm

package vm

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// TestKVMAddedLoginMountsAreChecked boots a session whose added login is
// mounted over the home's own, as the scheduler plans it, then one whose
// plan covers that login with a later mount: the agent would read the
// home's own sign-in, so the start fails instead.
func TestKVMAddedLoginMountsAreChecked(t *testing.T) {
	e := kvmEngine(t)
	src := filepath.Join(e.root, "..", "src-bindcheck")
	t.Cleanup(func() { _ = os.RemoveAll(src) })
	memberHome, login := filepath.Join(src, "home"), filepath.Join(src, "login")
	writeHome(t, memberHome, map[string]string{".claude/.credentials.json": "home's own", ".claude/settings.json": "{}"})
	writeHome(t, login, map[string]string{"credentials.json": "added login", "anthropic/profile": "added profile"})
	mounts := []runtime.Mount{
		{HostPath: memberHome, ContainerPath: "/root"},
		{HostPath: login, Subpath: "credentials.json", ContainerPath: "/root/.claude/.credentials.json"},
		{HostPath: login, Subpath: "anthropic", ContainerPath: "/root/.config/anthropic", ReadOnly: true},
	}
	kvmUserSession(t, e, "run-bindcheck-ok", mounts...)
	if out, code := vmRun(t, e, "run-bindcheck-ok", "cat /root/.claude/.credentials.json; echo; cat /root/.config/anthropic/profile"); code != 0 || out != "added login\nadded profile" {
		t.Fatalf("the session reads %d %q, want the added login", code, out)
	}

	covered := append(mounts, runtime.Mount{HostPath: memberHome, Subpath: ".claude", ContainerPath: "/root/.claude"})
	const key = "run-bindcheck-covered"
	t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
	spec := runtime.Spec{
		Image: "docker.io/library/ubuntu:24.04", CreationKey: key, User: sessionUser, Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
		Env: map[string]string{"CLOUDFIELD_RUN_ID": key, "HOME": "/root"}, CPULimit: 1, MemoryLimitBytes: 512 << 20, Mounts: covered,
	}
	if _, err := e.create(t.Context(), key, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	err := e.start(t.Context(), key)
	if err == nil {
		out, _ := vmRun(t, e, key, "cat /root/.claude/.credentials.json")
		t.Fatalf("a session whose added login is covered started, reading %q", out)
	}
	if !strings.Contains(err.Error(), "/root/.claude/.credentials.json") || !strings.Contains(err.Error(), "another mount covers it") {
		t.Fatalf("start = %v, want the covered login named", err)
	}
}
