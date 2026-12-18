package fleetlink

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSignedDocumentsRoundTrip(t *testing.T) {
	key := testKey(5)
	in := Floor{Version: 1, Operator: testOperator, Purpose: PurposePlacement, CellID: testCell, MinSeq: 7}
	token := mustSign(t, key, KindFloor, in)
	var out Floor
	if err := open(key.Public().(ed25519.PublicKey), KindFloor, token, &out); err != nil || out != in {
		t.Fatalf("open = %+v, %v", out, err)
	}
	payload, sig, _ := strings.Cut(token, ".")
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || string(raw) != `{"version":1,"operator":"example-operator","purpose":"placement","cell_id":"cell-test-1","min_seq":7}` {
		t.Errorf("payload = %s, %v", raw, err)
	}
	if want := ed25519.Sign(key, append([]byte("cloudfield-floor-v1\x00"), raw...)); sig != base64.RawURLEncoding.EncodeToString(want) {
		t.Error("the signature is not over the kind's context, a NUL and the payload")
	}
}

func TestOpenRefuses(t *testing.T) {
	key := testKey(5)
	public := key.Public().(ed25519.PublicKey)
	good := mustSign(t, key, KindFloor, Floor{Version: 1, Operator: testOperator, Purpose: PurposePlacement, CellID: testCell, MinSeq: 7})
	payload, sig, _ := strings.Cut(good, ".")
	resign := func(body string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(body)) + "." +
			base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, append([]byte("cloudfield-floor-v1\x00"), body...)))
	}
	smallOrder := make(ed25519.PublicKey, ed25519.PublicKeySize)
	smallOrder[0] = 1
	for name, tc := range map[string]struct {
		key       ed25519.PublicKey
		kind      string
		token     string
		signature bool
	}{
		"another key":           {testKey(6).Public().(ed25519.PublicKey), KindFloor, good, true},
		"another kind":          {public, KindKeyCertificate, good, true},
		"a changed payload":     {public, KindFloor, base64.RawURLEncoding.EncodeToString([]byte(`{"version":1,"min_seq":8}`)) + "." + sig, true},
		"a small-order key":     {smallOrder, KindFloor, good, false},
		"a short key":           {public[:16], KindFloor, good, false},
		"no signature":          {public, KindFloor, payload, false},
		"padded base64":         {public, KindFloor, payload + "=." + sig, false},
		"a trailing line break": {public, KindFloor, good + "\n", false},
		"a line break inside":   {public, KindFloor, payload[:8] + "\n" + payload[8:] + "." + sig, false},
		"an unknown field":      {public, KindFloor, resign(`{"version":1,"operator":"example-operator","purpose":"placement","cell_id":"cell-test-1","min_seq":7,"extra":1}`), false},
		"another field order":   {public, KindFloor, resign(`{"operator":"example-operator","version":1,"purpose":"placement","cell_id":"cell-test-1","min_seq":7}`), false},
		"space in the payload":  {public, KindFloor, resign(`{"version":1, "operator":"example-operator","purpose":"placement","cell_id":"cell-test-1","min_seq":7}`), false},
		"not JSON":              {public, KindFloor, resign(`version 1`), false},
		"over the size limit":   {public, KindFloor, resign(`{"version":1,"operator":"` + strings.Repeat("a", maxToken) + `"}`), false},
	} {
		var out Floor
		err := open(tc.key, tc.kind, tc.token, &out)
		if err == nil {
			t.Errorf("%s: opened", name)
		} else if errors.Is(err, errSignature) != tc.signature {
			t.Errorf("%s: %v; signature error = %v, want %v", name, err, !tc.signature, tc.signature)
		}
	}
}

func TestTimesAreWrittenInWholeUTCSeconds(t *testing.T) {
	key := testKey(5)
	at := At(time.Date(2026, 1, 2, 3, 4, 5, 999, time.FixedZone("", 3600)))
	token := mustSign(t, key, KindMachineOrder, MachineOrder{Version: 1, IssuedAt: at, NotAfter: at, Deadline: at})
	payload, _, _ := strings.Cut(token, ".")
	raw, _ := base64.RawURLEncoding.DecodeString(payload)
	if !strings.Contains(string(raw), `"issued_at":"2026-01-02T02:04:05Z"`) {
		t.Errorf("payload = %s", raw)
	}
	// The same instant written with an offset is another encoding, and a
	// standing document must be its signer's own.
	for _, other := range []string{"2026-01-02T03:04:05+01:00", "2026-01-02T02:04:05.5Z", "2026-01-02T02:04:05+00:00"} {
		body := strings.ReplaceAll(string(raw), "2026-01-02T02:04:05Z", other)
		token := base64.RawURLEncoding.EncodeToString([]byte(body)) + "." +
			base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, append([]byte("cloudfield-machine-order-v1\x00"), body...)))
		var out MachineOrder
		if err := open(key.Public().(ed25519.PublicKey), KindMachineOrder, token, &out); err == nil {
			t.Errorf("a time written as %s was accepted", other)
		}
	}
}
