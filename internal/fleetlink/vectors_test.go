package fleetlink

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// vectors is testdata/fleet-v1/vectors.json: one of each message and signed
// document of the fleet link, made from fixed test keys at a fixed time, so
// that a fleet service can check its own encoding against this one.
type vectors struct {
	Note       string            `json:"note"`
	Time       Time              `json:"time"`
	Seeds      map[string]string `json:"seeds"`
	PublicKeys map[string]string `json:"public_keys"`
	Contexts   map[string]string `json:"contexts"`
	Messages   map[string]string `json:"messages"`
	Documents  map[string]string `json:"documents"`
}

func buildVectors(t *testing.T) vectors {
	t.Helper()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	keys := map[string]ed25519.PrivateKey{"root": testKey(1), "identity": testKey(2), "placement": testKey(3), "worker": testKey(7)}
	v := vectors{
		Note: "Test keys from fixed seeds. Never use them outside tests.", Time: At(at),
		Seeds: map[string]string{}, PublicKeys: map[string]string{}, Contexts: map[string]string{}, Messages: map[string]string{}, Documents: map[string]string{},
	}
	for name, key := range keys {
		v.Seeds[name], v.PublicKeys[name] = hex.EncodeToString(key.Seed()), pub(key)
	}
	for _, kind := range []string{KindKeyCertificate, KindFloor, KindMachineCertificate, KindMachineOrder, KindWorkerJoin, KindWorkerReport} {
		v.Contexts[kind] = hex.EncodeToString(signContext(kind))
	}
	doc := func(name string, key ed25519.PrivateKey, kind string, payload any) string {
		token := mustSign(t, key, kind, payload)
		v.Documents[name] = token
		return token
	}
	message := func(name string, body any) {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		v.Messages[name] = string(b)
	}
	identity := doc("key_certificate_identity", keys["root"], KindKeyCertificate, KeyCertificate{Version: 1, Operator: testOperator, Purpose: PurposeIdentity,
		CellID: testCell, Seq: 1, PublicKey: pub(keys["identity"]), IssuedAt: At(at), NotAfter: At(at.Add(90 * 24 * time.Hour))})
	placement := doc("key_certificate_placement", keys["root"], KindKeyCertificate, KeyCertificate{Version: 1, Operator: testOperator, Purpose: PurposePlacement,
		CellID: testCell, Seq: 1, PublicKey: pub(keys["placement"]), IssuedAt: At(at), NotAfter: At(at.Add(90 * 24 * time.Hour))})
	doc("floor_placement", keys["root"], KindFloor, Floor{Version: 1, Operator: testOperator, Purpose: PurposePlacement, CellID: testCell, MinSeq: 2})
	certificate := doc("machine_certificate", keys["identity"], KindMachineCertificate, MachineCertificate{Version: 1, Operator: testOperator, CellID: testCell,
		WorkerID: testWorker, PublicKey: pub(keys["worker"]), Classes: []string{}, IssuedAt: At(at), NotAfter: At(at.Add(24 * time.Hour))})
	order := doc("machine_order_drain", keys["placement"], KindMachineOrder, MachineOrder{Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker,
		OrderID: "order-test-1", Action: ActionDrain, IssuedAt: At(at), NotAfter: At(at.Add(time.Minute)), Deadline: At(at.Add(4 * time.Hour))})
	settings := Settings{Profile: "shared", Targets: []string{"10.0.0.5:2222"}, MaxRTTMicros: 3000, BuildSHA256: testBuild,
		MinMicrocode: map[string]uint32{"GenuineIntel-6-143-8": 0x2b000603}}
	enc := base64.RawURLEncoding.EncodeToString
	proof := func(name string, credential []byte) string {
		sum := sha256.Sum256(credential)
		return doc(name, keys["worker"], KindWorkerJoin, WorkerJoin{Version: Version, PublicKey: pub(keys["worker"]), CredentialSHA256: hex.EncodeToString(sum[:]), IssuedAt: At(at)})
	}
	document := []byte(`{"instanceId":"i-0123456789abcdef0"}`)
	message("join_request_token", JoinRequest{Version: Version, PublicKey: pub(keys["worker"]), Token: "token-for-tests", Proof: proof("worker_join_token", []byte("token-for-tests"))})
	message("join_request_identity", JoinRequest{Version: Version, PublicKey: pub(keys["worker"]), IdentityDocument: enc(document),
		IdentitySignature: enc([]byte("signature-for-tests")), Proof: proof("worker_join_identity", document)})
	message("join_reply", JoinReply{WorkerID: testWorker, OperatorAnchor: pub(keys["root"]), KeyCertificates: []string{identity, placement}, MachineCertificate: certificate, Settings: settings})
	for name, report := range map[string]Report{
		"worker_report_testing": {Version: Version, WorkerID: testWorker, MachineCertificate: certificate, Seq: 1, IssuedAt: At(at), State: StateTesting, Cores: 96,
			MemoryBytes: 768 << 30, DiskBytes: 2 << 40, BuildSHA256: testBuild},
		"worker_report_ready": {Version: Version, WorkerID: testWorker, MachineCertificate: certificate, Seq: 2, IssuedAt: At(at), State: StateReady, Cores: 96,
			MemoryBytes: 768 << 30, DiskBytes: 2 << 40, MaxRTTMicros: 2900, BuildSHA256: testBuild, AckSeq: 1},
		"worker_report_refused": {Version: Version, WorkerID: testWorker, MachineCertificate: certificate, Seq: 2, IssuedAt: At(at), State: StateRefused, Reason: ReasonControllerRTT, Cores: 96,
			MemoryBytes: 768 << 30, DiskBytes: 2 << 40, MaxRTTMicros: 11000, BuildSHA256: testBuild, AckSeq: 1},
		"worker_report_draining": {Version: Version, WorkerID: testWorker, MachineCertificate: certificate, Seq: 3, IssuedAt: At(at), State: StateDraining, Reason: ReasonSessionsActive, Cores: 96,
			MemoryBytes: 768 << 30, DiskBytes: 2 << 40, MaxRTTMicros: 2900, BuildSHA256: testBuild, VMs: 2, OrderID: "order-test-1", AckSeq: 2},
	} {
		doc(name, keys["worker"], KindWorkerReport, report)
	}
	message("report_request", ReportRequest{WorkerID: testWorker, Report: v.Documents["worker_report_ready"]})
	message("report_reply", ReportReply{Orders: []string{order}, Documents: []Document{{Kind: KindKeyCertificate, Envelope: placement}}, MachineCertificate: certificate})
	message("error_denied", ErrorBody{Error: "denied", Reason: "this worker's certificate was denied"})
	return v
}

const vectorsPath = "testdata/fleet-v1/vectors.json"

func TestVectorsMatchTheCommittedFile(t *testing.T) {
	got, err := json.MarshalIndent(buildVectors(t), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(append(got, '\n')) != string(want) {
		t.Errorf("%s no longer matches what this build writes: a change to a payload, a context or the encoding changes the protocol.\nThis build writes:\n%s", vectorsPath, got)
	}
}

// TestCommittedVectorsVerify reads the committed file alone, as another
// implementation would.
func TestCommittedVectorsVerify(t *testing.T) {
	raw, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	worker, err := decodeKey(v.PublicKeys["worker"])
	if err != nil {
		t.Fatal(err)
	}
	now := v.Time.Add(time.Second)
	tr := trust{Anchor: v.PublicKeys["root"]}
	for _, name := range []string{"key_certificate_identity", "key_certificate_placement"} {
		if err := tr.addKeyCertificate(v.Documents[name]); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	cert, err := tr.machineCertificate(v.Documents["machine_certificate"], worker, testWorker, now)
	if err != nil {
		t.Fatal(err)
	}
	tr.Operator, tr.CellID = cert.Operator, cert.CellID
	if _, err := tr.drainOrder(v.Documents["machine_order_drain"], testWorker, now); err != nil {
		t.Error(err)
	}
	for name, state := range map[string]string{"worker_report_ready": StateReady, "worker_report_refused": StateRefused} {
		var r Report
		if err := open(worker, KindWorkerReport, v.Documents[name], &r); err != nil || r.State != state || r.MachineCertificate != v.Documents["machine_certificate"] {
			t.Errorf("%s: %+v, %v", name, r, err)
		}
	}
	if _, err := tr.machineCertificate(v.Documents["machine_certificate"], worker, testWorker, v.Time.Add(24*time.Hour+31*time.Second)); err == nil {
		t.Error("the machine certificate was accepted 31 s after it expired")
	}
	if _, err := tr.drainOrder(v.Documents["machine_order_drain"], testWorker, v.Time.Add(-31*time.Second)); err == nil {
		t.Error("the order was accepted 31 s before it was issued")
	}
	if err := tr.addFloor(v.Documents["floor_placement"]); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.drainOrder(v.Documents["machine_order_drain"], testWorker, now); err == nil {
		t.Error("the order was accepted from a key below the floor")
	}
}
