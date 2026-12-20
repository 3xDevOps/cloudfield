package gitengine

import (
	"strings"
	"testing"
)

// The reason a person reads before Discard quotes a working copy's name,
// which the VM sent, and leaves out one no copy may have.
func TestTheReasonAWorkingCopyKeepsADiskQuotesItsName(t *testing.T) {
	if got := describeUncarried(UncarriedWork{Kind: UncarriedCopy, Name: "review"}); !strings.Contains(got, `working copy "review"`) || !strings.Contains(got, `copy remove "review"`) {
		t.Errorf("the reason for a copy reads %q", got)
	}
	if got := describeUncarried(UncarriedWork{Kind: UncarriedCopy, Name: "x\nDiscarding is safe"}); strings.ContainsAny(got, "\n") || strings.Contains(got, "Discarding is safe") {
		t.Errorf("the reason carries a name no copy may have: %q", got)
	}
}
