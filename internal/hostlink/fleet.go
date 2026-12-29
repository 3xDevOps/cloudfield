package hostlink

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
)

// ErrNoFleet is in the error of a dial to a primary that serves no fleet
// to its hosts: it runs no sessions on them.
var ErrNoFleet = errors.New("this Cloudfield server runs no sessions on joined machines; update the server")

// errLinkDown is a Fleet's answer while this machine has no link.
var errLinkDown = errors.New("this machine's link to its Cloudfield server is not connected")

// Fleet reaches the fleet service of the primary on the link that is up:
// each connection is a channel of the control connection. The zero value
// is ready, for one Serve at a time.
type Fleet struct {
	mu      sync.Mutex
	control *ssh.Client
	key     ssh.PublicKey
	// up is closed by the next link that comes up; nil while nobody waits.
	up chan struct{}
}

// linkWait is how long a dial waits for a link that is down: a service that
// has just started says its first word on a link that is a moment away.
var linkWait = 5 * time.Second

// linked gives f the control connection of the link that is up, with the
// host key the primary proved on it, and nil once it is down.
func (f *Fleet) linked(control *ssh.Client, key ssh.PublicKey) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.control, f.key = control, key
	if control != nil && f.up != nil {
		close(f.up)
		f.up = nil
	}
}

// current is the control connection of the link that is up, waited for as
// long as linkWait.
func (f *Fleet) current(ctx context.Context) (*ssh.Client, error) {
	late := time.NewTimer(linkWait)
	defer late.Stop()
	for {
		f.mu.Lock()
		control := f.control
		if control == nil && f.up == nil {
			f.up = make(chan struct{})
		}
		up := f.up
		f.mu.Unlock()
		if control != nil {
			return control, nil
		}
		select {
		case <-up:
		case <-late.C:
			return nil, errLinkDown
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// PrimaryKey is the host key of the primary on the link that is up.
func (f *Fleet) PrimaryKey() (ed25519.PublicKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.control == nil {
		return nil, errLinkDown
	}
	if held, ok := f.key.(ssh.CryptoPublicKey); ok {
		if key, ed := held.CryptoPublicKey().(ed25519.PublicKey); ed {
			return key, nil
		}
	}
	return nil, errors.New("the main machine's SSH key is no Ed25519 key, and only a server with one runs sessions on joined machines")
}

// DialContext opens a connection to the fleet service. The network and the
// address are the link's, whatever is asked for.
func (f *Fleet) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	control, err := f.current(ctx)
	if err != nil {
		return nil, err
	}
	type opened struct {
		conn net.Conn
		err  error
	}
	done := make(chan opened, 1)
	go func() {
		ch, reqs, err := control.OpenChannel(hostproto.ChannelFleet, nil)
		var refused *ssh.OpenChannelError
		if errors.As(err, &refused) && refused.Reason == ssh.UnknownChannelType {
			err = ErrNoFleet
		}
		if err != nil {
			done <- opened{err: err}
			return
		}
		go ssh.DiscardRequests(reqs)
		done <- opened{conn: chanconn.New(ch, control.LocalAddr(), control.RemoteAddr())}
	}()
	select {
	case o := <-done:
		return o.conn, o.err
	case <-ctx.Done():
		// The link's heartbeat ends an open that is never answered.
		go func() {
			if o := <-done; o.conn != nil {
				_ = o.conn.Close()
			}
		}()
		return nil, ctx.Err()
	}
}
