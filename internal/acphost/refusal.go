package acphost

import (
	"slices"
	"strings"

	acp "github.com/coder/acp-go-sdk"
)

const codexAdapter = "@agentclientprotocol/codex-acp"

const codexBinary = "read from the Codex CLI 0.172.0 binary codex-acp 2.13.0 installs, not seen in a session"

type providerRefusal struct{ provider, source, text string }

// policyRefusals are the messages of a provider's policy errors. codex-acp
// sends such an error as agent text in a turn it ends with end_turn, and
// drops the error's type.
var policyRefusals = []providerRefusal{
	{"OpenAI", "seen 2026-12 through codex-acp 2.13.0", "This content was flagged for possible cybersecurity risk. If this seems wrong, try rephrasing your request. If you’re doing authorized security work that requires more cyber permissive safeguards, apply for Daybreak access via https://platform.openai.com/settings/organization/status-and-access before retrying."},
	{"OpenAI", codexBinary, "This request has been flagged for possible cybersecurity risk."},
	{"OpenAI", codexBinary, "This content was flagged for possible biological risk."},
	{"OpenAI", codexBinary, "This request was blocked due to a misalignment policy violation."},
}

// policyRefusal reports whether the log's newest turn ran no tool call and
// the agent's whole reply in it is the text of a row of policyRefusals.
func policyRefusal(log *Log) bool {
	var text strings.Builder
	var message string
	for after := log.TurnStartSeq(); ; {
		items, err := log.ReadAfter(after, 512)
		if err != nil {
			return false
		}
		if len(items) == 0 {
			break
		}
		for _, it := range items {
			switch {
			case it.Kind == KindToolCall:
				return false
			case it.Kind == KindMessage && it.Message != nil && it.Message.Role == "assistant" && it.Message.ParentID == "":
				if it.Message.MessageID != message {
					message = it.Message.MessageID
					text.WriteByte('\n')
				}
				text.WriteString(it.Message.Text)
			}
		}
		after = items[len(items)-1].Seq
	}
	reply := strings.TrimSpace(text.String())
	return slices.ContainsFunc(policyRefusals, func(refusal providerRefusal) bool { return reply == refusal.text })
}

// RefusedPrompts are the texts sent to the agent, as the log records them,
// in the turns that ended with the stop reason refusal.
func RefusedPrompts(log *Log) ([]string, error) {
	var refused, turn []string
	for after := int64(0); ; {
		items, err := log.ReadAfter(after, 512)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			return refused, nil
		}
		for _, it := range items {
			switch {
			case it.Kind == KindTurnStart:
				turn = nil
			case it.Kind == KindMessage && it.Message.Role == "user" && it.Message.ParentID == "":
				turn = append(turn, it.Message.Text)
			case it.Kind == KindTurnEnd && acp.StopReason(it.StopReason) == acp.StopReasonRefusal:
				refused = append(refused, turn...)
			}
		}
		after = items[len(items)-1].Seq
	}
}
