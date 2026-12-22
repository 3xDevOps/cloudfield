package vm

import (
	"io"
	"net"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type pipeOutput struct {
	runtime.Attachment
	stdout, stderr *io.PipeReader
}

func (p pipeOutput) Stdout() io.Reader { return p.stdout }
func (p pipeOutput) Stderr() io.Reader { return p.stderr }

func (p pipeOutput) Close() error {
	_ = p.stdout.Close()
	return p.stderr.Close()
}

func TestAnExecutionWhoseOutputFailsEndsWithTheFailure(t *testing.T) {
	stdout, in := io.Pipe()
	stderr, _ := io.Pipe()
	go func() { _, _ = io.WriteString(in, "output") }()
	fail := writerFunc(func([]byte) (int, error) { panic("output not handled") })
	aborted := false
	err := copyStreams(t.Context(), "vm-1", pipeOutput{stdout: stdout, stderr: stderr}, fail, io.Discard, func() { aborted = true })
	if err == nil || !aborted {
		t.Fatalf("err = %v, aborted = %v; want the failure and an abort", err, aborted)
	}
}

type failingConn struct{ net.Conn }

func (failingConn) Read([]byte) (int, error) { panic("connection not handled") }

func TestAConnectionWhoseCopyFailsCloses(t *testing.T) {
	src, srcPeer := net.Pipe()
	dst, dstPeer := net.Pipe()
	halfCopy("vsock", dst, failingConn{src})
	for name, peer := range map[string]net.Conn{"source": srcPeer, "destination": dstPeer} {
		if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
			t.Errorf("read from the %s = %v, want EOF", name, err)
		}
	}
}

func TestDNSRelayAnswersTheQueryAfterOneThatFails(t *testing.T) {
	want := netip.MustParseAddr("192.0.2.7")
	resolver := fakeResolver(t, "relay.aether.test.", want)
	loopback := netip.MustParseAddr("127.0.0.1")
	var queries atomic.Int32
	r, err := listenDNS(loopback, netip.MustParsePrefix("127.0.0.0/8"), func() []netip.AddrPort {
		if queries.Add(1) == 1 {
			panic("query not handled")
		}
		return []netip.AddrPort{resolver}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	_, port := r.ports()
	got, err := lookupVia("tcp", netip.AddrPortFrom(loopback, port).String(), 2*dnsTimeout)
	if err != nil || !slices.Equal(got, []netip.Addr{want}) || queries.Load() < 2 {
		t.Fatalf("lookup = %v, %v after %d queries, want %v from the second", got, err, queries.Load(), want)
	}
	deadline := time.Now().Add(dnsTimeout)
	for {
		r.mu.Lock()
		inFlight := r.inFlight
		r.mu.Unlock()
		if inFlight == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d queries still hold a place", inFlight)
		}
		time.Sleep(time.Millisecond)
	}
}
