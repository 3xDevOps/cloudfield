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

	"github.com/pmezard/go-difflib/difflib"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	profilesvc "github.com/3xDevOps/cloudfield/internal/profile"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodDailyEnvironmentCard, (*Server).dailyEnvironmentCard)
	registerMethod(protocol.MethodDailyEnvironment, (*Server).dailyEnvironment)
}

const environmentMethod = protocol.MethodDailyEnvironment

// environmentChange is a daily.environment as its card shows it, with
// what its run writes: a file's content and the SHA-256 it replaces, or
// the profile files, the live files they replace and the head snapshot.
type environmentChange struct {
	p        protocol.DailyEnvironmentParams
	card     protocol.DailyCard
	what     string
	content  []byte
	revision string
	agent    harness.Profile
	files    []profilesvc.File
	live     []protocol.DailyPinnedFile
	head     string
	target   domain.ProfileSnapshot
}

// decodeEnvironment decodes params as the card shows them; the fields a
// person's own profile.push takes for a file the scanner flags, or for
// content the server holds, are refused by name.
func decodeEnvironment(raw json.RawMessage) (protocol.DailyEnvironmentParams, *protocol.Error) {
	var person struct {
		AllowSecret json.RawMessage `json:"allow_secret"`
		Paths       json.RawMessage `json:"paths"`
		Blobs       json.RawMessage `json:"blobs"`
	}
	_ = json.Unmarshal(raw, &person)
	switch {
	case person.AllowSecret != nil:
		return protocol.DailyEnvironmentParams{}, &protocol.Error{Code: protocol.CodeDenied,
			Message: "The Assistant cannot mark a file as allowed to hold a secret. Push it yourself with `cloudfield profile push --allow-secret`."}
	case person.Paths != nil || person.Blobs != nil:
		return protocol.DailyEnvironmentParams{}, invalidParams(environmentMethod + ": profile_push takes files, each with its path and whole content; paths and blobs are not accepted from the Assistant")
	}
	return decodeLaunchParams[protocol.DailyEnvironmentParams](raw)
}

func (s *Server) dailyEnvironmentCard(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := s.assistantCardRead(ctx, protocol.MethodDailyEnvironmentCard); perr != nil {
		return nil, perr
	}
	p, perr := decodeEnvironment(raw)
	if perr != nil {
		return nil, perr
	}
	p.Pin = ""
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
	if p.Action != protocol.DailyEnvironmentStop && p.Action != protocol.DailyEnvironmentReset && p.Action != protocol.DailyEnvironmentAgentRegister {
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
	case protocol.DailyEnvironmentConfigWrite:
		perr = s.configCard(ctx, member, &c)
	case protocol.DailyEnvironmentProfilePush:
		perr = s.profilePushCard(ctx, member, &c)
	case protocol.DailyEnvironmentProfileRollback:
		perr = s.profileRollbackCard(ctx, member, &c)
	case protocol.DailyEnvironmentAgentInstall:
		perr = s.agentInstallCard(member, &c)
	case protocol.DailyEnvironmentAgentRemove:
		perr = s.agentRemoveCard(ctx, member, &c)
	case protocol.DailyEnvironmentAgentRegister:
		perr = s.agentRegisterCard(ctx, member, &c)
	default:
		perr = invalidParams(fmt.Sprintf("%s: action %q: the actions are stop, reset, draft_recipe, config_write, profile_push, profile_rollback, agent_install, agent_remove and agent_register. "+
			"The Assistant imports no config folders. Import it yourself, or ask for one file at a time.", environmentMethod, p.Action))
	}
	if perr != nil {
		return c, perr
	}
	c.card.Facts = append([]protocol.DailyFact{{Name: "member", Label: "Member", Value: string(member)}}, c.card.Facts...)
	return c, screenedCard(&c.card)
}

// screenedCard refuses a card that shows text the secret screen would
// replace, such as a token in a config file's diff.
func screenedCard(card *protocol.DailyCard) *protocol.Error {
	texts := []string{card.Title, card.Target.Label, card.Warning, card.Lost}
	for _, l := range card.Lines {
		texts = append(texts, l.Value)
	}
	if card.Body != nil {
		texts = append(texts, card.Body.Text)
		for _, row := range card.Body.Rows {
			texts = append(texts, row...)
		}
	}
	for _, text := range texts {
		if secretscreen.Text(text) != text {
			return &protocol.Error{Code: protocol.CodeDenied, Message: environmentMethod + ": the card would show text shaped like a secret, which a card never shows. Make this change yourself."}
		}
	}
	return nil
}

func (s *Server) runEnvironmentChange(ctx context.Context, member domain.MemberID, c environmentChange) (any, *protocol.Error) {
	p := c.p
	switch p.Action {
	case protocol.DailyEnvironmentStop:
		if err := s.cfg.Runs.StopTerminal(ctx, member); err != nil {
			return nil, rpcError(err)
		}
	case protocol.DailyEnvironmentReset:
		if err := s.cfg.Runs.ResetEnvironment(ctx, member); err != nil {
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
		return protocol.DailyEnvironmentResult{Revision: sha256Hex(c.content)}, nil
	case protocol.DailyEnvironmentConfigWrite:
		written, err := s.cfg.Config.Write(ctx, member, p.Agent, p.Path, string(c.content), c.revision)
		if errors.Is(err, memberhome.ErrConfigConflict) {
			return nil, notRun(c.what)
		}
		if err != nil {
			return nil, configError(err)
		}
		return protocol.DailyEnvironmentResult{Revision: written.Revision}, nil
	case protocol.DailyEnvironmentProfilePush, protocol.DailyEnvironmentProfileRollback:
		return s.runProfileChange(ctx, member, c)
	case protocol.DailyEnvironmentAgentInstall, protocol.DailyEnvironmentAgentRemove, protocol.DailyEnvironmentAgentRegister:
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
	if c.p.Action == protocol.DailyEnvironmentStop {
		if !status.Running {
			return invalidParams(environmentMethod + ": your environment is not running; there is nothing to stop")
		}
		tabs := cmp.Or(strings.Join(status.Tabs, ", "), "none")
		c.card.Title, c.card.Confirm = "Stop your environment", "Stop"
		c.card.Lines = []protocol.DailyLine{{Label: "Terminal tabs", Value: tabs}}
		c.card.Warning = "Stops the container and every terminal tab in it. Your home, saved image and unsaved changes stay."
		c.card.Facts = []protocol.DailyFact{{Name: "running", Label: "Running", Value: running}, {Name: "tabs", Label: "Terminal tabs", Value: tabs}}
		return nil
	}
	saved := cmp.Or(status.SavedImage, "none")
	c.card.Title, c.card.Confirm = "Reset your environment", "Reset"
	c.card.Lines = []protocol.DailyLine{{Label: "Saved image", Value: saved}, {Label: "Running", Value: running}}
	c.card.Lost = "Deletes the sandbox, unsaved changes and your saved image."
	c.card.Facts = []protocol.DailyFact{{Name: "saved_image", Label: "Saved image", Value: saved}, {Name: "running", Label: "Running", Value: running}}
	return nil
}

// recipeCard drafts the recipe in the member's running environment and
// shows it whole, or its diff against the recipe the home holds.
func (s *Server) recipeCard(ctx context.Context, member domain.MemberID, c *environmentChange) *protocol.Error {
	if s.cfg.Homes == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "persistent homes are not enabled"}
	}
	status, err := s.cfg.Runs.TerminalStatus(ctx, member)
	if err != nil {
		return rpcError(err)
	}
	if !status.Running {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: environmentMethod + ": your environment is not running. Start it first, then ask again: drafting a recipe runs commands in it."}
	}
	draft, err := s.cfg.Runs.DraftEnvironment(ctx, member)
	if err != nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: environmentMethod + ": drafting the recipe failed; run `cfd env draft` to see why"}
	}
	c.what = "the drafted recipe"
	old, exists, perr := homeText(ctx, s.cfg.Homes, member, protocol.EnvRecipePath)
	if perr != nil {
		return perr
	}
	content := draft
	_, diff, perr := editedFile(protocol.EnvRecipePath, old, exists, &content, nil)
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
		{Name: "recipe_sha256", Label: "SHA-256 of the drafted recipe", Value: sha256Hex([]byte(draft))},
		{Name: "file_sha256", Label: "SHA-256 of ~/" + protocol.EnvRecipePath, Value: cmp.Or(c.revision, "no file")},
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
		return "", false, invalidParams(fmt.Sprintf("~/%s is not a text file the Assistant can change; change it yourself", rel))
	}
	return string(read.Content), true, nil
}

// agentRoot is the home-relative config folder of the member's agent
// name, which must have one.
func (s *Server) agentRoot(ctx context.Context, member domain.MemberID, name string) (harness.Profile, string, *protocol.Error) {
	if name == "" {
		return harness.Profile{}, "", invalidParams(environmentMethod + ": agent is required")
	}
	def, err := s.profileDefinition(ctx, member, name)
	if errors.Is(err, store.ErrNotFound) {
		return harness.Profile{}, "", invalidParams(fmt.Sprintf("%s: you have no agent %q", environmentMethod, name))
	}
	if err != nil {
		return harness.Profile{}, "", rpcError(err)
	}
	if def.LocalRoot == "" {
		return harness.Profile{}, "", invalidParams(fmt.Sprintf("%s: agent %q has no config folder", environmentMethod, name))
	}
	return def, harness.HomeRelative(def.LocalRoot), nil
}

// keptPlace is a home-relative place where who keeps a sign-in, or with
// roots, its config folder.
type keptPlace struct{ rel, who string }

// keptPlaces are where the home and every agent keep a sign-in: the
// home's own places and each of member's definitions' credential paths,
// but except's. With roots, every agent's config folder too.
func (s *Server) keptPlaces(ctx context.Context, member domain.MemberID, except string, roots bool) ([]keptPlace, *protocol.Error) {
	if s.cfg.Homes == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "persistent homes are not enabled"}
	}
	var out []keptPlace
	for _, p := range s.cfg.Homes.SignInPlaces() {
		if p != "" {
			out = append(out, keptPlace{p, "your home"})
		}
	}
	rows, err := s.cfg.Store.ListHarnessDefinitions(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	for _, row := range rows {
		var def harness.Definition
		if row.Name == except {
			continue
		}
		if err = json.Unmarshal(row.Definition, &def); err != nil {
			return nil, rpcError(fmt.Errorf("decode agent %q: %w", row.Name, err))
		}
		for _, c := range def.CredentialPaths {
			out = append(out, keptPlace{harness.HomeRelative(c), row.Name})
		}
		if roots && def.ProfileRoot != "" {
			out = append(out, keptPlace{harness.HomeRelative(def.ProfileRoot), row.Name})
		}
	}
	if roots {
		for _, prof := range harness.Profiles() {
			if prof.LocalRoot != "" {
				out = append(out, keptPlace{harness.HomeRelative(prof.LocalRoot), prof.Label()})
			}
		}
	}
	return out, nil
}

// atOrBelow reports whether rel is place or below it.
func atOrBelow(rel, place string) bool {
	return place == "." || rel == place || strings.HasPrefix(rel, place+"/")
}

// signInPath refuses rel in an agent's config folder root when a sign-in
// is kept there, by its place or its name, whichever agent's. It reads
// nothing.
func signInPath(places []keptPlace, root, rel string) *protocol.Error {
	clean := path.Clean(rel)
	full := path.Join(root, clean)
	if memberhome.HomeLocked(full) || profilesvc.DeniedBasename(clean, memberhome.ShippedDenyNames()) || secretscreen.CredentialFile(clean) ||
		slices.ContainsFunc(places, func(p keptPlace) bool { return atOrBelow(full, p.rel) }) {
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("%s is where a sign-in is kept. The Assistant cannot change it; edit it in the Environment terminal.", rel)}
	}
	return nil
}

// signInPaths refuses any of rels in agent's config folder root that is
// where a sign-in is kept, before any of them is read.
func (s *Server) signInPaths(ctx context.Context, member domain.MemberID, root string, rels ...string) *protocol.Error {
	places, perr := s.keptPlaces(ctx, member, "", false)
	if perr != nil {
		return perr
	}
	for _, rel := range rels {
		if perr = signInPath(places, root, rel); perr != nil {
			return perr
		}
	}
	return nil
}

// configText reads a text file of agent's config folder, or false for one
// that does not exist.
func (s *Server) configText(ctx context.Context, member domain.MemberID, agent, rel string) (string, bool, *protocol.Error) {
	if s.cfg.Config == nil {
		return "", false, configUnavailable()
	}
	read, err := s.cfg.Config.Read(ctx, member, agent, rel)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, memberhome.ErrConfigNotFound):
		return "", false, nil
	case err != nil:
		return "", false, configError(err)
	case read.Binary || read.Truncated:
		return "", false, invalidParams("The Assistant writes text files only; change this file yourself.")
	}
	return read.Content, true, nil
}

func (s *Server) configCard(ctx context.Context, member domain.MemberID, c *environmentChange) *protocol.Error {
	p := c.p
	if p.Path == "" {
		return invalidParams(environmentMethod + ": config_write takes agent and path")
	}
	def, root, perr := s.agentRoot(ctx, member, p.Agent)
	if perr != nil {
		return perr
	}
	if perr = s.signInPaths(ctx, member, root, p.Path); perr != nil {
		return perr
	}
	old, exists, perr := s.configText(ctx, member, p.Agent, p.Path)
	if perr != nil {
		return perr
	}
	if exists && p.Content != nil {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s: %s exists; send edits to change it", environmentMethod, p.Path)}
	}
	next, diff, perr := editedFile(p.Path, old, exists, p.Content, p.Edits)
	if perr != nil {
		return perr
	}
	c.what = p.Agent + " config"
	c.content = []byte(next)
	if exists {
		c.revision = sha256Hex([]byte(old))
	}
	c.card.Target.Label = def.Label()
	c.card.Title, c.card.Confirm = titled("Edit "+p.Agent+" config", p.Path, "a file"), "Save edit"
	if !exists {
		c.card.Confirm = "Create file"
	}
	c.card.Lines = []protocol.DailyLine{{Label: "File", Value: "~/" + path.Join(root, p.Path)}}
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyDiff, Label: "Diff", Text: diff}
	if diff == "" {
		c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Content", Text: "An empty file."}
	}
	c.card.Facts = fileFacts([]protocol.DailyPinnedFile{pinFile(p.Path, []byte(old), exists)})
	return nil
}

// editedFile applies content, for a new file, or edits, each old text
// found exactly once, to old and returns the unified diff a card shows,
// within the limits of a checkout edit.
func editedFile(name, old string, exists bool, content *string, edits []protocol.DailyEdit) (next, diff string, perr *protocol.Error) {
	switch {
	case content != nil && len(edits) > 0, content == nil && len(edits) == 0:
		return "", "", invalidParams(environmentMethod + ": a write takes edits for an existing file or content for a new one")
	case !exists && content == nil:
		return "", "", &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: %s does not exist; send content to create it", environmentMethod, name)}
	}
	next = old
	if content != nil {
		next = *content
	}
	for i, e := range edits {
		switch {
		case e.Old == "":
			return "", "", invalidParams(fmt.Sprintf("%s: edit %d has no old text; name the text it replaces", environmentMethod, i+1))
		case strings.Count(next, e.Old) != 1:
			return "", "", invalidParams(fmt.Sprintf("%s: edit %d: its old text is not found exactly once in %s; send the text it replaces as the file holds it, with enough of it to be found once", environmentMethod, i+1, name))
		}
		next = strings.Replace(next, e.Old, e.New, 1)
	}
	switch {
	case !textFile([]byte(next)):
		return "", "", invalidParams("The Assistant writes text files only; change this file yourself.")
	case strings.Contains(next, "\r"):
		return "", "", invalidParams("The Assistant edits files with LF line endings only; make this edit yourself.")
	case len(next) > protocol.DailyEditMaxFileBytes:
		return "", "", invalidParams("The file would be over 1 MiB; the Assistant edits files up to 1 MiB.")
	}
	from := "a/" + name
	if !exists {
		from = "/dev/null"
	}
	diff, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{A: diffLines(old), B: diffLines(next), FromFile: from, ToFile: "b/" + name, Context: 3})
	if err != nil {
		return "", "", &protocol.Error{Code: protocol.CodeInternal, Message: environmentMethod + ": diff " + name + ": " + err.Error()}
	}
	switch {
	case diff == "" && !exists:
	case diff == "":
		return "", "", invalidParams(fmt.Sprintf("%s: the change leaves %s as it is", environmentMethod, name))
	case len(diff) > protocol.DailyEditMaxDiffBytes, strings.Count(diff, "\n") > protocol.DailyEditMaxDiffLines:
		return "", "", invalidParams("The change is over 32 KiB or 600 lines; a card shows at most that. Make this change yourself.")
	}
	return next, diff, nil
}

// shippedProfile is name's shipped profile, which a config snapshot
// needs.
func shippedProfile(name string) (harness.Profile, *protocol.Error) {
	prof, ok := harness.Lookup(name)
	if !ok || prof.LocalRoot == "" {
		return harness.Profile{}, invalidParams(fmt.Sprintf("%s: agent %q has no config snapshots; only a shipped agent's config is pushed", environmentMethod, name))
	}
	return prof, nil
}

func (s *Server) profileHead(ctx context.Context, member domain.MemberID, agent string) (string, *protocol.Error) {
	head, err := s.cfg.Profiles.Latest(ctx, string(member), agent)
	if errors.Is(err, profilesvc.ErrNotFound) || errors.Is(err, store.ErrNotFound) {
		return "none", nil
	}
	if err != nil {
		return "", profileError(err)
	}
	return string(head.ID), nil
}

func (s *Server) profilePushCard(ctx context.Context, member domain.MemberID, c *environmentChange) *protocol.Error {
	p := c.p
	if s.cfg.Profiles == nil || s.cfg.Homes == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "profile service not configured"}
	}
	prof, perr := shippedProfile(p.Agent)
	if perr != nil {
		return perr
	}
	total := 0
	for _, f := range p.Files {
		total += len(f.Content)
	}
	if len(p.Files) == 0 || len(p.Files) > protocol.DailyProfilePushMaxFiles || total > protocol.DailyProfilePushMaxBytes {
		return invalidParams("A config push from the Assistant is 1 to 10 files and at most 64 KiB.")
	}
	root := harness.HomeRelative(prof.LocalRoot)
	names := make([]string, len(p.Files))
	for i, f := range p.Files {
		names[i] = f.Path
	}
	if perr = s.signInPaths(ctx, member, root, names...); perr != nil {
		return perr
	}
	var diffs strings.Builder
	for _, f := range p.Files {
		if slices.ContainsFunc(c.files, func(g profilesvc.File) bool { return g.Path == f.Path }) {
			return invalidParams(fmt.Sprintf("%s: %s is listed twice", environmentMethod, f.Path))
		}
		old, exists, rerr := s.configText(ctx, member, p.Agent, f.Path)
		if rerr != nil {
			return rerr
		}
		content := f.Content
		_, diff, derr := editedFile(f.Path, old, exists, &content, nil)
		if derr != nil {
			return derr
		}
		diffs.WriteString(diff)
		c.live = append(c.live, pinFile(f.Path, []byte(old), exists))
		c.files = append(c.files, profilesvc.File{Path: f.Path, Content: []byte(f.Content)})
	}
	if err := profilesvc.ScanFiles(c.files, nil); err != nil {
		return profileError(err)
	}
	head, perr := s.profileHead(ctx, member, p.Agent)
	if perr != nil {
		return perr
	}
	c.agent, c.head, c.what = prof, head, p.Agent+" config"
	c.card.Target.Label = prof.Label()
	c.card.Title, c.card.Confirm = "Push "+p.Agent+" config", "Push config"
	c.card.Lines = []protocol.DailyLine{{Label: "Folder", Value: "~/" + root}}
	c.card.Warning = "The new config snapshot holds only these files. Other files in the folder stay as they are."
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyDiff, Label: "Diff", Text: diffs.String()}
	c.card.Facts = append([]protocol.DailyFact{{Name: "head", Label: "Config snapshot", Value: head}}, fileFacts(c.live)...)
	return nil
}

func (s *Server) profileRollbackCard(ctx context.Context, member domain.MemberID, c *environmentChange) *protocol.Error {
	p := c.p
	if s.cfg.Profiles == nil || s.cfg.Homes == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "profile service not configured"}
	}
	prof, perr := shippedProfile(p.Agent)
	if perr != nil {
		return perr
	}
	if p.SnapshotID == "" {
		return invalidParams(environmentMethod + ": profile_rollback takes agent and snapshot_id")
	}
	target, files, err := s.cfg.Profiles.Get(ctx, domain.ProfileSnapshotID(p.SnapshotID))
	if err != nil {
		return profileError(err)
	}
	if target.MemberID != member || target.Harness != p.Agent {
		return profileError(fmt.Errorf("%w: snapshot does not belong to this member and harness", profilesvc.ErrDenied))
	}
	head, perr := s.profileHead(ctx, member, p.Agent)
	if perr != nil {
		return perr
	}
	if head == string(target.ID) {
		return invalidParams(fmt.Sprintf("%s: snapshot %s is already the current %s config", environmentMethod, target.ID, p.Agent))
	}
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Path
	}
	if perr = s.signInPaths(ctx, member, harness.HomeRelative(prof.LocalRoot), names...); perr != nil {
		return perr
	}
	rows := [][]string{{"Path", "Change", "Size"}}
	for _, f := range files {
		old, exists, rerr := s.configText(ctx, member, p.Agent, f.Path)
		if rerr != nil {
			return rerr
		}
		c.live = append(c.live, pinFile(f.Path, []byte(old), exists))
		switch {
		case !exists:
			rows = append(rows, []string{f.Path, "created", fmt.Sprintf("%d bytes", len(f.Content))})
		case old != string(f.Content):
			rows = append(rows, []string{f.Path, "replaced", fmt.Sprintf("%d bytes", len(f.Content))})
		}
	}
	c.agent, c.head, c.target, c.what = prof, head, target, p.Agent+" config"
	c.card.Target.Label = prof.Label()
	c.card.Title, c.card.Confirm = "Roll back "+p.Agent+" config", "Roll back"
	c.card.Lines = []protocol.DailyLine{{Label: "Snapshot", Value: fmt.Sprintf("%s, saved %s", target.ID, target.CreatedAt.UTC().Format("2006-01-02 15:04 UTC"))}}
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Files that change", Rows: rows}
	if len(rows) == 1 {
		c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Files that change", Text: "None: the folder already holds this snapshot's files."}
	}
	c.card.Facts = append([]protocol.DailyFact{{Name: "head", Label: "Config snapshot", Value: head}}, fileFacts(c.live)...)
	return nil
}

// runProfileChange pushes or rolls back an agent's config under the lock
// profile.push holds, while the head snapshot and every live file the
// card listed are as it showed them.
func (s *Server) runProfileChange(ctx context.Context, member domain.MemberID, c environmentChange) (any, *protocol.Error) {
	unlock, err := s.lockProfileRoot(ctx, member, c.p.Agent)
	if err != nil {
		return nil, profileError(err)
	}
	defer unlock()
	head, perr := s.profileHead(ctx, member, c.p.Agent)
	if perr != nil {
		return nil, perr
	}
	if head != c.head {
		return nil, notRun(c.what)
	}
	root, err := s.cfg.Homes.OpenConfigRoot(member, c.agent.LocalRoot, false)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, profileError(err)
	}
	if root != nil {
		defer func() { _ = root.Close() }()
	}
	for i, f := range c.live {
		now := pinFile(f.Path, nil, false)
		mode := uint32(0o644)
		if root != nil {
			content, rerr := root.ReadFile(f.Path)
			if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
				return nil, profileError(rerr)
			}
			if rerr == nil {
				now = pinFile(f.Path, content, true)
				if info, serr := root.Stat(f.Path); serr == nil {
					mode = uint32(info.Mode().Perm())
				}
			}
		}
		if now != f {
			return nil, notRun(c.what)
		}
		if c.p.Action == protocol.DailyEnvironmentProfilePush {
			c.files[i].Mode = mode
		}
	}
	snap := c.target
	if c.p.Action == protocol.DailyEnvironmentProfilePush {
		if snap, err = s.cfg.Profiles.Stage(ctx, string(member), c.p.Agent, c.files); err != nil {
			return nil, profileError(err)
		}
	}
	if err = s.materializeProfile(ctx, member, c.p.Agent, snap); err != nil {
		return nil, profileError(fmt.Errorf("profile: materialization failed; profile head unchanged and destination may be partially applied: %w", err))
	}
	if err = s.cfg.Profiles.Publish(ctx, snap); err != nil {
		return nil, profileError(fmt.Errorf("profile: materialized profile but could not publish head: %w", err))
	}
	return protocol.DailyEnvironmentResult{SnapshotID: string(snap.ID)}, nil
}
