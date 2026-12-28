package ops

import (
	"context"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type checkoutChangeInput struct {
	Action     string         `json:"action"`
	RunID      string         `json:"run_id"`
	Path       string         `json:"path,omitempty"`
	To         string         `json:"to,omitempty"`
	Content    *string        `json:"content,omitempty"`
	Edits      []checkoutEdit `json:"edits,omitempty"`
	Paths      []string       `json:"paths,omitempty"`
	Message    string         `json:"message,omitempty"`
	Remote     string         `json:"remote,omitempty"`
	Repository string         `json:"repository,omitempty"`
	HeadBranch string         `json:"head_branch,omitempty"`
}

type checkoutEdit struct {
	Old string `json:"old,omitempty"`
	New string `json:"new,omitempty"`
}

func init() {
	op := opOf("cloudfield_checkout_change", "Change a session's checkout", "", false, nextRuns,
		"Use this when the member asks to edit (each old found once), create, rename or remove a text file in a session's checkout, commit, or push.", checkoutChange).
		enum("action", protocol.DailyCheckoutWrite, protocol.DailyCheckoutRename, protocol.DailyCheckoutRemove, protocol.DailyCheckoutCommit, protocol.DailyCheckoutPush).
		hints(true, true).offer(TierConfirmed).behindAccess().calling(protocol.MethodDailyCheckoutChange)
	op.Daily = true
	Ops = append(Ops, op)
}

func checkoutChange(ctx context.Context, c calls, in checkoutChangeInput) (string, any, error) {
	var out protocol.DailyCheckoutResult
	p := protocol.DailyCheckoutParams{Action: in.Action, RunID: in.RunID, Path: in.Path, To: in.To, Content: in.Content, Paths: in.Paths, Message: in.Message}
	for _, e := range in.Edits {
		p.Edits = append(p.Edits, protocol.DailyEdit(e))
	}
	if in.Action == protocol.DailyCheckoutPush {
		p.Target = &protocol.RunGitPushTarget{Remote: in.Remote, Repository: in.Repository, HeadBranch: in.HeadBranch}
	}
	err := c.act(ctx, protocol.MethodDailyCheckoutChange, p, &out)
	if err != nil {
		return "", nil, err
	}
	switch {
	case out.Commit != nil && !out.Commit.Committed:
		return "", nil, fmt.Errorf("the commit failed: %s", out.Commit.Error)
	case out.Commit != nil:
		return fmt.Sprintf("Committed %s.", out.Commit.Head), map[string]any{"write": writeDone, "head": out.Commit.Head}, nil
	case out.Push != nil && !out.Push.Pushed:
		return "", nil, fmt.Errorf("the push failed: %s", out.Push.Error)
	case out.Push != nil:
		return fmt.Sprintf("Pushed %s to %s.", out.Push.Head, out.Push.Target.HeadBranch), map[string]any{"write": writeDone, "head": out.Push.Head}, nil
	}
	return fmt.Sprintf("Done: %s in session %s.", in.Action, in.RunID), map[string]any{"write": writeDone, "revision": out.Revision}, nil
}
