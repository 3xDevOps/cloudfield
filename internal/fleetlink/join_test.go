package fleetlink

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestJoinWithATokenAlone(t *testing.T) {
	f := newFakeFleet(t)
	dir := t.TempDir()
	joined, err := Join(context.Background(), dir, f.endpoint(), Credential{Token: "token-for-tests"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if joined.WorkerID != testWorker || joined.Operator != testOperator || joined.CellID != testCell {
		t.Errorf("joined as %q for %q in %q", joined.WorkerID, joined.Operator, joined.CellID)
	}
	key, err := loadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"version":1,"public_key":"` + pub(key) + `","token":"token-for-tests","proof":"` + f.joins[0].Proof + `"}`
	if got := string(f.rawJoins[0]); got != want {
		t.Errorf("join body = %s, want %s", got, want)
	}
	read, err := ReadJoined(dir)
	if err != nil {
		t.Fatal(err)
	}
	if read.MachineCertificate != joined.MachineCertificate || read.URL != f.srv.URL || len(read.KeyCertificates) != 2 || read.Settings.BuildSHA256 != testBuild {
		t.Errorf("what the join wrote does not match what it returned: %+v", read)
	}
	if info, err := os.Stat(filepath.Join(dir, "host", "fleet.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("fleet.json: %v, mode %v; want 0600", err, info.Mode().Perm())
	}
	if _, err := Join(context.Background(), dir, f.endpoint(), Credential{Token: "another"}, time.Now()); err == nil || !strings.Contains(err.Error(), "already joined") {
		t.Errorf("a second join = %v, want it refused as already joined", err)
	}
	if len(f.joins) != 1 {
		t.Errorf("the service saw %d joins, want 1", len(f.joins))
	}
}

func TestJoinWithASignedIdentity(t *testing.T) {
	shortJoinRetry(t, 10*time.Second)
	f := newFakeFleet(t)
	f.dropJoins = 1
	// As the metadata service gives them: the document with its line
	// breaks, and the supplier's RSA signature over those bytes in base64,
	// wrapped in lines.
	document := []byte("{\n  \"accountId\" : \"000000000000\",\n  \"imageId\" : \"ami-00000000000000000\",\n  \"instanceId\" : \"i-0123456789abcdef0\",\n  \"region\" : \"us-east-2\"\n}")
	supplier, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(document)
	signature, err := rsa.SignPKCS1v15(rand.Reader, supplier, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	std := base64.StdEncoding.EncodeToString(signature)
	served := std[:76] + "\n" + std[76:152] + "\n" + std[152:] + "\n"
	metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/latest/api/token" && r.Header.Get("X-aws-ec2-metadata-token-ttl-seconds") != "":
			_, _ = w.Write([]byte("session"))
		case r.Header.Get("X-aws-ec2-metadata-token") != "session":
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/latest/dynamic/instance-identity/document":
			_, _ = w.Write(document)
		case r.URL.Path == "/latest/dynamic/instance-identity/signature":
			_, _ = w.Write([]byte(served))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer metadata.Close()
	var cred Credential
	cred.IdentityDocument, cred.IdentitySignature, err = (AWSIdentity{metadata: metadata.URL}).Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Join(context.Background(), t.TempDir(), f.endpoint(), cred, time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(f.joins) != 2 || f.joins[0].PublicKey != f.joins[1].PublicKey {
		t.Fatalf("got %d joins, want two with the same worker key", len(f.joins))
	}
	enc := base64.RawURLEncoding.EncodeToString
	for _, got := range f.joins {
		if got.Token != "" || got.IdentityDocument != enc(document) || got.IdentitySignature != enc(signature) {
			t.Error("want the document and signature byte for byte and no token on each attempt")
		}
	}
	// What a fleet service does with them.
	got := f.joins[1]
	sentDocument, _ := base64.RawURLEncoding.DecodeString(got.IdentityDocument)
	sentSignature, _ := base64.RawURLEncoding.DecodeString(got.IdentitySignature)
	sent := sha256.Sum256(sentDocument)
	if err = rsa.VerifyPKCS1v15(&supplier.PublicKey, crypto.SHA256, sent[:], sentSignature); err != nil {
		t.Errorf("the signature sent does not verify over the document sent: %v", err)
	}
}

func TestJoinNeedsExactlyOneProof(t *testing.T) {
	f := newFakeFleet(t)
	for name, cred := range map[string]Credential{
		"none":             {},
		"both":             {Token: "t", IdentityDocument: []byte("d"), IdentitySignature: []byte("s")},
		"document alone":   {IdentityDocument: []byte("d")},
		"signature alone":  {IdentitySignature: []byte("s")},
		"token and a part": {Token: "t", IdentitySignature: []byte("s")},
	} {
		if _, err := Join(context.Background(), t.TempDir(), f.endpoint(), cred, time.Now()); err == nil {
			t.Errorf("%s: joined", name)
		}
	}
	if len(f.joins) != 0 {
		t.Errorf("the service saw %d joins, want none", len(f.joins))
	}
}

func TestNothingIsSentToAnotherKey(t *testing.T) {
	f := newFakeFleet(t)
	var reached atomic.Int32
	other := ownKeyServer(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	e := f.endpoint()
	e.URL = other.URL
	dir := t.TempDir()
	_, err := Join(context.Background(), dir, e, Credential{Token: "token-for-tests"}, time.Now())
	if err == nil || !strings.Contains(err.Error(), "does not match the pin") {
		t.Fatalf("Join to a machine with another key = %v, want the pin refusal", err)
	}
	if reached.Load() != 0 {
		t.Error("the other machine received a request")
	}
	if _, err := ReadJoined(dir); !errors.Is(err, ErrNotJoined) {
		t.Errorf("after a refused join ReadJoined = %v, want ErrNotJoined", err)
	}
}

// TestOnlyThePeersOwnCertificateIsPinned: a peer may send any certificate
// after its own, the pinned service's included, without holding its key.
func TestOnlyThePeersOwnCertificateIsPinned(t *testing.T) {
	f := newFakeFleet(t)
	var reached atomic.Int32
	other := ownKeyServer(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }), f.srv.Certificate().Raw)
	e := f.endpoint()
	e.URL = other.URL
	_, err := Join(context.Background(), t.TempDir(), e, Credential{Token: "token-for-tests"}, time.Now())
	if err == nil || !strings.Contains(err.Error(), "does not match the pin") || reached.Load() != 0 {
		t.Fatalf("Join = %v with %d requests received, want the pin refusal and none", err, reached.Load())
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	var reached atomic.Int32
	elsewhere := ownKeyServer(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	f := newFakeFleet(t)
	f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
	})
	var refusal *Refusal
	_, err := Join(context.Background(), t.TempDir(), f.endpoint(), Credential{Token: "token-for-tests"}, time.Now())
	if !errors.As(err, &refusal) || refusal.Status != http.StatusTemporaryRedirect {
		t.Fatalf("Join = %v, want the redirect as a refusal", err)
	}
	if reached.Load() != 0 {
		t.Error("the redirect's target received a request")
	}
}

func TestBadEndpointsAreRefusedBeforeADial(t *testing.T) {
	pin := newFakeFleet(t).endpoint().Pin
	for _, e := range []Endpoint{
		{URL: "http://fleet.example", Pin: pin},
		{URL: "https://fleet.example/v1", Pin: pin},
		{URL: "https://user@fleet.example", Pin: pin},
		{URL: "https://fleet.example", Pin: ""},
		{URL: "https://fleet.example", Pin: "sha256:AAAA"},
		{URL: "https://fleet.example", Pin: strings.TrimPrefix(pin, pinPrefix)},
	} {
		if _, err := Join(context.Background(), t.TempDir(), e, Credential{Token: "t"}, time.Now()); err == nil {
			t.Errorf("%+v: joined", e)
		}
	}
}

func TestTheServicesRefusalIsShownAsSent(t *testing.T) {
	f := newFakeFleet(t)
	_, err := Join(context.Background(), t.TempDir(), f.endpoint(), Credential{Token: "refused-token"}, time.Now())
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Status != http.StatusForbidden || refusal.Code != "denied" || refusal.Reason != "this token was used" {
		t.Fatalf("Join = %v, want the service's 403 with its code and reason", err)
	}
}

func TestJoinRefusesAnAnswerItCannotCheck(t *testing.T) {
	stranger := testKey(9)
	for name, tc := range map[string]struct {
		edit func(f *fakeFleet, r *fleet.JoinReply)
		want string
	}{
		"certificate for another key": {func(f *fakeFleet, r *fleet.JoinReply) {
			r.MachineCertificate = f.machineCertificate(pub(stranger), nil)
		}, "another machine's key"},
		"certificate for another worker": {func(f *fakeFleet, r *fleet.JoinReply) {
			r.MachineCertificate = f.machineCertificate(encodeKey(f.worker), func(c *fleet.MachineCertificate) { c.WorkerID = "worker-other" })
		}, `for worker "worker-other"`},
		"certificate for another cell": {func(f *fakeFleet, r *fleet.JoinReply) {
			r.MachineCertificate = f.machineCertificate(encodeKey(f.worker), func(c *fleet.MachineCertificate) { c.CellID = "cell-other" })
		}, `serves cell "cell-test-1"`},
		"expired certificate": {func(f *fakeFleet, r *fleet.JoinReply) {
			r.MachineCertificate = f.machineCertificate(encodeKey(f.worker), func(c *fleet.MachineCertificate) { c.NotAfter = signed.At(time.Now().Add(-time.Minute)) })
		}, "expired"},
		"certificate signed by a placement key": {func(f *fakeFleet, r *fleet.JoinReply) {
			r.MachineCertificate = mustSign(f.t, f.placement, signed.MachineCertificate, fleet.MachineCertificate{Version: 1, Operator: testOperator, CellID: testCell,
				WorkerID: testWorker, PublicKey: encodeKey(f.worker), Classes: []string{}, IssuedAt: signed.At(time.Now()), NotAfter: signed.At(time.Now().Add(time.Hour))})
		}, "signature"},
		"no identity key certificate": {func(_ *fakeFleet, r *fleet.JoinReply) { r.KeyCertificates = r.KeyCertificates[1:] }, "no usable identity key"},
		"key certificate not from the root": {func(f *fakeFleet, r *fleet.JoinReply) {
			r.KeyCertificates[0] = mustSign(f.t, stranger, signed.KeyCertificate, fleet.KeyCertificate{Version: 1, Operator: testOperator, Purpose: fleet.PurposeIdentity, CellID: testCell, Seq: 1, PublicKey: pub(f.identity)})
		}, "signature"},
		"another anchor":   {func(_ *fakeFleet, r *fleet.JoinReply) { r.OperatorAnchor = pub(stranger) }, "signature"},
		"unsafe worker id": {func(_ *fakeFleet, r *fleet.JoinReply) { r.WorkerID = "../worker" }, "worker id"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeFleet(t)
			f.joinReply = func(r *fleet.JoinReply) { tc.edit(f, r) }
			dir := t.TempDir()
			_, err := Join(context.Background(), dir, f.endpoint(), Credential{Token: "token-for-tests"}, time.Now())
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "is spent") {
				t.Fatalf("Join = %v, want a refusal that says the proof is spent and %q", err, tc.want)
			}
			if _, err := ReadJoined(dir); !errors.Is(err, ErrNotJoined) {
				t.Errorf("a refused answer left the machine joined: %v", err)
			}
		})
	}
}

func shortJoinRetry(t *testing.T, budget time.Duration) {
	t.Helper()
	oldBudget, oldRetry := joinBudget, joinRetry
	joinBudget, joinRetry = budget, 10*time.Millisecond
	t.Cleanup(func() { joinBudget, joinRetry = oldBudget, oldRetry })
}

// The service took the join and its answer was lost: the same command
// sends it again with the same key and credential, and joins.
func TestAJoinWhoseAnswerWasLostIsSentAgain(t *testing.T) {
	shortJoinRetry(t, 10*time.Second)
	f := newFakeFleet(t)
	f.dropJoins = 1
	dir := t.TempDir()
	joined, err := Join(context.Background(), dir, f.endpoint(), Credential{Token: "token"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.joins) != 2 || f.joins[0].PublicKey != f.joins[1].PublicKey || f.joins[0].Token != "token" || f.joins[1].Token != "token" {
		t.Fatalf("the service saw %d joins; want two with the same key and token", len(f.joins))
	}
	key, err := loadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if f.joins[1].PublicKey != encodeKey(key.Public().(ed25519.PublicKey)) || joined.WorkerID != testWorker {
		t.Fatalf("joined as %q with another key than the one on disk", joined.WorkerID)
	}
	if stored, err := ReadJoined(dir); err != nil || stored.WorkerID != testWorker {
		t.Fatalf("stored join = %+v, %v", stored, err)
	}
}

func TestAJoinThatIsNeverAnsweredEndsWithinItsBudget(t *testing.T) {
	shortJoinRetry(t, 100*time.Millisecond)
	f := newFakeFleet(t)
	f.dropJoins = 1000
	dir := t.TempDir()
	start := time.Now()
	_, err := Join(context.Background(), dir, f.endpoint(), Credential{Token: "token"}, time.Now())
	if err == nil || !strings.Contains(err.Error(), "no answer in 100ms") || time.Since(start) > 5*time.Second {
		t.Fatalf("Join = %v after %s", err, time.Since(start))
	}
	if n := len(f.joins); n < 2 || f.joins[0].PublicKey != f.joins[n-1].PublicKey {
		t.Fatalf("the service saw %d joins; want several, all with one key", n)
	}
	if _, err = ReadJoined(dir); !errors.Is(err, ErrNotJoined) {
		t.Fatalf("a join that got no answer left state: %v", err)
	}
}

func TestARefusedJoinIsNotSentAgain(t *testing.T) {
	shortJoinRetry(t, 10*time.Second)
	f := newFakeFleet(t)
	_, err := Join(context.Background(), t.TempDir(), f.endpoint(), Credential{Token: "refused-token"}, time.Now())
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Status != http.StatusForbidden || len(f.joins) != 1 {
		t.Fatalf("Join = %v with %d joins sent; want the refusal after one", err, len(f.joins))
	}
}

// The metadata service answers the document with a 404: the error names
// the path and the status, and nothing of what the service sent back.
func TestAnIdentityTheMetadataServiceDoesNotHave(t *testing.T) {
	metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/latest/api/token" {
			_, _ = w.Write([]byte("session"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("body-the-service-sent"))
	}))
	defer metadata.Close()
	_, _, err := (AWSIdentity{metadata: metadata.URL}).Read(t.Context())
	if err == nil {
		t.Fatal("AWSIdentity passed with no identity document")
	}
	const want = "read the instance metadata at /latest/dynamic/instance-identity/document: HTTP 404"
	if got := err.Error(); got != want {
		t.Fatalf("AWSIdentity = %q, want %q", got, want)
	}
}

// The service's refusal arrived with its status and a body cut short: it
// is that refusal, and the join is not sent again.
func TestARefusalCutShortIsNotSentAgain(t *testing.T) {
	shortJoinRetry(t, 10*time.Second)
	for _, status := range []int{http.StatusForbidden, http.StatusConflict} {
		f := newFakeFleet(t)
		f.cutJoins = []int{status}
		dir := t.TempDir()
		_, err := Join(context.Background(), dir, f.endpoint(), Credential{Token: "token"}, time.Now())
		var refusal *Refusal
		if !errors.As(err, &refusal) || refusal.Status != status || len(f.joins) != 1 {
			t.Fatalf("HTTP %d cut short: Join = %v with %d joins sent; want that refusal after one", status, err, len(f.joins))
		}
		if _, err = ReadJoined(dir); !errors.Is(err, ErrNotJoined) {
			t.Fatalf("HTTP %d cut short: the refused join left state: %v", status, err)
		}
	}
}

// A 200 cut short may be a join the service took: it is sent again.
func TestAnAcceptedJoinCutShortIsSentAgain(t *testing.T) {
	shortJoinRetry(t, 10*time.Second)
	f := newFakeFleet(t)
	f.cutJoins = []int{http.StatusOK}
	joined, err := Join(context.Background(), t.TempDir(), f.endpoint(), Credential{Token: "token"}, time.Now())
	if err != nil || joined.WorkerID != testWorker || len(f.joins) != 2 || f.joins[0].PublicKey != f.joins[1].PublicKey {
		t.Fatalf("Join = %v with %d joins sent; want it joined on the second, with the same key", err, len(f.joins))
	}
}

// One key, number and purpose certified for the worker's cell and for
// another cell or operator: the certificate for elsewhere is not taken for
// the first issued again, whichever comes first and whichever lasts
// longer. The whole join is refused and nothing is written.
func TestAKeyAlsoCertifiedForElsewhereRefusesTheJoin(t *testing.T) {
	now := time.Now()
	for name, elsewhere := range map[string]struct{ operator, cell string }{
		"another cell":     {testOperator, "cell-other"},
		"another operator": {"another-operator", testCell},
	} {
		for _, elsewhereFirst := range []bool{false, true} {
			f := newFakeFleet(t)
			certificate := func(operator, cell string, lasts time.Duration) string {
				return mustSign(t, f.root, signed.KeyCertificate, fleet.KeyCertificate{Version: 1, Operator: operator, Purpose: fleet.PurposePlacement, CellID: cell, Seq: 1,
					PublicKey: pub(f.placement), IssuedAt: signed.At(now.Add(-time.Hour)), NotAfter: signed.At(now.Add(lasts))})
			}
			own, other := certificate(testOperator, testCell, 2*time.Hour), certificate(elsewhere.operator, elsewhere.cell, time.Hour)
			f.joinReply = func(r *fleet.JoinReply) {
				identity := r.KeyCertificates[0]
				r.KeyCertificates = []string{identity, own, other}
				if elsewhereFirst {
					r.KeyCertificates = []string{identity, other, own}
				}
			}
			dir := t.TempDir()
			_, err := Join(context.Background(), dir, f.endpoint(), Credential{Token: "token"}, now)
			if err == nil || !strings.Contains(err.Error(), "cannot accept the answer") {
				t.Fatalf("%s, sent first %v: Join = %v; want the answer refused", name, elsewhereFirst, err)
			}
			if _, readErr := ReadJoined(dir); !errors.Is(readErr, ErrNotJoined) {
				t.Fatalf("%s, sent first %v: the refused join left state: %v", name, elsewhereFirst, readErr)
			}
		}
	}
}
