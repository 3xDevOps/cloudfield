package edgeproto

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

const testEdgeName = "edge-1.example"

var rootIssued = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

func pubOf(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }

// Points of small order: the identity, and y = 0, a point of order 4.
// Under either, a signature forged without any private key verifies.
var smallOrderKeys = map[string]ed25519.PublicKey{
	"identity": append([]byte{1}, make([]byte, 31)...),
	"order 4":  make([]byte, 32),
}

// forged is a token whose signature verifies under every small-order key
// above, whatever the payload: R is the identity and S is zero.
func forged(payload []byte) string {
	sig := append(append([]byte{1}, make([]byte, 31)...), make([]byte, 32)...)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func testCert() RootCert {
	return RootCert{Edge: testEdgeName, Root: pubOf(edgeKey(11)), Seq: 1, Key: pubOf(edgeKey(1)), IssuedAt: rootIssued}
}

func testIntro() RootIntro {
	return RootIntro{Edge: testEdgeName, Key: pubOf(edgeKey(1)), Root: pubOf(edgeKey(11)), IssuedAt: rootIssued}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func mustSign(t *testing.T) func(string, error) string {
	return func(s string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
}

func TestRootCertRoundTrip(t *testing.T) {
	must := mustSign(t)
	c := testCert()
	c.IssuedAt = rootIssued.In(time.FixedZone("x", 3600))
	signed := must(SignRootCert(edgeKey(11), c))
	got, err := VerifyRootCert(pubOf(edgeKey(11)), testEdgeName, signed)
	if err != nil {
		t.Fatal(err)
	}
	if got.Edge != c.Edge || !got.Root.Equal(c.Root) || got.Seq != 1 || !got.Key.Equal(c.Key) || !got.IssuedAt.Equal(rootIssued) {
		t.Fatalf("VerifyRootCert = %+v, want %+v", got, c)
	}
	if got.IssuedAt.Location() != time.UTC {
		t.Fatalf("issued_at is not UTC: %v", got.IssuedAt)
	}
}

func TestVerifyRootCertRefusals(t *testing.T) {
	must := mustSign(t)
	root, other := pubOf(edgeKey(11)), pubOf(edgeKey(12))
	raw := func(signer ed25519.PrivateKey, c RootCert) string {
		return must(signPayload(signer, rootCertContext, "root certificate", c))
	}
	with := func(f func(*RootCert)) RootCert {
		c := testCert()
		f(&c)
		return c
	}
	tests := []struct {
		name   string
		root   ed25519.PublicKey
		edge   string
		signed string
		want   error
	}{
		{"signed by another root", root, testEdgeName, raw(edgeKey(12), with(func(c *RootCert) { c.Root = other })), ErrGrantSignature},
		{"signed by another root naming this one", root, testEdgeName, raw(edgeKey(12), testCert()), ErrGrantSignature},
		{"names another root", root, testEdgeName, raw(edgeKey(11), with(func(c *RootCert) { c.Root = other })), ErrRootScope},
		{"another edge name", root, "edge-2.example", raw(edgeKey(11), testCert()), ErrRootScope},
		{"key is the root", root, testEdgeName, raw(edgeKey(11), with(func(c *RootCert) { c.Key = root })), ErrGrantMalformed},
		{"seq 0", root, testEdgeName, raw(edgeKey(11), with(func(c *RootCert) { c.Seq = 0 })), ErrGrantMalformed},
		{"edge name with a slash", root, "edge/1", raw(edgeKey(11), with(func(c *RootCert) { c.Edge = "edge/1" })), ErrGrantMalformed},
		{"edge name is an origin", root, "https://edge.example", raw(edgeKey(11), with(func(c *RootCert) { c.Edge = "https://edge.example" })), ErrGrantMalformed},
		{"edge name too long", root, strings.Repeat("a", 65), raw(edgeKey(11), with(func(c *RootCert) { c.Edge = strings.Repeat("a", 65) })), ErrGrantMalformed},
		{"empty edge name", root, "", raw(edgeKey(11), with(func(c *RootCert) { c.Edge = "" })), ErrGrantMalformed},
		{"short key", root, testEdgeName, raw(edgeKey(11), with(func(c *RootCert) { c.Key = c.Key[:31] })), ErrGrantMalformed},
		{"not signed", root, testEdgeName, base64.RawURLEncoding.EncodeToString([]byte("{}")), ErrGrantMalformed},
	}
	for name, small := range smallOrderKeys {
		tests = append(tests,
			struct {
				name   string
				root   ed25519.PublicKey
				edge   string
				signed string
				want   error
			}{"small-order key " + name, root, testEdgeName, raw(edgeKey(11), with(func(c *RootCert) { c.Key = small })), ErrGrantMalformed},
			struct {
				name   string
				root   ed25519.PublicKey
				edge   string
				signed string
				want   error
			}{"small-order root " + name, small, testEdgeName, forged(mustJSON(t, with(func(c *RootCert) { c.Root = small }))), ErrGrantMalformed},
		)
	}
	for _, tt := range tests {
		got, err := VerifyRootCert(tt.root, tt.edge, tt.signed)
		if !errors.Is(err, tt.want) {
			t.Errorf("%s: VerifyRootCert = %+v, %v, want %v", tt.name, got, err, tt.want)
		}
	}
	for _, c := range []RootCert{with(func(c *RootCert) { c.Key = root }), with(func(c *RootCert) { c.Seq = 0 }), with(func(c *RootCert) { c.Root = other })} {
		if _, err := SignRootCert(edgeKey(11), c); err == nil {
			t.Errorf("SignRootCert(%+v) signs", c)
		}
	}
}

func TestVerifyRootIntroRefusals(t *testing.T) {
	must := mustSign(t)
	key := pubOf(edgeKey(1))
	raw := func(signer ed25519.PrivateKey, i RootIntro) string {
		return must(signPayload(signer, rootIntroContext, "root introduction", i))
	}
	with := func(f func(*RootIntro)) RootIntro {
		i := testIntro()
		f(&i)
		return i
	}
	if got, err := VerifyRootIntro(key, must(SignRootIntro(edgeKey(1), testIntro()))); err != nil || got.Edge != testEdgeName || !got.Root.Equal(pubOf(edgeKey(11))) {
		t.Fatalf("VerifyRootIntro = %+v, %v", got, err)
	}
	tests := []struct {
		name   string
		key    ed25519.PublicKey
		signed string
		want   error
	}{
		{"signed by another key", key, raw(edgeKey(2), testIntro()), ErrGrantSignature},
		{"key is not the signer", pubOf(edgeKey(2)), raw(edgeKey(2), testIntro()), ErrRootScope},
		{"root is the key", key, raw(edgeKey(1), with(func(i *RootIntro) { i.Root = key })), ErrGrantMalformed},
		{"bad edge name", key, raw(edgeKey(1), with(func(i *RootIntro) { i.Edge = "edge 1" })), ErrGrantMalformed},
	}
	for name, small := range smallOrderKeys {
		tests = append(tests,
			struct {
				name   string
				key    ed25519.PublicKey
				signed string
				want   error
			}{"small-order root " + name, key, raw(edgeKey(1), with(func(i *RootIntro) { i.Root = small })), ErrGrantMalformed},
			struct {
				name   string
				key    ed25519.PublicKey
				signed string
				want   error
			}{"small-order key " + name, small, forged(mustJSON(t, with(func(i *RootIntro) { i.Key = small }))), ErrGrantMalformed},
		)
	}
	for _, tt := range tests {
		got, err := VerifyRootIntro(tt.key, tt.signed)
		if !errors.Is(err, tt.want) {
			t.Errorf("%s: VerifyRootIntro = %+v, %v, want %v", tt.name, got, err, tt.want)
		}
	}
}

func TestVerifyRootReady(t *testing.T) {
	must := mustSign(t)
	key, nonce := edgeKey(1), testNonce(2)
	cert := must(SignRootCert(edgeKey(11), testCert()))
	intro := must(SignRootIntro(key, testIntro()))
	sig, err := SignRootReady(key, noticeServer, noticeOrigin, nonce, cert, intro)
	if err != nil {
		t.Fatal(err)
	}
	if err = VerifyRootReady(pubOf(key), noticeServer, noticeOrigin, nonce, cert, intro, sig); err != nil {
		t.Fatalf("VerifyRootReady = %v", err)
	}
	noCert, err := SignRootReady(key, noticeServer, noticeOrigin, nonce, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = VerifyRootReady(pubOf(key), noticeServer, noticeOrigin, nonce, "", "", noCert); err != nil {
		t.Fatalf("VerifyRootReady with neither = %v", err)
	}
	for _, tt := range []struct {
		name           string
		key            ed25519.PublicKey
		server, origin string
		nonce          []byte
		cert, intro    string
		sig            []byte
	}{
		{"another key", pubOf(edgeKey(2)), noticeServer, noticeOrigin, nonce, cert, intro, sig},
		{"another server", pubOf(key), "aaaaaaaaaaaaaaaaaaaaaaaaaa", noticeOrigin, nonce, cert, intro, sig},
		{"another origin", pubOf(key), noticeServer, "https://edge2.example", nonce, cert, intro, sig},
		{"another nonce", pubOf(key), noticeServer, noticeOrigin, testNonce(3), cert, intro, sig},
		{"cert and intro swapped", pubOf(key), noticeServer, noticeOrigin, nonce, intro, cert, sig},
		{"cert dropped", pubOf(key), noticeServer, noticeOrigin, nonce, "", intro, sig},
		{"cert moved into intro", pubOf(key), noticeServer, noticeOrigin, nonce, "", cert + intro, sig},
		{"neither, under a signature over both", pubOf(key), noticeServer, noticeOrigin, nonce, "", "", sig},
		{"no signature", pubOf(key), noticeServer, noticeOrigin, nonce, cert, intro, nil},
		{"short nonce", pubOf(key), noticeServer, noticeOrigin, nonce[1:], cert, intro, sig},
		{"cert too long", pubOf(key), noticeServer, noticeOrigin, nonce, strings.Repeat("a", MaxGrantSize+1), intro, sig},
		{"small-order key", smallOrderKeys["identity"], noticeServer, noticeOrigin, nonce, cert, intro,
			append(append([]byte{1}, make([]byte, 31)...), make([]byte, 32)...)},
	} {
		if err := VerifyRootReady(tt.key, tt.server, tt.origin, tt.nonce, tt.cert, tt.intro, tt.sig); err == nil {
			t.Errorf("%s: VerifyRootReady accepts", tt.name)
		}
	}
	if _, err := SignRootReady(key, noticeServer, "https://edge.example\x00x", nonce, cert, intro); err == nil {
		t.Error("SignRootReady signs an origin holding a NUL byte")
	}
}

// TestRootTokenOneSpelling refuses a certificate or introduction respelled
// without its signer's key: base64 decoding skips CR and LF, and a
// certificate is compared byte for byte.
func TestRootTokenOneSpelling(t *testing.T) {
	must := mustSign(t)
	key, nonce := edgeKey(1), testNonce(2)
	cert := must(SignRootCert(edgeKey(11), testCert()))
	intro := must(SignRootIntro(key, testIntro()))
	for _, respell := range []func(string) string{
		func(s string) string { return s[:10] + "\n" + s[10:] },
		func(s string) string { return s[:10] + "\r\n" + s[10:] },
		func(s string) string { return s + "\n" },
		func(s string) string { return strings.Replace(s, ".", "\r.", 1) },
		func(s string) string { return s[:10] + "=" + s[10:] },
	} {
		wrappedCert, wrappedIntro := respell(cert), respell(intro)
		if _, err := VerifyRootCert(pubOf(edgeKey(11)), testEdgeName, wrappedCert); !errors.Is(err, ErrGrantMalformed) {
			t.Errorf("VerifyRootCert(%q) = %v, want %v", wrappedCert, err, ErrGrantMalformed)
		}
		if _, err := VerifyRootIntro(pubOf(key), wrappedIntro); !errors.Is(err, ErrGrantMalformed) {
			t.Errorf("VerifyRootIntro(%q) = %v, want %v", wrappedIntro, err, ErrGrantMalformed)
		}
		sig := ed25519.Sign(key, rootReadyMessage(noticeServer, noticeOrigin, nonce, wrappedCert, wrappedIntro))
		if err := VerifyRootReady(pubOf(key), noticeServer, noticeOrigin, nonce, wrappedCert, wrappedIntro, sig); err == nil {
			t.Errorf("VerifyRootReady accepts %q and %q", wrappedCert, wrappedIntro)
		}
		if _, err := SignRootReady(key, noticeServer, noticeOrigin, nonce, wrappedCert, wrappedIntro); err == nil {
			t.Errorf("SignRootReady signs %q and %q", wrappedCert, wrappedIntro)
		}
	}
}

// TestRootPayloadOneSpelling refuses a correctly signed certificate or
// introduction whose JSON is not what its signer writes: Go's decoder
// matches keys without case and keeps the last duplicate, so jq would
// read another key, root or number from the same signed bytes.
func TestRootPayloadOneSpelling(t *testing.T) {
	must := mustSign(t)
	b64 := func(k ed25519.PublicKey) string { return base64.StdEncoding.EncodeToString(k) }
	root, key, other := b64(pubOf(edgeKey(11))), b64(pubOf(edgeKey(1))), b64(pubOf(edgeKey(2)))
	head := `{"edge":"` + testEdgeName + `","root":"` + root + `","seq":1,"key":"` + key + `"`
	for name, payload := range map[string]string{
		"key and KEY":       head + `,"issued_at":"2026-12-04T12:00:00Z","KEY":"` + other + `"}`,
		"duplicate seq":     head + `,"issued_at":"2026-12-04T12:00:00Z","seq":2}`,
		"unknown field":     head + `,"issued_at":"2026-12-04T12:00:00Z","extra":1}`,
		"non-UTC issued_at": head + `,"issued_at":"2026-12-04T13:00:00+01:00"}`,
	} {
		signed := must(signPayload(edgeKey(11), rootCertContext, "root certificate", json.RawMessage(payload)))
		if c, err := VerifyRootCert(pubOf(edgeKey(11)), testEdgeName, signed); !errors.Is(err, ErrGrantMalformed) {
			t.Errorf("%s: VerifyRootCert = %+v, %v, want %v", name, c, err, ErrGrantMalformed)
		}
	}
	head = `{"edge":"` + testEdgeName + `","key":"` + key + `","root":"` + root + `"`
	for name, payload := range map[string]string{
		"root and ROOT":     head + `,"issued_at":"2026-12-04T12:00:00Z","ROOT":"` + other + `"}`,
		"duplicate root":    head + `,"issued_at":"2026-12-04T12:00:00Z","root":"` + other + `"}`,
		"unknown field":     head + `,"issued_at":"2026-12-04T12:00:00Z","extra":1}`,
		"non-UTC issued_at": head + `,"issued_at":"2026-12-04T13:00:00+01:00"}`,
	} {
		signed := must(signPayload(edgeKey(1), rootIntroContext, "root introduction", json.RawMessage(payload)))
		if i, err := VerifyRootIntro(pubOf(edgeKey(1)), signed); !errors.Is(err, ErrGrantMalformed) {
			t.Errorf("%s: VerifyRootIntro = %+v, %v, want %v", name, i, err, ErrGrantMalformed)
		}
	}
}

// TestRootFixtures keeps the encodings of a certificate, an introduction
// and a root-ready signature: an edge, a server and the offline machine
// that certifies keys run different builds, so what a build signs never
// changes and every later build verifies it. The keys come from fixed
// throwaway seeds.
func TestRootFixtures(t *testing.T) {
	must := mustSign(t)
	read := func(name string) string {
		data, err := os.ReadFile("testdata/v1/root/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(bytes.TrimSpace(data))
	}
	cert, intro := read("cert.txt"), read("intro.txt")
	if got := must(SignRootCert(edgeKey(11), testCert())); got != cert {
		t.Errorf("SignRootCert = %s, want the fixture %s", got, cert)
	}
	if got := must(SignRootIntro(edgeKey(1), testIntro())); got != intro {
		t.Errorf("SignRootIntro = %s, want the fixture %s", got, intro)
	}
	if c, err := VerifyRootCert(pubOf(edgeKey(11)), testEdgeName, cert); err != nil || c.Seq != 1 || !c.Key.Equal(pubOf(edgeKey(1))) {
		t.Errorf("VerifyRootCert(fixture) = %+v, %v", c, err)
	}
	if i, err := VerifyRootIntro(pubOf(edgeKey(1)), intro); err != nil || !i.Root.Equal(pubOf(edgeKey(11))) {
		t.Errorf("VerifyRootIntro(fixture) = %+v, %v", i, err)
	}
	ready, err := SignRootReady(edgeKey(1), noticeServer, noticeOrigin, testNonce(2), cert, intro)
	if err != nil {
		t.Fatal(err)
	}
	if got := base64.StdEncoding.EncodeToString(ready); got != read("ready.txt") {
		t.Errorf("SignRootReady = %s, want the fixture %s", got, read("ready.txt"))
	}
	fixture, err := base64.StdEncoding.DecodeString(read("ready.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyRootReady(pubOf(edgeKey(1)), noticeServer, noticeOrigin, testNonce(2), cert, intro, fixture); err != nil {
		t.Errorf("VerifyRootReady(fixture) = %v", err)
	}
}
