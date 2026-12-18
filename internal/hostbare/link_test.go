package hostbare_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/3xDevOps/cloudfield/internal/hostbare"
	"github.com/3xDevOps/cloudfield/internal/hostbare/baretest"
	"github.com/3xDevOps/cloudfield/internal/hostbare/testprimary"
	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/wire/conformance"
	workerv1 "github.com/3xDevOps/cloudfield/wire/worker/v1"
)

// linked is a host that joined a test primary and serves bare VMs of a
// stand-in engine on its link.
type linked struct {
	primary *testprimary.Primary
	dir     string
	engine  *baretest.Engine
}

func joinAndServe(t *testing.T) *linked {
	t.Helper()
	l := &linked{primary: testprimary.Start(t, "127.0.0.1:0"), dir: t.TempDir(), engine: baretest.NewEngine()}
	joined, err := hostlink.Join(t.Context(), l.dir, l.primary.Addr(), l.primary.Code, true)
	if err != nil || joined.HelloErr != nil {
		t.Fatalf("join = %v, hello %v", err, joined.HelloErr)
	}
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
	served := make(chan error, 1)
	go svc.Run(ctx, 200*time.Millisecond)
	go func() {
		served <- hostlink.Serve(ctx, l.dir, 0, hostlink.ServeOptions{
			Calls: hostpb.UnimplementedHostServer{},
			Services: func(g grpc.ServiceRegistrar) {
				workerv1.RegisterVMsServer(g, svc)
				workerv1.RegisterProcessesServer(g, svc)
			},
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	return l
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
	if _, err := hostlink.Join(t.Context(), dir, first.Addr(), first.Code, true); err != nil {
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
	_, err = hostlink.Join(t.Context(), dir, other.Addr(), other.Code, true)
	if err == nil || !strings.Contains(err.Error(), "is pinned to the Cloudfield server "+first.ServerID) {
		t.Fatalf("join to another primary = %v", err)
	}
	if other.Joined() {
		t.Error("the other primary took this machine's key")
	}

	rekeyed := first.Rekeyed(t)
	_, err = hostlink.Join(t.Context(), dir, rekeyed.Addr(), rekeyed.Code, true)
	if err == nil || !strings.Contains(err.Error(), "a placement key other than the ones this machine pinned") {
		t.Fatalf("join to the primary with another placement key = %v", err)
	}
	unkeyed := first.Unkeyed(t)
	_, err = hostlink.Join(t.Context(), dir, unkeyed.Addr(), unkeyed.Code, true)
	if err == nil || !strings.Contains(err.Error(), "the primary showed no team and placement key") {
		t.Fatalf("join to the primary showing no placement key = %v", err)
	}
	after, err := os.ReadFile(hostlink.LinkPath(dir))
	if err != nil || !bytes.Equal(after, record) {
		t.Fatalf("the record changed: %s, %v; it was %s", after, err, record)
	}

	plain := testprimary.Start(t, "127.0.0.1:0").Unkeyed(t)
	fresh := t.TempDir()
	if _, err = hostlink.Join(t.Context(), fresh, plain.Addr(), plain.Code, true); err != nil {
		t.Fatal(err)
	}
	if link, err = hostlink.ReadLink(fresh); err != nil || link.Pinned() || link.HostID != testprimary.HostID {
		t.Fatalf("link after a join to a primary with no placement key = %+v, %v", link, err)
	}
}

// A record of an earlier join that cannot be read, or that holds a team or
// a placement key without the other, may be a pin: the machine joins no
// primary, and the record stays as it was.
func TestAJoinKeepsARecordItCannotRead(t *testing.T) {
	for name, record := range map[string]string{
		"malformed":  `{"primary": "192.0.2.1:22", "server_id": "srv0", "team": "tlocal", "placement`,
		"key alone":  `{"primary": "192.0.2.1:22", "server_id": "srv0", "placement_key": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}`,
		"team alone": `{"primary": "192.0.2.1:22", "server_id": "srv0", "team": "tlocal"}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(hostlink.LinkPath(dir)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(hostlink.LinkPath(dir), []byte(record), 0o600); err != nil {
				t.Fatal(err)
			}
			primary := testprimary.Start(t, "127.0.0.1:0")
			if joined, err := hostlink.Join(t.Context(), dir, primary.Addr(), primary.Code, true); err == nil {
				t.Fatalf("the join made %+v", joined)
			}
			if primary.Joined() {
				t.Error("the primary took this machine's key")
			}
			if after, err := os.ReadFile(hostlink.LinkPath(dir)); err != nil || string(after) != record {
				t.Errorf("the record is %s, %v; it was %s", after, err, record)
			}
		})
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
