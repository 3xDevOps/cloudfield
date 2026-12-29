//go:build linux

package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerplacement"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

// The parts of an SSH server a worker's connection never reaches.
type (
	noGit  struct{ sshd.GitTransport }
	noPTY  struct{ sshd.PTYAttacher }
	noRuns struct{ sshd.RunController }
)

func (noRuns) LoginUsageUnknown(context.Context, domain.MemberID, domain.Account, string) (bool, error) {
	return false, nil
}

// linkEnd is a worker's end of a certified link, for tests: it answers
// every call as done and takes every stage stream, and records both.
type linkEnd struct {
	hostpb.UnimplementedHostServer
	client *ssh.Client

	mu sync.Mutex
	// calls is each call taken: "create", "boot" or its op.
	calls      []string
	loseAnswer string
	failPause  bool
	// stages is the header of each stage stream that was committed, and
	// refused that of each one refused: as a worker does, it takes no
	// stage, fresh checkout or discard for a create it already made.
	stages, refused []linkwire.Header
	received        *[2][]byte
	made            map[string]bool
	thaws           int
	// listed is the VMs a list answers, and admitted its record of each
	// create it admitted, by linkMade.
	listed     []*hostpb.VMState
	admitted   map[string]workercheck.Admission
	incomplete bool
	export     func(ssh.NewChannel, linkwire.ExportAsk)
	release    func(ssh.NewChannel)
}

// set changes what the worker's end answers from now on.
func (l *linkEnd) set(change func(*linkEnd)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	change(l)
}

func linkMade(run string, generation int64) string {
	return run + "/" + strconv.FormatInt(generation, 10)
}

func (l *linkEnd) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	call := req.GetOp()
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		switch {
		case len(md.Get(linkwire.StatementKey)) != 0:
			call = "create"
		case len(md.Get(linkwire.FirstBootKey)) != 0:
			call = "boot"
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, call)
	if l.loseAnswer == call {
		l.loseAnswer = ""
		return nil, errors.New("lost call answer")
	}
	if call == "pause" && l.failPause {
		return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusFailed, Error: "freeze failed"}, nil
	}
	for _, vm := range l.listed {
		if vm.GetRunId() == req.GetRunId() && (call == "pause" || call == "resume") {
			vm.Paused = call == "pause"
		}
	}
	if call == "create" {
		l.made[linkMade(req.GetRunId(), req.GetGeneration())] = true
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusDone}, nil
}

func (l *linkEnd) List(context.Context, *hostpb.ListRequest) (*hostpb.ListReply, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return &hostpb.ListReply{Vms: l.listed}, nil
}

// admission answers an ask for the record of a create, and reports
// whether nc was one.
func (l *linkEnd) admission(nc ssh.NewChannel) bool {
	var ask linkwire.AdmissionAsk
	if json.Unmarshal(nc.ExtraData(), &ask) != nil || (ask.Admission != linkwire.AskAdmitted && ask.Admission != linkwire.AskMade) {
		return false
	}
	l.mu.Lock()
	record, ok := l.admitted[linkMade(ask.Run, ask.Generation)]
	if ask.Admission == linkwire.AskMade && l.incomplete {
		ok = false
	}
	l.mu.Unlock()
	if !ok {
		_ = nc.Reject(ssh.Prohibited, "no such session")
		return true
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		return true
	}
	go ssh.DiscardRequests(reqs)
	_ = linkwire.WriteFrame(ch, record)
	_ = ch.Close()
	return true
}

func (l *linkEnd) Group(context.Context, *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.thaws++
	return &hostpb.GroupReply{}, nil
}

// stage is the worker's end of one stage stream.
func (l *linkEnd) stage(nc ssh.NewChannel) {
	if l.admission(nc) {
		return
	}
	if string(nc.ExtraData()) == linkwire.ReleaseStream {
		l.mu.Lock()
		release := l.release
		l.mu.Unlock()
		if release != nil {
			release(nc)
			return
		}
	}
	var ask linkwire.ExportAsk
	if json.Unmarshal(nc.ExtraData(), &ask) == nil && ask.Export == 1 {
		l.mu.Lock()
		export := l.export
		l.mu.Unlock()
		if export != nil {
			export(nc, ask)
			return
		}
	}
	if string(nc.ExtraData()) != linkwire.StageStream {
		_ = nc.Reject(ssh.Prohibited, "not a stage")
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	defer func() { _ = ch.Close() }()
	h, err := linkwire.ReadHeader(ch)
	if err != nil {
		_ = linkwire.WriteLine(ch, linkwire.Refused)
		return
	}
	l.mu.Lock()
	collect := l.received
	l.mu.Unlock()
	var staged [2]bytes.Buffer
	for i, image := range []*linkwire.Image{h.State, h.Park, h.Pack} {
		if image == nil {
			continue
		}
		var body io.Reader = ch
		if h.Blocks != 0 && i < 2 {
			body = linkwire.NewBlocks(ch, image.Size, nil, nil)
		}
		hash := sha256.New()
		var dst io.Writer = hash
		if collect != nil && i < len(staged) {
			dst = io.MultiWriter(hash, &staged[i])
		}
		if _, err = io.CopyN(dst, body, image.Size); err != nil {
			return
		}
		if h.Blocks == 0 && image.Digest != hex.EncodeToString(hash.Sum(nil)) {
			return
		}
	}
	l.mu.Lock()
	refuse := l.made[linkMade(h.Run, h.Generation)]
	if refuse {
		l.refused = append(l.refused, h)
	}
	l.mu.Unlock()
	if refuse {
		_ = linkwire.WriteLine(ch, linkwire.Refused)
		return
	}
	if linkwire.WriteLine(ch, linkwire.Taken) != nil {
		return
	}
	if line, lineErr := linkwire.ReadLine(ch); lineErr != nil || line != linkwire.Commit {
		return
	}
	l.mu.Lock()
	if collect != nil {
		for i := range staged {
			collect[i] = staged[i].Bytes()
		}
	}
	l.stages = append(l.stages, h)
	l.mu.Unlock()
	_ = linkwire.WriteLine(ch, linkwire.Taken)
}

// refusals is the stage streams the worker's end refused so far.
func (l *linkEnd) refusals() []linkwire.Header {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]linkwire.Header(nil), l.refused...)
}

// took is what the worker's end took so far.
func (l *linkEnd) took() (calls string, stages []linkwire.Header) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.calls, " "), append([]linkwire.Header(nil), l.stages...)
}

// linkBed is a real controller's worker sessions behind a real SSH server
// that admits certified workers with them and gives them their streams.
type linkBed struct {
	e       *evidenceSite
	addr    string
	hostKey ssh.PublicKey
}

func newLinkBed(t *testing.T) *linkBed {
	t.Helper()
	e, _ := newEvidenceSite(t)
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	srv, err := sshd.New(sshd.Config{
		Addr: "127.0.0.1:0", HostKeyPath: HostKeyPath(e.dir), Store: e.s.db, Bus: bus,
		Git: noGit{}, PTY: noPTY{}, Runs: noRuns{},
		WorkerAdmit: e.s.admit, WorkerStreams: e.s.streamsOf,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		_ = srv.Close()
		<-served
	})
	for deadline := time.Now().Add(time.Minute); srv.Addr() == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the SSH server did not listen")
		}
	}
	signer, err := sshd.LoadOrCreateHostKey(HostKeyPath(e.dir))
	if err != nil {
		t.Fatal(err)
	}
	return &linkBed{e: e, addr: srv.Addr().String(), hostKey: signer.PublicKey()}
}

// link connects worker's end, has the controller admit it and returns it
// once the controller thawed it, which it does on the admitted link.
func (b *linkBed) link(t *testing.T, worker string) *linkEnd {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	l := &linkEnd{made: map[string]bool{}, admitted: map[string]workercheck.Admission{}}
	l.client, err = ssh.Dial("tcp", b.addr, &ssh.ClientConfig{
		User: linkwire.UserWorker, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.FixedHostKey(b.hostKey), Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.client.Close() })
	guests := l.client.HandleChannelOpen(hostproto.ChannelGuest)
	go func() {
		for nc := range guests {
			go l.stage(nc)
		}
	}()
	claim, err := json.Marshal(linkwire.Claim{Certificate: b.e.site.machineCertificate(worker, public), Ref: workersRef, Epoch: 3, Seq: 5})
	if err != nil {
		t.Fatal(err)
	}
	admitted, reqs, err := l.client.OpenChannel(linkwire.ChannelAdmit, claim)
	if err != nil {
		t.Fatalf("the controller did not admit %s: %v", worker, err)
	}
	go ssh.DiscardRequests(reqs)
	var answer linkwire.Admitted
	if err = linkwire.ReadFrame(admitted, &answer); err != nil || answer.Certificate != b.e.site.source.evidence.TeamCertificate {
		t.Fatalf("the admission of %s answered %v", worker, err)
	}
	// The controller ends a link it hears no heartbeat on.
	control, reqs, err := l.client.OpenChannel(hostproto.ChannelControl, nil)
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	beats, err := chanconn.Client(chanconn.New(control, l.client.LocalAddr(), l.client.RemoteAddr()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = beats.Close() })
	go func() {
		primary := hostpb.NewPrimaryClient(beats)
		for seq := uint64(1); ; seq++ {
			if _, beatErr := primary.Heartbeat(context.Background(), &hostpb.HeartbeatRequest{Seq: seq}); beatErr != nil {
				return
			}
			time.Sleep(2 * time.Second)
		}
	}()
	down, reqs, err := l.client.OpenChannel(hostproto.ChannelDown, nil)
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	served := grpc.NewServer()
	hostpb.RegisterHostServer(served, l)
	go func() {
		_ = served.Serve(chanconn.Listen(chanconn.New(down, l.client.LocalAddr(), l.client.RemoteAddr())))
	}()
	t.Cleanup(served.Stop)
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
		l.mu.Lock()
		thawed := l.thaws
		l.mu.Unlock()
		if thawed != 0 {
			return l
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was not thawed on its admitted link", worker)
		}
	}
}

// parkedCase is a session over real links whose sandbox on w0 was made,
// served and started through the runtime's own calls and then stored
// stopped, with its state disk and parked checkout, and whose replacement
// at generation 2 is prepared and would be selected on w1.
type parkedCase struct {
	e             *evidenceSite
	ctx           context.Context
	lost, taking  *linkEnd
	run           domain.RunID
	id            string
	lostEnd       ssh.Channel
	ports         map[uint32]string
	state, parked string
	point         artifact.Point
	proof         *replacementProof
	layout        string
	// call is one of the runtime's own calls on the session, and specAt
	// the spec a create of generation would send.
	call   func(op string, generation int64, spec *hostpb.HostSpec) error
	specAt func(generation int64, env string) *hostpb.HostSpec
}

// keep stores r anew, changed by change, as the placer's own store would.
func (c *parkedCase) keep(t *testing.T, r workerplacement.Reservation, change func(*workerplacement.Reservation)) {
	t.Helper()
	r.Revision++
	change(&r)
	if err := workerplacement.Dir(filepath.Join(c.e.dir, "workers", "reservations")).Save(r); err != nil {
		t.Fatal(err)
	}
}

func newRunningLinkCase(t *testing.T) *parkedCase {
	t.Helper()
	return runningLinkFor(t, "codex", domain.LaunchTUI)
}

func runningLinkFor(t *testing.T, adapter string, mode domain.LaunchMode) *parkedCase {
	t.Helper()
	b := newLinkBed(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	t.Cleanup(cancel)
	e, s := b.e, b.e.s
	s.basePack = func(_ context.Context, _ domain.WorkspaceID, base string, w io.Writer) error {
		_, err := w.Write([]byte("pack of " + base))
		return err
	}
	s.git = func() *gitengine.Engine { return &gitengine.Engine{} }
	e.shown["w0"] = e.shown["w1"]
	s.build.Eligible = []string{"w0", "w1"}
	lost, taking := b.link(t, "w0"), b.link(t, "w1")

	ws := &domain.Workspace{Name: "proj"}
	if err := s.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Color: "#e6194b", Role: domain.RoleCollaborator}
	if err := s.db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	row := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "t", Harness: adapter, Mode: mode, Status: domain.RunQueued,
		Branch: "work", BaseBranch: "main", BaseCommit: "c1"}
	if err := s.db.CreateRun(ctx, row); err != nil {
		t.Fatal(err)
	}
	run, id := row.ID, string(row.ID)
	if _, err := s.Session(ctx, row); err != nil {
		t.Fatal(err)
	}
	hosts := s.hosts().(workerHosts)
	specAt := func(generation int64, env string) *hostpb.HostSpec {
		t.Helper()
		checkout, err := hosts.Checkout(ctx, id, generation)
		if err != nil {
			t.Fatal(err)
		}
		checkout.Target, checkout.Uid, checkout.Gid = "/work", 1000, 1000
		return &hostpb.HostSpec{Image: "cloudfield/standard:1", CpuLimit: 1.5, MemoryLimitBytes: 2 << 30, Env: []string{env}, StateDisk: true,
			Checkouts: []*hostpb.CheckoutStage{checkout}}
	}
	call := func(op string, generation int64, spec *hostpb.HostSpec) error {
		t.Helper()
		reply, err := hosts.Call(ctx, "", &hostpb.CallRequest{OpId: op + "-" + id, Op: op, RunId: id, Generation: generation, Spec: spec})
		if err == nil && reply.GetStatus() != hostcall.StatusDone {
			err = errors.New(reply.GetStatus() + ": " + reply.GetError())
		}
		return err
	}

	// The session's first sandbox, through the runtime's own calls: its
	// checkout is staged and it is made on w0, served and started.
	w0 := "w0"
	e.site.selects.Store(&w0)
	old := specAt(1, "A=1")
	if err := call("create", 1, old); err != nil {
		t.Fatalf("the first create: %v", err)
	}
	echoSocket(t, filepath.Join(e.dir, "coord.sock"), "coord")
	ports := map[uint32]string{1025: filepath.Join(e.dir, "coord.sock")}
	if err := hosts.Serve(ctx, id, 1, old, nil, ports); err != nil {
		t.Fatal(err)
	}
	if err := call("boot", 1, nil); err != nil {
		t.Fatalf("the first boot: %v", err)
	}
	calls, stages := lost.took()
	if calls != "create boot" || len(stages) != 1 || stages[0].Op != linkwire.OpFresh || stages[0].Run != id || stages[0].Generation != 1 {
		t.Fatalf("w0 took the calls %q and the stages %+v; want a fresh checkout, a create and a boot", calls, stages)
	}
	lostEnd, got := streamTo(t, lost.client, id, 1, 1025)
	if got != "coord:hello" {
		t.Fatalf("the first sandbox's socket answered %q", got)
	}
	layout, err := vm.Layout(old)
	if err != nil {
		t.Fatal(err)
	}

	return &parkedCase{e: e, ctx: ctx, lost: lost, taking: taking, run: run, id: id, lostEnd: lostEnd, ports: ports, layout: layout, call: call, specAt: specAt}
}

func newParkedCase(t *testing.T) *parkedCase {
	t.Helper()
	c := newRunningLinkCase(t)
	ctx, e, s, run := c.ctx, c.e, c.e.s, c.run
	// What the controller stored of it, stopped: its state disk and its
	// parked checkout.
	src := workerrecovery.Session{Team: workersTeam, Worker: "w0", Run: run, Generation: 1}
	state, parked := strings.Repeat("state\n", 300), strings.Repeat("checkout\n", 500)
	capture := artifact.Capture{Run: run, Generation: 1, Wake: 2, At: time.Now().UTC().Truncate(time.Second)}
	point, err := s.recovery.SaveState(ctx, src, workerrecovery.State{
		Capture: capture, Dirs: []string{s.state.Dir}, Data: strings.NewReader(state), Size: int64(len(state)), Disk: sha256.Sum256([]byte(state)),
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := s.db.ParkCheckout(ctx, e.objects, artifact.Park{
		Point:    artifact.Point{Capture: capture, Disk: sha256.Sum256([]byte(parked)), Size: int64(len(parked))},
		Checkout: run, Reason: "stopped", Readable: true,
	}, strings.NewReader(parked))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.db.SelectParks(ctx, run, 1, capture.Wake, []domain.RunID{run}, []artifact.Receipt{receipt}); err != nil {
		t.Fatal(err)
	}

	// The replacement is prepared for generation 2 and selected on w1.
	e.site.selects.Store(nil)
	next := c.specAt(2, "A=2")
	nextLayout, err := vm.Layout(next)
	if err != nil {
		t.Fatal(err)
	}
	proof := &replacementProof{lostAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), prepared: vm.Prepared{Spec: next, Ports: maps.Clone(c.ports), Layout: nextLayout}, layout: c.layout}
	s.replace = proof.replace(c.id)
	c.state, c.parked, c.point, c.proof = state, parked, point, proof
	return c
}

// A session whose worker is lost is replaced over real links, from what
// the controller stored of it stopped: the destination is given the state
// disk and the parked checkout, its sandbox is made and not started, the
// session is handed over to it with its streams, and only its later boot
// starts it. Nothing is sent to it while the loss's authority does not
// confirm the pair, and the worker that was lost reaches nothing after.
func TestAParkedSessionIsReplacedOverItsWorkersLinks(t *testing.T) {
	c := newParkedCase(t)
	ctx, s, run, id := c.ctx, c.e.s, c.run, c.id
	lost, taking, lostEnd, ports, proof, call := c.lost, c.taking, c.lostEnd, c.ports, c.proof, c.call
	state, parked, point := c.state, c.parked, c.point
	var (
		err    error
		got    string
		calls  string
		stages []linkwire.Header
	)

	// Not confirmed: nothing is sent to w1.
	proof.armed, proof.allow = true, 0
	if _, err = s.lifecycle.Replace(ctx, run); err == nil {
		t.Fatal("an unconfirmed replacement went ahead")
	}
	if calls, stages = taking.took(); calls != "" || len(stages) != 0 {
		t.Fatalf("an unconfirmed replacement sent w1 the calls %q and %d stages", calls, len(stages))
	}
	if got = askStream(t, lostEnd, "again"); got != "coord:again" {
		t.Fatalf("after a refused replacement the first sandbox's stream answered %q", got)
	}

	// Confirmed: staged, made, not started, held and handed over.
	proof.armed, proof.allow = true, 99
	restored, err := s.lifecycle.Replace(ctx, run)
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if restored.Manifest != point.Manifest {
		t.Fatalf("the replacement was restored from %+v, not the stored point %+v", restored, point)
	}
	calls, stages = taking.took()
	if calls != "create" || len(stages) != 1 {
		t.Fatalf("w1 took the calls %q and %d stages; want one stage and a create with no boot", calls, len(stages))
	}
	h := stages[0]
	dst, _, err := s.placer.Reservation(id, 2)
	if err != nil {
		t.Fatal(err)
	}
	if h.Op != linkwire.OpStage || h.Run != id || h.Generation != 2 || h.Create != dst.Request.CreateID || strings.Join(h.Dirs, " ") != s.state.Dir ||
		h.State == nil || h.State.Size != int64(len(state)) || h.Park == nil || h.Park.Size != int64(len(parked)) || h.Pack == nil {
		t.Fatalf("the stage w1 took is %+v", h)
	}
	if p, placedErr := s.db.WorkerPlacement(ctx, run); placedErr != nil || p.State != store.WorkerPlaced || p.Worker != "w1" || p.Generation != 2 {
		t.Fatalf("after the replacement the session is %+v, %v; want placed on w1 at generation 2", p, placedErr)
	}
	if kept, keptErr := s.db.RunHandover(ctx, run, 1); keptErr != nil || kept.ToMachine != "w1" || kept.ToGeneration != 2 || !kept.LostAt.Equal(proof.lostAt) {
		t.Fatalf("the handover kept is %+v, %v", kept, keptErr)
	}
	s.routes.mu.Lock()
	route := s.routes.routes[id]
	s.routes.mu.Unlock()
	if route.Worker != "w1" || route.Generation != 2 || route.Spec != dst.Spec || route.Held != nil || route.Stopped || !maps.Equal(route.Sockets, ports) {
		t.Fatalf("after the handover the route is %+v with %+v", route, route.Held)
	}
	closesWithin(t, "the lost sandbox's stream after the handover", lostEnd)

	// Its later boot, through the runtime's own call: the streams are
	// confirmed first, then w1 is asked to start it, once.
	if err = call("boot", 2, nil); err != nil {
		t.Fatalf("the boot of the sandbox that took over: %v", err)
	}
	if calls, _ = taking.took(); calls != "create boot" {
		t.Fatalf("w1 took the calls %q; want the create, then the boot", calls)
	}
	if _, got = streamTo(t, taking.client, id, 2, 1025); got != "coord:hello" {
		t.Fatalf("the sandbox that took over reached %q on its socket", got)
	}
	// The lost worker reaches nothing of the session, at either
	// generation, and was sent nothing since the replacement began.
	for _, generation := range []int64{1, 2} {
		if _, _, openErr := lost.client.OpenChannel(hostproto.ChannelStream, streamTarget(t, id, generation, 1025)); openErr == nil {
			t.Fatalf("the lost worker opened a stream of generation %d after the handover", generation)
		}
	}
	if calls, stages = lost.took(); calls != "create boot" || len(stages) != 1 {
		t.Fatalf("the lost worker was sent the calls %q and %d stages in all", calls, len(stages))
	}
}
