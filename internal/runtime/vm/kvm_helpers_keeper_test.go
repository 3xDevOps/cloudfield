//go:build kvm

package vm

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

const (
	keeperDir    = "/run/cloudfield-acp"
	keeperSocket = keeperDir + "/k1/keeper.sock"
	// serveKeeper listens on keeperSocket as a keeper does, in a directory
	// only its user may enter, and answers each line with a name.
	serveKeeper = `mkdir -m 700 -p ` + keeperDir + `/k1 && nohup perl -MIO::Socket::UNIX -e '$l = IO::Socket::UNIX->new(Type => SOCK_STREAM(), Local => "` + keeperSocket + `", Listen => 5) or die "listen: $!"; while ($c = $l->accept) { $line = <$c>; print $c "%s heard $line"; close $c }' >/dev/null 2>&1 &
for i in $(seq 50); do test -S ` + keeperSocket + ` && exit 0; sleep 0.1; done; exit 1`
	// controlSocket is where a managed command's supervisor listens, in
	// the helper's own /tmp, as the helper's user.
	controlSocket = "/tmp/.cloudfield-devexec-keeper/control.sock"
	serveControl  = `mkdir -m 700 -p /tmp/.cloudfield-devexec-keeper && nohup perl -MIO::Socket::UNIX -e '$l = IO::Socket::UNIX->new(Type => SOCK_STREAM(), Local => "` + controlSocket + `", Listen => 5) or die "listen: $!"; while ($c = $l->accept) { $line = <$c>; print $c "%s heard $line"; close $c }' >/dev/null 2>&1 &
for i in $(seq 50); do test -S ` + controlSocket + ` && exit 0; sleep 0.1; done; exit 1`
	// holdKeeper listens on k2/hold.sock and keeps every connection open.
	holdKeeper = `mkdir -m 700 -p ` + keeperDir + `/k2 && nohup perl -MIO::Socket::UNIX -e '$l = IO::Socket::UNIX->new(Type => SOCK_STREAM(), Local => "` + keeperDir + `/k2/hold.sock", Listen => 5) or die "listen: $!"; while ($c = $l->accept) { $c->autoflush(1); print $c "held\n"; push @kept, $c }' >/dev/null 2>&1 &
for i in $(seq 50); do test -S ` + keeperDir + `/k2/hold.sock && exit 0; sleep 0.1; done; exit 1`
	// trespass tries every way into the root directory and what it holds,
	// and prints each step with the error it got.
	trespass = `perl -MErrno -MSocket -e '
$d = "` + keeperDir + `";
sub r { my ($op, $ok) = @_; my ($e) = sort grep { $!{$_} } keys %!; print "$op ", ($ok ? "ok" : $e), "\n" }
r("stat-dir", defined((stat($d))[1]));
r("stat-in", defined((stat("$d/k1"))[1]));
r("stat-socket", defined((stat("$d/k1/keeper.sock"))[1]));
r("list", opendir(my $h, $d));
r("enter", chdir($d));
r("mkdir-in", mkdir("$d/x"));
r("rename", rename($d, "/run/moved"));
r("mkdir-beside", mkdir("$d.new"));
mkdir("/tmp/beside");
r("rename-over", rename("/tmp/beside", $d));
r("rmdir", rmdir($d));
socket(my $s, AF_UNIX, SOCK_STREAM, 0);
r("connect", connect($s, pack_sockaddr_un("$d/k1/keeper.sock")));
'`
	// trespassed is what trespass prints for a process of the helper's
	// user: it may stat the directory itself, in a parent it reads, and
	// nothing else. /run and the VM around the directory are read-only.
	trespassed = `stat-dir ok
stat-in EACCES
stat-socket EACCES
list EACCES
enter EACCES
mkdir-in EACCES
rename EROFS
mkdir-beside EROFS
rename-over EXDEV
rmdir EROFS
connect EACCES`
)

// keeperConnect connects to path with Connect, or with ConnectHelper
// when ref names a helper.
func keeperConnect(t *testing.T, client *guest.Client, ref *guest.HelperRef, id, path string) (*guest.Process, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if ref == nil {
		return client.Connect(ctx, id, path)
	}
	return client.ConnectHelper(ctx, *ref, id, path)
}

// converse writes a line to a connection, closes its input and returns
// what the socket answered before it closed.
func converse(t *testing.T, p *guest.Process) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	att := p.Attach(true)
	defer func() { _ = att.Close() }()
	if _, err := io.WriteString(att.Stdin(), "hello\n"); err != nil {
		t.Fatal(err)
	}
	if err := p.CloseStdin(ctx); err != nil {
		t.Fatal(err)
	}
	out, _, err := readLimited(ctx, att)
	if err != nil {
		t.Fatal(err)
	}
	if code, waitErr := p.Wait(ctx); waitErr != nil || code != 0 {
		t.Fatalf("the connection ended with %d, %v", code, waitErr)
	}
	return strings.TrimSpace(out)
}

// keeperAnswer connects to path and returns what the socket answers.
func keeperAnswer(t *testing.T, client *guest.Client, ref *guest.HelperRef, id, path string) (string, error) {
	t.Helper()
	p, err := keeperConnect(t, client, ref, id, path)
	if err != nil {
		return "", err
	}
	return converse(t, p), nil
}

// TestKVMHelperKeeperListensInARootDirectory gives two helpers of one
// session the keeper's root directory: a process of user 0 in each listens
// there, the caller reaches each through Connect with that helper's ref and
// never the other's or the VM's own socket at the same path, and the
// helper's user can neither enter nor replace the directory.
func TestKVMHelperKeeperListensInARootDirectory(t *testing.T) {
	h := newCheckoutHost(t)
	h.e.cfg.Helpers = true
	ws := domain.WorkspaceID("wshelperkeeper")
	base := h.workspace(t, ws, 20)
	key := fmt.Sprintf("run-vmhkeep-%x", time.Now().Unix())
	rt := &Runtime{vms: h.e}
	h.session(t, ws, key, base)
	v := &helperVM{h: h, rt: rt, key: key, refs: map[string]guest.HelperRef{}}
	var err error
	if v.client, err = rt.HelperClient(t.Context(), domain.RunID(key)); err != nil {
		t.Fatal(err)
	}
	if v.git, err = rt.Git(t.Context(), domain.RunID(key)); err != nil {
		t.Fatal(err)
	}
	info, err := v.client.Ping(t.Context())
	if err != nil || !info.Helpers || !info.HelperKeepers {
		t.Fatalf("the guest's info: %+v, %v", info, err)
	}
	// The session has not started a keeper, so the VM lacks the directory.
	if out := h.sh(t, key, "test -e "+keeperDir+" && echo there || echo missing"); out != "missing" {
		t.Fatalf("before any helper the VM has %s: %s", keeperDir, out)
	}
	// /var/run leads to /run: a private directory there is the root
	// directory by another path, and the start is refused before it
	// records or makes anything.
	over := guest.HelperSpec{
		Ref:         guest.HelperRef{Run: "hz", Generation: 1, Incarnation: "one"},
		Trees:       []guest.HelperTree{{Key: "tz", ParentKey: key, Commit: base, Branch: "task/keeper-z"}},
		Private:     []string{"/var/run/cloudfield-acp"},
		RootPrivate: []string{keeperDir},
		UID:         1000, GID: 1000,
	}
	if err = v.client.StartHelper(t.Context(), over); err == nil || !strings.Contains(err.Error(), "is, holds or lies in") {
		t.Fatalf("a start whose private directory is its root directory through /var/run: %v", err)
	}
	if out := h.sh(t, key, "test -e "+keeperDir+" && echo there || echo missing"); out != "missing" {
		t.Fatalf("the refused start made %s: %s", keeperDir, out)
	}
	specs := map[string]guest.HelperSpec{}
	for _, name := range []string{"a", "b"} {
		s := guest.HelperSpec{
			Ref:         guest.HelperRef{Run: "h" + name, Generation: 1, Incarnation: "one"},
			Trees:       []guest.HelperTree{{Key: "t" + name, ParentKey: key, Commit: base, Branch: "task/keeper-" + name}},
			Private:     []string{"/var/tmp"},
			RootPrivate: []string{keeperDir},
			UID:         1000, GID: 1000,
		}
		for range 2 {
			if err = v.client.StartHelper(t.Context(), s); err != nil {
				t.Fatal(err)
			}
		}
		if err = v.git.Cut(t.Context(), s.Ref, s.Trees[0].Key); err != nil {
			t.Fatal(err)
		}
		v.refs[s.Ref.Run] = s.Ref
		specs[name] = s
	}
	a, b := specs["a"].Ref, specs["b"].Ref
	// PID 1 made the VM's directory as a keeper of the session would.
	if out := h.sh(t, key, "stat -c %a:%u:%g "+keeperDir); out != "700:0:0" {
		t.Fatalf("the VM's %s is %s", keeperDir, out)
	}
	if out := v.sh(t, "ha", "id -u; stat -c %a:%u:%g "+keeperDir+"; ls -A "+keeperDir+" >/dev/null 2>&1 && echo listed || echo denied"); out != "1000\n700:0:0\ndenied" {
		t.Fatalf("helper a's user finds %s as %s", keeperDir, out)
	}
	if code, out := v.run(t, "ha", "0:0", "echo $(ls -A "+keeperDir+" | wc -l)"); code != 0 || out != "0" {
		t.Fatalf("helper a starts with %s entries in %s: %d", out, keeperDir, code)
	}

	// A process of user 0 in helper a listens; the caller reads and
	// writes through Connect with a's ref.
	if code, out := v.run(t, "ha", "0:0", fmt.Sprintf(serveKeeper, "ha")); code != 0 {
		t.Fatalf("listen in helper a: %s", out)
	}
	if got, connErr := keeperAnswer(t, v.client, &a, "keeper-a-1", keeperSocket); connErr != nil || got != "ha heard hello" {
		t.Fatalf("Connect with helper a's ref: %q, %v", got, connErr)
	}

	// Helper b has the same path and nothing listens there: a's socket is
	// not b's, and the user-0 view of b shows none of a's.
	if _, connErr := keeperAnswer(t, v.client, &b, "keeper-b-0", keeperSocket); !errors.Is(connErr, guest.ErrNoSocket) {
		t.Fatalf("Connect with helper b's ref before b listens: %v", connErr)
	}
	if code, out := v.run(t, "hb", "0:0", "echo $(ls -A "+keeperDir+" | wc -l)"); code != 0 || out != "0" {
		t.Fatalf("helper b's root sees %s entries of %s: %d", out, keeperDir, code)
	}
	// Nor does the VM's own directory, where Connect without a ref still
	// dials, hold a's socket.
	if _, connErr := keeperAnswer(t, v.client, nil, "keeper-vm-0", keeperSocket); !errors.Is(connErr, guest.ErrNoSocket) {
		t.Fatalf("Connect without a ref reached helper a's socket: %v", connErr)
	}

	// The VM and helper b each listen at the same path; each call reaches
	// its own.
	if code, out := v.run(t, "", "0:0", fmt.Sprintf(serveKeeper, "vm")); code != 0 {
		t.Fatalf("listen in the session: %s", out)
	}
	if code, out := v.run(t, "hb", "0:0", fmt.Sprintf(serveKeeper, "hb")); code != 0 {
		t.Fatalf("listen in helper b: %s", out)
	}
	for _, c := range []struct {
		ref  *guest.HelperRef
		id   string
		want string
	}{{&a, "keeper-a-2", "ha"}, {&b, "keeper-b-1", "hb"}, {nil, "keeper-vm-1", "vm"}} {
		if got, connErr := keeperAnswer(t, v.client, c.ref, c.id, keeperSocket); connErr != nil || got != c.want+" heard hello" {
			t.Fatalf("Connect %s: %q, %v", c.id, got, connErr)
		}
	}

	// The helper's user reaches nothing of the directory, and the
	// session's user nothing of where the guest keeps it.
	if code, out := v.run(t, "ha", "1000:1000", trespass); code != 0 || out != trespassed {
		t.Fatalf("helper a's user in %s (%d):\n%s\nwant\n%s", keeperDir, code, out, trespassed)
	}
	if code, out := v.run(t, "", "1000:1000", `perl -MErrno -e 'opendir(my $h, "/run/cloudfield-guest/data/helpers/ha.root/0") and die "listed"; print((sort grep { $!{$_} } keys %!)[0])'`); code != 0 || out != "EACCES" {
		t.Fatalf("the session's user opens helper a's root directory: %d, %s", code, out)
	}
	// Each helper's directory is its own on the data disk.
	if code, out := v.run(t, "", "0:0", "ls -A /run/cloudfield-guest/data/helpers/ha.root/0; echo -; ls -A /run/cloudfield-guest/data/helpers/hb.root/0; stat -c %i /run/cloudfield-guest/data/helpers/ha.root/0 /run/cloudfield-guest/data/helpers/hb.root/0 | uniq | wc -l"); code != 0 || out != "k1\n-\nk1\n2" {
		t.Fatalf("the helpers' root directories on the data disk: %d, %s", code, out)
	}
	if got, connErr := keeperAnswer(t, v.client, &a, "keeper-a-3", keeperSocket); connErr != nil || got != "ha heard hello" {
		t.Fatalf("Connect after the user's tries: %q, %v", got, connErr)
	}

	// A supervisor of helper a's user listens in a's /tmp: a's ref reaches
	// it, b's does not.
	if code, out := v.run(t, "ha", "1000:1000", fmt.Sprintf(serveControl, "ha-control")); code != 0 {
		t.Fatalf("listen in helper a's /tmp: %s", out)
	}
	if got, connErr := keeperAnswer(t, v.client, &a, "control-a", controlSocket); connErr != nil || got != "ha-control heard hello" {
		t.Fatalf("ConnectHelper to helper a's /tmp: %q, %v", got, connErr)
	}
	if _, connErr := keeperAnswer(t, v.client, &b, "control-b", controlSocket); !errors.Is(connErr, guest.ErrNoSocket) {
		t.Fatalf("ConnectHelper with b's ref to a's /tmp: %v", connErr)
	}

	// A frozen helper's socket takes the connection; its keeper answers
	// once the helper thaws.
	if err = v.client.FreezeHelper(t.Context(), b, true); err != nil {
		t.Fatal(err)
	}
	frozen, err := keeperConnect(t, v.client, &b, "keeper-b-frozen", keeperSocket)
	if err != nil {
		t.Fatalf("Connect to a frozen helper: %v", err)
	}
	if err = v.client.FreezeHelper(t.Context(), b, false); err != nil {
		t.Fatal(err)
	}
	if got := converse(t, frozen); got != "hb heard hello" {
		t.Fatalf("after the thaw helper b's keeper answered %q", got)
	}

	// A path outside the root directory and stale refs are refused.
	if _, connErr := keeperAnswer(t, v.client, &a, "keeper-a-out", "/var/tmp/keeper.sock"); connErr == nil || errors.Is(connErr, guest.ErrNoSocket) {
		t.Fatalf("Connect with a's ref outside its root directory: %v", connErr)
	}
	for _, stale := range []guest.HelperRef{
		{Run: a.Run, Generation: a.Generation + 1, Incarnation: a.Incarnation},
		{Run: a.Run, Generation: a.Generation, Incarnation: "two"},
		{Run: "hz", Generation: 1, Incarnation: "one"},
	} {
		if _, connErr := keeperAnswer(t, v.client, &stale, "keeper-stale", keeperSocket); connErr == nil || errors.Is(connErr, guest.ErrNoSocket) {
			t.Fatalf("Connect with the stale ref %+v: %v", stale, connErr)
		}
	}

	// RemoveHelper, with a connection to a's keeper open, takes a's
	// directory with it and ends the connection; a's ref is refused from
	// then on, and b and the VM keep theirs.
	if code, out := v.run(t, "ha", "0:0", holdKeeper); code != 0 {
		t.Fatalf("listen and hold in helper a: %s", out)
	}
	held, err := keeperConnect(t, v.client, &a, "keeper-a-held", keeperDir+"/k2/hold.sock")
	if err != nil {
		t.Fatal(err)
	}
	heldAtt := held.Attach(true)
	defer func() { _ = heldAtt.Close() }()
	line, readErr := bufio.NewReader(heldAtt.Stdout()).ReadString('\n')
	if readErr != nil || line != "held\n" {
		t.Fatalf("the held connection read %q, %v", line, readErr)
	}
	if err = v.client.QuiesceHelper(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if _, err = v.git.Park(t.Context(), a, "ta", true); err != nil {
		t.Fatal(err)
	}
	removing, cancelRemove := context.WithTimeout(t.Context(), time.Minute)
	err = v.client.RemoveHelper(removing, a)
	cancelRemove()
	if err != nil {
		t.Fatalf("remove helper a with a connection open: %v", err)
	}
	ending, cancelEnd := context.WithTimeout(t.Context(), 30*time.Second)
	code, err := held.Wait(ending)
	cancelEnd()
	if err != nil || code != 0 {
		t.Fatalf("the held connection after the removal: %d, %v", code, err)
	}
	if _, connErr := keeperAnswer(t, v.client, &a, "keeper-a-gone", keeperSocket); connErr == nil || errors.Is(connErr, guest.ErrNoSocket) {
		t.Fatalf("Connect with a removed helper's ref: %v", connErr)
	}
	if _, left := v.run(t, "", "0:0", "echo $(ls -d /run/cloudfield-guest/data/helpers/ha.root 2>/dev/null | wc -l)"); left != "0" {
		t.Fatalf("the removed helper left its root directory: %s", left)
	}
	for _, c := range []struct {
		ref  *guest.HelperRef
		id   string
		want string
	}{{&b, "keeper-b-2", "hb"}, {nil, "keeper-vm-2", "vm"}} {
		if got, connErr := keeperAnswer(t, v.client, c.ref, c.id, keeperSocket); connErr != nil || got != c.want+" heard hello" {
			t.Fatalf("Connect %s after a's removal: %q, %v", c.id, got, connErr)
		}
	}

	// A new life of the run starts with an empty root directory.
	two := specs["a"]
	two.Ref.Incarnation = "two"
	two.Trees = []guest.HelperTree{{Key: "ta2", ParentKey: key, Commit: base, Branch: "task/keeper-a2"}}
	if err = v.client.StartHelper(t.Context(), two); err != nil {
		t.Fatal(err)
	}
	if err = v.git.Cut(t.Context(), two.Ref, "ta2"); err != nil {
		t.Fatal(err)
	}
	v.refs["ha"] = two.Ref
	if code, out := v.run(t, "ha", "0:0", "echo $(ls -A "+keeperDir+" | wc -l)"); code != 0 || out != "0" {
		t.Fatalf("the new life of helper a starts with %s entries in %s: %d", out, keeperDir, code)
	}

	// User 0 in helper b opens its root directory to everyone; the next
	// placement, after a boot, gives it back to root with mode 0700.
	if code, out := v.run(t, "hb", "0:0", "chown 1000:1000 "+keeperDir+" && chmod 0777 "+keeperDir+" && stat -c %a:%u:%g "+keeperDir); code != 0 || out != "777:1000:1000" {
		t.Fatalf("user 0 in helper b changes %s: %d, %s", keeperDir, code, out)
	}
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
	if v.client, err = rt.HelperClient(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if err = v.client.StartHelper(t.Context(), specs["b"]); err != nil {
		t.Fatalf("start helper b again after the boot: %v", err)
	}
	if out := v.sh(t, "hb", "id -u; stat -c %a:%u:%g "+keeperDir+"; ls -A "+keeperDir+" >/dev/null 2>&1 && echo listed || echo denied"); out != "1000\n700:0:0\ndenied" {
		t.Fatalf("after the boot helper b's user finds %s as %s", keeperDir, out)
	}
}
