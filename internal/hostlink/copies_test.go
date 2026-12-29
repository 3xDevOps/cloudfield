package hostlink

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc/test/bufconn"

	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
)

func TestCopyTraffic(t *testing.T) {
	p := &fakePrimary{key: newKey(t), mode: "joined", copyOpens: make(chan ssh.NewChannel, 3)}
	key := newKey(t)
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if string(k.Marshal()) != string(key.PublicKey().Marshal()) {
			return nil, errors.New("unexpected key")
		}
		return nil, nil
	}}
	cfg.AddHostKey(p.key)
	dial := func() *ssh.Client {
		ln := bufconn.Listen(64 << 10)
		defer func() { _ = ln.Close() }()
		go func() {
			if c, err := ln.Accept(); err == nil {
				p.serve(c, cfg)
			}
		}()
		c, err := ln.DialContext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		conn, chans, reqs, err := ssh.NewClientConn(c, "worker:22", &ssh.ClientConfig{User: hostproto.UserLink, Auth: []ssh.AuthMethod{ssh.PublicKeys(key)}, HostKeyCallback: ssh.FixedHostKey(p.key.PublicKey())})
		if err != nil {
			t.Fatal(err)
		}
		return ssh.NewClient(conn, chans, reqs)
	}
	control := dial()
	pc, closePC, err := primaryClient(control)
	if err != nil {
		t.Fatal(err)
	}
	defer closePC()
	if _, err = hello(t.Context(), pc, "v1.0.0", "worker", "boot"); err != nil {
		t.Fatal(err)
	}
	input, err := openChannel(control, hostproto.ChannelFleet)
	if err != nil {
		t.Fatal(err)
	}
	l := linker{grace: 6 * time.Second}
	var seq uint64
	probe := func(stage string) {
		seq++
		start := time.Now()
		result := make(chan error, 1)
		go func() {
			_, err := input.Write([]byte{1, byte(seq)})
			var got [2]byte
			if err == nil {
				_, err = io.ReadFull(input, got[:])
			}
			if err == nil && got != [2]byte{1, byte(seq)} {
				err = errors.New("wrong input")
			}
			result <- err
		}()
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("input stalled")
		}
		elapsed := time.Since(start)
		rtt, _, ok, err := l.beat(t.Context(), pc, seq, 0)
		if !ok || err != nil {
			t.Fatalf("heartbeat %v: %v", ok, err)
		}
		t.Logf("%s input %v heartbeat %v", stage, elapsed, rtt)
	}
	probe("baseline")
	checkCopyStreams(t, p, key.PublicKey(), dial, probe)
	copies := &Copies{client: dial()}
	defer func() { _ = copies.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	opened := make(chan io.ReadWriteCloser, 2)
	failures := make(chan error, 2)
	open := func() {
		c, err := copies.DialContext(ctx, "", "")
		if err != nil {
			failures <- err
			return
		}
		opened <- c
	}
	for range 2 {
		go open()
	}
	var pending [2]ssh.NewChannel
	for i := range pending {
		select {
		case pending[i] = <-p.copyOpens:
		case err := <-failures:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	_, thirdErr := copies.DialContext(ctx, "", "")
	var busy *ssh.OpenChannelError
	if !errors.As(thirdErr, &busy) || busy.Reason != ssh.ResourceShortage {
		t.Fatalf("third open: %v", thirdErr)
	}
	peer, requests, acceptErr := pending[0].Accept()
	if acceptErr != nil {
		t.Fatal(acceptErr)
	}
	go ssh.DiscardRequests(requests)
	var local io.ReadWriteCloser
	select {
	case local = <-opened:
	case err := <-failures:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Fill both SSH receive windows without draining either end.
	full := make(chan struct{}, 2)
	writes := make(chan error, 2)
	for _, w := range []io.Writer{local, peer} {
		go func() {
			var block [32 << 10]byte
			for range 64 {
				if _, err := w.Write(block[:]); err != nil {
					writes <- err
					return
				}
			}
			full <- struct{}{}
			_, err := w.Write(block[:])
			writes <- err
		}()
	}
	for range 2 {
		select {
		case <-full:
		case err := <-writes:
			t.Fatalf("early write: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	probe("saturated")
	select {
	case err := <-writes:
		t.Fatalf("unexpected write completion: %v", err)
	default:
	}
	_ = copies.Close()
	for range 2 {
		select {
		case err := <-writes:
			if err == nil {
				t.Fatal("write succeeded")
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	select {
	case <-failures:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	probe("disconnected")
	copies.client = dial()
	go open()
	select {
	case nc := <-p.copyOpens:
		_, reqs, err := nc.Accept()
		if err != nil {
			t.Fatal(err)
		}
		go ssh.DiscardRequests(reqs)
	case err := <-failures:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case c := <-opened:
		_ = c.Close()
	case err := <-failures:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	probe("reconnected")
}
