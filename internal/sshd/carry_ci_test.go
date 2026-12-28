package sshd

import (
	"context"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type statementFake struct {
	mu     sync.Mutex
	stated []string
}

func (f *statementFake) State(_ context.Context, repository, stated string, by domain.MemberID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stated = append(f.stated, repository+"="+stated+" by "+string(by))
	return nil
}

func TestStateWorkflowDefaultGateWalk(t *testing.T) {
	statements := &statementFake{}
	e := newTestEnv(t, func(cfg *Config) { cfg.Services.CarryCI = statements })
	if err := e.store.SetWorkspaceOrigin(t.Context(), e.ws.ID, "https://github.com/acme/app.git"); err != nil {
		t.Fatal(err)
	}
	_, collaborator := addMember(t, e, "Grace", domain.RoleCollaborator, false)
	connector := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: e.member.ID, connector: "conn-1", connectorClient: "ChatGPT",
		scopes: []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}})
	assistant := context.WithValue(t.Context(), assistantCallKey{}, true)
	params := func(repository, value string) []byte {
		return repoParams(t, protocol.CarryCIStateParams{WorkspaceID: string(e.ws.ID), Repository: repository, Default: value})
	}
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		member  domain.MemberID
		params  []byte
		code    int
		message string
		stated  string
	}{
		{"admin states write", t.Context(), e.member.ID, params("acme/app", "write"), 0, "", "acme/app=write by " + string(e.member.ID)},
		{"admin clears", t.Context(), e.member.ID, params("ACME/app", ""), 0, "", "acme/app= by " + string(e.member.ID)},
		{"member", t.Context(), collaborator.ID, params("acme/app", "read"), protocol.CodeDenied,
			"carry.ci.state: permission denied: only a workspace admin can state what GitHub Actions in acme/app may write", ""},
		{"connector", connector, e.member.ID, params("acme/app", "read"), protocol.CodeDenied, "", ""},
		{"assistant", assistant, e.member.ID, params("acme/app", "read"), protocol.CodeDenied,
			"carry.ci.state: a person states this in Cloudfield, not a connector or the Assistant", ""},
		{"bad value", t.Context(), e.member.ID, params("acme/app", "admin"), protocol.CodeInvalidParams, "carry.ci.state: default must be read or write", ""},
		{"another repository", t.Context(), e.member.ID, params("acme/other", "read"), protocol.CodeInvalidParams, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(statements.stated)
			_, perr := e.srv.dispatch(tc.ctx, tc.member, protocol.MethodCarryCIState, tc.params)
			if tc.code == 0 {
				if perr != nil || len(statements.stated) != before+1 || statements.stated[before] != tc.stated {
					t.Fatalf("%+v; stated %v, want %q", perr, statements.stated, tc.stated)
				}
				return
			}
			if perr == nil || perr.Code != tc.code || tc.message != "" && perr.Message != tc.message {
				t.Fatalf("refusal = %+v, want code %d %q", perr, tc.code, tc.message)
			}
			if len(statements.stated) != before {
				t.Fatalf("a refused statement was recorded: %v", statements.stated)
			}
		})
	}
}
