package scheduler

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const sideContextBytes = 32 << 10

type sideMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// A Standard terminal may hold passwords or unsent input. Use only the
// session task, messages delivered to the agent and its published summary.
// req.Reads is how the agent asked reads what the session wrote: where it
// reads the line, the line stands for the conversation, its activity, the
// summary and the earlier answers.
func (s *Scheduler) sidePrompt(ctx context.Context, run *domain.Run, req SideQuestionRequest) ([]byte, error) {
	line := req.Reads.Line(ctx, run.ID)
	history := req.History
	if line != "" {
		history = slices.Clone(history)
		for i := range history {
			history[i].Response = line
		}
	}
	var report store.LatestReport
	if run.Mode == domain.LaunchTUI || line == "" && (req.Assistant == nil || req.IncludeActivity) {
		var err error
		report, err = s.cfg.Store.LatestReportOfAnyOutcome(ctx, run.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("read the last report: %w", err)
		}
	}
	if run.Mode == domain.LaunchTUI {
		since, _ := s.standardSideConversation(run.ID, run.HarnessSessionID)
		removed, err := s.unwoundFrom(run.ID)
		if err != nil {
			return nil, fmt.Errorf("read unwound messages: %w", err)
		}
		var chat []sideMessage
		if since.IsZero() && !removed.Prompt(run.Task) {
			task, _ := req.Reads.Task(ctx, run.ParentRunID, run.Task)
			chat = append(chat, sideMessage{"task", truncateRunes(task, briefTextMax)})
		}
		messages, _, err := s.peopleWrote(ctx, run, since, removed)
		if err != nil {
			return nil, fmt.Errorf("read sent messages: %w", err)
		}
		for _, m := range messages {
			chat = append(chat, sideMessage{"user", truncateRunes(m.Body, briefTextMax)})
		}
		if report.Summary != "" && !report.CreatedAt.Before(since) && !removed.During(report.CreatedAt) {
			chat = append(chat, sideMessage{"latest report", truncateRunes(cmp.Or(line, report.Summary), briefTextMax)})
		}
		return encodeSidePrompt(chat, nil, req.Question, history)
	}
	if line != "" {
		return encodeSidePrompt([]sideMessage{{"assistant", line}}, nil, req.Question, history)
	}
	var prompt []byte
	err := s.withItemLog(run.ID, func(log *acphost.Log) (err error) {
		prompt, err = chatSideInput(ctx, log, req, report)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read the conversation: %w", err)
	}
	return prompt, nil
}

func chatSideInput(ctx context.Context, log *acphost.Log, req SideQuestionRequest, report store.LatestReport) ([]byte, error) {
	var activity *sideActivity
	if req.Assistant == nil || req.IncludeActivity {
		activity = &sideActivity{}
	}
	var chat []sideMessage
	var parts []string
	var id string
	flush := func() {
		if len(parts) != 0 {
			slices.Reverse(parts)
			chat[len(chat)-1].Text = strings.Join(parts, "")
			parts = parts[:0]
		}
	}
	// A single command can fill several pages without adding a word to Chat.
	// A tool's earlier snapshots can identify a credential file even after
	// the Chat budget is exhausted. Stop both at the conversation boundary.
	left := sideContextBytes
scan:
	for before := int64(math.MaxInt64); ; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		items, err := log.ReadBefore(before, 128)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			break
		}
		for _, item := range slices.Backward(items) {
			// Standard can change the conversation without a reset on restore.
			if item.Kind == acphost.KindReset || item.Notice != nil && item.Notice.Title == acphost.SwitchedFromStandard {
				break scan
			}
			if activity != nil {
				activity.add(item)
				if report.Summary != "" && !item.Time.After(report.CreatedAt) {
					activity.Report = truncateRunes(secretscreen.Text(report.Summary), briefTextMax)
					report.Summary = ""
				}
			}
			if left == 0 {
				continue
			}
			m := item.Message
			if item.Kind != acphost.KindMessage || m == nil || m.ParentID != "" || m.Text == "" || m.Role != "user" && m.Role != "assistant" {
				continue
			}
			if len(chat) == 0 || id != m.MessageID || m.Role != chat[len(chat)-1].Role {
				flush()
				if len(chat) == 256 {
					left = 0
					continue
				}
				chat = append(chat, sideMessage{Role: m.Role})
				id = m.MessageID
			}
			text := m.Text[max(0, len(m.Text)-left):]
			left -= len(text)
			for len(text) > 0 && !utf8.RuneStart(text[0]) {
				text = text[1:]
			}
			parts = append(parts, text)
		}
		if left == 0 && activity == nil {
			break
		}
		before = items[0].Seq
	}
	flush()
	slices.Reverse(chat)
	if activity != nil {
		activity.finish()
	}
	return encodeSidePrompt(chat, activity, req.Question, req.History)
}

func encodeSidePrompt(chat []sideMessage, activity *sideActivity, question string, history []SideExchange) ([]byte, error) {
	// Keep the most recent complete exchanges that fit alongside the chat.
	left := sideContextBytes
	for i, exchange := range slices.Backward(history) {
		left -= len(exchange.Question) + len(exchange.Response)
		if left < 0 {
			history = history[i+1:]
			break
		}
	}
	data, err := json.Marshal(struct {
		Conversation []sideMessage  `json:"conversation"`
		Activity     *sideActivity  `json:"activity,omitempty"`
		History      []SideExchange `json:"history,omitempty"`
		Question     string         `json:"question"`
	}{chat, activity, history, question})
	if err != nil {
		return nil, fmt.Errorf("encode the side question: %w", err)
	}
	return data, nil
}

// A single btw request owns this ephemeral RPC session. Unlike a print-mode
// prompt it does not expand @file mentions, even on CLIs with --no-tools.
func askOMPSideQuestion(in io.Writer, out io.Reader, prompt []byte) (string, error) {
	if err := json.NewEncoder(in).Encode(map[string]string{"type": "btw", "id": sideQuestionID, "question": string(prompt)}); err != nil {
		return "", fmt.Errorf("%w: %w", errSideQuestionExited, err)
	}
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, sideQuestionLineMax)
	for lines.Scan() {
		var frame struct {
			Type, ID, Error string
			Success         bool
			Record          struct{ Status, Answer, Error string }
		}
		if json.Unmarshal(lines.Bytes(), &frame) != nil {
			continue
		}
		switch {
		case frame.Type == "response" && frame.ID == sideQuestionID && !frame.Success:
			return "", fmt.Errorf("the agent's CLI could not answer: %s", truncateRunes(frame.Error, sideQuestionErrorMax))
		case frame.Type == "btw_record" && frame.Record.Status == "complete":
			return sideQuestionAnswer(frame.Record.Answer)
		case frame.Type == "btw_record" && frame.Record.Status != "running":
			return "", fmt.Errorf("the agent's CLI could not answer: %s", truncateRunes(cmp.Or(frame.Record.Error, frame.Record.Status), sideQuestionErrorMax))
		}
	}
	if err := lines.Err(); err != nil {
		return "", fmt.Errorf("read the agent's CLI: %w", err)
	}
	return "", errSideQuestionExited
}
