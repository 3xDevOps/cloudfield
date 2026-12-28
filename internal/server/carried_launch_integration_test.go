//go:build integration

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// setUpForCarry gives member a level and the grant it writes in ws, and
// turns their Assistant off when off is set.
func setUpForCarry(ctx context.Context, t *testing.T, db *store.DB, member domain.MemberID, ws domain.WorkspaceID, off bool) {
	t.Helper()
	if _, err := db.SaveLevel(ctx, store.LevelChange{Member: member, Level: store.LevelKeepMoving, StepsOn: db.StepsOn(), SourceRef: "settings",
		Writer: store.GrantWriter{By: member, Via: "dashboard"}, FirstSave: true}); err != nil {
		t.Fatalf("save the level of %s: %v", member, err)
	}
	if _, err := db.EnsureLevelGrant(ctx, member, ws); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetGrant(ctx, member, ws); err != nil {
		t.Fatalf("the level wrote %s no grant in %s: %v", member, ws, err)
	}
	if !off {
		return
	}
	settings, err := db.AssistantSettings(ctx, member)
	if err != nil {
		t.Fatal(err)
	}
	settings.Off = true
	if err = db.PutAssistantSettings(ctx, member, settings); err != nil {
		t.Fatal(err)
	}
}

// TestACarriedSessionOnARealServer: with assistant-carry-answers on, a
// session that a member with a level and a grant launches is carried
// from its launch: its sandbox is to start confined, and what it writes
// reads as the marked line to another member's Assistant. A member set up the same way whose Assistant
// is off launches a session with no mark, and so does a member set up
// on a server with the option off.
func TestACarriedSessionOnARealServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	t.Setenv("CLOUDFIELD_FAKE_AGENT", "fake-agent {task}")
	const (
		carriedTask   = "carried from its launch"
		offTask       = "launched with the Assistant off"
		connectorTask = "launched through a connector"
		templateTask  = "launched from a template"
		reasonTxt     = "status the carried session wrote"
	)
	release := make(chan struct{})
	defer close(release)

	e := &coordEnv{rt: newE2ERuntime(), image: "e2e/fake", tune: func(c *Config) {
		c.AssistantCarryAnswers, c.AssistantMemory = true, true
	}}
	srv := e.seed(ctx, t, false)
	for _, task := range []string{carriedTask, offTask} {
		e.e2e(t).script(task, func(*e2eContainer) { <-release })
	}
	db := srv.srv.db
	setUpForCarry(ctx, t, db, e.ada.id, e.ws.ID, false)
	setUpForCarry(ctx, t, db, e.bo.id, e.ws.ID, true)
	ada, _ := srv.control(t, e.ada.key)
	bo, _ := srv.control(t, e.bo.key)

	root := e.launch(t, ada, carriedTask, "fake")
	tree, err := db.CarriedTreeOf(ctx, e.ada.id, domain.RunID(root.ID))
	if err != nil || tree.Source != store.CarrySourceLaunch || tree.State != store.CarriedCarried {
		t.Fatalf("the mark of a launch of a member with a level and a grant = %+v, %v; want carried from its launch", tree, err)
	}
	sandbox, err := db.NewestCarrySandbox(ctx, domain.RunID(root.ID))
	// The in-process runtime runs no egress proxy, so the confinement the
	// mark asks for names the proxy it lacks.
	if err != nil || sandbox.Confined || sandbox.Reason != string(reason.NoProxy) {
		t.Fatalf("the carried session's sandbox = %+v, %v; want a confinement refused for the missing proxy", sandbox, err)
	}

	socket := waitCoordSocket(t, e.coordDir(root.ID))
	if err = coordtransport.Call(ctx, socket, protocol.MethodRunReport,
		protocol.RunReportParams{State: string(agentstatus.Idle), Reason: reasonTxt}, nil); err != nil {
		t.Fatalf("run.report: %v", err)
	}
	reason := agentstatus.ReasonReporterPrefix + reasonTxt
	waitRun(t, ada, root.ID, func(r protocol.Run) bool { return r.Reason == reason })
	raw, perr := srv.srv.ssh.AssistantLocal(e.bo.id).Call(ctx, protocol.MethodRunGet, mustJSON(t, protocol.RunIDParams{RunID: root.ID}))
	var read protocol.RunResult
	if perr != nil || json.Unmarshal(raw, &read) != nil || read.Run.Reason != fmt.Sprintf(carry.HiddenLine, "Ada") || !read.Run.ReasonRedacted {
		t.Fatalf("another member's Assistant reads the carried session's status = %s, %v; want the marked line", raw, perr)
	}

	var set protocol.RunCarry
	if err = ada.Call(protocol.MethodAssistantCarrySet, protocol.CarrySetParams{RunID: root.ID, State: store.CarriedAskFirst, ExpectedVersion: 1}, &set); err != nil {
		t.Fatalf("carry.set from the owner's signed-in device: %v", err)
	}
	if tree, err = db.CarriedTreeOf(ctx, e.ada.id, domain.RunID(root.ID)); err != nil || tree.State != store.CarriedAskFirst || tree.Version != 2 {
		t.Fatalf("the mark after carry.set = %+v, %v; want ask_first at version 2", tree, err)
	}

	e.e2e(t).script(templateTask, func(*e2eContainer) { <-release })
	if err = db.SaveTemplate(ctx, &store.Template{WorkspaceID: e.ws.ID, Name: "daily", Task: templateTask, Harness: "fake", Mode: domain.LaunchTUI}); err != nil {
		t.Fatal(err)
	}
	var fromTemplate protocol.TemplateLaunchResult
	if err = ada.Call(protocol.MethodTemplateLaunch, protocol.TemplateLaunchParams{WorkspaceID: string(e.ws.ID), Name: "daily"}, &fromTemplate); err != nil {
		t.Fatalf("template.launch: %v", err)
	}
	if tree, err = db.CarriedTreeOf(ctx, e.ada.id, domain.RunID(fromTemplate.Run.ID)); err != nil || tree.Source != store.CarrySourceLaunch {
		t.Fatalf("the mark of a template launch from the owner's signed-in device = %+v, %v; want carried from its launch", tree, err)
	}

	e.e2e(t).script(connectorTask, func(*e2eContainer) { <-release })
	raw, perr = srv.srv.ssh.ConnectorLocal(sshd.ConnectorGrant{Member: e.ada.id}, "con-test", "ChatGPT", []string{sshd.ConnectorScopeRead, sshd.ConnectorScopeWrite}).
		Call(ctx, protocol.MethodRunLaunch, mustJSON(t, protocol.RunLaunchParams{WorkspaceID: string(e.ws.ID), Task: connectorTask, Harness: "fake", Mode: string(domain.LaunchTUI)}))
	var viaConnector protocol.RunResult
	if perr != nil || json.Unmarshal(raw, &viaConnector) != nil {
		t.Fatalf("run.launch through a connector = %s, %v", raw, perr)
	}
	if _, err = db.CarriedTreeOf(ctx, e.ada.id, domain.RunID(viaConnector.Run.ID)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the mark of a launch through a connector: %v; want none", err)
	}
	if err = db.SetWorkspaceQuestions(ctx, e.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	// Only the FYI without a default needs an answer and goes to the owner's digest.
	if err = db.PutNotifyPrefs(ctx, e.ada.id, store.NotifyPrefs{Push: true, Level: protocol.NotifyBlockers,
		DigestAt: time.Now().UTC().Add(-time.Minute).Format("15:04"), DigestTZ: "UTC"}); err != nil {
		t.Fatal(err)
	}
	if err = coordtransport.Call(ctx, waitCoordSocket(t, e.coordDir(viaConnector.Run.ID)), protocol.MethodCoordReport,
		protocol.CoordReportParams{Outcome: protocol.CoordOutcomeWaiting, Summary: "waiting on its owner", IdempotencyKey: "ask-1", Questions: []protocol.CoordQuestion{
			{Text: "which release should it ship in?", CoordQuestionChoice: protocol.CoordQuestionChoice{
				Options: []protocol.CoordQuestionOption{{ID: "next", Label: "the next one"}, {ID: "later", Label: "a later one"}},
				Urgency: protocol.QuestionUrgencyFYI}},
			{Text: "include a preview?", CoordQuestionChoice: protocol.CoordQuestionChoice{
				Options: []protocol.CoordQuestionOption{{ID: "yes", Label: "include it"}, {ID: "no", Label: "skip it"}},
				Default: "no", DeadlineMinutes: protocol.CoordMaxQuestionDeadline, Urgency: protocol.QuestionUrgencyFYI}},
		}}, nil); err != nil {
		t.Fatalf("coord.report with questions: %v", err)
	}
	var attention protocol.AttentionListResult
	if err = ada.Call(protocol.MethodAttentionList, protocol.AttentionListParams{WorkspaceID: string(e.ws.ID)}, &attention); err != nil {
		t.Fatalf("attention.list: %v", err)
	}
	checkQuestion := func(items []protocol.AttentionItem, want string) {
		t.Helper()
		var found []string
		for _, it := range items {
			if it.RunID == viaConnector.Run.ID && it.Question != nil && it.Question.Answers {
				found = append(found, it.Question.Text)
			}
		}
		if !slices.Equal(found, []string{want}) {
			t.Fatalf("owner's questions from the connector session = %q, want only %q", found, want)
		}
	}
	checkQuestion(attention.Items, "which release should it ship in?")
	checkQuestion(attention.Optional, "include a preview?")
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
		pushed, lerr := db.ListDigestItems(ctx, e.ada.id)
		if lerr != nil {
			t.Fatal(lerr)
		}
		if slices.ContainsFunc(pushed, func(it *store.DigestItem) bool {
			return it.RunID == domain.RunID(viaConnector.Run.ID) && strings.Contains(it.Title+"\n"+it.Body, "include a preview?")
		}) {
			t.Fatalf("optional question reached the owner's digest: %+v", pushed)
		}
		if slices.ContainsFunc(pushed, func(it *store.DigestItem) bool {
			return it.RunID == domain.RunID(viaConnector.Run.ID) && strings.Contains(it.Title+"\n"+it.Body, "which release should it ship in?")
		}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no push of the connector's session's question reached its owner: %+v", pushed)
		}
	}

	off := e.launch(t, bo, offTask, "fake")
	if _, err = db.CarriedTreeOf(ctx, e.bo.id, domain.RunID(off.ID)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the mark of a launch with the Assistant off: %v; want none", err)
	}

	optionOff := &coordEnv{rt: newE2ERuntime(), image: "e2e/fake", tune: func(c *Config) { c.AssistantMemory = true }}
	offSrv := optionOff.seed(ctx, t, false)
	optionOff.e2e(t).script(carriedTask, func(*e2eContainer) { <-release })
	setUpForCarry(ctx, t, offSrv.srv.db, optionOff.ada.id, optionOff.ws.ID, false)
	adaOff, _ := offSrv.control(t, optionOff.ada.key)
	plain := optionOff.launch(t, adaOff, carriedTask, "fake")
	var perrOff *protocol.Error
	if err = adaOff.Call(protocol.MethodAssistantCarrySet, protocol.CarrySetParams{RunID: plain.ID, State: store.CarriedAskFirst, ExpectedVersion: 1}, nil); !errors.As(err, &perrOff) || perrOff.Code != protocol.CodeUnavailable {
		t.Fatalf("carry.set from a signed-in device with the option off = %v; want unavailable", err)
	}
	if _, err = offSrv.srv.db.CarriedTreeOf(ctx, optionOff.ada.id, domain.RunID(plain.ID)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the mark of a launch with assistant-carry-answers off: %v; want none", err)
	}
}
