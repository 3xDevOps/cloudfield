package hostlink

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"testing"

	"golang.org/x/crypto/ssh"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linktest"
)

// echoed sends text on a new connection of f and reads it back.
func echoed(t *testing.T, f *Fleet, text string) error {
	t.Helper()
	conn, err := f.DialContext(t.Context(), "tcp", "nowhere.example:1")
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if _, err = conn.Write([]byte(text)); err != nil {
		return err
	}
	got := make([]byte, len(text))
	if _, err = io.ReadFull(conn, got); err != nil {
		return err
	}
	if string(got) != text {
		return fmt.Errorf("the fleet channel echoed %q, want %q", got, text)
	}
	return nil
}

// The fleet service is reached on the link that is up, by the host key the
// link proved, and again on the link that takes a cut one's place.
func TestTheFleetIsReachedOnTheLinkThatIsUp(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	proxy := linktest.New(t, p.ln.Addr().String())
	f := &Fleet{}
	if _, err := f.DialContext(t.Context(), "tcp", ""); !errors.Is(err, errLinkDown) {
		t.Fatalf("a dial with no link = %v, want errLinkDown", err)
	}
	early := make(chan error, 1)
	go func() { early <- echoed(t, f, "sent before the link was up") }()
	l := startLinkWith(t, proxy.Addr(), edgeproto.ServerID(p.key.PublicKey()), ServeOptions{Fleet: f})
	first := waitStatus(t, l, "connected", func(s Status) bool { return s.State == StateConnected })
	waitFleet := func(what string) {
		t.Helper()
		waitStatus(t, l, what, func(Status) bool { return echoed(t, f, what) == nil })
	}
	if err := <-early; err != nil {
		t.Errorf("a dial a moment before the link = %v, want it carried", err)
	}
	waitFleet("reachable")
	key, err := f.PrimaryKey()
	if err != nil || edgeproto.ServerID(mustPublic(t, key)) != edgeproto.ServerID(p.key.PublicKey()) {
		t.Errorf("the link's key = %x, %v, want the server's", key, err)
	}
	proxy.Cut()
	waitStatus(t, l, "connected again", func(s Status) bool { return s.State == StateConnected && s.Since.After(first.Since) })
	waitFleet("reachable again")
}

func TestAServerWithNoFleetChannelIsNamed(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	p.noFleet = true
	f := &Fleet{}
	l := startLinkWith(t, p.ln.Addr().String(), edgeproto.ServerID(p.key.PublicKey()), ServeOptions{Fleet: f})
	waitStatus(t, l, "refusing the fleet channel", func(Status) bool {
		_, err := f.DialContext(t.Context(), "tcp", "")
		return errors.Is(err, ErrNoFleet)
	})
}

func mustPublic(t *testing.T, key ed25519.PublicKey) ssh.PublicKey {
	t.Helper()
	public, err := ssh.NewPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return public
}
