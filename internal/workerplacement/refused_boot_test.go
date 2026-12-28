package workerplacement

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

// journal is a worker that keeps its answer to each first boot by the
// call's ID, as a worker's record of calls does: a call it answered is
// answered the same for ever, and one that is not numbered after the last
// it took is refused.
type journal struct {
	*machine
	// answers is the status of each first boot it has not seen yet, in
	// order, and done once they are used up.
	answers []string
	// cut drops the answer to the next first boot, which is kept.
	cut bool
	// unseen answers every first boot as one this worker has no record
	// of, and keeps nothing.
	unseen bool
	kept   map[string]string
	last   int64
	boots  []*hostpb.CallRequest
}

func (j *journal) FirstBoot(_ context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	j.boots = append(j.boots, req)
	if j.unseen {
		return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused, Error: "the host never received op " + req.GetOpId()}, nil
	}
	status, seen := j.kept[req.GetOpId()]
	switch {
	case seen:
	case req.GetSeq() <= j.last:
		return &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused}, nil
	default:
		status = hostcall.StatusDone
		if len(j.answers) > 0 {
			status, j.answers = j.answers[0], j.answers[1:]
		}
		j.kept[req.GetOpId()], j.last = status, req.GetSeq()
	}
	if j.cut {
		j.cut = false
		return nil, errors.New("the link is cut")
	}
	return &hostpb.CallReply{OpId: req.GetOpId(), Status: status, Repeat: seen}, nil
}

// started counts the calls the worker answered as having started the VM.
func (j *journal) started() int {
	n := 0
	for _, status := range j.kept {
		if status == hostcall.StatusDone {
			n++
		}
	}
	return n
}

// journaled is the controller of team A as it starts, on a worker that
// answers the first boots it has not seen with answers, and a create that
// worker made.
func journaled(t *testing.T, s *site, answers ...string) (*journal, func() *Placer) {
	t.Helper()
	j := &journal{machine: s.machine, answers: answers, kept: map[string]string{}, last: createSeq}
	placer := func() *Placer {
		cfg := s.placer(teamA).cfg
		cfg.Worker = func(context.Context, Scope, Assignment) (Calls, error) { return j, nil }
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := placer().Create(t.Context(), wanted(), vmSpec()); err != nil {
		t.Fatal(err)
	}
	return j, placer
}

func TestTheRefusalReadIsTheWorkersOwn(t *testing.T) {
	if statusRefused != hostcall.StatusRefused {
		t.Fatalf("a refusal is read as %q, and a worker answers %q", statusRefused, hostcall.StatusRefused)
	}
}

// A worker answers a first boot it refused the same for ever, and starts
// the VM only for a later call. A first boot whose stored answer is that
// refusal is asked again as a new call under the next number, by a
// controller that started again too, and the VM starts once.
func TestAFirstBootTheWorkerRefusedIsAskedAgainAsANewCall(t *testing.T) {
	s := newSite(t)
	j, placer := journaled(t, s, hostcall.StatusRefused, hostcall.StatusRefused)
	first := s.kept().Boot
	reply, err := placer().FirstBoot(t.Context(), "run-1", 1)
	if err != nil || reply.GetStatus() != hostcall.StatusRefused || s.kept().Boot != (Call{ID: first.ID, Seq: 3, State: hostcall.StatusRefused}) {
		t.Fatalf("the refused first boot = %v, %v, stored as %+v", reply, err, s.kept().Boot)
	}
	// A second refusal is of the second call, and is numbered past again.
	for seq := int64(4); seq <= 5; seq++ {
		if seq == 5 {
			// Closing the create window still permits a new boot of
			// a VM that the worker confirmed it made.
			r := s.kept()
			r.Closed = true
			r.Revision++
			if err = s.store.Save(r); err != nil {
				t.Fatal(err)
			}
		}
		reply, err = placer().FirstBoot(t.Context(), "run-1", 1)
		sent, kept := j.boots[len(j.boots)-1], s.kept().Boot
		want := hostcall.StatusRefused
		if seq == 5 {
			want = hostcall.StatusDone
		}
		if err != nil || reply.GetStatus() != want || reply.GetRepeat() || sent.GetSeq() != seq || sent.GetOp() != "boot" || sent.GetRunId() != "run-1" || sent.GetGeneration() != 1 {
			t.Fatalf("the first boot asked again = %v, %v, sent as %v; want %s for a new call numbered %d", reply, err, sent, want, seq)
		}
		if kept != (Call{ID: sent.GetOpId(), Seq: seq, State: want}) || kept.ID == first.ID || kept.ID == s.kept().Create.ID {
			t.Fatalf("the first boot is stored as %+v; want the call sent, %v", kept, sent)
		}
	}
	if len(j.boots) != 3 || j.boots[1].GetOpId() == j.boots[2].GetOpId() || j.started() != 1 {
		t.Fatalf("the worker took %v and started the VM %d times; want three calls and one start", j.boots, j.started())
	}
	// Once done, the same call is all that is ever sent.
	done := s.kept()
	if reply, err = placer().FirstBoot(t.Context(), "run-1", 1); err != nil || !reply.GetRepeat() || s.kept() != done || j.started() != 1 {
		t.Fatalf("the first boot after it was done = %v, %v, stored as %+v", reply, err, s.kept())
	}
}

// A first boot whose stored answer is not a refusal, the first or one
// numbered after a refusal, is the same call at every attempt: its worker
// may have started the VM.
func TestAFirstBootThatWasNotRefusedKeepsItsCall(t *testing.T) {
	for name, c := range map[string]struct {
		answer string
		cut    bool
	}{
		"its answer was lost":           {answer: hostcall.StatusDone, cut: true},
		"the worker stopped during it":  {answer: hostcall.StatusInterrupted},
		"it was still running":          {answer: hostcall.StatusRunning},
		"the worker could not carry it": {answer: hostcall.StatusFailed},
	} {
		for _, refusals := range []int{0, 1} {
			t.Run(fmt.Sprintf("%s after %d refusals", name, refusals), func(t *testing.T) {
				s := newSite(t)
				answers := []string{c.answer}
				if refusals == 1 {
					answers = []string{hostcall.StatusRefused, c.answer}
				}
				j, placer := journaled(t, s, answers...)
				for range refusals {
					if reply, err := placer().FirstBoot(t.Context(), "run-1", 1); err != nil || reply.GetStatus() != hostcall.StatusRefused {
						t.Fatalf("the refused first boot = %v, %v", reply, err)
					}
				}
				j.cut = c.cut
				for i := range 3 {
					if reply, err := placer().FirstBoot(t.Context(), "run-1", 1); err != nil && (!c.cut || i != 0) {
						t.Fatalf("the first boot = %v, %v", reply, err)
					}
				}
				asked := j.boots[refusals:]
				want := int64(3 + refusals)
				if len(asked) != 3 || asked[0].GetSeq() != want || asked[1].GetSeq() != want || asked[2].GetSeq() != want ||
					asked[0].GetOpId() != asked[1].GetOpId() || asked[1].GetOpId() != asked[2].GetOpId() {
					t.Fatalf("the first boot was sent as %v; want one call numbered %d, three times", asked, want)
				}
				if kept := s.kept().Boot; kept.ID != asked[0].GetOpId() || kept.Seq != want {
					t.Fatalf("the first boot is stored as %+v; want the call sent, numbered %d", kept, want)
				}
			})
		}
	}
}

// A refused first boot is numbered anew only for a first boot that is
// sent: one this controller's own checks stop leaves the stored call as
// it is, and sends nothing.
func TestARefusedFirstBootIsNotNumberedAnewForABootThatIsNotSent(t *testing.T) {
	for name, c := range map[string]struct {
		change func(s *site)
		want   error
	}{
		"its worker is under a later order":      {func(s *site) { s.assigned[workerX] = Assignment{Worker: workerX, Epoch: 7, Seq: 5, Ref: refY} }, ErrNotAssigned},
		"its assignments cannot be read":         {func(s *site) { s.unverified = errors.New("the view is not current") }, ErrNotAssigned},
		"its reservation cannot be stored":       {func(s *site) { s.store.failing = true }, nil},
		"a call of its generation has no answer": {func(s *site) { s.last, s.unknown = 4, errors.New("what a call did is not known") }, ErrLane},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			j, placer := journaled(t, s, hostcall.StatusRefused)
			if reply, err := placer().FirstBoot(t.Context(), "run-1", 1); err != nil || reply.GetStatus() != hostcall.StatusRefused {
				t.Fatalf("the refused first boot = %v, %v", reply, err)
			}
			refused := s.kept().Boot
			c.change(s)
			if _, err := placer().FirstBoot(t.Context(), "run-1", 1); err == nil || c.want != nil && !errors.Is(err, c.want) {
				t.Fatalf("the first boot asked again: %v; want %v", err, c.want)
			}
			if len(j.boots) != 1 || s.kept().Boot != refused {
				t.Fatalf("the worker took %v, and the first boot is stored as %+v; want nothing sent and %+v", j.boots, s.kept().Boot, refused)
			}
		})
	}
}

// A worker that has no record of a first boot did not refuse it: the call
// may still reach it. The boot stays the call it is, whatever the worker
// says of it later.
func TestAFirstBootTheWorkerHasNoRecordOfKeepsItsCall(t *testing.T) {
	s := newSite(t)
	j, placer := journaled(t, s)
	j.unseen = true
	for range 2 {
		if reply, err := placer().FirstBoot(t.Context(), "run-1", 1); err == nil {
			t.Fatalf("a first boot the worker has no record of was answered %v", reply)
		}
	}
	j.unseen = false
	reply, err := placer().FirstBoot(t.Context(), "run-1", 1)
	if err != nil || reply.GetStatus() != hostcall.StatusDone || len(j.boots) != 3 || j.boots[0].GetSeq() != 3 || j.boots[2].GetSeq() != 3 ||
		j.boots[0].GetOpId() != j.boots[2].GetOpId() || s.kept().Boot != (Call{ID: j.boots[0].GetOpId(), Seq: 3, State: hostcall.StatusDone}) {
		t.Fatalf("the first boot = %v, %v, sent as %v and stored as %+v; want one call numbered 3", reply, err, j.boots, s.kept().Boot)
	}
}

// An answer to a first boot that has been numbered anew since it left is
// no answer to the new call, which stays as it is stored.
func TestALateAnswerToARefusedFirstBootDoesNotChangeTheNewCall(t *testing.T) {
	s := newSite(t)
	j, placer := journaled(t, s, hostcall.StatusRefused)
	if reply, err := placer().FirstBoot(t.Context(), "run-1", 1); err != nil || reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("the refused first boot = %v, %v", reply, err)
	}
	refused := s.kept()
	j.cut = true
	if _, err := placer().FirstBoot(t.Context(), "run-1", 1); err == nil {
		t.Fatal("a first boot over a cut link was answered")
	}
	sent := s.kept().Boot
	if sent.ID == refused.Boot.ID || sent.Seq != 4 || sent.State != Sent {
		t.Fatalf("the first boot asked again is stored as %+v; want a new call numbered 4, sent", sent)
	}
	late := &hostpb.CallRequest{OpId: refused.Boot.ID, RunId: "run-1", Generation: 1, Seq: 3, Op: "boot"}
	for _, status := range []string{hostcall.StatusRefused, hostcall.StatusDone, hostcall.StatusFailed} {
		if _, err := placer().answer(refused, bootOf, late)(&hostpb.CallReply{OpId: late.GetOpId(), Status: status}, nil); !errors.Is(err, ErrReserved) || s.kept().Boot != sent {
			t.Fatalf("a late %s answer to the refused call: %v, and the new call is stored as %+v; want ErrReserved and %+v", status, err, s.kept().Boot, sent)
		}
	}
}

// A refused first boot is numbered after the generation's other calls
// too: after a stop that was answered took the next number, the boot
// asked again takes the one after it, and the VM starts. The record of
// calls made for the generation since its reservation does not stop it.
func TestARefusedFirstBootIsNumberedAfterTheGenerationsOtherCalls(t *testing.T) {
	s := newSite(t)
	j, placer := journaled(t, s, hostcall.StatusRefused)
	if reply, err := placer().FirstBoot(t.Context(), "run-1", 1); err != nil || reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("the refused first boot = %v, %v", reply, err)
	}
	// A stop numbered 4 and 5 after it, as the worker and the record have them.
	j.last, s.last = 5, 5
	s.used = errors.New("calls of this generation are recorded")
	reply, err := placer().FirstBoot(t.Context(), "run-1", 1)
	sent := j.boots[len(j.boots)-1]
	if err != nil || reply.GetStatus() != hostcall.StatusDone || sent.GetSeq() != 6 || j.started() != 1 || s.kept().Boot != (Call{ID: sent.GetOpId(), Seq: 6, State: hostcall.StatusDone}) {
		t.Fatalf("the first boot after a stop = %v, %v, sent as %v and stored as %+v; want it done as a new call numbered 6", reply, err, sent, s.kept().Boot)
	}
	if s.numbered != 1 {
		t.Fatalf("the record was asked %d times whether the generation is unused; want once, at its reservation", s.numbered)
	}
}
