package hostvm

import (
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

// Only a machine that was told to takes a saved environment, and it starts
// the VM from its own copy, never from the name it was sent.
func TestASavedEnvironmentIsTheMachinesOwnCopy(t *testing.T) {
	const run = "run-environment"
	digest := strings.Repeat("ab", 32)
	spec := func(digest string) *hostpb.HostSpec {
		h := streamSpec(run)
		h.Image, h.ImageDigest = "cloudfield/member-one:1", digest
		return h
	}
	f := newDisksFixture(t)
	f.bound(run)
	f.teams.BindStreams(&fakeStreams{})
	if err := f.teams.Takes(run, 1, spec(digest)); err == nil || !strings.Contains(err.Error(), "staged by its digest") {
		t.Errorf("Takes where not bound = %v; want a refusal", err)
	}
	f = newDisksFixture(t)
	f.bound(run)
	f.teams.BindStreams(&fakeStreams{})
	f.teams.BindEnvironments()
	for _, bad := range []string{"../" + digest, strings.ToUpper(digest), "sha256:" + digest} {
		if err := f.teams.Takes(run, 1, spec(bad)); err == nil {
			t.Errorf("Takes of digest %q = nil; want a refusal", bad)
		}
	}
	if r := f.create(Stated(t.Context(), "create-1"), run, spec(digest)); r.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", r)
	}
	if got := f.engine.specs[0].Image; got != "cloudfield/environment:"+digest {
		t.Errorf("the VM starts from %q", got)
	}
}
