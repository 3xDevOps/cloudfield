package helper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

const keeperSocket = keeperRoot + "/k1/keeper.sock"

// parked waits until a goroutine's stack satisfies at, as one that waits
// for a lock the test holds.
func parked(t *testing.T, name string, at func(stack []string) bool) {
	t.Helper()
	buf := make([]byte, 1<<20)
	for deadline := time.Now().Add(stepBound); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		n := runtime.Stack(buf, true)
		for _, g := range strings.Split(string(buf[:n]), "\n\n") {
			var calls []string
			for _, line := range strings.Split(g, "\n") {
				if !strings.HasPrefix(line, "\t") {
					calls = append(calls, line)
				}
			}
			if at(calls) {
				return
			}
		}
	}
	t.Fatalf("%s: no goroutine got there within %s", name, stepBound)
}

// waitsFor reports a goroutine parked on lock, such as "sync.(*Mutex).Lock",
// in a call of caller, whose stack holds each of within.
func waitsFor(lock, caller string, within ...string) func([]string) bool {
	return func(calls []string) bool {
		if !strings.Contains(calls[0], " [sync.") {
			return false
		}
		i := slices.IndexFunc(calls, func(c string) bool { return strings.HasPrefix(c, lock+"(") })
		if i < 0 || i+1 == len(calls) || !strings.Contains(calls[i+1], caller) {
			return false
		}
		for _, w := range within {
			if !slices.ContainsFunc(calls, func(c string) bool { return strings.Contains(c, w) }) {
				return false
			}
		}
		return true
	}
}

func TestAHangUpKeepsWhatTheConnectionReadBeforeIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	p, err := newProcesses(nil).connect(t.Context(), "c", path, path)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peer.Close() }()
	parked(t, "the pump's read", func(calls []string) bool {
		return strings.Contains(calls[0], " [IO wait") &&
			slices.ContainsFunc(calls, func(c string) bool { return strings.Contains(c, "(*output).pump(") }) &&
			slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "os.(*File).Read(") })
	})
	// With the stream held, the hang-up and then a reader of the stream's
	// end wait for it, and the pump reads x and waits behind them.
	p.stdout.mu.Lock()
	go p.hangUp()
	parked(t, "the hang-up", waitsFor("sync.(*Mutex).Lock", "(*output).", "(*process).hangUp("))
	type end struct {
		at     int64
		closed bool
	}
	ends := make(chan end, 1)
	go func() {
		at, _, closed, _ := p.stdout.readAt(t.Context(), -1, 0)
		ends <- end{at, closed}
	}()
	parked(t, "the reader", waitsFor("sync.(*Mutex).Lock", "(*output).readAt("))
	if _, err = io.WriteString(peer, "x"); err != nil {
		t.Fatal(err)
	}
	parked(t, "the pump's append", waitsFor("sync.(*Mutex).Lock", "(*output).append("))
	p.stdout.mu.Unlock()
	var seen end
	within(t, "the reader", func() { seen = <-ends })
	if seen.closed && seen.at == 0 {
		t.Fatal("the stream ended before x, which the pump had read")
	}
	within(t, "the connection's end", func() { <-p.done })
	if _, got, closed, readErr := p.stdout.readAt(t.Context(), 0, 1<<10); readErr != nil || string(got) != "x" || closed {
		t.Fatalf("the stream holds %q, closed %v: %v; want x", got, closed, readErr)
	}
	if _, rest, closed, readErr := p.stdout.readAt(t.Context(), 1, 1<<10); readErr != nil || !closed || len(rest) != 0 {
		t.Fatalf("after x the stream holds %q, closed %v: %v", rest, closed, readErr)
	}
}

func TestAConnectEndedWhileItWaitedForTheTableDialsNothing(t *testing.T) {
	table, vm := keeperHelpers(t)
	l := keeperListener(t, vm)
	resolving := make(chan struct{})
	dialDir := table.system.dialDir
	table.system.dialDir = func(s *slot, dir string) string {
		close(resolving)
		return dialDir(s, dir)
	}
	// As a start of another process holds the table.
	table.procs.mu.Lock()
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() {
		ended <- table.connectHelper(ctx, helperStart("a", "one").GetHelper(), "late", keeperSocket)
	}()
	<-resolving
	parked(t, "the call", waitsFor("sync.(*Mutex).Lock", "(*processes).connect("))
	cancel()
	table.procs.mu.Unlock()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Fatalf("a call that ended while it waited for the table: %v", err)
	}
	dialledNothing(t, table, l, "late")
}

// endAfterTheDial makes a call of helper a that ends once it dialled, while
// it waits to record the connection with the helper, and returns the
// socket's end of the connection and the call's answer.
func endAfterTheDial(t *testing.T, table *slots, l *net.UnixListener, id string) (net.Conn, error) {
	t.Helper()
	s := table.byRun["a"]
	// As a removal hanging up the helper's connections holds them.
	s.connMu.Lock()
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() {
		ended <- table.connectHelper(ctx, helperStart("a", "one").GetHelper(), id, keeperSocket)
	}()
	_ = l.SetDeadline(time.Now().Add(stepBound))
	peer, err := l.Accept()
	if err == nil {
		parked(t, "the call", waitsFor("sync.(*Mutex).Lock", "(*slots).connectHelper("))
	}
	cancel()
	s.connMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	return peer, <-ended
}

func TestAConnectThatEndedAfterItDialledLeavesNoConnection(t *testing.T) {
	table, vm := keeperHelpers(t)
	l := keeperListener(t, vm)
	peer, err := endAfterTheDial(t, table, l, "late")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a call that ended after it dialled: %v", err)
	}
	// The guest hung up before it answered.
	_ = peer.SetReadDeadline(time.Now().Add(stepBound))
	if n, readErr := peer.Read(make([]byte, 1)); n != 0 || !errors.Is(readErr, io.EOF) {
		t.Fatalf("the socket's end of the connection read %d bytes, %v", n, readErr)
	}
	if _, err = table.procs.get("late"); !errors.Is(err, errUnknown) {
		t.Fatalf("the ended call left a connection: %v", err)
	}
	if s := table.byRun["a"]; len(s.conns) != 0 {
		t.Fatalf("the helper holds %d connections", len(s.conns))
	}
}

// churnExits records n made-up processes that exited.
func churnExits(t *processes, n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range n {
		q := &process{id: fmt.Sprintf("churn-%d", i), done: make(chan struct{}), stdout: newOutput(false), stderr: newOutput(false)}
		close(q.done)
		t.byID[q.id] = q
		t.retire(q)
	}
}

func TestARetryUnderTheIDOfAnEndedCallKeepsItsConnection(t *testing.T) {
	table, vm := keeperHelpers(t)
	l := keeperListener(t, vm)
	if _, err := endAfterTheDial(t, table, l, "late"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a call that ended after it dialled: %v", err)
	}
	retried := make(chan error, 1)
	go func() {
		retried <- table.connectHelper(t.Context(), helperStart("a", "one").GetHelper(), "late", keeperSocket)
	}()
	peer, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peer.Close() }()
	if err = <-retried; err != nil {
		t.Fatalf("the retry: %v", err)
	}
	p, err := table.procs.get("late")
	if err != nil {
		t.Fatal(err)
	}
	// The ended call's exit was the first; this is the one that makes
	// maxKept since.
	churnExits(table.procs, maxKept-1)
	if got, getErr := table.procs.get("late"); getErr != nil || got != p {
		t.Fatalf("after %d exits the retry's connection is %p, %v; want %p", maxKept-1, got, getErr, p)
	}
	p.stdout.mu.Lock()
	closed := p.stdout.closed
	p.stdout.mu.Unlock()
	if closed || p.exited() {
		t.Fatalf("the retry's connection ended: stream closed %v, exited %v", closed, p.exited())
	}
}

func TestForgettingAConnectionLeavesTheNextUnderItsID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			conn, acceptErr := l.Accept()
			if acceptErr != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	procs := newProcesses(nil)
	connected := func() *process {
		p, connErr := procs.connect(t.Context(), "c", path, path)
		if connErr != nil {
			t.Fatal(connErr)
		}
		within(t, "the connection's end", func() { <-p.done })
		return p
	}
	first := connected()
	procs.forget(first)
	next := connected()
	procs.forget(first)
	if got, getErr := procs.get("c"); getErr != nil || got != next {
		t.Fatalf("forgetting the first connection again left %p, %v; want the next, %p", got, getErr, next)
	}
}

func TestAConnectThatEndedWhileItResolvedAnswersItsEnd(t *testing.T) {
	table, vm := keeperHelpers(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	table.system.dialDir = func(*slot, string) string {
		cancel()
		return filepath.Join(vm.roots, "none")
	}
	if err := table.connectHelper(ctx, helperStart("a", "one").GetHelper(), "late", keeperSocket); !errors.Is(err, context.Canceled) {
		t.Fatalf("a call that ended while it resolved a path the VM lacks: %v", err)
	}
}

func TestAnInputCloseAfterThePeerClosedIsAccepted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	procs := newProcesses(nil)
	p, err := procs.connect(t.Context(), "c", path, path)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	// The close waits for the input, the peer replies and closes, and the
	// pump ends; the connection's own close of its input waits behind.
	p.stdinMu.Lock()
	closed := make(chan error, 1)
	go func() {
		_, writeErr := (&service{procs: procs}).Write(t.Context(), &guestpb.WriteRequest{Id: "c", Close: true})
		closed <- writeErr
	}()
	parked(t, "the close", waitsFor("sync.(*Mutex).Lock", "(*process).closeInput(", "(*service).Write("))
	if _, err = io.WriteString(peer, "the whole reply"); err != nil {
		t.Fatal(err)
	}
	_ = peer.Close()
	within(t, "the pump's end", func() { <-p.done })
	parked(t, "the connection's close", waitsFor("sync.(*Mutex).Lock", "(*process).closeInput(", "(*processes).connect.func"))
	p.stdinMu.Unlock()
	within(t, "the close", func() { err = <-closed })
	if err != nil {
		t.Fatalf("closing the input after the peer closed: %v", err)
	}
	if _, got, eof, readErr := p.stdout.readAt(t.Context(), 0, 1<<10); readErr != nil || string(got) != "the whole reply" || eof {
		t.Fatalf("the reply reads %q, end %v: %v", got, eof, readErr)
	}
	if _, rest, eof, readErr := p.stdout.readAt(t.Context(), int64(len("the whole reply")), 1<<10); readErr != nil || !eof || len(rest) != 0 {
		t.Fatalf("after the reply the stream holds %q, end %v: %v", rest, eof, readErr)
	}
}
