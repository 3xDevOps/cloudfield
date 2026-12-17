package sshd

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type previewTestService struct {
	*developmentTestService
	ended chan struct{}
}

func (s *previewTestService) ServePreview(ctx context.Context, run domain.Run, principal control.Principal, conn io.ReadWriteCloser, authorize func(context.Context) error) error {
	if err := authorize(ctx); err != nil {
		return err
	}
	if principal.Kind != control.PrincipalMember || principal.MemberID != run.MemberID {
		return &protocol.Error{Code: protocol.CodeInternal, Message: "wrong principal"}
	}
	if err := writeJSONLine(conn, protocol.DevStreamResponse{OK: true, SessionID: "preview-test"}); err != nil {
		return err
	}
	<-ctx.Done()
	close(s.ended)
	return nil
}

func TestPreviewRequiresOwnerEvenWithSteerAndAccountAccess(t *testing.T) {
	e := newTestEnv(t, nil)
	key, other := addMember(t, e, "preview collaborator", domain.RoleCollaborator, false)
	if _, err := e.store.ShareAccount(t.Context(), e.member.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	e.srv.cfg.Services.Development = &previewTestService{&developmentTestService{env: e}, make(chan struct{})}
	req := protocol.DevRunParams{RunID: string(e.run.ID)}
	if _, _, _, err := e.srv.developmentAuthority(t.Context(), other.ID, req.RunID); err != nil {
		t.Fatal(err)
	}
	client, _ := developmentSSHClient(t, e, key)
	_, ack := requestDevelopmentSSHStream(t, client, protocol.SubsystemDevPreview, req)
	if ack.OK || ack.Code != protocol.CodeDenied {
		t.Fatalf("non-owner preview = %+v", ack)
	}
}

func TestPreviewCancelsIdleService(t *testing.T) {
	for _, reason := range []string{"disconnect", "handoff"} {
		t.Run(reason, func(t *testing.T) {
			e := newTestEnv(t, nil)
			service := &previewTestService{&developmentTestService{env: e}, make(chan struct{})}
			e.srv.cfg.Services.Development = service
			client := e.dial(t)
			stream := openDevelopmentSSHStream(t, client, protocol.SubsystemDevPreview, protocol.DevRunParams{RunID: string(e.run.ID)})
			if reason == "handoff" {
				_, other := addMember(t, e, "new owner", domain.RoleCollaborator, false)
				if err := e.store.TransferRun(t.Context(), e.run.ID, other.ID); err != nil {
					t.Fatal(err)
				}
			} else if err := stream.ch.Close(); err != nil {
				t.Fatal(err)
			}
			waitDevelopmentSignal(t, service.ended, 3*time.Second, "idle preview cancellation")
		})
	}
}
