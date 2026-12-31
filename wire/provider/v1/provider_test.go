package providerv1_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"testing"
	"time"

	p "github.com/cloudfield-ai/cloudfield/wire/provider/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func key(n byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{n}, ed25519.SeedSize))
}

func public(n byte) ed25519.PublicKey { return key(n).Public().(ed25519.PublicKey) }

type vector struct {
	Body   json.RawMessage `json:"body"`
	SHA256 string          `json:"sha256"`
}

func vectors(t testing.TB) []vector {
	raw, err := os.ReadFile("testdata/vectors.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
	if len(lines) != 5 {
		t.Fatal("expected five vectors")
	}
	v := make([]vector, len(lines))
	for i, line := range lines {
		if err = signed.Decode(line, &v[i]); err != nil {
			t.Fatal(err)
		}
	}
	return v
}

func check[T p.Document](t *testing.T, v vector, n byte, kind signed.Kind, h p.Header) T {
	t.Helper()
	var want T
	if err := signed.Decode(v.Body, &want); err != nil {
		t.Fatal(err)
	}
	doc, err := p.Sign(key(n), want)
	if err != nil || p.Digest(doc) != v.SHA256 {
		t.Fatalf("%s vector changed: %v", kind, err)
	}
	body, err := signed.Open(doc, kind, public(n))
	if err != nil || !bytes.Equal(body, v.Body) {
		t.Fatalf("%s body: %v", kind, err)
	}
	got, err := p.Open[T](doc, public(n), h)
	if err != nil || got != want {
		t.Fatalf("%s read: %v", kind, err)
	}
	if _, err = p.Open[T](doc, public(n+1), h); err == nil {
		t.Fatalf("%s matched a different issuer", kind)
	}
	h.OperationID = "other"
	if _, err = p.Open[T](doc, public(n), h); err == nil {
		t.Fatalf("%s matched a different operation", kind)
	}
	return got
}

func TestVectors(t *testing.T) {
	v := vectors(t)
	h := p.Header{Version: 1, Operator: "fleet", OperationID: "move-7", DocumentSHA256: p.Digest("approved operation")}
	e := check[p.Enrolment](t, v[0], 1, "provider-enrolment", h)
	d := check[p.Disk](t, v[1], 2, "provider-disk", h)
	f := check[p.Fence](t, v[2], 3, "provider-fence", h)
	a := check[p.Attachment](t, v[3], 2, "provider-attachment", h)
	c := check[p.Cutover](t, v[4], 5, "provider-cutover", h)
	doc, err := p.Sign(key(5), c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.OpenCutover(doc, public(5), h, f.Source, a.Writer); err != nil {
		t.Fatal(err)
	}
	if _, err = p.OpenCutover(doc, public(5), h, a.Writer, f.Source); err == nil {
		t.Fatal("expected ordered writer pair")
	}
	if e.Nonce != a.Nonce || e.Nonce != f.Nonce || c.Prior != f.Source || c.Destination != a.Writer || e.Host != a.Writer.Host || d.VolumeID != a.Writer.VolumeID ||
		a.DiskDigest != v[1].SHA256 || c.FenceDigest != v[2].SHA256 || c.AttachmentDigest != v[3].SHA256 || c.CommittedAt.Nanosecond() != 721 {
		t.Fatal("different writer, linked evidence or accounting boundary")
	}
}

func TestObservationClocks(t *testing.T) {
	var f p.Fence
	if err := signed.Decode(vectors(t)[2].Body, &f); err != nil {
		t.Fatal(err)
	}
	now := f.ObservedAt
	if err := f.CheckAutomatic(f.Nonce, now); err != nil {
		t.Fatal(err)
	}
	if f.CheckAutomatic("different", now) == nil || f.CheckAutomatic(f.Nonce, now.Add(-time.Nanosecond)) == nil {
		t.Fatal("expected the same challenge and a full local interval")
	}
	for _, offset := range []time.Duration{-signed.ClockTolerance - time.Nanosecond, signed.ClockTolerance + time.Nanosecond} {
		if f.Check(f.Nonce, now.Add(offset)) == nil {
			t.Fatal("expected current observation")
		}
	}
	f.ObservedAt = now.Add(-time.Nanosecond)
	if f.CheckAutomatic(f.Nonce, now) == nil {
		t.Fatal("expected a full observed interval")
	}
}

func TestCutoverFields(t *testing.T) {
	var c p.Cutover
	if err := signed.Decode(vectors(t)[4].Body, &c); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*p.Cutover){
		"version":  func(v *p.Cutover) { v.Version++ },
		"document": func(v *p.Cutover) { v.DocumentSHA256 = "" },
		"operator": func(v *p.Cutover) { v.Operator = " " },
		"prior":    func(v *p.Cutover) { v.Prior.WriterEpoch = 0 },
		"epoch":    func(v *p.Cutover) { v.Destination.WriterEpoch = v.Prior.WriterEpoch },
		"team":     func(v *p.Cutover) { v.Prior.TeamID = "other" },
		"site":     func(v *p.Cutover) { v.Destination.Host.SiteID = "other" },
		"cell":     func(v *p.Cutover) { v.Destination.Host.CellID = "other" },
		"provider": func(v *p.Cutover) { v.Prior.Host.Provider = "other" },
		"account":  func(v *p.Cutover) { v.Prior.Host.Account = "other" },
		"instance": func(v *p.Cutover) { v.Destination.Host.InstanceID = v.Prior.Host.InstanceID },
		"worker":   func(v *p.Cutover) { v.Destination.Host.WorkerID = v.Prior.Host.WorkerID },
		"disk":     func(v *p.Cutover) { v.Destination.VolumeID = "other" },
		"recovery": func(v *p.Cutover) { v.RecoveryManifestDigest = "" },
		"usage":    func(v *p.Cutover) { v.UsageMappingSHA256 = "" },
		"zone":     func(v *p.Cutover) { v.CommittedAt = v.CommittedAt.In(time.FixedZone("offset", 3600)) },
		"range":    func(v *p.Cutover) { v.CommittedAt = v.CommittedAt.AddDate(300, 0, 0) },
	} {
		t.Run(name, func(t *testing.T) {
			other := c
			edit(&other)
			if _, err := p.Sign(key(5), other); err == nil {
				t.Fatal("unexpected signature")
			}
			body, err := json.Marshal(other)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := signed.Seal(key(5), signed.ProviderCutover, body)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = p.Open[p.Cutover](doc, public(5), c.Header); err == nil {
				t.Fatal("unexpected record")
			}
		})
	}
}

func TestFenceEncoding(t *testing.T) {
	body := vectors(t)[2].Body
	var f p.Fence
	if err := signed.Decode(body, &f); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{`"v":1,`, `"extra":1,`, " "} {
		raw := append([]byte("{"+change), body[1:]...)
		doc, err := signed.Seal(key(3), signed.ProviderFence, raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = p.Open[p.Fence](doc, public(3), f.Header); err == nil {
			t.Fatal("expected canonical encoding")
		}
	}
	doc, err := signed.Seal(key(3), signed.ProviderAttachment, body)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.Open[p.Fence](doc, public(3), f.Header); err == nil {
		t.Fatal("expected fence signature")
	}
}
