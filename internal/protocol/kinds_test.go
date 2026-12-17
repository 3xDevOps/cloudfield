package protocol

import (
	"os"
	"strings"
	"testing"
)

// Every screen kind the server writes has a draw name the dashboard
// declares, so the dashboard is sent the screen and not the update row.
func TestEveryScreenKindHasADrawName(t *testing.T) {
	raw, err := os.ReadFile("../../web/src/lib/kinds.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{ScreenRuleKind, ScreenMemoryKind, PresentRecommend, PresentOrder, PresentOpen} {
		if name := DrawScreen(kind); !strings.Contains(string(raw), "'"+name+"'") {
			t.Errorf("web/src/lib/kinds.ts does not declare %s", name)
		}
	}
}
