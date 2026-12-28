package fleetv1

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

const (
	testOperator = "example-operator"
	testCell     = "cell-test-1"
	testWorker   = "worker-test-1"
	testBuild    = "1111111111111111111111111111111111111111111111111111111111111111"
)

func testKey(seed byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
}

func pub(key ed25519.PrivateKey) string {
	return base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
}

// vectors is testdata/vectors.json: one of each message and signed
// document of the fleet link, made from fixed test keys at a fixed time, so
// that a fleet service can check its own encoding against this one.
type vectors struct {
	Note       string            `json:"note"`
	Time       signed.Time       `json:"time"`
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
		Note: "Test keys from fixed seeds. Never use them outside tests.", Time: signed.At(at),
		Seeds: map[string]string{}, PublicKeys: map[string]string{}, Contexts: map[string]string{}, Messages: map[string]string{}, Documents: map[string]string{},
	}
	for name, key := range keys {
		v.Seeds[name], v.PublicKeys[name] = hex.EncodeToString(key.Seed()), pub(key)
	}
	for _, kind := range []signed.Kind{signed.KeyCertificate, signed.Floor, signed.MachineCertificate, signed.MachineOrder, signed.DenyList, signed.WorkerJoin, signed.WorkerReport} {
		v.Contexts[string(kind)] = hex.EncodeToString([]byte("cloudfield-" + string(kind) + "-v1\x00"))
	}
	doc := func(name string, key ed25519.PrivateKey, kind signed.Kind, payload any) string {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		token, err := signed.Seal(key, kind, b)
		if err != nil {
			t.Fatal(err)
		}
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
	identity := doc("key_certificate_identity", keys["root"], signed.KeyCertificate, KeyCertificate{Version: 1, Operator: testOperator, Purpose: PurposeIdentity,
		CellID: testCell, Seq: 1, PublicKey: pub(keys["identity"]), IssuedAt: signed.At(at), NotAfter: signed.At(at.Add(90 * 24 * time.Hour))})
	placement := doc("key_certificate_placement", keys["root"], signed.KeyCertificate, KeyCertificate{Version: 1, Operator: testOperator, Purpose: PurposePlacement,
		CellID: testCell, Seq: 1, PublicKey: pub(keys["placement"]), IssuedAt: signed.At(at), NotAfter: signed.At(at.Add(90 * 24 * time.Hour))})
	doc("floor_placement", keys["root"], signed.Floor, Floor{Version: 1, Operator: testOperator, Purpose: PurposePlacement, CellID: testCell, MinSeq: 2})
	certificate := doc("machine_certificate", keys["identity"], signed.MachineCertificate, MachineCertificate{Version: 1, Operator: testOperator, CellID: testCell,
		WorkerID: testWorker, PublicKey: pub(keys["worker"]), Classes: []string{}, IssuedAt: signed.At(at), NotAfter: signed.At(at.Add(24 * time.Hour))})
	order := doc("machine_order_drain", keys["placement"], signed.MachineOrder, MachineOrder{Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker,
		OrderID: "order-test-1", Action: ActionDrain, IssuedAt: signed.At(at), NotAfter: signed.At(at.Add(time.Minute)), Deadline: signed.At(at.Add(4 * time.Hour))})
	doc("deny_list", keys["identity"], signed.DenyList, DenyList{Version: 1, Operator: testOperator, CellID: testCell, Seq: 1, IssuedAt: signed.At(at),
		Controllers: []string{}, Workers: []string{testWorker}, Teams: []string{}})
	doc("machine_order_remove_team", keys["placement"], signed.MachineOrder, RemoveTeamOrder{Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker,
		OrderID: "order-test-2", Action: ActionRemoveTeam, TeamID: "tabcdefghijkl", Epoch: 3, WithdrawalSeq: 17, IssuedAt: signed.At(at), NotAfter: signed.At(at.Add(10 * time.Minute))})
	settings := Settings{Profile: "shared", Targets: []string{"10.0.0.5:2222"}, MaxRTTMicros: 3000, BuildSHA256: testBuild,
		MinMicrocode: map[string]uint32{"GenuineIntel-6-143-8": 0x2b000603}}
	enc := base64.RawURLEncoding.EncodeToString
	proof := func(name string, credential []byte) string {
		sum := sha256.Sum256(credential)
		return doc(name, keys["worker"], signed.WorkerJoin, WorkerJoin{Version: Version, PublicKey: pub(keys["worker"]), CredentialSHA256: hex.EncodeToString(sum[:]), IssuedAt: signed.At(at)})
	}
	document := []byte(`{"instanceId":"i-0123456789abcdef0"}`)
	message("join_request_token", JoinRequest{Version: Version, PublicKey: pub(keys["worker"]), Token: "token-for-tests", Proof: proof("worker_join_token", []byte("token-for-tests"))})
	message("join_request_identity", JoinRequest{Version: Version, PublicKey: pub(keys["worker"]), IdentityDocument: enc(document),
		IdentitySignature: enc([]byte("signature-for-tests")), Proof: proof("worker_join_identity", document)})
	message("join_reply", JoinReply{WorkerID: testWorker, OperatorAnchor: pub(keys["root"]), KeyCertificates: []string{identity, placement}, MachineCertificate: certificate, Settings: settings})
	for name, report := range map[string]Report{
		"worker_report_testing": {Version: Version, WorkerID: testWorker, MachineCertificate: certificate, Seq: 1, IssuedAt: signed.At(at), State: StateTesting, Cores: 96,
			MemoryBytes: 768 << 30, DiskBytes: 2 << 40, BuildSHA256: testBuild},
		"worker_report_ready": {Version: Version, WorkerID: testWorker, MachineCertificate: certificate, Seq: 2, IssuedAt: signed.At(at), State: StateReady, Cores: 96,
			MemoryBytes: 768 << 30, DiskBytes: 2 << 40, MaxRTTMicros: 2900, BuildSHA256: testBuild, AckSeq: 1},
		"worker_report_refused": {Version: Version, WorkerID: testWorker, MachineCertificate: certificate, Seq: 2, IssuedAt: signed.At(at), State: StateRefused, Reason: ReasonControllerRTT, Cores: 96,
			MemoryBytes: 768 << 30, DiskBytes: 2 << 40, MaxRTTMicros: 11000, BuildSHA256: testBuild, AckSeq: 1},
		"worker_report_draining": {Version: Version, WorkerID: testWorker, MachineCertificate: certificate, Seq: 3, IssuedAt: signed.At(at), State: StateDraining, Reason: ReasonSessionsActive, Cores: 96,
			MemoryBytes: 768 << 30, DiskBytes: 2 << 40, MaxRTTMicros: 2900, BuildSHA256: testBuild, VMs: 2, OrderID: "order-test-1", AckSeq: 2},
		"worker_report_stale_limits": {Version: Version, WorkerID: testWorker, MachineCertificate: certificate, Seq: 4, IssuedAt: signed.At(at), State: StateReady, Cores: 96,
			MemoryBytes: 768 << 30, DiskBytes: 2 << 40, MaxRTTMicros: 2900, BuildSHA256: testBuild, AckSeq: 3, StaleLimits: []string{"tabcdefghijkl", "tzyxwvutsrqpo"}},
		"worker_report_stale_limits_overflow": {Version: Version, WorkerID: testWorker, MachineCertificate: certificate, Seq: 5, IssuedAt: signed.At(at), State: StateReady, Cores: 96,
			MemoryBytes: 768 << 30, DiskBytes: 2 << 40, MaxRTTMicros: 2900, BuildSHA256: testBuild, AckSeq: 4, StaleLimits: []string{"tabcdefghijkl"}, StaleLimitsOverflow: true},
	} {
		doc(name, keys["worker"], signed.WorkerReport, report)
	}
	message("report_request", ReportRequest{WorkerID: testWorker, Report: v.Documents["worker_report_ready"]})
	message("report_reply", ReportReply{Orders: []string{order}, Documents: []Document{{Kind: signed.KeyCertificate, Envelope: placement}}, MachineCertificate: certificate})
	message("error_denied", ErrorBody{Error: "denied", Reason: "this worker's certificate was denied"})
	return v
}

const vectorsPath = "testdata/vectors.json"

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
// implementation would: each document under the key that signs its kind,
// into the payload its kind has.
func TestCommittedVectorsVerify(t *testing.T) {
	raw, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		key  string
		kind signed.Kind
		into any
	}{
		"key_certificate_identity":            {"root", signed.KeyCertificate, &KeyCertificate{}},
		"key_certificate_placement":           {"root", signed.KeyCertificate, &KeyCertificate{}},
		"floor_placement":                     {"root", signed.Floor, &Floor{}},
		"machine_certificate":                 {"identity", signed.MachineCertificate, &MachineCertificate{}},
		"deny_list":                           {"identity", signed.DenyList, &DenyList{}},
		"machine_order_drain":                 {"placement", signed.MachineOrder, &MachineOrder{}},
		"machine_order_remove_team":           {"placement", signed.MachineOrder, &RemoveTeamOrder{}},
		"worker_join_token":                   {"worker", signed.WorkerJoin, &WorkerJoin{}},
		"worker_join_identity":                {"worker", signed.WorkerJoin, &WorkerJoin{}},
		"worker_report_testing":               {"worker", signed.WorkerReport, &Report{}},
		"worker_report_ready":                 {"worker", signed.WorkerReport, &Report{}},
		"worker_report_refused":               {"worker", signed.WorkerReport, &Report{}},
		"worker_report_draining":              {"worker", signed.WorkerReport, &Report{}},
		"worker_report_stale_limits":          {"worker", signed.WorkerReport, &Report{}},
		"worker_report_stale_limits_overflow": {"worker", signed.WorkerReport, &Report{}},
	} {
		key, err := base64.RawURLEncoding.DecodeString(v.PublicKeys[c.key])
		if err != nil {
			t.Fatal(err)
		}
		payload, err := signed.Open(v.Documents[name], c.kind, key)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if err = signed.Decode(payload, c.into); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		delete(v.Documents, name)
	}
	for name := range v.Documents {
		t.Errorf("%s is in the file and not checked here", name)
	}
}

// The two reports with stale limits end as the protocol says: the complete
// one has no overflow member, and the partial one has it, true, right
// after the teams that fitted.
func TestStaleLimitsVectors(t *testing.T) {
	raw, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	key, err := base64.RawURLEncoding.DecodeString(v.PublicKeys["worker"])
	if err != nil {
		t.Fatal(err)
	}
	for name, end := range map[string]string{
		"worker_report_stale_limits":          `"ack_seq":3,"stale_limits":["tabcdefghijkl","tzyxwvutsrqpo"]}`,
		"worker_report_stale_limits_overflow": `"ack_seq":4,"stale_limits":["tabcdefghijkl"],"stale_limits_overflow":true}`,
	} {
		payload, openErr := signed.Open(v.Documents[name], signed.WorkerReport, key)
		if openErr != nil {
			t.Errorf("%s: %v", name, openErr)
			continue
		}
		if !bytes.HasSuffix(payload, []byte(end)) {
			t.Errorf("%s is %s, want it to end %s", name, payload, end)
		}
	}
}
