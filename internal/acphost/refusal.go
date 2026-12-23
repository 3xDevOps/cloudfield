package acphost

import "strings"

const codexAdapter = "@agentclientprotocol/codex-acp"

const codexBinary = "read from the Codex CLI 0.172.0 binary codex-acp 2.13.0 installs, not seen in a session"

// policyRefusals are the messages of a provider's policy errors. codex-acp
// sends such an error as agent text in a turn it ends with end_turn, and
// drops the error's type. A whole row is the complete message; any other is
// the start of one whose full text is not known.
var policyRefusals = []struct {
	provider, source string
	whole            bool
	text             string
}{
	{"OpenAI", "provider message seen 2026-12 through codex-acp 2.13.0", false, "This content was flagged for possible cybersecurity risk. If this seems wrong, try rephrasing your request."},
	{"OpenAI", codexBinary, true, "This request has been flagged for possible cybersecurity risk."},
	{"OpenAI", codexBinary, true, "This content was flagged for possible biological risk."},
	{"OpenAI", codexBinary, true, "This request was blocked due to a misalignment policy violation."},
}

// policyRefusal reports whether the log's newest turn ran no tool call and
// the agent's whole reply in it is one line that matches a row of
// policyRefusals.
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
	if strings.ContainsAny(reply, "\r\n") {
		return false
	}
	for _, refusal := range policyRefusals {
		if reply == refusal.text || !refusal.whole && strings.HasPrefix(reply, refusal.text) {
			return true
		}
	}
	return false
}
