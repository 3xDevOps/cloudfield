//go:build linux

package helper

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
)

// homeStart is a helper that gets the home /home/dev as its own layer, with
// a state directory of its own in it and a socket a loopback port reaches.
func homeStart(run string) *guestpb.StartHelperRequest {
	req := helperStart(run, "one")
	req.Sockets = []*guestpb.HelperSocket{{Port: guest.HelperPortBase, Path: "/run/agent-broker/broker.sock"}}
	req.Overlay = []string{"/home/dev"}
	req.Private = []string{"/home/dev/.agent/state"}
	req.Seed = []string{"/home/dev/.agent/state/config.json"}
	req.Loopbacks = []*guestpb.HelperLoopback{{Port: 47630, Path: "/run/agent-broker/broker.sock"}}
	req.Through = []string{"/home/dev/.agent/login.json", "/home/dev/.agent/other.json"}
	return req
}

// shows adds a directory of the helper's layer that it finds at at as well.
func shows(dir, at string) func(*guestpb.StartHelperRequest) {
	return func(r *guestpb.StartHelperRequest) {
		r.Shown = append(r.Shown, &guestpb.HelperShown{Dir: dir, At: at})
	}
}

func TestAHelpersViewBindsItsHomeShallowToDeep(t *testing.T) {
	cfg := guest.Config{Checkouts: []guest.CheckoutMount{{Key: "co", Target: "/home/dev/project"}}}
	table, err := newSlots(t.TempDir(), nil, cfg, (&countedSlots{}).system())
	if err != nil {
		t.Fatal(err)
	}
	// A directory of its own inside a mount of the VM that is bound again
	// comes after that mount.
	req := homeStart("a")
	req.Private = append(req.Private, "/home/dev/.local/bin/cache")
	req.Conversations = []string{"/home/dev/.agent/talks"}
	// The agent looks in its state directory for a directory of the home.
	shown := []slotShown{{Dir: "/home/dev/.agent/kept", At: "/home/dev/.agent/state/talks"}}
	req.Shown = []*guestpb.HelperShown{{Dir: shown[0].Dir, At: shown[0].At}}
	if err = table.start(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	s := table.byRun["a"]
	// A repeat of the start that names another directory changes nothing of
	// the helper, as with everything else a start names.
	req.Shown[0].Dir = "/home/dev/.agent/other"
	if err = table.start(t.Context(), req); err != nil || !slices.Equal(s.rec.Shown, shown) {
		t.Fatalf("a repeated start that names another shown directory: %v, and the helper is shown %+v", err, s.rec.Shown)
	}
	s.cgroup = filepath.Join(slotCgroups, "a")
	// What the VM has mounted: the home, a login file and a program
	// directory in it, the session's own state directory with a mount
	// inside, the checkout with one, and the guest's own.
	mounts := map[string]bool{}
	for _, point := range []string{
		"/", "/home/dev", "/home/dev/.agent/login.json", "/home/dev/.agent/account.json", "/home/dev/.local/bin",
		"/home/dev/.agent/talks/index.json",
		"/home/dev/.agent/state", "/home/dev/.agent/state/inner", "/home/dev/.agent/state/talks",
		"/home/dev/project", "/home/dev/project/vendor", privateDir + "/data", "/tmp",
	} {
		mounts[point] = true
	}
	isFile := func(point string) bool { return strings.HasSuffix(point, ".json") }
	view := table.viewOf(s, 7, func(string) bool { return true }, mounts, isFile)
	at := map[string]viewBind{}
	for i, b := range view.Binds {
		if _, twice := at[b.Target]; twice {
			t.Errorf("%s is bound twice", b.Target)
		}
		at[b.Target] = b
		for _, later := range view.Binds[i+1:] {
			if strings.HasPrefix(b.Target, later.Target+"/") {
				t.Errorf("%s is bound before %s, which then covers it", b.Target, later.Target)
			}
		}
	}
	if home := at["/home/dev"]; home.Source != s.overlay(0) || home.ReadOnly {
		t.Errorf("the home is bound as %+v, want the helper's own layer %s", home, s.overlay(0))
	}
	// A file passed through is the one the guest opened and bound for the
	// helper, to write, also where the VM has it mounted in place.
	for i, through := range []string{"/home/dev/.agent/login.json", "/home/dev/.agent/other.json"} {
		if b := at[through]; b.Source != s.through(i) || b.ReadOnly {
			t.Errorf("%s is bound as %+v, want %s, writable", through, b, s.through(i))
		}
	}
	// A file the VM has mounted in place that the helper does not write
	// through is the helper's own copy, to write.
	if b := at["/home/dev/.agent/account.json"]; b.Source != s.file("/home/dev/.agent/account.json") || b.ReadOnly || b.Source == s.file("/home/dev/.agent/login.json") {
		t.Errorf("the VM's file /home/dev/.agent/account.json is bound as %+v, want the helper's own %s, writable", b, s.file("/home/dev/.agent/account.json"))
	}
	// One in a conversation directory stays the VM's: the copy at a quiesce
	// reads the helper's layer.
	if b := at["/home/dev/.agent/talks/index.json"]; b.Source != "/home/dev/.agent/talks/index.json" || !b.ReadOnly {
		t.Errorf("the VM's file /home/dev/.agent/talks/index.json is bound as %+v, want itself, read-only", b)
	}
	if b := at["/home/dev/.local/bin"]; b.Source != "/home/dev/.local/bin" || !b.ReadOnly {
		t.Errorf("the VM's mount /home/dev/.local/bin is bound as %+v, want itself, read-only", b)
	}
	if state := at["/home/dev/.agent/state"]; state.Source != s.private(0) || state.ReadOnly {
		t.Errorf("the state directory is bound as %+v, want the helper's own %s", state, s.private(0))
	}
	// Where the session has the home's directory mounted in its state
	// directory, the helper finds its own layer's, as the guest bound it,
	// to write.
	if talks := at["/home/dev/.agent/state/talks"]; talks.Source != s.shown(0) || talks.ReadOnly {
		t.Errorf("the shown directory is bound as %+v, want %s, writable", talks, s.shown(0))
	}
	if tree := at["/home/dev/project"]; tree.Source == "/home/dev/project" || tree.ReadOnly {
		t.Errorf("the checkout is bound as %+v, want the helper's tree", tree)
	}
	for _, hidden := range []string{"/home/dev/.agent/state/inner", "/home/dev/project/vendor", privateDir + "/data", "/"} {
		if b, bound := at[hidden]; bound {
			t.Errorf("%s is bound as %+v, want it left out", hidden, b)
		}
	}
	// A helper without a layer over the home binds none of the VM's mounts
	// again: they are still there, read-only.
	plain := helperStart("b", "one")
	if err = table.start(t.Context(), plain); err != nil {
		t.Fatal(err)
	}
	b := table.byRun["b"]
	b.cgroup = filepath.Join(slotCgroups, "b")
	for _, bind := range table.viewOf(b, 7, func(string) bool { return true }, mounts, isFile).Binds {
		if bind.Target == "/home/dev" || strings.HasPrefix(bind.Target, "/home/dev/.") {
			t.Errorf("a helper without a layer binds %+v", bind)
		}
	}
}

func TestStartHelperRefusesStateOutsideWhatItNames(t *testing.T) {
	table, err := newSlots(t.TempDir(), nil, slotCheckouts, (&countedSlots{}).system())
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*guestpb.StartHelperRequest){
		"the root as a layer":                func(r *guestpb.StartHelperRequest) { r.Overlay = []string{"/"} },
		"a layer of the guest's own":         func(r *guestpb.StartHelperRequest) { r.Overlay = []string{privateDir + "/data"} },
		"a layer over the guest's own":       func(r *guestpb.StartHelperRequest) { r.Overlay = []string{filepath.Dir(privateDir)} },
		"a layer that is not clean":          func(r *guestpb.StartHelperRequest) { r.Overlay = []string{"/home/dev/../x"} },
		"a layer inside another":             func(r *guestpb.StartHelperRequest) { r.Overlay = []string{"/home/dev", "/home/dev/.agent"} },
		"a layer that is a private one too":  func(r *guestpb.StartHelperRequest) { r.Overlay = []string{"/home/dev/.agent/state"} },
		"a seed outside a private one":       func(r *guestpb.StartHelperRequest) { r.Seed = []string{"/home/dev/.agent/login.json"} },
		"a seed that is a private one":       func(r *guestpb.StartHelperRequest) { r.Seed = []string{"/home/dev/.agent/state"} },
		"a seed that climbs out":             func(r *guestpb.StartHelperRequest) { r.Seed = []string{"/home/dev/.agent/state/../login.json"} },
		"a path through that is a layer":     func(r *guestpb.StartHelperRequest) { r.Through = []string{"/home/dev"} },
		"a path through outside every layer": func(r *guestpb.StartHelperRequest) { r.Through = []string{"/etc/agent"} },
		"a path through that is not clean":   func(r *guestpb.StartHelperRequest) { r.Through = []string{"/home/dev/x/../../../etc"} },
		"a path through in a private one":    func(r *guestpb.StartHelperRequest) { r.Through = []string{"/home/dev/.agent/state/db"} },
		"a path through named twice": func(r *guestpb.StartHelperRequest) {
			r.Through = []string{"/home/dev/.agent/login.json", "/home/dev/.agent/login.json"}
		},
		"a path through without a layer at all": func(r *guestpb.StartHelperRequest) { r.Overlay = nil },
		"a loopback to the session's socket": func(r *guestpb.StartHelperRequest) {
			r.Loopbacks = []*guestpb.HelperLoopback{{Port: 47630, Path: "/run/cloudfield/coord3.sock"}}
		},
		"a loopback to no socket": func(r *guestpb.StartHelperRequest) {
			r.Loopbacks = []*guestpb.HelperLoopback{{Port: 47630, Path: "/run/agent-broker/other.sock"}}
		},
		"a loopback on port 0": func(r *guestpb.StartHelperRequest) {
			r.Loopbacks = []*guestpb.HelperLoopback{{Port: 0, Path: "/run/agent-broker/broker.sock"}}
		},
		"a loopback past the last port": func(r *guestpb.StartHelperRequest) {
			r.Loopbacks = []*guestpb.HelperLoopback{{Port: 1 << 16, Path: "/run/agent-broker/broker.sock"}}
		},
		"a loopback port named twice": func(r *guestpb.StartHelperRequest) {
			r.Loopbacks = append(r.Loopbacks, r.Loopbacks[0])
		},
		"a shown directory outside every layer":      shows("/etc/agent", "/home/dev/.agent/state/talks"),
		"a shown directory that is a layer":          shows("/home/dev", "/home/dev/.agent/state/talks"),
		"a shown directory that is not clean":        shows("/home/dev/x/../../../etc", "/home/dev/.agent/state/talks"),
		"a shown directory in a private one":         shows("/home/dev/.agent/state/kept", "/home/dev/.agent/state/talks"),
		"a shown directory that holds a private one": shows("/home/dev/.agent", "/home/dev/.agent/state/talks"),
		"a directory shown outside a private one":    shows("/home/dev/.agent/kept", "/home/dev/.agent/talks"),
		"a directory shown at a private one":         shows("/home/dev/.agent/kept", "/home/dev/.agent/state"),
		"a directory shown deeper in a private one":  shows("/home/dev/.agent/kept", "/home/dev/.agent/state/deep/talks"),
		"a directory shown at a path that climbs":    shows("/home/dev/.agent/kept", "/home/dev/.agent/state/../talks"),
		"a directory shown at a private one in another": func(r *guestpb.StartHelperRequest) {
			r.Private = append(r.Private, "/home/dev/.agent/state/inner")
			shows("/home/dev/.agent/kept", "/home/dev/.agent/state/inner")(r)
		},
		"two directories shown at one path": func(r *guestpb.StartHelperRequest) {
			shows("/home/dev/.agent/kept", "/home/dev/.agent/state/talks")(r)
			shows("/home/dev/.agent/more", "/home/dev/.agent/state/talks")(r)
		},
		"a shown directory inside another": func(r *guestpb.StartHelperRequest) {
			shows("/home/dev/.agent/kept", "/home/dev/.agent/state/talks")(r)
			shows("/home/dev/.agent/kept/sub", "/home/dev/.agent/state/sub")(r)
		},
		"a directory shown inside where another is shown": func(r *guestpb.StartHelperRequest) {
			r.Private = append(r.Private, "/home/dev/.agent/state/talks/own")
			shows("/home/dev/.agent/kept", "/home/dev/.agent/state/talks")(r)
			shows("/home/dev/.agent/more", "/home/dev/.agent/state/talks/own/more")(r)
		},
		"a directory shown over where another is shown": func(r *guestpb.StartHelperRequest) {
			r.Private = append(r.Private, "/home/dev/.agent/state/talks/own")
			shows("/home/dev/.agent/more", "/home/dev/.agent/state/talks/own/more")(r)
			shows("/home/dev/.agent/kept", "/home/dev/.agent/state/talks")(r)
		},
		"a shown directory without a layer at all": func(r *guestpb.StartHelperRequest) {
			r.Overlay, r.Through = nil, nil
			shows("/home/dev/.agent/kept", "/home/dev/.agent/state/talks")(r)
		},
		"more shown directories than a helper gets": func(r *guestpb.StartHelperRequest) {
			for i := range maxShown + 1 {
				shows("/home/dev/.agent/kept"+strconv.Itoa(i), "/home/dev/.agent/state/talks"+strconv.Itoa(i))(r)
			}
		},
	} {
		req := homeStart("a")
		change(req)
		if err = table.start(t.Context(), req); !errors.Is(err, errInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err = table.start(t.Context(), homeStart("a")); err != nil {
		t.Fatalf("the helper as it stands: %v", err)
	}
	// Each helper's loopback reaches a socket in its own directory.
	if err = table.start(t.Context(), homeStart("b")); err != nil {
		t.Fatal(err)
	}
	a, b := table.byRun["a"], table.byRun["b"]
	pathA, pathB := table.localSocket(a, a.rec.Loopbacks[0].Path), table.localSocket(b, b.rec.Loopbacks[0].Path)
	if pathA == pathB || !strings.HasPrefix(pathA, a.dir()+"/") || !strings.HasPrefix(pathB, b.dir()+"/") {
		t.Fatalf("the loopbacks relay to %s and %s, want one in each helper's own directory", pathA, pathB)
	}
}

func TestSeedsFillAHelpersPrivateDirectoryOnce(t *testing.T) {
	root := t.TempDir()
	state, own, outside := filepath.Join(root, "vm", "state"), filepath.Join(root, "own"), filepath.Join(root, "outside")
	for _, dir := range []string{filepath.Join(state, "cache"), own, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(state, "config.json"), "login")
	write(filepath.Join(state, "cache", "onboarding.json"), "done")
	if err := os.Chmod(filepath.Join(state, "config.json"), 0o640); err != nil {
		t.Fatal(err)
	}
	// An earlier start stopped while it wrote a seed.
	write(own+".seed", "log")
	write(filepath.Join(outside, "secret"), "not the session's")
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(state, "link")); err != nil {
		t.Fatal(err)
	}
	rec := slotRecord{Run: "a", UID: os.Getuid(), GID: os.Getgid(), Private: []string{state}}
	for _, f := range []string{"config.json", "cache/onboarding.json", "link", "missing.json"} {
		rec.Seed = append(rec.Seed, filepath.Join(state, f))
	}
	private := func(int) string { return own }
	if err := seedPrivate(rec, private); err != nil {
		t.Fatal(err)
	}
	read := func(rel string) string {
		data, err := os.ReadFile(filepath.Join(own, rel))
		if err != nil {
			return "<" + err.Error() + ">"
		}
		return string(data)
	}
	if got := []string{read("config.json"), read("cache/onboarding.json")}; !slices.Equal(got, []string{"login", "done"}) {
		t.Fatalf("the seeded files read %q", got)
	}
	for _, absent := range []string{"link", "missing.json"} {
		if _, err := os.Lstat(filepath.Join(own, absent)); err == nil {
			t.Errorf("%s was seeded", absent)
		}
	}
	if info, err := os.Stat(filepath.Join(own, "config.json")); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("the seeded file has mode %v, %v, want the VM's file's", info.Mode(), err)
	}
	if _, err := os.Lstat(own + ".seed"); err == nil {
		t.Error("a seed left the file it wrote first")
	}
	// The helper changed its copy and the VM its file: a repeat, as after a
	// guest restart, keeps the helper's.
	write(filepath.Join(own, "config.json"), "the helper's")
	write(filepath.Join(state, "config.json"), "the session's later one")
	if err := seedPrivate(rec, private); err != nil {
		t.Fatal(err)
	}
	if got := read("config.json"); got != "the helper's" {
		t.Fatalf("a repeated seed left %q in the helper's file", got)
	}
	// The helper put a link where a seed goes: nothing is written through it.
	if err := os.RemoveAll(filepath.Join(own, "cache")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(own, "cache")); err != nil {
		t.Fatal(err)
	}
	_ = seedPrivate(rec, private)
	if _, err := os.Lstat(filepath.Join(outside, "onboarding.json")); err == nil {
		t.Fatal("a seed was written through a link out of the private directory")
	}
}

func TestAHelpersOwnFileIsCopiedOnce(t *testing.T) {
	root := t.TempDir()
	from, to := filepath.Join(root, "account.json"), filepath.Join(root, "own")
	if err := os.WriteFile(from, []byte("the session's"), 0o640); err != nil {
		t.Fatal(err)
	}
	// An earlier start stopped while it wrote the copy.
	if err := os.WriteFile(to+".new", []byte("the ses"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ownFile(from, to); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(to)
	if data, readErr := os.ReadFile(to); err != nil || readErr != nil || string(data) != "the session's" || info.Mode().Perm() != 0o640 {
		t.Fatalf("the helper's copy reads %q with mode %v: %v, %v", data, info, err, readErr)
	}
	if _, err = os.Lstat(to + ".new"); err == nil {
		t.Fatal("the copy left the file it wrote first")
	}
	// The helper and the session each rewrite theirs: a later start keeps
	// both.
	if err = errors.Join(os.WriteFile(to, []byte("the helper's"), 0o640), os.WriteFile(from, []byte("the session's later one"), 0o640)); err != nil {
		t.Fatal(err)
	}
	if err = ownFile(from, to); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(to); string(data) != "the helper's" {
		t.Fatalf("a later start left %q in the helper's copy", data)
	}
	if err = ownFile(filepath.Join(root, "absent.json"), filepath.Join(root, "other")); err == nil {
		t.Fatal("a copy of a file the VM lacks")
	}
}

func TestAPathThroughIsARegularFileNoLinkLeadsTo(t *testing.T) {
	root := t.TempDir()
	home, outside := filepath.Join(root, "home"), filepath.Join(root, "outside")
	for _, dir := range []string{filepath.Join(home, ".agent", "talks"), outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{filepath.Join(home, ".agent", "login.json"), filepath.Join(outside, "login.json")} {
		if err := os.WriteFile(file, []byte("made-up login"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		filepath.Join(home, ".agent", "link.json"): filepath.Join(home, ".agent", "login.json"),
		filepath.Join(home, ".agent", "out.json"):  filepath.Join(outside, "login.json"),
		filepath.Join(home, "elsewhere"):           outside,
		filepath.Join(home, "same"):                filepath.Join(home, ".agent"),
		filepath.Join(home, "near"):                ".agent",
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	rec := slotRecord{Overlay: []string{home}}
	fd, err := openThrough(rec, filepath.Join(home, ".agent", "login.json"))
	if err != nil {
		t.Fatalf("a regular file: %v", err)
	}
	data, err := os.ReadFile("/proc/self/fd/" + strconv.Itoa(fd))
	_ = unix.Close(fd)
	if err != nil || string(data) != "made-up login" {
		t.Fatalf("the opened file reads %q, %v", data, err)
	}
	for name, rel := range map[string]string{
		"a directory":                   ".agent/talks",
		"a link to a file":              ".agent/link.json",
		"a link out of the directory":   ".agent/out.json",
		"a file behind a link out":      "elsewhere/login.json",
		"a file behind a link inside":   "same/login.json",
		"a file behind a relative link": "near/login.json",
		"a file the directory lacks":    ".agent/absent.json",
		"a file in a missing directory": ".other/login.json",
		"a file beneath a regular file": ".agent/login.json/x",
	} {
		rec.Through = []string{filepath.Join(home, rel)}
		if err = checkSlot(rec); !errors.Is(err, errInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The directory a helper is shown, and the one it is shown at, are reached
// by no link, whatever the helper left where the guest looks: a link or a
// file there refuses the placement and nothing is made behind it.
func TestAShownDirectoryIsReachedByNoLink(t *testing.T) {
	root := t.TempDir()
	own, outside := filepath.Join(root, "own"), filepath.Join(root, "outside")
	for _, dir := range []string{own, outside} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A directory that is missing is made, its parents too, for the owner
	// alone; one that is there is opened as it is.
	for range 2 {
		fd, err := ownDir(own, ".agent/kept")
		if err != nil {
			t.Fatal(err)
		}
		var st, there unix.Stat_t
		err = errors.Join(unix.Fstat(fd, &st), unix.Stat(filepath.Join(own, ".agent/kept"), &there), unix.Close(fd))
		if err != nil || st.Ino != there.Ino || st.Mode&unix.S_IFMT != unix.S_IFDIR {
			t.Fatalf("the opened directory is %+v, the one at its path %+v, %v", st, there, err)
		}
		for _, made := range []string{".agent", ".agent/kept"} {
			if info, statErr := os.Stat(filepath.Join(own, made)); statErr != nil || info.Mode().Perm() != 0o700 {
				t.Fatalf("%s was made as %v, %v, want mode 0700", made, info, statErr)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(own, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"out": outside, "dangling": filepath.Join(outside, "absent"), "near": ".agent"} {
		if err := os.Symlink(target, filepath.Join(own, link)); err != nil {
			t.Fatal(err)
		}
	}
	for name, rel := range map[string]string{
		"a link out of the directory":          "out",
		"a link to nothing":                    "dangling",
		"a link inside the directory":          "near",
		"a regular file":                       "file",
		"a directory behind a link out":        "out/talks",
		"a directory behind a link to nothing": "dangling/talks",
		"a directory behind a link inside":     "near/talks",
		"a directory beneath a regular file":   "file/talks",
	} {
		if fd, err := ownDir(own, rel); !errors.Is(err, errInvalid) {
			_ = unix.Close(fd)
			t.Errorf("%s: %v", name, err)
		}
		// The same in the VM's own directory refuses a start, which asks
		// before anything of the helper is recorded.
		err := checkShown(slotRecord{Overlay: []string{own}}, filepath.Join(own, rel))
		if !errors.Is(err, errInvalid) || !strings.Contains(err.Error(), "is reached through a link or is no directory") {
			t.Errorf("a start shown %s: %v", name, err)
		}
	}
	for _, rel := range []string{".agent/kept", ".agent/absent", "absent/kept"} {
		if err := checkShown(slotRecord{Overlay: []string{own}}, filepath.Join(own, rel)); err != nil {
			t.Errorf("a start shown %s, which no link leads to: %v", rel, err)
		}
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("outside the directory there is now %v, %v", entries, err)
	}
	if entries, err := os.ReadDir(filepath.Join(own, ".agent")); err != nil || len(entries) != 1 {
		t.Fatalf("the directory a link names holds %v, %v", entries, err)
	}
}

func TestAStartTheVMRefusesLeavesNoHelper(t *testing.T) {
	records, vm := t.TempDir(), &countedSlots{refuse: fmt.Errorf("%w: no such file", errInvalid)}
	table, err := newSlots(records, nil, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	if err = table.start(t.Context(), homeStart("a")); !errors.Is(err, errInvalid) {
		t.Fatalf("a start the VM refuses: %v", err)
	}
	if _, statErr := os.Stat(slotRecordPath(records, "a")); statErr == nil || len(table.byRun) != 0 || len(vm.placed) != 0 {
		t.Fatalf("the refused start left a record, a helper or a placement: %v, %v", table.byRun, vm.placed)
	}
	vm.refuse = nil
	if err = table.start(t.Context(), homeStart("a")); err != nil || len(vm.placed) != 1 {
		t.Fatalf("the same helper once the VM takes it: %v, placed %v", err, vm.placed)
	}
}
