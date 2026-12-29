package helper

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// A slot is recorded quiesced only while it is frozen by a freeze that was
// confirmed, or has no process: not placed, or placed by a boot. s.frozen
// is true only after a confirmed freeze and false from the moment a thaw
// is tried, whatever the thaw returns. The record changes before the
// memory does.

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
		// The trees may change again, so what was parked no longer
		// stands for them.
		for _, tree := range s.rec.Trees {
			if err = os.Remove(parkedPath(t.records, s.rec.Run, tree.Key)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		if err = writeSlotRecord(t.records, s.recorded(slotActive)); err != nil {
			return err
		}
		s.state = slotActive
	}
	// A freeze that fails thaws the slot again.
	s.frozen = false
	if err = t.system.freeze(ctx, s, frozen); err != nil {
		return err
	}
	s.frozen = frozen
	return nil
}

// quiesce freezes the slot, then records that it takes no more processes
// and counts the quiesce, so the git service, which reads the record, finds
// trees that hold still: the caller's hold on s.op keeps new processes out
// meanwhile. A slot that is not placed has no process and is only recorded.
// A record that cannot be written leaves the slot frozen and active, for a
// repeat or a thaw.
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
			return err
		}
		s.frozen = true
	}
	if s.state != slotActive {
		return nil
	}
	rec := s.recorded(slotQuiesced)
	rec.Quiesces++
	if err = writeSlotRecord(t.records, rec); err != nil {
		return err
	}
	s.state, s.quiesces = slotQuiesced, rec.Quiesces
	return nil
}
