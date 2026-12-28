package operator

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/provision/provisiontest"
	limitsv1 "github.com/cloudfield-ai/cloudfield/wire/limits/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestSignedLimits(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	const team = "tabcdefghijkl"
	priv := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	issuer := provisiontest.New(t)
	issuer.Operator, issuer.CellID = "example", ""
	certs := []string{issuer.Certificate(t, priv, "limits", 1, now)}
	sign := func(doc limitsv1.Document) string {
		body, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		sig := ed25519.Sign(priv, append([]byte("cloudfield-limits-v1\x00"), body...))
		enc := base64.RawURLEncoding
		return enc.EncodeToString(body) + "." + enc.EncodeToString(sig)
	}
	doc := limitsv1.Document{
		Version: 1, MinReader: 1, Seq: 2, Operator: "example", TeamID: team,
		IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(24 * time.Hour)),
		Limits: Limits{AwakeSessions: 2, VCPUs: 4, MemoryBytes: 8 << 30, DiskBytes: 64 << 30},
	}
	body, err := json.Marshal(doc)
	const want = `{"version":1,"min_reader":1,"operator":"example","team_id":"tabcdefghijkl","seq":2,"issued_at":"2026-01-01T00:00:00Z","not_after":"2026-01-02T00:00:00Z","limits":{"awake_sessions":2,"vcpus":4,"memory_bytes":8589934592,"disk_bytes":68719476736}}`
	if err != nil || string(body) != want {
		t.Fatalf("document = %s, %v", body, err)
	}
	path := filepath.Join(t.TempDir(), "limits")
	p, err := Open(filepath.Join(t.TempDir(), "source"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile("testdata/operator.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = p.apply(file, func(string, string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = p.BindSignedLimits("example", "tzzzzzzzzzzzz", path, issuer.Anchor(), now); err == nil {
		t.Fatal("accepted unrelated team")
	}
	source, err := p.BindSignedLimits("example", team, path, issuer.Anchor(), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Verified(); ok {
		t.Fatal("empty source overrode local limits")
	}
	for range 2 {
		if err = source.Apply(certs, sign(doc), now); err != nil {
			t.Fatal(err)
		}
	}
	if got := p.Lookup(Limits{MemoryBytes: 1 << 30}); got != (Limits{AwakeSessions: 2, VCPUs: 4, MemoryBytes: 1 << 30, DiskBytes: 64 << 30}) {
		t.Fatalf("combined limits = %+v", got)
	}
	if cpus, mem := p.Boot(); cpus != 1 || mem != 4<<30 {
		t.Fatalf("boot = %d, %d", cpus, mem)
	}
	t.Run("key rotation", func(t *testing.T) {
		_, newPriv, keyErr := ed25519.GenerateKey(nil)
		if keyErr != nil {
			t.Fatal(keyErr)
		}
		enc := base64.RawURLEncoding
		sig := ed25519.Sign(newPriv, append([]byte("cloudfield-limits-v1\x00"), body...))
		token := enc.EncodeToString(body) + "." + enc.EncodeToString(sig)
		next := []string{issuer.Certificate(t, newPriv, "limits", 2, now)}
		if applyErr := source.Apply(next, token, now); applyErr != nil {
			t.Fatal(applyErr)
		}
		reopened := new(Policy)
		if _, restoreErr := reopened.BindSignedLimits("example", team, path, issuer.Anchor(), now); restoreErr != nil {
			t.Fatal(restoreErr)
		}
		if got := reopened.Lookup(Limits{}); got != doc.Limits || reopened.signed.token != token {
			t.Fatalf("restored limits = %+v", got)
		}
		foreign := provisiontest.New(t)
		if _, bindErr := new(Policy).BindSignedLimits("example", team, path, foreign.Anchor(), now); bindErr == nil {
			t.Fatal("restored limits under a different anchor")
		}
	})
	for name, change := range map[string]func(*limitsv1.Document){
		"older":         func(d *limitsv1.Document) { d.Seq = 1 },
		"same sequence": func(d *limitsv1.Document) { d.Seq--; d.Limits.VCPUs++ },
		"team":          func(d *limitsv1.Document) { d.TeamID = "tzzzzzzzzzzzz" },
		"operator":      func(d *limitsv1.Document) { d.Operator = "other" },
		"version":       func(d *limitsv1.Document) { d.Version++ },
		"min reader":    func(d *limitsv1.Document) { d.MinReader = 0 },
		"hold":          func(d *limitsv1.Document) { d.Hold = &limitsv1.Hold{} },
		"negative":      func(d *limitsv1.Document) { d.Limits.MemoryBytes = -1 },
		"lifetime":      func(d *limitsv1.Document) { d.NotAfter = signed.At(d.NotAfter.Add(time.Second)) },
		"future":        func(d *limitsv1.Document) { d.IssuedAt = signed.At(now.Add(31 * time.Second)) },
		"expired": func(d *limitsv1.Document) {
			d.IssuedAt = signed.At(now.Add(-time.Hour))
			d.NotAfter = signed.At(now.Add(-31 * time.Second))
		},
	} {
		t.Run(name, func(t *testing.T) {
			bad := doc
			bad.Seq++
			change(&bad)
			if applyErr := source.Apply(certs, sign(bad), now); applyErr == nil {
				t.Fatal("accepted invalid replacement")
			}
			if got, ok := p.Verified(); !ok || got != doc.Limits {
				t.Fatalf("limits after refusal: %+v, %v", got, ok)
			}
		})
	}
	doc.Seq++
	doc.Hold = &limitsv1.Hold{ReasonCode: "maintenance"}
	if applyErr := source.Apply(certs, sign(doc), now); applyErr != nil {
		t.Fatal(applyErr)
	}
	later := doc.NotAfter.Add(time.Minute)
	p = new(Policy)
	source, err = p.BindSignedLimits("example", team, path, issuer.Anchor(), later)
	if err != nil {
		t.Fatal(err)
	}
	if status := p.Status(); status.SignedSeq != doc.Seq || !doc.Stale(later) || status.Compute != "paused" || p.CheckStart() == nil {
		t.Fatalf("status = %+v", status)
	}
	if hold, unsupported := p.VerifiedHold(); !hold || unsupported {
		t.Fatal("stale hold lost after restart")
	}
	if got, ok := p.Verified(); !ok || got != doc.Limits {
		t.Fatalf("stale limits = %+v, %v", got, ok)
	}
	doc.Seq++
	doc.IssuedAt, doc.NotAfter = signed.At(later), signed.At(later.Add(time.Hour))
	doc.MinReader = 2
	if applyErr := source.Apply(certs, sign(doc), later); applyErr != nil {
		t.Fatal(applyErr)
	}
	if p.Paused() || p.CheckStart() == nil || !p.Status().Unsupported {
		t.Fatal("unsupported reader must block starts only")
	}
	if writeErr := os.WriteFile(path, []byte("invalid"), 0600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if _, restoreErr := new(Policy).BindSignedLimits("example", team, path, issuer.Anchor(), later); restoreErr == nil {
		t.Fatal("used corrupt state")
	}
}
