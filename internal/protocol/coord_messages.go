package protocol

import (
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const MethodCoordMessagesList = "coord.messages.list"

const CoordMessageKindReport = "report"

// MethodRunReportGet returns one report of a session with its body. It
// needs View on the session; a report of another session is not found.
const MethodRunReportGet = "run.report.get"

type RunReportGetParams struct {
	RunID    string `json:"run_id"`
	ReportID string `json:"report_id"`
}

type RunReportGetResult struct {
	Report StoredReport `json:"report"`
}

// StoredReport is a success, failure or blocked report as the server
// stored it. Body is empty for a report sent without one.
type StoredReport struct {
	ID         string `json:"id"`
	RunID      string `json:"run_id"`
	Outcome    string `json:"outcome"`
	Summary    string `json:"summary"`
	NextAction string `json:"next_action,omitempty"`
	Body       string `json:"body,omitempty"`
	CreatedAt  string `json:"created_at"`
	// SummaryRedacted marks a report of a carried session the caller does not
	// read: Summary is then the line that says who does, and NextAction and
	// Body are left out.
	SummaryRedacted bool `json:"summary_redacted,omitempty"`
}

// CoordMessagesListParams.RunID matches either side of a message.
type CoordMessagesListParams struct {
	WorkspaceID   string `json:"workspace_id"`
	RunID         string `json:"run_id,omitempty"`
	CorrelationID string `json:"correlation_id,omitempty"`
	Before        string `json:"before,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	// ReportBodies asks for each report's body with its message; without
	// it a report says only how large its body is.
	ReportBodies bool `json:"report_bodies,omitempty"`
}

type RunMessage struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	FromRunID   string `json:"from_run_id"`
	ToRunID     string `json:"to_run_id"`
	// SourceRunID is the run a relayed notice is about.
	SourceRunID   string  `json:"source_run_id,omitempty"`
	Kind          string  `json:"kind"`
	CorrelationID string  `json:"correlation_id,omitempty"`
	Body          string  `json:"body"`
	CreatedAt     string  `json:"created_at"`
	DeliveredAt   *string `json:"delivered_at,omitempty"`
	AckedAt       *string `json:"acked_at,omitempty"`
	Outcome       string  `json:"outcome,omitempty"`
	Summary       string  `json:"summary,omitempty"`
	NextAction    string  `json:"next_action,omitempty"`
	// ReportBodyBytes is the size of the body a report carries beside its
	// summary, and ReportBody that body where the request asked for it.
	ReportBodyBytes int    `json:"report_body_bytes,omitempty"`
	ReportBody      string `json:"report_body,omitempty"`
	// SummaryRedacted marks a message of a carried session the caller does
	// not read: Body, and a report's Summary, are then the line that says
	// who does, and a report's other text is left out.
	SummaryRedacted bool `json:"summary_redacted,omitempty"`
}

type CoordMessagesListResult struct {
	Messages   []RunMessage `json:"messages"`
	NextBefore string       `json:"next_before,omitempty"`
}

func CoordMessagesPageFromStore(page *store.RunMessagePage) CoordMessagesListResult {
	out := CoordMessagesListResult{Messages: make([]RunMessage, 0, len(page.Items)), NextBefore: page.NextBefore}
	for _, m := range page.Items {
		row := RunMessage{
			ID: m.ID, WorkspaceID: string(m.WorkspaceID),
			FromRunID: string(m.FromRun), ToRunID: string(m.ToRun), SourceRunID: string(m.SourceRun), Kind: string(m.Kind),
			CorrelationID: m.CorrelationID, Body: m.Body,
			CreatedAt:   m.CreatedAt.UTC().Format(time.RFC3339Nano),
			DeliveredAt: nanoTimePtr(m.DeliveredAt), AckedAt: nanoTimePtr(m.AckedAt),
		}
		if m.Report != nil {
			row.Kind = CoordMessageKindReport
			row.Outcome, row.Summary, row.NextAction = string(m.Report.Outcome), m.Report.Summary, m.Report.NextAction
			row.ReportBodyBytes, row.ReportBody = m.ReportBodyBytes, m.Report.Body
		}
		out.Messages = append(out.Messages, row)
	}
	return out
}

// nanoTimePtr keeps sub-second order, which a thread of quick replies needs.
func nanoTimePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339Nano)
	return &s
}
