package fleetsession

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// DiscardUnstarted has a discard also remove a VM that the very create it
// names made here and that never booted: nothing ran in it, so nothing in
// it is lost, and no release takes it. It is for a machine whose every
// session is one team's own, and is called before a link opens. Without it
// a discard for a VM that was made is answered ErrStageHeld.
func (r *Residents) DiscardUnstarted() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unstarted = true
}

var errStarted = errors.New("the VM started, or may have")

// discardUnstarted removes the VM b's create made for l's controller, with
// its disks, where this machine's own record of the VM says no boot was
// ever launched: that record is written before a boot launches anything,
// so a boot whose outcome is unknown counts as started. The machine's lock
// of the VM is held from that read until all of it is gone, and a boot
// takes the same lock. done is false for a VM it may not remove, and err
// is why one it may remove is not gone yet: the same discard goes on with
// it, and one that finished is answered done again. The session's turn is
// held, and ctx carries l.
func (r *Residents) discardUnstarted(ctx context.Context, l *workercheck.Link, b hostvm.Binding) (done bool, err error) {
	r.mu.Lock()
	on := r.unstarted
	r.mu.Unlock()
	if !on {
		return false, nil
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "discard unstarted %q %q %d %q", b.Team, b.Run, b.Generation, b.Create))
	mark := hex.EncodeToString(sum[:])
	exact := func() error {
		record, readErr := r.sessions.worker.VM(l, b.Run)
		if readErr != nil {
			return readErr
		}
		if record.Generation != b.Generation || record.Grant != b.Create {
			return errors.New("the session's VM is of another create")
		}
		return nil
	}
	recorded := exact()
	if recorded != nil && !errors.Is(recorded, workercheck.ErrNoSuchSession) {
		return false, nil
	}
	if recorded == nil {
		if err = r.teams.Release(ctx, b.Run, b.Generation, func(h hostvm.Held) (string, error) {
			if h.Booted || h.Stopped || h.Wake != 0 {
				return "", errStarted
			}
			return mark, exact()
		}); errors.Is(err, errStarted) {
			return false, nil
		}
	}
	if recorded != nil || err != nil {
		// What an earlier discard of this very create began or ended, and
		// nothing else, has its mark.
		finishErr := r.teams.Finish(ctx, b.Run, b.Generation, mark)
		switch {
		case finishErr == nil:
		case errors.Is(errors.Join(err, finishErr), hostvm.ErrBegun):
			slog.Warn("fleet sessions: the discard of a VM that never started did not finish", "team", l.Team, "session", b.Run, "generation", b.Generation, "error", errors.Join(err, finishErr))
			return true, errors.New("fleet sessions: the VM that never started is not gone yet: ask again")
		default:
			return false, nil
		}
	}
	if recorded == nil {
		if err = r.sessions.worker.Destroy(l, b.Run, b.Generation); err != nil {
			slog.Warn("fleet sessions: the checks did not retire a VM that never started", "team", l.Team, "session", b.Run, "generation", b.Generation, "error", err)
			return true, errors.New("fleet sessions: the VM that never started is gone, and its record is not retired: ask again")
		}
	}
	// Its floor goes last, once all it was held for is gone.
	if a := r.accounted(); a != nil {
		if h, held := a.Holding(wakepool.ID{Team: b.Team, Session: b.Run}); held && h.Generation == uint64(b.Generation) {
			if err = a.Failed(h); err != nil {
				return true, fmt.Errorf("fleet sessions: the room of the VM that never started is not freed: ask again: %w", err)
			}
		}
		r.removed(b.Team, b.Run, b.Generation)
	}
	return true, nil
}
