package operator

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/provision"
	"github.com/cloudfield-ai/cloudfield/internal/provision/provisiontest"
	limitsv1 "github.com/cloudfield-ai/cloudfield/wire/limits/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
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
	if p, err := local.WithProvisioning(path, dir, now); err != nil || p != nil {
		t.Fatalf("missing owner file: %v, %v", p, err)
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
	provisiontest.Write(t, path, f)
	if err = os.Chmod(path, 0660); err != nil {
		t.Fatal(err)
	}
	if _, err = local.WithProvisioning(path, dir, now); err == nil {
		t.Fatal("expected a provisioning file mode error")
	}
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	p, err := local.WithProvisioning(path, dir, now)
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
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err = local.WithProvisioning(path, dir, now); err == nil {
		t.Fatal("started without the configured anchor for stored limits")
	}
}

func TestProvisionedLimitsRotateWhileStopped(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	issuer := provisiontest.New(t)
	issuer.CellID = ""
	old := provisiontest.New(t).Identity
	next := provisiontest.New(t).Identity
	doc := limitsv1.Document{Version: 1, MinReader: 1, Operator: issuer.Operator, TeamID: issuer.TeamID, Seq: 3,
		IssuedAt: signed.At(now), NotAfter: signed.At(now.Add(time.Hour)), Limits: Limits{AwakeSessions: 2}}
	for _, tt := range []struct {
		name      string
		seq       uint64
		awake     int
		wantSeq   uint64
		wantAwake int
	}{
		{"newer", 4, 1, 4, 1},
		{"reissued", 3, 2, 3, 2},
		{"older", 2, 9, 3, 2},
		{"conflicting", 3, 9, 3, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "provision.json")
			start := func(key ed25519.PrivateKey, number uint64, d limitsv1.Document) *Policy {
				t.Helper()
				provisiontest.Write(t, path, provision.File{
					Version: 1, Operator: issuer.Operator, TeamID: issuer.TeamID, CellID: "cell-1", Anchor: provisiontest.Key(issuer.Root),
					KeyCertificates: []string{issuer.Certificate(t, key, provision.PurposeLimits, number, now)},
					LimitsDocument:  provisiontest.Sign(t, key, "limits", d),
				})
				p, err := (*Policy)(nil).WithProvisioning(path, dir, now)
				if err != nil {
					t.Fatal(err)
				}
				return p
			}
			start(old, 1, doc)
			replacement := doc
			replacement.Seq, replacement.Limits.AwakeSessions = tt.seq, tt.awake
			p := start(next, 2, replacement)
			if got := p.Status(); got.SignedSeq != tt.wantSeq || got.Limits.AwakeSessions != tt.wantAwake {
				t.Fatalf("after rotation: %+v", got)
			}
			if err := p.Reload(nil); (err == nil) != (tt.wantSeq == tt.seq && tt.wantAwake == tt.awake) {
				t.Fatalf("reload after rotation: %v", err)
			}
		})
	}
}
