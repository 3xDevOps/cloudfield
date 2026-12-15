package shadow

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Verdict is what a condition would have made of a recorded call.
type Verdict string

const (
	VerdictPass    Verdict = "pass"
	VerdictCard    Verdict = "card"
	VerdictPark    Verdict = "park"
	VerdictRefuse  Verdict = "refuse"
	VerdictUnknown Verdict = "unknown"
)

func (v Verdict) valid() bool {
	switch v {
	case VerdictPass, VerdictCard, VerdictPark, VerdictRefuse, VerdictUnknown:
		return true
	}
	return false
}

// Condition is a rule that could let a call pass at an authority level.
// Its version is bumped with any change to its code; a condition that
// needs a fact a record lacks returns VerdictUnknown.
type Condition interface {
	Name() string
	Version() int
	Levels() []int
	DryRun(ctx context.Context, c Call, f Facts, level int) (Verdict, string, error)
}

// Floor refuses what no condition may pass.
type Floor func(ctx context.Context, c Call, f Facts) (refused bool, reason string)

var registry struct {
	sync.Mutex
	conds []Condition
}

// Register adds a condition to those Fill dry-runs.
func Register(c Condition) {
	registry.Lock()
	defer registry.Unlock()
	registry.conds = append(registry.conds, c)
}

// Registered returns the registered conditions.
func Registered() []Condition {
	registry.Lock()
	defer registry.Unlock()
	return append([]Condition(nil), registry.conds...)
}

// VerdictRow is one dry-run verdict.
type VerdictRow struct {
	CallID           string
	Level            int
	Condition        string
	ConditionVersion int
	Verdict          Verdict
	Reason           string
	FloorRefused     bool
	At               time.Time
}

// VerdictStore keeps dry-run verdicts.
type VerdictStore interface {
	// CallsWithoutVerdict lists recorded calls with no verdict of the
	// condition's version at level, oldest first.
	CallsWithoutVerdict(ctx context.Context, condition string, version, level, limit int) ([]Row, error)
	// PutVerdict stores v unless a verdict for its call, level, condition
	// and version exists.
	PutVerdict(ctx context.Context, v VerdictRow) error
}

const fillBatch = 200

// Fill dry-runs each condition at each level it declares over every
// recorded call without that verdict. floor is asked first; a call it
// refuses is recorded as refuse, whatever the condition says.
func Fill(ctx context.Context, s VerdictStore, conds []Condition, floor Floor) error {
	if len(conds) > 0 && floor == nil {
		return errors.New("shadow: fill: conditions run only behind the floor")
	}
	for _, cond := range conds {
		if cond.Version() < 1 {
			return fmt.Errorf("shadow: condition %s has version %d; versions start at 1", cond.Name(), cond.Version())
		}
		for _, level := range cond.Levels() {
			for {
				calls, err := s.CallsWithoutVerdict(ctx, cond.Name(), cond.Version(), level, fillBatch)
				if err != nil {
					return fmt.Errorf("shadow: fill %s: %w", cond.Name(), err)
				}
				for _, c := range calls {
					v, err := dryRun(ctx, cond, floor, c, level)
					if err != nil {
						return err
					}
					if err := s.PutVerdict(ctx, v); err != nil {
						return fmt.Errorf("shadow: fill %s: %w", cond.Name(), err)
					}
				}
				if len(calls) < fillBatch {
					break
				}
			}
		}
	}
	return nil
}

func dryRun(ctx context.Context, cond Condition, floor Floor, c Row, level int) (VerdictRow, error) {
	v := VerdictRow{CallID: c.ID, Level: level, Condition: cond.Name(), ConditionVersion: cond.Version(), At: time.Now().UTC()}
	if refused, reason := floor(ctx, c.Call, c.Facts); refused {
		v.Verdict, v.Reason, v.FloorRefused = VerdictRefuse, reason, true
		return v, nil
	}
	verdict, reason, err := cond.DryRun(ctx, c.Call, c.Facts, level)
	if err != nil {
		return v, fmt.Errorf("shadow: dry run %s v%d on %s: %w", cond.Name(), cond.Version(), c.ID, err)
	}
	if !verdict.valid() {
		return v, fmt.Errorf("shadow: dry run %s v%d on %s returned %q", cond.Name(), cond.Version(), c.ID, verdict)
	}
	v.Verdict, v.Reason = verdict, reason
	return v, nil
}

// Lacks reports whether f is missing any of keys.
func (f Facts) Lacks(keys ...string) bool {
	for _, k := range keys {
		if _, ok := f[k]; !ok {
			return true
		}
	}
	return false
}
