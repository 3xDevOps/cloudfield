package scheduler

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// RPC takes the literal prompt, not positional @file arguments. Keep stdin
// open: EOF shuts pi down. One fresh process owns exactly one prompt.
func askPiSideQuestion(in io.Writer, out io.Reader, prompt []byte) (string, error) {
	if err := json.NewEncoder(in).Encode(map[string]string{"type": "prompt", "id": sideQuestionID, "message": string(prompt)}); err != nil {
		return "", fmt.Errorf("%w: %w", errSideQuestionExited, err)
	}
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, sideQuestionLineMax)
	var started bool
	var answer strings.Builder
	invalid := errors.New("unexpected side question response from pi")
	tool := errors.New("pi attempted to use a tool for a side question")
	for lines.Scan() {
		var frame struct {
			Type, ID, Command     string
			Success, WillRetry    bool
			Aborted               *bool
			ToolResults           []json.RawMessage
			Data                  struct{ Disposition string }
			AssistantMessageEvent struct{ Type string }
			Message               struct {
				Role, StopReason, ErrorMessage string
				Content                        json.RawMessage
			}
		}
		if json.Unmarshal(lines.Bytes(), &frame) != nil || frame.Type == "" {
			return "", invalid
		}
		if len(frame.ToolResults) != 0 || frame.Message.Role == "toolResult" || frame.Message.StopReason == "toolUse" {
			return "", tool
		}
		switch frame.Type {
		case "response":
			if started || frame.ID != sideQuestionID || frame.Command != "prompt" || !frame.Success || frame.Data.Disposition != "started" {
				return "", errors.New("pi did not start the side question")
			}
			started = true
		case "tool_execution_start", "tool_execution_update", "tool_execution_end", "tool_call", "tool_result":
			return "", tool
		case "message_update":
			answer.Reset()
			if strings.HasPrefix(frame.AssistantMessageEvent.Type, "toolcall_") {
				return "", tool
			}
		case "agent_start", "turn_start", "auto_retry_start":
			answer.Reset()
		case "agent_end":
			// A failed run can be retried before agent_settled.
			if frame.WillRetry {
				answer.Reset()
			}
		case "auto_retry_end":
			if !frame.Success {
				return "", errors.New("pi could not answer after retrying")
			}
		case "message_start", "message_end":
			m := frame.Message
			if m.Role == "user" || m.Role == "system" {
				continue
			}
			if !started || m.Role != "assistant" {
				return "", invalid
			}
			answer.Reset()
			if frame.Type == "message_start" && len(m.Content) == 0 {
				continue
			}
			// Only message_end is authoritative. User content can be a
			// string; assistant content must be a sequence of blocks.
			var blocks []struct{ Type, Text string }
			if json.Unmarshal(m.Content, &blocks) != nil {
				return "", invalid
			}
			for _, block := range blocks {
				switch block.Type {
				case "text":
					if frame.Type == "message_end" && m.StopReason == "stop" && m.ErrorMessage == "" {
						answer.WriteString(block.Text)
					}
				case "thinking":
				case "toolCall":
					return "", tool
				default:
					return "", invalid
				}
			}
		case "agent_settled":
			if !started || frame.Aborted == nil || *frame.Aborted || answer.Len() == 0 {
				return "", errors.New("pi did not complete the side question")
			}
			return sideQuestionAnswer(answer.String())
		case "error", "extension_error", "extension_ui_request":
			return "", invalid
		}
	}
	if err := lines.Err(); err != nil {
		return "", fmt.Errorf("read the agent's CLI: %w", err)
	}
	return "", errSideQuestionExited
}
