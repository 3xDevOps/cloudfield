package carry

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// The member methods that lift a tree's merge floor and end that lift.
const (
	MethodLift     = protocol.MethodCarryLift
	MethodLiftUndo = protocol.MethodCarryLiftUndo
)

// Lift lets run's tree merge its own pull requests with its owner's GitHub
// login. The tree stays carried, and no sandbox changes.
func (s *Service) Lift(ctx context.Context, run domain.RunID, by Caller) error {
	root, owner, err := s.liftCheck(ctx, MethodLift, run, by)
	if err != nil {
		return err
	}
	tree := s.treeLock(root)
	tree.Lock()
	defer tree.Unlock()
	mode, lifted, err := s.mode(ctx, run)
	if err != nil {
		return fmt.Errorf("%s: %w", MethodLift, err)
	}
	if mode != ModeConfined {
		return refused(ErrNotConfined, "%s: session %s is not a confined carried session", MethodLift, run)
	}
	if lifted {
		return refused(ErrAlreadyLifted, "%s: session %s may already merge", MethodLift, run)
	}
	err = s.store.LiftCarry(ctx, store.CarryLift{
		MemberID: owner, RootRunID: root, LiftedAt: s.now(), LiftedBy: by.Member, LiftedDevice: string(by.Device),
	})
	if errors.Is(err, store.ErrConflict) {
		return refused(ErrAlreadyLifted, "%s: session %s may already merge", MethodLift, run)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", MethodLift, err)
	}
	return s.tellTree(ctx, run, root, by.Member, "%s let this session tree merge with their GitHub login.",
		"%s let this session tree merge with their GitHub login; cloudfield-internal pr merge now merges.", "lift")
}

// Undo ends the lift of run's tree, in any mode: its merges are requests
// again.
func (s *Service) Undo(ctx context.Context, run domain.RunID, by Caller) error {
	root, owner, err := s.liftCheck(ctx, MethodLiftUndo, run, by)
	if err != nil {
		return err
	}
	tree := s.treeLock(root)
	tree.Lock()
	defer tree.Unlock()
	err = s.store.UndoCarryLift(ctx, owner, root, by.Member, string(by.Device), s.now())
	if errors.Is(err, store.ErrNotFound) {
		return refused(ErrNotLifted, "%s: session %s is not allowed to merge", MethodLiftUndo, run)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", MethodLiftUndo, err)
	}
	return s.tellTree(ctx, run, root, by.Member, "%s stopped letting this session tree merge.",
		"%s stopped letting this session tree merge; cloudfield-internal pr merge asks again.", "undo")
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
	carried, err := s.marks.Marked(ctx, run)
	if err != nil {
		return ModeOff, false, fmt.Errorf("carry: read the mark of %s: %w", run, err)
	}
	mode, _, _, lifted, err = s.modeOf(ctx, run, carried)
	return mode, lifted, err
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
	errs := []error{s.sessions.Note(ctx, run, by, fmt.Sprintf(note, name))}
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
