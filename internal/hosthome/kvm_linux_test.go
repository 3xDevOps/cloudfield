//go:build kvm

package hosthome

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
)

// Home units start under systemd with every property they are given, each
// as a user of its own, serve their share on their socket, create files as
// the session's user, and are gone with their directory after Stop. Each
// share is inside the data directory the units' tmpfs hides, so only its
// bind shows it. It needs root and systemd, not a VM, so it runs in make
// test-kvm.
func TestKVMHomeUnitServesItsShare(t *testing.T) {
	server := os.Getenv("CLOUDFIELD_VM_TEST_SERVER")
	if server == "" {
		t.Skip("set CLOUDFIELD_VM_TEST_SERVER to the cloudfield-server binary")
	}
	// Outside /tmp and /var/tmp, which the unit's PrivateTmp (implied by
	// DynamicUser) replaces.
	base, err := os.MkdirTemp("/opt", "cloudfield-home-kvm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	if err = os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(server)
	if err != nil {
		t.Fatal(err)
	}
	server = filepath.Join(base, "cloudfield-server")
	if err = os.WriteFile(server, binary, 0o755); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(base, "data")
	if err = os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	m := New(data, server, vm.SystemdUnits{}, 0)
	runs := []string{"run-hosthometest1", "run-hosthometest2"}
	uids := map[string]string{}
	for _, run := range runs {
		share := filepath.Join(data, "share-"+run)
		if err := os.Mkdir(share, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(share, "a.txt"), []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(share, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(share, "sub", "b.txt"), []byte("deeper"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := m.Start(t.Context(), run, home.Config{UID: 4242, GID: 4243, Shares: []home.Share{{Source: share}, {Source: share, Subpath: "sub/b.txt"}}}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Stop(context.Background(), run) })
		socket := Socket(data, run)
		waitFor(t, socket, run)
		if r := lookup(t, socket, "0/a.txt"); r.GetErrno() != 0 || r.GetAttr().GetSize() != 5 {
			t.Errorf("%s: lookup = %+v", run, r)
		}
		// A file in a subdirectory, and a share that is a part of its source.
		for _, p := range []string{"0/sub/b.txt", "1"} {
			if r := lookup(t, socket, p); r.GetErrno() != 0 || r.GetAttr().GetSize() != 6 {
				t.Errorf("%s: lookup of %s = %+v", run, p, r)
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		r, err := homeClient(t, socket).Open(ctx, &guestpb.HomeOpenRequest{
			Path: "0/new.txt", Handle: &guestpb.HomeHandle{Id: 1, Flags: uint32(os.O_WRONLY)}, Create: true, Mode: 0o600,
		}, grpc.WaitForReady(true))
		cancel()
		if err != nil || r.GetErrno() != 0 {
			t.Fatalf("%s: create = %+v, %v", run, r, err)
		}
		st, err := os.Stat(filepath.Join(share, "new.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if owner := st.Sys().(*syscall.Stat_t); owner.Uid != 4242 || owner.Gid != 4243 {
			t.Errorf("%s: a created file belongs to %d:%d, want the session's 4242:4243", run, owner.Uid, owner.Gid)
		}
		uids[run] = unitUID(t, run)
	}
	if uids[runs[0]] == "0" || uids[runs[1]] == "0" || uids[runs[0]] == uids[runs[1]] {
		t.Errorf("the units run as %v, want two users of their own, neither root", uids)
	}
	for _, run := range runs {
		if err := m.Stop(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		if out, _ := exec.Command("systemctl", "is-active", unitName(run)).Output(); string(out) == "active\n" {
			t.Errorf("%s is still active after Stop", unitName(run))
		}
		if _, err := os.Stat(filepath.Dir(Socket(data, run))); !os.IsNotExist(err) {
			t.Errorf("the directory of %s is still there: %v", run, err)
		}
	}
}

func waitFor(t *testing.T, socket, run string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(socket); err == nil {
			return
		}
		if time.Now().After(deadline) {
			out, _ := exec.Command("journalctl", "-u", unitName(run), "--no-pager", "-n", "20").CombinedOutput()
			t.Fatalf("no socket at %s after 10s:\n%s", socket, out)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// unitUID is the real uid of run's unit's main process.
func unitUID(t *testing.T, run string) string {
	t.Helper()
	pid, err := exec.Command("systemctl", "show", "--property=MainPID", "--value", unitName(run)).Output()
	if err != nil {
		t.Fatal(err)
	}
	status, err := os.ReadFile("/proc/" + strings.TrimSpace(string(pid)) + "/status")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(status), "\n") {
		if uid, ok := strings.CutPrefix(line, "Uid:"); ok {
			return strings.Fields(uid)[0]
		}
	}
	t.Fatalf("no Uid in the status of %s", unitName(run))
	return ""
}
