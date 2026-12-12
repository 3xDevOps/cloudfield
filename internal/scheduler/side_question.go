package scheduler

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

const (
	sideQuestionTimeout = 2 * time.Minute
	// sideQuestionLineMax bounds one line of the CLI's output: the line
	// with an answer of protocol.SideQuestionAnswerMaxBytes, escaped as
	// JSON, fits.
	sideQuestionLineMax  = 4 << 20
	sideQuestionErrorMax = 8 << 10
	sideQuestionID       = "side_question"
)

// SideExchange is an earlier side question and its answer, which the
// agent's CLI takes as context for the next.
type SideExchange struct {
	Question string `json:"question"`
	Response string `json:"response"`
}

// errSideQuestionExited is the CLI's output ending before its answer.
var errSideQuestionExited = errors.New("the agent's CLI exited before it answered")

// AskSideQuestion answers question from the conversation of run's agent
// without adding to it. A second CLI in the sandbox answers while the agent
// works. history is the earlier exchanges, oldest first.
func (s *Scheduler) AskSideQuestion(ctx context.Context, id domain.RunID, question string, history []SideExchange) (string, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, sideQuestionTimeout, fmt.Errorf("no answer within %s", sideQuestionTimeout))
	defer cancel()
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return "", fmt.Errorf("load session: %w", err)
	}
	if run.Mode != domain.LaunchACP {
		return "", errors.New("side questions need an Enhanced session")
	}
	profile, _, err := s.launchProfile(ctx, run.MemberID, run.AccountMember(), run.Harness)
	if err != nil {
		return "", err
	}
	if len(profile.SideQuestionArgs) == 0 {
		return "", fmt.Errorf("%s cannot answer side questions", profile.Label())
	}
	if run.HarnessSessionID == "" {
		return "", errors.New("the agent has not started its conversation yet")
	}
	release, err := s.HoldRunAwake(ctx, id)
	if err != nil {
		return "", err
	}
	defer release()
	live, err := s.ResolveLiveRun(ctx, id, true)
	if err != nil {
		return "", err
	}
	if s.Paused(id) {
		return "", ErrRunPaused
	}
	managed, ok := s.cfg.Runtime.(runtime.ManagedExecRuntime)
	if !ok {
		return "", fmt.Errorf("%w: the runtime cannot run a managed exec", runtime.ErrExecUnavailable)
	}
	model, effort := run.Model, run.Effort
	var prompt []byte
	if profile.Name == "omp" {
		if session := s.acp.session(id); session != nil {
			if session.SessionID() != run.HarnessSessionID {
				return "", errors.New("the agent's conversation changed before the side question could be asked")
			}
			model = cmp.Or(session.Model(), model)
			effort = cmp.Or(session.Effort(), effort)
		}
		prompt, err = s.ompSidePrompt(ctx, id, question, history)
		if err != nil {
			return "", err
		}
	}
	exec, err := managed.StartExecPipe(ctx, live.ContainerID, runtime.ExecSpec{
		Argv:       profile.SideQuestionCommand(run.HarnessSessionID, model, effort),
		WorkingDir: s.cfg.WorktreeMount, Env: slices.Clone(enhancedExecEnv), CreationKey: "side-" + rand.Text(),
	})
	if err != nil {
		return "", fmt.Errorf("start the agent's CLI: %w", err)
	}
	defer func() {
		if stopErr := s.acp.stopExec(exec); stopErr != nil {
			slog.Warn("scheduler: stop the CLI that answered a side question", "run", id, "error", stopErr)
		}
	}()
	att := exec.Attachment()
	stderr := &tailBuffer{max: acpStderrTail}
	copied := make(chan struct{})
	go func() {
		_, _ = io.Copy(stderr, att.Stderr())
		close(copied)
	}()
	type result struct {
		answer string
		err    error
	}
	answered := make(chan result, 1)
	go func() {
		var r result
		if prompt != nil {
			r.answer, r.err = askOMPSideQuestion(att.Stdin(), att.Stdout(), prompt)
		} else {
			// Claude Code cancels a side question whose input ends.
			r.answer, r.err = askSideQuestion(att.Stdin(), att.Stdout(), question, history)
		}
		answered <- r
	}()
	select {
	case r := <-answered:
		if !errors.Is(r.err, errSideQuestionExited) {
			return r.answer, r.err
		}
		select {
		case <-copied:
		case <-time.After(time.Second):
		}
		err = r.err
	case <-ctx.Done():
		err = context.Cause(ctx)
	}
	if tail := strings.TrimSpace(stderr.String()); tail != "" {
		err = fmt.Errorf("%w: %s", err, tail)
	}
	return "", err
}

// askSideQuestion asks question of the CLI SideQuestionArgs start, which
// speaks Claude Code's stream-json control protocol on in and out, and
// reads its answer.
func askSideQuestion(in io.Writer, out io.Reader, question string, history []SideExchange) (string, error) {
	type request struct {
		Subtype  string         `json:"subtype"`
		Question string         `json:"question,omitempty"`
		History  []SideExchange `json:"history,omitempty"`
	}
	enc := json.NewEncoder(in)
	for _, r := range []struct {
		id      string
		request request
	}{
		{"init", request{Subtype: "initialize"}},
		{sideQuestionID, request{Subtype: "side_question", Question: question, History: history}},
	} {
		if err := enc.Encode(map[string]any{"type": "control_request", "request_id": r.id, "request": r.request}); err != nil {
			return "", fmt.Errorf("%w: %w", errSideQuestionExited, err)
		}
	}
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, sideQuestionLineMax)
	for lines.Scan() {
		var line struct {
			Type     string `json:"type"`
			Response struct {
				Subtype   string          `json:"subtype"`
				RequestID string          `json:"request_id"`
				Error     string          `json:"error"`
				ErrorCode string          `json:"error_code"`
				Response  json.RawMessage `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(lines.Bytes(), &line) != nil || line.Type != "control_response" || line.Response.RequestID != sideQuestionID {
			continue
		}
		if line.Response.Subtype != "success" {
			return "", fmt.Errorf("the agent's CLI could not answer: %s", truncateRunes(cmp.Or(line.Response.Error, line.Response.ErrorCode), sideQuestionErrorMax))
		}
		var answer struct {
			Response  string `json:"response"`
			Synthetic bool   `json:"synthetic"`
		}
		if err := json.Unmarshal(line.Response.Response, &answer); err != nil {
			return "", fmt.Errorf("read the agent's answer: %w", err)
		}
		// A synthetic answer is the CLI's error message.
		if answer.Synthetic {
			return "", errors.New(truncateRunes(answer.Response, sideQuestionErrorMax))
		}
		return sideQuestionAnswer(answer.Response)
	}
	if err := lines.Err(); err != nil {
		return "", fmt.Errorf("read the agent's CLI: %w", err)
	}
	return "", errSideQuestionExited
}

func sideQuestionAnswer(text string) (string, error) {
	if len(text) > protocol.SideQuestionAnswerMaxBytes {
		return "", fmt.Errorf("the answer is longer than %d bytes", protocol.SideQuestionAnswerMaxBytes)
	}
	if strings.TrimSpace(text) == "" {
		return "", errSideQuestionExited
	}
	return text, nil
}
