package vm

import (
	"bytes"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

type failingConn struct{ net.Conn }

func (failingConn) Read([]byte) (int, error) { panic("connection not handled") }

func TestAConnectionWhoseCopyFailsCloses(t *testing.T) {
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	src, srcPeer := net.Pipe()
	dst, dstPeer := net.Pipe()
	halfCopy("vsock", dst, failingConn{src})
	for name, peer := range map[string]net.Conn{"source": srcPeer, "destination": dstPeer} {
		if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
			t.Errorf("read from the %s = %v, want EOF", name, err)
		}
	}
	if !strings.Contains(log.String(), "id=vsock ") {
		t.Errorf("log lacks the relay's socket:\n%s", log.String())
	}
}

func TestDNSRelayAnswersTheQueryAfterOneThatFails(t *testing.T) {
	resolver := fakeResolver(t, "relay.aether.test.", netip.MustParseAddr("192.0.2.7"))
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
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 7, RecursionDesired: true})
	question := dnsmessage.Question{Name: dnsmessage.MustNewName("relay.aether.test."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}
	if err = b.StartQuestions(); err == nil {
		err = b.Question(question)
	}
	if err != nil {
		t.Fatal(err)
	}
	query, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	_, port := r.ports()
	ask := func() ([]byte, error) {
		c, err := net.Dial("tcp", netip.AddrPortFrom(loopback, port).String())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(2 * dnsTimeout))
		if err := writeDNSMessage(c, query); err != nil {
			t.Fatal(err)
		}
		return readDNSMessage(c)
	}
	if _, err := ask(); err != io.EOF {
		t.Errorf("first query = %v, want its connection closed", err)
	}
	if reply, err := ask(); err != nil || !bytes.Contains(reply, []byte{192, 0, 2, 7}) {
		t.Errorf("second query = %x, %v; want 192.0.2.7", reply, err)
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
