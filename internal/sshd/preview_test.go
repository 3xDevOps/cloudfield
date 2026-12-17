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

type readingPreviewService struct {
	*developmentTestService
	conn  chan io.Closer
	ended chan struct{}
}

func (s *readingPreviewService) ServePreview(_ context.Context, _ domain.Run, _ control.Principal, conn io.ReadWriteCloser, _ func(context.Context) error) error {
	s.conn <- conn
	if err := writeJSONLine(conn, protocol.DevStreamResponse{OK: true, SessionID: "preview-test"}); err != nil {
		return err
	}
	_, _ = conn.Read(make([]byte, 1))
	close(s.ended)
	return nil
}

func TestPreviewCloseReleasesReaderWithoutPeerAcknowledgement(t *testing.T) {
	for _, mode := range []string{"missing ack", "blocked writer", "responsive"} {
		t.Run(mode, func(t *testing.T) {
			e := newTestEnv(t, nil)
			service := &readingPreviewService{&developmentTestService{env: e}, make(chan io.Closer, 1), make(chan struct{})}
			e.srv.cfg.Services.Development = service
			req := protocol.DevRunParams{RunID: string(e.run.ID)}
			if mode == "blocked writer" {
				client, raw := developmentSSHClient(t, e, e.signer)
				openDevelopmentSSHStream(t, client, protocol.SubsystemDevPreview, req)
				raw.stall.Store(true)
				go func() { _ = (<-service.conn).Close() }()
				waitDevelopmentSignal(t, raw.blocked, 3*time.Second, "preview close write")
				waitDevelopmentSignal(t, raw.released, 3*time.Second, "preview packet writer")
			} else {
				client, conn := pausedSSHClient(t, e)
				sibling, err := client.NewSession()
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = sibling.Close() }()
				openDevelopmentSSHStream(t, client, protocol.SubsystemDevPreview, req)
				conn.paused.Store(mode == "missing ack")
				if err := (<-service.conn).Close(); err != nil {
					t.Fatal(err)
				}
				if mode == "responsive" {
					waitDevelopmentSignal(t, service.ended, 3*time.Second, "preview close acknowledgement")
					if ok, err := sibling.SendRequest("keepalive@aether.test", true, nil); err != nil || ok {
						t.Fatalf("healthy sibling channel = %v, %v", ok, err)
					}
				}
			}
			waitDevelopmentSignal(t, service.ended, 3*time.Second, "preview reader")
		})
	}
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
