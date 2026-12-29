package deliveryv1

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
	usagev1 "github.com/cloudfield-ai/cloudfield/wire/usage/v1"
)

func fixture(t *testing.T) (Record, ed25519.PrivateKey, ed25519.PublicKey) {
	t.Helper()
	data, err := os.ReadFile("testdata/record.json")
	if err != nil {
		t.Fatal(err)
	}
	var r Record
	if err = signed.Decode(bytes.TrimSpace(data), &r); err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return r, key, pub
}

func TestHelperAcrossWorkers(t *testing.T) {
	r, key, pub := fixture(t)
	now := time.Unix(0, r.NotAfterNS)
	start := Head{WatermarkNS: r.Granted.StartNS}
	doc, err := Sign(key, r)
	if err != nil {
		t.Fatal(err)
	}
	got, first, err := Verify(doc, pub, r.Scope, start, now)
	if err != nil || got.Parent != "lead-a" || got.Session != "helper-a" || got.Delivered == nil ||
		got.Delivered.EndNS-got.Delivered.StartNS != 749999999 || first.WatermarkNS != got.Covered.EndNS {
		t.Fatalf("first observation = %+v, %v", got, err)
	}
	if _, _, err = Verify(doc, pub, r.Scope, first, now); !errors.Is(err, ErrReplay) {
		t.Fatalf("duplicate = %v", err)
	}
	idle := r
	idle.Mode, idle.Delivered = "idle", nil
	conflict, err := Sign(key, idle)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = Verify(conflict, pub, idle.Scope, first, now); err == nil || errors.Is(err, ErrReplay) {
		t.Fatalf("conflicting duplicate = %v", err)
	}
	idle.Sequence, idle.Previous = 2, first.Digest
	idle.Covered = Interval{first.WatermarkNS, r.Granted.EndNS}
	wait, err := Sign(key, idle)
	if err != nil {
		t.Fatal(err)
	}
	got, second, err := Verify(wait, pub, idle.Scope, first, now)
	if err != nil || got.Delivered != nil || second.WatermarkNS != idle.Covered.EndNS {
		t.Fatalf("idle = %+v, %v", got, err)
	}

	next := r
	next.Sequence, next.Previous = 3, second.Digest
	next.FirstSequence, next.LastSequence = 3, 3
	next.Worker, next.VM, next.GrantID = "worker-b", "vm-b", "placement-b"
	next.OwnerEpoch++
	next.BudgetGrant, next.Reservation = "budget-b", "reservation-b"
	next.Granted = Interval{second.WatermarkNS, r.NotAfterNS}
	next.Covered, next.Delivered = next.Granted, &next.Granted
	pubB, keyB, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	moved, err := Sign(keyB, next)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = Verify(moved, pubB, next.Scope, first, now); err == nil {
		t.Fatal("advanced past a lost report")
	}
	if _, _, err = Verify(moved, pub, next.Scope, second, now); err == nil {
		t.Fatal("accepted the wrong worker")
	}
	if _, _, err = Verify(moved, pubB, r.Scope, second, now); err == nil {
		t.Fatal("accepted before the ownership change")
	}
	got, final, err := Verify(moved, pubB, next.Scope, second, now)
	if err != nil || final.WatermarkNS != next.NotAfterNS || got.Delivered == nil || *got.Delivered != next.Granted {
		t.Fatalf("after move = %+v, %v", got, err)
	}
}

func TestReservationTail(t *testing.T) {
	r, key, pub := fixture(t)
	now := time.Unix(0, r.NotAfterNS)
	start := Head{WatermarkNS: r.Granted.StartNS}
	doc, err := Sign(key, r)
	if err != nil {
		t.Fatal(err)
	}
	_, first, err := Verify(doc, pub, r.Scope, start, now)
	if err != nil {
		t.Fatal(err)
	}
	second := r
	second.Previous, second.Sequence = first.Digest, 2
	mid := first.WatermarkNS + 500_000_000
	second.Covered = Interval{first.WatermarkNS, mid}
	second.Delivered = &Interval{first.WatermarkNS, mid - 250_000_000}
	t.Run("handoff at watermark", func(t *testing.T) {
		next := second
		next.FirstSequence = next.Sequence
		next.Granted.StartNS = first.WatermarkNS
		next.Covered, next.Delivered = next.Granted, &next.Granted
		next.Worker, next.VM, next.GrantID = "worker-b", "vm-b", "placement-b"
		next.BudgetGrant, next.Reservation = "budget-b", "reservation-b"
		pubB, keyB, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := Sign(keyB, next)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, verifyErr := Verify(doc, pubB, next.Scope, first, now); verifyErr == nil {
			t.Fatal("accepted a move with no ownership change")
		}
		next.OwnerEpoch++
		doc, err = Sign(keyB, next)
		if err != nil {
			t.Fatal(err)
		}
		_, end, err := Verify(doc, pubB, next.Scope, first, now)
		if err != nil || end.WatermarkNS != r.Granted.EndNS {
			t.Fatalf("handoff at the last observation = %+v, %v", end, err)
		}
	})
	t.Run("pause", func(t *testing.T) {
		burst := second
		burst.LastSequence = 3
		doc, err := Sign(key, burst)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, verifyErr := Verify(doc, pub, r.Scope, first, now); verifyErr == nil {
			t.Fatal("accepted an unconfirmed range")
		}
		_, head, err := Verify(doc, pub, burst.Scope, first, now)
		if err != nil {
			t.Fatal(err)
		}
		burst.Previous, burst.Sequence = head.Digest, 3
		burst.Covered = Interval{mid, r.Granted.EndNS}
		burst.Delivered = &burst.Covered
		doc, err = Sign(key, burst)
		if err != nil {
			t.Fatal(err)
		}
		_, end, err := Verify(doc, pub, burst.Scope, head, now)
		if err != nil || end.WatermarkNS != r.Granted.EndNS || end.Sequence != end.LastSequence {
			t.Fatalf("second burst = %+v, %v", end, err)
		}
	})
	t.Run("handoff", func(t *testing.T) {
		source := second
		source.Granted.EndNS = mid
		doc, err := Sign(key, source)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, verifyErr := Verify(doc, pub, r.Scope, first, now); verifyErr == nil {
			t.Fatal("accepted an unconfirmed handoff")
		}
		_, end, err := Verify(doc, pub, source.Scope, first, now)
		if err != nil {
			t.Fatal(err)
		}
		next := source
		next.Sequence, next.FirstSequence, next.LastSequence, next.Previous = 3, 3, 3, end.Digest
		next.Granted = Interval{mid, r.Granted.EndNS}
		next.Covered, next.Delivered = next.Granted, &next.Granted
		next.Worker, next.VM, next.GrantID = "worker-b", "vm-b", "placement-b"
		next.OwnerEpoch++
		next.BudgetGrant, next.Reservation = "budget-b", "reservation-b"
		pubB, keyB, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		doc, err = Sign(keyB, next)
		if err != nil {
			t.Fatal(err)
		}
		_, final, err := Verify(doc, pubB, next.Scope, end, now)
		if err != nil || final.WatermarkNS != r.Granted.EndNS {
			t.Fatalf("after handoff = %+v, %v", final, err)
		}
	})
}

func TestCoverage(t *testing.T) {
	r, key, pub := fixture(t)
	now := time.Unix(0, r.NotAfterNS)
	doc, err := Sign(key, r)
	if err != nil {
		t.Fatal(err)
	}
	_, head, err := Verify(doc, pub, r.Scope, Head{WatermarkNS: r.Covered.StartNS}, now)
	if err != nil {
		t.Fatal(err)
	}
	r.Sequence, r.Previous = 2, head.Digest
	r.Covered = Interval{head.WatermarkNS, r.Granted.EndNS}
	r.Mode, r.Delivered = "idle", nil
	for name, change := range map[string]func(*Record){
		"gap":         func(r *Record) { r.Covered.StartNS++ },
		"overlap":     func(r *Record) { r.Covered.StartNS-- },
		"lost":        func(r *Record) { r.Sequence++; r.LastSequence++ },
		"digest":      func(r *Record) { r.Previous = string(bytes.Repeat([]byte{'0'}, 64)) },
		"cluster":     func(r *Record) { r.Cluster += "-other" },
		"team":        func(r *Record) { r.Team += "-other" },
		"parent":      func(r *Record) { r.Session, r.Parent = r.Parent, "" },
		"stream":      func(r *Record) { r.Stream += "-other" },
		"worker":      func(r *Record) { r.Worker += "-other" },
		"owner":       func(r *Record) { r.OwnerEpoch-- },
		"controller":  func(r *Record) { r.ControllerGeneration-- },
		"reused":      func(r *Record) { r.OwnerEpoch++ },
		"reservation": func(r *Record) { r.Reservation += "-other" },
		"budget":      func(r *Record) { r.BudgetEpoch-- },
		"limits":      func(r *Record) { r.LimitsSeq-- },
		"extension":   func(r *Record) { r.Granted.EndNS++; r.Covered.EndNS++ },
	} {
		next := r
		change(&next)
		token, signErr := Sign(key, next)
		if signErr != nil {
			t.Fatalf("%s: %v", name, signErr)
		}
		if _, _, verifyErr := Verify(token, pub, next.Scope, head, now); verifyErr == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestRecordFields(t *testing.T) {
	r, key, pub := fixture(t)
	start := Head{WatermarkNS: r.Covered.StartNS}
	now := time.Unix(0, r.NotAfterNS)
	for name, change := range map[string]func(*Record){
		"version":      func(r *Record) { r.Version++ },
		"attempt":      func(r *Record) { r.Attempt = 0 },
		"reservation":  func(r *Record) { r.Reservation = "" },
		"budget grant": func(r *Record) { r.BudgetGrant = "" },
		"no execution": func(r *Record) { r.Delivered = nil },
		"missing tail": func(r *Record) { r.LastSequence = 1 },
		"mode":         func(r *Record) { r.Mode = "unknown" },
		"expiry":       func(r *Record) { r.NotAfterNS = r.Granted.EndNS - 1 },
		"empty grant":  func(r *Record) { r.Granted.EndNS = r.Granted.StartNS },
		"empty window": func(r *Record) { r.Covered.EndNS = r.Covered.StartNS },
		"unreserved":   func(r *Record) { r.Covered.StartNS-- },
		"outside":      func(r *Record) { r.Delivered = &r.Granted },
		"self":         func(r *Record) { r.Parent = r.Session },
		"usage digest": func(r *Record) { r.UsageSHA256 = "invalid" },
	} {
		bad := r
		change(&bad)
		if _, err := Sign(key, bad); err == nil {
			t.Errorf("signed %s", name)
		}
		body, err := json.Marshal(bad)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := signed.Seal(key, signed.DeliveryRecord, body)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := Verify(doc, pub, bad.Scope, start, now); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestUsageLink(t *testing.T) {
	r, key, pub := fixture(t)
	usage := usagev1.Record{Version: usagev1.Version, Scope: r.Scope.Scope, State: "awake",
		Start: signed.At(time.Unix(0, r.Covered.StartNS)), End: signed.At(time.Unix(0, r.Covered.EndNS))}
	doc, err := usagev1.Sign(key, usage)
	if err != nil {
		t.Fatal(err)
	}
	_, head, err := usagev1.Verify(doc, pub, usage.Scope, usagev1.Head{})
	if err != nil {
		t.Fatal(err)
	}
	r.UsageSHA256 = head.Digest
	observation, err := Sign(key, r)
	if err != nil {
		t.Fatal(err)
	}
	start := Head{WatermarkNS: r.Covered.StartNS}
	if _, _, err := Verify(observation, pub, r.Scope, start, head.End); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Verify(observation, pub, r.Scope, start, head.End.Add(-signed.ClockTolerance-time.Nanosecond)); err == nil {
		t.Fatal("accepted future execution")
	}
	want := r.Scope
	want.UsageSHA256 = ""
	if _, _, err := Verify(observation, pub, want, start, head.End); err == nil {
		t.Fatal("accepted without matching usage evidence")
	}
}
