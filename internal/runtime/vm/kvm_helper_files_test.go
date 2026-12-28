//go:build kvm

package vm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// TestKVMHelperSessionFilesFollowTheServer boots one session VM with a
// session directory of its own and two helpers beside it, each with its
// own. A set of files for one helper shows in that helper at both paths of
// the directory, to a process that ran before the set and to one started
// after, and takes out the file the set does not name. The other helper
// and the session read what they had. The helper still writes nothing
// there and its socket still answers; a set that names the socket, and one
// for another life, change nothing; a helper held still takes a set and
// reads it once it runs on.
func TestKVMHelperSessionFilesFollowTheServer(t *testing.T) {
	h := newCheckoutHost(t)
	h.e.cfg.Helpers = true
	ws := domain.WorkspaceID("wshelperfiles")
	base := h.workspace(t, ws, 20)
	key := fmt.Sprintf("run-vmhfiles-%x", time.Now().Unix())
	rt := &Runtime{vms: h.e}

	src := filepath.Join(h.e.root, "..", "src-"+key)
	t.Cleanup(func() { _ = os.RemoveAll(src) })
	writeHome(t, src, map[string]string{"co-authors": "the session's\n"})
	h.session(t, ws, key, base, runtime.Mount{HostPath: src, ContainerPath: "/run/cloudfield", ReadOnly: true})
	v := &helperVM{h: h, rt: rt, key: key, refs: map[string]guest.HelperRef{}}
	var err error
	if v.client, err = rt.HelperClient(t.Context(), domain.RunID(key)); err != nil {
		t.Fatal(err)
	}
	if v.git, err = rt.Git(t.Context(), domain.RunID(key)); err != nil {
		t.Fatal(err)
	}
	sockets := t.TempDir()
	start := func(name string, port uint32) guest.HelperRef {
		t.Helper()
		s := guest.HelperSpec{
			Ref:     guest.HelperRef{Run: "h" + name, Generation: 1, Incarnation: "one"},
			Trees:   []guest.HelperTree{{Key: "t" + name, ParentKey: key, Commit: base, Branch: "task/" + name}},
			Sockets: []guest.Socket{{Port: port, Path: "/run/cloudfield/coord3.sock"}},
			Files: []guest.HelperFile{
				{Path: "/run/cloudfield/co-authors", Data: []byte(name + " at the start\n")},
				{Path: "/run/cloudfield/context", Data: []byte("pack of " + name + "\n")},
			},
			UID: 1000, GID: 1000,
		}
		host := filepath.Join(sockets, name+".sock")
		namedSocket(t, host, name)
		if linkErr := rt.LinkHelperSockets(domain.RunID(key), map[uint32]string{port: host}); linkErr != nil {
			t.Fatal(linkErr)
		}
		if startErr := v.client.StartHelper(t.Context(), s); startErr != nil {
			t.Fatal(startErr)
		}
		if cutErr := v.git.Cut(t.Context(), s.Ref, s.Trees[0].Key); cutErr != nil {
			t.Fatal(cutErr)
		}
		v.refs[s.Ref.Run] = s.Ref
		return s.Ref
	}
	a := start("a", guest.HelperPortBase)
	start("b", guest.HelperPortBase+1)

	const (
		// read prints the co-author list at both paths of the session
		// directory, then the directory's names on one line.
		read = `cat /run/cloudfield/co-authors /run/cloudfield/co-authors && ls /run/cloudfield | tr '\n' ' '`
		// watch keeps copying the list to /tmp/seen, from a process that
		// started before any set.
		watch = `nohup sh -c 'while :; do cat /run/cloudfield/co-authors >/tmp/seen.new 2>/dev/null && mv /tmp/seen.new /tmp/seen; sleep 0.2; done' >/dev/null 2>&1 & true`
		write = `for f in /run/cloudfield/co-authors /run/cloudfield/new /run/cloudfield/new; do touch "$f" 2>/dev/null && echo "wrote $f"; done; true`
	)
	if got, want := v.sh(t, "ha", read), "a at the start\na at the start\nco-authors context coord3.sock"; got != want {
		t.Fatalf("helper a starts with %q, want %q", got, want)
	}
	v.sh(t, "ha", watch)
	sees := func(want string) {
		t.Helper()
		got := ""
		for range 50 {
			if _, got = v.run(t, "ha", "", "cat /tmp/seen"); got == want {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatalf("a process of helper a that ran before the set reads %q, want %q", got, want)
	}
	sees("a at the start")

	set := func(ref guest.HelperRef, name, list string) error {
		return v.client.SetHelperFiles(t.Context(), ref, []guest.HelperFile{{Path: "/run/cloudfield/" + name, Data: []byte(list)}})
	}
	if err = set(a, "co-authors", "a after the write\n"); err != nil {
		t.Fatal(err)
	}
	if got, want := v.sh(t, "ha", read), "a after the write\na after the write\nco-authors coord3.sock"; got != want {
		t.Fatalf("after the set helper a reads %q, want %q", got, want)
	}
	sees("a after the write")
	if got, want := v.sh(t, "hb", read), "b at the start\nb at the start\nco-authors context coord3.sock"; got != want {
		t.Fatalf("after helper a's set helper b reads %q, want %q", got, want)
	}
	if got, want := v.sh(t, "", `cat /run/cloudfield/co-authors /run/cloudfield/co-authors`), "the session's\nthe session's"; got != want {
		t.Fatalf("after helper a's set the session reads %q, want %q", got, want)
	}
	if got := v.sh(t, "ha", write); got != "" {
		t.Fatalf("helper a %s", got)
	}
	if got := v.sh(t, "ha", askSocket); got != "a answers hello" {
		t.Fatalf("helper a's socket answers %q", got)
	}

	if err = set(a, "coord3.sock", "x"); err == nil {
		t.Fatal("a set that names the helper's socket was taken")
	}
	if err = set(guest.HelperRef{Run: "ha", Generation: 1, Incarnation: "two"}, "co-authors", "another life's\n"); err == nil {
		t.Fatal("a set for another life of the helper was taken")
	}
	if got, want := v.sh(t, "ha", read+" && "+askSocket), "a after the write\na after the write\nco-authors coord3.sock a answers hello"; got != want {
		t.Fatalf("after the refused sets helper a reads %q, want %q", got, want)
	}

	if err = v.client.QuiesceHelper(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if err = set(a, "co-authors", "a while held still\n"); err != nil {
		t.Fatalf("a set for a helper that is held still: %v", err)
	}
	if err = v.client.FreezeHelper(t.Context(), a, false); err != nil {
		t.Fatal(err)
	}
	if got := v.sh(t, "ha", read); !strings.HasPrefix(got, "a while held still\na while held still\n") {
		t.Fatalf("once it runs on helper a reads %q", got)
	}
	if got := v.sh(t, "hb", "cat /run/cloudfield/co-authors"); got != "b at the start" {
		t.Fatalf("at the end helper b reads %q", got)
	}
}
