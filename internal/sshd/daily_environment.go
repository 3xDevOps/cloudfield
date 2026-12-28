package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	profilesvc "github.com/cloudfield-ai/cloudfield/internal/profile"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

func init() {
	registerMethod(protocol.MethodDailyEnvironmentCard, (*Server).dailyEnvironmentCard)
	registerMethod(protocol.MethodDailyEnvironment, (*Server).dailyEnvironment)
}

const environmentMethod = protocol.MethodDailyEnvironment

// personOnlyEnvironment are the actions on an agent's config files, config
// snapshots and definitions, which only a person takes.
var personOnlyEnvironment = []string{"config_write", "profile_push", "profile_rollback", "agent_register"}

// environmentChange is a daily.environment as its card shows it, with
// what its run writes: the recipe and the SHA-256 it replaces, the agent
// it installs, or the environment generation a stop or reset is for.
type environmentChange struct {
	p          protocol.DailyEnvironmentParams
	card       protocol.DailyCard
	what       string
	content    []byte
	revision   string
	agent      harness.Profile
	generation string
}

// decodeEnvironment decodes params as the card shows them, and refuses an
// action that only a person takes before anything else.
func decodeEnvironment(raw json.RawMessage) (protocol.DailyEnvironmentParams, *protocol.Error) {
	var action struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &action) == nil && slices.Contains(personOnlyEnvironment, action.Action) {
		return protocol.DailyEnvironmentParams{}, personOnly()
	}
	return decodeLaunchParams[protocol.DailyEnvironmentParams](raw)
}

func personOnly() *protocol.Error {
	return &protocol.Error{Code: protocol.CodeDenied, Message: environmentMethod +
		": only you change an agent's config files, config snapshots and definitions, even on a card. Change them in the dashboard or with cloudfield profile and cloudfield agent."}
}

func (s *Server) dailyEnvironmentCard(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := s.assistantCardRead(ctx, protocol.MethodDailyEnvironmentCard); perr != nil {
		return nil, perr
	}
	p, perr := decodeEnvironment(raw)
	if perr != nil {
		return nil, perr
	}
	// A card read again before approval keeps the time its recipe was
	// drafted as of, so the same recipe reads the same.
	p.Pin = ""
	switch {
	case p.Action != protocol.DailyEnvironmentDraftRecipe:
		p.DraftedAt = time.Time{}
	case p.DraftedAt.IsZero():
		now := time.Now
		if s.draftNow != nil {
			now = s.draftNow
		}
		p.DraftedAt = now().UTC().Truncate(time.Minute)
	}
	c, perr := s.readEnvironmentChange(ctx, member, p)
	if perr != nil {
		return nil, perr
	}
	p.Pin = protocol.DailyDigest(&c.card)
	params, err := json.Marshal(p)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: environmentMethod + ": " + err.Error()}
	}
	return protocol.DailyEnvironmentCardResult{Params: params, Card: c.card}, nil
}

// dailyEnvironment runs a change of the member's environment only from a
// card a person approved, and only while the card the server makes now is
// the card that was approved.
func (s *Server) dailyEnvironment(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if !fromAssistant(ctx) || !s.cfg.AssistantActions {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: environmentMethod + ": only the Assistant calls this, from a card you approve, while the server's assistant-actions option is on"}
	}
	if perr := s.cardCall(ctx, member, environmentMethod, raw); perr != nil {
		return nil, perr
	}
	p, perr := decodeEnvironment(raw)
	if perr != nil {
		return nil, perr
	}
	pin := p.Pin
	if pin == "" {
		return nil, invalidParams(environmentMethod + ": pin is required: a change runs only as the card " + protocol.MethodDailyEnvironmentCard + " writes shows it")
	}
	p.Pin = ""
	c, perr := s.readEnvironmentChange(ctx, member, p)
	if perr != nil {
		return nil, perr
	}
	if protocol.DailyDigest(&c.card) != pin {
		return nil, notRun(c.what)
	}
	return s.runEnvironmentChange(ctx, member, c)
}

func notRun(what string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("Not run: %s changed after this card was made.", what)}
}

// readEnvironmentChange reads what p changes, as member, and writes its
// card. A card that would show text the secret screen replaces is
// refused.
func (s *Server) readEnvironmentChange(ctx context.Context, member domain.MemberID, p protocol.DailyEnvironmentParams) (environmentChange, *protocol.Error) {
	c := environmentChange{p: p, what: "your environment", card: protocol.DailyCard{
		Target: protocol.DailyTarget{Kind: protocol.DailyTargetEnvironment, ID: string(member), Label: "Your environment"}}}
	if p.Action != protocol.DailyEnvironmentStop && p.Action != protocol.DailyEnvironmentReset {
		if perr := s.requireIn(ctx, member, permissions.Launch, "", environmentMethod); perr != nil {
			return c, perr
		}
	}
	var perr *protocol.Error
	switch p.Action {
	case protocol.DailyEnvironmentStop, protocol.DailyEnvironmentReset:
		perr = s.terminalCard(ctx, member, &c)
	case protocol.DailyEnvironmentDraftRecipe:
		perr = s.recipeCard(ctx, member, &c)
	case protocol.DailyEnvironmentAgentInstall:
		perr = s.agentInstallCard(ctx, member, &c)
	case protocol.DailyEnvironmentAgentRemove:
		perr = s.agentRemoveCard(ctx, member, &c)
	default:
		perr = invalidParams(fmt.Sprintf("%s: action %q: the actions are stop, reset, draft_recipe, agent_install and agent_remove", environmentMethod, p.Action))
	}
	if perr != nil {
		return c, perr
	}
	if c.card.Lines == nil {
		c.card.Lines = []protocol.DailyLine{}
	}
	c.card.Facts = append([]protocol.DailyFact{{Name: "member", Label: "Member", Value: string(member)}}, c.card.Facts...)
	return c, screenedCard(environmentMethod, &c.card)
}

func (s *Server) runEnvironmentChange(ctx context.Context, member domain.MemberID, c environmentChange) (any, *protocol.Error) {
	p := c.p
	switch p.Action {
	case protocol.DailyEnvironmentStop, protocol.DailyEnvironmentReset:
		run := s.cfg.Runs.StopTerminalOf
		if p.Action == protocol.DailyEnvironmentReset {
			run = s.cfg.Runs.ResetEnvironmentOf
		}
		err := run(ctx, member, c.generation)
		if errors.Is(err, scheduler.ErrEnvironmentChanged) {
			return nil, notRun(c.what)
		}
		if err != nil {
			return nil, rpcError(err)
		}
	case protocol.DailyEnvironmentDraftRecipe:
		var err error
		if c.revision == "" {
			err = s.cfg.Homes.HomeUpload(member, protocol.EnvRecipePath, c.content, false, 0o755)
		} else {
			_, err = s.cfg.Homes.HomeWrite(member, protocol.EnvRecipePath, c.content, c.revision)
		}
		if errors.Is(err, memberhome.ErrConfigConflict) {
			return nil, notRun(c.what)
		}
		if err != nil {
			return nil, configError(err)
		}
		return protocol.DailyEnvironmentResult{Revision: cardDigest(sha256Hex(c.content))}, nil
	case protocol.DailyEnvironmentAgentInstall, protocol.DailyEnvironmentAgentRemove:
		return s.runAgentChange(ctx, member, c)
	}
	return protocol.DailyEnvironmentResult{}, nil
}

func (s *Server) terminalCard(ctx context.Context, member domain.MemberID, c *environmentChange) *protocol.Error {
	status, err := s.cfg.Runs.TerminalStatus(ctx, member)
	if err != nil {
		return rpcError(err)
	}
	running := map[bool]string{true: "yes", false: "no"}[status.Running]
	c.generation = status.Generation
	container := protocol.DailyFact{Name: "container", Label: "Container", Value: cmp.Or(cardDigest(status.Container), "none")}
	generation := protocol.DailyFact{Name: "generation", Label: "Environment version", Value: status.Generation}
	if c.p.Action == protocol.DailyEnvironmentStop {
		if !status.Running {
			return invalidParams(environmentMethod + ": your environment is not running; there is nothing to stop")
		}
		tabs := cmp.Or(strings.Join(status.Tabs, ", "), "none")
		c.card.Title, c.card.Confirm = "Stop your environment", "Stop environment"
		if secretscreen.Text(tabs) != tabs {
			return cannotShow(environmentMethod)
		}
		c.card.Warning = "Stops the container and every terminal tab in it. Your home, saved image and unsaved changes stay."
		c.card.Facts = []protocol.DailyFact{{Name: "running", Label: "Running", Value: running}, {Name: "tabs", Label: "Terminal tabs", Value: tabs}, container, generation}
		return nil
	}
	if !status.Running && status.SavedImage == "" {
		return invalidParams(environmentMethod + ": your environment is not running and has no saved image; reset a stopped sandbox yourself with cloudfield env reset")
	}
	saved := cmp.Or(status.SavedImage, "none")
	c.card.Title, c.card.Confirm = "Reset your environment", "Reset environment"
	if secretscreen.Text(saved) != saved {
		return cannotShow(environmentMethod)
	}
	c.card.Lost = "deletes the sandbox, unsaved changes and your saved image."
	c.card.Facts = []protocol.DailyFact{{Name: "saved_image", Label: "Saved image", Value: saved}, {Name: "running", Label: "Running", Value: running}, container, generation}
	return nil
}

// recipeCard drafts the recipe in the member's running environment and
// shows it whole, or its diff against the recipe the home holds.
func (s *Server) recipeCard(ctx context.Context, member domain.MemberID, c *environmentChange) *protocol.Error {
	if s.cfg.Homes == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "persistent homes are not enabled"}
	}
	if perr := s.signInPaths(ctx, member, protocol.EnvRecipePath); perr != nil {
		return perr
	}
	draft, err := s.cfg.Runs.DraftRunningEnvironment(ctx, member, c.p.DraftedAt)
	if errors.Is(err, scheduler.ErrTerminalNotRunning) {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: environmentMethod + ": your environment is not running. Start it first, then ask again: drafting a recipe runs commands in it."}
	}
	if err != nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: environmentMethod + ": drafting the recipe failed; run `cfd env draft` to see why"}
	}
	c.what = "the drafted recipe"
	old, exists, perr := homeText(ctx, s.cfg.Homes, member, protocol.EnvRecipePath)
	if perr != nil {
		return perr
	}
	content := draft
	_, diff, perr := editedText(environmentMethod, protocol.EnvRecipePath, old, exists, &content, nil)
	if perr != nil {
		return perr
	}
	c.content, c.revision = []byte(draft), ""
	if exists {
		c.revision = sha256Hex([]byte(old))
	}
	c.card.Title, c.card.Confirm = "Draft your environment recipe", "Save recipe"
	c.card.Lines = []protocol.DailyLine{{Label: "File", Value: "~/" + protocol.EnvRecipePath}}
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyDiff, Label: "Recipe", Text: diff}
	c.card.Facts = []protocol.DailyFact{
		{Name: "recipe_sha256", Label: "SHA-256 of the drafted recipe", Value: cardDigest(sha256Hex([]byte(draft)))},
		{Name: "file_sha256", Label: "SHA-256 of ~/" + protocol.EnvRecipePath, Value: cmp.Or(cardDigest(c.revision), "no file")},
	}
	return nil
}

// homeText reads a text file of the member's home, or false for one that
// does not exist.
func homeText(ctx context.Context, homes *memberhome.Manager, member domain.MemberID, rel string) (string, bool, *protocol.Error) {
	read, err := homes.HomeRead(ctx, member, rel)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, memberhome.ErrConfigNotFound):
		return "", false, nil
	case err != nil:
		return "", false, configError(err)
	case read.Binary || read.Truncated:
		return "", false, cannotShow(environmentMethod)
	}
	return string(read.Content), true, nil
}

// signInPaths refuses any of rels, home-relative, that is or holds a place
// where the home or any agent keeps a sign-in, by its place or its name,
// before any is read: the
// home's own places, each server-wide definition's logins and each of
// member's definitions' credential paths.
func (s *Server) signInPaths(ctx context.Context, member domain.MemberID, rels ...string) *protocol.Error {
	if s.cfg.Homes == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "persistent homes are not enabled"}
	}
	places := s.cfg.Homes.SignInPlaces()
	rows, err := s.cfg.Store.ListHarnessDefinitions(ctx, member)
	if err != nil {
		return rpcError(err)
	}
	for _, row := range rows {
		var def harness.Definition
		if err = json.Unmarshal(row.Definition, &def); err != nil {
			return rpcError(fmt.Errorf("decode agent %q: %w", row.Name, err))
		}
		for _, c := range def.CredentialPaths {
			places = append(places, harness.HomeRelative(c))
		}
	}
	for _, rel := range rels {
		clean := path.Clean(rel)
		if memberhome.HomeLocked(clean) || profilesvc.DeniedBasename(clean, memberhome.ShippedDenyNames()) || secretscreen.CredentialFile(clean) ||
			slices.ContainsFunc(places, func(p string) bool {
				return p != "" && (p == "." || clean == p || strings.HasPrefix(clean, p+"/") || strings.HasPrefix(p, clean+"/"))
			}) {
			return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("%s is where a sign-in is kept. The Assistant cannot change it; edit it in the Environment terminal.", rel)}
		}
	}
	return nil
}
