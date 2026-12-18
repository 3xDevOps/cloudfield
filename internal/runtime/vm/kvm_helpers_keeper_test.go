//go:build kvm

package vm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

const (
	keeperDir    = "/run/aether-acp"
	keeperSocket = keeperDir + "/k1/keeper.sock"
	// serveKeeper listens on keeperSocket as a keeper does, in a directory
	// only its user may enter, and answers each line with a name.
	serveKeeper = `mkdir -m 700 -p ` + keeperDir + `/k1 && nohup perl -MIO::Socket::UNIX -e '$l = IO::Socket::UNIX->new(Type => SOCK_STREAM(), Local => "` + keeperSocket + `", Listen => 5) or die "listen: $!"; while ($c = $l->accept) { $line = <$c>; print $c "%s heard $line"; close $c }' >/dev/null 2>&1 &
for i in $(seq 50); do test -S ` + keeperSocket + ` && exit 0; sleep 0.1; done; exit 1`
	// trespass tries, as the helper's user, every way into the root
	// directory and what it holds, and prints each that worked.
	trespass = `d=` + keeperDir + `; try() { "$@" >/dev/null 2>&1 && echo "did: $*"; }
try ls "$d"; try cd "$d"; try ls "$d/k1"; try cd "$d/k1"; try test -e "$d/k1/keeper.sock"
try mkdir "$d/x"; try touch "$d/x"; try ln -s /tmp "$d/x"; try rm -rf "$d/k1"; try mv "$d/k1" "$d/k2"
try mv "$d" /tmp/moved; try mv "$d" /run/moved; mkdir -p /tmp/other; try mv -T /tmp/other "$d"; try rmdir "$d"
try perl -MIO::Socket::UNIX -e 'IO::Socket::UNIX->new(Peer => "'$d'/k1/keeper.sock") or exit 1'
stat -c %a:%u:%g "$d"`
)

// keeperAnswer connects to path with Connect, or with ConnectHelper when
// ref names a helper, writes a line and returns what the socket answers.
func keeperAnswer(t *testing.T, client *guest.Client, ref *guest.HelperRef, id, path string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	var p *guest.Process
	var err error
	if ref == nil {
		p, err = client.Connect(ctx, id, path)
	} else {
		p, err = client.ConnectHelper(ctx, *ref, id, path)
	}
	if err != nil {
		return "", err
	}
	att := p.Attach(true)
	defer func() { _ = att.Close() }()
	if _, err = io.WriteString(att.Stdin(), "hello\n"); err != nil {
		t.Fatal(err)
	}
	if err = p.CloseStdin(ctx); err != nil {
		t.Fatal(err)
	}
	out, _, err := readLimited(ctx, att)
	if err != nil {
		t.Fatal(err)
	}
	if code, waitErr := p.Wait(ctx); waitErr != nil || code != 0 {
		t.Fatalf("the connection to %s ended with %d, %v", path, code, waitErr)
	}
	return strings.TrimSpace(out), nil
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
	if out := v.sh(t, "ha", "id -u; stat -c %a:%u:%g "+keeperDir+"; ls -A "+keeperDir+" | grep -c ."); out != "1000\n700:0:0\n0" {
		t.Fatalf("helper a starts with %s as %s", keeperDir, out)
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
	if code, out := v.run(t, "hb", "0:0", "ls -A "+keeperDir+" | grep -c ."); code != 0 || out != "0" {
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

	// The helper's user reaches nothing of the directory.
	if out := v.sh(t, "ha", trespass); out != "700:0:0" {
		t.Fatalf("helper a's user got into %s:\n%s", keeperDir, out)
	}
	if got, connErr := keeperAnswer(t, v.client, &a, "keeper-a-3", keeperSocket); connErr != nil || got != "ha heard hello" {
		t.Fatalf("Connect after the user's tries: %q, %v", got, connErr)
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

	// RemoveHelper takes a's directory with it; its ref is refused from
	// then on, and b and the VM keep theirs.
	if err = v.client.QuiesceHelper(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if _, err = v.git.Park(t.Context(), a, "ta", true); err != nil {
		t.Fatal(err)
	}
	if err = v.client.RemoveHelper(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if _, connErr := keeperAnswer(t, v.client, &a, "keeper-a-gone", keeperSocket); connErr == nil || errors.Is(connErr, guest.ErrNoSocket) {
		t.Fatalf("Connect with a removed helper's ref: %v", connErr)
	}
	if _, left := v.run(t, "", "0:0", "ls -d /run/aether-guest/data/helpers/ha.root 2>/dev/null | grep -c ."); left != "0" {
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
}
