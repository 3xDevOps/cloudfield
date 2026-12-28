package vm

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

func TestOfflineSpecMapsToAnOfflineVM(t *testing.T) {
	h := newHarness(t)
	spec := sessionSpec("assistant-m1")
	spec.Env = map[string]string{"HOME": "/root"}
	spec.Offline = true
	if _, err := h.engine.create(t.Context(), "assistant-m1", spec, options{Kind: vmkind.Assistant}); err != nil {
		t.Fatal(err)
	}
	rec, err := h.engine.load("assistant-m1")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Net != offline {
		t.Errorf("Net = %d, want offline (%d)", rec.Net, offline)
	}
}
