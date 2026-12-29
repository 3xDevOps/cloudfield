package resourcesv1

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestObservationVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Certificate string `json:"machine_certificate"`
		Subscribe   string `json:"subscribe"`
		Demand      string `json:"demand"`
		Sample      string `json:"sample"`
		Post        string `json:"post"`
	}
	if err = json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	decode := func(b []byte, dst any) {
		t.Helper()
		if decodeErr := signed.Decode(b, dst); decodeErr != nil {
			t.Fatal(decodeErr)
		}
	}
	proof := func(doc string, kind signed.Kind, seed byte, dst any) {
		t.Helper()
		key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
		payload, openErr := signed.Open(doc, kind, key.Public().(ed25519.PublicKey))
		if openErr != nil {
			t.Fatal(openErr)
		}
		decode(payload, dst)
		if again, sealErr := signed.Seal(key, kind, payload); sealErr != nil || again != doc {
			t.Fatalf("%s: signed bytes differ: %v", kind, sealErr)
		}
	}
	digest := func(b []byte) string {
		hash := sha256.Sum256(b)
		return hex.EncodeToString(hash[:])
	}
	var cert fleet.MachineCertificate
	proof(vectors.Certificate, signed.MachineCertificate, 2, &cert)
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	if cert.PublicKey != base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) {
		t.Fatal("certificate does not name the signing key")
	}

	var sub SubscribeRequest
	var start SubscribeProof
	var demand Demand
	var post SampleRequest
	var receipt SampleProof
	var sample Sample
	decode([]byte(vectors.Subscribe), &sub)
	proof(sub.Proof, signed.WorkerResourceSubscribe, 7, &start)
	line, ok := strings.CutSuffix(vectors.Demand, "\n")
	if !ok {
		t.Fatal("missing newline after demand")
	}
	decode([]byte(line), &demand)
	decode([]byte(vectors.Post), &post)
	proof(post.Proof, signed.WorkerResourceSample, 7, &receipt)
	if string(post.Sample) != vectors.Sample || receipt.SampleSHA256 != digest(post.Sample) {
		t.Fatal("sample bytes or digest differ")
	}
	decode(post.Sample, &sample)
	for _, id := range []string{sub.WorkerID, start.WorkerID, demand.WorkerID, post.WorkerID, receipt.WorkerID, sample.WorkerID} {
		if id != cert.WorkerID {
			t.Fatalf("worker %q, want %q", id, cert.WorkerID)
		}
	}
	if start.CertificateSHA256 != digest([]byte(vectors.Certificate)) || receipt.CertificateSHA256 != start.CertificateSHA256 ||
		start.Operator != cert.Operator || receipt.Operator != cert.Operator || start.CellID != cert.CellID || receipt.CellID != cert.CellID {
		t.Fatal("proof scope differs from certificate")
	}
	if start.SubscriptionID != demand.SubscriptionID || receipt.SubscriptionID != demand.SubscriptionID ||
		receipt.DemandID != demand.DemandID || receipt.Challenge != demand.Challenge ||
		demand.NotAfter.Sub(demand.IssuedAt.Time) != 5*time.Second || sample.SampledAt.Before(demand.IssuedAt.Time) ||
		!sample.SampledAt.Before(demand.NotAfter.Time) {
		t.Fatal("sample does not match demand")
	}
	if sample.Version != Version || sample.CPUWindowMS != CPUWindowMS || len(sample.Teams) != 1 ||
		len(sample.Teams[0].VMs) != 2 {
		t.Fatal("unexpected sample")
	}
	vms := sample.Teams[0].VMs
	if vms[0].Helpers == nil || *vms[0].Helpers != 0 || vms[1].Helpers != nil {
		t.Fatal("a measured zero and a missing count must differ")
	}
}
