package assistant

import (
	"context"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeEnvironmentV1 struct {
	mu     sync.Mutex
	state  environmentState
	queued int
}

func (f *fakeEnvironmentV1) WithOperation(_ context.Context, _ environmentOperation, decide func(environmentState) (bool, error)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	claim, err := decide(f.state)
	if claim && err == nil {
		f.state.Claimed = true
		f.queued++
		f.state.Generation++
	}
	return err
}

func TestEnvironmentOperation(t *testing.T) {
	now := time.Unix(1000, 0)
	op := environmentOperation{environmentAuthority: environmentAuthority{Cluster: "a", Team: "b", Member: "c", Session: "d", ControllerRevision: 1, MembershipRevision: 2, PermissionRevision: 3}, Draft: "draft", Generation: 4, ID: "one", Action: "install", Package: "example", Version: "1.0", Expires: 1100}
	op.Digest = strings.Repeat("a", 64)
	op.ArgumentDigest = op.argumentDigest()
	first := op
	first.Generation = 0
	if err := first.validate(true, now); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*environmentOperation){
		func(x *environmentOperation) { x.Generation = -1 },
		func(x *environmentOperation) { x.Generation = math.MaxInt64 },
		func(x *environmentOperation) { x.ControllerRevision = 0 },
		func(x *environmentOperation) { x.PermissionRevision = -1 },
		func(x *environmentOperation) { x.MembershipRevision = 0 },
		func(x *environmentOperation) { x.Expires = now.Unix() },
	} {
		invalid := first
		change(&invalid)
		if invalid.validate(true, now) != errEnvironmentDenied {
			t.Fatal("invalid operation accepted")
		}
	}
	svc := new(Service)
	m := &member{id: op.Member, origin: Door(""), running: "turn", conv: t.Context(), read: t.Context()}
	live := op
	live.Expires = time.Now().Add(time.Minute).Unix()
	if c, err := svc.environmentCard(t.Context(), m, live, false); c != nil || err != nil {
		t.Fatal("ordinary session requested persistence")
	}
	if _, err := svc.environmentCard(t.Context(), m, live, true); err != errEnvironmentDenied {
		t.Fatal("repository turn")
	}
	m.read = nil
	m.fresh = m.conv
	if _, err := svc.environmentCard(t.Context(), m, live, true); err != nil {
		t.Fatal(err)
	}
	card, err := op.confirmation(true, now)
	if err != nil {
		t.Fatal(err)
	}
	state := environmentState{Current: op.environmentAuthority, Allowed: true, TrustedTurn: true, Draft: op.Draft, Generation: op.Generation, Now: now, Card: Card{AssistantConfirmation: *card, Origin: Door("")}, ApprovedBy: op.Member}
	for name, change := range map[string]func(*environmentState){
		"cluster":    func(s *environmentState) { s.Current.Cluster = "other" },
		"team":       func(s *environmentState) { s.Current.Team = "other" },
		"session":    func(s *environmentState) { s.Current.Session = "other" },
		"controller": func(s *environmentState) { s.Current.ControllerRevision++ },
		"membership": func(s *environmentState) { s.Current.MembershipRevision++ },
		"permission": func(s *environmentState) { s.Current.PermissionRevision++ },
		"revoked":    func(s *environmentState) { s.Allowed = false },
		"wake":       func(s *environmentState) { s.Card.Origin = WakeOrigin("batch") },
		"repository": func(s *environmentState) { s.TrustedTurn = false },
		"expired":    func(s *environmentState) { s.Now = card.ExpiresAt },
		"draft":      func(s *environmentState) { s.Draft = "other" },
		"stale":      func(s *environmentState) { s.Generation++ },
		"approval":   func(s *environmentState) { s.ApprovedBy = "other" },
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeEnvironmentV1{state: state}
			change(&f.state)
			if _, err := op.consume(t.Context(), f, op.Member); err != errEnvironmentDenied || f.queued != 0 {
				t.Fatal(err)
			}
		})
	}
	f := &fakeEnvironmentV1{state: state}
	if _, err := op.consume(t.Context(), f, "other"); err != errEnvironmentDenied {
		t.Fatal(err)
	}
	changed := op
	changed.Digest = strings.Repeat("b", 64)
	if _, err := changed.confirmation(true, now); err != errEnvironmentDenied {
		t.Fatal(err)
	}
	changed.ArgumentDigest = changed.argumentDigest()
	if _, err := changed.consume(t.Context(), f, op.Member); err != errEnvironmentDenied {
		t.Fatal(err)
	}
	changed = op
	changed.Version = "2"
	changed.ArgumentDigest = changed.argumentDigest()
	if _, err := changed.consume(t.Context(), f, op.Member); err != errEnvironmentDenied {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if _, err := op.consume(t.Context(), f, op.Member); err != errEnvironmentPending {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if f.queued != 1 {
		t.Fatal(f.queued)
	}
	restarted := &fakeEnvironmentV1{state: f.state}
	if _, err := op.consume(t.Context(), restarted, op.Member); err != errEnvironmentPending {
		t.Fatal(err)
	}
	for _, want := range []environmentResult{{Schema: 1, Operation: op, Status: "published", Generation: 5, UncompressedBytes: 123, Digest: strings.Repeat("b", 64)}, {Schema: 1, Operation: op, Status: "failed", Generation: 5, Failure: "validation failed"}} {
		recovered := &fakeEnvironmentV1{state: restarted.state}
		recovered.state.Result = &want
		if got, err := op.consume(t.Context(), recovered, op.Member); err != nil || got != want || recovered.queued != 0 {
			t.Fatal(got, err)
		}
		wrong := want
		for _, generation := range []int64{op.Generation, op.Generation + 2} {
			wrong.Generation = generation
			recovered.state.Result = &wrong
			if _, err := op.consume(t.Context(), recovered, op.Member); err != errEnvironmentDenied {
				t.Fatal("unexpected generation accepted")
			}
		}
		wrong = want
		wrong.Digest = strings.Repeat("A", 64)
		if _, err := op.consume(t.Context(), recovered, op.Member); err != errEnvironmentDenied {
			t.Fatal("invalid digest accepted")
		}
		wrong = want
		wrong.Operation = changed
		recovered.state.Result = &wrong
		if _, err := op.consume(t.Context(), recovered, op.Member); err != errEnvironmentDenied {
			t.Fatal(err)
		}
		recovered.state.Result = &want
		recovered.state.Allowed = false
		if _, err := op.consume(t.Context(), recovered, op.Member); err != errEnvironmentDenied {
			t.Fatal(err)
		}
	}
	if restarted.queued != 0 {
		t.Fatal("repeated uncertain work")
	}
}
