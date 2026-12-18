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

	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostprobe"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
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

// serve runs fleetlink.Serve with opts on the bench's machine, where kvm is
// what its self-test finds. stop ends it and gives its error, and ended
// waits until it ended by itself.
func (f *service) serve(opts fleetlink.Options, kvm error) (stop, ended func() error) {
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

func (f *service) linked() *Sessions {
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

// The session path takes its keys and its documents from the fleet link's
// own Serve, and stands only while that Serve runs.
func TestTheSessionPathStandsWhileTheFleetLinkServes(t *testing.T) {
	f := newService(t)
	s := f.linked()
	closed := func(when string, l *workercheck.Link) {
		t.Helper()
		if _, err := f.open(s, teamA, testKey(11)); err == nil {
			t.Errorf("%s: a controller's link opened under no key", when)
		}
		if err := s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "fleet link is not serving") {
			t.Errorf("%s: a VM may start: %v", when, err)
		}
		if team, err := s.Team(WithLink(t.Context(), l)); l != nil && (err == nil || !strings.Contains(err.Error(), "fleet link is not serving")) {
			t.Errorf("%s: a call acts for %q, %v", when, team, err)
		}
	}
	closed("before the fleet link serves", nil)

	applied := f.queue(f.assigned(teamA))
	stop, _ := f.serve(s.Options(fleetlink.Options{}), nil)
	applied()
	l, err := f.open(s, teamA, testKey(11))
	if err != nil {
		t.Fatalf("a link under the fleet link's identity key: %v", err)
	}
	if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != teamA {
		t.Errorf("a call on the link acts for %q, %v", team, teamErr)
	}
	if err = s.MayStart(teamA); err != nil {
		t.Errorf("a VM for the team the fleet link assigned and limited: %v", err)
	}
	if err = s.MayStart(teamB); err == nil {
		t.Error("a VM may start for a team the fleet link did not assign")
	}

	if err = stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	closed("after the fleet link stopped", l)
}

// What the machine's self-test finds is the fleet link's to report. A
// machine it refuses still takes its documents, and the calls of a team
// that has a VM here still reach it.
func TestAMachineItsSelfTestRefusesStillTakesItsDocuments(t *testing.T) {
	f := newService(t)
	s := f.linked()
	applied := f.queue(f.assigned(teamA))
	f.serve(s.Options(fleetlink.Options{}), errors.New("no /dev/kvm"))
	if r := applied(); r.State != fleet.StateRefused || r.Reason != fleet.ReasonKVM {
		t.Errorf("the machine reported %s, %q", r.State, r.Reason)
	}
	l, err := f.open(s, teamA, testKey(11))
	if err != nil {
		t.Fatal(err)
	}
	if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != teamA {
		t.Errorf("a call on the link acts for %q, %v", team, teamErr)
	}
}

// The fleet link writes a deny list before it hands it on, so after a
// restart the checks may hold an older one. No call names a team until
// they took the one the link holds.
func TestNoCallNamesATeamBeforeTheStoredDenyListIsInForce(t *testing.T) {
	f := newService(t)
	first := f.linked()
	applied := f.queue(f.assigned(teamA, teamB))
	stop, _ := f.serve(first.Options(fleetlink.Options{}), nil)
	applied()
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	// A list reaches the fleet link's file and not the checks.
	denied := testKey(11)
	list := checktest.Sign(f.identity, signed.DenyList, fleet.DenyList{
		Version: 1, Operator: testOperator, CellID: testCell, Seq: 1, IssuedAt: signed.At(f.now),
		Controllers: []string{encodeKey(denied.Public().(ed25519.PublicKey))}, Workers: []string{}, Teams: []string{},
	})
	applied = f.queue(documents(string(signed.DenyList), list))
	stop, _ = f.serve(fleetlink.Options{}, nil)
	applied()
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	s := f.linked()
	opts := s.Options(fleetlink.Options{})
	take, handing, release := opts.ApplyDenyList, make(chan struct{}), make(chan struct{})
	opts.ApplyDenyList = func(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error {
		handing <- struct{}{}
		<-release
		return take(ctx, operator, cellID, kind, envelope, keys, now)
	}
	applied = f.queue(documents())
	f.serve(opts, nil)
	<-handing
	// The keys are in force and the checks hold no list yet.
	l, err := f.open(s, teamA, denied)
	if err != nil {
		t.Fatalf("the denied controller's link under the checks' older list: %v", err)
	}
	if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr == nil || !strings.Contains(teamErr.Error(), "deny list") {
		t.Errorf("before the stored deny list is in force a call acts for %q, %v", team, teamErr)
	}
	if err = s.MayStart(teamA); err == nil || !strings.Contains(err.Error(), "deny list") {
		t.Errorf("before the stored deny list is in force a VM may start: %v", err)
	}
	close(release)
	applied()
	if team, teamErr := s.Team(WithLink(t.Context(), l)); !errors.Is(teamErr, workercheck.ErrLinkClosed) {
		t.Errorf("the denied controller's call acts for %q, %v", team, teamErr)
	}
	if _, err = f.open(s, teamA, denied); !errors.Is(err, workercheck.ErrDenied) {
		t.Errorf("the denied controller's next link: %v", err)
	}
	other, err := f.open(s, teamB, testKey(12))
	if err != nil {
		t.Fatal(err)
	}
	if team, teamErr := s.Team(WithLink(t.Context(), other)); teamErr != nil || team != teamB {
		t.Errorf("another controller's call acts for %q, %v", team, teamErr)
	}
	if err = s.MayStart(teamB); err != nil {
		t.Errorf("a VM once the stored deny list is in force: %v", err)
	}
}

// A new key the fleet link cannot write is not in force, and the Serve
// that could not write it ends: the session path is closed until a Serve
// runs again, and takes the key once it can be written.
func TestAKeyThatCannotBeWrittenClosesTheSessionPathUntilItCan(t *testing.T) {
	f := newService(t)
	s := f.linked()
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
	if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr == nil || !strings.Contains(teamErr.Error(), "fleet link is not serving") {
		t.Errorf("after the key could not be written a call acts for %q, %v", team, teamErr)
	}

	if err = os.RemoveAll(file); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	applied = f.queue(rotation)
	f.serve(s.Options(fleetlink.Options{}), nil)
	applied()
	if team, teamErr := s.Team(WithLink(t.Context(), l)); teamErr != nil || team != teamA {
		t.Errorf("once the fleet link serves again a call on the earlier link acts for %q, %v", team, teamErr)
	}
	if _, err = f.openUnder(next, s, teamA, testKey(13)); err != nil {
		t.Errorf("a link under the key once it was written: %v", err)
	}
}
