package edgeproto

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func edgeKey(seed byte) ed25519.PrivateKey {
	s := make([]byte, ed25519.SeedSize)
	s[0] = seed
	return ed25519.NewKeyFromSeed(s)
}

func testGrant(t *testing.T, now time.Time) Grant {
	t.Helper()
	return Grant{
		Issuer:      testOrigin,
		ServerID:    ServerID(seedSigner(t, 1).PublicKey()),
		ConnID:      strings.Repeat("ab", 16),
		Kind:        KindSSH,
		Account:     Account{Provider: ProviderGitHub, Subject: "1001", Login: "octo-fake"},
		DeviceID:    "dev-fake-1",
		DeviceKey:   DeviceKeyLine(seedSigner(t, 9).PublicKey()),
		DeviceLabel: "laptop",
		IssuedAt:    now,
		ExpiresAt:   now.Add(GrantTTL),
	}
}

func scopeOf(g Grant) GrantScope {
	return GrantScope{Issuer: g.Issuer, ServerID: g.ServerID, ConnID: g.ConnID, Kind: g.Kind}
}

func TestGrantRoundTrip(t *testing.T) {
	now := time.Date(2026, 9, 27, 12, 0, 0, 0, time.FixedZone("x", 3600))
	g := testGrant(t, now)
	signed, err := SignGrant(edgeKey(1), g)
	if err != nil {
		t.Fatal(err)
	}
	got, err := VerifyGrant(edgeKey(1).Public().(ed25519.PublicKey), signed, scopeOf(g), now)
	if err != nil {
		t.Fatal(err)
	}
	if !got.IssuedAt.Equal(g.IssuedAt) || got.Issuer != g.Issuer || got.Account != g.Account || got.DeviceKey != g.DeviceKey || got.DeviceID != g.DeviceID {
		t.Fatalf("round trip = %+v, want %+v", got, g)
	}

	payload, _, _ := strings.Cut(signed, ".")
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"issued_at":"2026-09-27T11:00:00Z"`) {
		t.Fatalf("payload times are not UTC: %s", raw)
	}
}

func TestVerifyGrantRefusals(t *testing.T) {
	now := time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC)
	pub := edgeKey(1).Public().(ed25519.PublicKey)
	g := testGrant(t, now)
	signed, err := SignGrant(edgeKey(1), g)
	if err != nil {
		t.Fatal(err)
	}
	forged, err := SignGrant(edgeKey(2), g)
	if err != nil {
		t.Fatal(err)
	}
	payload, sig, _ := strings.Cut(signed, ".")
	rawSig, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		t.Fatal(err)
	}
	shortSig := payload + "." + base64.RawURLEncoding.EncodeToString(rawSig[:ed25519.SignatureSize-1])

	tampered := g
	tampered.Account.Subject = "2002"
	tamperedJSON, err := json.Marshal(tampered)
	if err != nil {
		t.Fatal(err)
	}
	swapped := base64.RawURLEncoding.EncodeToString(tamperedJSON) + "." + sig

	otherIssuer := scopeOf(g)
	otherIssuer.Issuer = "https://other-edge.example"
	otherServer := scopeOf(g)
	otherServer.ServerID = ServerID(seedSigner(t, 2).PublicKey())
	otherConn := scopeOf(g)
	otherConn.ConnID = strings.Repeat("cd", 16)
	otherKind := scopeOf(g)
	otherKind.Kind = KindClaim

	tests := []struct {
		name   string
		signed string
		scope  GrantScope
		now    time.Time
		want   error
	}{
		{"valid at issue", signed, scopeOf(g), now, nil},
		{"valid within skew after expiry", signed, scopeOf(g), now.Add(GrantTTL + ClockSkew), nil},
		{"valid within skew before issue", signed, scopeOf(g), now.Add(-ClockSkew), nil},
		{"expired", signed, scopeOf(g), now.Add(GrantTTL + ClockSkew + time.Second), ErrGrantExpired},
		{"not yet valid", signed, scopeOf(g), now.Add(-ClockSkew - time.Second), ErrGrantNotYetValid},
		{"forged by another key", forged, scopeOf(g), now, ErrGrantSignature},
		{"payload swapped under signature", swapped, scopeOf(g), now, ErrGrantSignature},
		{"wrong issuer", signed, otherIssuer, now, ErrGrantIssuer},
		{"wrong server", signed, otherServer, now, ErrGrantServer},
		{"wrong connection", signed, otherConn, now, ErrGrantConn},
		{"wrong kind", signed, otherKind, now, ErrGrantKind},
		{"no signature", payload, scopeOf(g), now, ErrGrantMalformed},
		{"bad base64", payload + ".!!!", scopeOf(g), now, ErrGrantMalformed},
		{"truncated signature", shortSig, scopeOf(g), now, ErrGrantSignature},
		{"extra segment", signed + ".x", scopeOf(g), now, ErrGrantMalformed},
		{"oversize", strings.Repeat("a", MaxGrantSize+1), scopeOf(g), now, ErrGrantMalformed},
		{"empty", "", scopeOf(g), now, ErrGrantMalformed},
	}
	for _, tt := range tests {
		_, err := VerifyGrant(pub, tt.signed, tt.scope, tt.now)
		if tt.want == nil && err != nil || tt.want != nil && !errors.Is(err, tt.want) {
			t.Errorf("%s: VerifyGrant = %v, want %v", tt.name, err, tt.want)
		}
	}

	if _, err := VerifyGrant(pub[:16], signed, scopeOf(g), now); err == nil {
		t.Fatal("VerifyGrant accepted a short edge key")
	}
}

// A grant the edge signed but whose content is invalid is still refused,
// and SignGrant refuses to produce it in the first place.
func TestGrantContentRules(t *testing.T) {
	now := time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC)
	priv := edgeKey(1)
	pub := priv.Public().(ed25519.PublicKey)
	rsaKey := "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAAAgQC0"

	tests := []struct {
		name   string
		mutate func(*Grant)
		ok     bool
	}{
		{"ssh grant", func(*Grant) {}, true},
		{"claim grant", func(g *Grant) { g.Kind = KindClaim }, true},
		{"claim grant without key", func(g *Grant) { g.Kind, g.DeviceKey = KindClaim, "" }, false},
		{"ssh grant without key", func(g *Grant) { g.DeviceKey = "" }, false},
		{"ssh grant with unparseable key", func(g *Grant) { g.DeviceKey = "ssh-ed25519 !!!" }, false},
		{"ssh grant with rsa key", func(g *Grant) { g.DeviceKey = rsaKey }, false},
		{"web grant, a kind no longer signed", func(g *Grant) { g.Kind, g.DeviceKey = "web", "" }, false},
		{"unknown kind", func(g *Grant) { g.Kind = "admin" }, false},
		{"lifetime over TTL", func(g *Grant) { g.ExpiresAt = g.IssuedAt.Add(GrantTTL + time.Second) }, false},
		{"expires before issue", func(g *Grant) { g.ExpiresAt = g.IssuedAt.Add(-time.Second) }, false},
		{"zero issue time", func(g *Grant) { g.IssuedAt = time.Time{} }, false},
		{"no issuer", func(g *Grant) { g.Issuer = "" }, false},
		{"issuer with a path", func(g *Grant) { g.Issuer = testOrigin + "/v1" }, false},
		{"issuer not canonical", func(g *Grant) { g.Issuer = "https://EDGE.example" }, false},
		{"bad server id", func(g *Grant) { g.ServerID = "short" }, false},
		{"bad conn id", func(g *Grant) { g.ConnID = "../x" }, false},
		{"no device id", func(g *Grant) { g.DeviceID = "" }, false},
		{"escape in label", func(g *Grant) { g.DeviceLabel = "\x1b]0;x\x07" }, false},
		{"invalid account", func(g *Grant) { g.Account.Provider = "" }, false},
		{"google account", func(g *Grant) { g.Account = Account{Provider: "google", Subject: "fake-sub"} }, false},
	}
	for _, tt := range tests {
		g := testGrant(t, now)
		tt.mutate(&g)
		signed, err := SignGrant(priv, g)
		if (err == nil) != tt.ok {
			t.Errorf("%s: SignGrant = %v, want ok %v", tt.name, err, tt.ok)
		}
		if tt.ok {
			if _, verr := VerifyGrant(pub, signed, scopeOf(g), now); verr != nil {
				t.Errorf("%s: VerifyGrant = %v", tt.name, verr)
			}
			continue
		}
		// Sign the invalid payload directly, as a buggy or hostile edge would.
		payload, err := json.Marshal(g)
		if err != nil {
			t.Fatal(err)
		}
		raw := base64.RawURLEncoding.EncodeToString(payload) + "." +
			base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, append([]byte(grantContext), payload...)))
		_, err = VerifyGrant(pub, raw, scopeOf(g), now)
		if !errors.Is(err, ErrGrantMalformed) {
			t.Errorf("%s: VerifyGrant of edge-signed invalid grant = %v", tt.name, err)
		}
		// An earlier edge that signs a Google account in is told why.
		if g.Account.Provider == "google" && (err == nil || !strings.Contains(err.Error(), `sign-in provider "google" is not supported: Cloudfield signs in with GitHub only`)) {
			t.Errorf("%s: VerifyGrant = %v, want the reason", tt.name, err)
		}
	}
}

// The grant signature is domain-separated from anything else an Ed25519
// key could sign: it is not valid over the bare payload.
func TestGrantSignatureIsDomainSeparated(t *testing.T) {
	now := time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC)
	signed, err := SignGrant(edgeKey(1), testGrant(t, now))
	if err != nil {
		t.Fatal(err)
	}
	encPayload, encSig, _ := strings.Cut(signed, ".")
	payload, _ := base64.RawURLEncoding.DecodeString(encPayload)
	sig, _ := base64.RawURLEncoding.DecodeString(encSig)
	if ed25519.Verify(edgeKey(1).Public().(ed25519.PublicKey), payload, sig) {
		t.Fatal("grant signature verifies over the bare payload")
	}
}

func TestEdgeKeyFingerprint(t *testing.T) {
	pub := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)).Public().(ed25519.PublicKey)
	// Same value ssh-keygen -l prints for this key.
	if got, want := EdgeKeyFingerprint(pub), "SHA256:tAXFyTXI8xtDaujAEcwJslAYc9/6FKcUkd2Lw0xDhPo"; got != want {
		t.Fatalf("EdgeKeyFingerprint = %q, want %q", got, want)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	if EdgeKeyFingerprint(pub) != ssh.FingerprintSHA256(sshPub) {
		t.Fatal("EdgeKeyFingerprint differs from ssh.FingerprintSHA256")
	}
	if EdgeKeyFingerprint(pub) == EdgeKeyFingerprint(edgeKey(1).Public().(ed25519.PublicKey)) {
		t.Fatal("two keys share a fingerprint")
	}
}

// TestSignedObjectsAreDomainSeparated signs a grant, a regional pass, a
// connector assertion, a notice list, a root certificate, a root
// introduction, a root-ready signature and a signed frame with one edge
// key, and an enrollment and a server frame with the same private key as a
// host key, and presents each
// signature to every verifier: only its own accepts it. A verifier of the
// signed-token form refuses another object's bytes, its own context
// stripped, at the signature. Each message starts with its own context,
// and no context is a prefix of another.
func TestSignedObjectsAreDomainSeparated(t *testing.T) {
	key, host, now, nonce := edgeKey(1), seedSigner(t, 1), time.Now(), testNonce(2)
	pub, server := key.Public().(ed25519.PublicKey), ServerID(seedSigner(t, 1).PublicKey())
	contexts := []string{grantContext, regionalPassContext, assertionContext, noticesContext, enrollContext,
		rootCertContext, rootIntroContext, rootReadyContext, frameContext, serverFrameContext}
	for i, a := range contexts {
		for j, b := range contexts {
			if i != j && strings.HasPrefix(a, b) || !strings.HasSuffix(a, "\x00") {
				t.Fatalf("context %q is not prefix-free beside %q, or does not end in NUL", a, b)
			}
		}
	}

	g, p := testGrant(t, now), testPass(now)
	a := ConnectorAssertion{Issuer: testOrigin, ServerID: server, Nonce: strings.Repeat("cd", 16), Account: g.Account,
		ClientID: "https://client.example/client.json", Challenge: "challenge", IssuedAt: now, ExpiresAt: now.Add(ConnectorAssertionTTL)}
	type signed struct {
		name      string
		ctx       string
		msg, sig  []byte
		verify    func(msgAfterContext, sig []byte) error
		tokenForm bool
	}
	token := func(msg, sig []byte) string {
		return base64.RawURLEncoding.EncodeToString(msg) + "." + base64.RawURLEncoding.EncodeToString(sig)
	}
	must := func(tok string, err error) string {
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	fromToken := func(ctx, tok string) (msg, sig []byte) {
		payload, sig, err := splitSigned(tok)
		if err != nil {
			t.Fatal(err)
		}
		return append([]byte(ctx), payload...), sig
	}
	objects := []signed{
		{name: "grant", ctx: grantContext, tokenForm: true, verify: func(m, s []byte) error {
			_, err := VerifyGrant(pub, token(m, s), scopeOf(g), now)
			return err
		}},
		{name: "regional pass", ctx: regionalPassContext, tokenForm: true, verify: func(m, s []byte) error {
			_, err := VerifyRegionalPass(pub, token(m, s), passScope(p), now)
			return err
		}},
		{name: "connector assertion", ctx: assertionContext, tokenForm: true, verify: func(m, s []byte) error {
			_, err := VerifyConnectorAssertion(pub, token(m, s), testOrigin, server, a.ClientID, a.Challenge, "", now)
			return err
		}},
		{name: "notices", ctx: noticesContext, verify: func(_, s []byte) error {
			return VerifyNotices(pub, server, testOrigin, nonce, testNotices(), s)
		}},
		{name: "enrollment", ctx: enrollContext, verify: func(_, s []byte) error {
			_, err := VerifyEnrollment(host.PublicKey(), testOrigin, nonce, ssh.Marshal(ssh.Signature{Format: ssh.KeyAlgoED25519, Blob: s}))
			return err
		}},
		{name: "root certificate", ctx: rootCertContext, tokenForm: true, verify: func(m, s []byte) error {
			_, err := VerifyRootCert(pub, testEdgeName, token(m, s))
			return err
		}},
		{name: "root introduction", ctx: rootIntroContext, tokenForm: true, verify: func(m, s []byte) error {
			_, err := VerifyRootIntro(pub, token(m, s))
			return err
		}},
		{name: "root ready", ctx: rootReadyContext, verify: func(_, s []byte) error {
			return VerifyRootReady(pub, server, testOrigin, nonce, "cert", "intro", s)
		}},
		{name: "frame", ctx: frameContext, verify: func(_, s []byte) error {
			_, err := VerifyFrame(pub, server, testOrigin, nonce, frameProtocol, frameSeq, envelopeOf(frameSeq,
				base64.StdEncoding.EncodeToString(testFrame), base64.StdEncoding.EncodeToString(s)))
			return err
		}},
		{name: "server frame", ctx: serverFrameContext, verify: func(_, s []byte) error {
			_, err := VerifyServerFrame(host.PublicKey(), testOrigin, nonce, testTranscript(), frameProtocol, frameSeq, serverEnvelopeOf(frameSeq,
				base64.StdEncoding.EncodeToString(testFrame), base64.StdEncoding.EncodeToString(ssh.Marshal(ssh.Signature{Format: ssh.KeyAlgoED25519, Blob: s}))))
			return err
		}},
	}
	objects[0].msg, objects[0].sig = fromToken(grantContext, must(SignGrant(key, g)))
	objects[1].msg, objects[1].sig = fromToken(regionalPassContext, must(SignRegionalPass(key, p)))
	objects[2].msg, objects[2].sig = fromToken(assertionContext, must(SignConnectorAssertion(key, a)))
	objects[3].msg, objects[3].sig = noticesMessage(server, testOrigin, nonce, testNotices()), SignNotices(key, server, testOrigin, nonce, testNotices())
	enrollment, err := SignEnrollment(host, testOrigin, nonce)
	if err != nil {
		t.Fatal(err)
	}
	var sshSig ssh.Signature
	if err = ssh.Unmarshal(enrollment, &sshSig); err != nil {
		t.Fatal(err)
	}
	if objects[4].msg, err = EnrollmentMessage(testOrigin, server, nonce); err != nil {
		t.Fatal(err)
	}
	objects[4].sig = sshSig.Blob
	cert := RootCert{Edge: testEdgeName, Root: pub, Seq: 1, Key: pubOf(edgeKey(2)), IssuedAt: now}
	objects[5].msg, objects[5].sig = fromToken(rootCertContext, must(SignRootCert(key, cert)))
	intro := RootIntro{Edge: testEdgeName, Key: pub, Root: pubOf(edgeKey(2)), IssuedAt: now}
	objects[6].msg, objects[6].sig = fromToken(rootIntroContext, must(SignRootIntro(key, intro)))
	objects[7].msg = rootReadyMessage(server, testOrigin, nonce, "cert", "intro")
	if objects[7].sig, err = SignRootReady(key, server, testOrigin, nonce, "cert", "intro"); err != nil {
		t.Fatal(err)
	}
	objects[8].msg = frameMessage(server, testOrigin, nonce, frameProtocol, frameSeq, testFrame)
	env, err := SignFrame(key, server, testOrigin, nonce, frameProtocol, frameSeq, testFrame)
	if err != nil {
		t.Fatal(err)
	}
	var frame signedFrame
	if err = json.Unmarshal(env, &frame); err != nil {
		t.Fatal(err)
	}
	objects[8].sig = frame.Sig
	objects[9].msg = serverFrameMessage(hostKeyKind, server, testOrigin, nonce, testTranscript(), frameProtocol, frameSeq, testFrame)
	if env, err = SignServerFrame(host, testOrigin, nonce, testTranscript(), frameProtocol, frameSeq, testFrame); err != nil {
		t.Fatal(err)
	}
	if frame, err = decodeSignedFrame(env); err != nil {
		t.Fatal(err)
	}
	serverSig, err := parseHostKeySignature("frame", frame.Sig)
	if err != nil {
		t.Fatal(err)
	}
	objects[9].sig = serverSig.Blob

	for _, o := range objects {
		if !strings.HasPrefix(string(o.msg), o.ctx) || !ed25519.Verify(pub, o.msg, o.sig) {
			t.Fatalf("%s: the message does not start with its context or is not signed by the key", o.name)
		}
		for _, v := range objects {
			err := v.verify(o.msg[len(o.ctx):], o.sig)
			switch {
			case o.name == v.name && err != nil:
				t.Errorf("the %s verifier refuses its own object: %v", v.name, err)
			case o.name != v.name && err == nil:
				t.Errorf("the %s verifier accepts a %s", v.name, o.name)
			case o.name != v.name && v.tokenForm && !errors.Is(err, ErrGrantSignature):
				t.Errorf("the %s verifier refuses a %s with %v, not at the signature", v.name, o.name, err)
			}
		}
	}
}
