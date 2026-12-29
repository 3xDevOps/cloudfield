package edgetest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// TestAnOpenedConnectionKeepsTheServerFromStopping has a member dial a
// server through the edge while the server decides whether to stop for
// lack of use, with the connection's data socket held back after the
// server accepted its open. Whether the open came before the server
// closed to clients or while it was closed, the server does not commit
// to stop, and the one dial succeeds.
func TestAnOpenedConnectionKeepsTheServerFromStopping(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	a := h.newServer()
	al := h.login(alice)[0]
	res, err := h.claim(al, a.claimCode(t, time.Now()))
	if err != nil {
		t.Fatalf("claim the server: %v", err)
	}
	eventually(t, "the edge records the claim", func() error {
		if o, serr := h.edgeStore().Server(t.Context(), a.id); serr != nil || o.Owner == nil {
			return fmt.Errorf("owner %+v, %v", o.Owner, serr)
		}
		return nil
	})
	// The claim's own connection would hold the server open.
	_ = res.Conn.Close()

	for _, closedFirst := range []bool{false, true} {
		eventually(t, "no connection open", func() error {
			if open, _ := a.ssh.Use(); open != 0 {
				return fmt.Errorf("%d open", open)
			}
			return nil
		})
		opened, release := make(chan struct{}, 1), make(chan struct{})
		h.proxy.setRoute(t, func(path string) string {
			if strings.HasPrefix(path, edgeproto.DataPath("")) {
				select {
				case opened <- struct{}{}:
				default:
				}
				<-release
			}
			return path
		})
		if closedFirst && !a.ssh.CloseToClients() {
			t.Fatal("an unused server did not close to clients")
		}
		type dialed struct {
			client *ssh.Client
			err    error
		}
		done := make(chan dialed, 1)
		go func() {
			client, err := h.dial(al, h.link(a))
			done <- dialed{client, err}
		}()
		select {
		case <-opened:
		case d := <-done:
			close(release)
			t.Fatalf("closed first %v: the dial ended before its data socket: %v", closedFirst, d.err)
		case <-time.After(waitTimeout):
			close(release)
			t.Fatalf("closed first %v: the server never dialed the data socket", closedFirst)
		}
		if closedFirst || a.ssh.CloseToClients() {
			stays := a.ssh.KeepClosed()
			a.ssh.OpenToClients()
			if stays {
				close(release)
				t.Fatalf("closed first %v: the server committed to stop with an opened connection on its way", closedFirst)
			}
		}
		close(release)
		d := <-done
		if d.err != nil {
			t.Fatalf("closed first %v: the dial: %v", closedFirst, d.err)
		}
		_ = d.client.Close()
	}
}
