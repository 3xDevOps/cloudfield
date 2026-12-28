package ops

import (
	"context"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// maxTeamRows is the most rows one cloudfield_team_state answer holds.
const maxTeamRows = 30

type teamStateInput struct {
	Action      string `json:"action"`
	WorkspaceID string `json:"workspace_id,omitempty" jsonschema:"roster and questions: narrows; room and schedules: required"`
	RunID       string `json:"run_id,omitempty" jsonschema:"roster: narrows; side and room: required"`
	Before      string `json:"before,omitempty" jsonschema:"questions: the next of the previous page"`
}

var teamOps = []Op{
	opOf("cloudfield_team_state", "Team state", "", true, nextRuns,
		"Use this when the user asks who is online or watching (roster), which questions sessions asked and how they were answered (questions), "+
			"a session's side questions (side), who controls a session and who watches it (room), their own launches waiting for room (waiting), "+
			"or a workspace's schedules (schedules)."+untrustedRule, teamState).
		enum("action", "roster", "questions", "side", "room", "waiting", "schedules").
		offer(TierRead).behindAccess().
		calling(protocol.MethodPresenceRoster, protocol.MethodQuestionHistory, protocol.MethodRunSideList, protocol.MethodRunRoomStatus,
			protocol.MethodLaunchWaitingList, protocol.MethodScheduleList),
}

func teamState(ctx context.Context, c calls, in teamStateInput) (string, any, error) {
	switch in.Action {
	case "roster":
		var res protocol.PresenceRosterResult
		if err := c.read(ctx, protocol.MethodPresenceRoster, protocol.PresenceRosterParams{WorkspaceID: in.WorkspaceID, RunID: in.RunID}, &res); err != nil {
			return "", nil, err
		}
		return page("members present", "members", res.Members)
	case "questions":
		return questionHistory(ctx, c, in)
	case "side":
		return sideQuestions(ctx, c, in.RunID)
	case "room":
		var res protocol.RunRoomStatusResult
		if err := c.read(ctx, protocol.MethodRunRoomStatus, protocol.RunRoomStatusParams{WorkspaceID: in.WorkspaceID, RunID: in.RunID}, &res); err != nil {
			return "", nil, err
		}
		summary := fmt.Sprintf("Nobody controls session %s; %d watching.", res.RunID, len(res.Watchers))
		if res.Controller != nil {
			summary = fmt.Sprintf("%s controls session %s; %d watching.", res.Controller.MemberID, res.RunID, len(res.Watchers))
		}
		return summary, res, nil
	case "waiting":
		return waitingLaunches(ctx, c)
	case "schedules":
		var res protocol.ScheduleListResult
		if err := c.read(ctx, protocol.MethodScheduleList, protocol.ScheduleListParams{WorkspaceID: in.WorkspaceID}, &res); err != nil {
			return "", nil, err
		}
		return page("schedules", "schedules", res.Schedules)
	}
	return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("unknown action %q", in.Action)}
}

// page is rows under key, cut to maxTeamRows, with total and truncated
// when cut.
func page[T any](what, key string, rows []T) (string, any, error) {
	out := map[string]any{key: rows[:min(len(rows), maxTeamRows)]}
	summary := fmt.Sprintf("%d %s.", len(rows), what)
	if len(rows) > maxTeamRows {
		out["total"], out["truncated"] = len(rows), true
		summary = fmt.Sprintf("%d of %d %s.", maxTeamRows, len(rows), what)
	}
	return summary, out, nil
}

type questionText struct {
	Title        string                     `json:"title,omitempty"`
	Question     protocol.AttentionQuestion `json:"question"`
	AnswerOption string                     `json:"answer_option,omitempty"`
	AnswerText   string                     `json:"answer_text,omitempty"`
}

type questionRow struct {
	RunID           string        `json:"run_id"`
	WorkspaceID     string        `json:"workspace_id"`
	Harness         string        `json:"harness"`
	AskedAt         string        `json:"asked_at"`
	ClosedAt        string        `json:"closed_at"`
	AnsweredBy      string        `json:"answered_by,omitempty"`
	AnsweredThrough string        `json:"answered_through,omitempty"`
	Untrusted       *questionText `json:"untrusted"`
}

func questionHistory(ctx context.Context, c calls, in teamStateInput) (string, any, error) {
	var res protocol.QuestionHistoryResult
	params := protocol.QuestionHistoryParams{WorkspaceID: in.WorkspaceID, Before: in.Before, Limit: maxTeamRows}
	if err := c.read(ctx, protocol.MethodQuestionHistory, params, &res); err != nil {
		return "", nil, err
	}
	rows := make([]questionRow, 0, len(res.Items))
	for _, it := range res.Items {
		q := it.Question
		q.Text, q.Reason = clip(q.Text, maxText), clip(q.Reason, maxReport)
		rows = append(rows, questionRow{RunID: it.RunID, WorkspaceID: it.WorkspaceID, Harness: it.Harness, AskedAt: it.AskedAt, ClosedAt: it.ClosedAt,
			AnsweredBy: it.AnsweredBy, AnsweredThrough: it.AnsweredThrough,
			Untrusted: &questionText{Title: clip(it.Title, maxReport), Question: q, AnswerOption: it.AnswerOption, AnswerText: clip(it.AnswerText, maxText)}})
	}
	out := map[string]any{"questions": rows}
	summary := fmt.Sprintf("%d closed questions.", len(rows))
	if res.Next != "" {
		out["next"] = res.Next
		summary += " More with before " + res.Next + "."
	}
	return summary, out, nil
}

type sideText struct {
	Question string `json:"question"`
	Answer   string `json:"answer,omitempty"`
	Error    string `json:"error,omitempty"`
}

type sideRow struct {
	ID            string    `json:"id"`
	RunID         string    `json:"run_id"`
	AskerMemberID string    `json:"asker_member_id"`
	State         string    `json:"state"`
	CreatedAt     string    `json:"created_at"`
	AnsweredAt    string    `json:"answered_at,omitempty"`
	Untrusted     *sideText `json:"untrusted"`
}

// sideQuestions are a session's newest side questions, oldest first.
func sideQuestions(ctx context.Context, c calls, runID string) (string, any, error) {
	var res protocol.RunSideListResult
	if err := c.read(ctx, protocol.MethodRunSideList, protocol.RunIDParams{RunID: runID}, &res); err != nil {
		return "", nil, err
	}
	list := res.SideQuestions[max(0, len(res.SideQuestions)-maxTeamRows):]
	rows := make([]sideRow, 0, len(list))
	for _, q := range list {
		rows = append(rows, sideRow{ID: q.ID, RunID: q.RunID, AskerMemberID: q.AskerMemberID, State: q.State, CreatedAt: q.CreatedAt, AnsweredAt: q.AnsweredAt,
			Untrusted: &sideText{Question: clip(q.Question, maxText), Answer: clip(q.Answer, maxText), Error: clip(q.Error, maxReport)}})
	}
	out := map[string]any{"side_questions": rows}
	summary := fmt.Sprintf("%d side questions.", len(rows))
	if cut := len(res.SideQuestions) - len(rows); cut > 0 {
		out["truncated"] = true
		summary = fmt.Sprintf("The newest %d of %d side questions.", len(rows), len(res.SideQuestions))
	}
	return summary, out, nil
}

type waitingText struct {
	Task    string `json:"task,omitempty"`
	Refusal string `json:"refusal,omitempty"`
}

type waitingRow struct {
	ID          string       `json:"id"`
	WorkspaceID string       `json:"workspace_id"`
	Harness     string       `json:"harness"`
	State       string       `json:"state"`
	Attempts    int          `json:"attempts"`
	Passed      int          `json:"passed"`
	CreatedAt   string       `json:"created_at"`
	ExpiresAt   string       `json:"expires_at"`
	EndedAt     string       `json:"ended_at,omitempty"`
	Untrusted   *waitingText `json:"untrusted"`
}

// waitingLaunches are the member's own launches waiting for room and those
// that ended in the last day; launch.waiting.list lists no one else's.
func waitingLaunches(ctx context.Context, c calls) (string, any, error) {
	var res protocol.LaunchWaitingListResult
	if err := c.read(ctx, protocol.MethodLaunchWaitingList, nil, &res); err != nil {
		return "", nil, err
	}
	rows := make([]waitingRow, 0, len(res.Waiting))
	for _, w := range res.Waiting {
		rows = append(rows, waitingRow{ID: w.ID, WorkspaceID: w.WorkspaceID, Harness: w.Harness, State: w.State, Attempts: w.Attempts, Passed: w.Passed,
			CreatedAt: w.CreatedAt, ExpiresAt: w.ExpiresAt, EndedAt: w.EndedAt,
			Untrusted: &waitingText{Task: clip(w.Task, maxText), Refusal: clip(w.Refusal, maxReport)}})
	}
	return page("launches of yours waiting for room or ended in the last day", "waiting", rows)
}
