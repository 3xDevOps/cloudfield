package helper

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const keeperRoot = "/run/cloudfield-acp"

func TestStartHelperRefusesARootDirectoryItCannotGive(t *testing.T) {
	cfg := guest.Config{
		Checkouts: slotCheckouts.Checkouts,
		Sockets:   []guest.Socket{{Port: 1026, Path: "/run/cloudfield-signing/agent.sock"}},
	}
	table, err := newSlots(t.TempDir(), nil, cfg, (&countedSlots{}).system())
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*guestpb.StartHelperRequest){
		"a directory outside /run": func(r *guestpb.StartHelperRequest) { r.RootPrivate = []string{"/var/keeper"} },
		"/run itself":              func(r *guestpb.StartHelperRequest) { r.RootPrivate = []string{"/run"} },
		"a relative path":          func(r *guestpb.StartHelperRequest) { r.RootPrivate = []string{"run/cloudfield-acp"} },
		"an unclean path":          func(r *guestpb.StartHelperRequest) { r.RootPrivate = []string{"/run/x/../cloudfield-acp"} },
		"the guest's own":          func(r *guestpb.StartHelperRequest) { r.RootPrivate = []string{privateDir + "/keeper"} },
		"the trees' directory":     func(r *guestpb.StartHelperRequest) { r.RootPrivate = []string{slotTreesDir} },
		"the session directory":    func(r *guestpb.StartHelperRequest) { r.RootPrivate = []string{"/run/cloudfield"} },
		"in the session directory": func(r *guestpb.StartHelperRequest) { r.RootPrivate = []string{"/run/cloudfield/keeper"} },
		"a forwarded socket's directory": func(r *guestpb.StartHelperRequest) {
			r.RootPrivate = []string{"/run/cloudfield-signing"}
		},
		"a directory of the helper's own socket": func(r *guestpb.StartHelperRequest) {
			r.Sockets = []*guestpb.HelperSocket{{Port: guest.HelperPortBase, Path: "/run/agent/a.sock"}}
			r.RootPrivate = []string{"/run/agent"}
		},
		"a private directory": func(r *guestpb.StartHelperRequest) {
			r.Private = []string{"/run/state"}
			r.RootPrivate = []string{"/run/state"}
		},
		"one inside a private directory": func(r *guestpb.StartHelperRequest) {
			r.Private = []string{"/run/state"}
			r.RootPrivate = []string{"/run/state/keeper"}
		},
		"one holding a layered directory": func(r *guestpb.StartHelperRequest) {
			r.Overlay = []string{"/run/home/dev"}
			r.RootPrivate = []string{"/run/home"}
		},
		"one named twice": func(r *guestpb.StartHelperRequest) { r.RootPrivate = []string{keeperRoot, keeperRoot} },
		"one inside another": func(r *guestpb.StartHelperRequest) {
			r.RootPrivate = []string{keeperRoot, keeperRoot + "/inner"}
		},
		"a nested directory": func(r *guestpb.StartHelperRequest) { r.RootPrivate = []string{"/run/x/real/k"} },
		"five": func(r *guestpb.StartHelperRequest) {
			r.RootPrivate = []string{"/run/k1", "/run/k2", "/run/k3", "/run/k4", "/run/k5"}
		},
	} {
		req := helperStart("a", "one")
		change(req)
		if err = table.start(t.Context(), req); !errors.Is(err, errInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	req := helperStart("a", "one")
	req.RootPrivate = []string{keeperRoot, "/run/k2"}
	if err = table.start(t.Context(), req); err != nil {
		t.Fatalf("two root directories: %v", err)
	}
}

func TestAStartRefusesADirectoryOverTheHelpersOwnTmp(t *testing.T) {
	for name, rec := range map[string]slotRecord{
		"a private /tmp":              {Private: []string{"/tmp"}},
		"a private directory in /tmp": {Private: []string{"/tmp/cache"}},
		"a private /dev/shm":          {Private: []string{"/dev/shm"}},
		"a layered directory in /tmp": {Overlay: []string{"/tmp/home"}},
	} {
		if err := checkSlot(rec); !errors.Is(err, errInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := checkSlot(slotRecord{Private: []string{"/var/tmp"}, Overlay: []string{"/tmpfiles"}}); err != nil {
		t.Errorf("/var/tmp and /tmpfiles: %v", err)
	}
}

func TestAPrivateDirectoryIsComparedWhereItsLinksLead(t *testing.T) {
	vm := t.TempDir()
	for _, dir := range []string{"run/keep", "tmp", "home", "var"} {
		if err := os.MkdirAll(filepath.Join(vm, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range map[string]string{"var/run": "../run", "shared": "tmp"} {
		if err := os.Symlink(to, filepath.Join(vm, link)); err != nil {
			t.Fatal(err)
		}
	}
	root, shared := filepath.Join(vm, "run/keep"), []string{filepath.Join(vm, "tmp")}
	for name, rec := range map[string]slotRecord{
		"the root directory through a link":     {Private: []string{vm + "/var/run/keep"}},
		"a directory in it through a link":      {Private: []string{vm + "/var/run/keep/k1"}},
		"the directory that holds it":           {Private: []string{vm + "/var/run"}},
		"a root directory the VM lacks yet":     {Private: []string{vm + "/var/run/new"}, RootPrivate: []string{vm + "/run/new"}},
		"a layered directory in /tmp by a link": {Overlay: []string{vm + "/shared/home"}},
	} {
		if rec.RootPrivate == nil {
			rec.RootPrivate = []string{root}
		}
		if err := checkCovered(rec, shared); !errors.Is(err, errInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := checkCovered(slotRecord{Private: []string{vm + "/home"}, Overlay: []string{vm + "/var/home"}, RootPrivate: []string{root}}, shared); err != nil {
		t.Errorf("directories apart from the root directory and /tmp: %v", err)
	}
}

func TestAPlacementFromTheRecordChecksItAgain(t *testing.T) {
	link := filepath.Join(t.TempDir(), "acp")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*slotRecord){
		"a private directory in /tmp":           func(r *slotRecord) { r.Private = []string{"/tmp/cache"} },
		"a root directory the VM has as a link": func(r *slotRecord) { r.RootPrivate = []string{link} },
	} {
		records, vm := t.TempDir(), &countedSlots{roots: t.TempDir()}
		table, err := newSlots(records, newProcesses(nil), slotCheckouts, vm.system())
		if err != nil {
			t.Fatal(err)
		}
		req := helperStart("a", "one")
		req.Private = []string{"/home/dev/.agent"}
		req.RootPrivate = []string{keeperRoot}
		if err = table.start(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		// What a guest before the check wrote, or a VM changed since holds.
		s := table.byRun["a"]
		change(&s.rec)
		if err = writeSlotRecord(records, s.recorded(slotActive)); err != nil {
			t.Fatal(err)
		}
		system := vm.system()
		system.place = placeSlot
		booted, err := newSlots(records, newProcesses(nil), slotCheckouts, system)
		if err != nil {
			t.Fatal(err)
		}
		booted.recover(t.Context())
		if booted.byRun["a"].ready {
			t.Errorf("%s: the boot placed the helper", name)
		}
		if err = booted.start(t.Context(), req); !errors.Is(err, errInvalid) {
			t.Errorf("%s: a repeated start: %v", name, err)
		}
	}
}

func TestARootDirectoryIsADirectoryReachedByNoLink(t *testing.T) {
	vm := t.TempDir()
	table, s := &slots{}, &slot{}
	if err := os.WriteFile(filepath.Join(vm, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(vm, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(vm, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{
		"a regular file":        filepath.Join(vm, "file"),
		"a link to a directory": filepath.Join(vm, "link"),
	} {
		if err := checkRoot(slotRecord{RootPrivate: []string{dir}}); !errors.Is(err, errInvalid) {
			t.Errorf("start, %s: %v", name, err)
		}
		if err := table.takeTarget(s, vm, dir, 0o700); !errors.Is(err, errInvalid) {
			t.Errorf("placement, %s: %v", name, err)
		}
	}
	if err := table.takeTarget(s, vm, filepath.Join(vm, "link", "keeper"), 0o700); err == nil {
		t.Error("a placement followed a link to its parent")
	}
	if err := table.takeTarget(s, filepath.Join(vm, "link"), filepath.Join(vm, "link", "keeper"), 0o700); err == nil {
		t.Error("a placement followed a link to /run")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("a placement made %v beyond a link: %v", entries, err)
	}
	for name, dir := range map[string]string{
		"a directory the VM lacks": filepath.Join(vm, "keeper"),
		"a directory the VM has":   filepath.Join(vm, "dir"),
	} {
		if err := checkRoot(slotRecord{RootPrivate: []string{dir}}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// keeperHelpers is a table with two helpers, a and b, that each have the
// keeper's root directory and a private one.
func keeperHelpers(t *testing.T) (*slots, *countedSlots) {
	t.Helper()
	// A test name in t.TempDir can push keeper.sock past the Unix socket path limit.
	roots, err := os.MkdirTemp("/tmp", "keeper-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(roots) })
	vm := &countedSlots{roots: roots}
	table, err := newSlots(t.TempDir(), newProcesses(nil), slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{"a", "b"} {
		req := helperStart(run, "one")
		req.Private = []string{"/home/dev/.agent"}
		req.RootPrivate = []string{keeperRoot}
		if err = table.start(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		if err = os.MkdirAll(filepath.Join(vm.roots, run, keeperRoot), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return table, vm
}

// listenAt listens on the socket at k1/keeper.sock in run's root
// directory and answers each connection with run's name.
func listenAt(t *testing.T, vm *countedSlots, run string) {
	t.Helper()
	path := filepath.Join(vm.roots, run, keeperRoot, "k1", "keeper.sock")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, acceptErr := l.Accept()
			if acceptErr != nil {
				return
			}
			_, _ = io.WriteString(conn, run)
			_ = conn.Close()
		}
	}()
}

// answer reads what the connection recorded under id received.
func answer(t *testing.T, table *slots, id string) string {
	t.Helper()
	p, err := table.procs.get(id)
	if err != nil {
		t.Fatal(err)
	}
	var got []byte
	within(t, "reading the socket's answer", func() {
		<-p.done
		_, got, _, err = p.stdout.readAt(t.Context(), 0, 1<<10)
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

func TestConnectWithAHelperReachesOnlyThatHelpersSocket(t *testing.T) {
	table, vm := keeperHelpers(t)
	a := helperStart("a", "one").GetHelper()
	listenAt(t, vm, "b")
	if err := table.connectHelper(t.Context(), a, "x", keeperRoot+"/k1/keeper.sock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("helper a reached a socket at the same path in helper b: %v", err)
	}
	listenAt(t, vm, "a")
	if err := table.connectHelper(t.Context(), a, "attach", keeperRoot+"/k1/keeper.sock"); err != nil {
		t.Fatal(err)
	}
	if got := answer(t, table, "attach"); got != "a" {
		t.Fatalf("helper a's connection reached %q", got)
	}
	if err := table.connectHelper(t.Context(), a, "attach", keeperRoot+"/k1/keeper.sock"); !errors.Is(err, errExists) {
		t.Fatalf("a second connection under a used id: %v", err)
	}
}

func TestConnectWithAHelperRefusesWhatIsNotItsRootDirectory(t *testing.T) {
	table, vm := keeperHelpers(t)
	a := helperStart("a", "one").GetHelper()
	listenAt(t, vm, "a")
	if err := os.Symlink("k1", filepath.Join(vm.roots, "a", keeperRoot, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("keeper.sock", filepath.Join(vm.roots, "a", keeperRoot, "k1", "named.sock")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(vm.roots, "a", "tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../"+keeperRoot+"/k1", filepath.Join(vm.roots, "a", "tmp", "link")); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"a relative path":            "run/cloudfield-acp/k1/keeper.sock",
		"an unclean path":            keeperRoot + "/k1/../k1/keeper.sock",
		"the root directory itself":  keeperRoot,
		"a path outside it":          "/run/cloudfield-acpx/keeper.sock",
		"a private directory's":      "/home/dev/.agent/keeper.sock",
		"the session's directory":    "/run/cloudfield/coord.sock",
		"a directory that is a link": keeperRoot + "/link/keeper.sock",
		"a socket that is a link":    keeperRoot + "/k1/named.sock",
		"a path with a NUL":          keeperRoot + "/k1/keeper.sock\x00",
		"/tmp itself":                "/tmp",
		"a link in /tmp":             "/tmp/link/keeper.sock",
		"/dev/shm":                   "/dev/shm/keeper.sock",
		"the tree":                   "/workspace/keeper.sock",
	} {
		if err := table.connectHelper(t.Context(), a, "x", path); !errors.Is(err, errInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := table.connectHelper(t.Context(), a, "x", keeperRoot+"/k2/keeper.sock"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("nothing at the path: %v", err)
	}
	quiet, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(vm.roots, "a", keeperRoot, "k1", "quiet.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	quiet.SetUnlinkOnClose(false)
	_ = quiet.Close()
	if err = table.connectHelper(t.Context(), a, "x", keeperRoot+"/k1/quiet.sock"); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("a socket nobody listens on: %v", err)
	}
}

func TestConnectWithAHelperReachesASocketInItsTmp(t *testing.T) {
	table, vm := keeperHelpers(t)
	control := filepath.Join(vm.roots, "a", "tmp", ".cloudfield-devexec-1", "control.sock")
	if err := os.MkdirAll(filepath.Dir(control), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", control)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		if conn, acceptErr := l.Accept(); acceptErr == nil {
			_, _ = io.WriteString(conn, "control")
			_ = conn.Close()
		}
	}()
	path := "/tmp/.cloudfield-devexec-1/control.sock"
	if err = table.connectHelper(t.Context(), helperStart("b", "one").GetHelper(), "x", path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("helper b reached helper a's /tmp: %v", err)
	}
	if err = table.connectHelper(t.Context(), helperStart("a", "one").GetHelper(), "control", path); err != nil {
		t.Fatal(err)
	}
	if got := answer(t, table, "control"); got != "control" {
		t.Fatalf("the connection reached %q", got)
	}
}

func TestARootDirectoryTheVMHasKeepsItsOwnerAndMode(t *testing.T) {
	vm := t.TempDir()
	if err := os.Mkdir(filepath.Join(vm, "kept"), 0o755); err != nil {
		t.Fatal(err)
	}
	root := []string{filepath.Join(vm, "missing"), filepath.Join(vm, "kept")}
	s := &slot{rec: slotRecord{RootPrivate: root}}
	table := &slots{}
	view := slotView{Binds: []viewBind{{Target: root[0]}, {Target: root[1]}}}
	if err := table.placeTargets(s, vm, view); err != nil {
		t.Fatal(err)
	}
	// The test runs as its own user, PID 1 as root: a made directory is
	// the maker's.
	for name, want := range map[string]os.FileMode{"missing": 0o700, "kept": 0o755} {
		info, err := os.Lstat(filepath.Join(vm, name))
		if err != nil {
			t.Fatal(err)
		}
		if st := info.Sys().(*syscall.Stat_t); info.Mode().Perm() != want || int(st.Uid) != os.Getuid() || int(st.Gid) != os.Getgid() {
			t.Errorf("%s: %v owned by %d:%d, want %v owned by %d:%d", name, info.Mode(), st.Uid, st.Gid, want, os.Getuid(), os.Getgid())
		}
	}
	if err := table.releaseTargets(s, vm); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the helper's root after removal: %v", err)
	}
	if _, err := os.Stat(root[1]); err != nil {
		t.Fatalf("the VM's root after removal: %v", err)
	}
}

func TestEveryPlacementGivesTheHelpersRootDirectoryItsOwnerAndMode(t *testing.T) {
	own := filepath.Join(t.TempDir(), "a.root", "0")
	uid, gid := os.Getuid(), os.Getgid()
	for range 2 {
		if err := ownRootDir(own, uid, gid); err != nil {
			t.Fatal(err)
		}
		for _, dir := range []string{filepath.Dir(own), own} {
			info, err := os.Lstat(dir)
			if err != nil {
				t.Fatal(err)
			}
			if st := info.Sys().(*syscall.Stat_t); info.Mode().Perm() != 0o700 || int(st.Uid) != uid || int(st.Gid) != gid {
				t.Fatalf("%s is %v owned by %d:%d", dir, info.Mode(), st.Uid, st.Gid)
			}
		}
		// What a later placement, as after a boot, finds changed.
		for _, dir := range []string{filepath.Dir(own), own} {
			if err := os.Chmod(dir, 0o777); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestTheHelpersOwnDirectoriesAreWhereConnectDials(t *testing.T) {
	s := &slot{rec: slotRecord{Run: "a", RootPrivate: []string{"/run/one", keeperRoot}}}
	for dir, want := range map[string]string{"/tmp": s.tmp(), keeperRoot: s.rootPrivate(1), "/run/one": s.rootPrivate(0)} {
		if got := s.dialDir(dir); got != want {
			t.Errorf("dialDir(%s) = %s, want %s", dir, got, want)
		}
	}
}

// fillUnread listens on run's keeper socket and sends more than a stream
// keeps unread, then closes.
func fillUnread(t *testing.T, vm *countedSlots, run string) {
	t.Helper()
	path := filepath.Join(vm.roots, run, keeperRoot, "k1", "keeper.sock")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		conn, acceptErr := l.Accept()
		if acceptErr != nil {
			return
		}
		_, _ = conn.Write(make([]byte, 2*outputLimit))
		_ = conn.Close()
	}()
}

func TestARemovalHangsUpAConnectionNobodyReads(t *testing.T) {
	table, vm := keeperHelpers(t)
	fillUnread(t, vm, "a")
	ref := helperStart("a", "one").GetHelper()
	if err := table.connectHelper(t.Context(), ref, "unread", keeperRoot+"/k1/keeper.sock"); err != nil {
		t.Fatal(err)
	}
	p, err := table.procs.get("unread")
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		p.stdout.mu.Lock()
		full := p.stdout.end()-p.stdout.read >= outputLimit
		p.stdout.mu.Unlock()
		if full {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the connection's stream did not fill")
		}
	}
	if err = table.quiesce(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	markParked(t, table, "a")
	if err = table.remove(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	within(t, "the connection's end after the removal", func() { <-p.done })
	if _, got, _, readErr := p.stdout.readAt(t.Context(), 0, 1<<10); readErr != nil || len(got) == 0 {
		t.Fatalf("what the stream held before the removal: %d bytes, %v", len(got), readErr)
	}
}

// keeperListener listens on k1/keeper.sock in helper a's root directory and
// accepts nothing itself.
func keeperListener(t *testing.T, vm *countedSlots) *net.UnixListener {
	t.Helper()
	path := filepath.Join(vm.roots, "a", keeperRoot, "k1", "keeper.sock")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

// dialledNothing fails the test once the ended call id left a connection
// or dialled l.
func dialledNothing(t *testing.T, table *slots, l *net.UnixListener, id string) {
	t.Helper()
	if _, err := table.procs.get(id); !errors.Is(err, errUnknown) {
		t.Fatalf("the ended call left a connection: %v", err)
	}
	_ = l.SetDeadline(time.Now().Add(200 * time.Millisecond))
	if conn, err := l.Accept(); err == nil {
		_ = conn.Close()
		t.Fatal("the ended call dialled the socket")
	}
}

func TestAConnectThatEndedWhileItWaitedDialsNothing(t *testing.T) {
	table, vm := keeperHelpers(t)
	l := keeperListener(t, vm)
	resolved := 0
	dialDir := table.system.dialDir
	table.system.dialDir = func(s *slot, dir string) string {
		resolved++
		return dialDir(s, dir)
	}
	s := table.byRun["a"]
	// As a freeze of the helper holds it.
	s.op.Lock()
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() {
		ended <- table.connectHelper(ctx, helperStart("a", "one").GetHelper(), "late", keeperRoot+"/k1/keeper.sock")
	}()
	parked(t, "the call", waitsFor("sync.(*RWMutex).RLock", "(*slots).connectHelper("))
	cancel()
	s.op.Unlock()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Fatalf("a call that ended while it waited: %v", err)
	}
	if resolved != 0 {
		t.Fatalf("the ended call resolved the socket's path %d times", resolved)
	}
	dialledNothing(t, table, l, "late")
}

func TestAConnectRefusesAHelperThatLeftWhileItWaited(t *testing.T) {
	for name, leave := range map[string]func(table *slots, s *slot){
		"a removal that ended": func(table *slots, s *slot) {
			table.mu.Lock()
			delete(table.byRun, s.rec.Run)
			table.mu.Unlock()
			s.gone = true
		},
		"a removal whose clear failed": func(_ *slots, s *slot) { s.state = slotRemoving },
	} {
		table, vm := keeperHelpers(t)
		listenAt(t, vm, "a")
		s := table.byRun["a"]
		s.op.Lock()
		ended := make(chan error, 1)
		go func() {
			ended <- table.connectHelper(t.Context(), helperStart("a", "one").GetHelper(), "x", keeperRoot+"/k1/keeper.sock")
		}()
		parked(t, "the call", waitsFor("sync.(*RWMutex).RLock", "(*slots).connectHelper("))
		leave(table, s)
		s.op.Unlock()
		if err := <-ended; !errors.Is(err, errStale) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestConnectWithAStaleHelperIsRefused(t *testing.T) {
	table, vm := keeperHelpers(t)
	listenAt(t, vm, "a")
	path := keeperRoot + "/k1/keeper.sock"
	for name, ref := range map[string]*guestpb.HelperRef{
		"an unknown run":        {RunId: "c", Generation: 3, Incarnation: "one"},
		"another generation":    {RunId: "a", Generation: 2, Incarnation: "one"},
		"another incarnation":   {RunId: "a", Generation: 3, Incarnation: "two"},
		"no run or incarnation": {},
	} {
		if err := table.connectHelper(t.Context(), ref, "x", path); !errors.Is(err, errStale) {
			t.Errorf("%s: %v", name, err)
		}
	}
	ref := helperStart("a", "one").GetHelper()
	if err := table.quiesce(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	if err := table.connectHelper(t.Context(), ref, "quiesced", path); err != nil {
		t.Fatalf("a quiesced helper's keeper: %v", err)
	}
	markParked(t, table, "a")
	if err := table.remove(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	if err := table.connectHelper(t.Context(), ref, "x", path); !errors.Is(err, errStale) {
		t.Errorf("a removed helper: %v", err)
	}
}

func TestConnectAnswersEachRefusalWithItsCode(t *testing.T) {
	table, vm := keeperHelpers(t)
	listenAt(t, vm, "a")
	ref := helperStart("a", "one").GetHelper()
	with := &service{procs: table.procs, helpers: table}
	without := &service{procs: table.procs}
	socket := keeperRoot + "/k1/keeper.sock"
	for name, c := range map[string]struct {
		call func(context.Context, *guestpb.ConnectRequest) (*guestpb.ConnectReply, error)
		req  *guestpb.ConnectRequest
		want codes.Code
	}{
		"Connect naming a helper": {with.Connect, &guestpb.ConnectRequest{Id: "x", Path: socket, Helper: ref}, codes.InvalidArgument},
		"a guest without helpers": {without.ConnectHelper, &guestpb.ConnectRequest{Id: "x", Path: socket, Helper: ref}, codes.FailedPrecondition},
		"an unknown helper":       {with.ConnectHelper, &guestpb.ConnectRequest{Id: "x", Path: socket, Helper: &guestpb.HelperRef{RunId: "c"}}, codes.FailedPrecondition},
		"no helper":               {with.ConnectHelper, &guestpb.ConnectRequest{Id: "x", Path: socket}, codes.FailedPrecondition},
		"a path outside":          {with.ConnectHelper, &guestpb.ConnectRequest{Id: "x", Path: "/run/cloudfield/coord.sock", Helper: ref}, codes.InvalidArgument},
		"nothing there":           {with.ConnectHelper, &guestpb.ConnectRequest{Id: "x", Path: keeperRoot + "/k2/keeper.sock", Helper: ref}, codes.NotFound},
		"a reserved id":           {with.ConnectHelper, &guestpb.ConnectRequest{Id: guest.MainID, Path: socket, Helper: ref}, codes.InvalidArgument},
		"a holder's id":           {with.ConnectHelper, &guestpb.ConnectRequest{Id: holderID("b"), Path: socket, Helper: ref}, codes.InvalidArgument},
		"the helper's own":        {with.ConnectHelper, &guestpb.ConnectRequest{Id: "ok", Path: socket, Helper: ref}, codes.OK},
	} {
		if _, err := c.call(t.Context(), c.req); status.Code(err) != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
}

func TestAHelpersViewMountsItsRootDirectoryFromItsOwn(t *testing.T) {
	table, _ := keeperHelpers(t)
	for _, run := range []string{"a", "b"} {
		s := table.byRun[run]
		s.cgroup = filepath.Join(slotCgroups, run)
		view := table.viewOf(s, 7, func(string) bool { return true }, nil, nil)
		found := false
		for _, b := range view.Binds {
			if b.Target == keeperRoot {
				found = true
				if b.Source != s.rootPrivate(0) || s.dialDir(keeperRoot) != b.Source || b.ReadOnly {
					t.Errorf("helper %s mounts %+v at %s", run, b, keeperRoot)
				}
			}
		}
		if !found {
			t.Errorf("helper %s has no %s of its own", run, keeperRoot)
		}
	}
	if table.byRun["a"].rootPrivate(0) == table.byRun["b"].rootPrivate(0) {
		t.Fatal("two helpers share a root directory")
	}
}
