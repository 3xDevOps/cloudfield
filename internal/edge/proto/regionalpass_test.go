package edgeproto

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

const testRelay = "https://relay.example"

func testPass(now time.Time) RegionalPass {
	return RegionalPass{Relay: testRelay, ConnID: strings.Repeat("ab", 16), Side: SideServer, IssuedAt: now, ExpiresAt: now.Add(GrantTTL)}
}

func passScope(p RegionalPass) RegionalPassScope {
	return RegionalPassScope{Relay: p.Relay, ConnID: p.ConnID, Side: p.Side}
}

func TestRegionalPassRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.FixedZone("x", 3600))
	p := testPass(now)
	signed, err := SignRegionalPass(edgeKey(1), p)
	if err != nil {
		t.Fatal(err)
	}
	pub := edgeKey(1).Public().(ed25519.PublicKey)
	for _, side := range []string{SideServer, ""} {
		scope := passScope(p)
		scope.Side = side
		got, verr := VerifyRegionalPass(pub, signed, scope, now)
		if verr != nil {
			t.Fatalf("side %q: %v", side, verr)
		}
		if got.Relay != p.Relay || got.ConnID != p.ConnID || got.Side != SideServer || !got.IssuedAt.Equal(p.IssuedAt) || !got.ExpiresAt.Equal(p.ExpiresAt) {
			t.Fatalf("round trip = %+v, want %+v", got, p)
		}
	}
	payload, _, _ := strings.Cut(signed, ".")
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"issued_at":"2026-12-01T11:00:00Z"`) {
		t.Fatalf("payload times are not UTC: %s", raw)
	}
}

func TestVerifyRegionalPassRefusals(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	pub := edgeKey(1).Public().(ed25519.PublicKey)
	p := testPass(now)
	signed, err := SignRegionalPass(edgeKey(1), p)
	if err != nil {
		t.Fatal(err)
	}
	forged, err := SignRegionalPass(edgeKey(2), p)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := SignGrant(edgeKey(1), testGrant(t, now))
	if err != nil {
		t.Fatal(err)
	}
	payload, _, _ := strings.Cut(signed, ".")

	otherRelay, otherConn, otherSide := passScope(p), passScope(p), passScope(p)
	otherRelay.Relay = "https://relay2.example"
	otherConn.ConnID = strings.Repeat("cd", 16)
	otherSide.Side = SideClient

	tests := []struct {
		name   string
		signed string
		scope  RegionalPassScope
		now    time.Time
		want   error
	}{
		{"valid at issue", signed, passScope(p), now, nil},
		{"valid within skew after expiry", signed, passScope(p), now.Add(GrantTTL + ClockSkew), nil},
		{"valid within skew before issue", signed, passScope(p), now.Add(-ClockSkew), nil},
		{"expired", signed, passScope(p), now.Add(GrantTTL + ClockSkew + time.Second), ErrPassExpired},
		{"not yet valid", signed, passScope(p), now.Add(-ClockSkew - time.Second), ErrPassNotYetValid},
		{"signed by another key", forged, passScope(p), now, ErrGrantSignature},
		{"another relay", signed, otherRelay, now, ErrPassScope},
		{"another connection", signed, otherConn, now, ErrPassScope},
		{"another side", signed, otherSide, now, ErrPassScope},
		{"a grant offered as a pass", grant, passScope(p), now, ErrGrantSignature},
		{"no signature", payload, passScope(p), now, ErrGrantMalformed},
		{"empty", "", passScope(p), now, ErrGrantMalformed},
	}
	for _, tt := range tests {
		_, verr := VerifyRegionalPass(pub, tt.signed, tt.scope, tt.now)
		if tt.want == nil && verr != nil || tt.want != nil && !errors.Is(verr, tt.want) {
			t.Errorf("%s: VerifyRegionalPass = %v, want %v", tt.name, verr, tt.want)
		}
	}

	g := testGrant(t, now)
	if _, err := VerifyGrant(pub, signed, scopeOf(g), now); !errors.Is(err, ErrGrantSignature) {
		t.Errorf("a pass offered as a grant: VerifyGrant = %v, want %v", err, ErrGrantSignature)
	}
}

// A client reads the connection id from the pass to build the path it
// dials, so an id that could change the path is refused, and so is a pass
// without a signature or longer than a verifier takes.
func TestRegionalPassConn(t *testing.T) {
	p := testPass(time.Now())
	signed, err := SignRegionalPass(edgeKey(1), p)
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := RegionalPassConn(signed); !ok || id != p.ConnID {
		t.Fatalf("RegionalPassConn = %q, %v, want %q", id, ok, p.ConnID)
	}
	unsigned, _, _ := strings.Cut(signed, ".")
	for name, bad := range map[string]string{
		"that is empty":       "",
		"not in base64":       "not base64!",
		"without a signature": unsigned,
		"too long":            base64.RawURLEncoding.EncodeToString([]byte(`{"conn_id":"`+p.ConnID+`","pad":"`+strings.Repeat("x", MaxGrantSize)+`"}`)) + ".sig",
		"whose id is a path":  base64.RawURLEncoding.EncodeToString([]byte(`{"conn_id":"../../v1/edge"}`)) + ".sig",
	} {
		if id, ok := RegionalPassConn(bad); ok {
			t.Errorf("RegionalPassConn of a pass %s = %q, want none", name, id)
		}
	}
}

// A pass the edge signed but whose content is invalid is refused, and
// SignRegionalPass refuses to produce it in the first place.
func TestRegionalPassContentRules(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	priv := edgeKey(1)
	tests := []struct {
		name   string
		mutate func(*RegionalPass)
	}{
		{"relay not canonical", func(p *RegionalPass) { p.Relay = "https://RELAY.example" }},
		{"relay with the default port", func(p *RegionalPass) { p.Relay = testRelay + ":443" }},
		{"relay address not in standard form", func(p *RegionalPass) { p.Relay = "https://[2001:db8:0::1]" }},
		{"relay with a path", func(p *RegionalPass) { p.Relay = testRelay + "/v1" }},
		{"plain http relay", func(p *RegionalPass) { p.Relay = "http://relay.example" }},
		{"bad conn id", func(p *RegionalPass) { p.ConnID = "../x" }},
		{"unknown side", func(p *RegionalPass) { p.Side = "both" }},
		{"lifetime over TTL", func(p *RegionalPass) { p.ExpiresAt = p.IssuedAt.Add(GrantTTL + time.Second) }},
		{"expires before issue", func(p *RegionalPass) { p.ExpiresAt = p.IssuedAt.Add(-time.Second) }},
		{"zero issue time", func(p *RegionalPass) { p.IssuedAt = time.Time{} }},
	}
	for _, tt := range tests {
		p := testPass(now)
		tt.mutate(&p)
		if _, err := SignRegionalPass(priv, p); err == nil {
			t.Errorf("%s: SignRegionalPass signed it", tt.name)
		}
		payload, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		raw := base64.RawURLEncoding.EncodeToString(payload) + "." +
			base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, append([]byte(regionalPassContext), payload...)))
		if _, verr := VerifyRegionalPass(priv.Public().(ed25519.PublicKey), raw, passScope(p), now); !errors.Is(verr, ErrGrantMalformed) {
			t.Errorf("%s: VerifyRegionalPass of an edge-signed invalid pass = %v", tt.name, verr)
		}
	}
}

// A pass from a later edge may carry members this build does not know. It
// still verifies, so an edge and its regional relays upgrade in either
// order.
func TestRegionalPassWithUnknownMembers(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	p := testPass(now)
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	payload := append(bytes.TrimSuffix(data, []byte("}")), `,"region":{"name":"eu"}}`...)
	signed := base64.RawURLEncoding.EncodeToString(payload) + "." +
		base64.RawURLEncoding.EncodeToString(ed25519.Sign(edgeKey(1), append([]byte(regionalPassContext), payload...)))
	if got, verr := VerifyRegionalPass(edgeKey(1).Public().(ed25519.PublicKey), signed, passScope(p), now); verr != nil || got != p {
		t.Fatalf("VerifyRegionalPass = %+v, %v, want %+v", got, verr, p)
	}
}

// TestRegionalPassFixture keeps the pass encoding of protocol version 1:
// an edge and a regional relay of different builds must agree on it, so
// the pass a build signs never changes and every later build verifies it.
func TestRegionalPassFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/v1/regional/pass.txt")
	if err != nil {
		t.Fatal(err)
	}
	fixture := string(bytes.TrimSpace(data))
	issued := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	want := RegionalPass{Relay: testRelay, ConnID: "84535b44d88d7b5ddcfbe645e6053415", Side: SideClient, IssuedAt: issued, ExpiresAt: issued.Add(GrantTTL)}
	signed, err := SignRegionalPass(edgeKey(1), want)
	if err != nil {
		t.Fatal(err)
	}
	if signed != fixture {
		t.Errorf("SignRegionalPass = %s, want the fixture %s", signed, fixture)
	}
	got, err := VerifyRegionalPass(edgeKey(1).Public().(ed25519.PublicKey), fixture, passScope(want), issued)
	if err != nil || got != want {
		t.Errorf("VerifyRegionalPass(fixture) = %+v, %v, want %+v", got, err, want)
	}
}

// TestRegionalInfoFixture keeps the field names of the regional relay's
// info body, which an edge of another build reads: info.json as a relay
// before Fingerprints writes it, info-two-keys.json as a relay holding two
// keys does, with the first in the field older edges read.
func TestRegionalInfoFixture(t *testing.T) {
	k1, k2 := EdgeKeyFingerprint(edgeKey(1).Public().(ed25519.PublicKey)), EdgeKeyFingerprint(edgeKey(2).Public().(ed25519.PublicKey))
	for file, want := range map[string]RegionalInfo{
		"info.json": {Release: "v0.0.0-test", Origin: testRelay, Fingerprint: k1,
			Time: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), Draining: true, RelayedBytes: 12345},
		"info-two-keys.json": {Release: "v0.0.0-test", Origin: testRelay, Fingerprint: k1, Fingerprints: []string{k1, k2},
			Time: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), RelayedBytes: 12345},
	} {
		data, err := os.ReadFile("testdata/v1/regional/" + file)
		if err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, bytes.TrimSpace(data)) {
			t.Errorf("RegionalInfo encodes as\n%s\nwant the fixture %s\n%s", got, file, data)
		}
		var back RegionalInfo
		if err := json.Unmarshal(data, &back); err != nil || !reflect.DeepEqual(back, want) {
			t.Errorf("%s decodes as %+v, %v, want %+v", file, back, err, want)
		}
	}
}

// TestRegionalInfoCheck accepts a relay that holds this edge's key alone
// or beside another, in either order, and refuses one that holds neither.
// A relay before Fingerprints is read by Fingerprint alone.
func TestRegionalInfoCheck(t *testing.T) {
	a, b, c := edgeKey(1).Public().(ed25519.PublicKey), edgeKey(2).Public().(ed25519.PublicKey), edgeKey(3).Public().(ed25519.PublicKey)
	fa, fb := EdgeKeyFingerprint(a), EdgeKeyFingerprint(b)
	info := func(fps ...string) RegionalInfo {
		return RegionalInfo{Origin: testRelay, Fingerprint: fps[0], Fingerprints: fps}
	}
	older := RegionalInfo{Origin: testRelay, Fingerprint: fa}
	for _, tt := range []struct {
		name string
		info RegionalInfo
		key  ed25519.PublicKey
		ok   bool
	}{
		{"one key", info(fa), a, true},
		{"the first of two", info(fa, fb), a, true},
		{"the second of two", info(fa, fb), b, true},
		{"the second of two, the other order", info(fb, fa), a, true},
		{"neither of two", info(fa, fb), c, false},
		{"another key", info(fa), b, false},
		{"an older relay holding the key", older, a, true},
		{"an older relay holding another", older, b, false},
	} {
		err := tt.info.Check(testRelay, tt.key)
		if tt.ok != (err == nil) || err != nil && !errors.Is(err, ErrOtherEdgeKey) {
			t.Errorf("%s: Check = %v, want ok %v", tt.name, err, tt.ok)
		}
	}
}
