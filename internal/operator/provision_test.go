package operator

import (
	"crypto/ed25519"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/provision"
	"github.com/3xDevOps/cloudfield/internal/provision/provisiontest"
	limitsv1 "github.com/3xDevOps/cloudfield/wire/limits/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

func TestProvisionedLimits(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	dir := t.TempDir()
	path := filepath.Join(dir, "provision.json")
	issuer := provisiontest.New(t)
	f := provision.File{Version: 1, Operator: issuer.Operator, TeamID: issuer.TeamID, CellID: issuer.CellID,
		Anchor: provisiontest.Key(issuer.Root), KeyCertificates: []string{issuer.Certificate(t, issuer.Identity, "identity", 1, now)}}
	var local *Policy
	open := func() (*Policy, error) {
		provisiontest.Write(t, path, f)
		return local.WithProvisioning(path, dir, now)
	}
	if p, err := open(); err != nil || p != nil {
		t.Fatalf("owner only: %v, %v", p, err)
	}
	_, signer, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	doc := limitsv1.Document{Version: 1, MinReader: 1, Operator: f.Operator, TeamID: f.TeamID, Seq: 3,
		IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(time.Hour)), Limits: Limits{AwakeSessions: 2}}
	f.LimitsDocument = provisiontest.Sign(t, signer, "limits", doc)
	if _, openErr := open(); openErr == nil {
		t.Fatal("accepted without a limits key")
	}
	f.KeyCertificates = append(f.KeyCertificates, issuer.Certificate(t, signer, "limits", 1, now))
	if _, openErr := open(); openErr == nil {
		t.Fatal("accepted a cell-specific limits key")
	}
	global := *issuer
	global.CellID = ""
	f.KeyCertificates[1] = global.Certificate(t, signer, "limits", 1, now)
	p, err := open()
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Lookup(Limits{}); got != doc.Limits {
		t.Fatalf("initial lookup = %+v", got)
	}
	doc.Seq++
	doc.Limits.VCPUs = 4
	f.LimitsDocument = provisiontest.Sign(t, signer, "limits", doc)
	provisiontest.Write(t, path, f)
	if err = p.Reload(nil); err != nil {
		t.Fatal(err)
	}
	if got := p.Status(); got.SignedSeq != doc.Seq || got.Limits != doc.Limits || got.TeamID != doc.TeamID {
		t.Fatalf("reloaded status = %+v", got)
	}
	f.Anchor = provisiontest.Key(signer)
	provisiontest.Write(t, path, f)
	if err = p.Reload(nil); err == nil {
		t.Fatal("changed anchor on reload")
	}
	f.Anchor = provisiontest.Key(issuer.Root)
	f.LimitsDocument = ""
	restored, err := open()
	if err != nil {
		t.Fatal(err)
	}
	if got := restored.Lookup(Limits{}); got != doc.Limits {
		t.Fatalf("lost accepted document after restart: %+v", got)
	}
}
