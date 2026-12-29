package hostbare_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/hostbare"
	"github.com/cloudfield-ai/cloudfield/internal/hostbare/baretest"
	"github.com/cloudfield-ai/cloudfield/internal/hostbare/testprimary"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/wire/conformance"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

// linked is a host that joined a test primary and serves bare VMs of a
// stand-in engine on its link.
type linked struct {
	primary *testprimary.Primary
	dir     string
	engine  *baretest.Engine
	// stop ends the host's serving.
	stop func()
}

func joinAndServe(t *testing.T) *linked {
	t.Helper()
	l := &linked{primary: testprimary.Start(t, "127.0.0.1:0"), dir: t.TempDir(), engine: baretest.NewEngine()}
	joined, err := hostlink.Join(t.Context(), l.dir, l.primary.Addr(), l.primary.Code, "", true)
	if err != nil || joined.HelloErr != nil {
		t.Fatalf("join = %v, hello %v", err, joined.HelloErr)
	}
	l.stop = l.serve(t, nil)
	t.Cleanup(l.stop)
	return l
}

// serve runs the host from what it has on disk, as `host serve` does at
// each start, until the func it returns is called.
func (l *linked) serve(t *testing.T, guard hostlink.Guard) (stop func()) {
	t.Helper()
	link, err := hostlink.ReadLink(l.dir)
	if err != nil || !link.Pinned() || !link.BareVMs || link.HostID != testprimary.HostID {
		t.Fatalf("link after the join = %+v, %v", link, err)
	}
	svc, err := hostbare.New(t.Context(), hostbare.Config{
		Engine: l.engine, Dial: l.engine.Dial, Journal: filepath.Join(l.dir, "host", "bare.json"), Now: time.Now,
		Pin:   hostbare.Pin{Worker: link.HostID, Controller: link.ServerID, Team: link.Team, PlacementKey: link.PlacementKey},
		Epoch: hostlink.CallEpoch,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go svc.Run(ctx, 200*time.Millisecond)
	stopLink := serveLink(t, l.dir, hostlink.ServeOptions{
		Calls: hostpb.UnimplementedHostServer{}, Guard: guard,
		Services: func(g grpc.ServiceRegistrar) {
			workerv1.RegisterVMsServer(g, svc)
			workerv1.RegisterProcessesServer(g, svc)
		},
	})
	return func() {
		cancel()
		stopLink()
	}
}

// serveLink keeps the link of the host in dir until the func it returns is
// called.
func serveLink(t *testing.T, dir string, opts hostlink.ServeOptions) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- hostlink.Serve(ctx, dir, 0, opts) }()
	return sync.OnceFunc(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
}

// links is a Guard that counts the links it was told were up and down,
// and the answers it was told of.
type links struct{ up, down, answered atomic.Int64 }

func (g *links) Up() error {
	g.up.Add(1)
	return nil
}
func (g *links) Answered() error {
	g.answered.Add(1)
	return nil
}
func (g *links) Down()               { g.down.Add(1) }
func (g *links) Unconfirmed() string { return "" }
func (g *links) Link() uint64        { return uint64(g.up.Load()) }

// refuses waits until the host in dir has refused a link for a reason
// with want in it, and fails if the host brought a link up instead.
func (g *links) refuses(t *testing.T, dir, want string) {
	t.Helper()
	up := g.up.Load()
	for deadline := time.Now().Add(40 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		status, err := hostlink.ReadStatus(dir)
		switch {
		case g.up.Load() != up:
			t.Fatalf("the host brought a link up, want it refused with %q", want)
		case err == nil && strings.Contains(status.Error, want):
			return
		case time.Now().After(deadline):
			t.Fatalf("the host neither took nor refused the link: status %+v, %v; want %q", status, err, want)
		}
	}
}

// takes waits until the host has brought count links up.
func (g *links) takes(t *testing.T, count int64) {
	t.Helper()
	for deadline := time.Now().Add(40 * time.Second); g.up.Load() < count; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the host brought %d links up, want %d", g.up.Load(), count)
		}
	}
}

// A machine that pinned a placement key keeps the highest epoch from its
// join on, whether or not it runs bare VMs, and takes no link and no join
// at a lower epoch or at none. A machine that pinned nothing takes any.
func TestAPinnedHostKeepsTheHighestEpochFromItsJoin(t *testing.T) {
	const lower = "showed epoch 2 and this machine has seen 3"
	t.Run("a host with bare VMs off", func(t *testing.T) {
		primary, dir := testprimary.Start(t, "127.0.0.1:0"), t.TempDir()
		primary.Show(3)
		joined, err := hostlink.Join(t.Context(), dir, primary.Addr(), primary.Code, "", false)
		if err != nil || joined.HelloErr != nil || !joined.Pinned() || joined.BareVMs {
			t.Fatalf("join = %+v, %v", joined, err)
		}
		primary.Show(2)
		guard := &links{}
		t.Cleanup(serveLink(t, dir, hostlink.ServeOptions{Calls: hostpb.UnimplementedHostServer{}, Guard: guard}))
		guard.refuses(t, dir, lower)
		primary.Show(0)
		guard.refuses(t, dir, "showed no epoch")
		if beats := primary.Beats(); beats != 0 {
			t.Errorf("the host sent %d heartbeats on links it refused", beats)
		}
		primary.Show(3)
		guard.takes(t, 1)
	})
	t.Run("a join again", func(t *testing.T) {
		first, dir := testprimary.Start(t, "127.0.0.1:0"), t.TempDir()
		first.Show(3)
		if _, err := hostlink.Join(t.Context(), dir, first.Addr(), first.Code, "", true); err != nil {
			t.Fatal(err)
		}
		record, err := os.ReadFile(hostlink.LinkPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		again := func(epoch int64) error {
			same := first.Rekeyed(t)
			same.Key = first.Key
			same.Show(epoch)
			_, joinErr := hostlink.Join(t.Context(), dir, same.Addr(), same.Code, "", true)
			return joinErr
		}
		if err = again(2); err == nil || !strings.Contains(err.Error(), lower) {
			t.Fatalf("a join again at epoch 2 = %v", err)
		}
		if err = again(0); err == nil || !strings.Contains(err.Error(), "showed no epoch") {
			t.Fatalf("a join again at no epoch = %v", err)
		}
		if after, readErr := os.ReadFile(hostlink.LinkPath(dir)); readErr != nil || !bytes.Equal(after, record) {
			t.Fatalf("the record changed: %s, %v; it was %s", after, readErr, record)
		}
		if err = again(4); err != nil {
			t.Fatal(err)
		}
		if err = again(3); err == nil || !strings.Contains(err.Error(), "showed epoch 3 and this machine has seen 4") {
			t.Fatalf("a join at epoch 3 after one at 4 = %v", err)
		}
	})
	t.Run("a first join at no epoch", func(t *testing.T) {
		primary, dir := testprimary.Start(t, "127.0.0.1:0"), t.TempDir()
		primary.Show(0)
		_, err := hostlink.Join(t.Context(), dir, primary.Addr(), primary.Code, "", true)
		if err == nil || !strings.Contains(err.Error(), "showed no epoch") {
			t.Fatalf("join = %v", err)
		}
		if link, readErr := hostlink.ReadLink(dir); readErr != nil || link.Pinned() {
			t.Errorf("after the refused join the link is %+v, %v, want one that pinned nothing", link, readErr)
		}
	})
	t.Run("a host that pinned nothing", func(t *testing.T) {
		primary, dir := testprimary.Start(t, "127.0.0.1:0").Unkeyed(t), t.TempDir()
		if _, err := hostlink.Join(t.Context(), dir, primary.Addr(), primary.Code, "", false); err != nil {
			t.Fatal(err)
		}
		guard := &links{}
		t.Cleanup(serveLink(t, dir, hostlink.ServeOptions{Calls: hostpb.UnimplementedHostServer{}, Guard: guard}))
		guard.takes(t, 1)
		for i, epoch := range []int64{1, 0} {
			primary.Show(epoch)
			primary.Cut(t, 40*time.Second)
			guard.takes(t, int64(i)+2)
		}
		if _, err := os.Stat(filepath.Join(dir, "host", "epoch")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a host that pinned nothing wrote an epoch down: %v", err)
		}
	})
}

// A join that shows a pinned machine a higher epoch ends its link of a
// lower one, with no restart of what serves it: a link that was being set
// up is not brought up, and one that was up goes down, answers no call
// and sends no more heartbeats.
func TestAJoinAtAHigherEpochEndsALinkOfALowerOne(t *testing.T) {
	const limit = 30 * time.Second
	const seen = "this machine has seen 3"
	// higher joins the host again, to the same server and key at epoch 3.
	higher := func(t *testing.T, l *linked) {
		t.Helper()
		next := l.primary.Rekeyed(t)
		next.Key = l.primary.Key
		next.Show(3)
		if joined, err := hostlink.Join(t.Context(), l.dir, next.Addr(), next.Code, "", true); err != nil || joined.HelloErr != nil {
			t.Fatalf("the join at epoch 3 = %v, hello %v", err, joined.HelloErr)
		}
	}
	t.Run("a link being set up", func(t *testing.T) {
		l := joinAndServe(t)
		l.primary.Conn(t, limit)
		l.stop()
		beats := l.primary.Beats()
		held := l.primary.HoldBulk(t)
		guard := &links{}
		t.Cleanup(l.serve(t, guard))
		select {
		case <-held.Reached:
		case <-time.After(limit):
			t.Fatal("the host opened no bulk channel")
		}
		higher(t, l)
		held.Release()
		guard.refuses(t, l.dir, seen)
		if got := l.primary.Beats() - beats; got != 0 {
			t.Errorf("on the link of epoch 2 the host sent %d heartbeats", got)
		}
	})
	t.Run("a link that is up", func(t *testing.T) {
		l := joinAndServe(t)
		l.primary.Conn(t, limit)
		l.stop()
		guard := &links{}
		t.Cleanup(l.serve(t, guard))
		guard.takes(t, 1)
		old := l.primary.Conn(t, limit)
		if _, err := workerv1.NewVMsClient(old).List(t.Context(), &workerv1.ListRequest{}); err != nil {
			t.Fatal(err)
		}
		higher(t, l)
		answered := guard.answered.Load()
		_, err := workerv1.NewVMsClient(old).List(t.Context(), &workerv1.ListRequest{})
		// Refused, or cut off by the link's own end.
		if code := status.Code(err); code != codes.FailedPrecondition && code != codes.Unavailable {
			t.Errorf("a call on the link of epoch 2 after the join at 3 = %v", err)
		}
		guard.refuses(t, l.dir, seen)
		if guard.down.Load() != 1 {
			t.Errorf("the link went down %d times, want once", guard.down.Load())
		}
		if got := guard.answered.Load() - answered; got > 1 {
			t.Errorf("after the join the host took %d answers on the link of epoch 2, want at most the one in flight", got)
		}
		beats := l.primary.Beats()
		time.Sleep(3 * hostproto.HeartbeatInterval)
		if got := l.primary.Beats() - beats; got != 0 {
			t.Errorf("after its link went down the host sent %d heartbeats at epoch 2", got)
		}
	})
}

// The highest epoch a primary showed in a Hello is on disk before the
// link is used: after a link of epoch 3 that made no VM and a restart, a
// link of epoch 2 is not brought up and sends no heartbeat, and one of
// epoch 3 is taken again.
func TestAHostTakesNoLinkOfALowerEpochThanItSaw(t *testing.T) {
	l := joinAndServe(t)
	const limit = 30 * time.Second
	list := func() {
		t.Helper()
		if _, err := workerv1.NewVMsClient(l.primary.Conn(t, limit)).List(t.Context(), &workerv1.ListRequest{}); err != nil {
			t.Fatal(err)
		}
	}
	list()
	l.primary.Show(3)
	l.primary.Cut(t, limit)
	list()

	l.stop()
	l.primary.Show(2)
	beats := l.primary.Beats()
	guard := &links{}
	stop := l.serve(t, guard)
	t.Cleanup(stop)
	guard.refuses(t, l.dir, "showed epoch 2 and this machine has seen 3")
	if l.primary.Beats() != beats {
		t.Fatalf("on a link of epoch 2 the host sent %d heartbeats", l.primary.Beats()-beats)
	}
	l.primary.Show(3)
	list()
	if guard.up.Load() == 0 {
		t.Error("the link of epoch 3 was not brought up")
	}
}

// A host that joined with bare VMs on passes the worker's conformance
// suite over its real link, cuts included, with the key and team its join
// pinned and the epoch each link's Hello showed.
func TestConformanceOverTheLink(t *testing.T) {
	l := joinAndServe(t)
	conformance.Run(t, conformance.Peer{
		Conn:  func(t testing.TB) grpc.ClientConnInterface { return l.primary.Conn(t, time.Minute) },
		Cut:   func(t testing.TB) { l.primary.Cut(t, time.Minute) },
		Image: image, Team: workerv1.TeamLocal, Key: l.primary.Key, Worker: testprimary.HostID, Controller: l.primary.ServerID, Epoch: l.primary.Epoch,
		Boot: 20 * time.Second, Removal: 10 * time.Second,
	})
	if vms, _ := l.engine.List(t.Context()); len(vms) != 0 {
		t.Errorf("the engine still holds %v", vms)
	}
}

// What a join pinned stays: a later join to a primary that shows another
// placement key or none, or to another primary, is refused and leaves the
// record as it was. A primary that shows none pins nothing on a machine
// that had no pin, and such a machine serves no bare VM.
func TestAJoinKeepsWhatAnEarlierOnePinned(t *testing.T) {
	first := testprimary.Start(t, "127.0.0.1:0")
	dir := t.TempDir()
	if _, err := hostlink.Join(t.Context(), dir, first.Addr(), first.Code, "", true); err != nil {
		t.Fatal(err)
	}
	record, err := os.ReadFile(hostlink.LinkPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	link, err := hostlink.ReadLink(dir)
	if err != nil || link.Team != workerv1.TeamLocal || !bytes.Equal(link.PlacementKey, first.Key.Public().(ed25519.PublicKey)) {
		t.Fatalf("link after the join = %+v, %v", link, err)
	}

	other := testprimary.Start(t, "127.0.0.1:0")
	_, err = hostlink.Join(t.Context(), dir, other.Addr(), other.Code, "", true)
	if err == nil || !strings.Contains(err.Error(), "is pinned to the main machine "+first.ServerID) {
		t.Fatalf("join to another primary = %v", err)
	}
	if other.Joined() {
		t.Error("the other primary took this machine's key")
	}

	rekeyed := first.Rekeyed(t)
	_, err = hostlink.Join(t.Context(), dir, rekeyed.Addr(), rekeyed.Code, "", true)
	if err == nil || !strings.Contains(err.Error(), "a placement key other than the ones this machine pinned") {
		t.Fatalf("join to the primary with another placement key = %v", err)
	}
	unkeyed := first.Unkeyed(t)
	_, err = hostlink.Join(t.Context(), dir, unkeyed.Addr(), unkeyed.Code, "", true)
	if err == nil || !strings.Contains(err.Error(), "the main machine showed no team and placement key") {
		t.Fatalf("join to the primary showing no placement key = %v", err)
	}
	after, err := os.ReadFile(hostlink.LinkPath(dir))
	if err != nil || !bytes.Equal(after, record) {
		t.Fatalf("the record changed: %s, %v; it was %s", after, err, record)
	}

	plain := testprimary.Start(t, "127.0.0.1:0").Unkeyed(t)
	fresh := t.TempDir()
	if _, err = hostlink.Join(t.Context(), fresh, plain.Addr(), plain.Code, "", true); err != nil {
		t.Fatal(err)
	}
	if link, err = hostlink.ReadLink(fresh); err != nil || link.Pinned() || link.HostID != testprimary.HostID {
		t.Fatalf("link after a join to a primary with no placement key = %+v, %v", link, err)
	}
}

// A record of an earlier join that cannot be read, that names no server,
// or that holds a team or a placement key no join writes, may be a pin:
// the machine joins no primary, and the record stays as it was. A record
// of a join that pinned nothing is replaced.
func TestAJoinKeepsARecordItCannotRead(t *testing.T) {
	primary := testprimary.Start(t, "127.0.0.1:0")
	for name, record := range map[string]string{
		"null":        `null`,
		"empty":       `{}`,
		"no server":   `{"primary": "192.0.2.1:22", "host_id": "host1"}`,
		"a short key": `{"primary": "192.0.2.1:22", "server_id": "` + primary.ServerID + `", "team": "tlocal", "placement_key": "AQ=="}`,
		"a bad team":  `{"primary": "192.0.2.1:22", "server_id": "` + primary.ServerID + `", "team": "T local", "placement_key": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}`,
		"malformed":   `{"primary": "192.0.2.1:22", "server_id": "srv0", "team": "tlocal", "placement`,
		"key alone":   `{"primary": "192.0.2.1:22", "server_id": "srv0", "placement_key": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}`,
		"team alone":  `{"primary": "192.0.2.1:22", "server_id": "srv0", "team": "tlocal"}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(hostlink.LinkPath(dir)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(hostlink.LinkPath(dir), []byte(record), 0o600); err != nil {
				t.Fatal(err)
			}
			if joined, err := hostlink.Join(t.Context(), dir, primary.Addr(), primary.Code, "", true); err == nil {
				t.Fatalf("the join made %+v", joined)
			}
			if primary.Joined() {
				t.Error("the primary took this machine's key")
			}
			if after, err := os.ReadFile(hostlink.LinkPath(dir)); err != nil || string(after) != record {
				t.Errorf("the record is %s, %v; it was %s", after, err, record)
			}
			if _, err := os.Stat(hostlink.KeyPath(dir)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the refused join left a key: %v", err)
			}
		})
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(hostlink.LinkPath(dir)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hostlink.LinkPath(dir), []byte(`{"primary": "192.0.2.1:22", "server_id": "srv0", "host_id": "host9"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := hostlink.Join(t.Context(), dir, primary.Addr(), primary.Code, "", true); err != nil {
		t.Fatalf("a join over a record that pinned nothing: %v", err)
	}
	if link, err := hostlink.ReadLink(dir); err != nil || !link.Pinned() || link.ServerID != primary.ServerID {
		t.Fatalf("link after that join = %+v, %v", link, err)
	}
}

// The same suite against a host on a second machine, which a person joins
// by hand while this test waits. It runs only when asked:
//
//	CLOUDFIELD_BARE_LISTEN=0.0.0.0:2299 \
//	CLOUDFIELD_BARE_IMAGE=<an image by digest with /bin/sh, cat and sleep> \
//	CLOUDFIELD_BARE_CODE_FILE=/tmp/join-code \
//	go test -run TestASecondMachine -count=1 -timeout 30m -v ./internal/hostbare/
//
// and then, on the second machine, with the code the file holds:
//
//	sudo cloudfield-server host join <this machine>:2299 --bare-vms
//
// The suite's CutLink case reads a process's output across a cut of the
// link and NothingLeft lists the host's VMs after every case has ended
// its own.
func TestASecondMachine(t *testing.T) {
	listen, img, codeFile := os.Getenv("CLOUDFIELD_BARE_LISTEN"), os.Getenv("CLOUDFIELD_BARE_IMAGE"), os.Getenv("CLOUDFIELD_BARE_CODE_FILE")
	if listen == "" || img == "" || codeFile == "" {
		t.Skip("needs CLOUDFIELD_BARE_LISTEN, CLOUDFIELD_BARE_IMAGE and CLOUDFIELD_BARE_CODE_FILE, and a second machine to join")
	}
	p := testprimary.Start(t, listen)
	if err := os.WriteFile(codeFile, []byte(p.Code+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Logf("listening on %s as server %s; the join code is in %s", p.Addr(), p.ServerID, codeFile)
	p.Conn(t, 20*time.Minute)
	conformance.Run(t, conformance.Peer{
		Conn:  func(t testing.TB) grpc.ClientConnInterface { return p.Conn(t, 2*time.Minute) },
		Cut:   func(t testing.TB) { p.Cut(t, 2*time.Minute) },
		Image: img, Team: workerv1.TeamLocal, Key: p.Key, Worker: testprimary.HostID, Controller: p.ServerID, Epoch: p.Epoch,
	})
}
