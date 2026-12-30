//go:build linux

package teamend

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// dialTimeout bounds the TCP connection and the SSH handshake of one
// dial, and then everything up to the first heartbeat, which has no other
// way to find that the controller went silent.
const dialTimeout = 30 * time.Second

// Conn is one connection this machine makes to the controller of Target.
// Every field is set.
type Conn struct {
	Target workercheck.DialTarget
	// Key is the key the machine certificate Certificate names: the
	// connection's own.
	Key         ed25519.PrivateKey
	Certificate string
	// HostKey keeps the key the controller proved: fleetsession's
	// Dialed.HostKey of this one connection.
	HostKey ssh.HostKeyCallback
	// Open opens the link of the connection for the controller that
	// presented controllerCertificate: Dialed.Open. It is called once,
	// before any channel that carries a call or a team's data.
	Open func(controllerCertificate string, shut func()) (*workercheck.Link, error)
	// Closed is told when the connection of a link Open returned ended.
	Closed func(*workercheck.Link)
	// Guard is the fence of the link Open returned: it is told that the
	// link is up, of each heartbeat the controller answered on it, and of
	// its end. A link with none is served nothing.
	Guard   func(*workercheck.Link) (hostlink.Guard, error)
	Streams Streams
	// Copies enables a separate connection for each stage and export image.
	Copies *linkwire.CopyConfig
}

// Serve dials c.Target, has the controller admit the connection and
// serves the controller on it until the connection ends, the controller
// answers no heartbeat for the grace period, or ctx ends, which alone
// returns nil. A *hostlink.Refused is the controller's refusal of this
// machine's claim, or this machine's of the controller's certificate.
func Serve(ctx context.Context, c Conn) error {
	signer, err := ssh.NewSignerFromKey(c.Key)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	dialer := net.Dialer{Timeout: dialTimeout}
	raw, err := dialer.DialContext(ctx, "tcp", c.Target.Address)
	if err != nil {
		return ended(ctx, err)
	}
	defer context.AfterFunc(ctx, func() { _ = raw.Close() })()
	_ = raw.SetDeadline(time.Now().Add(dialTimeout))
	var host ssh.PublicKey
	var first sync.Once
	check := func(address string, remote net.Addr, key ssh.PublicKey) error {
		if keyErr := c.HostKey(address, remote, key); keyErr != nil {
			return keyErr
		}
		first.Do(func() { host = key })
		return nil
	}
	sconn, chans, reqs, err := ssh.NewClientConn(raw, c.Target.Address, &ssh.ClientConfig{
		User: linkwire.UserWorker, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: check, HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
	})
	if err != nil {
		_ = raw.Close()
		return ended(ctx, err)
	}
	_ = raw.SetDeadline(time.Now().Add(dialTimeout))
	client := ssh.NewClient(sconn, chans, reqs)
	defer func() { _ = client.Close() }()
	// Taken from before the claim: a channel left waiting stalls the
	// connection. One that comes before the link is open is refused.
	guests := client.HandleChannelOpen(hostproto.ChannelGuest)
	tunnels := make(chan hostlink.Tunnel, 1)
	go func() {
		var tunnel hostlink.Tunnel
		for nc := range guests {
			if tunnel == nil {
				select {
				case tunnel = <-tunnels:
				default:
					_ = nc.Reject(ssh.Prohibited, "the link is not open")
					continue
				}
			}
			go tunnel.Guest(ctx, nc)
		}
	}()

	certificate, err := claim(ctx, client, c)
	if err != nil {
		return ended(ctx, err)
	}
	link, err := c.Open(certificate, func() { _ = client.Close() })
	if err != nil {
		return &hostlink.Refused{Reason: fmt.Sprintf("this machine does not take the controller at %s: %v", c.Target.Address, err)}
	}
	defer c.Closed(link)
	guard, err := c.Guard(link)
	if err != nil {
		return fmt.Errorf("this machine has no fence for the link: %w", err)
	}
	c.Streams.copies = c.CopyDialer(link, signer, host)
	tunnel := c.Streams.Tunnel(link)
	tunnels <- tunnel

	control, err := open(client, hostproto.ChannelControl)
	if err != nil {
		return ended(ctx, err)
	}
	beats, err := chanconn.Client(control)
	if err != nil {
		return err
	}
	defer func() { _ = beats.Close() }()
	down, err := open(client, hostproto.ChannelDown)
	if err != nil {
		return ended(ctx, err)
	}
	calls := grpc.NewServer()
	hostpb.RegisterHostServer(calls, Calls(c.Streams.Residents, link))
	go func() { _ = calls.Serve(chanconn.Listen(down)) }()
	defer calls.Stop()
	// The connection closes first: a stop, and the end of the heartbeat's
	// calls, wait for the controller, which a stalled connection never
	// hears from.
	defer func() { _ = raw.Close() }()
	if err = guard.Up(); err != nil {
		return err
	}
	defer guard.Down()
	tunnel.Linked(ctx, func(extra []byte) (ssh.Channel, error) {
		ch, chReqs, openErr := client.OpenChannel(hostproto.ChannelStream, extra)
		if openErr != nil {
			return nil, openErr
		}
		go ssh.DiscardRequests(chReqs)
		return ch, nil
	})

	lost := make(chan error, 2)
	go func() { lost <- fmt.Errorf("the connection closed: %w", client.Wait()) }()
	go func() {
		<-down.Done()
		lost <- errors.New("the down channel closed")
	}()
	_ = raw.SetDeadline(time.Time{})
	return ended(ctx, beat(ctx, hostpb.NewPrimaryClient(beats), guard, lost))
}

// ended is nil once ctx ended, and err otherwise.
func ended(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// claim opens the admission with what this machine claims and returns
// the certificate the controller answered.
func claim(ctx context.Context, client *ssh.Client, c Conn) (string, error) {
	payload, err := json.Marshal(linkwire.Claim{
		Certificate: c.Certificate, Withdrawn: c.Target.Withdrawn, Ref: c.Target.Ref,
		Epoch: uint64(c.Target.Epoch), Seq: uint64(c.Target.Seq),
	})
	if err != nil {
		return "", err
	}
	if len(payload) > linkwire.AdmitMax || c.Target.Epoch < 0 || c.Target.Seq < 0 {
		return "", errors.New("this machine's claim is not one a controller takes")
	}
	ch, chReqs, err := client.OpenChannel(linkwire.ChannelAdmit, payload)
	var rejected *ssh.OpenChannelError
	if errors.As(err, &rejected) {
		return "", &hostlink.Refused{Reason: rejected.Message}
	}
	if err != nil {
		return "", err
	}
	go ssh.DiscardRequests(chReqs)
	defer func() { _ = ch.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = ch.Close() })
	defer stop()
	var admitted linkwire.Admitted
	if err = linkwire.ReadFrame(ch, &admitted); err != nil {
		return "", fmt.Errorf("the controller's answer to this machine's claim was lost: %w", err)
	}
	return admitted.Certificate, nil
}

// open opens one channel of kind on client as a gRPC connection.
func open(client *ssh.Client, kind string) (*chanconn.Conn, error) {
	ch, chReqs, err := client.OpenChannel(kind, nil)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", kind, err)
	}
	go ssh.DiscardRequests(chReqs)
	return chanconn.New(ch, client.LocalAddr(), client.RemoteAddr()), nil
}

// beat sends a heartbeat every hostproto.HeartbeatInterval until the link
// is lost or ctx ends, and returns why. The link is lost once
// hostproto.Grace passed since the last answered heartbeat, whatever a
// heartbeat in flight is doing.
func beat(ctx context.Context, primary hostpb.PrimaryClient, guard hostlink.Guard, lost <-chan error) error {
	tick := time.NewTicker(hostproto.HeartbeatInterval)
	defer tick.Stop()
	silence := time.NewTimer(hostproto.Grace)
	defer silence.Stop()
	answers := make(chan bool, 1)
	var (
		seq     uint64
		beating bool
		heard   = time.Now()
	)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-lost:
			return err
		case <-silence.C:
			return fmt.Errorf("the controller answered no heartbeat for %s", time.Since(heard).Round(time.Second))
		case <-tick.C:
			if beating {
				continue
			}
			beating, seq = true, seq+1
			go func(seq uint64) {
				callCtx, cancel := context.WithTimeout(ctx, hostproto.Grace/3)
				defer cancel()
				_, err := primary.Heartbeat(callCtx, &hostpb.HeartbeatRequest{Seq: seq})
				answers <- err == nil
			}(seq)
		case ok := <-answers:
			beating = false
			if !ok {
				continue
			}
			heard = time.Now()
			silence.Reset(hostproto.Grace)
			if err := guard.Answered(); err != nil {
				return err
			}
		}
	}
}
