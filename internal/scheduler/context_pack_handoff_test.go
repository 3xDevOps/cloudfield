package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// handoffEnv is a taskless first-message session with the knowledge switch
// on, so its first message still owes the launcher's pack, and a member to
// hand it to.
type handoffEnv struct {
	*testEnv
	rt   *acpRuntime
	seed packSeed
	run  *domain.Run
	to   *domain.Member
	mem  *hookedMemory
}

func newHandoffEnv(t *testing.T) *handoffEnv {
	t.Helper()
	h := &hookedMemory{}
	e, rt := newACPEnv(t, withHookedMemory(t, h), withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	installInHome(t, e, "omp")
	return &handoffEnv{testEnv: e, rt: rt, seed: seedKnowledge(t, e, h.Service, true), to: grace(t, e), mem: h}
}

func (e *handoffEnv) launch(t *testing.T) {
	t.Helper()
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "fake", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	e.run = run
	waitFor(t, "the agent's session, open and owing its first message", func() bool {
		return e.sched.acp.session(run.ID) != nil && !e.sched.acp.starting(run.ID) && e.owed()
	})
}

func (e *handoffEnv) instructionsFile(t *testing.T) string {
	t.Helper()
	e.opened(t, e.run.ID)
	dir := e.entry(e.run.ID).coordDir
	b, err := os.ReadFile(filepath.Join(dir, acpInstructionsFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (e *handoffEnv) prompts(t *testing.T) []string {
	t.Helper()
	var got []string
	for _, p := range e.rt.all()[0].wire.prompts(t) {
		got = append(got, strings.Join(textOf(p), ""))
	}
	return got
}

// hold holds the session's ownership as a launch's first delivery or a
// handoff's transfer does.
func (e *handoffEnv) hold(t *testing.T) func() {
	t.Helper()
	release, ok := e.sched.TryHoldOwnership(e.run.ID)
	if !ok {
		t.Fatal("the session's ownership is held")
	}
	return release
}

// owed reports whether the session still owes its first-message pack.
func (e *handoffEnv) owed() bool {
	e.sched.acp.mu.Lock()
	defer e.sched.acp.mu.Unlock()
	r := e.sched.acp.runs[e.run.ID]
	return r != nil && r.instructions != "" && r.pending != nil
}

// newOwners checks that got carries the new owner's pack, once, and not
// the launcher's rule.
func (e *handoffEnv) newOwners(t *testing.T, got string) {
	t.Helper()
	d := latestDelivery(t, e.testEnv, e.run.ID)
	if strings.Contains(got, e.seed.ruleText) || strings.Count(got, d.InlineBody) != 1 || strings.Count(got, "<cloudfield-context") != 1 || strings.Contains(d.InlineBody, e.seed.ruleText) {
		t.Fatalf("prompt %q, delivery %q; want the new owner's pack once, without the launcher's rule", got, d.InlineBody)
	}
}

func TestKnowledgeReenabledAfterANewPinEnteredTheBrief(t *testing.T) {
	e := newHandoffEnv(t)
	withCoordination(t, e.testEnv)
	e.rt.identifyAs("omp")
	var err error
	e.run, err = e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "omp", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, e.run.ID)
	const personal = "Use the working copy on my laptop."
	pin, err := e.mem.Add(t.Context(), e.member.ID, protocol.MemoryAddParams{
		WorkspaceID: string(e.ws.ID), Kind: "convention", Scope: "member", Text: personal, Pin: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	switchOff(t, e.testEnv)
	e.sched.ClearWithdrawnPacks(t.Context(), e.ws.ID)
	if !strings.Contains(e.instructionsFile(t), personal) {
		t.Fatal("switching off did not install the updated brief")
	}
	if err := e.db.SetWorkspaceKnowledge(t.Context(), e.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Remove(t.Context(), e.member.ID, protocol.MemoryRmParams{WorkspaceID: string(e.ws.ID), ID: pin.Item.ID}); err != nil {
		t.Fatal(err)
	}
	e.sched.ClearWithdrawnPacks(t.Context(), e.ws.ID)
	if got := e.instructionsFile(t); strings.Contains(got, personal) || !strings.Contains(got, "You are Cloudfield session") {
		t.Fatalf("want the role card without the deleted pin, got %q", got)
	}
}

func TestKnowledgeUnpackedFileRefreshRespectsWithdrawal(t *testing.T) {
	for _, when := range []string{"handoff", "purge"} {
		t.Run(when, func(t *testing.T) {
			e := newHandoffEnv(t)
			switchOff(t, e.testEnv)
			withCoordination(t, e.testEnv)
			e.rt.identifyAs("omp")
			const personal = "Keep my private convention."
			_, err := e.mem.Add(t.Context(), e.member.ID, protocol.MemoryAddParams{
				WorkspaceID: string(e.ws.ID), Kind: "convention", Scope: "member", Text: personal, Pin: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			e.run, err = e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "omp", domain.LaunchACP)
			if err != nil {
				t.Fatal(err)
			}
			if got := e.instructionsFile(t); !strings.Contains(got, personal) || !strings.Contains(got, e.seed.pinTitle) {
				t.Fatalf("missing pins at launch: %q", got)
			}
			if when == "handoff" {
				release := e.hold(t)
				defer release()
				if err := e.sched.RevokeHandedOffPack(t.Context(), e.run.ID); err != nil {
					t.Fatal(err)
				}
				e.sched.ClearWithdrawnPacks(t.Context(), e.ws.ID)
				if strings.Contains(e.instructionsFile(t), personal) {
					t.Fatal("a withdrawal sweep restored the outgoing owner's pin")
				}
				if err := e.sched.acp.packSurviving(t.Context(), e.entry(e.run.ID), "resume"); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(e.instructionsFile(t), personal) {
					t.Fatal("resume restored the outgoing owner's pin during handoff")
				}
				if err := e.db.TransferRun(t.Context(), e.run.ID, e.to.ID); err != nil {
					t.Fatal(err)
				}
				return
			}
			done := make(chan error, 1)
			func() {
				unlock := e.sched.lockPackFiles(e.run.ID)
				defer unlock()
				go func() { done <- e.sched.refreshACPFile(t.Context(), e.run, false) }()
				waitFor(t, "the adopted agent waiting to write its brief", func() bool {
					e.sched.ownersMu.Lock()
					defer e.sched.ownersMu.Unlock()
					return e.sched.packFiles[e.run.ID].refs > 1
				})
				purgePin(t, e.testEnv, e.mem, e.seed)
			}()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if strings.Contains(e.instructionsFile(t), e.seed.pinTitle) {
				t.Fatal("adoption restored the purged note")
			}
		})
	}
}

// A message sent while a handoff holds the session is refused at once with
// the reason, reaches nothing and claims nothing, and the same message
// sent after the handoff carries the new owner's pack, once.
func TestKnowledgeASteerDuringAHandoffIsRefusedWithTheReason(t *testing.T) {
	e := newHandoffEnv(t)
	withCoordination(t, e.testEnv)
	e.launch(t)
	release := e.hold(t)
	start := time.Now()
	_, err := e.sched.Inject(t.Context(), e.run.ID, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil)
	if !errors.Is(err, domain.ErrPromptNotSent) || !strings.Contains(err.Error(), "a handoff of this session is in progress; send it again") {
		t.Fatalf("a steer during the handoff: %v; want it not sent, saying a handoff is in progress", err)
	}
	if waited := time.Since(start); waited > time.Second {
		t.Fatalf("the steer waited %s for the handoff", waited)
	}
	if got := e.prompts(t); len(got) != 0 || !e.owed() {
		t.Fatalf("prompts %q, first message still owed %v; want nothing sent and nothing claimed", got, e.owed())
	}
	if err = e.db.TransferRun(t.Context(), e.run.ID, e.to.ID); err != nil {
		t.Fatal(err)
	}
	release()
	e.prompt(t, e.sched, e.run.ID, "hello")
	waitFor(t, "the message after the handoff", func() bool { return len(e.prompts(t)) == 1 })
	e.newOwners(t, e.prompts(t)[0])
	waitItems(t, e.sched, e.run.ID, "the first turn", turnEnded("end_turn", 1))
	e.prompt(t, e.sched, e.run.ID, "and again")
	waitFor(t, "the next message", func() bool { return len(e.prompts(t)) == 2 })
	if got := e.prompts(t)[1]; strings.Contains(got, "<cloudfield-context") {
		t.Fatalf("the next message %q carries the pack again", got)
	}
}

// A wake that comes while the session's ownership is held gives way at
// once, leaving its control free, and the coordination service's retry
// delivers it once after the hold is let go, with the new owner's pack: for
// new mail and for an agent's own wait notice.
func TestKnowledgeAWakeDuringAHandoffArrivesOnceAfterIt(t *testing.T) {
	for _, kind := range []struct {
		name, want string
		mail       func(e *handoffEnv) *store.RunMessage
	}{
		{"mail", "Cloudfield has 1 unacknowledged inbox item(s).", func(e *handoffEnv) *store.RunMessage {
			peer := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "peer", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
			if err := e.db.CreateRun(t.Context(), peer); err != nil {
				t.Fatal(err)
			}
			return &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: peer.ID, ToRun: e.run.ID, Body: "the schema moved", IdempotencyKey: "peer-1"}
		}},
		{"wait notice", protocol.CoordWaitContext("for ci on #12", "", 0), func(e *handoffEnv) *store.RunMessage {
			return &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: e.run.ID, ToRun: e.run.ID, Body: domain.WaitNoticeLead + "for ci on #12.", IdempotencyKey: "wait:ci-12"}
		}},
	} {
		t.Run(kind.name, func(t *testing.T) {
			e := newHandoffEnv(t)
			ctl := control.New(control.Config{})
			admitted := make(chan struct{}, 1)
			dir, err := os.MkdirTemp("", "kh-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			svc, err := coord.New(coord.Config{Dir: filepath.Join(dir, "coord"), Store: e.db, Mail: e.db, Bus: e.bus, Peers: noOverlaps{},
				Waker: e.sched, MailWakes: e.sched.MailWakes,
				WakeAdmission: func(_ context.Context, run domain.RunID, dispatch func() error) error {
					return ctl.TryAdmit(string(run), func() error {
						select {
						case admitted <- struct{}{}:
						default:
						}
						return dispatch()
					})
				}})
			if err != nil {
				t.Fatal(err)
			}
			if err = svc.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = svc.Close() })
			e.sched.UseCoordination(svc, filepath.Join(dir, "bin"))
			e.launch(t)

			release := e.hold(t)
			defer release()
			if err = e.db.AppendRunMessage(t.Context(), kind.mail(e), 100); err != nil {
				t.Fatal(err)
			}
			svc.WakeIdle(e.run.ID)
			select {
			case <-admitted:
			case <-time.After(10 * time.Second):
				t.Fatal("the mail never woke the session")
			}
			start := time.Now()
			if err = ctl.Admit(string(e.run.ID), func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			if waited := time.Since(start); waited > time.Second {
				t.Fatalf("control waited %s for the wake", waited)
			}
			if err = e.db.TransferRun(t.Context(), e.run.ID, e.to.ID); err != nil {
				t.Fatal(err)
			}
			if got := e.prompts(t); len(got) != 0 || !e.owed() {
				t.Fatalf("prompts %q, first message still owed %v; want nothing delivered during the handoff", got, e.owed())
			}
			release()
			waitFor(t, "the wake after the handoff", func() bool { return len(e.prompts(t)) > 0 })
			got := e.prompts(t)[0]
			if !strings.Contains(got, kind.want) {
				t.Fatalf("wake %q; want %q in it", got, kind.want)
			}
			e.newOwners(t, got)
			waitItems(t, e.sched, e.run.ID, "the wake's turn", turnEnded("end_turn", 1))
			svc.WakeIdle(e.run.ID)
			time.Sleep(2 * time.Second)
			if got := e.prompts(t); len(got) != 1 {
				t.Fatalf("prompts %q; want the wake once", got)
			}
		})
	}
}
