package tools

import (
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func adminTestCard(title string, facts ...protocol.DailyFact) protocol.DailyCard {
	return protocol.DailyCard{
		Title:   title,
		Target:  protocol.DailyTarget{Kind: protocol.DailyTargetWorkspace, ID: "ws-1", Label: "shop"},
		Lines:   []protocol.DailyLine{{Label: "Template", Value: "nightly"}},
		Facts:   append(facts, protocol.DailyFact{Name: "role", Label: "Your role in the workspace", Value: "admin"}),
		Confirm: "Save",
	}
}

func init() {
	version := protocol.DailyFact{Name: "template_version", Label: "Template version", Value: "v7"}
	for method, params := range map[string]any{
		protocol.MethodTemplateSave:   protocol.TemplateSaveParams{WorkspaceID: "ws-1", Name: "nightly", Task: "upgrade deps", Harness: "claude"},
		protocol.MethodTemplateDelete: protocol.TemplateDeleteParams{WorkspaceID: "ws-1", Name: "nightly"},
		protocol.MethodScheduleSave:   protocol.ScheduleSaveParams{WorkspaceID: "ws-1", Template: "nightly", Cron: "0 3 * * *"},
		protocol.MethodScheduleDelete: protocol.ScheduleDeleteParams{WorkspaceID: "ws-1", Template: "nightly"},
		protocol.MethodMemoryRm:       protocol.MemoryRmParams{WorkspaceID: "ws-1", ID: "note-1"},
	} {
		card := adminTestCard(method+" card", version)
		dailyCases[method] = dailyCase{params: params, caller: &serverCards{card: card}, want: card}
	}
}

// A schedule card approved after the template was saved again runs
// nothing and names the version it showed and the one saved now.
func TestScheduleCardRefusesChangedTemplate(t *testing.T) {
	caller := &serverCards{card: adminTestCard("Run a template on a schedule", protocol.DailyFact{Name: "template_version", Label: "Template version", Value: "v7"})}
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true}
	c := protocol.AssistantConfirmation{Method: protocol.MethodScheduleSave, Params: []byte(`{"workspace_id":"ws-1","template":"nightly","cron":"0 3 * * *"}`)}
	if rpcErr := s.Summarize(t.Context(), &c); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if rpcErr := s.Recheck(t.Context(), c); rpcErr != nil {
		t.Fatalf("recheck with the template unchanged = %v", rpcErr)
	}
	caller.card.Facts[0].Value = "v8"
	rpcErr := s.Recheck(t.Context(), c)
	if rpcErr == nil || rpcErr.Code != protocol.CodeConflict || !strings.Contains(rpcErr.Message, "Template version changed after the card was made. It was v7; it is now v8.") {
		t.Fatalf("recheck after the template was saved again = %v, want refused", rpcErr)
	}
}
