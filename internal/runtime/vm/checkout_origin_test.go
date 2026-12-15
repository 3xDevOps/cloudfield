package vm

import (
	"context"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// originNow answers VMCheckout with the origin the server holds now.
type originNow struct{ origin *string }

func (originNow) VMCheckoutDisk(context.Context, string, string, int, int) (string, guest.Checkout, bool, error) {
	return "", guest.Checkout{}, false, nil
}

func (o originNow) VMCheckout(domain.RunID, int, int) (guest.Checkout, bool, error) {
	return guest.Checkout{Key: "run-o", Origin: *o.origin}, true, nil
}

func (originNow) InstallVMCheckoutHead(context.Context, domain.RunID, *guest.Git) error { return nil }

func TestCheckoutSetsOriginOnEveryBootOnceTheEndpointIsInvolved(t *testing.T) {
	const workspace, endpoint = "https://example.invalid/project.git", "http://git.cloudfield.internal/ws-1.git"
	h := newHarness(t)
	origin := workspace
	h.engine.cfg.CheckoutDisks = originNow{&origin}
	rec := &record{Key: "run-o", CheckoutDisks: []checkoutDisk{{Target: "/workspace", Checkout: guest.Checkout{Key: "run-o", Origin: workspace}}}}
	boot := func() bool {
		t.Helper()
		out, err := h.engine.checkoutIdentities(rec)
		if err != nil {
			t.Fatal(err)
		}
		return out[0].SetOrigin
	}
	if boot() {
		t.Error("a checkout never confined sets its origin past the first boot")
	}
	origin = "https://example.invalid/moved.git"
	if boot() {
		t.Error("a workspace origin change sets the origin of a checkout never confined")
	}
	origin = endpoint
	if !boot() {
		t.Error("the boot after the origin became the endpoint does not set it")
	}
	if !boot() {
		t.Error("a later confined boot does not set the origin")
	}
	origin = workspace
	if !boot() || !boot() {
		t.Error("the boots after the origin went back to the workspace's do not set it")
	}
}
