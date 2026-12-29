package fleetlink

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostprobe"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// Test keys, from fixed seeds: never used outside tests.
func testKey(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

const (
	testOperator = "example-operator"
	testCell     = "cell-test-1"
	testWorker   = "worker-test-1"
	testBuild    = "1111111111111111111111111111111111111111111111111111111111111111"
)

// fakeFleet is a fleet service as the worker side needs one: it signs with
// test keys, checks each report as a service must and answers what a test
// tells it to.
type fakeFleet struct {
	t                         *testing.T
	root, identity, placement ed25519.PrivateKey
	srv                       *httptest.Server
	settings                  fleet.Settings

	mu        sync.Mutex
	joins     []fleet.JoinRequest
	rawJoins  [][]byte
	worker    ed25519.PublicKey
	reports   []fleet.Report
	lastSeq   uint64
	joinReply func(*fleet.JoinReply)
	// dropJoins is how many joins the service takes without its answer
	// reaching the worker.
	dropJoins int
	// cutJoins are the statuses the service answers the next joins with,
	// each with a body that ends before its declared length.
	cutJoins []int
	// answer is what the service answers a report with. Status 0 is no
	// answer at all, and a cutShort body one that ends before its declared
	// length.
	answer func(fleet.Report) (int, any)
}

type cutShort struct{}

// whole is a body the service sends as it is, with its length declared.
type whole []byte

// stalled is a body the service starts and does not go on with until
// release is closed: the status has arrived by then.
type stalled struct{ release <-chan struct{} }

func testFleet(t *testing.T) *fakeFleet {
	t.Helper()
	return &fakeFleet{t: t, root: testKey(1), identity: testKey(2), placement: testKey(3),
		settings: fleet.Settings{Profile: "own", Targets: []string{"controller.test:2222"}, MaxRTTMicros: 3000, BuildSHA256: testBuild}}
}

func newFakeFleet(t *testing.T) *fakeFleet {
	t.Helper()
	f := testFleet(t)
	mux := http.NewServeMux()
	mux.HandleFunc(fleet.JoinPath, f.join)
	mux.HandleFunc(fleet.ReportPath, f.report)
	f.srv = httptest.NewTLSServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeFleet) endpoint() Endpoint {
	sum := sha256.Sum256(f.srv.Certificate().RawSubjectPublicKeyInfo)
	return Endpoint{URL: f.srv.URL, Pin: pinPrefix + base64.RawURLEncoding.EncodeToString(sum[:])}
}

func mustSign(t *testing.T, key ed25519.PrivateKey, kind signed.Kind, v any) string {
	t.Helper()
	token, err := seal(key, kind, v)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func pub(key ed25519.PrivateKey) string { return encodeKey(key.Public().(ed25519.PublicKey)) }

func (f *fakeFleet) keyCertificate(purpose string, seq uint64, key ed25519.PrivateKey) string {
	now := time.Now()
	return mustSign(f.t, f.root, signed.KeyCertificate, fleet.KeyCertificate{Version: 1, Operator: testOperator, Purpose: purpose, CellID: testCell,
		Seq: seq, PublicKey: pub(key), IssuedAt: signed.At(now.Add(-time.Hour)), NotAfter: signed.At(now.Add(90 * 24 * time.Hour))})
}

func (f *fakeFleet) machineCertificate(worker string, edit func(*fleet.MachineCertificate)) string {
	now := time.Now()
	c := fleet.MachineCertificate{Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, PublicKey: worker,
		Classes: []string{}, IssuedAt: signed.At(now.Add(-time.Minute)), NotAfter: signed.At(now.Add(24 * time.Hour))}
	if edit != nil {
		edit(&c)
	}
	return mustSign(f.t, f.identity, signed.MachineCertificate, c)
}

func (f *fakeFleet) drainOrder(key ed25519.PrivateKey, id string, edit func(*fleet.MachineOrder)) string {
	now := time.Now()
	o := fleet.MachineOrder{Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, OrderID: id, Action: fleet.ActionDrain,
		IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(time.Minute)), Deadline: signed.At(now.Add(4 * time.Hour))}
	if edit != nil {
		edit(&o)
	}
	return mustSign(f.t, key, signed.MachineOrder, o)
}

func (f *fakeFleet) removeTeamOrder(edit func(*fleet.RemoveTeamOrder)) string {
	now := time.Now()
	o := fleet.RemoveTeamOrder{Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, OrderID: "remove-1", Action: fleet.ActionRemoveTeam,
		TeamID: "tabcdefghijkl", Epoch: 3, WithdrawalSeq: 17, IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(10 * time.Minute))}
	if edit != nil {
		edit(&o)
	}
	return mustSign(f.t, f.placement, signed.MachineOrder, o)
}

func selfSigned(t *testing.T) (der []byte, key *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err = x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der, key
}

// ownKeyServer is a TLS server with a key of its own, which presents
// also after its own certificate: every server of httptest.NewTLSServer
// presents the same one.
func ownKeyServer(t *testing.T, h http.Handler, also ...[]byte) *httptest.Server {
	t.Helper()
	der, key := selfSigned(t)
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: append([][]byte{der}, also...), PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func fail(w http.ResponseWriter, status int, code, reason string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(fleet.ErrorBody{Error: code, Reason: reason})
}

func (f *fakeFleet) join(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var req fleet.JoinRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		fail(w, http.StatusBadRequest, "malformed", "the join is not JSON")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.joins, f.rawJoins = append(f.joins, req), append(f.rawJoins, raw)
	if req.Token == "refused-token" {
		fail(w, http.StatusForbidden, "denied", "this token was used")
		return
	}
	key, err := decodeKey(req.PublicKey)
	if err != nil {
		fail(w, http.StatusBadRequest, "malformed", "no public key")
		return
	}
	credential := sha256.Sum256([]byte(req.Token))
	if req.Token == "" {
		document, _ := base64.RawURLEncoding.DecodeString(req.IdentityDocument)
		credential = sha256.Sum256(document)
	}
	var proof fleet.WorkerJoin
	if err := open(key, signed.WorkerJoin, req.Proof, &proof); err != nil || req.Version != fleet.Version || proof.Version != fleet.Version || proof.PublicKey != req.PublicKey ||
		proof.CredentialSHA256 != hex.EncodeToString(credential[:]) || time.Since(proof.IssuedAt.Time).Abs() > signed.ClockTolerance {
		f.t.Errorf("a join's proof did not verify: %+v, %v", proof, err)
		fail(w, http.StatusForbidden, "denied", "bad proof")
		return
	}
	f.worker = key
	if len(f.cutJoins) > 0 {
		// The status and the start of a body that says it is longer.
		status := f.cutJoins[0]
		f.cutJoins = f.cutJoins[1:]
		conn, _, hijackErr := w.(http.Hijacker).Hijack()
		if hijackErr != nil {
			f.t.Error(hijackErr)
			return
		}
		_, _ = conn.Write([]byte("HTTP/1.1 " + strconv.Itoa(status) + " " + http.StatusText(status) +
			"\r\nContent-Type: application/json\r\nContent-Length: 200\r\n\r\n{\"error\":\"den"))
		_ = conn.Close()
		return
	}
	if f.dropJoins > 0 {
		// The service took the join; its answer is lost on the way.
		f.dropJoins--
		conn, _, hijackErr := w.(http.Hijacker).Hijack()
		if hijackErr != nil {
			f.t.Error(hijackErr)
			return
		}
		_ = conn.Close()
		return
	}
	reply := fleet.JoinReply{WorkerID: testWorker, OperatorAnchor: pub(f.root),
		KeyCertificates:    []string{f.keyCertificate(fleet.PurposeIdentity, 1, f.identity), f.keyCertificate(fleet.PurposePlacement, 1, f.placement)},
		MachineCertificate: f.machineCertificate(req.PublicKey, nil), Settings: f.settings}
	if f.joinReply != nil {
		f.joinReply(&reply)
	}
	_ = json.NewEncoder(w).Encode(reply)
}

// report checks a report as the service does: the key is chosen by the
// outer worker id, the signature checked before the payload is read, and
// the sequence must grow.
func (f *fakeFleet) report(w http.ResponseWriter, r *http.Request) {
	var req fleet.ReportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "malformed", "the report is not JSON")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var rep fleet.Report
	if req.WorkerID != testWorker || f.worker == nil {
		fail(w, http.StatusForbidden, "denied", "unknown worker")
		return
	}
	if err := open(f.worker, signed.WorkerReport, req.Report, &rep); err != nil {
		f.t.Errorf("a report did not verify: %v", err)
		fail(w, http.StatusForbidden, "denied", "bad signature")
		return
	}
	if rep.WorkerID != req.WorkerID || rep.Seq <= f.lastSeq {
		fail(w, http.StatusConflict, "conflict", "replayed sequence")
		return
	}
	if d := time.Since(rep.IssuedAt.Time); d > signed.ClockTolerance || d < -signed.ClockTolerance {
		fail(w, http.StatusConflict, "conflict", "issued too long ago")
		return
	}
	f.lastSeq = rep.Seq
	f.reports = append(f.reports, rep)
	status, body := http.StatusOK, any(fleet.ReportReply{})
	if f.answer != nil {
		status, body = f.answer(rep)
	}
	if stall, ok := body.(stalled); ok {
		w.Header().Set("Content-Length", "200")
		w.WriteHeader(status)
		w.(http.Flusher).Flush()
		f.mu.Unlock()
		select {
		case <-stall.release:
		case <-r.Context().Done():
		}
		f.mu.Lock()
		return
	}
	if _, cut := body.(cutShort); cut || status == 0 {
		conn, _, hijackErr := w.(http.Hijacker).Hijack()
		if hijackErr != nil {
			f.t.Error(hijackErr)
			return
		}
		if cut {
			_, _ = conn.Write([]byte("HTTP/1.1 " + strconv.Itoa(status) + " " + http.StatusText(status) +
				"\r\nContent-Type: application/json\r\nContent-Length: 200\r\n\r\n{\"error\":\"den"))
		}
		_ = conn.Close()
		return
	}
	if raw, ok := body.(whole); ok {
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		w.WriteHeader(status)
		_, _ = w.Write(raw)
		return
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (f *fakeFleet) seen() []fleet.Report {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fleet.Report(nil), f.reports...)
}

func (f *fakeFleet) answerWith(fn func(fleet.Report) (int, any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = fn
}

// testMachine passes every check and is rtt away from every target.
func testMachine(t *testing.T, dataDir string, rtt time.Duration) Machine {
	t.Helper()
	return Machine{
		DataDir: dataDir, Host: hostprobe.Host{Root: t.TempDir()},
		KVM:   func() error { return nil },
		Clock: func() error { return nil },
		Build: func() (string, error) { return testBuild, nil },
		Dial:  func(context.Context, string) (time.Duration, error) { return rtt, nil },
	}
}

// sharedHost is a machine whose settings pass the shared profile's checks,
// and holds f's workers to that profile.
func sharedHost(t *testing.T, f *fakeFleet) hostprobe.Host {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{
		"sys/devices/system/cpu/smt/active": "0\n",
		"proc/swaps":                        "Filename Type Size Used Priority\n",
		"proc/cmdline":                      "root=/dev/mapper/data ro\n",
		"proc/cpuinfo":                      "processor: 0\nvendor_id: GenuineIntel\ncpu family: 6\nmodel: 143\nstepping: 8\nmicrocode: 0x10\n",
		"sys/dev/block/253:0/dm/uuid":       "CRYPT-LUKS2-0123456789abcdef-data\n",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f.settings.Profile = "shared"
	f.settings.MinMicrocode = map[string]uint32{hostprobe.CPUKey("GenuineIntel", 6, 143, 8): 0x10}
	return hostprobe.Host{Root: root, Device: func(string) (string, error) { return "253:0", nil }}
}

func joinTest(t *testing.T, f *fakeFleet) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := Join(context.Background(), dir, f.endpoint(), Credential{Token: "token-for-tests"}, time.Now()); err != nil {
		t.Fatalf("Join: %v", err)
	}
	return dir
}
