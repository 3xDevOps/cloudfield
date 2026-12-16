package ops

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

type presentSubject struct {
	Workspace string `json:"workspace"`
	Run       string `json:"run,omitempty"`
}

type presentInput struct {
	V       int            `json:"v"`
	Kind    string         `json:"kind"`
	Key     string         `json:"key"`
	Subject presentSubject `json:"subject"`
	Reason  string         `json:"reason"`
	Body    map[string]any `json:"body"`
}

// PresentTool is the name of the tool that shows the member a screen.
const PresentTool = "aether_present"

// presentOps show the member a screen. Only the Assistant offers them, and
// only while -assistant-memory is on.
var presentOps = []Op{
	opOf(PresentTool, "Show a screen", "", false, "",
		"Show the member a screen. v=1, kind rule: save a rule the member just said. body {words: their exact words, "+
			"predicate?: {capability, repo, branch, path_glob[]}, scope: {workspace?, session_tree?}, until?: {at} or {event}, "+
			"reason?: {quote} or {summary}}. With a predicate the server enforces it; without, you apply it. New key per request. "+
			"Refusals name the field.", present).
		offer(TierReversible).calling(protocol.MethodAssistantPresent).enum("kind", protocol.PresentRule).memorySwitched().closedObjects(),
}

func present(ctx context.Context, c calls, in presentInput) (string, any, error) {
	body, err := json.Marshal(in.Body)
	if err != nil {
		return "", nil, fmt.Errorf("encode body: %w", err)
	}
	p := protocol.PresentParams{V: in.V, Kind: in.Kind, Key: in.Key, Reason: in.Reason, Body: body,
		Subject: protocol.PresentSubject{Workspace: in.Subject.Workspace, Run: in.Subject.Run}}
	var res protocol.PresentResult
	if err := c.act(ctx, protocol.MethodAssistantPresent, p, &res); err != nil {
		return "", nil, err
	}
	out := map[string]any{"request": res}
	if res.State == protocol.PresentParked {
		out["write"] = writePending
	}
	return "", out, nil
}
