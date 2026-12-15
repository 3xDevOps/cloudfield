package setup

import "sync"

// Step is a step of carried work switched on after step 1, with the
// server option that switches it on and the sentence its decision shows.
type Step struct {
	Step     int
	Option   string
	Sentence string
}

var (
	stepsMu sync.Mutex
	steps   []Step
)

// RegisterStep records a later step. A level saved while the step is off
// does not accept it, so it waits for the member's own decision.
func RegisterStep(step int, option, sentence string) {
	stepsMu.Lock()
	defer stepsMu.Unlock()
	steps = append(steps, Step{Step: step, Option: option, Sentence: sentence})
}

// Registered lists the steps registered, in order of registration.
func Registered() []Step {
	stepsMu.Lock()
	defer stepsMu.Unlock()
	return append([]Step(nil), steps...)
}
