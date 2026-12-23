package hostlink

import (
	"context"
	"errors"
	"net"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/hostlink/chanconn"
	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/sshd"
)

// Copies reaches the primary's service for large downloads on an SSH
// connection of its own, so no heartbeat or stream waits behind one. The
// primary takes that connection while this machine's link is up.
type Copies struct {
	// DataDir is the machine's.
	DataDir string

	mu     sync.Mutex
	client *ssh.Client
}

// DialContext opens a connection to that service. The network and the
// address are the link's, whatever is asked for.
func (c *Copies) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == nil {
		link, err := ReadLink(c.DataDir)
		if err != nil {
			return nil, err
		}
		signer, err := sshd.LoadOrCreateHostKey(KeyPath(c.DataDir))
		if err != nil {
			return nil, err
		}
		if c.client, err = dial(ctx, link.Primary, link.ServerID, hostproto.UserLink, signer); err != nil {
			return nil, err
		}
	}
	client := c.client
	// An open that is never answered ends with the connection.
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	ch, reqs, err := client.OpenChannel(hostproto.ChannelCopy, nil)
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = client.Close()
		c.client = nil
		return nil, err
	}
	go ssh.DiscardRequests(reqs)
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
