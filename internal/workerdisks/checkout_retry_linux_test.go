package workerdisks

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"google.golang.org/protobuf/proto"
)

func TestBoundCheckoutDiscardAfterRestart(t *testing.T) {
	for cut, name := range []string{"checkout removed", "state removed", "branch released"} {
		t.Run(name, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			open := func() *Provider {
				p := New(dir, &fileDisks{}, "var/lib/state", "/var/lib/state")
				t.Cleanup(func() {
					if err := p.Close(); err != nil {
						t.Error(err)
					}
				})
				return p
			}
			p := open()
			b := stagedBinding(t, dir, teamA, 2)
			live := b
			live.Run, live.Create = "run-2", "create-2"
			live.Checkout = proto.Clone(b.Checkout).(*hostpb.CheckoutStage)
			live.Checkout.Branch = "work-2"
			if err := p.Prepare(ctx, b); err != nil {
				t.Fatal(err)
			}
			if err := p.Prepare(ctx, live); err != nil {
				t.Fatal(err)
			}
			g, root, err := p.git(teamA)
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256([]byte("discard " + b.Create))
			mark := hex.EncodeToString(sum[:])
			if err := p.Mark(ctx, teamA, b.Run, b.Generation, mark); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(recordPath(root, b.Run)); err != nil {
				t.Fatal(err)
			}
			rec := recordOf(b)
			if err := g.DiscardRunCheckout(ctx, domain.RunID(rec.CheckoutKey)); err != nil {
				t.Fatal(err)
			}
			if cut >= 1 {
				// Without a claim clear stops before releasing the branch.
				if err := p.clear(ctx, teamA, b.Run, b.Generation, root, nil); err != nil {
					t.Fatal(err)
				}
			}
			wantBranch := rec.Commit
			if cut >= 2 {
				if err := p.release(ctx, teamA, root, rec); err != nil {
					t.Fatal(err)
				}
				wantBranch = ""
			}
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			p = open()
			wrong := b
			wrong.Create = "create-3"
			if err := p.Discard(ctx, wrong); err == nil {
				t.Fatal("another create continued the discard")
			}
			if claim, ok, err := readClaim(root, b.Run); err != nil || !ok || claim != rec {
				t.Fatalf("discard claim = %+v, %v", claim, err)
			}
			if tie, ok, err := readTie(root, b.Run); err != nil || !ok || tie.Mark != mark || tie.Generation != b.Generation {
				t.Fatalf("discard tie = %+v, %v", tie, err)
			}
			state := statePath(root, b.Run, b.Generation)
			checkout := checkoutPath(root, rec.CheckoutKey)
			if present(t, checkout) || present(t, state) != (cut == 0) || branchAt(t, root, rec.Branch) != wantBranch {
				t.Fatal("unexpected checkout, state or branch before retry")
			}
			for range 2 {
				if err := p.Discard(ctx, b); err != nil {
					t.Fatal(err)
				}
				for _, path := range []string{recordPath(root, b.Run), checkout, state, claimPath(root, b.Run), tiePath(root, b.Run)} {
					if present(t, path) {
						t.Fatalf("discard left %s", path)
					}
				}
				if got := branchAt(t, root, rec.Branch); got != "" {
					t.Fatalf("discard left branch at %s", got)
				}
				if _, err := p.Bound(ctx, live); err != nil {
					t.Fatal(err)
				}
				if claim, ok, err := readClaim(root, live.Run); err != nil || !ok || claim != recordOf(live) {
					t.Fatalf("live claim = %+v, %v", claim, err)
				}
				for _, branch := range []string{live.Checkout.Branch, rec.BaseBranch} {
					if got := branchAt(t, root, branch); got != rec.Commit {
						t.Fatalf("branch %s = %q, want %s", branch, got, rec.Commit)
					}
				}
			}
		})
	}
}
