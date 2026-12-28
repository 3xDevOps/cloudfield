package provision_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/provision"
	"github.com/cloudfield-ai/cloudfield/internal/provision/provisiontest"
)

const serverID = "abcdefghijklmnopqrstuvwxyz"

var owner = edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1001"}

func TestFirstOwner(t *testing.T) {
	now := time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)
	iss := provisiontest.New(t)
	other := provisiontest.New(t)

	st, err := iss.File(t, serverID, owner, now).FirstOwner(serverID, now.Add(time.Minute))
	if err != nil || st.Owner != edgeproto.AccountPrincipal(owner) || st.TeamID != iss.TeamID {
		t.Fatalf("FirstOwner = %+v, %v", st, err)
	}

	for _, tt := range []struct {
		name string
		file func() provision.File
		at   time.Time
		want error
		text string
	}{
		{name: "for another server", at: now,
			file: func() provision.File { return iss.File(t, "zyxwvutsrqponmlkjihgfedcba", owner, now) },
			want: provision.ErrScope, text: "this server is " + serverID},
		{name: "past its ten minutes", at: now.Add(provision.OwnerStatementTTL + provision.ClockSkew + time.Second),
			file: func() provision.File { return iss.File(t, serverID, owner, now) },
			want: provision.ErrExpired, text: "owner statement"},
		{name: "not yet issued", at: now.Add(-provision.ClockSkew - time.Second),
			file: func() provision.File { return iss.File(t, serverID, owner, now) },
			want: provision.ErrExpired},
		{name: "living longer than ten minutes", at: now,
			file: func() provision.File {
				s := iss.Statement(serverID, owner, now)
				s.NotAfter = s.NotAfter.Add(time.Second)
				return iss.FileOf(t, s, now)
			},
			want: provision.ErrMalformed, text: "limit 10m0s"},
		{name: "for another team", at: now,
			file: func() provision.File {
				s := iss.Statement(serverID, owner, now)
				s.TeamID = "tzzzzzzzzzzzz"
				return iss.FileOf(t, s, now)
			},
			want: provision.ErrScope},
		{name: "signed by a key the anchor did not certify", at: now,
			file: func() provision.File {
				f := iss.File(t, serverID, owner, now)
				f.OwnerStatement = provisiontest.Sign(t, other.Identity, provision.KindOwnerStatement, iss.Statement(serverID, owner, now))
				return f
			},
			want: provision.ErrSignature},
		{name: "certificate from another root", at: now,
			file: func() provision.File {
				f := iss.File(t, serverID, owner, now)
				f.KeyCertificates = []string{other.Certificate(t, iss.Identity, provision.PurposeIdentity, 1, now)}
				return f
			},
			want: provision.ErrSignature},
		{name: "certificate of another purpose only", at: now,
			file: func() provision.File {
				f := iss.File(t, serverID, owner, now)
				f.KeyCertificates = []string{iss.Certificate(t, iss.Identity, provision.PurposeLimits, 1, now)}
				return f
			},
			want: provision.ErrScope, text: `no key certificate of purpose "identity"`},
		{name: "certificate for another cell", at: now,
			file: func() provision.File {
				elsewhere := *iss
				elsewhere.CellID = "cell-2"
				f := iss.File(t, serverID, owner, now)
				f.KeyCertificates = []string{elsewhere.Certificate(t, iss.Identity, provision.PurposeIdentity, 1, now)}
				return f
			},
			want: provision.ErrScope},
		{name: "signed by a key a later certificate replaced", at: now,
			file: func() provision.File {
				f := iss.File(t, serverID, owner, now)
				f.KeyCertificates = append(f.KeyCertificates, iss.Certificate(t, other.Identity, provision.PurposeIdentity, 2, now))
				return f
			},
			want: provision.ErrSignature},
		{name: "a kind signed as another kind", at: now,
			file: func() provision.File {
				f := iss.File(t, serverID, owner, now)
				f.OwnerStatement = provisiontest.Sign(t, iss.Identity, provision.KindKeyCertificate, iss.Statement(serverID, owner, now))
				return f
			},
			want: provision.ErrSignature},
		{name: "a member the statement does not have", at: now,
			file: func() provision.File {
				f := iss.File(t, serverID, owner, now)
				f.OwnerStatement = provisiontest.Sign(t, iss.Identity, provision.KindOwnerStatement, struct {
					provision.OwnerStatement
					Role string `json:"role"`
				}{iss.Statement(serverID, owner, now), "owner"})
				return f
			},
			want: provision.ErrMalformed, text: "one accepted encoding"},
		{name: "padded base64", at: now,
			file: func() provision.File {
				f := iss.File(t, serverID, owner, now)
				f.OwnerStatement += "="
				return f
			},
			want: provision.ErrMalformed},
		{name: "a line break in the payload", at: now,
			file: func() provision.File {
				f := iss.File(t, serverID, owner, now)
				f.OwnerStatement = f.OwnerStatement[:8] + "\n" + f.OwnerStatement[8:]
				return f
			},
			want: provision.ErrMalformed, text: "line break"},
		{name: "a line break in the signature", at: now,
			file: func() provision.File {
				f := iss.File(t, serverID, owner, now)
				f.OwnerStatement += "\r\n"
				return f
			},
			want: provision.ErrMalformed, text: "line break"},
		{name: "a line break in a certificate", at: now,
			file: func() provision.File {
				f := iss.File(t, serverID, owner, now)
				f.KeyCertificates[0] = "\n" + f.KeyCertificates[0]
				return f
			},
			want: provision.ErrMalformed, text: "line break"},
		{name: "a line break in the anchor", at: now,
			file: func() provision.File {
				f := iss.File(t, serverID, owner, now)
				f.Anchor = f.Anchor[:8] + "\n" + f.Anchor[8:]
				return f
			},
			text: "line break"},
		{name: "times with an offset from UTC", at: now,
			file: func() provision.File {
				s := iss.Statement(serverID, owner, now)
				zone := time.FixedZone("", 3600)
				s.IssuedAt, s.NotAfter = s.IssuedAt.In(zone), s.NotAfter.In(zone)
				return iss.FileOf(t, s, now)
			},
			want: provision.ErrMalformed, text: "in UTC to the whole second"},
		{name: "an anchor of small order", at: now,
			file: func() provision.File {
				f := iss.File(t, serverID, owner, now)
				f.Anchor = base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.PublicKeySize))
				return f
			},
			text: "small order"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.file().FirstOwner(serverID, tt.at)
			if err == nil || tt.want != nil && !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.text) {
				t.Fatalf("FirstOwner = %v, want %v with %q", err, tt.want, tt.text)
			}
		})
	}
}

// The file says who owns the server, so one another user could have
// written is not read.
// Only a limits certificate may name no cell.
func TestKeyTakesACellLessCertificateOnlyForLimits(t *testing.T) {
	now := time.Now()
	iss := provisiontest.New(t)
	everywhere, elsewhere := *iss, *iss
	everywhere.CellID, elsewhere.CellID = "", "cell-other"
	file := func(certs ...string) provision.File {
		return provision.File{Version: 1, Operator: iss.Operator, CellID: iss.CellID, TeamID: iss.TeamID, KeyCertificates: certs}
	}
	key, err := file(everywhere.Certificate(t, iss.Identity, provision.PurposeLimits, 1, now)).Key(iss.Root.Public().(ed25519.PublicKey), provision.PurposeLimits, now)
	if err != nil || !key.Equal(iss.Identity.Public()) {
		t.Fatalf("a limits certificate that names no cell: key %x, %v", key, err)
	}
	for purpose, cert := range map[string]string{
		provision.PurposeIdentity: everywhere.Certificate(t, iss.Identity, provision.PurposeIdentity, 1, now),
		provision.PurposeLimits:   elsewhere.Certificate(t, iss.Identity, provision.PurposeLimits, 1, now),
	} {
		if _, err := file(cert).Key(iss.Root.Public().(ed25519.PublicKey), purpose, now); !errors.Is(err, provision.ErrScope) {
			t.Errorf("%s certificate outside the file's cell: %v, want ErrScope", purpose, err)
		}
	}
}

func TestReadRefusesAFileOthersCanWrite(t *testing.T) {
	now := time.Now()
	iss := provisiontest.New(t)
	path := filepath.Join(t.TempDir(), "provision.json")
	provisiontest.Write(t, path, iss.File(t, serverID, owner, now))
	f, err := provision.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.FirstOwner(serverID, now); err != nil {
		t.Fatalf("the file as written: %v", err)
	}
	if err = os.Chmod(path, 0o620); err != nil {
		t.Fatal(err)
	}
	if _, err = provision.Read(path); err == nil || !strings.Contains(err.Error(), "has mode 0620, writable by its group or by others") {
		t.Fatalf("group-writable file: %v", err)
	}
	if _, err = provision.Read(filepath.Dir(path)); err == nil || !strings.Contains(err.Error(), "is not a regular file") {
		t.Fatalf("a directory: %v", err)
	}
}
