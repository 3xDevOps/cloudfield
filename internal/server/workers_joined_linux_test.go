//go:build linux

package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/envcopy"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/localfleet"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	fleetv1 "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// Every setting a session on a joined machine needs is named when it is
// missing.
func TestTheSettingsAJoinedMachineNeedsAreNamed(t *testing.T) {
	if missing := joinedMissing(Config{SessionRuntime: SessionRuntimeVM, DurableCommits: true, CarryGitWork: true}); len(missing) != 0 {
		t.Fatalf("a server with all three settings lacks %v", missing)
	}
	if missing := joinedMissing(Config{}); !slices.Equal(missing, []string{"session-runtime", "durable-commits", "carry-git-work"}) {
		t.Fatalf("a server with none of the settings lacks %v", missing)
	}
}

// channelDialer opens a channel of its kind on a host's connection.
type channelDialer struct {
	client *ssh.Client
	kind   string
}

func (d channelDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	ch, reqs, err := d.client.OpenChannel(d.kind, nil)
	if err != nil {
		return nil, err
	}
	go ssh.DiscardRequests(reqs)
	return chanconn.New(ch, d.client.LocalAddr(), d.client.RemoteAddr()), nil
}

// A server that is its own fleet service takes a machine that joins while
// it runs, all over the machine's own SSH connections: it enrols and
// reports on its host link, its worker link is admitted under the order the
// report brought, though it dials before the server read its first view,
// and a launch may then name the machine. No restart comes between.
func TestAMachineThatJoinsARunningServerTakesSessions(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.OpenDurable(StorePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	objects, err := artifact.OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{db: db}
	policy := &operator.Policy{}
	sessions, err := s.openJoined(Config{DataDir: dir, Operator: policy})
	if err != nil {
		t.Fatal(err)
	}
	if s.workers, err = startWorkerSessions(*sessions, dir, policy, db, objects, func() *gitengine.Engine { return nil }, &streamTestHomes{}); err != nil {
		t.Fatal(err)
	}
	images, err := vmimage.Open(filepath.Join(dir, "vm", "images"), "/nonexistent/vmlinux", nil, disk.NewLedger(nil, -1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if s.environments, err = s.openEnvironments(dir, images, func(ctx context.Context, member domain.MemberID) (string, error) {
		m, readErr := db.GetMember(ctx, member)
		if readErr != nil {
			return "", readErr
		}
		return m.Image, nil
	}); err != nil {
		t.Fatal(err)
	}
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	if s.ssh, err = sshd.New(sshd.Config{
		Addr: "127.0.0.1:0", HostKeyPath: HostKeyPath(dir), Store: db, Bus: bus, Git: noGit{}, PTY: noPTY{}, Runs: noRuns{},
		HostFleet: s.serveFleet, HostCopy: s.serveEnvironments, WorkersAreHosts: true, WorkerAdmit: s.workers.admit, WorkerStreams: s.workers.streamsOf,
	}); err != nil {
		t.Fatal(err)
	}
	serving, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- s.ssh.Serve(serving) }()
	t.Cleanup(func() {
		cancel()
		_ = s.ssh.Close()
		<-served
	})
	for deadline := time.Now().Add(30 * time.Second); s.ssh.Addr() == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the SSH server did not listen")
		}
	}

	// The machine joins.
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetHostJoinCode(ctx, "hash", time.Now().Add(time.Hour), 1, ""); err != nil {
		t.Fatal(err)
	}
	host := &domain.Host{Name: "studio", PublicKey: string(ssh.MarshalAuthorizedKey(signer.PublicKey()))}
	if err = db.JoinHost(ctx, "hash", host, time.Now()); err != nil {
		t.Fatal(err)
	}
	on := domain.HostOn
	if _, err = db.UpdateHost(ctx, host.ID, domain.HostChange{Mode: &on}, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	dial := func(user string) *ssh.Client {
		t.Helper()
		client, dialErr := ssh.Dial("tcp", s.ssh.Addr().String(), &ssh.ClientConfig{
			User: user, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: ssh.FixedHostKey(s.ssh.HostKey().PublicKey()), Timeout: 30 * time.Second,
		})
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		t.Cleanup(func() { _ = client.Close() })
		return client
	}
	link := dial(hostproto.UserLink)
	control, reqs, err := link.OpenChannel(hostproto.ChannelControl, nil)
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	calls, err := chanconn.Client(chanconn.New(control, link.LocalAddr(), link.RemoteAddr()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = calls.Close() })
	primary := hostpb.NewPrimaryClient(calls)
	if _, err = primary.Hello(ctx, &hostpb.HelloRequest{Protocol: hostproto.Version, MinProtocol: hostproto.MinVersion, Hostname: "studio"}); err != nil {
		t.Fatal(err)
	}
	if _, err = primary.Report(ctx, &hostpb.MachineReport{MemTotalBytes: 768 << 30, MemAvailableBytes: 700 << 30, MemFloorBytes: 1 << 30, DiskTotalBytes: 4 << 40, DiskFreeBytes: 3 << 40, DiskFloorBytes: 1 << 30, CpuCount: 192, Kvm: true}); err != nil {
		t.Fatal(err)
	}

	// It knows the endpoints by the server's own host key.
	serverKey := s.ssh.HostKey().PublicKey().(ssh.CryptoPublicKey).CryptoPublicKey()
	spki, err := x509.MarshalPKIXPublicKey(serverKey)
	if err != nil {
		t.Fatal(err)
	}
	pin := sha256.Sum256(spki)
	client, err := fleetlink.Endpoint{
		URL: "https://server.example:2222", Pin: "sha256:" + base64.RawURLEncoding.EncodeToString(pin[:]), Dialer: channelDialer{link, hostproto.ChannelFleet},
	}.Client()
	if err != nil {
		t.Fatal(err)
	}
	post := func(path string, req, reply any) {
		t.Helper()
		body, _ := json.Marshal(req)
		resp, postErr := client.Post("https://server.example:2222"+path, "application/json", bytes.NewReader(body))
		if postErr != nil {
			t.Fatal(postErr)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			var refused fleetv1.ErrorBody
			_ = json.NewDecoder(resp.Body).Decode(&refused)
			t.Fatalf("%s answered %d %s: %s", path, resp.StatusCode, refused.Error, refused.Reason)
		}
		if postErr = json.NewDecoder(resp.Body).Decode(reply); postErr != nil {
			t.Fatal(postErr)
		}
	}
	seal := func(kind signed.Kind, v any) string {
		t.Helper()
		raw, _ := json.Marshal(v)
		doc, sealErr := signed.Seal(key, kind, raw)
		if sealErr != nil {
			t.Fatal(sealErr)
		}
		return doc
	}
	name, token := base64.RawURLEncoding.EncodeToString(public), "joined-host"
	credential := sha256.Sum256([]byte(token))
	var enrolled fleetv1.JoinReply
	post(fleetv1.JoinPath, fleetv1.JoinRequest{
		Version: 1, PublicKey: name, Token: token,
		Proof: seal(signed.WorkerJoin, fleetv1.WorkerJoin{Version: 1, PublicKey: name, CredentialSHA256: hex.EncodeToString(credential[:]), IssuedAt: signed.At(time.Now())}),
	}, &enrolled)
	if enrolled.WorkerID != string(host.ID) || enrolled.Settings.Profile != "own" {
		t.Fatalf("host %s enrolled as %q under %q", host.ID, enrolled.WorkerID, enrolled.Settings.Profile)
	}
	var reply fleetv1.ReportReply
	post(fleetv1.ReportPath, fleetv1.ReportRequest{WorkerID: enrolled.WorkerID, Report: seal(signed.WorkerReport, fleetv1.Report{
		Version: 1, WorkerID: enrolled.WorkerID, MachineCertificate: enrolled.MachineCertificate, Seq: 1, IssuedAt: signed.At(time.Now()),
		State: fleetv1.StateReady, Cores: 192, MemoryBytes: 768 << 30, DiskBytes: 4 << 40, BuildSHA256: enrolled.Settings.BuildSHA256,
	})}, &reply)
	var order workercheck.ServeOrder
	var envelope string
	for _, d := range reply.Documents {
		if d.Kind == signed.ServeOrder {
			payload, _, _ := bytes.Cut([]byte(d.Envelope), []byte("."))
			raw, decodeErr := base64.RawURLEncoding.DecodeString(string(payload))
			if decodeErr != nil || json.Unmarshal(raw, &order) != nil {
				t.Fatalf("the serve order is %q", d.Envelope)
			}
			envelope = d.Envelope
		}
	}
	if order.Address != "server.example:2222" || order.Action != workercheck.ActionAssign {
		t.Fatalf("the report's reply orders %+v", order)
	}

	// It dials its worker link while the server has not read a view yet.
	var running sync.WaitGroup
	for _, run := range []func(context.Context){s.issuer.Run, s.workers.run} {
		running.Go(func() {
			select {
			case <-time.After(500 * time.Millisecond):
				run(serving)
			case <-serving.Done():
			}
		})
	}
	// They write under the data directory until they end.
	t.Cleanup(func() {
		cancel()
		running.Wait()
	})
	worker := dial(linkwire.UserWorker)
	claim, err := json.Marshal(linkwire.Claim{Certificate: reply.MachineCertificate, Ref: workercheck.Reference(envelope), Epoch: uint64(order.Epoch), Seq: uint64(order.Seq)})
	if err != nil {
		t.Fatal(err)
	}
	admitted, reqs, err := worker.OpenChannel(linkwire.ChannelAdmit, claim)
	if err != nil {
		t.Fatalf("the machine's worker link was refused: %v", err)
	}
	go ssh.DiscardRequests(reqs)
	var answer linkwire.Admitted
	if err = linkwire.ReadFrame(admitted, &answer); err != nil || answer.Certificate == "" {
		t.Fatalf("the worker link's admission = %v", err)
	}
	need := localfleet.Need{CPUMillis: 8000, MemoryBytes: 32 << 30, Pin: enrolled.WorkerID}
	if at, pickErr := s.issuer.Pick(ctx, need); pickErr != nil || at != enrolled.WorkerID {
		t.Fatalf("Pick = %q, %v; want the machine", at, pickErr)
	}
	if err = s.workers.(*workerSessions).eligible(ctx, enrolled.WorkerID); err != nil {
		t.Fatalf("no create may be staged on the machine: %v", err)
	}

	// A member's saved environment reaches the machine over the connection
	// for copies, and a session that starts from it may then go there.
	member := &domain.Member{DisplayName: "One", Role: domain.RoleSuperAdmin}
	if err = db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	const image = "cloudfield/member-one:1"
	if err = db.UpdateMemberImage(ctx, member.ID, image); err != nil {
		t.Fatal(err)
	}
	saved := make([]byte, 3<<20)
	_, _ = rand.Read(saved)
	root := filepath.Join(dir, "vm", "root")
	if err = os.WriteFile(root, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = images.SaveBase(ctx, vmimage.Disk{Path: root, Format: vmimage.FormatRaw}, vmimage.Base{}, image, nil); err != nil {
		t.Fatal(err)
	}
	at := t.TempDir()
	block, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		t.Fatal(err)
	}
	joinedAs, _ := json.Marshal(hostlink.Link{Primary: s.ssh.Addr().String(), ServerID: edgeproto.ServerID(s.ssh.HostKey().PublicKey()), HostID: string(host.ID)})
	for path, data := range map[string][]byte{hostlink.KeyPath(at): pem.EncodeToMemory(block), hostlink.LinkPath(at): joinedAs} {
		if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	machine := &hostlink.Copies{DataDir: at}
	defer func() { _ = machine.Close() }()
	copies, err := fleetlink.Endpoint{
		URL: "https://server.example:2222", Pin: "sha256:" + base64.RawURLEncoding.EncodeToString(pin[:]), Dialer: machine,
	}.Client()
	if err != nil {
		t.Fatal(err)
	}
	copies.Timeout = 0
	own, err := vmimage.Open(filepath.Join(t.TempDir(), "images"), "/nonexistent/vmlinux", nil, disk.NewLedger(nil, -1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if held := s.environments.Holding(image, []string{enrolled.WorkerID}); len(held) != 0 {
		t.Fatalf("%v holds the environment before a copy", held)
	}
	// Its first report says that it holds nothing; the copy is packed then.
	puller := envcopy.NewPuller(copies, "https://server.example:2222", own)
	for _, step := range []func(context.Context) error{puller.Pull, s.environments.Pack} {
		if err = step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if s.environments.Digest(image) == "" {
		t.Fatal("the saved environment was not packed")
	}
	workers := s.workers.(*workerSessions)
	rows := rowsForSessions(t, workers)
	rows.member = member.ID
	run := rows.run(func(r *domain.Run) { r.ChosenMachine = host.ID })
	if _, err = workers.Session(ctx, run); err != nil {
		t.Fatal(err)
	}
	rt, err := vm.NewController(ctx, vm.ControllerConfig{DataDir: dir, Images: images, Hosts: workers.hosts()})
	if err != nil {
		t.Fatal(err)
	}
	refused := func(r *domain.Run) {
		t.Helper()
		id := string(r.ID)
		spec := runtime.Spec{CreationKey: id, Env: map[string]string{"CLOUDFIELD_RUN_ID": id}, User: "1000:1000", Image: image}
		if _, createErr := rt.Create(ctx, spec); createErr == nil || !strings.Contains(createErr.Error(), "no copy of this session's saved environment yet") {
			t.Errorf("resume before the machine reports the copy: %v", createErr)
		}
		if _, reserved, getErr := workers.placer.Reservation(id, 1); getErr != nil || reserved {
			t.Fatalf("resume without a copy reserved a generation: %t, %v", reserved, getErr)
		}
	}
	refused(run)
	if err = puller.Pull(ctx); err != nil {
		t.Fatal(err)
	}
	digest, err := s.environmentDigest(ctx, string(run.ID), image)
	if err != nil {
		t.Fatal(err)
	}
	base, err := own.LookupBase(envcopy.Ref(digest))
	if err != nil {
		t.Fatal(err)
	}
	if got, readErr := os.ReadFile(base.Path); readErr != nil || !bytes.Equal(got, saved) {
		t.Fatalf("the machine's copy differs from the saved environment (%v)", readErr)
	}
	if held := s.environments.Holding(image, []string{enrolled.WorkerID}); len(held) != 1 {
		t.Fatal("the machine holds the environment and the server does not know it")
	}
	other := rows.joinMachine()
	second := rows.run(func(r *domain.Run) { r.ChosenMachine, r.Branch = other.ID, "other" })
	if _, err = workers.Session(ctx, second); err != nil {
		t.Fatal(err)
	}
	refused(second)

	// Losing the local key says nothing about removal. The cached tag stays.
	_ = machine.Close()
	if err = os.Remove(hostlink.KeyPath(at)); err != nil {
		t.Fatal(err)
	}
	check, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	var pullErr error
	puller.Removed = func(err error) bool {
		pullErr = err
		stop()
		return hostlink.IsRemoved(err)
	}
	puller.Run(check)
	if !errors.Is(pullErr, os.ErrNotExist) || hostlink.IsRemoved(pullErr) {
		t.Errorf("pull without the machine's key = %v, want a missing key", pullErr)
	}
	if _, err = own.LookupBase(envcopy.Ref(digest)); err != nil {
		t.Fatalf("cached environment after the machine lost its key: %v", err)
	}
	if err = os.WriteFile(hostlink.KeyPath(at), pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}

	if err = s.issuer.Withdraw(ctx, enrolled.WorkerID, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		_ = worker.Wait()
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the worker link of a withdrawn machine is still open")
	}
	if _, err = s.issuer.Pick(ctx, need); !errors.Is(err, localfleet.ErrPinned) {
		t.Fatalf("Pick of a withdrawn machine = %v", err)
	}

	// The server's word that it removed the machine reaches the puller, and
	// a server that is not reached gives none.
	if err = db.RemoveHost(ctx, host.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	_ = machine.Close()
	if err = puller.Pull(ctx); !hostlink.IsRemoved(err) {
		t.Errorf("Pull of a removed machine = %v, want the server's refusal of its key", err)
	}
	_ = machine.Close()
	_ = s.ssh.Close()
	if err = puller.Pull(ctx); err == nil || hostlink.IsRemoved(err) {
		t.Errorf("Pull with no server = %v, want an error that is no removal", err)
	}
}
