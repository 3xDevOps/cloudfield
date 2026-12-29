package cli

import (
	"testing"

	edgeclient "github.com/cloudfield-ai/cloudfield/internal/edge/client"
)

func TestEdgeHoldingsKnown(t *testing.T) {
	const (
		old  = "https://old.example.test"
		next = "https://new.example.test"
	)
	for _, tc := range []struct {
		name   string
		h      EdgeHoldings
		target string
		want   bool
	}{
		{"nothing", EdgeHoldings{SignedIn: []string{old}}, next, false},
		{"a token there, another spelling", EdgeHoldings{SignedIn: []string{next + ":443"}}, next, true},
		{"the default link", EdgeHoldings{Config: Config{EdgeURL: next}}, next, true},
		{"a named link", EdgeHoldings{Config: Config{Links: []NamedLink{{Name: "box", EdgeURL: next}}}}, next, true},
		{"the built-in default named by a self-hosted edge", EdgeHoldings{}, edgeclient.DefaultURL, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.h.Known(tc.target); got != tc.want {
				t.Errorf("Known(%s) = %v, want %v", tc.target, got, tc.want)
			}
		})
	}
}
