package workerplacement

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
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
	cut   bool
	kept  map[string]string
	last  int64
	boots []*hostpb.CallRequest
}

func (j *journal) FirstBoot(_ context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	j.boots = append(j.boots, req)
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
		"its worker is under a later order": {func(s *site) { s.assigned[workerX] = Assignment{Worker: workerX, Epoch: 7, Seq: 5, Ref: refY} }, ErrNotAssigned},
		"its assignments cannot be read":    {func(s *site) { s.unverified = errors.New("the view is not current") }, ErrNotAssigned},
		"its reservation is closed": {func(s *site) {
			r := s.kept()
			r.Closed = true
			r.Revision++
			if err := s.store.Save(r); err != nil {
				s.t.Fatal(err)
			}
		}, ErrExpired},
		"its reservation cannot be stored": {func(s *site) { s.store.failing = true }, nil},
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
