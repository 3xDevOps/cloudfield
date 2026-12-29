package sshd

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/dictation"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestDictationReply(t *testing.T) {
	for _, mode := range []string{"clip", "live"} {
		for _, change := range []string{"unchanged", "revision", "membership", "device", "lease"} {
			t.Run(mode+"/"+change, func(t *testing.T) {
				started := make(chan struct{}, 1)
				resume := make(chan struct{})
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				relay, err := dictation.NewRelay(relayConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.Copy(io.Discard, r.Body)
					select {
					case started <- struct{}{}:
					case <-ctx.Done():
						return
					}
					select {
					case <-resume:
					case <-ctx.Done():
						return
					}
					if mode == "clip" {
						_, _ = io.WriteString(w, `{"text":"ok"}`)
					} else {
						_, _ = io.WriteString(w, `{"committed":"ok","tentative":" next"}`)
					}
				})))
				if err != nil {
					t.Fatal(err)
				}
				e := newTestEnv(t, func(c *Config) { c.Services.DictationRelay = relay })
				member := e.member.ID
				signer := newSigner(t)
				dev := &domain.Device{Member: member, Provider: "github", Subject: "123456789", Credential: edgeproto.DeviceKeyLine(signer.PublicKey()), Status: domain.DeviceRegistered}
				if err = e.db.BindIdentity(ctx, &domain.Identity{Member: member, Provider: dev.Provider, Subject: dev.Subject}); err != nil {
					t.Fatal(err)
				}
				if err = e.db.RegisterDevice(ctx, dev); err != nil {
					t.Fatal(err)
				}
				conn := context.WithValue(ctx, connIdentityKey{}, connIdentity{member: member, device: dev.ID, direct: true})
				call := e.srv.dictationTranscribe
				var params any = protocol.DictationTranscribeParams{Provider: protocol.DictationDeepgram, TermsVersion: protocol.DictationTermsVersion, ExpectedServerID: e.srv.dictationServerID(), ExpectedMemberID: string(member), Session: "reply-01", AudioBase64: testWAV(16000, 1, 4)}
				var want any = protocol.DictationTranscribeResult{Text: "ok"}
				if mode == "live" {
					call = e.srv.dictationStream
					params = protocol.DictationStreamParams{Provider: protocol.DictationDeepgram, TermsVersion: protocol.DictationTermsVersion, ExpectedServerID: e.srv.dictationServerID(), ExpectedMemberID: string(member), Session: "reply-01", AudioBase64: "AQI=", More: true}
					want = protocol.DictationStreamResult{Committed: "ok", Tentative: " next"}
				}
				raw, err := json.Marshal(params)
				if err != nil {
					t.Fatal(err)
				}
				done := make(chan struct{})
				var got any
				var perr *protocol.Error
				go func() {
					defer close(done)
					got, perr = call(conn, member, raw)
				}()
				select {
				case <-started:
				case <-done:
					t.Fatalf("early reply: %v", perr)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				switch change {
				case "revision":
					_, err = e.db.SetMemberRole(ctx, member, domain.RoleSuperAdmin, "")
				case "membership":
					_, _, err = e.db.RemoveIdentity(ctx, dev.Provider, dev.Subject)
				case "device":
					err = e.db.RevokeDevice(ctx, dev.ID, dev.Status)
				case "lease":
					expireLease(t, e, signer)
				}
				close(resume)
				<-done
				if err != nil {
					t.Fatal(err)
				}
				if change == "unchanged" {
					if perr != nil || got != want {
						t.Fatalf("unexpected reply: %v, %v", got, perr)
					}
				} else if got != nil || perr == nil || perr.Code != protocol.CodeDenied {
					t.Fatalf("expected denial without result, got %v, %v", got, perr)
				}
			})
		}
	}
}
