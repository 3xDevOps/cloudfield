package limitsv1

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

func TestVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		JSON  json.RawMessage `json:"json"`
		Token string          `json:"token"`
	}
	if err = json.Unmarshal(data, &vectors); err != nil || len(vectors) != 2 {
		t.Fatalf("vectors: %d, %v", len(vectors), err)
	}
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, ed25519.SeedSize))
	pub := key.Public().(ed25519.PublicKey)
	now := time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)
	const team = "tabcdefghijkl"
	for i, v := range vectors {
		token, sealErr := signed.Seal(key, signed.Limits, v.JSON)
		if sealErr != nil || token != v.Token {
			t.Fatalf("vector %d: signed bytes differ: %v", i, sealErr)
		}
		doc, verifyErr := Verify(pub, "example", team, token, now.Add(-signed.ClockTolerance))
		if verifyErr != nil || doc.Seq != uint64(i+1) {
			t.Fatalf("vector %d: %v, %v", i, doc, verifyErr)
		}
		if i == 0 && (doc.Hold != nil || doc.Limits != (Limits{AwakeSessions: 5, VCPUs: 5, MemoryBytes: 17716740096, DiskBytes: 134217728000})) {
			t.Fatalf("quantities = %+v", doc)
		}
		if i == 1 && (doc.Hold == nil || doc.Hold.ReasonCode != "maintenance" || doc.Limits != (Limits{})) {
			t.Fatalf("hold = %+v", doc)
		}
		end := now.Add(24*time.Hour + signed.ClockTolerance)
		restored, restoreErr := Verify(pub, "example", team, token, end.Add(time.Second))
		if restoreErr != nil || restored.Stale(end) || !restored.Stale(end.Add(time.Second)) {
			t.Fatalf("restore vector %d: %v", i, restoreErr)
		}
		if _, earlyErr := Verify(pub, "example", team, token, now.Add(-signed.ClockTolerance-time.Second)); earlyErr == nil {
			t.Error("accepted an early document")
		}
	}
	for old, replacement := range map[string]string{
		"example":                    "other",
		team:                         "tzzzzzzzzzzzz",
		`"seq":1`:                    `"seq":0`,
		`"version":1`:                `"version":2`,
		`"min_reader":1`:             `"min_reader":0`,
		"19T06:00:00Z":               "19T06:00:01Z",
		"18T06:00:00Z":               "18T06:00:00.1Z",
		`"limits":{`:                 `"limits":{"wait_seconds":1,`,
		`"vcpus":5`:                  `"vcpus":-1`,
		`"disk_bytes":134217728000`:  `"disk_bytes":-1`,
		`"memory_bytes":17716740096`: `"memory_bytes":-1`,
		`"awake_sessions":5`:         `"awake_sessions":-1`,
		"maintenance":                "",
	} {
		src := vectors[0].JSON
		if old == "maintenance" {
			src = vectors[1].JSON
		}
		payload := strings.Replace(string(src), old, replacement, 1)
		token, sealErr := signed.Seal(key, signed.Limits, []byte(payload))
		if sealErr != nil {
			t.Fatal(sealErr)
		}
		if _, verifyErr := Verify(pub, "example", team, token, now); verifyErr == nil {
			t.Errorf("accepted %s", payload)
		}
	}
}

// A timer must stay in settings even when its zero value would disappear
// from both vectors. Pin the schema independently of the encoded examples.
func TestLimitFields(t *testing.T) {
	for typ, count := range map[reflect.Type]int{
		reflect.TypeFor[Document](): 9,
		reflect.TypeFor[Limits]():   4,
		reflect.TypeFor[Hold]():     1,
	} {
		if typ.NumField() != count {
			t.Errorf("%s has %d fields, want %d", typ, typ.NumField(), count)
		}
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			if f.Type == reflect.TypeFor[time.Duration]() {
				t.Errorf("%s.%s is a timer", typ, f.Name)
			}
		}
	}
}
