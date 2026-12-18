package helper

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

func (t *slots) setFrozen(ctx context.Context, ref *guestpb.HelperRef, frozen bool) error {
	s, err := t.lock(ref)
	if err != nil {
		return err
	}
	defer s.op.Unlock()
	if !s.ready || s.state == slotRemoving {
		return fmt.Errorf("%w: helper %s is not running", errPaused, s.rec.Run)
	}
	if frozen && s.frozen {
		return nil
	}
	if !frozen && s.state == slotQuiesced {
		if err = t.runAgain(s); err != nil {
			return err
		}
	}
	if err = t.system.freeze(ctx, s, frozen); err != nil {
		if frozen {
			err = errors.Join(err, t.unfrozen(s))
		}
		return err
	}
	s.frozen = frozen
	return nil
}

// runAgain makes a quiesced slot active, then records it. Its trees may
// change again, so what was parked no longer stands for them. When a write
// fails the slot is active all the same: its next quiesce is a new one,
// and until then nothing removes it.
func (t *slots) runAgain(s *slot) error {
	s.state = slotActive
	for _, tree := range s.rec.Trees {
		if err := os.Remove(parkedPath(t.records, s.rec.Run, tree.Key)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return writeSlotRecord(t.records, s.recorded(slotActive))
}

// unfrozen takes in that a freeze failed, which leaves the slot's processes
// running: a quiesced slot is active again, so the next quiesce is a new
// one and nothing parked meanwhile stands.
func (t *slots) unfrozen(s *slot) error {
	s.frozen = false
	if s.state != slotQuiesced {
		return nil
	}
	return t.runAgain(s)
}

// quiesce freezes the slot, then records that it takes no more processes
// and counts the quiesce, so the git service, which reads the record, finds
// trees that hold still: the caller's hold on s.op keeps new processes out
// meanwhile. A slot that is not placed has no process and is only recorded.
func (t *slots) quiesce(ctx context.Context, ref *guestpb.HelperRef) error {
	s, err := t.lock(ref)
	if err != nil {
		return err
	}
	defer s.op.Unlock()
	if s.state == slotRemoving {
		return fmt.Errorf("%w: helper %s is being removed", errPaused, s.rec.Run)
	}
	if s.ready && !s.frozen {
		if err = t.system.freeze(ctx, s, true); err != nil {
			return errors.Join(err, t.unfrozen(s))
		}
		s.frozen = true
	}
	if s.state != slotActive {
		return nil
	}
	rec := s.recorded(slotQuiesced)
	rec.Quiesces++
	if err = writeSlotRecord(t.records, rec); err != nil {
		if s.ready {
			s.frozen = t.system.freeze(ctx, s, false) != nil
		}
		return err
	}
	s.state, s.quiesces = slotQuiesced, rec.Quiesces
	return nil
}
