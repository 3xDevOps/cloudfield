package usagev1

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

type vector struct {
	Record   Record
	Envelope string
	SHA256   string
}

func fixture(t *testing.T) (vector, ed25519.PrivateKey, ed25519.PublicKey) {
	t.Helper()
	body, err := os.ReadFile("testdata/record.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vector
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))
	return v, key, key.Public().(ed25519.PublicKey)
}

func TestVectorAndChain(t *testing.T) {
	v, key, pub := fixture(t)
	doc, err := Sign(key, v.Record)
	if err != nil || doc != v.Envelope {
		t.Fatalf("Sign = %q, %v", doc, err)
	}
	got, head, err := Verify(v.Envelope, pub, v.Record.Scope, Head{})
	if err != nil || !reflect.DeepEqual(got, v.Record) || head.Digest != v.SHA256 || !head.End.Equal(got.End.Time) {
		t.Fatalf("Verify = %+v, %+v, %v", got, head, err)
	}
	if _, _, replayErr := Verify(doc, pub, got.Scope, head); replayErr == nil {
		t.Fatal("accepted the first record twice")
	}
	next := got
	next.GrantID, next.LeaseID = "", "lease1"
	next.LimitsSeq++
	next.Start, next.End = got.End, signed.At(head.End.Add(time.Hour))
	next.State, next.Previous, next.DiskBytes = "paused", head.Digest, nil
	doc, err = Sign(key, next)
	if err != nil {
		t.Fatal(err)
	}
	got, second, err := Verify(doc, pub, next.Scope, head)
	if err != nil || !reflect.DeepEqual(got, next) || second.Digest == head.Digest {
		t.Fatalf("second interval = %+v, %+v, %v", got, second, err)
	}
	for _, prior := range []Head{
		{}, {Digest: head.Digest}, {End: head.End},
		{Digest: strings.Repeat("1", 64), End: head.End},
		{Digest: head.Digest, End: head.End.Add(time.Second)},
	} {
		if _, _, err := Verify(doc, pub, next.Scope, prior); err == nil {
			t.Errorf("accepted after %+v", prior)
		}
	}
}

func TestExpectedPlacement(t *testing.T) {
	v, _, pub := fixture(t)
	for name, change := range map[string]func(*Scope){
		"worker":  func(s *Scope) { s.Worker += "2" },
		"team":    func(s *Scope) { s.Team += "2" },
		"session": func(s *Scope) { s.Session += "2" },
		"attempt": func(s *Scope) { s.Attempt++ },
		"class":   func(s *Scope) { s.Class += "2" },
		"grant":   func(s *Scope) { s.GrantID += "2" },
		"lease":   func(s *Scope) { s.LeaseID, s.GrantID = s.GrantID, "" },
		"limits":  func(s *Scope) { s.LimitsSeq++ },
	} {
		want := v.Record.Scope
		change(&want)
		if _, _, err := Verify(v.Envelope, pub, want, Head{}); err == nil {
			t.Errorf("accepted another %s", name)
		}
	}
}

func TestSignedValues(t *testing.T) {
	v, key, pub := fixture(t)
	for name, change := range map[string]func(*Record){
		"version":         func(r *Record) { r.Version++ },
		"team":            func(r *Record) { r.Team = "" },
		"attempt":         func(r *Record) { r.Attempt = 0 },
		"grant and lease": func(r *Record) { r.LeaseID = "lease1" },
		"no placement":    func(r *Record) { r.GrantID = "" },
		"limits":          func(r *Record) { r.LimitsSeq = -1 },
		"state":           func(r *Record) { r.State = "other" },
		"start":           func(r *Record) { r.Start = signed.Time{} },
		"empty":           func(r *Record) { r.End = r.Start },
		"reversed":        func(r *Record) { r.Start, r.End = r.End, r.Start },
		"digest":          func(r *Record) { r.Previous = strings.Repeat("A", 64) },
	} {
		r := v.Record
		change(&r)
		if _, err := Sign(key, r); err == nil {
			t.Errorf("signed %s", name)
		}
		body, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := signed.Seal(key, signed.UsageRecord, body)
		if err != nil {
			t.Fatal(err)
		}
		var head Head
		if r.Previous != "" {
			head = Head{Digest: r.Previous, End: r.Start.Time}
		}
		if _, _, err := Verify(doc, pub, r.Scope, head); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestEnvelope(t *testing.T) {
	v, key, pub := fixture(t)
	body, err := signed.Open(v.Envelope, signed.UsageRecord, pub)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Verify(v.Envelope, other, v.Record.Scope, Head{}); err == nil {
		t.Fatal("accepted another key")
	}
	for _, kind := range []signed.Kind{signed.MachineCertificate, signed.PlacementGrant, signed.LeaseCreate} {
		doc, err := signed.Seal(key, kind, body)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := Verify(doc, pub, v.Record.Scope, Head{}); err == nil {
			t.Errorf("accepted %s", kind)
		}
		if _, err := signed.Open(v.Envelope, kind, pub); err == nil {
			t.Errorf("opened usage as %s", kind)
		}
	}
	for _, extra := range []string{`"future":1,`, `"v":1,`, " "} {
		doc, err := signed.Seal(key, signed.UsageRecord, []byte("{"+extra+string(body[1:])))
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := Verify(doc, pub, v.Record.Scope, Head{}); err == nil {
			t.Errorf("accepted inserted %q", extra)
		}
	}
	if _, err := signed.Seal(key, signed.UsageRecord, make([]byte, signed.MaxBytes)); err == nil {
		t.Fatal("sealed an oversized record")
	}
}
