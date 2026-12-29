package hostlink

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
)

// Copies reaches the primary's service for large downloads on an SSH
// connection of its own, so no heartbeat or stream waits behind one. The
// primary takes that connection while this machine's link is up.
type Copies struct {
	// DataDir is the machine's.
	DataDir string

	opening atomic.Int32
	mu      sync.Mutex
	client  *ssh.Client
}

func (c *Copies) connection(ctx context.Context) (*ssh.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == nil {
		link, err := ReadLink(c.DataDir)
		if err != nil {
			return nil, err
		}
		signer, err := sshd.LoadHostKey(KeyPath(c.DataDir))
		if err != nil {
			return nil, err
		}
		if c.client, err = dial(ctx, link.Primary, link.ServerID, signer); err != nil {
			return nil, err
		}
	}
	return c.client, nil
}

// DialContext opens a connection to that service. The network and the
// address are the link's, whatever is asked for.
func (c *Copies) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	// Match the primary's two copy slots while opens await a reply.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.opening.Add(1) > 2 {
		c.opening.Add(-1)
		return nil, &ssh.OpenChannelError{Reason: ssh.ResourceShortage, Message: "too many of these channels are open on this connection"}
	}
	defer c.opening.Add(-1)
	client, err := c.connection(ctx)
	if err != nil {
		return nil, err
	}
	// Close must be able to interrupt an unanswered open. net/http may
	// detach the dial from its request, so openChannel also bounds the wait.
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	ch, err := openChannel(client, hostproto.ChannelCopy)
	if !stop() {
		err = ctx.Err()
	}
	if err != nil {
		var open *ssh.OpenChannelError
		if errors.As(err, &open) && open.Reason == ssh.ResourceShortage {
			return nil, err
		}
		_ = client.Close()
		c.mu.Lock()
		if c.client == client {
			c.client = nil
		}
		c.mu.Unlock()
		return nil, err
	}
	return chanconn.New(ch, client.LocalAddr(), client.RemoteAddr()), nil
}

// Close ends the connection.
func (c *Copies) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == nil {
		return nil
	}
	err := c.client.Close()
	c.client = nil
	return err
}

// IsRemoved reports whether err is the primary's own word, given under its
// key, that this machine is not a host of it.
func IsRemoved(err error) bool {
	var r *Refused
	return errors.As(err, &r) && r.Reason == sshd.BannerNotAHost
}
