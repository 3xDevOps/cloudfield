//go:build kvm

package vm

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// helperVM is a session VM that runs helpers beside its session.
type helperVM struct {
	h      *checkoutHost
	rt     *Runtime
	key    string
	client *guest.Client
	git    *guest.Git
	n      int
	// refs is the life each helper run has now.
	refs map[string]guest.HelperRef
}

// run runs script in the helper run, or in the session for an empty run,
// as user, and returns its exit code and output.
func (v *helperVM) run(t *testing.T, run, user, script string) (int, string) {
	t.Helper()
	v.n++
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if run != "" {
		// The record holds a helper's environment from its start on, and
		// no process starts in one without.
		if err := v.h.e.setHelperEnv(ctx, execPlace{key: v.key, helper: v.refs[run]}, []string{"HELPERS_TEST_RUN=" + run}, nil, false); err != nil {
			t.Fatal(err)
		}
	}
	p, att, err := v.h.e.spawn(ctx, v.key, guest.ProcessSpec{
		ID: fmt.Sprintf("helpers-test-%d", v.n), Argv: []string{"/bin/sh", "-c", script}, Dir: "/workspace", User: user, Helper: v.refs[run], Lossless: true,
	})
	if err != nil {
		t.Fatalf("%s in %q: %v", script, run, err)
	}
	defer func() { _ = att.Close() }()
	if err = p.CloseStdin(ctx); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := readLimited(ctx, att)
	if err != nil {
		t.Fatalf("%s in %q: %v: %s%s", script, run, err, out, errOut)
	}
	code, err := p.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return code, strings.TrimSpace(out + errOut)
}

func (v *helperVM) sh(t *testing.T, run, script string) string {
	t.Helper()
	code, out := v.run(t, run, "", script)
	if code != 0 {
		t.Fatalf("%s in %q: %d: %s", script, run, code, out)
	}
	return out
}

// namedSocket serves a host socket that answers every line with name.
func namedSocket(t *testing.T, path, name string) net.Listener {
	t.Helper()
	_ = os.Remove(path)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			line, _ := bufio.NewReader(conn).ReadString('\n')
			_, _ = fmt.Fprintf(conn, "%s answers %s\n", name, strings.TrimSpace(line))
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

const (
	// askSocket sends a line to the helper's socket and prints the answer,
	// trying again while the socket refuses, as a coordination client does.
	askSocket = `perl -MIO::Socket::UNIX -e 'alarm 20; for (1..100) { if ($s = IO::Socket::UNIX->new(Peer => "/run/cloudfield/coord3.sock")) { print $s "hello\n"; $a = <$s>; if (defined $a) { print $a; exit 0 } } select(undef, undef, undef, 0.1) } die "no answer: $!"'`
	// servePort answers every connection to 127.0.0.1:3000 with a name.
	servePort = `nohup perl -MIO::Socket::INET -e '$l = IO::Socket::INET->new(Listen => 5, LocalAddr => "127.0.0.1:3000", ReuseAddr => 1) or die "listen: $!"; while ($c = $l->accept) { print $c "%s\n"; close $c }' >/tmp/server.log 2>&1 &
for i in $(seq 50); do perl -MIO::Socket::INET -e 'exit(IO::Socket::INET->new("127.0.0.1:3000") ? 0 : 1)' && exit 0; sleep 0.1; done; cat /tmp/server.log; exit 1`
	askPort = `perl -MIO::Socket::INET -e 'alarm 20; $s = IO::Socket::INET->new("127.0.0.1:3000") or die "connect: $!"; print scalar <$s>'`
	// processes prints the command line of every process the caller sees.
	processes = `for p in /proc/[0-9]*; do tr '\0' ' ' <$p/cmdline 2>/dev/null; echo; done`
)

// TestKVMHelpersRunApartBesideTheirSession boots one session VM and runs
// two helpers of that session beside it, with made-up trees, sockets and
// files: each gets its own branch, tree, /tmp, port 3000, socket and
// counters, and one ends, with a process that left its session, while the
// other goes on. A VM booted with the switch off refuses helpers and runs
// its session as before.
func TestKVMHelpersRunApartBesideTheirSession(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wshelpers")
	base := h.workspace(t, ws, 20)
	prefix := fmt.Sprintf("run-vmhelp-%x", time.Now().Unix())
	rt := &Runtime{vms: h.e}

	off := prefix + "-off"
	h.session(t, ws, off, base)
	if _, err := rt.HelperClient(t.Context(), domain.RunID(off)); !errors.Is(err, ErrNoHelpers) {
		t.Fatalf("a VM booted without helpers: %v", err)
	}
	plain, err := h.e.helper(off)
	if err != nil {
		t.Fatal(err)
	}
	err = plain.(guestClient).StartHelper(t.Context(), guest.HelperSpec{
		Ref:   guest.HelperRef{Run: "ha", Generation: 1, Incarnation: "one"},
		Trees: []guest.HelperTree{{Key: "ta", ParentKey: off, Commit: base, Branch: "task/a"}},
	})
	if err == nil {
		t.Fatal("a guest booted without helpers started one")
	}
	if out := h.sh(t, off, "git -C /workspace rev-parse HEAD"); out != base {
		t.Fatalf("the session without helpers is at %s, want %s", out, base)
	}
	if err = h.e.destroy(t.Context(), off); err != nil {
		t.Fatal(err)
	}

	h.e.cfg.Helpers = true
	key := prefix + "-on"
	h.session(t, ws, key, base)
	v := &helperVM{h: h, rt: rt, key: key, refs: map[string]guest.HelperRef{}}
	if v.client, err = rt.HelperClient(t.Context(), domain.RunID(key)); err != nil {
		t.Fatal(err)
	}
	if v.git, err = rt.Git(t.Context(), domain.RunID(key)); err != nil {
		t.Fatal(err)
	}
	sockets := t.TempDir()
	listeners := map[string]net.Listener{}
	v.sh(t, "", "test ! -e /run/helper-files && test ! -e /run/helper-kept && test ! -e "+keeperDir)
	spec := func(name, incarnation string, port uint32) guest.HelperSpec {
		return guest.HelperSpec{
			Ref:     guest.HelperRef{Run: "h" + name, Generation: 1, Incarnation: incarnation},
			Trees:   []guest.HelperTree{{Key: "t" + name + incarnation, ParentKey: key, Commit: base, Branch: "task/" + name + "-" + incarnation}},
			Sockets: []guest.Socket{{Port: port, Path: "/run/cloudfield/coord3.sock"}},
			Files: []guest.HelperFile{
				{Path: "/run/cloudfield/name", Data: []byte(name + "\n")},
				{Path: "/run/helper-files/shared/name", Data: []byte(name + "\n")},
				{Path: "/run/helper-kept/name", Data: []byte(name + "\n")},
			},
			Private:     []string{"/var/tmp"},
			RootPrivate: []string{keeperDir},
			UID:         1000, GID: 1000,
		}
	}
	start := func(name, incarnation string, port uint32) guest.HelperSpec {
		t.Helper()
		s := spec(name, incarnation, port)
		host := filepath.Join(sockets, name+".sock")
		listeners[name] = namedSocket(t, host, name)
		if linkErr := rt.LinkHelperSockets(domain.RunID(key), map[uint32]string{port: host}); linkErr != nil {
			t.Fatal(linkErr)
		}
		// A repeat finds the helper and its tree as the first call left them.
		for range 2 {
			if startErr := v.client.StartHelper(t.Context(), s); startErr != nil {
				t.Fatal(startErr)
			}
			if cutErr := v.git.Cut(t.Context(), s.Ref, s.Trees[0].Key); cutErr != nil {
				t.Fatal(cutErr)
			}
		}
		v.refs[s.Ref.Run] = s.Ref
		return s
	}
	a := start("a", "one", guest.HelperPortBase)
	b := start("b", "one", guest.HelperPortBase+1)
	if code, out := v.run(t, "", "0:0", "echo session > /run/helper-kept/own"); code != 0 {
		t.Fatalf("write beside the helpers' mount targets: %s", out)
	}
	// All helpers together get the session's process limit again, and the
	// session's total leaves its agent room beyond both.
	if _, caps := v.run(t, "", "0:0", `cd /sys/fs/cgroup/session && w=$(cat procs/pids.max) && h=$(cat helpers/pids.max) && s=$(cat pids.max) && if [ "$w" = max ]; then [ "$h$s" = maxmax ]; else [ "$h" = "$w" ] && [ "$s" = $((2 * w + 1280)) ]; fi && echo capped || echo "work $w helpers $h session $s"`); caps != "capped" {
		t.Fatalf("the process limits: %s", caps)
	}

	for _, name := range []string{"a", "b"} {
		run := "h" + name
		if got := v.sh(t, run, "git symbolic-ref --short HEAD && git rev-parse HEAD"); got != "task/"+name+"-one\n"+base {
			t.Fatalf("helper %s starts at %q", name, got)
		}
		v.sh(t, run, fmt.Sprintf(`echo %[1]s >same.txt && echo %[1]s >/tmp/same.txt && git add same.txt && git -c user.name=T -c user.email=t@localhost commit -q -m %[1]s`, name))
		v.sh(t, run, fmt.Sprintf(`echo staged-%s >staged.txt && git add staged.txt`, name))
		// Beyond its tree, /tmp and its private directory the helper
		// writes nothing of the VM.
		if got := v.sh(t, run, fmt.Sprintf(`echo %s >/var/tmp/own; for f in "$HOME/x" /etc/x /run/x /run/cloudfield/x /run/cloudfield-helpers/t%sone/objects/x; do touch "$f" 2>/dev/null && echo "wrote $f"; done; true`, name, name)); got != "" {
			t.Fatalf("helper %s %s", name, got)
		}
		v.sh(t, run, fmt.Sprintf(servePort, name))
	}
	check := func(names ...string) {
		t.Helper()
		for _, name := range names {
			run := "h" + name
			want := strings.Join([]string{name, name, name, name, name, name, name + " answers hello", "staged-" + name}, "\n")
			got := v.sh(t, run, "cat same.txt /tmp/same.txt /var/tmp/own /run/cloudfield/name /run/helper-files/shared/name && "+askPort+" && "+askSocket+" && git show :staged.txt")
			if got != want {
				t.Fatalf("helper %s reads\n%s\nwant\n%s", name, got, want)
			}
		}
	}
	check("a", "b")
	// What one helper wrote is in neither the other nor the session, and
	// neither sees the other's processes or the guest's own files.
	if code, out := v.run(t, "", "", "test ! -e /workspace/same.txt && test ! -e /tmp/same.txt && test ! -e /var/tmp/own && ! "+askPort); code != 0 {
		t.Fatalf("the session reads a helper's files or port: %s", out)
	}
	if got := v.sh(t, "ha", processes+` | grep -c '[p]rint .c "b'; ls -A /run/cloudfield-guest | grep -c .; ls /run/cloudfield-helpers; awk '$2 == "00000000" { n++ } END { print n + 0 }' /proc/net/route`); got != "0\n0\ntaone\n1" {
		t.Fatalf("helper a sees helper b or the guest's files, or has no route out: %s", got)
	}
	samples, err := v.client.HelperStats(t.Context())
	if err != nil || len(samples) != 2 || samples[0].Pids == 0 || samples[1].Pids == 0 || samples[0].CPU == 0 || samples[1].Memory == 0 {
		t.Fatalf("stats: %+v, %v", samples, err)
	}

	// The host socket of one helper goes away and comes back.
	_ = listeners["a"].Close()
	namedSocket(t, filepath.Join(sockets, "a.sock"), "a")
	check("a", "b")

	// The git service starts again; the trees keep what each staged.
	v.run(t, "", "0:0", `for p in /proc/[0-9]*; do [ "$(tr '\0' ' ' <$p/cmdline 2>/dev/null)" = "/proc/self/exe guest git-service " ] && kill -9 ${p#/proc/}; done; true`)
	check("a", "b")

	// Helper a ends, with a process that left its session, while b serves.
	v.sh(t, "ha", "setsid nohup sleep 86400 >/dev/null 2>&1 & true")
	if err = v.client.RemoveHelper(t.Context(), a.Ref); err == nil {
		t.Fatal("a running helper was removed")
	}
	if err = v.client.QuiesceHelper(t.Context(), a.Ref); err != nil {
		t.Fatal(err)
	}
	if _, _, err = h.e.spawn(t.Context(), key, guest.ProcessSpec{ID: "helpers-test-quiesced", Argv: []string{"/bin/true"}, Helper: a.Ref}); err == nil {
		t.Fatal("a quiesced helper ran a process")
	}
	park := func(ref guest.HelperRef, tree string, discard bool) (guest.Parked, error) {
		var head guest.Parked
		var parkErr error
		// The git service may still be starting again.
		for range 50 {
			if head, parkErr = v.git.Park(t.Context(), ref, tree, discard); parkErr == nil || strings.Contains(parkErr.Error(), "park tree") {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		return head, parkErr
	}
	if _, err = park(a.Ref, "taone", false); err == nil {
		t.Fatal("a tree with a staged file was parked without a word")
	}
	if err = v.client.RemoveHelper(t.Context(), a.Ref); err == nil {
		t.Fatal("a helper whose park failed was removed")
	}
	// The failed park kept the work: the helper runs on and reads it.
	if err = v.client.FreezeHelper(t.Context(), a.Ref, false); err != nil {
		t.Fatal(err)
	}
	check("a", "b")
	v.sh(t, "ha", "git -c user.name=T -c user.email=t@localhost commit -q -m staged")
	want := v.sh(t, "ha", "git rev-parse HEAD")
	if err = v.client.QuiesceHelper(t.Context(), a.Ref); err != nil {
		t.Fatal(err)
	}
	head, err := park(a.Ref, "taone", false)
	if err != nil || head.Head != want || head.Kept != "" {
		t.Fatalf("park: %+v, %v, want %s", head, err, want)
	}
	if got := h.sh(t, key, "git rev-parse task/a-one && git show task/a-one:staged.txt && git status --porcelain"); got != want+"\nstaged-a" {
		t.Fatalf("the session's checkout holds %q of the parked branch", got)
	}
	if err = v.client.RemoveHelper(t.Context(), a.Ref); err != nil {
		t.Fatal(err)
	}
	if err = v.client.RemoveHelper(t.Context(), a.Ref); err == nil {
		t.Fatal("a second removal of the same helper found one")
	}
	v.sh(t, "", "test -d /run/helper-files/shared && test -d "+keeperDir)
	check("b")
	_, left := v.run(t, "", "0:0", processes+` | grep -c '[s]leep 86400'; grep -c 'cloudfield-helpers/taone ' /proc/self/mountinfo; ls -d /run/cloudfield-helpers/taone /sys/fs/cgroup/session/helpers/0 2>/dev/null | grep -c .; ls /run/cloudfield-guest/data/helpers | grep -c '^ha'; ls /sys/class/net | grep -c '^helper0$'`)
	if left != "0\n0\n0\n0\n0" {
		t.Fatalf("the removed helper left processes, mounts, a tree or cgroup, or records: %s", left)
	}
	if samples, err = v.client.HelperStats(t.Context()); err != nil || len(samples) != 1 || samples[0].Run != "hb" {
		t.Fatalf("stats after the removal: %+v, %v", samples, err)
	}
	rt.UnlinkHelperSockets(domain.RunID(key), []uint32{guest.HelperPortBase})

	// The removed incarnation cannot come back, and a call that names it
	// leaves its replacement alone.
	if err = v.client.StartHelper(t.Context(), a); err == nil {
		t.Fatal("a removed incarnation started again")
	}
	// Only a placement can make the missing directory again.
	if code, out := v.run(t, "", "0:0", "rmdir /run/helper-files/shared"); code != 0 {
		t.Fatalf("remove a mount target in the session: %s", out)
	}
	if _, _, err = h.e.spawn(t.Context(), key, guest.ProcessSpec{ID: "helpers-test-missing", Argv: []string{"/bin/true"}, Helper: b.Ref}); err == nil || !strings.Contains(err.Error(), "read-only file system") {
		t.Fatalf("start without the mount target: %v", err)
	}
	again := start("a", "two", guest.HelperPortBase+2)
	if err = v.client.QuiesceHelper(t.Context(), a.Ref); err == nil {
		t.Fatal("a call for the removed incarnation reached its replacement")
	}
	if _, _, err = h.e.spawn(t.Context(), key, guest.ProcessSpec{ID: "helpers-test-stale", Argv: []string{"/bin/true"}, Helper: a.Ref}); err == nil {
		t.Fatal("a process for the removed incarnation ran in its replacement")
	}
	if got := v.sh(t, "ha", "git symbolic-ref --short HEAD; cat /tmp/same.txt 2>/dev/null; "+askSocket); got != "task/a-two\na answers hello" {
		t.Fatalf("the replacement reads %q", got)
	}

	// The session deletes a branch a helper works on: the park keeps the
	// helper's commits beside it and the removal goes on.
	v.sh(t, "ha", "echo a > same.txt && git add same.txt && git -c user.name=T -c user.email=t@localhost commit -q -m kept")
	h.sh(t, key, "git branch -D task/a-two")
	for _, s := range []guest.HelperSpec{again, b} {
		if err = v.client.QuiesceHelper(t.Context(), s.Ref); err != nil {
			t.Fatal(err)
		}
		parked, parkErr := park(s.Ref, s.Trees[0].Key, true)
		if parkErr != nil || (parked.Kept != "") != (s.Ref.Run == "ha") {
			t.Fatalf("the park of %s: %+v, %v", s.Ref.Run, parked, parkErr)
		}
		if err = v.client.RemoveHelper(t.Context(), s.Ref); err != nil {
			t.Fatal(err)
		}
		if s.Ref.Run == "ha" {
			check("b")
		}
	}
	if got := h.sh(t, key, "git rev-parse --verify --quiet refs/heads/task/a-two; git show refs/cloudfield/helpers/ha/two/task/a-two:same.txt"); got != "a" {
		t.Fatalf("beside the branch it deleted the session reads %q", got)
	}
	if got := h.sh(t, key, "git show task/b-one:same.txt && test ! -e /workspace/same.txt && echo untouched"); got != "b\nuntouched" {
		t.Fatalf("after the last removal the session reads %q", got)
	}
	if got := v.sh(t, "", "cat /run/helper-kept/own"); got != "session" {
		t.Fatalf("the session's file after the helpers went: %q", got)
	}
	_, left = v.run(t, "", "0:0", `ls -d /run/helper-files /run/cloudfield-acp /run/cloudfield-helpers /run/cloudfield-guest/helpers /sys/fs/cgroup/session/helpers/*/ /run/cloudfield-guest/data/helpers/h* /var/tmp/own 2>/dev/null | grep -c .; grep -c cloudfield-helpers/ /proc/self/mountinfo; ls /sys/class/net | grep -c '^helper'`)
	if left != "0\n0\n0" {
		t.Fatalf("the helpers left something: %s", left)
	}
}
