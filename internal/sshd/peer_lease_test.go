package sshd

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type peerLeaseStore struct {
	*store.DB
	device  domain.Device
	write   func(context.Context) error
	reading func()
}

func (s *peerLeaseStore) GetDevice(context.Context, domain.DeviceID) (*domain.Device, error) {
	d := s.device
	return &d, nil
}

func (s *peerLeaseStore) GetMember(context.Context, domain.MemberID) (*domain.Member, error) {
	if s.reading != nil {
		s.reading()
	}
	return &domain.Member{ID: s.device.Member, Role: domain.RoleCollaborator,
		Access: domain.WorkspaceAccess{Granted: map[domain.WorkspaceID]bool{"ws-a": true}}}, nil
}

func (s *peerLeaseStore) SetMemoryShare(ctx context.Context, _ domain.MemberID, id string, share memstore.Share, version int, _ string) (memstore.Entry, error) {
	return memstore.Entry{ID: id, Body: "Short queue", Kind: memstore.KindContext, Share: share, Version: version + 1}, s.write(ctx)
}

func TestTeamShareWithinDeviceLease(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		wait                 time.Duration
		relay, teamOff, want bool
	}{
		{"last instant", time.Second, false, false, true},
		{"expiry", time.Second + time.Nanosecond, false, false, false},
		{"relay", 2 * time.Second, true, false, true},
		{"personal memory", 2 * time.Second, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &peerLeaseStore{device: domain.Device{ID: "dev-a", Member: "member-a", Status: domain.DeviceApproved}}
				srv := &Server{cfg: Config{Store: s, AssistantMemory: true}}
				if !tc.teamOff {
					srv.cfg.PeerPreview = func(context.Context, peer.Device, domain.WorkspaceID, string, int) (*protocol.PeerPreviewQuote, error) {
						t.Fatal("expected only a share")
						return nil, nil
					}
				}
				id := connIdentity{member: s.device.Member, device: s.device.ID, direct: !tc.relay}
				ctx := context.WithValue(t.Context(), connIdentityKey{}, id)
				var queued, shared bool
				s.write = func(ctx context.Context) error {
					queued = true
					time.Sleep(tc.wait)
					synctest.Wait()
					shared = ctx.Err() == nil
					return ctx.Err()
				}
				check := func(out any, err *protocol.Error, code int) {
					t.Helper()
					if !queued || shared != tc.want {
						t.Fatalf("queued %v, shared %v, want shared %v", queued, shared, tc.want)
					}
					if tc.want {
						if err != nil || out == nil {
							t.Fatalf("share = %v, %v", out, err)
						}
					} else if out != nil || err == nil || err.Code != code {
						t.Fatalf("share = %v, %v, want code %d", out, err, code)
					}
				}
				s.device.SignedInAt = time.Now().Add(time.Second - deviceLease)
				share := memoryHandler(protocol.MethodAssistantMemoryShare, memoryShare)
				out, err := share(srv, ctx, id.member, []byte(`{"id":"mem-a","expected_version":1,"share":"shareable"}`))
				check(out, err, protocol.CodeDenied)
				if tc.teamOff {
					return
				}
				queued, shared = false, false
				s.device.SignedInAt = time.Now().Add(time.Second - deviceLease)
				raw := []byte(`{"workspace_id":"ws-a","id":"mem-a","expected_version":1,"action":"share"}`)
				out, err = peerResolveSuggestion(srv, ctx, id.member, raw, func(ctx context.Context, _ peer.Device, _ domain.WorkspaceID, _ string, _ int, _ string) error {
					return s.write(ctx)
				})
				check(out, err, protocol.CodeUnavailable)
			})
		})
	}
}

func TestTeamQuotesRequireApprovalAtRelease(t *testing.T) {
	for _, tc := range []struct {
		name         string
		wait         time.Duration
		revoke, want bool
	}{
		{"last instant", time.Second, false, true},
		{"expiry", time.Second + time.Nanosecond, false, false},
		{"revocation", 0, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &peerLeaseStore{}
				srv := &Server{cfg: Config{Store: s, AssistantMemory: true}}
				id := connIdentity{member: "member-a", device: "dev-a", direct: true}
				ctx := context.WithValue(t.Context(), connIdentityKey{}, id)
				approve := func() {
					s.device = domain.Device{ID: id.device, Member: id.member, Status: domain.DeviceApproved,
						SignedInAt: time.Now().Add(time.Second - deviceLease)}
				}
				quote := protocol.PeerPreviewQuote{ID: "mem-a", Version: 1, Body: "Queue"}
				release := func(ctx context.Context) {
					deadline, ok := ctx.Deadline()
					if !ok || !deadline.Equal(s.device.SignedInAt.Add(deviceLease+time.Nanosecond)) {
						t.Errorf("quote deadline = %v", deadline)
					}
					time.Sleep(tc.wait)
					if tc.revoke {
						s.device.Status = domain.DeviceRevoked
					}
				}
				approve()
				srv.cfg.PeerPreview = func(ctx context.Context, _ peer.Device, _ domain.WorkspaceID, _ string, _ int) (*protocol.PeerPreviewQuote, error) {
					release(ctx)
					return &quote, nil
				}
				preview := peerPreview(func(s *Server) PeerPreviewFunc { return s.cfg.PeerPreview })
				out, err := preview(srv, ctx, id.member, []byte(`{"workspace_id":"ws-a","id":"mem-a","expected_version":1}`))
				if err != nil || (out.(protocol.PeerPreviewResult).Quote != nil) != tc.want {
					t.Fatalf("preview = %+v, %v", out, err)
				}
				approve()
				out, err = peerSuggestions(srv, ctx, id.member, []byte(`{"workspace_id":"ws-a"}`), func(ctx context.Context, _ peer.Device, ws domain.WorkspaceID) ([]protocol.PeerSuggestion, error) {
					release(ctx)
					return []protocol.PeerSuggestion{{Workspace: ws, Quote: quote}}, nil
				})
				if tc.want {
					if err != nil || len(out.(protocol.PeerSuggestionsResult).Suggestions) != 1 {
						t.Fatalf("suggestions = %+v, %v", out, err)
					}
				} else if out != nil || err == nil || err.Code != protocol.CodeUnavailable {
					t.Fatalf("suggestions = %+v, %v", out, err)
				}
			})
		})
	}
}

func TestTeamShareReceiptAfterCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := connIdentity{member: "member-a", device: "dev-a", direct: true}
		ctx := context.WithValue(t.Context(), connIdentityKey{}, id)
		s := &peerLeaseStore{device: domain.Device{ID: id.device, Member: id.member, Status: domain.DeviceApproved, SignedInAt: time.Now().Add(time.Second - deviceLease)}}
		srv := &Server{cfg: Config{Store: s, AssistantMemory: true, PeerPreview: func(context.Context, peer.Device, domain.WorkspaceID, string, int) (*protocol.PeerPreviewQuote, error) {
			t.Fatal("expected only a share")
			return nil, nil
		}}}
		s.write = func(context.Context) error {
			s.reading = func() { time.Sleep(2 * time.Second); synctest.Wait() }
			return nil
		}
		share := memoryHandler(protocol.MethodAssistantMemoryShare, memoryShare)
		out, err := share(srv, ctx, id.member, []byte(`{"id":"mem-a","expected_version":1,"share":"shareable"}`))
		got, ok := out.(protocol.AssistantMemoryEntryResult)
		if err != nil || !ok || !got.Refresh || got.Entry.ID != "mem-a" || got.Entry.Version != 2 || got.Entry.Share != "shareable" || got.Entry.Body != "" {
			t.Fatalf("receipt = %+v, %v", out, err)
		}
	})
}
