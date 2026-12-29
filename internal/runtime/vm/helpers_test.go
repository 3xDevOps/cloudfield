package vm

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

func TestHelperRelayReachesAHostSocketFromTheVMsDirectory(t *testing.T) {
	root := t.TempDir()
	e := &engine{root: root, helperRelays: map[string]map[uint32]*helperRelay{}}
	rec := &record{Key: "run-relay", UnitID: os.Getuid()}
	if err := os.Mkdir(e.dir(rec.Key), 0o755); err != nil {
		t.Fatal(err)
	}
	targets := t.TempDir()
	serve := func(name string) string {
		path := filepath.Join(targets, name+".sock")
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}
				line, _ := bufio.NewReader(conn).ReadString('\n')
				_, _ = fmt.Fprintf(conn, "%s answers %s", name, line)
				_ = conn.Close()
			}
		}()
		return path
	}
	a, b := serve("a"), serve("b")
	ask := func(port uint32) string {
		t.Helper()
		conn, err := net.Dial("unix", fmt.Sprintf("%s_%d", e.path(rec.Key, vsockSocket), port))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		_, _ = conn.Write([]byte("hello\n"))
		answer, _ := bufio.NewReader(conn).ReadString('\n')
		return strings.TrimSpace(answer)
	}

	if err := e.relayHelper(rec, guest.HelperPortBase-1, a); err == nil {
		t.Fatal("a helper's socket took a port of the session")
	}
	for port, target := range map[uint32]string{guest.HelperPortBase: a, guest.HelperPortBase + 1: b} {
		// A repeat keeps the relay that stands.
		for range 2 {
			if err := e.relayHelper(rec, port, target); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := e.relayHelper(rec, guest.HelperPortBase, b); err == nil {
		t.Fatal("a port that reaches one socket was pointed at another")
	}
	if got := ask(guest.HelperPortBase) + ", " + ask(guest.HelperPortBase+1); got != "a answers hello, b answers hello" {
		t.Fatalf("the relays answered %q", got)
	}

	e.stopHelperRelay(rec.Key, guest.HelperPortBase)
	if _, err := os.Lstat(fmt.Sprintf("%s_%d", e.path(rec.Key, vsockSocket), guest.HelperPortBase)); err == nil {
		t.Fatal("a stopped relay left its socket")
	}
	if got := ask(guest.HelperPortBase + 1); got != "b answers hello" {
		t.Fatalf("the other relay answered %q after one stopped", got)
	}
	// A socket file an earlier server left has no listener: a new relay
	// takes its place.
	stale, err := net.Listen("unix", fmt.Sprintf("%s_%d", e.path(rec.Key, vsockSocket), guest.HelperPortBase))
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = stale.Close()
	if err = e.relayHelper(rec, guest.HelperPortBase, a); err != nil {
		t.Fatal(err)
	}
	if got := ask(guest.HelperPortBase); got != "a answers hello" {
		t.Fatalf("the relay over a stale socket answered %q", got)
	}
	e.stopHelperRelays(rec.Key)
	left, _ := filepath.Glob(e.path(rec.Key, vsockSocket) + "_*")
	if len(left) != 0 {
		t.Fatalf("the VM's relays left %v", left)
	}
}

func TestAHelperRelayMadeDuringAStopKeepsItsSocket(t *testing.T) {
	e := &engine{root: t.TempDir(), helperRelays: map[string]map[uint32]*helperRelay{}}
	rec := &record{Key: "run-relay", UnitID: os.Getuid()}
	if err := os.Mkdir(e.dir(rec.Key), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "host.sock")
	host, err := net.Listen("unix", target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	go func() {
		for {
			conn, acceptErr := host.Accept()
			if acceptErr != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	port := uint32(guest.HelperPortBase)
	path := fmt.Sprintf("%s_%d", e.path(rec.Key, vsockSocket), port)
	if err = e.relayHelper(rec, port, target); err != nil {
		t.Fatal(err)
	}
	for range 200 {
		var wg sync.WaitGroup
		wg.Go(func() { e.stopHelperRelay(rec.Key, port) })
		wg.Go(func() {
			if conn, dialErr := net.Dial("unix", path); dialErr == nil {
				_ = conn.Close()
			}
		})
		wg.Go(func() {
			// Until the stop has taken the old relay this keeps it; the
			// link after the loop then makes the new one.
			if linkErr := e.relayHelper(rec, port, target); linkErr != nil {
				t.Error(linkErr)
			}
		})
		wg.Wait()
		if err = e.relayHelper(rec, port, target); err != nil {
			t.Fatal(err)
		}
		conn, dialErr := net.Dial("unix", path)
		if dialErr != nil {
			t.Fatalf("a relay that stands lost its socket: %v", dialErr)
		}
		_ = conn.Close()
	}
	e.stopHelperRelays(rec.Key)
}

// A VM that ran helpers may hold some on its disks, so it runs them on
// every later boot, with the server's switch off too. A VM first booted
// with the switch off runs none.
func TestAVMThatRanHelpersRunsThemOnceTheSwitchIsOff(t *testing.T) {
	h := newHarness(t)
	h.engine.cfg.Helpers = true
	h.createStarted("run-a", sessionSpec("run-a"))
	h.engine.cfg.Helpers = false
	h.createStarted("run-b", sessionSpec("run-b"))
	if args := strings.Join(h.units.last().launch.Args, " "); strings.Contains(args, "cloudfield.helpers") {
		t.Errorf("a VM first booted with the switch off is told to run helpers: %s", args)
	}
	if err := h.engine.stop(t.Context(), "run-a", time.Second); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.start(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if args := strings.Join(h.units.last().launch.Args, " "); !strings.Contains(args, "cloudfield.helpers=1") {
		t.Errorf("a VM that ran helpers boots without them once the switch is off: %s", args)
	}
}

func TestOnlyASessionsVMIsToldToRunHelpers(t *testing.T) {
	h := newHarness(t)
	h.engine.cfg.Helpers = true
	h.createStarted("run-a", sessionSpec("run-a"))
	if args := strings.Join(h.units.last().launch.Args, " "); !strings.Contains(args, "cloudfield.helpers=1") {
		t.Errorf("a session's VM is not told to run helpers: %s", args)
	}
	host := &Host{e: h.engine}
	if err := host.CreateBare(t.Context(), "bare-tlocal-a", BareSpec{Image: bareImage, CPUMillis: 1000, MemoryBytes: 1 << 30, EndsAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := host.Start(t.Context(), "bare-tlocal-a"); err != nil {
		t.Fatal(err)
	}
	if args := strings.Join(h.units.last().launch.Args, " "); strings.Contains(args, "cloudfield.helpers") {
		t.Errorf("a bare VM, which has no session, is told to run helpers: %s", args)
	}
}
