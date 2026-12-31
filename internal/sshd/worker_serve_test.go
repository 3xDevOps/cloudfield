//go:build linux

package sshd_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linktest"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/teamend"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// serveBed is one controller that admits certified workers and one
// worker's end, with what each was asked in the order it was asked.
type serveBed struct {
	// answer, when set, is what Answered does.
	answer  func() error
	addr    string
	hostKey ssh.PublicKey
	public  ed25519.PublicKey
	private ed25519.PrivateKey
	link    *workercheck.Link

	mu sync.Mutex
	// refuse, noOpen and noGuard are what the controller's hook, the
	// worker's Open and its Guard answer when set.
	refuse, noOpen, noGuard error
	events                  []string
	presented               []workeradmission.Presented
	conns                   []*sshd.HostConn
	shown                   []ssh.PublicKey
}

func newServeBed(t *testing.T) *serveBed {
	t.Helper()
	b := &serveBed{link: &workercheck.Link{Team: "taaaaaaaaaaaa", Epoch: 3}}
	var err error
	if b.public, b.private, err = ed25519.GenerateKey(rand.Reader); err != nil {
		t.Fatal(err)
	}
	b.addr, b.hostKey = sshd.NewWorkerEnv(t, nil, b.admit)
	return b
}

func (b *serveBed) note(event string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, event)
}

func (b *serveBed) told() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.events, " ")
}

func (b *serveBed) admit(_ context.Context, conn *sshd.HostConn, p workeradmission.Presented) (string, func(), error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.presented, b.conns = append(b.presented, p), append(b.conns, conn)
	if b.refuse != nil {
		return "", nil, b.refuse
	}
	return "team-certificate", func() { b.note("controller-ended") }, nil
}

// Up, Answered, Down, Unconfirmed and Link are the bed as the fence of
// its one link.
func (b *serveBed) Up() error { b.note("up"); return nil }
func (b *serveBed) Answered() error {
	if b.answer != nil {
		return b.answer()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.events) == 0 || b.events[len(b.events)-1] != "answered" {
		b.events = append(b.events, "answered")
	}
	return nil
}
func (b *serveBed) Down()               { b.note("down") }
func (b *serveBed) Unconfirmed() string { return "" }
func (b *serveBed) Link() uint64        { return 1 }

// conn is the worker's connection to the bed's controller.
func (b *serveBed) conn() teamend.Conn {
	return teamend.Conn{
		Target:      workercheck.DialTarget{Team: b.link.Team, Address: b.addr, Epoch: 3, Seq: 7, Ref: strings.Repeat("ab", 32)},
		Key:         b.private,
		Certificate: "machine-certificate",
		HostKey: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.shown = append(b.shown, key)
			return nil
		},
		Open: func(certificate string, shut func()) (*workercheck.Link, error) {
			b.note("open:" + certificate)
			b.mu.Lock()
			defer b.mu.Unlock()
			if shut == nil {
				return nil, errors.New("no shut")
			}
			return b.link, b.noOpen
		},
		Closed: func(l *workercheck.Link) {
			if l == b.link {
				b.note("closed")
			}
		},
		Guard: func(l *workercheck.Link) (hostlink.Guard, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			if l != b.link {
				return nil, errors.New("another link")
			}
			return b, b.noGuard
		},
		// No call and no stream reaches the session path in this test.
		Streams: teamend.Streams{Residents: new(fleetsession.Sessions).Residents(nil)},
	}
}

// eventually waits for the bed to have been told one of want, in that
// order and
// nothing else.
func (b *serveBed) eventually(t *testing.T, want ...string) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); !slices.Contains(want, b.told()); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the bed was told %q, want %q", b.told(), want)
		}
	}
}

// A worker claims with its own key, certificate and order, opens its link
// with the certificate the controller answered and only then raises its
// fence and serves. Each answered heartbeat reaches the fence. When the
// worker stops, the fence goes down before the link is closed, and the
// controller is told its connection ended.
func TestAWorkerServesTheControllerThatAdmittedIt(t *testing.T) {
	t.Parallel()
	b := newServeBed(t)
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- teamend.Serve(ctx, b.conn()) }()
	b.eventually(t, "open:team-certificate up answered")

	b.mu.Lock()
	p, conn, shown := b.presented[0], b.conns[0], b.shown
	asked := len(b.presented)
	b.mu.Unlock()
	if asked != 1 || !p.PeerKey.Equal(b.public) || p.MachineCertificate != "machine-certificate" ||
		p.OrderAction != workeradmission.Assign || p.OrderRef != strings.Repeat("ab", 32) || p.OrderEpoch != 3 || p.OrderSeq != 7 {
		t.Fatalf("the controller was asked %d times and presented %+v", asked, p)
	}
	if len(shown) == 0 || !bytes.Equal(shown[0].Marshal(), b.hostKey.Marshal()) {
		t.Fatal("the worker was not shown the controller's host key")
	}
	wait, done := context.WithTimeout(context.Background(), time.Minute)
	defer done()
	if err := conn.Linked(wait); err != nil {
		t.Fatalf("the worker opened no down channel: %v", err)
	}

	cancel()
	if err := <-served; err != nil {
		t.Fatalf("serve after its context ended = %v", err)
	}
	// Cancellation closes the socket independently of the worker lowering its fence.
	b.eventually(t, "open:team-certificate up answered down closed controller-ended",
		"open:team-certificate up answered down controller-ended closed",
		"open:team-certificate up answered controller-ended down closed")
	if err := conn.Linked(wait); !errors.Is(err, sshd.ErrHostNotLinked) {
		t.Fatalf("the controller's connection after the worker stopped: %v", err)
	}
}

// A worker whose link ends while its connection has gone quiet lets go of
// it at once, so that it dials again: it waits for no last word from a
// controller it does not hear.
func TestAWorkerLeavesAConnectionThatWentQuiet(t *testing.T) {
	t.Parallel()
	b := newServeBed(t)
	proxy := linktest.New(t, b.addr)
	lost := errors.New("the link is lost")
	quiet := make(chan struct{})
	b.answer = func() error {
		proxy.SetDrop(true)
		close(quiet)
		return lost
	}
	conn := b.conn()
	conn.Target.Address = proxy.Addr()
	served := make(chan error, 1)
	go func() { served <- teamend.Serve(context.Background(), conn) }()
	<-quiet
	select {
	case err := <-served:
		if !errors.Is(err, lost) {
			t.Fatalf("serve = %v, want the guard's error", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the worker still holds a connection that went quiet 20 seconds ago")
	}
}

// A connection that goes quiet while the link is still being set up is
// given up too: no heartbeat watches it yet.
func TestAWorkerGivesUpALinkThatWentQuietWhileItOpened(t *testing.T) {
	t.Parallel()
	b := newServeBed(t)
	proxy := linktest.New(t, b.addr)
	conn := b.conn()
	conn.Target.Address = proxy.Addr()
	guard := conn.Guard
	conn.Guard = func(l *workercheck.Link) (hostlink.Guard, error) {
		proxy.SetDrop(true)
		return guard(l)
	}
	served := make(chan error, 1)
	go func() { served <- teamend.Serve(context.Background(), conn) }()
	select {
	case err := <-served:
		if err == nil {
			t.Fatal("serve returned nil for a link that never came up")
		}
	case <-time.After(time.Minute):
		t.Fatal("the worker still waits for a controller that went quiet a minute ago")
	}
}

// A worker the controller refuses opens no link. One that does not take
// the controller's certificate ends the connection it was admitted on and
// raises no fence. One with no fence for its link serves nothing and
// closes the link it opened.
func TestAWorkerServesNothingOnALinkThatDidNotOpen(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		set     func(b *serveBed)
		want    []string
		refused bool
	}{
		"the controller refuses the claim": {func(b *serveBed) { b.refuse = errors.New("no such order") }, []string{""}, true},
		"the worker refuses the certificate": {
			func(b *serveBed) { b.noOpen = errors.New("another team") }, []string{"open:team-certificate controller-ended"}, true,
		},
		"the link has no fence": {
			func(b *serveBed) { b.noGuard = errors.New("no fence") }, []string{"open:team-certificate closed controller-ended", "open:team-certificate controller-ended closed"}, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newServeBed(t)
			tc.set(b)
			err := teamend.Serve(context.Background(), b.conn())
			var refused *hostlink.Refused
			if err == nil || errors.As(err, &refused) != tc.refused {
				t.Fatalf("serve = %v", err)
			}
			if refused != nil && strings.Contains(refused.Reason, "no such order") {
				t.Fatalf("the refusal carries the controller's own reason: %q", refused.Reason)
			}
			b.eventually(t, tc.want...)
		})
	}
}
