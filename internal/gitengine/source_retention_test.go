package gitengine

import (
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestSourceTipSurvivesPruneWhileWaiting(t *testing.T) {
	e, _, repo := boundEngine(t)
	e.cfg.MirrorFetch = mirrorImportTransport
	ctx := t.Context()
	source, base := mirrorImportSource(t, e, true)
	req := MirrorRequest{SourceURL: source, Branch: "main", Generation: 1, Auth: domain.MirrorAuthPublic}
	if _, err := e.ConfigureWorkspaceMirror(ctx, "ws1", req); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, source, "switch", "-c", "feature")
	want := commitRandom(t, source, "selected", 64)
	selected, err := e.SourceTip(ctx, "ws1", req, "feature", 0)
	if err != nil || selected != want {
		t.Fatalf("selected %q, %v; want %q", selected, err, want)
	}
	// Another launch captures a replacement tip, then never starts.
	runCheckoutGit(t, source, "reset", "--hard", base)
	replacement := commitRandom(t, source, "replacement", 64)
	if got, fetchErr := e.SourceTip(ctx, "ws1", req, "feature", 0); fetchErr != nil || got != replacement {
		t.Fatalf("replacement %q, %v; want %q", got, fetchErr, replacement)
	}
	if advertised := runCheckoutGit(t, source, "ls-remote", repo); strings.Contains(advertised, selected) || strings.Contains(advertised, replacement) {
		t.Fatalf("advertised a private launch tip: %s", advertised)
	}
	now := time.Now()
	if err = e.expireSourcePins(ctx, repo, now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "reflog", "expire", "--expire=now", "--all")
	if err = e.pruneEvidence(ctx, "ws1"); err != nil {
		t.Fatal(err)
	}
	checkout, _, err := e.CreateRunCheckoutAt(ctx, "ws1", "run1", selected, "feature", "", "waiting", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", "HEAD"); got != selected {
		t.Fatalf("started at %s instead of %s", got, selected)
	}
	// A provisioned backup now keeps the original commit; the abandoned
	// launch must no longer hold its unrelated replacement after expiry.
	if err = e.expireSourcePins(ctx, repo, now.Add(4*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = e.pruneEvidence(ctx, "ws1"); err != nil {
		t.Fatal(err)
	}
	if !e.hasObject(ctx, repo, selected) || e.hasObject(ctx, repo, replacement) {
		t.Fatal("expected only the provisioned launch tip to survive expiry")
	}
}
