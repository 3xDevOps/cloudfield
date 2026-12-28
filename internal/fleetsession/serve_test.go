package fleetsession

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostprobe"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const testBuild = "1111111111111111111111111111111111111111111111111111111111111111"

// service is a fleet service as fleetlink.Serve needs one. It signs with
// the bench's test keys, and answers each report with the next reply a
// test queued, once.
type service struct {
	*bench
	root ed25519.PrivateKey
	srv  *httptest.Server

	mu       sync.Mutex
	worker   ed25519.PublicKey
	reports  []fleet.Report
	replies  []func() fleet.ReportReply
	answered []uint64
	// after is how the service answers a report it has no reply queued
	// for: answered, lost, or an HTTP status that refuses it.
	after int
}

const (
	answered = 0
	lost     = -1
)

func (f *service) afterwards(after int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.after = after
}

// newService starts a service and joins the bench's machine to it.
func newService(t *testing.T) *service {
	t.Helper()
	f := &service{bench: newBench(t), root: testKey(9)}
	mux := http.NewServeMux()
	mux.HandleFunc(fleet.JoinPath, f.join)
	mux.HandleFunc(fleet.ReportPath, f.report)
	f.srv = httptest.NewTLSServer(mux)
	t.Cleanup(f.srv.Close)
	sum := sha256.Sum256(f.srv.Certificate().RawSubjectPublicKeyInfo)
	joined, err := fleetlink.Join(t.Context(), f.dir, fleetlink.Endpoint{URL: f.srv.URL, Pin: "sha256:" + encodeKey(sum[:])},
		fleetlink.Credential{Token: "token-for-tests"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	f.joined = joined
	return f
}

func (f *service) keyCertificate(purpose, cell string, seq uint64, key ed25519.PrivateKey) string {
	return checktest.Sign(f.root, signed.KeyCertificate, fleet.KeyCertificate{
		Version: 1, Operator: testOperator, Purpose: purpose, CellID: cell, Seq: seq, PublicKey: encodeKey(key.Public().(ed25519.PublicKey)),
		IssuedAt: signed.At(f.now.Add(-time.Hour)), NotAfter: signed.At(f.now.Add(24 * time.Hour)),
	})
}

func (f *service) join(w http.ResponseWriter, r *http.Request) {
	var req fleet.JoinRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		f.t.Error(err)
	}
	key, err := base64.RawURLEncoding.DecodeString(req.PublicKey)
	if err != nil {
		f.t.Error(err)
	}
	f.mu.Lock()
	f.worker = key
	f.mu.Unlock()
	_ = json.NewEncoder(w).Encode(fleet.JoinReply{
		WorkerID: testWorker, OperatorAnchor: encodeKey(f.root.Public().(ed25519.PublicKey)),
		KeyCertificates: []string{
			f.keyCertificate(fleet.PurposeIdentity, testCell, 1, f.identity),
			f.keyCertificate(fleet.PurposePlacement, testCell, 1, f.placement),
			f.keyCertificate(fleet.PurposeLimits, "", 1, limitsKey),
		},
		MachineCertificate: checktest.Sign(f.identity, signed.MachineCertificate, fleet.MachineCertificate{
			Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, PublicKey: req.PublicKey, Classes: []string{},
			IssuedAt: signed.At(f.now.Add(-time.Minute)), NotAfter: signed.At(f.now.Add(24 * time.Hour)),
		}),
		Settings: fleet.Settings{Profile: "own", Targets: []string{"controller.test:2222"}, MaxRTTMicros: 3000, BuildSHA256: testBuild},
	})
}

func (f *service) report(w http.ResponseWriter, r *http.Request) {
	var req fleet.ReportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		f.t.Error(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	payload, err := signed.Open(req.Report, signed.WorkerReport, f.worker)
	if err != nil {
		f.t.Errorf("a report did not verify: %v", err)
	}
	var rep fleet.Report
	if err = signed.Decode(payload, &rep); err != nil {
		f.t.Error(err)
	}
	f.reports = append(f.reports, rep)
	switch {
	case len(f.replies) != 0 || f.after == answered:
	case f.after == lost:
		conn, _, hijackErr := w.(http.Hijacker).Hijack()
		if hijackErr != nil {
			f.t.Error(hijackErr)
			return
		}
		_ = conn.Close()
		return
	default:
		w.WriteHeader(f.after)
		_ = json.NewEncoder(w).Encode(fleet.ErrorBody{Error: "denied", Reason: "refused for the test"})
		return
	}
	var reply fleet.ReportReply
	if len(f.replies) != 0 {
		reply, f.replies = f.replies[0](), f.replies[1:]
		f.answered = append(f.answered, rep.Seq)
	}
	_ = json.NewEncoder(w).Encode(reply)
}

// queue has the service answer a coming report with the reply of each of
// replies, in order, and returns what waits until the worker reported that
// it applied the last of them, and gives that report.
func (f *service) queue(replies ...func() fleet.ReportReply) (applied func() fleet.Report) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies = append(f.replies, replies...)
	last := len(f.answered) + len(f.replies) - 1
	return func() fleet.Report {
		f.t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			f.mu.Lock()
			if len(f.answered) > last {
				for _, r := range f.reports {
					if r.AckSeq >= f.answered[last] {
						f.mu.Unlock()
						return r
					}
				}
			}
			f.mu.Unlock()
		}
		f.t.Fatal("the worker did not report that it applied the reply")
		return fleet.Report{}
	}
}

func documents(kindsAndEnvelopes ...string) func() fleet.ReportReply {
	var docs []fleet.Document
	for i := 0; i < len(kindsAndEnvelopes); i += 2 {
		docs = append(docs, fleet.Document{Kind: signed.Kind(kindsAndEnvelopes[i]), Envelope: kindsAndEnvelopes[i+1]})
	}
	return func() fleet.ReportReply { return fleet.ReportReply{Documents: docs} }
}

// assigned is a reply that assigns each of teams at epoch 3 and limits it.
func (f *service) assigned(teams ...string) func() fleet.ReportReply {
	var docs []string
	for _, team := range teams {
		docs = append(docs, string(signed.ServeOrder), f.serveOrder(team, workercheck.ActionAssign, 3, 1), string(signed.Limits), f.limits(team, 1))
	}
	return documents(docs...)
}

// machined is opts with the bench's machine, where kvm is what its
// self-test finds.
func (f *service) machined(opts fleetlink.Options, kvm error) fleetlink.Options {
	opts.Machine = fleetlink.Machine{
		DataDir: f.dir, Host: hostprobe.Host{Root: f.t.TempDir()},
		KVM:   func() error { return kvm },
		Clock: func() error { return nil },
		Build: func() (string, error) { return testBuild, nil },
		Dial:  func(context.Context, string) (time.Duration, error) { return time.Millisecond, nil },
	}
	opts.VMs = func(context.Context) (int, error) { return 0, nil }
	opts.Released = func() error { return nil }
	opts.Capacity = func() (int, uint64, uint64) { return 96, 768 << 30, 2 << 40 }
	return opts
}

// serve runs fleetlink.Serve with opts on the bench's machine, where kvm is
// what its self-test finds. stop ends it and gives its error, and ended
// waits until it ended by itself.
func (f *service) serve(opts fleetlink.Options, kvm error) (stop, ended func() error) {
	opts = f.machined(opts, kvm)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- fleetlink.Serve(ctx, f.dir, opts) }()
	ended = sync.OnceValue(func() error { return <-done })
	stop = func() error {
		cancel()
		return ended()
	}
	f.t.Cleanup(func() { _ = stop() })
	return stop, ended
}

// started is a session path that only the fleet link's Serve tells whether
// the machine is ready and its deny list in force.
func (f *service) started() *Sessions {
	f.t.Helper()
	joined, err := fleetlink.ReadJoined(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	s, err := StartLinked(f.t.Context(), f.dir, joined, f.machine)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

// status waits until the fleet link's own status of the machine is as ok
// says.
func (f *service) status(what string, ok func(fleetlink.Status) bool) {
	f.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if status, err := fleetlink.ReadStatus(f.dir); err == nil && ok(status) {
			return
		}
	}
	f.t.Fatalf("the fleet link's status never said %s", what)
}

// unreported says the machine is ready and its last report was not taken.
func unreported(status fleetlink.Status) bool {
	return status.State == fleet.StateReady && !status.Accepted && status.Error != ""
}

// A session path starts with no link allowed and no VM, until the fleet
// link's Serve says otherwise, and goes back to that when the Serve stops.
// A fleet service whose answers do not arrive changes nothing. An open
// link outlasts the Serve, and ends when the session path is closed.
func TestALinkOutlastsTheFleetLinkAndNotTheSessionPath(t *testing.T) {
	f := newService(t)
	s := f.started()
	stopped := func(when string) {
		t.Helper()
		if _, err := f.open(s, teamA, testKey(14)); err == nil || !strings.Contains(err.Error(), "deny list") {
			t.Errorf("%s: a link: %v", when, err)
		}
		if err := s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "self-test") {
			t.Errorf("%s: a VM: %v", when, err)
		}
	}
	stopped("before the fleet link serves")

	f.afterwards(lost)
	applied := f.queue(f.assigned(teamA))
	stop, _ := f.serve(s.Options(fleetlink.Options{}), nil)
	applied()
	f.status("that a report failed", unreported)
	l, err := f.open(s, teamA, testKey(11))
	if err != nil {
		t.Fatalf("a link while the fleet link serves, its last report lost: %v", err)
	}
	acts := func(when string) {
		t.Helper()
		if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != teamA {
			t.Errorf("%s: a call on the link acts for %q, %v", when, team, teamErr)
		}
	}
	acts("while the fleet link serves and its report was lost")
	if err = s.MayStart(teamA); err != nil {
		t.Errorf("a VM for the team the fleet link assigned and limited, its last report lost: %v", err)
	}
	if err = s.MayStart(teamB); err == nil {
		t.Error("a VM may start for a team the fleet link did not assign")
	}

	if err = stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	acts("after the fleet link stopped")
	stopped("after the fleet link stopped")

	f.afterwards(answered)
	applied = f.queue(documents())
	stop, _ = f.serve(s.Options(fleetlink.Options{}), nil)
	applied()
	acts("once the fleet link serves again")
	if _, err = f.open(s, teamA, testKey(14)); err != nil {
		t.Errorf("a link once the fleet link serves again: %v", err)
	}
	if err = s.MayStart(teamA); err != nil {
		t.Errorf("a VM once the fleet link serves again: %v", err)
	}
	if err = stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	s.Close()
	if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr == nil || !strings.Contains(teamErr.Error(), "shut down") {
		t.Errorf("after the session path closed a call acts for %q, %v", team, teamErr)
	}
	if err = s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "shut down") {
		t.Errorf("after the session path closed a VM may start: %v", err)
	}
	if _, err = f.open(s, teamA, testKey(14)); err == nil || !strings.Contains(err.Error(), "shut down") {
		t.Errorf("after the session path closed a link: %v", err)
	}
}

// A machine the fleet service denies, unlike one whose reports are lost,
// takes no new VM. Its documents, links and the calls on them go on.
func TestAMachineTheFleetServiceDeniesTakesNoNewVM(t *testing.T) {
	f := newService(t)
	s := f.started()
	f.afterwards(http.StatusForbidden)
	applied := f.queue(f.assigned(teamA))
	f.serve(s.Options(fleetlink.Options{}), nil)
	applied()
	f.status("that the service denied the machine", unreported)
	if err := s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "self-test") {
		t.Errorf("a VM on a machine the fleet service denies: %v", err)
	}
	l, err := f.open(s, teamA, testKey(11))
	if err != nil {
		t.Fatalf("a link on a machine the fleet service denies: %v", err)
	}
	if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != teamA {
		t.Errorf("a call on the link acts for %q, %v", team, teamErr)
	}
}

// What the machine's self-test finds is the fleet link's to report. A
// machine it refuses takes no new VM. It still takes its documents, and
// the calls of a team that has a VM here still reach it.
func TestAMachineItsSelfTestRefusesStillTakesItsDocuments(t *testing.T) {
	f := newService(t)
	s := f.started()
	applied := f.queue(f.assigned(teamA))
	f.serve(s.Options(fleetlink.Options{}), errors.New("no /dev/kvm"))
	if r := applied(); r.State != fleet.StateRefused || r.Reason != fleet.ReasonKVM {
		t.Errorf("the machine reported %s, %q", r.State, r.Reason)
	}
	if err := s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "self-test") {
		t.Errorf("a VM on a machine its self-test refuses: %v", err)
	}
	l, err := f.open(s, teamA, testKey(11))
	if err != nil {
		t.Fatal(err)
	}
	if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != teamA {
		t.Errorf("a call on the link acts for %q, %v", team, teamErr)
	}
}

// denying is a reply with deny list 1, which names the controller that
// holds host, and a certificate of that controller for team A at the
// team's epoch.
func (f *service) denying(host ed25519.PrivateKey) (reply func() fleet.ReportReply, certificate string, public ed25519.PublicKey) {
	public = host.Public().(ed25519.PublicKey)
	list := checktest.Sign(f.identity, signed.DenyList, fleet.DenyList{
		Version: 1, Operator: testOperator, CellID: testCell, Seq: 1, IssuedAt: signed.At(f.now),
		Controllers: []string{encodeKey(public)}, Workers: []string{}, Teams: []string{},
	})
	return documents(string(signed.DenyList), list), f.certificate(f.identity, teamA, 3, host), public
}

// The fleet link writes a deny list before it hands it on, so after a
// restart the checks may hold an older one while the keys are in force.
// Until the link says the checks took the one it holds no link opens: a
// controller it denies raises no epoch, then or as a restart finds it.
func TestNoLinkOpensBeforeTheStoredDenyListIsInForce(t *testing.T) {
	f := newService(t)
	first := f.started()
	applied := f.queue(f.assigned(teamA, teamB))
	stop, _ := f.serve(first.Options(fleetlink.Options{}), nil)
	applied()
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	// A list reaches the fleet link's file and not the checks.
	reply, certificate, denied := f.denying(testKey(11))
	applied = f.queue(reply)
	stop, _ = f.serve(fleetlink.Options{}, nil)
	applied()
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	s := f.started()
	opts := s.Options(fleetlink.Options{})
	take, handing, release := opts.ApplyDenyList, make(chan struct{}), make(chan struct{})
	opts.ApplyDenyList = func(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error {
		handing <- struct{}{}
		<-release
		return take(ctx, operator, cellID, kind, envelope, keys, now)
	}
	applied = f.queue(documents())
	stop, _ = f.serve(opts, nil)
	<-handing
	// The keys are in force and the checks hold no list yet.
	if _, err := dialed(s, teamA, denied, certificate, f.now, func() {}); err == nil || !strings.Contains(err.Error(), "deny list") {
		t.Errorf("the denied controller's link before the stored deny list is in force: %v", err)
	}
	close(release)
	applied()
	if _, err := dialed(s, teamA, denied, certificate, f.now, func() {}); !errors.Is(err, workercheck.ErrDenied) {
		t.Errorf("the denied controller's link once the list is in force: %v", err)
	}
	l, err := f.open(s, teamA, testKey(12))
	if err != nil {
		t.Fatalf("a link at the team's own epoch, which the denied controller did not raise: %v", err)
	}
	if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != teamA {
		t.Errorf("another controller's call acts for %q, %v", team, teamErr)
	}
	if err = s.MayStart(teamB); err != nil {
		t.Errorf("a VM once the stored deny list is in force: %v", err)
	}

	if err = stop(); err != nil {
		t.Fatal(err)
	}
	again := f.started()
	applied = f.queue(documents())
	f.serve(again.Options(fleetlink.Options{}), nil)
	applied()
	if _, err = f.open(again, teamA, testKey(12)); err != nil {
		t.Errorf("after a restart, a link at the team's own epoch: %v", err)
	}
}

// A deny list the checks could not take is owed from the moment it was
// handed to them, whatever becomes of the fleet service: no call goes on,
// no VM starts, and no controller, new or denied, opens a link or raises
// an epoch. Once the checks can store it, the next call hands it to them
// again: the link it names is cut and the one it does not goes on as it
// is. A new link waits until the fleet link too has handed it on.
func TestADenyListTheChecksCouldNotTakeHoldsTheSessionPath(t *testing.T) {
	f := newService(t)
	s := f.started()
	applied := f.queue(f.assigned(teamA, teamB))
	stop, _ := f.serve(s.Options(fleetlink.Options{}), nil)
	applied()
	l, err := f.open(s, teamA, testKey(12))
	if err != nil {
		t.Fatal(err)
	}
	named, err := f.open(s, teamB, testKey(11))
	if err != nil {
		t.Fatal(err)
	}
	if err = stop(); err != nil {
		t.Fatal(err)
	}

	// From here on the checks cannot store what they take.
	file := filepath.Join(f.dir, "host", "checks.json")
	kept, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(file, "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}
	reply, certificate, denied := f.denying(testKey(11))
	f.afterwards(lost)
	f.queue(reply)
	stop, _ = f.serve(s.Options(fleetlink.Options{}), nil)
	// The reply with the list was dealt with before the next report, which
	// is the last for a while: the fleet link is not handing the list on.
	f.status("that the report after the list was lost", unreported)
	for what, link := range map[string]*workercheck.Link{"the link the list does not name": l, "the link the list names": named} {
		if team, teamErr := s.Team(WithLink(t.Context(), link)); teamErr == nil || !strings.Contains(teamErr.Error(), "deny list") {
			t.Errorf("under a deny list the checks could not take a call on %s acts for %q, %v", what, team, teamErr)
		}
	}
	if err = s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "deny list") {
		t.Errorf("a VM under a deny list the checks could not take: %v", err)
	}
	if _, err = dialed(s, teamA, denied, certificate, f.now, func() {}); err == nil || !strings.Contains(err.Error(), "deny list") {
		t.Errorf("the denied controller's link under a deny list the checks could not take: %v", err)
	}
	if _, err = f.open(s, teamA, testKey(13)); err == nil || !strings.Contains(err.Error(), "deny list") {
		t.Errorf("a new controller's link under a deny list the checks could not take: %v", err)
	}

	if err = os.RemoveAll(file); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	acts := func(when string) {
		t.Helper()
		if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != teamA {
			t.Errorf("%s: a call on the link the list does not name acts for %q, %v", when, team, teamErr)
		}
		if team, teamErr := s.Team(WithLink(t.Context(), named)); !errors.Is(teamErr, workercheck.ErrLinkClosed) {
			t.Errorf("%s: a call on the link the list names acts for %q, %v", when, team, teamErr)
		}
	}
	acts("once the checks can store the list")
	// The fleet link has not handed the list on with success yet.
	if _, err = f.open(s, teamA, testKey(13)); err == nil || !strings.Contains(err.Error(), "has not said") {
		t.Errorf("a new link before the fleet link handed the list on again: %v", err)
	}

	if err = stop(); err != nil {
		t.Fatal(err)
	}
	f.afterwards(answered)
	applied = f.queue(documents())
	f.serve(s.Options(fleetlink.Options{}), nil)
	applied()
	acts("once the fleet link handed the list on again")
	if _, err = f.open(s, teamA, testKey(13)); err != nil {
		t.Errorf("a new link at the team's own epoch, which the denied controller did not raise: %v", err)
	}
	if _, err = dialed(s, teamA, denied, certificate, f.now, func() {}); !errors.Is(err, workercheck.ErrDenied) {
		t.Errorf("the denied controller's link once the list is in force: %v", err)
	}
}

// A new key the fleet link cannot write is not in force, and the Serve
// that could not write it ends. No link opens until a Serve runs again,
// which takes the key once it can be written; a link opened before goes
// on throughout.
func TestAKeyThatCannotBeWrittenOpensNoLinkUntilItCan(t *testing.T) {
	f := newService(t)
	s := f.started()
	applied := f.queue(f.assigned(teamA))
	stop, _ := f.serve(s.Options(fleetlink.Options{}), nil)
	applied()
	l, err := f.open(s, teamA, testKey(11))
	if err != nil {
		t.Fatal(err)
	}
	if err = stop(); err != nil {
		t.Fatal(err)
	}
	acts := func(when string) {
		t.Helper()
		if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != teamA {
			t.Errorf("%s: a call on the earlier link acts for %q, %v", when, team, teamErr)
		}
	}

	next := testKey(6)
	rotation := documents(string(signed.KeyCertificate), f.keyCertificate(fleet.PurposeIdentity, testCell, 2, next))
	file := filepath.Join(f.dir, "host", "fleet.json")
	var kept []byte
	f.queue(func() fleet.ReportReply {
		// From here on the fleet link's file cannot be replaced.
		var readErr error
		if kept, readErr = os.ReadFile(file); readErr != nil {
			t.Error(readErr)
		}
		if removeErr := os.Remove(file); removeErr != nil {
			t.Error(removeErr)
		}
		if mkdirErr := os.MkdirAll(filepath.Join(file, "in-the-way"), 0o700); mkdirErr != nil {
			t.Error(mkdirErr)
		}
		return rotation()
	})
	_, ended := f.serve(s.Options(fleetlink.Options{}), nil)
	if err = ended(); err == nil {
		t.Fatal("Serve went on with a file it cannot write")
	}
	if _, err = f.openUnder(next, s, teamA, testKey(13)); err == nil {
		t.Error("a link opened under a key that was not written")
	}
	if _, err = f.open(s, teamA, testKey(13)); err == nil {
		t.Error("a link opened under the earlier key after a key could not be written")
	}
	acts("after a key could not be written")

	if err = os.RemoveAll(file); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	applied = f.queue(rotation)
	f.serve(s.Options(fleetlink.Options{}), nil)
	applied()
	acts("once the fleet link serves again")
	if _, err = f.openUnder(next, s, teamA, testKey(13)); err != nil {
		t.Errorf("a link under the key once it was written: %v", err)
	}
}
