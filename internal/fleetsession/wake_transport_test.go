package fleetsession

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// A capacity refusal ends a host call. The queue retains its place until
// the attempt ends, even if the controller loses the reply and restarts.
type wakeCalls struct {
	hostpb.HostClient
	send  func(*hostpb.CallRequest) error
	count int
}

func (w *wakeCalls) Call(_ context.Context, req *hostpb.CallRequest, _ ...grpc.CallOption) (*hostpb.CallReply, error) {
	w.count++
	if err := w.send(req); err != nil {
		return nil, err
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused, RefusedClass: string(hostcall.ClassCPU)}, nil
}

func TestWakeQueueV1CapacityRetry(t *testing.T) {
	for _, next := range []string{"retry", "cancel", "ack"} {
		t.Run(next, func(t *testing.T) { recoverQueuedWake(t, next) })
	}
}

func recoverQueuedWake(t *testing.T, afterLookup string) {
	ctx := t.Context()
	b := newBench(t)
	s := b.start()
	defer s.Close()
	b.twoTeams(s)
	open := func() *workercheck.Link {
		t.Helper()
		l, err := b.open(s, teamA, testKey(11))
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	link := open()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "controller.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	now := time.Now().UTC()
	if err = db.SetHostJoinCode(ctx, t.Name(), now.Add(time.Hour), 1, ""); err != nil {
		t.Fatal(err)
	}
	pub, err := ssh.NewPublicKey(testKey(12).Public())
	if err != nil {
		t.Fatal(err)
	}
	host := &domain.Host{Name: "worker", PublicKey: string(ssh.MarshalAuthorizedKey(pub))}
	if err = db.JoinHost(ctx, t.Name(), host, now); err != nil {
		t.Fatal(err)
	}
	caller := hostcall.NewCaller(db)
	req := &hostpb.CallRequest{Op: "resume", RunId: "shared", Generation: 1}
	path := filepath.Join(t.TempDir(), "queue-entry.json")
	f := wakeFixture{Queue: &wakeQueueV1{Version: 1, AskedAt: now, Unattended: true}}
	machine := newAccountBench(t, 1, 500)
	machine.basis.Settings.HostReserveMilliCores = 500
	machine.has(accountVM(accountTeamA, "busy", VMAwake), accountVM(accountTeamA, "shared", VMPaused))
	a := machine.open()
	prior, err := a.Begin(accountAsk(link.Team, req.GetRunId(), "prior", wakepool.Wake))
	if err != nil || prior.Admitted {
		t.Fatal(prior, err)
	}
	if err := a.Failed(prior.Hold); err != nil {
		t.Fatal(err)
	}
	at := now.Add(5 * time.Second)
	var wait Answer
	client := &wakeCalls{send: func(call *hostpb.CallRequest) error {
		if _, err := s.Team(WithLink(ctx, link)); err != nil {
			return err
		}
		f.Call = call
		if call.GetOp() == "" {
			if _, ok := f.ask(link, at); ok {
				t.Fatal("lookup asked for a floor")
			}
			return nil
		}
		if f.Queue.FirstOpID == "" {
			f.Queue.FirstOpID, f.Queue.Op = call.GetOpId(), call.GetOp()
			f.Queue.RunID, f.Queue.Generation = call.GetRunId(), call.GetGeneration()
			data, err := json.Marshal(f.Queue)
			if err != nil {
				return err
			}
			if err := os.WriteFile(path, data, 0600); err != nil {
				return err
			}
		}
		ask, ok := f.ask(link, at)
		if !ok {
			t.Fatal("missing wake")
		}
		got, err := a.Begin(ask)
		if err != nil || got.Admitted {
			t.Fatal(got, err)
		}
		wait = got
		if call.GetSeq() == 1 {
			return errors.New("lost reply")
		}
		return nil
	}}
	if _, err := caller.Call(ctx, host.ID, client, req); !errors.Is(err, hostcall.ErrUnknown) || wait.Hold.Attempt != 2 {
		t.Fatal(wait.Hold, err)
	}
	first, original := f.Call, wait
	cancel := func() {
		t.Helper()
		if _, err := s.Team(WithLink(ctx, link)); err != nil {
			t.Fatal(err)
		}
		decision := wakeFixture{Queue: f.Queue}
		decision.End.Version = 1
		decision.End.Reason, decision.End.EndedAt = WakeCancelled, now.Add(30*time.Second)
		r, ok, err := decision.end(a, link)
		if err != nil || !ok || r.Hold != original.Hold || r.Abandoned().Wait != 30*time.Second || r.Key != callID(link.Controller, first) {
			t.Fatal("cancel", ok, err)
		}
	}
	if afterLookup == "ack" {
		cancel()
	}
	s.CloseLink(link)
	link = open()
	a = machine.open()
	caller = hostcall.NewCaller(db)
	restore := func() {
		t.Helper()
		f = wakeFixture{}
		wait = Answer{}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &f.Queue); err != nil {
			t.Fatal(err)
		}
	}
	restore()
	unanswered, lookupErr := db.OpenHostOps(ctx, host.ID)
	if lookupErr != nil || len(unanswered) != 1 {
		t.Fatal(len(unanswered), lookupErr)
	}
	if _, err := caller.Resend(ctx, client, unanswered[0]); err != nil {
		t.Fatal(err)
	}
	if f.Call.GetOp() != "" || f.Call.GetOpId() != first.GetOpId() || wait.Hold.Attempt != 0 {
		t.Fatal("unexpected replay")
	}

	calls := 2
	if afterLookup == "retry" {
		at = now.Add(15 * time.Second)
		if _, err := caller.Call(ctx, host.ID, client, req); err != nil {
			t.Fatal(err)
		}
		if wait.Hold != original.Hold || f.Call.GetOpId() == first.GetOpId() || f.Call.GetSeq() != first.GetSeq()+1 {
			t.Fatal("capacity retry", original.Hold, wait.Hold)
		}
		calls++
	}
	if afterLookup != "ack" {
		cancel()
	}
	a = machine.open()
	restore()
	ack := func() error {
		team, err := s.Team(WithLink(ctx, link))
		if err != nil {
			return err
		}
		pending := a.WakeReceipts(team)
		if len(pending) != 1 || pending[0].Hold != original.Hold {
			t.Fatal("expected the original pending receipt")
		}
		r := pending[0]
		return f.ack(a, link, wakeAckV1{Version: 1, Attempt: r.Hold.Attempt, Order: r.Order})
	}
	s.CloseLink(link)
	if err := ack(); !errors.Is(err, workercheck.ErrLinkClosed) || len(a.WakeReceipts(link.Team)) != 1 {
		t.Fatal(err)
	}
	link = open()
	if err := ack(); err != nil {
		t.Fatal(err)
	}
	a = machine.open()
	if client.count != calls || len(a.WakeReceipts(link.Team)) != 0 || len(a.pool.Waiting()) != 0 {
		t.Fatal("unexpected call or receipt")
	}

	at = now.Add(time.Minute)
	f = wakeFixture{Queue: &wakeQueueV1{Version: 1, AskedAt: at}}
	if _, err := caller.Call(ctx, host.ID, client, req); err != nil {
		t.Fatal(err)
	}
	next := wait
	if next.Hold.Attempt != original.Hold.Attempt+1 || f.Queue.FirstOpID == first.GetOpId() || f.Queue.FirstOpID != f.Call.GetOpId() {
		t.Fatal(next.Hold)
	}
}
