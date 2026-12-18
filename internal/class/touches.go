package class

import (
	"fmt"
	"slices"
)

// Touch is what the asking session says a person's answer leads to.
type Touch string

const (
	TouchUsers        Touch = "users"
	TouchIrreversible Touch = "irreversible"
	TouchSpend        Touch = "spend"
	TouchTeammate     Touch = "teammate"
)

// ParseTouches reads a touches list, without repeats. An unknown value is
// refused: ignoring a misspelt one would lose the strictness it meant.
func ParseTouches(in []string) ([]Touch, error) {
	var out []Touch
	for _, s := range in {
		t := Touch(s)
		switch t {
		case TouchUsers, TouchIrreversible, TouchSpend, TouchTeammate:
		default:
			return nil, fmt.Errorf("touches must be users, irreversible, spend or teammate; %q is none of them", s)
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out, nil
}
