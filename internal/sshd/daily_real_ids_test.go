package sshd

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	mirrorservice "github.com/cloudfield-ai/cloudfield/internal/mirror"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// longRun is a run the secret screen counts as shaped like a secret.
var longRun = regexp.MustCompile(`[A-Za-z0-9+/_-]{48,}`)

// showsNoLongRun fails t when any string of card holds a run of 48 or
// more characters the secret screen refuses.
func showsNoLongRun(t *testing.T, what string, card protocol.DailyCard) {
	t.Helper()
	shown, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	if run := longRun.Find(shown); run != nil {
		t.Errorf("%s card shows %s", what, run)
	}
}

// TestMirrorCardsWithRealLengthCommits: each mirror card of a mirror whose
// commits are SHA-1 or SHA-256 ids is made, shows no run the secret
// screen refuses, and runs.
func TestMirrorCardsWithRealLengthCommits(t *testing.T) {
	t.Parallel()
	for _, digits := range []int{40, 64} {
		e := workspaceCardEnv(t)
		fake := e.srv.cfg.Services.Mirrors.(*mirrorRPCFake)
		observed, accepted := strings.Repeat("c", digits), strings.Repeat("a", digits)
		fake.result = mirrorservice.Result{Mirror: domain.WorkspaceMirror{WorkspaceID: e.ws.ID, SourceURL: "https://example.com/acme/web.git", Branch: "main",
			Auth: domain.MirrorAuthPublic, Generation: 3, Status: domain.MirrorStatusReady, ObservedCommit: observed, AcceptedCommit: accepted}}
		ws := string(e.ws.ID)
		for method, params := range map[string]any{
			protocol.MethodWorkspaceMirrorWarm:      protocol.WorkspaceMirrorParams{WorkspaceID: ws},
			protocol.MethodWorkspaceMirrorRefresh:   protocol.WorkspaceMirrorParams{WorkspaceID: ws},
			protocol.MethodWorkspaceMirrorDisable:   protocol.WorkspaceMirrorParams{WorkspaceID: ws},
			protocol.MethodWorkspaceMirrorAdopt:     protocol.WorkspaceMirrorAdoptParams{WorkspaceID: ws, Generation: 3, ExpectedCommit: observed},
			protocol.MethodWorkspaceMirrorConfigure: protocol.WorkspaceMirrorConfigureParams{WorkspaceID: ws, SourceURL: "https://example.com/acme/web.git", Branch: "main", Auth: "public"},
		} {
			card := mustAdminCard(t, e, e.member.ID, method, params)
			showsNoLongRun(t, method, card)
			if perr := runAdminCard(t, e, e.member.ID, method, params, card); perr != nil {
				t.Errorf("%s with %d-digit commits = %+v", method, digits, perr)
			}
		}
		if fake.adoptCommit != observed {
			t.Errorf("adopt ran on %q, want the whole commit %q", fake.adoptCommit, observed)
		}
	}
}
