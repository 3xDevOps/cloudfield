package fleetlink

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

const otherBuild = "2222222222222222222222222222222222222222222222222222222222222222"

// linkDialer stands in for a host's link: it reaches the fake fleet and
// counts the connections.
type linkDialer struct {
	to    string
	dials atomic.Int32
	err   error
}

func (d *linkDialer) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	d.dials.Add(1)
	if d.err != nil {
		return nil, d.err
	}
	return new(net.Dialer).DialContext(ctx, "tcp", d.to)
}

// serverFleet is a fake fleet that shows a certificate of the server's own
// host key, and a data directory of a host that joined that server.
func serverFleet(t *testing.T) (f *fakeFleet, serverKey ed25519.PrivateKey, dir string, link *linkDialer) {
	t.Helper()
	f, serverKey = testFleet(t), testKey(20)
	f.settings = fleet.Settings{Profile: "own", BuildSHA256: testBuild, Release: "v1.2.3"}
	mux := http.NewServeMux()
	mux.HandleFunc(fleet.JoinPath, f.join)
	mux.HandleFunc(fleet.ReportPath, f.report)
	f.srv = httptest.NewUnstartedServer(mux)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, serverKey.Public(), serverKey)
	if err != nil {
		t.Fatal(err)
	}
	f.srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: serverKey}}}
	f.srv.StartTLS()
	t.Cleanup(f.srv.Close)
	dir = t.TempDir()
	if err = writeJSON(hostlink.LinkPath(dir), hostlink.Link{Primary: "server.example:2222", ServerID: "sid", HostID: testWorker}); err != nil {
		t.Fatal(err)
	}
	return f, serverKey, dir, &linkDialer{to: f.srv.Listener.Addr().String()}
}

// A host enrols over its link alone, at a server it knows by the host key
// that server proved, and a second enrolment is the first.
func TestAHostEnrolsOverItsLink(t *testing.T) {
	f, key, dir, link := serverFleet(t)
	enrol := func(server ed25519.PrivateKey) (*Joined, error) {
		return Enrol(t.Context(), dir, "server.example:2222", server.Public().(ed25519.PublicKey), link, time.Now())
	}
	if _, err := enrol(testKey(21)); !errors.Is(err, errWrongKey) {
		t.Fatalf("enrolment at a server with another host key = %v, want the pin's refusal", err)
	}
	joined, err := enrol(key)
	if err != nil {
		t.Fatal(err)
	}
	if joined.URL != "https://server.example:2222" || joined.WorkerID != testWorker || !joined.OfServer || link.dials.Load() == 0 {
		t.Errorf("enrolled as %+v after %d dials of the link", joined, link.dials.Load())
	}
	if _, err = enrol(key); err != nil || len(f.joins) != 1 {
		t.Errorf("a second enrolment = %v, with %d joins at the server; want the first kept", err, len(f.joins))
	}
}

func TestAnEnrolmentIsRefusedForAnotherHostOrProfile(t *testing.T) {
	for name, edit := range map[string]func(*fleet.JoinReply){
		"names another profile": func(r *fleet.JoinReply) { r.Settings.Profile = "shared" },
		"is of another host":    func(r *fleet.JoinReply) { r.WorkerID = "host-other" },
	} {
		f, key, dir, link := serverFleet(t)
		f.joinReply = edit
		if _, err := Enrol(t.Context(), dir, "server.example:2222", key.Public().(ed25519.PublicKey), link, time.Now()); err == nil {
			t.Errorf("an enrolment that %s was taken", name)
		}
		if _, err := ReadJoined(dir); !errors.Is(err, ErrNotJoined) {
			t.Errorf("an enrolment that %s left %v", name, err)
		}
	}
}

// A server that serves no fleet is told at once, not after joinBudget.
func TestAServerWithNoFleetIsNotAskedAgain(t *testing.T) {
	_, key, dir, link := serverFleet(t)
	link.err = hostlink.ErrNoFleet
	_, err := Enrol(t.Context(), dir, "server.example:2222", key.Public().(ed25519.PublicKey), link, time.Now())
	if !errors.Is(err, hostlink.ErrNoFleet) || link.dials.Load() != 1 {
		t.Fatalf("enrolment = %v after %d dials, want ErrNoFleet after one", err, link.dials.Load())
	}
}

// A machine under the own profile is ready with no target to measure, takes
// the build a reply names after the join, and is refused until it runs it.
func TestAHostFollowsTheSettingsOfAReply(t *testing.T) {
	f, key, dir, link := serverFleet(t)
	if _, err := Enrol(t.Context(), dir, "server.example:2222", key.Public().(ed25519.PublicKey), link, time.Now()); err != nil {
		t.Fatal(err)
	}
	shortIntervals(t)
	next := fleet.Settings{Profile: "own", BuildSHA256: otherBuild, Release: "v1.2.4"}
	f.answerWith(func(r fleet.Report) (int, any) {
		if r.State != fleet.StateReady {
			return http.StatusOK, fleet.ReportReply{}
		}
		return http.StatusOK, fleet.ReportReply{Settings: &next}
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, dir, Options{
			Machine: testMachine(t, dir, 200*time.Millisecond), Dialer: link,
			VMs:      func(context.Context) (int, error) { return 0, nil },
			Capacity: func() (int, uint64, uint64) { return 1, 1, 1 },
		})
	}()
	waitReport(t, f, "a ready report", func(r fleet.Report) bool { return r.State == fleet.StateReady })
	waitReport(t, f, "a report refused for the new build", func(r fleet.Report) bool {
		return r.State == fleet.StateRefused && r.Reason == fleet.ReasonBuild
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if j, err := ReadJoined(dir); err != nil || j.Settings.Release != "v1.2.4" || j.Settings.BuildSHA256 != otherBuild {
		t.Errorf("the machine kept the settings %+v, %v", j.Settings, err)
	}
}

func TestAnInternetRoundTripPassesUnderTheOwnProfileAlone(t *testing.T) {
	m := testMachine(t, t.TempDir(), 180*time.Millisecond)
	for profile, passes := range map[string]bool{"own": true, "shared": false, "control": false, "lenient": false, "": false} {
		s := fleet.Settings{Profile: profile, Targets: []string{"server.example:2222"}}
		if _, failure := m.RoundTrip(t.Context(), s); passes != (failure == nil) {
			t.Errorf("profile %q at 180 ms: %+v, want passed %v", profile, failure, passes)
		}
		s.Targets = nil
		if _, failure := m.RoundTrip(t.Context(), s); passes != (failure == nil) {
			t.Errorf("profile %q with no target: %+v, want passed %v", profile, failure, passes)
		}
	}
}

// Settings in a reply change nothing on a machine of any other profile, and
// move none to another profile.
func TestSettingsInAReplyAreRefusedOutsideTheOwnProfile(t *testing.T) {
	for _, c := range []struct{ held, sent string }{{"shared", "own"}, {"shared", "shared"}, {"control", "own"}, {"lenient", "own"}, {"own", "shared"}, {"own", ""}} {
		j := &Joined{Settings: fleet.Settings{Profile: c.held, BuildSHA256: testBuild}}
		w := &worker{dataDir: t.TempDir(), joined: j}
		_, err := w.apply(t.Context(), fleet.ReportReply{Settings: &fleet.Settings{Profile: c.sent, BuildSHA256: otherBuild}}, time.Now())
		if err == nil || !strings.Contains(err.Error(), "the reply holds settings") || j.Settings.Profile != c.held || j.Settings.BuildSHA256 != testBuild {
			t.Errorf("a %s machine sent settings of %q = %v, and holds %+v", c.held, c.sent, err, j.Settings)
		}
	}
}
