//go:build linux

package teamend

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"io"
	"net"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

type copyDial func(io.Reader) *linkwire.Copies

// CopyDialer binds every redial to the same two keys as the checked link.
// A bulk stall or cancellation closes only the socket of that image.
func (c Conn) CopyDialer(link *workercheck.Link, signer ssh.Signer, host ssh.PublicKey) copyDial {
	if c.Copies == nil {
		return nil
	}
	worker := sha256.Sum256(c.Key.Public().(ed25519.PublicKey))
	return func(control io.Reader) *linkwire.Copies {
		return &linkwire.Copies{Config: c.Copies, Team: link.Team.String(), Epoch: uint64(link.Epoch),
			Open: func(ctx context.Context) (linkwire.CopyStream, error) {
				if stream, ok := control.(io.Closer); ok {
					defer context.AfterFunc(ctx, func() { _ = stream.Close() })()
				}
				var nonce [32]byte
				if _, err := io.ReadFull(control, nonce[:]); err != nil {
					return linkwire.CopyStream{}, err
				}
				dialer := net.Dialer{Timeout: dialTimeout}
				raw, err := dialer.DialContext(ctx, "tcp", c.Target.Address)
				if err != nil {
					return linkwire.CopyStream{}, err
				}
				abort := func() { _ = raw.Close() }
				defer context.AfterFunc(ctx, abort)()
				_ = raw.SetDeadline(time.Now().Add(dialTimeout))
				conn, chans, reqs, err := ssh.NewClientConn(raw, c.Target.Address, &ssh.ClientConfig{
					User: linkwire.UserWorker, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
					HostKeyCallback: ssh.FixedHostKey(host), HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
				})
				if err != nil {
					abort()
					return linkwire.CopyStream{}, err
				}
				client := ssh.NewClient(conn, chans, reqs)
				ch, requests, err := client.OpenChannel(hostproto.ChannelCopy, nonce[:])
				if err != nil {
					abort()
					return linkwire.CopyStream{}, err
				}
				go ssh.DiscardRequests(requests)
				_ = raw.SetDeadline(time.Time{})
				return linkwire.CopyStream{Worker: worker, Channel: hostproto.ChannelCopy, OnWorker: true, Abort: abort,
					Conn: chanconn.New(ch, raw.LocalAddr(), raw.RemoteAddr())}, nil
			}}
	}
}
