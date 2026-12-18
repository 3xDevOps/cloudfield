package sshd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
)

// reachedDevelopment records the member of each call that reaches the
// sandbox.
type reachedDevelopment struct {
	mu      sync.Mutex
	members []domain.MemberID
}

var errReached = errors.New("reached the sandbox")

func (d *reachedDevelopment) reach(principal control.Principal) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.members = append(d.members, principal.MemberID)
	return errReached
}

func (d *reachedDevelopment) Call(_ context.Context, _ domain.Run, principal control.Principal, _ string, _ json.RawMessage, _ func(context.Context) error) (any, error) {
	return nil, d.reach(principal)
}

func (d *reachedDevelopment) AttachTerminal(_ context.Context, _ domain.Run, principal control.Principal, _ protocol.DevTerminalTarget, _ protocol.DevControlFence, _ ptyhost.AttachClient, _ io.ReadWriter, _ <-chan [2]uint, _ func(context.Context) error) error {
	return d.reach(principal)
}

func (d *reachedDevelopment) BrowserFrames(_ context.Context, _ domain.Run, principal control.Principal, _ protocol.DevBrowserPageTarget, _ func(context.Context) error) (<-chan protocol.DevBrowserFrame, func(), error) {
	return nil, nil, d.reach(principal)
}

func (d *reachedDevelopment) OpenArtifact(_ context.Context, _ domain.Run, principal control.Principal, _ string, _ func(context.Context) error) (protocol.DevArtifact, io.ReadCloser, error) {
	return protocol.DevArtifact{}, nil, d.reach(principal)
}

// carryOutsiders are the members who neither own a carried tree nor run in
// it: another member, a workspace admin, and a member who controls run.
func carryOutsiders(t *testing.T, c *liftEnv, run domain.RunID) map[string]domain.MemberID {
	t.Helper()
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	_, ann := addMember(t, c.testEnv, "Ann", domain.RoleAdmin, false)
	_, di := addMember(t, c.testEnv, "Di", domain.RoleCollaborator, false)
	if _, _, err := c.srv.cfg.Control.Acquire(string(run), string(di.ID), "di-tab", false); err != nil {
		t.Fatalf("Di takes control: %v", err)
	}
	return map[string]domain.MemberID{"another member": bob.ID, "a workspace admin": ann.ID, "a member who controls the session": di.ID}
}

// TestCarriedSandboxReachesNoOutsider: every dev.* method on a carried
// session needs Steer and the use of the session's login, which the tree's
// owner shares with no outsider, so each outsider is refused before the
// sandbox is reached. A member the owner shares their account with reaches
// it as a person, and their Assistant is refused with the line;
// terminal.exec names no session and runs in the caller's own terminal.
func TestCarriedSandboxReachesNoOutsider(t *testing.T) {
	c := newLiftEnv(t)
	run := c.run.ID
	if _, err := c.db.AdoptCarriedTrees(t.Context(), c.member.ID, []domain.RunID{run}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	dev := &reachedDevelopment{}
	c.srv.cfg.Services.Development = dev
	outsiders := carryOutsiders(t, c, run)
	raw, _ := json.Marshal(protocol.DevRunParams{RunID: string(run)})
	var methods []string
	for _, m := range Methods() {
		if strings.HasPrefix(m, "dev.") {
			methods = append(methods, m)
		}
	}
	if len(methods) == 0 {
		t.Fatal("the registry serves no dev.* method")
	}
	for who, member := range outsiders {
		for _, m := range methods {
			if _, perr := c.srv.Local(member).Call(t.Context(), m, raw); perr == nil || perr.Code != protocol.CodeDenied {
				t.Errorf("%s calls %s = %v, want CodeDenied", who, m, perr)
			}
		}
	}
	if len(dev.members) != 0 {
		t.Fatalf("an outsider's call reached the sandbox: %v", dev.members)
	}
	_, _ = c.srv.Local(c.member.ID).Call(t.Context(), protocol.MethodDevTerminalList, raw)
	if !slices.Equal(dev.members, []domain.MemberID{c.member.ID}) {
		t.Fatalf("after the owner's dev.terminal.list the sandbox was reached by %v, want the owner", dev.members)
	}

	_, eve := addMember(t, c.testEnv, "Eve", domain.RoleCollaborator, false)
	if _, err := c.store.ShareAccount(t.Context(), c.member.ID, eve.ID); err != nil {
		t.Fatalf("the owner shares their account with Eve: %v", err)
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	for _, m := range methods {
		_, perr := c.srv.AssistantLocal(eve.ID).Call(t.Context(), m, raw)
		if perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("the Assistant of a member the owner shares their account with calls %s = %v, want CodeDenied", m, perr)
		}
		if assistantReads[m] && (perr == nil || perr.Message != line) {
			t.Errorf("the Assistant of a member the owner shares their account with calls %s = %v, want the line", m, perr)
		}
	}
	c.srv.cfg.AssistantActions = true
	for _, action := range []string{protocol.DailyDriveTerminalStart, protocol.DailyDriveBrowserOpen} {
		card, _ := json.Marshal(protocol.DailyDriveParams{Action: action, RunID: string(run), URL: "http://localhost:3000/"})
		_, perr := c.srv.AssistantLocal(eve.ID).Call(t.Context(), protocol.MethodDailyDriveCard, card)
		if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, line) {
			t.Errorf("the Assistant of a member the owner shares their account with asks for a %s card = %v, want the line", action, perr)
		}
	}
	if !slices.Equal(dev.members, []domain.MemberID{c.member.ID}) {
		t.Fatalf("a shared-account member's Assistant reached the sandbox: %v", dev.members)
	}
	_, _ = c.srv.Local(eve.ID).Call(t.Context(), protocol.MethodDevTerminalList, raw)
	if !slices.Equal(dev.members, []domain.MemberID{c.member.ID, eve.ID}) {
		t.Fatalf("after the shared-account member's own dev.terminal.list the sandbox was reached by %v, want the owner, then that member", dev.members)
	}

	exec, _ := json.Marshal(map[string]string{"run_id": string(run), "command": "cat notes"})
	for who, member := range outsiders {
		if _, perr := c.srv.Local(member).Call(t.Context(), protocol.MethodTerminalExec, exec); perr != nil {
			t.Fatalf("%s's terminal.exec: %v", who, perr)
		}
	}
	c.runs.mu.Lock()
	calls := slices.Clone(c.runs.calls)
	c.runs.mu.Unlock()
	var execs []string
	for _, call := range calls {
		if strings.HasPrefix(call, "terminal-exec:") {
			execs = append(execs, call)
		}
	}
	for who, member := range outsiders {
		if !slices.Contains(execs, "terminal-exec:"+string(member)+":cat notes") {
			t.Errorf("%s's terminal.exec did not run in their own terminal: %v", who, execs)
		}
	}
	if len(execs) != len(outsiders) || slices.ContainsFunc(execs, func(call string) bool { return strings.Contains(call, string(run)) }) {
		t.Errorf("terminal.exec calls = %v, want one per outsider, none naming the carried session", execs)
	}
}

// TestCarriedCaptureReachesNoOutsideAgent: capture.image of a carried
// session, live or retained in its evidence, refuses an agent outside its
// tree with the line before the picture is opened; the member it acts for
// reads the picture as a person, and so does the tree owner's Assistant.
func TestCarriedCaptureReachesNoOutsideAgent(t *testing.T) {
	c := newLiftEnv(t)
	if _, err := c.db.AdoptCarriedTrees(t.Context(), c.member.ID, []domain.RunID{c.run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	data := testPNG(t, 8, 8)
	live := installCapture(t, c.testEnv, data, 8, 8)
	packet, retained := retainedCapture(t, c.testEnv, data, 8, 8)
	_, eve := addMember(t, c.testEnv, "Eve", domain.RoleCollaborator, false)
	if _, err := c.store.ShareAccount(t.Context(), c.member.ID, eve.ID); err != nil {
		t.Fatalf("the owner shares their account with Eve: %v", err)
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	read := func(local *Local, params protocol.CaptureImageParams) ([]byte, *protocol.Error) {
		t.Helper()
		retained.source = io.NopCloser(bytes.NewReader(data))
		raw, _ := json.Marshal(params)
		reply, perr := local.Call(t.Context(), protocol.MethodCaptureImage, raw)
		if perr != nil {
			return nil, perr
		}
		var out protocol.CaptureImageResult
		if err := json.Unmarshal(reply, &out); err != nil {
			t.Fatal(err)
		}
		return out.Data, nil
	}
	for name, params := range map[string]protocol.CaptureImageParams{
		"live":     {RunID: string(c.run.ID), ArtifactID: live.artifact.ID},
		"retained": {RunID: string(c.run.ID), ArtifactID: retained.artifact.ID, EvidencePacketID: packet},
	} {
		opened := live.reads
		if got, perr := read(c.srv.AssistantLocal(eve.ID), params); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != line || len(got) != 0 {
			t.Errorf("the Assistant of a member the owner shares their account with reads the %s capture: %d bytes, %v; want the line", name, len(got), perr)
		}
		if live.reads != opened {
			t.Errorf("a refused read of the %s capture opened the live capture", name)
		}
		if got, perr := read(c.srv.Local(eve.ID), params); perr != nil || !bytes.Equal(got, data) {
			t.Errorf("Eve reads the %s capture: %d bytes, %v; want the PNG", name, len(got), perr)
		}
		if got, perr := read(c.srv.AssistantLocal(c.member.ID), params); perr != nil || !bytes.Equal(got, data) {
			t.Errorf("the owner's Assistant reads the %s capture: %d bytes, %v; want the PNG", name, len(got), perr)
		}
	}
}
