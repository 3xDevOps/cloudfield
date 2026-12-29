package sshd

import (
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// refusedAlike asserts that two calls failed with the same wire error once
// the ids each echoes are blanked.
func refusedAlike(t *testing.T, what string, got, want error, echoed ...string) {
	t.Helper()
	if got == nil || want == nil {
		t.Fatalf("%s: got %v, want %v; want both refused", what, got, want)
	}
	pairs := make([]string, 0, 2*len(echoed))
	for _, id := range echoed {
		pairs = append(pairs, id, "<id>")
	}
	echo := strings.NewReplacer(pairs...)
	g, m := wireErrOf(t, got), wireErrOf(t, want)
	if g.Code != m.Code || echo.Replace(g.Message) != echo.Replace(m.Message) {
		t.Fatalf("%s: got %d %q, want %d %q; want them identical", what, g.Code, g.Message, m.Code, m.Message)
	}
}

// An admin cannot edit, or learn anything about, a member they do not see:
// renaming, recoloring, setting the git identity of N, removing N's
// sign-in, or revoking N from wsA, answers exactly as for a member that
// does not exist.
func TestAdminEditsOfAnInvisibleMemberReadAsMissing(t *testing.T) {
	t.Parallel()
	w := newScopeWorld(t)
	const missing = "mem-doesnotexist"
	n := string(w.n.ID)
	cases := []struct {
		method  string
		hidden  any
		nothing any
	}{
		{protocol.MethodMemberRename, protocol.MemberRenameParams{MemberID: n, DisplayName: "Eve"},
			protocol.MemberRenameParams{MemberID: missing, DisplayName: "Eve"}},
		{protocol.MethodMemberColor, protocol.MemberColorParams{MemberID: n, Color: "#e6194b"},
			protocol.MemberColorParams{MemberID: missing, Color: "#e6194b"}},
		{protocol.MethodMemberGit, protocol.MemberGitParams{MemberID: n, Name: "Eve", Email: "eve@example.com"},
			protocol.MemberGitParams{MemberID: missing, Name: "Eve", Email: "eve@example.com"}},
		{protocol.MethodMemberIdentityRemove, protocol.MemberIdentityRemoveParams{MemberID: n, Provider: "github", Subject: "1"},
			protocol.MemberIdentityRemoveParams{MemberID: missing, Provider: "github", Subject: "1"}},
		{protocol.MethodWorkspaceAccessRevoke, protocol.WorkspaceAccessRevokeParams{WorkspaceID: string(w.wsA.ID), MemberID: n},
			protocol.WorkspaceAccessRevokeParams{WorkspaceID: string(w.wsA.ID), MemberID: missing}},
	}
	for _, tc := range cases {
		refusedAlike(t, "A "+tc.method, w.call(t, "A", tc.method, tc.hidden, nil), w.call(t, "A", tc.method, tc.nothing, nil), n, missing)
	}
}

// Changing or disabling another member is for that member and super
// admins: an admin who sees U may still approve and read U's sign-ins, but
// not rename, recolor, set the git identity of, or remove a sign-in of U.
func TestEditingAnotherMemberIsForThemselvesOrASuperAdmin(t *testing.T) {
	t.Parallel()
	w := newScopeWorld(t)
	u := string(w.u.ID)
	edits := []struct {
		method string
		params any
	}{
		{protocol.MethodMemberRename, protocol.MemberRenameParams{MemberID: u, DisplayName: "Uma"}},
		{protocol.MethodMemberColor, protocol.MemberColorParams{MemberID: u, Color: "#e6194b"}},
		{protocol.MethodMemberGit, protocol.MemberGitParams{MemberID: u, Name: "Uma", Email: "uma@example.com"}},
		{protocol.MethodMemberIdentityRemove, protocol.MemberIdentityRemoveParams{MemberID: u, Provider: "github", Subject: "1"}},
	}
	for _, c := range edits {
		err := w.call(t, "A", c.method, c.params, nil)
		if pe := wireErrOf(t, err); pe.Code != protocol.CodeDenied || pe.Message != c.method+": only the member themself or a super admin may do this" {
			t.Errorf("A %s of U = %v, want denied", c.method, err)
		}
	}
	for _, who := range []string{"S", "U"} {
		for _, c := range edits[:3] {
			if err := w.call(t, who, c.method, c.params, nil); err != nil {
				t.Errorf("%s %s of U: %v", who, c.method, err)
			}
		}
	}
	if err := w.call(t, "A", protocol.MethodMemberIdentityList, protocol.MemberIdentityListParams{MemberID: u}, nil); err != nil {
		t.Errorf("A reads U's sign-ins: %v", err)
	}
}

// A connector that is not the caller's, unless the caller is a super
// admin, answers connector.revoke exactly as an unknown id.
func TestRevokingAnotherMembersConnectorReadsAsUnknown(t *testing.T) {
	t.Parallel()
	w := newScopeWorld(t)
	connectors := map[string]string{}
	for name, m := range map[string]*domain.Member{"U": w.u, "N": w.n, "B": w.b} {
		now := time.Now()
		c := &store.Connector{Member: m.ID, ClientID: "client", ClientName: "Claude", RedirectHost: "claude.ai", Resource: "https://cloudfield.test/mcp",
			Scopes: []string{ConnectorScopeRead}, CreatedAt: now}
		if err := w.e.store.(store.ConnectorStore).CreateConnector(t.Context(), c, store.ConnectorTokens{Access: "a" + name, AccessExpiresAt: now.Add(time.Hour),
			Refresh: "r" + name, RefreshExpiresAt: now.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		connectors[name] = c.ID
	}
	const missing = "con-doesnotexist"
	revoke := func(who, id string) error {
		return w.call(t, who, protocol.MethodConnectorRevoke, protocol.ConnectorRevokeParams{ConnectorID: id}, nil)
	}
	for _, owner := range []string{"U", "N", "B"} {
		id := connectors[owner]
		refusedAlike(t, "A revokes "+owner+"'s connector", revoke("A", id), revoke("A", missing), id, missing)
	}
	if err := revoke("U", connectors["U"]); err != nil {
		t.Errorf("U revokes their own connector: %v", err)
	}
	if err := revoke("S", connectors["N"]); err != nil {
		t.Errorf("S revokes N's connector: %v", err)
	}
	list := func(who string) protocol.ConnectorListResult {
		t.Helper()
		var out protocol.ConnectorListResult
		if err := w.call(t, who, protocol.MethodConnectorList, struct{}{}, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, who := range []string{"U", "S", "B"} {
		if len(list(who).SignedOut) != 0 {
			t.Fatalf("%s saw a sign-out after U disconnected and S removed N's connector", who)
		}
	}
	out := list("N")
	if len(out.Connectors) != 0 || len(out.SignedOut) != 1 || out.SignedOut[0].Reason != "" || out.SignedOut[0].ClientName != "Claude" {
		t.Fatalf("N's sign-out = %+v", out)
	}
	live := list("B")
	if len(live.Connectors) != 1 || live.Connectors[0].ExpiresAt == "" {
		t.Fatalf("B's connector has no deadline: %+v", live)
	}
	assistant := w.e.srv.AssistantLocal(w.n.ID)
	raw, perr := assistant.Call(t.Context(), protocol.MethodConnectorList, nil)
	if perr != nil || strings.Contains(string(raw), "signed_out") {
		t.Fatalf("assistant connector list = %s, %v", raw, perr)
	}
	id := out.SignedOut[0].ID
	dismiss := func(who, id string) error {
		return w.call(t, who, protocol.MethodConnectorRevoke, map[string]any{"connector_id": id, "dismiss": true}, nil)
	}
	if _, perr := assistant.Call(t.Context(), protocol.MethodConnectorRevoke, []byte(`{"connector_id":"`+id+`","dismiss":true}`)); perr == nil {
		t.Fatal("assistant dismissed a sign-out")
	}
	if dismiss("S", id) == nil || dismiss("B", connectors["B"]) == nil || dismiss("B", signOutPrefix+connectors["B"]) == nil {
		t.Fatal("dismiss accepted another member's record or a live connector")
	}
	if err := dismiss("N", id); err != nil || len(list("N").SignedOut) != 0 || len(list("B").Connectors) != 1 {
		t.Fatalf("N dismisses the sign-out: %v", err)
	}
	var audit protocol.AuditListResult
	if err := w.call(t, "N", protocol.MethodAuditList, protocol.AuditListParams{ConnectorID: id}, &audit); err != nil || len(audit.Entries) != 0 {
		t.Fatalf("dismissal listed as a revocation: %+v, %v", audit, err)
	}
}

// An admin revokes a device signing in registered for a member below
// admin; a device a person approved is its member's or a super admin's to
// revoke.
func TestDeviceRevokeRights(t *testing.T) {
	t.Parallel()
	w := newScopeWorld(t)
	ctx := t.Context()
	ids := identities(t, w.e)
	subject := "subject-" + string(w.u.ID)
	if err := ids.BindIdentity(ctx, &domain.Identity{Member: w.u.ID, Provider: "github", Subject: subject, Login: "u", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	device := func(status domain.DeviceStatus) *domain.Device {
		t.Helper()
		dev := &domain.Device{Member: w.u.ID, Provider: "github", Subject: subject, Credential: edgeproto.DeviceKeyLine(newSigner(t).PublicKey()),
			Label: "laptop", Status: status}
		if status == domain.DeviceApproved {
			dev.ApprovedBy = w.u.ID
		}
		if err := ids.RegisterDevice(ctx, dev); err != nil {
			t.Fatal(err)
		}
		return dev
	}
	revoke := func(who string, dev *domain.Device) error {
		return w.call(t, who, protocol.MethodMemberDeviceRevoke, protocol.MemberDeviceRevokeParams{DeviceID: string(dev.ID)}, nil)
	}
	if err := revoke("A", device(domain.DeviceRegistered)); err != nil {
		t.Errorf("A revokes U's registered device: %v", err)
	}
	approved := device(domain.DeviceApproved)
	if err := revoke("A", approved); wireErrOf(t, err).Code != protocol.CodeDenied {
		t.Errorf("A revokes U's approved device = %v, want denied", err)
	}
	if err := revoke("S", approved); err != nil {
		t.Errorf("S revokes U's approved device: %v", err)
	}
}
