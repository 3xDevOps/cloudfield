//go:build kvm

package vm

import (
	"database/sql"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	_ "modernc.org/sqlite"
)

const (
	// askBroker sends a line to the made-up agent's login broker on the
	// loopback port and prints the answer.
	askBroker = `perl -MIO::Socket::INET -e 'alarm 20; for (1..100) { if ($s = IO::Socket::INET->new("127.0.0.1:47630")) { print $s "hello\n"; $a = <$s>; if (defined $a) { print $a; exit 0 } } select(undef, undef, undef, 0.1) } die "no answer: $!"'`
	// useDatabase adds a row to the made-up agent's database and prints how
	// many it holds.
	useDatabase = `CLOUDFIELD_VM_TEST_HELPER_DB="$HOME/.agent/state/agent.db" /opt/cloudfield-vmtest -test.run '^TestKVMHelperDatabaseNow$' -test.v 2>&1 | grep '^rows '`
	// renewLogins is what the made-up agent does to renew a login: it
	// writes a new file beside the old one, cannot rename it over a file
	// that is mounted, and rewrites the old one in place.
	renewLogins = `cd "$HOME/.agent" && for f in login/token.json pinned.json; do echo %[1]s > $f.new && if mv $f.new $f 2>/dev/null; then echo "renamed $f"; else cat $f.new > $f; fi; done`
	// renewAccount is the same for the made-up agent's account file.
	renewAccount = `cd "$HOME/.agent" && echo %[1]s > account.json.new && if mv account.json.new account.json 2>/dev/null; then echo renamed; else cat account.json.new > account.json; fi`
)

// TestKVMHelperDatabaseNow runs inside a VM as the made-up agent: it keeps
// a database in WAL mode, which works only on a disk of the VM's.
func TestKVMHelperDatabaseNow(t *testing.T) {
	path := os.Getenv("CLOUDFIELD_VM_TEST_HELPER_DB")
	if path == "" {
		t.Skip("runs inside a VM for TestKVMHelperKeepsItsAgentsStateBesideItsSession")
	}
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var mode string
	if err = db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal mode %q, %v", mode, err)
	}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS talks (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO talks DEFAULT VALUES"); err != nil {
		t.Fatal(err)
	}
	// A second connection reads through the shared memory of the first.
	other, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	var rows int
	if err = other.QueryRow("SELECT count(*) FROM talks").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	fmt.Printf("rows %d\n", rows)
}

// TestKVMHelperKeepsItsAgentsStateBesideItsSession boots one session VM
// with a made-up agent's home: two made-up login files, one of them mounted
// in place, an account file mounted in place, conversations, and a state
// directory that is the session's own. Two helpers get the home through a
// layer, the state directory as their own with the session's config file,
// the two login files as the session has them, the account file as a copy
// of their own, and the agent's login broker on a loopback port. All
// of it stands after the VM boots again and the helpers start again, and
// goes with each helper, whose transcript the guest copies into the home
// first.
func TestKVMHelperKeepsItsAgentsStateBesideItsSession(t *testing.T) {
	h := newCheckoutHost(t)
	h.e.cfg.Helpers = true
	ws := domain.WorkspaceID("wshelperstate")
	base := h.workspace(t, ws, 20)
	key := fmt.Sprintf("run-vmhstate-%x", time.Now().Unix())
	rt := &Runtime{vms: h.e}

	src := filepath.Join(filepath.Dir(h.repos), "src-helper-state")
	t.Cleanup(func() { _ = os.RemoveAll(src) })
	home, state := filepath.Join(src, "home"), filepath.Join(src, "state")
	writeHome(t, home, map[string]string{
		".agent/login/token.json": "token-1\n", ".agent/pinned.json": "pin-1\n",
		".agent/talks/one.txt": "talk-1\n", ".agent/notes.txt": "notes-1\n",
		".agent/account.json": "account-1\n", ".agent/talks/old.txt": "old-1\n",
		".agent/kept/session.jsonl": "session-kept\n",
	})
	for _, dir := range []string{filepath.Join(home, ".agent/state"), filepath.Join(state, "0/talks")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{".agent/link.json": "pinned.json", ".agent/kept-link": "kept"} {
		if err := os.Symlink(target, filepath.Join(home, link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{home, state} {
		err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Lchown(path, 1000, 1000)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const vmHome = "/home/cloudfield"
	h.session(t, ws, key, base,
		runtime.Mount{HostPath: home, ContainerPath: vmHome},
		runtime.Mount{HostPath: home, Subpath: ".agent/pinned.json", ContainerPath: vmHome + "/.agent/pinned.json"},
		runtime.Mount{HostPath: home, Subpath: ".agent/account.json", ContainerPath: vmHome + "/.agent/account.json"},
		runtime.Mount{HostPath: state, Subpath: "0", ContainerPath: vmHome + "/.agent/state", Kind: runtime.MountState},
		// The made-up agent looks in its state directory for transcripts
		// the home keeps, as oh-my-pi does in its data directory.
		runtime.Mount{HostPath: home, Subpath: ".agent/kept", ContainerPath: vmHome + "/.agent/state/talks"},
		runtime.Mount{HostPath: self, ContainerPath: "/opt/cloudfield-vmtest", ReadOnly: true},
	)
	v := &helperVM{h: h, rt: rt, key: key, refs: map[string]guest.HelperRef{}}
	v.sh(t, "", `echo config-1 > "$HOME/.agent/state/config.json" && echo session > "$HOME/.agent/state/own.txt"`)

	sockets := t.TempDir()
	specs := map[string]guest.HelperSpec{}
	for i, name := range []string{"a", "b"} {
		specs[name] = guest.HelperSpec{
			Ref:       guest.HelperRef{Run: "h" + name, Generation: 1, Incarnation: "one"},
			Trees:     []guest.HelperTree{{Key: "t" + name, ParentKey: key, Commit: base, Branch: "task/" + name}},
			Sockets:   []guest.Socket{{Port: guest.HelperPortBase + uint32(i), Path: "/run/agent-broker/broker.sock"}},
			Private:   []string{vmHome + "/.agent/state"},
			Overlay:   []string{vmHome},
			Seed:      []string{vmHome + "/.agent/state/config.json", vmHome + "/.agent/state/absent.json"},
			Through:   []string{vmHome + "/.agent/login/token.json", vmHome + "/.agent/pinned.json"},
			Loopbacks: []guest.Loopback{{Port: 47630, Path: "/run/agent-broker/broker.sock"}},
			// The made-up agent keeps its conversations here.
			Conversations: []string{vmHome + "/.agent/talks", vmHome + "/.agent/kept", vmHome + "/.agent/absent/made"},
			// It writes some of them in its state directory, where the
			// helper finds its layer's directory: one the home has, and one
			// it lacks, which the guest makes in the layer.
			Shown: []guest.HelperShown{
				{Dir: vmHome + "/.agent/kept", At: vmHome + "/.agent/state/talks"},
				{Dir: vmHome + "/.agent/absent/made", At: vmHome + "/.agent/state/made"},
			},
			UID: 1000, GID: 1000,
		}
		namedSocket(t, filepath.Join(sockets, name+".sock"), name)
	}
	// start is what a caller does at first and again after a boot.
	start := func() {
		t.Helper()
		if v.client, err = rt.HelperClient(t.Context(), domain.RunID(key)); err != nil {
			t.Fatal(err)
		}
		if v.git, err = rt.Git(t.Context(), domain.RunID(key)); err != nil {
			t.Fatal(err)
		}
		for name, s := range specs {
			if err = rt.LinkHelperSockets(domain.RunID(key), map[uint32]string{s.Sockets[0].Port: filepath.Join(sockets, name+".sock")}); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err = v.client.StartHelper(t.Context(), s); err != nil {
					t.Fatal(err)
				}
				if err = v.git.Cut(t.Context(), s.Ref, s.Trees[0].Key); err != nil {
					t.Fatal(err)
				}
			}
			v.refs[s.Ref.Run] = s.Ref
		}
	}
	start()
	info, err := v.client.Ping(t.Context())
	if err != nil || !info.HelperShown || !slices.Equal(info.HelperLacks, []string{guest.HelperLacksDocker, guest.HelperLacksLiveDiff}) {
		t.Fatalf("the guest says %+v of what a helper gets and lacks, %v", info, err)
	}
	// A helper writes through nothing but a regular file the VM has, which
	// no link leads to, and is shown no directory of the home that a link
	// leads to; a refused start leaves no helper.
	for name, change := range map[string]func(*guest.HelperSpec){
		"writes through a directory":    func(s *guest.HelperSpec) { s.Through = []string{vmHome + "/.agent/talks"} },
		"writes through a link":         func(s *guest.HelperSpec) { s.Through = []string{vmHome + "/.agent/link.json"} },
		"writes through a missing file": func(s *guest.HelperSpec) { s.Through = []string{vmHome + "/.agent/absent.json"} },
		"is shown what a link leads to": func(s *guest.HelperSpec) {
			s.Shown = []guest.HelperShown{{Dir: vmHome + "/.agent/kept-link", At: vmHome + "/.agent/state/talks"}}
		},
	} {
		refused := specs["a"]
		refused.Ref.Run, refused.Trees = "hx", []guest.HelperTree{{Key: "tx", ParentKey: key, Commit: base, Branch: "task/x"}}
		refused.Sockets = []guest.Socket{{Port: guest.HelperPortBase + 9, Path: "/run/agent-broker/broker.sock"}}
		change(&refused)
		if err = v.client.StartHelper(t.Context(), refused); err == nil {
			t.Fatalf("a helper started that %s", name)
		}
	}
	if samples, statsErr := v.client.HelperStats(t.Context()); statsErr != nil || len(samples) != 2 {
		t.Fatalf("after the refused starts the VM holds %+v, %v", samples, statsErr)
	}

	host := func(rel string) string {
		t.Helper()
		data, readErr := os.ReadFile(filepath.Join(home, rel))
		if readErr != nil {
			t.Fatal(readErr)
		}
		return strings.TrimSpace(string(data))
	}
	const logins = `cat "$HOME/.agent/login/token.json" "$HOME/.agent/pinned.json"`
	// everyone reads what the session, both helpers and the host have of
	// the agent's logins.
	everyone := func(want string) {
		t.Helper()
		for _, run := range []string{"", "ha", "hb"} {
			if got := v.sh(t, run, logins); got != want {
				t.Fatalf("%q reads %q of the logins, want %q", run, got, want)
			}
		}
		if got := host(".agent/login/token.json") + "\n" + host(".agent/pinned.json"); got != want {
			t.Fatalf("the host reads %q of the logins, want %q", got, want)
		}
	}
	everyone("token-1\npin-1")

	// Helper a's agent renews both logins: the rename over each fails and
	// the rewrite in place reaches everyone. The session's agent does the
	// same to the one mounted in place.
	if got := v.sh(t, "ha", fmt.Sprintf(renewLogins, "two")); got != "" {
		t.Fatalf("helper a replaced a login it writes through: %s", got)
	}
	everyone("two\ntwo")
	v.sh(t, "", `echo three > "$HOME/.agent/pinned.json" && echo three > "$HOME/.agent/login/token.json"`)
	everyone("three\nthree")

	// The account file is mounted in place in the session and no helper
	// writes through it: helper a's agent rewrites a copy of its own.
	if got := v.sh(t, "ha", fmt.Sprintf(renewAccount, "account-a")); got != "" {
		t.Fatalf("helper a replaced a file that is mounted: %s", got)
	}
	accounts := func() {
		t.Helper()
		for run, want := range map[string]string{"": "account-1", "ha": "account-a", "hb": "account-1"} {
			if got := v.sh(t, run, `cat "$HOME/.agent/account.json"`); got != want {
				t.Fatalf("%q reads %q of the account file, want %q", run, got, want)
			}
		}
		if got := host(".agent/account.json"); got != "account-1" {
			t.Fatalf("the host reads %q of the account file", got)
		}
	}
	accounts()

	// What a helper writes elsewhere in the home is its own: the file it
	// left beside a login, its conversation, a new file.
	for _, name := range []string{"a", "b"} {
		v.sh(t, "h"+name, fmt.Sprintf(`echo %[1]s > "$HOME/.agent/notes.txt" && echo %[1]s > "$HOME/made.txt" && echo %[1]s > "$HOME/.agent/talks/one.txt" && echo %[1]s-transcript > "$HOME/.agent/talks/%[1]s.jsonl" && echo %[1]s > "$HOME/.agent/login/beside.json" && chmod 640 "$HOME/.agent/talks/old.txt"`, name))
		// Its conversations also go in directories the home does not have
		// yet, with modes of their own.
		v.sh(t, "h"+name, fmt.Sprintf(`d="$HOME/.agent/talks/new-%[1]s" && mkdir -p "$d/deeper" && chmod 750 "$d" && chmod 711 "$d/deeper" && echo %[1]s-new > "$d/one.txt" && echo %[1]s-deeper > "$d/deeper/two.txt"`, name))
		// A helper can neither move nor remove a directory it is shown its
		// layer at, which is a mount in each of its processes. The commands
		// that follow find it as it was.
		if got := v.sh(t, "h"+name, `cd "$HOME/.agent/state" && { mv talks talks.aside 2>/dev/null && echo moved talks; mv made made.aside 2>/dev/null && echo moved made; rmdir made 2>/dev/null && echo removed made; ls -d talks.aside made.aside 2>/dev/null; true; }`); got != "" {
			t.Fatalf("helper %s changed where it is shown its layer: %s", name, got)
		}
		// What its agent writes in its state directory, where it is shown
		// its layer, it reads back under the home's name.
		v.sh(t, "h"+name, fmt.Sprintf(`echo %[1]s-kept > "$HOME/.agent/state/talks/%[1]s.jsonl" && echo %[1]s-made > "$HOME/.agent/state/made/%[1]s.txt"`, name))
	}
	// shown is what each helper finds where it is shown its layer, and what
	// the session and the host have of that before a copy: nothing.
	shown := func() {
		t.Helper()
		for _, name := range []string{"a", "b"} {
			want := strings.Join([]string{name + "-kept", name + "-kept", name + "-made", name + "-made", "session-kept", name + ".jsonl session.jsonl"}, "\n")
			if got := v.sh(t, "h"+name, fmt.Sprintf(`cat "$HOME/.agent/state/talks/%[1]s.jsonl" "$HOME/.agent/kept/%[1]s.jsonl" "$HOME/.agent/state/made/%[1]s.txt" "$HOME/.agent/absent/made/%[1]s.txt" "$HOME/.agent/state/talks/session.jsonl"; ls "$HOME/.agent/state/talks" | tr '\n' ' '`, name)); got != want {
				t.Fatalf("helper %s reads\n%s\nwhere it is shown its layer, want\n%s", name, got, want)
			}
		}
		if got := v.sh(t, "", `ls "$HOME/.agent/kept" | tr '\n' ' '; ls "$HOME/.agent/state/talks" | tr '\n' ' '; ls -d "$HOME/.agent/absent" "$HOME/.agent/state/made" 2>/dev/null | grep -c .; true`); got != "session.jsonl session.jsonl 0" {
			t.Fatalf("the session reads %q of what the helpers wrote where they are shown their layers", got)
		}
		if entries, readErr := os.ReadDir(filepath.Join(home, ".agent/kept")); readErr != nil || len(entries) != 1 {
			t.Fatalf("the host home holds %v, %v of what the helpers wrote where they are shown their layers", entries, readErr)
		}
		if _, statErr := os.Lstat(filepath.Join(home, ".agent/absent")); statErr == nil {
			t.Fatal("a directory the guest made in a helper's layer reached the host")
		}
	}
	// A layer holds all of a file its helper changed only the mode of: the
	// copy of the conversations reads the layer's files.
	if code, got := v.run(t, "", "0:0", "cat /run/cloudfield-guest/data/helpers/ha.overlay/0/upper/.agent/talks/old.txt"); code != 0 || got != "old-1" {
		t.Fatalf("helper a's layer holds %q of a file it changed the mode of (exit %d)", got, code)
	}
	// Its state directory starts with the session's config file, and its
	// database works there.
	for _, name := range []string{"a", "b"} {
		if got := v.sh(t, "h"+name, `cat "$HOME/.agent/state/config.json"; ls "$HOME/.agent/state" | tr '\n' ' '`); got != "config-1\nconfig.json made talks" {
			t.Fatalf("helper %s starts with %q in its state directory", name, got)
		}
		v.sh(t, "h"+name, fmt.Sprintf(`echo config-%s > "$HOME/.agent/state/config.json"`, name))
		if got := v.sh(t, "h"+name, useDatabase); got != "rows 1" {
			t.Fatalf("helper %s's database: %q", name, got)
		}
	}
	// own is what stays each helper's and what stays the session's.
	own := func() {
		t.Helper()
		for _, name := range []string{"a", "b"} {
			want := strings.Join([]string{name, name, name, name, "config-" + name, name + " answers hello"}, "\n")
			if got := v.sh(t, "h"+name, `cat "$HOME/.agent/notes.txt" "$HOME/made.txt" "$HOME/.agent/talks/one.txt" "$HOME/.agent/login/beside.json" "$HOME/.agent/state/config.json" && `+askBroker); got != want {
				t.Fatalf("helper %s reads\n%s\nwant\n%s", name, got, want)
			}
		}
		if got := v.sh(t, "", `cat "$HOME/.agent/notes.txt" "$HOME/.agent/talks/one.txt" "$HOME/.agent/state/config.json" "$HOME/.agent/state/own.txt"; ls -d "$HOME/made.txt" "$HOME"/.agent/talks/*.jsonl "$HOME"/.agent/login/*.new "$HOME/.agent/login/beside.json" "$HOME/.agent/state/agent.db" 2>/dev/null | grep -c .; true`); got != "notes-1\ntalk-1\nconfig-1\nsession\n0" {
			t.Fatalf("the session reads %q of what the helpers wrote", got)
		}
		if got := host(".agent/notes.txt") + " " + host(".agent/talks/one.txt"); got != "notes-1 talk-1" {
			t.Fatalf("the host reads %q of files a helper wrote in its layer", got)
		}
		for _, made := range []string{"made.txt", ".agent/talks/a.jsonl", ".agent/talks/b.jsonl", ".agent/login/beside.json", ".agent/login/token.json.new", ".agent/pinned.json.new", ".agent/account.json.new"} {
			if _, statErr := os.Stat(filepath.Join(home, made)); statErr == nil {
				t.Fatalf("%s, which a helper made in its layer, reached the host", made)
			}
		}
		// The session reaches no helper's broker port.
		if code, out := v.run(t, "", "", `perl -MIO::Socket::INET -e 'exit(IO::Socket::INET->new("127.0.0.1:47630") ? 0 : 1)'`); code == 0 {
			t.Fatalf("the session connects to a helper's loopback port: %s", out)
		}
	}
	own()
	shown()

	// The VM boots again: the helpers start again and find what they had.
	run := domain.RunID(key)
	h.git.StopDiffWatch(run)
	if err = h.e.stop(t.Context(), key, time.Second); err != nil {
		t.Fatal(err)
	}
	if err = h.e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if err = h.git.StartDiffWatch(t.Context(), ws, run); err != nil {
		t.Fatal(err)
	}
	start()
	everyone("three\nthree")
	accounts()
	own()
	shown()
	for _, name := range []string{"a", "b"} {
		if got := v.sh(t, "h"+name, useDatabase); got != "rows 2" {
			t.Fatalf("helper %s's database after the boot: %q", name, got)
		}
	}
	if got := v.sh(t, "hb", fmt.Sprintf(renewLogins, "four")); got != "" {
		t.Fatalf("helper b replaced a login it writes through: %s", got)
	}
	everyone("four\nfour")

	// Each helper goes: the guest copies its transcript into the home first,
	// keeps the files the session has under the same names as the helper's,
	// and nothing of the helper stays in the VM.
	for name, s := range specs {
		if err = v.client.QuiesceHelper(t.Context(), s.Ref); err != nil {
			t.Fatal(err)
		}
		if _, err = v.git.Park(t.Context(), s.Ref, s.Trees[0].Key, true); err != nil {
			t.Fatal(err)
		}
		if err = v.client.RemoveHelper(t.Context(), s.Ref); err == nil {
			t.Fatalf("helper %s was removed before its conversations were copied", name)
		}
		for range 2 {
			copied, copyErr := v.client.CopyHelperHome(t.Context(), s.Ref, false)
			talks := vmHome + "/.agent/talks/"
			if copyErr != nil || !slices.Equal(copied.Copied, []string{
				vmHome + "/.agent/absent/made/" + name + ".txt", vmHome + "/.agent/kept/" + name + ".jsonl",
				talks + name + ".jsonl", talks + "new-" + name + "/deeper/two.txt", talks + "new-" + name + "/one.txt",
			}) ||
				!slices.Equal(copied.Kept, []string{vmHome + "/.agent/talks/old.txt", vmHome + "/.agent/talks/one.txt"}) || len(copied.Refused) != 0 || copied.Dropped {
				t.Fatalf("the copy of helper %s's conversations: %+v, %v", name, copied, copyErr)
			}
		}
		if err = v.client.RemoveHelper(t.Context(), s.Ref); err != nil {
			t.Fatal(err)
		}
		transcript, statErr := os.Stat(filepath.Join(home, ".agent/talks", name+".jsonl"))
		if statErr != nil || transcript.Sys().(*syscall.Stat_t).Uid != 1000 || host(".agent/talks/"+name+".jsonl") != name+"-transcript" {
			t.Fatalf("the host home holds %v, %v of helper %s's transcript", transcript, statErr, name)
		}
		// What the helper's agent wrote in its state directory is in the
		// home under the home's name, also where the home had no such
		// directory, and the session finds it where its own agent looks.
		if got := host(".agent/kept/"+name+".jsonl") + " " + host(".agent/absent/made/"+name+".txt"); got != name+"-kept "+name+"-made" {
			t.Fatalf("the host home holds %q of what helper %s wrote where it is shown its layer", got, name)
		}
		if got := v.sh(t, "", fmt.Sprintf(`cat "$HOME/.agent/state/talks/%s.jsonl"`, name)); got != name+"-kept" {
			t.Fatalf("the session reads %q of helper %s's transcript where its agent looks", got, name)
		}
		// The directories the copy made are the home owner's, with the
		// modes the helper gave them, for the session and on the host.
		made := ".agent/talks/new-" + name
		if got := v.sh(t, "", fmt.Sprintf(`d="$HOME/%s" && cat "$d/one.txt" "$d/deeper/two.txt" && stat -c '%%u:%%g %%a' "$d" "$d/deeper"`, made)); got != name+"-new\n"+name+"-deeper\n1000:1000 750\n1000:1000 711" {
			t.Fatalf("the session reads %q of the directories helper %s's copy made", got, name)
		}
		owner, statErr := os.Stat(filepath.Join(home, ".agent/talks"))
		if statErr != nil {
			t.Fatal(statErr)
		}
		for dir, mode := range map[string]os.FileMode{made: 0o750, made + "/deeper": 0o711} {
			info, dirErr := os.Stat(filepath.Join(home, dir))
			if dirErr != nil || info.Mode().Perm() != mode || info.Sys().(*syscall.Stat_t).Uid != 1000 || info.Sys().(*syscall.Stat_t).Gid != owner.Sys().(*syscall.Stat_t).Gid {
				t.Fatalf("the host home holds %s as %v, %v, want mode %v and the owner of the directory it is in", dir, info, dirErr, mode)
			}
		}
		if got := host(made+"/one.txt") + " " + host(made+"/deeper/two.txt"); got != name+"-new "+name+"-deeper" {
			t.Fatalf("the host home holds %q in the directories helper %s's copy made", got, name)
		}
	}
	if got := v.sh(t, "", `cat "$HOME/.agent/talks/a.jsonl" "$HOME/.agent/talks/b.jsonl" "$HOME/.agent/talks/one.txt" "$HOME/.agent/talks/old.txt"; ls -A "$HOME/.agent/talks" | wc -l`); got != "a-transcript\nb-transcript\ntalk-1\nold-1\n6" {
		t.Fatalf("the session reads %q of the conversations", got)
	}
	_, left := v.run(t, "", "0:0", `ls -d /run/cloudfield-guest/helpers/h* /run/cloudfield-guest/data/helpers/h* /sys/fs/cgroup/session/helpers/*/ 2>/dev/null | grep -c .; grep -c -e cloudfield-guest/helpers/ -e cloudfield-helpers/ /proc/self/mountinfo; ls /sys/class/net | grep -c '^helper'`)
	if left != "0\n0\n0" {
		t.Fatalf("the helpers left a directory, a mount or a link: %s", left)
	}
	if got := v.sh(t, "", logins+` && cat "$HOME/.agent/notes.txt" "$HOME/.agent/state/config.json" "$HOME/.agent/account.json"`); got != "four\nfour\nnotes-1\nconfig-1\naccount-1" {
		t.Fatalf("after the helpers went the session reads %q", got)
	}
}
