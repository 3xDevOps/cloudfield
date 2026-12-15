package tools

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/class"
	"github.com/3xDevOps/cloudfield/internal/class/classtest"
	"github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestEveryStateChangingMethodHasAClass(t *testing.T) {
	methods := []string{protocol.MethodRunAdopt, protocol.MethodRunReview}
	for method, tier := range tiers {
		if tier != tierRead || grant.Acts(method) {
			methods = append(methods, method)
		}
	}
	for _, method := range methods {
		row, ok := classtest.Methods[method]
		if !ok || row.Class == class.Unset {
			t.Errorf("%s changes state and has no class", method)
			continue
		}
		if _, restricted, _ := grant.Capability(method, false); restricted != row.Restricted {
			t.Errorf("%s: restricted %v, its row says %v", method, restricted, row.Restricted)
		}
	}
}
