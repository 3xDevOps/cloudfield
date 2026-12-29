//go:build kvm

package vm

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// sessionDir makes a session directory as the server does, a file beside
// the coordination socket, whose host end answers each connection with
// reply; set swaps the answer, replacing the socket as a server restart
// does (Close unlinks a socket that net.Listen made).
func sessionDir(t *testing.T, dir, reply string) (set func(reply string)) {
	t.Helper()
	writeHome(t, dir, map[string]string{"instructions.md": "coord-instructions"})
	socket := filepath.Join(dir, "coord3.sock")
	var l net.Listener
	set = func(reply string) {
		if l != nil {
			_ = l.Close()
		}
		var err error
		if l, err = net.Listen("unix", socket); err != nil {
			t.Fatal(err)
		}
		go func(l net.Listener) {
			for c, acceptErr := l.Accept(); acceptErr == nil; c, acceptErr = l.Accept() {
				_, _ = fmt.Fprintln(c, reply)
				_ = c.Close()
			}
		}(l)
	}
	set(reply)
	t.Cleanup(func() { _ = l.Close() })
	return set
}

// sessionDirAt checks that dir in key's VM shows the session directory's
// file, read-only, and reaches the host's socket answering reply.
func sessionDirAt(t *testing.T, e *engine, key, dir, reply, when string) {
	t.Helper()
	script := "cat " + dir + "/instructions.md; echo; CLOUDFIELD_VM_TEST_DIAL=" + dir + "/coord3.sock /opt/cloudfield-vmtest -test.run '^TestKVMDialNow$'; touch " + dir + "/x"
	if out, _ := vmRun(t, e, key, script); !strings.Contains(out, "coord-instructions") || !strings.Contains(out, "dialed: "+reply) || !strings.Contains(out, "Read-only file system") {
		t.Errorf("%s, %s: %q, want its file, the host's socket and no writes", when, dir, out)
	}
}

func TestKVMSessionDirAtKernelCommandLineLimit(t *testing.T) {
	h := newCheckoutHost(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := domain.WorkspaceID("wssessiondir")
	base := h.workspace(t, ws, 10)
	prefix := fmt.Sprintf("run-vmsd-%x", time.Now().Unix())
	src := filepath.Join(h.e.root, "..", "src-"+prefix)
	t.Cleanup(func() { _ = os.RemoveAll(src) })
	coord, pad := filepath.Join(src, "coord"), filepath.Join(src, "pad")
	answer := sessionDir(t, coord, "host answered")
	writeHome(t, pad, map[string]string{"x": "x"})

	var repos []runtime.Mount
	for i := range 17 {
		run := domain.RunID(fmt.Sprintf("%s-%02d", prefix, i))
		t.Cleanup(func() { _ = h.git.RemoveRunHistory(context.Background(), run) })
		checkout, _, checkoutErr := h.git.CreateRunCheckoutAt(t.Context(), ws, run, base, "main", domain.DefaultBranchPrefix, "a task", "", false)
		if checkoutErr != nil {
			t.Fatal(checkoutErr)
		}
		repos = append(repos, runtime.Mount{HostPath: checkout, ContainerPath: fmt.Sprintf("/repos/platform-service-%02d", i)})
	}
	key := prefix + "-vm"
	spec := runtime.Spec{
		Image: cmp.Or(os.Getenv("CLOUDFIELD_TEST_IMAGE"), checkoutImage), CreationKey: key, User: "1000:1000", Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
		Env: map[string]string{"CLOUDFIELD_RUN_ID": key, "HOME": "/home/cloudfield"}, CPULimit: 2, MemoryLimitBytes: 1 << 30,
		WorktreeHostPath: repos[0].HostPath, WorktreeMountPath: "/workspace", WorkingDir: "/workspace", ExtraWorktrees: repos[1:],
		Mounts: []runtime.Mount{
			{HostPath: self, ContainerPath: "/opt/cloudfield-vmtest", ReadOnly: true},
			{HostPath: coord, ContainerPath: "/run/cloudfield", ReadOnly: true},
		},
	}
	t.Cleanup(func() { _ = h.e.destroy(context.Background(), key) })
	if _, err = h.e.create(t.Context(), key, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	rec, err := h.e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	planned, err := h.e.bootLaunch(t.Context(), rec)
	if err != nil {
		t.Fatal(err)
	}
	// One more read-only mount whose path takes up what the line has left.
	unpadded := len(planned.Args[slices.Index(planned.Args, "--cmdline")+1])
	left := 2047 - unpadded - len(" cloudfield.mount=home,NN,/opt/,ro") - 4
	if left < 1 {
		t.Fatalf("the line without padding is already %d bytes", unpadded)
	}
	if err = h.e.destroy(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	// The helper makes the target on an ext4 root, whose names stop at 255 bytes.
	padding := []byte(strings.Repeat("p", left))
	for i := 200; i < len(padding)-1; i += 201 {
		padding[i] = '/'
	}
	spec.Mounts = append(spec.Mounts, runtime.Mount{HostPath: pad, ContainerPath: "/opt/" + string(padding), ReadOnly: true})
	if _, err = h.e.create(t.Context(), key, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	if err = h.e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	booted, err := readLaunch(h.e.dir(key))
	if err != nil {
		t.Fatal(err)
	}
	line := booted.Args[slices.Index(booted.Args, "--cmdline")+1]
	t.Logf("booted with %d checkout disks on a %d-byte kernel command line", len(repos), len(line))
	if len(line) < 2047-16 || strings.Count(line, ",/run/cloudfield,ro") != 1 {
		t.Fatalf("the kernel command line is %d bytes, want within 16 of the limit and one session directory:\n%s", len(line), line)
	}

	sessionDirAt(t, h.e, key, "/run/cloudfield", "host answered", "after the boot")
	answer("host answered again")
	eventually(t, h.e, key, "CLOUDFIELD_VM_TEST_DIAL=/run/cloudfield/coord3.sock /opt/cloudfield-vmtest -test.run '^TestKVMDialNow$'", "dialed: host answered again")
	sessionDirAt(t, h.e, key, "/run/cloudfield", "host answered again", "after the host replaced the socket")
	if err = h.e.save(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if err = h.e.restore(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	eventually(t, h.e, key, "CLOUDFIELD_VM_TEST_DIAL=/run/cloudfield/coord3.sock /opt/cloudfield-vmtest -test.run '^TestKVMDialNow$'", "dialed: host answered again")
	sessionDirAt(t, h.e, key, "/run/cloudfield", "host answered again", "after a save and restore")
}
