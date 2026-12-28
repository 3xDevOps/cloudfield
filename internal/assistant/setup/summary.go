package setup

import (
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// SummaryLines are the lines under the questions, each with its action.
func SummaryLines(f Facts) []protocol.SetupLine {
	lines := []protocol.SetupLine{}
	if f.AnswersPerDay > 0 {
		lines = append(lines, protocol.SetupLine{ID: "answers_budget",
			Text:   fmt.Sprintf("Up to %d answers a day for each session's work; past that, questions come to you.", f.AnswersPerDay),
			Action: &protocol.SetupAction{Label: "Change", Target: protocol.SetupTargetLimits}})
	}
	if f.PreSetupLive > 0 {
		lines = append(lines, protocol.SetupLine{ID: "pre_setup",
			Text:   fmt.Sprintf("%d sessions you started before now stay with you.", f.PreSetupLive),
			Action: &protocol.SetupAction{Label: "Carry these too", Target: protocol.SetupTargetCarryThese}})
	}
	return lines
}
