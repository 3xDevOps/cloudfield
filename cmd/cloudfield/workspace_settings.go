package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// workspaceSettings implements `cloudfield workspace settings`: without flags
// it shows the workspace's settings; --message-others, --questions and
// --branch-prefix change them over workspace.settings and --child-max-* the
// child-run limits over workspace.child_limits. The server limits both
// changes to admins.
func workspaceSettings(args []string) error {
	fs := newFlagSet("workspace settings")
	workspace := fs.String("workspace", "", "workspace ID or name (default: the only workspace)")
	messageOthers := fs.String("message-others", "", "who may message, control and kill other members' sessions: everyone or admins-only")
	maxLive := fs.Int("child-max-live", 0, "subsessions one tree may have busy at once; more wait in a queue")
	questions := fs.String("questions", "", "whether sessions may ask their owners questions and keep working: on or off")
	branchPrefix := fs.String("branch-prefix", "", `start of the branch names new sessions get, ending in / or -; "" for none`)
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf(named("%w\nusage: cloudfield workspace settings [--workspace <name-or-id>] [--message-others everyone|admins-only] [--questions on|off] [--branch-prefix <prefix>] [--child-max-live <n>]"), err)
	}
	if fs.NArg() != 0 {
		return errors.New(named("usage: cloudfield workspace settings [--workspace <name-or-id>] [--message-others everyone|admins-only] [--questions on|off] [--branch-prefix <prefix>] [--child-max-live <n>]"))
	}
	var questionsOn *bool
	switch *questions {
	case "":
	case "on", "off":
		on := *questions == "on"
		questionsOn = &on
	default:
		return fmt.Errorf("invalid --questions %q: want on or off", *questions)
	}
	change := false
	var prefix *string
	limits := protocol.WorkspaceChildLimitsParams{}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "message-others":
			change = true
		case "branch-prefix":
			prefix = branchPrefix
		case "child-max-live":
			limits.MaxLive = maxLive
		}
	})
	policy, err := parseMessageOthers(*messageOthers)
	if err != nil {
		return err
	}
	return withControl(func(c *protocol.Client) error {
		var raw json.RawMessage
		if err := c.Call(protocol.MethodWorkspaceList, struct{}{}, &raw); err != nil {
			return err
		}
		var list protocol.WorkspaceListResult
		if err := json.Unmarshal(raw, &list); err != nil {
			return fmt.Errorf("%s: %w", protocol.MethodWorkspaceList, err)
		}
		wsID, err := pickWorkspace(list.Workspaces, *workspace)
		if err != nil {
			return err
		}
		ws, ok := workspaceByID(list.Workspaces, wsID)
		if !ok {
			return fmt.Errorf("workspace %q not found", wsID)
		}
		var listed struct{ Workspaces []workspaceQuestions }
		if questionsOn != nil {
			if err := json.Unmarshal(raw, &listed); err != nil {
				return fmt.Errorf("%s: %w", protocol.MethodWorkspaceList, err)
			}
			for _, w := range listed.Workspaces {
				if w.ID == wsID && w.Questions == nil {
					return errNoQuestionsSetting
				}
			}
		}
		if prefix != nil && ws.BranchPrefix == nil {
			return errNoBranchPrefixSetting
		}
		if change || questionsOn != nil || prefix != nil {
			// Without --message-others, steer_others is left out so the
			// server keeps whatever it holds now; a server that would read
			// the missing key as "everyone" was refused above.
			params := protocol.WorkspaceSettingsParams{WorkspaceID: wsID, Questions: questionsOn, BranchPrefix: prefix}
			if change {
				params.SteerOthers = &policy
			}
			if err := c.Call(protocol.MethodWorkspaceSettings, params, &raw); err != nil {
				return err
			}
			var res protocol.WorkspaceSettingsResult
			var settled struct{ Workspace workspaceQuestions }
			if err := json.Unmarshal(raw, &res); err != nil {
				return fmt.Errorf("%s: %w", protocol.MethodWorkspaceSettings, err)
			}
			if err := json.Unmarshal(raw, &settled); err != nil {
				return fmt.Errorf("%s: %w", protocol.MethodWorkspaceSettings, err)
			}
			if questionsOn != nil && settled.Workspace.Questions == nil {
				return errNoQuestionsSetting
			}
			ws = res.Workspace
		}
		limits.WorkspaceID = wsID
		var child protocol.ChildLimits
		if err := c.Call(protocol.MethodWorkspaceChildLimits, limits, &child); err != nil {
			return err
		}
		printWorkspaceSettings(ws)
		fmt.Printf("subsessions      %d busy at once per parent session (more queue)\n", child.MaxLive)
		return nil
	})
}

// workspaceQuestions is a workspace's questions setting as the server sent
// it: nil from a server older than the setting.
type workspaceQuestions struct {
	ID        string `json:"id"`
	Questions *bool  `json:"questions"`
}

var errNoQuestionsSetting = errors.New("this server does not support the questions setting; update the server with cloudfield server update")

var errNoBranchPrefixSetting = errors.New("this server does not support the branch prefix setting; update the server with cloudfield server update")

func workspaceByID(list []protocol.Workspace, id string) (protocol.Workspace, bool) {
	for _, ws := range list {
		if ws.ID == id {
			return ws, true
		}
	}
	return protocol.Workspace{}, false
}

// parseMessageOthers maps the flag's spellings to the wire value: "" is the
// permissive default on the wire, so "everyone" has to be spelled out by
// the user and an empty flag means "no change".
func parseMessageOthers(v string) (string, error) {
	switch v {
	case "", "everyone":
		return "", nil
	case "admins-only", domain.SteerOthersAdminsOnly:
		return domain.SteerOthersAdminsOnly, nil
	default:
		return "", fmt.Errorf("invalid --message-others %q: want everyone or admins-only", v)
	}
}

// describeMessageOthers spells a wire value out the way the flag takes it,
// with what it means in the same breath.
func describeMessageOthers(v string) string {
	if v == domain.SteerOthersAdminsOnly {
		return "admins-only (only a session's owner and admins may message, control or kill it)"
	}
	return "everyone (collaborators may message, control and kill each other's sessions)"
}

func printWorkspaceSettings(ws protocol.Workspace) {
	fmt.Printf("workspace %s %s\n", ws.ID, ws.Name)
	fmt.Printf("base branch     %s\n", ws.BaseBranch)
	fmt.Printf("message others  %s\n", describeMessageOthers(ws.SteerOthers))
	questions := "off (sessions ask by reporting needs-input, which ends their turn)"
	if ws.Questions {
		questions = "on (sessions ask with a default and keep working)"
	}
	fmt.Printf("questions       %s\n", questions)
	switch {
	case ws.BranchPrefix == nil:
	case *ws.BranchPrefix == "":
		fmt.Println("branch prefix   none (new sessions' branches are named <name>, with no prefix)")
	default:
		fmt.Printf("branch prefix   %s (new sessions' branches are named %s<name>)\n", *ws.BranchPrefix, *ws.BranchPrefix)
	}
}
