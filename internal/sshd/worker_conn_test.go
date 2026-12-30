package sshd

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hosttunnel"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
)

// workerSide is a certified worker's end of one connection, made by hand.
type workerSide struct {
	client *ssh.Client
	public ed25519.PublicKey
}

// dialWorker connects to env's server as a certified worker with a new
// key, and returns the dial's error for a connection that was refused.
func dialWorker(t *testing.T, env *testEnv) (*workerSide, error) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	client, err := ssh.Dial("tcp", env.addr, &ssh.ClientConfig{
		User: linkwire.UserWorker, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.FixedHostKey(env.srv.hostKey.PublicKey()), Timeout: 30 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { _ = client.Close() })
	return &workerSide{client: client, public: public}, nil
}

// claim opens the admission with c and returns the certificate the
// server answered.
func (w *workerSide) claim(c linkwire.Claim) (string, error) {
	payload, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	ch, reqs, err := w.client.OpenChannel(linkwire.ChannelAdmit, payload)
	if err != nil {
		return "", err
	}
	go ssh.DiscardRequests(reqs)
	defer func() { _ = ch.Close() }()
	var admitted linkwire.Admitted
	if err = linkwire.ReadFrame(ch, &admitted); err != nil {
		return "", err
	}
	return admitted.Certificate, nil
}

// workerCalls is the Host service of a worker's down channel. It keeps
// what came with each call.
type workerCalls struct {
	hostpb.UnimplementedHostServer
	mu    sync.Mutex
	seen  []string
	thaws int
}

// heldOp is the call the worker answers as for a team it holds frozen.
const heldOp = "held-1"

func (c *workerCalls) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	if req.GetOpId() == heldOp {
		return nil, linkwire.TeamHeld("the words do not matter")
	}
	md, _ := metadata.FromIncomingContext(ctx)
	c.mu.Lock()
	c.seen = append(c.seen, req.GetOpId()+" statement="+strings.Join(md.Get(linkwire.StatementKey), "|")+" first="+strings.Join(md.Get(linkwire.FirstBootKey), "|"))
	c.mu.Unlock()
	return &hostpb.CallReply{OpId: req.GetOpId()}, nil
}

func (c *workerCalls) Group(_ context.Context, req *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if req.GetAction() == "thaw" {
		c.thaws++
	}
	return &hostpb.GroupReply{}, nil
}

func (c *workerCalls) thawed() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.thaws
}

func (c *workerCalls) arrived() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.seen...)
}

// admissions is a Config.WorkerAdmit that keeps what it was asked and
// answers as a test set it to.
type admissions struct {
	mu        sync.Mutex
	conns     []*HostConn
	presented []workeradmission.Presented
	closed    []*HostConn
	refuse    error
	streams   []*HostConn
}

func (a *admissions) admit(_ context.Context, conn *HostConn, p workeradmission.Presented) (string, func(), error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.conns, a.presented = append(a.conns, conn), append(a.presented, p)
	if a.refuse != nil {
		return "", nil, a.refuse
	}
	return "team-certificate", func() { a.end(conn) }, nil
}

func (a *admissions) end(conn *HostConn) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = append(a.closed, conn)
}

func (a *admissions) read() (conns []*HostConn, presented []workeradmission.Presented, closed []*HostConn) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*HostConn(nil), a.conns...), append([]workeradmission.Presented(nil), a.presented...), append([]*HostConn(nil), a.closed...)
}

// stream takes a stream a VM opened and answers its own payload.
func (a *admissions) stream(_ context.Context, conn *HostConn, nc ssh.NewChannel) {
	a.mu.Lock()
	a.streams = append(a.streams, conn)
	a.mu.Unlock()
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	_, _ = ch.Write(nc.ExtraData())
	_ = ch.Close()
}

// streamed is the connection of the one stream a VM opened, if there was
// exactly one.
func (a *admissions) streamed() *HostConn {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.streams) != 1 {
		return nil
	}
	return a.streams[0]
}

func workerEnv(t *testing.T, a *admissions) *testEnv {
	t.Helper()
	return newTestEnv(t, func(c *Config) { c.WorkerAdmit, c.WorkerStreams = a.admit, a.stream })
}

// A certified worker's connection carries nothing before its admission.
// Once admitted, with the key it proved and the order it claims, its
// heartbeats are answered, a create and a first boot each arrive with
// their own mark on its down channel, and a stream goes out to it. When
// it ends, every call bound to it fails and its end is told once.
func TestACertifiedWorkerIsAdmittedBeforeItCarriesAnything(t *testing.T) {
	t.Parallel()
	a := &admissions{}
	env := workerEnv(t, a)
	probe, err := dialWorker(t, env)
	if err != nil {
		t.Fatal(err)
	}
	var rejected *ssh.OpenChannelError
	if _, _, err = probe.client.OpenChannel(hostproto.ChannelDown, nil); !errors.As(err, &rejected) || rejected.Reason != ssh.Prohibited {
		t.Fatalf("a down channel before the admission = %v", err)
	}
	// The first refusal is final: a claim that follows it on the same
	// connection is not considered.
	if _, err = probe.claim(linkwire.Claim{Certificate: "machine-certificate", Ref: strings.Repeat("ab", 32), Epoch: 3, Seq: 7}); !errors.As(err, &rejected) {
		t.Fatalf("a claim after a refused channel = %v", err)
	}
	if conns, _, _ := a.read(); len(conns) != 0 {
		t.Fatal("the hook was asked for a connection that was already refused")
	}
	w, err := dialWorker(t, env)
	if err != nil {
		t.Fatal(err)
	}

	certificate, err := w.claim(linkwire.Claim{Certificate: "machine-certificate", Ref: strings.Repeat("ab", 32), Epoch: 3, Seq: 7})
	if err != nil || certificate != "team-certificate" {
		t.Fatalf("the admission answered %q, %v", certificate, err)
	}
	conns, presented, _ := a.read()
	if len(conns) != 1 || len(presented) != 1 {
		t.Fatalf("the hook was asked %d times", len(conns))
	}
	conn, p := conns[0], presented[0]
	if !p.PeerKey.Equal(w.public) || !conn.PeerKey().Equal(w.public) {
		t.Fatal("the presented key is not the one the connection proved")
	}
	if p.MachineCertificate != "machine-certificate" || p.OrderAction != workeradmission.Assign || p.OrderRef != strings.Repeat("ab", 32) || p.OrderEpoch != 3 || p.OrderSeq != 7 {
		t.Fatalf("the hook was presented %+v", p)
	}
	if conn.Host() != "" || !conn.Current() {
		t.Fatalf("the admitted connection: host %q, current %v", conn.Host(), conn.Current())
	}
	if _, _, err = w.client.OpenChannel(linkwire.ChannelAdmit, nil); !errors.As(err, &rejected) {
		t.Fatalf("a second admission on one connection = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err = conn.Call(ctx, &hostpb.CallRequest{OpId: "early"}); !errors.Is(err, ErrHostNotLinked) {
		t.Fatalf("a call before the down channel = %v", err)
	}
	early, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	if err = conn.Linked(early); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a wait for a down channel that is not open = %v", err)
	}
	stop()

	up, reqs, err := w.client.OpenChannel(hostproto.ChannelControl, nil)
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	beats, err := chanconn.Client(chanconn.New(up, w.client.LocalAddr(), w.client.RemoteAddr()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = beats.Close() }()
	primary := hostpb.NewPrimaryClient(beats)
	if reply, beatErr := primary.Heartbeat(ctx, &hostpb.HeartbeatRequest{Seq: 9}); beatErr != nil || reply.GetSeq() != 9 {
		t.Fatalf("a heartbeat = %v, %v", reply, beatErr)
	}
	if _, err = primary.Report(ctx, &hostpb.MachineReport{}); err == nil {
		t.Fatal("a certified worker's machine report was taken")
	}

	downCh, reqs, err := w.client.OpenChannel(hostproto.ChannelDown, nil)
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	calls := &workerCalls{}
	served := grpc.NewServer()
	hostpb.RegisterHostServer(served, calls)
	go func() {
		_ = served.Serve(chanconn.Listen(chanconn.New(downCh, w.client.LocalAddr(), w.client.RemoteAddr())))
	}()
	defer served.Stop()
	if err = conn.Linked(ctx); err != nil {
		t.Fatalf("the server never took the down channel: %v", err)
	}
	if err = conn.Thaw(ctx); err != nil || calls.thawed() != 1 {
		t.Fatalf("a thaw = %v, and the worker took %d", err, calls.thawed())
	}
	up2, reqs, err := w.client.OpenChannel(hostproto.ChannelStream, []byte("from-a-vm"))
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	if from, readErr := io.ReadAll(up2); readErr != nil || string(from) != "from-a-vm" || a.streamed() != conn {
		t.Fatalf("a stream from a VM came back %q, %v", from, readErr)
	}
	if _, err = conn.Create(ctx, "statement-1", &hostpb.CallRequest{OpId: "create-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.FirstBoot(ctx, &hostpb.CallRequest{OpId: "boot-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.Call(ctx, &hostpb.CallRequest{OpId: "pause-1"}); err != nil {
		t.Fatal(err)
	}
	// A held team's answer keeps its mark across the down channel.
	if _, err = conn.Call(ctx, &hostpb.CallRequest{OpId: heldOp}); !linkwire.IsTeamHeld(err) {
		t.Fatalf("a held team's answer arrived as %v", err)
	}
	if _, err = conn.Create(ctx, "statement-2", &hostpb.CallRequest{OpId: heldOp}); !linkwire.IsTeamHeld(err) {
		t.Fatalf("a held team's answer to a create arrived as %v", err)
	}
	want := []string{"create-1 statement=statement-1 first=", "boot-1 statement= first=1", "pause-1 statement= first="}
	if got := calls.arrived(); strings.Join(got, ";") != strings.Join(want, ";") {
		t.Fatalf("the worker received %q, want %q", got, want)
	}

	guests := w.client.HandleChannelOpen(hostproto.ChannelGuest)
	go func() {
		for nc := range guests {
			ch, chReqs, acceptErr := nc.Accept()
			if acceptErr != nil {
				continue
			}
			go ssh.DiscardRequests(chReqs)
			_, _ = ch.Write(nc.ExtraData())
			_ = ch.Close()
		}
	}()
	stream, err := conn.OpenGuest(ctx, []byte("payload-1"))
	if err != nil {
		t.Fatal(err)
	}
	echoed, err := io.ReadAll(stream)
	if err != nil || string(echoed) != "payload-1" {
		t.Fatalf("the stream brought back %q, %v", echoed, err)
	}
	// A dialed guest port names its VM as the worker's tunnel reads it.
	dialed, err := conn.DialGuest(ctx, "run-1", 4, 1100)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := io.ReadAll(dialed)
	var target hosttunnel.Target
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err != nil || dec.Decode(&target) != nil || target != (hosttunnel.Target{RunID: "run-1", Generation: 4, Port: 1100}) {
		t.Fatalf("a dialed guest port sent %q, %v", payload, err)
	}

	_ = w.client.Close()
	for {
		if _, _, closed := a.read(); len(closed) == 1 && closed[0] == conn {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("the end of the admitted connection was not told")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if conn.Current() {
		t.Fatal("a closed connection is still current")
	}
	if _, err = conn.Call(ctx, &hostpb.CallRequest{OpId: "late"}); !errors.Is(err, ErrHostNotLinked) {
		t.Fatalf("a call on a closed connection = %v", err)
	}
	if _, err = conn.OpenGuest(ctx, nil); !errors.Is(err, ErrHostNotLinked) {
		t.Fatalf("a stream on a closed connection = %v", err)
	}
	if err = conn.Linked(ctx); !errors.Is(err, ErrHostNotLinked) {
		t.Fatalf("a wait on a closed connection = %v", err)
	}
	if got := calls.arrived(); len(got) != len(want) {
		t.Fatalf("a call reached the worker after its connection closed: %q", got)
	}
}

// A claim the hook refuses, and one it cannot read, opens nothing: the
// channel is refused, no later channel is taken, the connection ends, and
// its end is not told as an admitted connection's.
func TestARefusedCertifiedWorkerCarriesNothing(t *testing.T) {
	t.Parallel()
	a := &admissions{refuse: errors.New("no such order")}
	env := workerEnv(t, a)
	for name, open := range map[string]func(w *workerSide) error{
		"a refused claim": func(w *workerSide) error {
			_, err := w.claim(linkwire.Claim{Certificate: "machine-certificate", Ref: "ref", Epoch: 1, Seq: 1})
			return err
		},
		"an admission of a version this server does not know": func(w *workerSide) error {
			_, _, err := w.client.OpenChannel("cloudfield-worker-admit@2", []byte(`{"certificate":"c","ref":"r","epoch":1,"seq":1}`))
			return err
		},
		"a claim with an unknown field": func(w *workerSide) error {
			_, _, err := w.client.OpenChannel(linkwire.ChannelAdmit, []byte(`{"certificate":"c","team":"t"}`))
			return err
		},
	} {
		w, err := dialWorker(t, env)
		if err != nil {
			t.Fatal(err)
		}
		var rejected *ssh.OpenChannelError
		if err = open(w); !errors.As(err, &rejected) || rejected.Reason != ssh.Prohibited {
			t.Fatalf("%s = %v", name, err)
		}
		if strings.Contains(rejected.Message, "no such order") {
			t.Fatalf("%s: the refusal carries the hook's reason: %q", name, rejected.Message)
		}
		if _, _, err = w.client.OpenChannel(hostproto.ChannelDown, nil); err == nil {
			t.Fatalf("%s: a down channel was taken after it", name)
		}
		ended := make(chan struct{})
		go func() {
			_ = w.client.Wait()
			close(ended)
		}()
		select {
		case <-ended:
		case <-time.After(time.Minute):
			t.Fatalf("%s: the connection stayed open", name)
		}
	}
	conns, _, closed := a.read()
	if len(conns) != 1 || len(closed) != 0 {
		t.Fatalf("the hook was asked %d times and told of %d ends", len(conns), len(closed))
	}
}

// With no hook, the default, the worker's user name is any other name: a
// key no member holds signs in nowhere, and nothing asks about a claim.
func TestNoCertifiedWorkerConnectsWhileTheHookIsUnset(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t, nil)
	if w, err := dialWorker(t, env); err == nil {
		_ = w.client.Close()
		t.Fatal("a certified worker connected to a server with no hook")
	}
}

func TestWorkerCopyRendezvous(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		public, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		peer, err := ssh.NewPublicKey(public)
		if err != nil {
			t.Fatal(err)
		}
		perms := &ssh.Permissions{Extensions: map[string]string{hostKeyExtension: string(ssh.MarshalAuthorizedKey(peer))}}
		h := &HostConn{s: &Server{}, c: &hostConn{sconn: &ssh.ServerConn{Permissions: perms}},
			worker: &workerLink{calls: hostpb.NewHostClient(nil), gone: make(chan struct{})}}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
		defer cancel()
		opened := make(chan error, 1)
		go func() {
			_, openErr := h.openCopy(ctx, io.Discard, nil)
			opened <- openErr
		}()
		synctest.Wait()
		time.Sleep(2 * time.Minute)
		h.s.workerCopies.Range(func(_, entry any) bool {
			entry.(*pendingCopy).ready <- linkwire.CopyStream{}
			return false
		})
		if openErr := <-opened; openErr != nil {
			t.Fatalf("next image: %v", openErr)
		}
		if _, openErr := h.openCopy(ctx, io.Discard, nil); !errors.Is(openErr, context.DeadlineExceeded) || ctx.Err() == nil {
			t.Fatalf("image budget: %v, context %v", openErr, ctx.Err())
		}
	})
}
