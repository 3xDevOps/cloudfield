package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestResourceMapIsOffWithoutItsServerOption(t *testing.T) {
	for _, on := range []bool{false, true} {
		s, err := New(t.Context(), Config{DataDir: t.TempDir(), Runtime: workspaceDeletionRuntime{}, StandardImage: "busybox:1.36", ResourceMap: on})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		member := memoryMember(t, s, "member-a")
		if feature := slices.Contains(memoryFeatures(t, s, member), protocol.FeatureResourceMap); feature != on {
			t.Errorf("resource-map enabled = %t, advertised = %t", on, feature)
		}
		var result protocol.ResourceMapResult
		perr := memoryCall(t, s, member, protocol.MethodSystemResourceMap, struct{}{}, &result)
		if !on {
			if perr == nil || perr.Code != protocol.CodeUnavailable || !strings.Contains(perr.Message, "-resource-map") {
				t.Errorf("off: error = %v, want the call refused", perr)
			}
			continue
		}
		if perr != nil {
			t.Fatal(perr)
		}
		if result.Sessions == nil || len(result.Sessions) != 0 || result.IntervalMS != 10000 {
			t.Errorf("on: result = %+v, want an empty list refreshed every ten seconds", result)
		}
		for _, total := range []protocol.ResourceMapTotal{result.CPU, result.Memory, result.Disk} {
			if total.Limit != nil || total.Free != nil {
				t.Errorf("no team limit: %+v, want no limit or free amount", total)
			}
		}
	}
}
