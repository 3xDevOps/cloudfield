package tools

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// realLengthTested names, for each daily method whose card shows an id the
// server made, the test that makes and runs that card with the id at its
// real length. A new daily method goes here or in noServerMadeID.
var realLengthTested = map[string]string{
	protocol.MethodDailyEnvironment:         "sshd TestEnvironmentCardShowsAContainerIDItCanShow",
	protocol.MethodDailyCheckoutChange:      "sshd TestCommitCardInASHA256Repository",
	protocol.MethodDailyDrive:               "sshd TestTerminalCardPinsTheIncarnation",
	protocol.MethodWorkspaceMirrorWarm:      "sshd TestMirrorCardsWithRealLengthCommits",
	protocol.MethodWorkspaceMirrorRefresh:   "sshd TestMirrorCardsWithRealLengthCommits",
	protocol.MethodWorkspaceMirrorDisable:   "sshd TestMirrorCardsWithRealLengthCommits",
	protocol.MethodWorkspaceMirrorAdopt:     "sshd TestMirrorCardsWithRealLengthCommits",
	protocol.MethodWorkspaceMirrorConfigure: "sshd TestMirrorCardsWithRealLengthCommits",
	protocol.MethodRunInterrupt:             "TestSessionCardsWithRealLengthIDs",
	protocol.MethodRunOptionSet:             "TestSessionCardsWithRealLengthIDs",
	protocol.MethodRunWake:                  "TestSessionCardsWithRealLengthIDs",
	protocol.MethodRunRelease:               "TestSessionCardsWithRealLengthIDs",
	protocol.MethodRunWaitCancel:            "TestSessionCardsWithRealLengthIDs",
	protocol.MethodLaunchWaitingCancel:      "TestSessionCardsWithRealLengthIDs",
	protocol.MethodRunConversation:          "TestSessionCardsWithRealLengthIDs",
	protocol.MethodRunChildrenAllow:         "TestSessionCardsWithRealLengthIDs",
	protocol.MethodRunRepublish:             "TestSessionCardsWithRealLengthIDs",
}

// noServerMadeID are the daily methods whose cards show no id the server
// made beyond short store ids, each with what its card shows instead.
var noServerMadeID = map[string]string{
	protocol.MethodLinearDisconnect:        "the saved key as a 32-hex card digest",
	protocol.MethodWorkspaceEnvironmentSet: "variable names, plain values, egress hosts and 32-hex card digests",
	protocol.MethodWorkspaceImport:         "the source URL, branch, name and origin the call names",
	protocol.MethodRunSideAsk:              "the question and the session's store id",
	protocol.MethodMemberRename:            "the member's name",
	protocol.MethodMemberColor:             "the member's color",
	protocol.MethodMemberGit:               "the git name and email",
	protocol.MethodWorkspaceDelete:         "counts, names and 32-hex card digests",
	protocol.MethodRunRoomResolve:          "the message's author and text as a 32-hex card digest",
	protocol.MethodRunRoomTakeBack:         "the message's author and text as a 32-hex card digest",
	protocol.MethodAgentLoginRename:        "login names and store ids",
	protocol.MethodWorkspaceSettings:       "switches before and after",
	protocol.MethodGrantRevoke:             "the grant's version number",
	protocol.MethodMemberInvitationRevoke:  "the invitation's store id and invitee",
	protocol.MethodConnectorRevoke:         "the connector's store id, client and scopes",
	protocol.MethodScheduleSave:            "the cron rule, template, member and the template version as a 32-hex card digest",
	protocol.MethodScheduleDelete:          "the cron rule, template and member",
	protocol.MethodDailyKnowledgePropose:   "the rule's text and a 32-hex card digest of the scope's rules",
	protocol.MethodWorkspaceAdd:            "the workspace's name, base branch and origin",
	protocol.MethodMemoryRm:                "the note's store id, kind, author and text as a 32-hex card digest",
	protocol.MethodChildSettings:           "subsession switches per agent and account",
	protocol.MethodTemplateDelete:          "the template version as a 32-hex card digest",
	protocol.MethodTemplateSave:            "the template's fields and its version as a 32-hex card digest",
	protocol.MethodNotifyPrefsSet:          "notification settings before and after",
	protocol.MethodWorkspaceAccessRevoke:   "the member's name, store id and role",
	protocol.MethodAssistantRuleRevoke:     "the rule's wording, what it covers and its method, pinned as a 32-hex card digest",
	protocol.MethodQuestionDismiss:         "the question and its state",
	protocol.MethodSlackUnlink:             "the Slack user and team ids and when they were linked",
	protocol.MethodWorkspaceOrigin:         "the origin URL before and after",
}

// TestEveryDailyCardHasARealLengthIDRule: each daily method is either
// tested with the server's ids at their real length or listed as showing
// none, and both lists name only daily methods.
func TestEveryDailyCardHasARealLengthIDRule(t *testing.T) {
	for method := range dailyMethods {
		_, tested := realLengthTested[method]
		_, none := noServerMadeID[method]
		if tested == none {
			t.Errorf("%s: list it in realLengthTested with the test that runs its card on real-length ids, or in noServerMadeID", method)
		}
	}
	for method := range realLengthTested {
		if !dailyMethods[method] {
			t.Errorf("realLengthTested names %s, which is no daily method", method)
		}
	}
	for method, why := range noServerMadeID {
		if !dailyMethods[method] || strings.TrimSpace(why) == "" {
			t.Errorf("noServerMadeID row %s %q names no daily method or gives no reason", method, why)
		}
	}
}

// TestSessionCardsWithRealLengthIDs: each session card on a session whose
// id, sandbox instance and unpublished heads are as long as the server
// makes them is made, shows nothing the secret screen refuses, and runs.
func TestSessionCardsWithRealLengthIDs(t *testing.T) {
	const head = "9f8e7d6c5b4a39281706f5e4d3c2b1a09f8e7d6c5b4a39281706f5e4d3c2b1a0"
	for _, id := range []string{"run-7k2m9q4xbd", "01jf3z8w2k4m6p8r0t2v4x6z8b"} {
		calls := map[string]string{protocol.MethodRunRepublish: `{"run_id":"run-1"}`}
		for method, params := range sessionCalls {
			calls[method] = params
		}
		for method, params := range calls {
			over := ""
			if method == protocol.MethodRunRepublish {
				over = `"status":"abandoned","publish_refusals":[{"branch":"fix-login","head":"` + head + `","outcome":"failed","retry":true}]`
			}
			run := strings.ReplaceAll(sessionRun(over), "run-1", id)
			var shown []protocol.AssistantConfirmation
			caller := &launchListCaller{sessionCaller{run: run}}
			s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads, Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
				shown = append(shown, c)
				return nil
			}}
			if _, rpcErr := s.dispatch(t.Context(), protocol.Request{Method: method, Params: json.RawMessage(strings.ReplaceAll(params, "run-1", id))}); rpcErr != nil {
				t.Errorf("%s on %s = %v", method, id, rpcErr)
				continue
			}
			if len(shown) != 1 || shown[0].Daily == nil || !dailyShowable(&shown[0]) || !slices.Contains(caller.called(), method) {
				t.Errorf("%s on %s: cards %+v, called %v; want one card it can show, then the call", method, id, shown, caller.called())
			}
		}
	}
}
