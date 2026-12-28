package carry

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The member methods that lift a tree's merge floor and end that lift.
const (
	MethodLift     = protocol.MethodCarryLift
	MethodLiftUndo = protocol.MethodCarryLiftUndo
)

// Lift lets run's tree merge its own pull requests with its owner's GitHub
// login. The tree stays carried, and no sandbox changes. When seen is set
// and is no longer the version of the tree's mark, or the mark changes
// after Lift read it, it returns store.ErrCarryChanged.
func (s *Service) Lift(ctx context.Context, run domain.RunID, by Caller, seen *int) error {
	root, owner, err := s.liftCheck(ctx, MethodLift, run, by)
	if err != nil {
		return err
	}
	// Stopping it stays open to the owner anywhere; letting the tree merge needs them on a signed-in device.
	if by.Device == "" {
		return refused(ErrNotPerson, "%s: only you can allow merging, from the Cloudfield app or the cloudfield CLI on a signed-in device", MethodLift)
	}
	tree := s.treeLock(root)
	tree.Lock()
	defer tree.Unlock()
	version, err := s.seen(ctx, MethodLift, owner, run, seen)
	if err != nil {
		return err
	}
	mode, why, lifted, err := s.modeWhy(ctx, run)
	if err != nil {
		return fmt.Errorf("%s: %w", MethodLift, err)
	}
	if mode != ModeConfined {
		confined, cerr := s.Confined(ctx, run)
		if cerr != nil {
			return fmt.Errorf("%s: %w", MethodLift, cerr)
		}
		if !confined && mode == ModeFallback && why != reason.Running {
			return refused(ErrNotConfined, "lift: session %s is carried but runs as an ordinary session, with your GitHub login, because %s; "+
				"it merges with that login, so there is nothing to allow", run, why.Words())
		}
		if !confined {
			return refused(ErrNotConfined, "lift: session %s is not a carried session", run)
		}
		if mode == ModeFallback {
			return refused(ErrNotConfined, "lift: session %s runs as a carried session, but %s, so it cannot be allowed to merge by itself; "+
				"allow each of its merge requests on Needs you, from the Cloudfield app or the cloudfield CLI on a signed-in device", run, why.Words())
		}
		return refused(ErrNotConfined, "lift: session %s started as a carried session and still runs as one, but it is not carried now, so it cannot be allowed to merge by itself; "+
			"allow each of its merge requests on Needs you, from the Cloudfield app or the cloudfield CLI on a signed-in device", run)
	}
	if lifted {
		return refused(ErrAlreadyLifted, "%s: session %s may already merge", MethodLift, run)
	}
	err = s.store.LiftCarry(ctx, store.CarryLift{
		MemberID: owner, RootRunID: root, LiftedAt: s.now(), LiftedBy: by.Member, LiftedDevice: string(by.Device), Seen: &version,
	})
	if errors.Is(err, store.ErrConflict) {
		return refused(ErrAlreadyLifted, "%s: session %s may already merge", MethodLift, run)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", MethodLift, err)
	}
	return s.tellTree(ctx, run, root, by.Member, "%s let this session tree merge with their GitHub login.",
		"%s let this session tree merge with their GitHub login; "+mergeCommand+" now merges.", "lift")
}

// Undo ends the lift of run's tree, in any mode: its merges are requests
// again. seen is as for Lift.
func (s *Service) Undo(ctx context.Context, run domain.RunID, by Caller, seen *int) error {
	root, owner, err := s.liftCheck(ctx, MethodLiftUndo, run, by)
	if err != nil {
		return err
	}
	tree := s.treeLock(root)
	tree.Lock()
	defer tree.Unlock()
	if _, err = s.seen(ctx, MethodLiftUndo, owner, run, seen); err != nil {
		return err
	}
	err = s.store.UndoCarryLift(ctx, owner, root, by.Member, string(by.Device), s.now(), seen)
	if errors.Is(err, store.ErrNotFound) {
		return refused(ErrNotLifted, "%s: session %s is not allowed to merge", MethodLiftUndo, run)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", MethodLiftUndo, err)
	}
	return s.tellTree(ctx, run, root, by.Member, "%s stopped letting this session tree merge.",
		"%s stopped letting this session tree merge; "+mergeCommand+" asks again.", "undo")
}

// WhileLifted runs fn while run is confined and its tree lifted, and
// reports whether fn ran. A lift and its undo of run's tree wait for fn,
// so fn never runs after an undo returned; other trees do not wait.
func (s *Service) WhileLifted(ctx context.Context, run domain.RunID, fn func(context.Context) error) (bool, error) {
	root, _, err := s.store.CarryTreeOwner(ctx, run)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("carry: read the session tree of %s: %w", run, err)
	}
	tree := s.treeLock(root)
	tree.RLock()
	defer tree.RUnlock()
	mode, lifted, err := s.mode(ctx, run)
	if err != nil {
		return false, err
	}
	if mode != ModeConfined || !lifted {
		return false, nil
	}
	return true, fn(ctx)
}

// treeLock is the lock of the tree whose root is root.
func (s *Service) treeLock(root domain.RunID) *sync.RWMutex {
	s.liftMu.Lock()
	defer s.liftMu.Unlock()
	if s.trees == nil {
		s.trees = map[domain.RunID]*sync.RWMutex{}
	}
	if s.trees[root] == nil {
		s.trees[root] = &sync.RWMutex{}
	}
	return s.trees[root]
}

// seen returns the version of owner's mark of run's tree, 0 for none, and
// store.ErrCarryChanged when seen is set and is not it, so a caller who saw
// another mark is told that before any refusal of the mark it did not see.
func (s *Service) seen(ctx context.Context, method string, owner domain.MemberID, run domain.RunID, seen *int) (int, error) {
	version := 0
	row, err := s.store.CarriedTreeOf(ctx, owner, run)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return 0, fmt.Errorf("%s: %w", method, err)
	default:
		version = row.Version
	}
	if seen != nil && version != *seen {
		return 0, fmt.Errorf("%s: the mark of %s is at version %d, not %d: %w", method, run, version, *seen, store.ErrCarryChanged)
	}
	return version, nil
}

// liftCheck refuses everyone but a person who owns run's tree.
func (s *Service) liftCheck(ctx context.Context, method string, run domain.RunID, by Caller) (domain.RunID, domain.MemberID, error) {
	if !by.Person {
		return "", "", refused(ErrNotPerson, "%s: a person lifts this in Cloudfield, not a connector or the Assistant", method)
	}
	root, owner, err := s.store.CarryTreeOwner(ctx, run)
	if err != nil {
		return "", "", fmt.Errorf("%s: read the session tree of %s: %w", method, run, err)
	}
	if by.Member != owner {
		name, err := s.sessions.Name(ctx, owner)
		if err != nil {
			return "", "", fmt.Errorf("%s: read member %s: %w", method, owner, err)
		}
		return "", "", refused(ErrNotOwner, "%s: permission denied: only %s, whose GitHub login this session uses, can let it merge", method, name)
	}
	return root, owner, nil
}

// mode reads run's mark and gives its mode and whether it may merge.
func (s *Service) mode(ctx context.Context, run domain.RunID) (mode Mode, lifted bool, err error) {
	mode, _, lifted, err = s.modeWhy(ctx, run)
	return mode, lifted, err
}

// modeWhy is mode with the reason a carried run is in fallback.
func (s *Service) modeWhy(ctx context.Context, run domain.RunID) (mode Mode, why reason.Reason, lifted bool, err error) {
	carried, err := s.marks.Marked(ctx, run)
	if err != nil {
		return ModeOff, "", false, fmt.Errorf("carry: read the mark of %s: %w", run, err)
	}
	mode, why, _, lifted, err = s.modeOf(ctx, run, carried)
	return mode, why, lifted, err
}

// tellTree writes note on run's timeline and sends message to each confined
// session of root's tree.
func (s *Service) tellTree(ctx context.Context, run, root domain.RunID, by domain.MemberID, note, message, key string) error {
	name, err := s.sessions.Name(ctx, by)
	if err != nil {
		return fmt.Errorf("carry: read member %s: %w", by, err)
	}
	tree, err := s.store.CarryTree(ctx, root)
	if err != nil {
		return fmt.Errorf("carry: read the session tree of %s: %w", root, err)
	}
	errs := []error{s.sessions.Note(ctx, run, by, fmt.Sprintf(note, name), false)}
	stamp := s.now().UnixNano()
	for _, member := range tree {
		mode, _, err := s.mode(ctx, member)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if mode == ModeConfined {
			errs = append(errs, s.sessions.Message(ctx, member, fmt.Sprintf(message, name), fmt.Sprintf("carry-%s-%s-%d", key, root, stamp)))
		}
	}
	return errors.Join(errs...)
}
