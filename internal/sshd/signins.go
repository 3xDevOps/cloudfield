package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/linear/api"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/portable"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/signinfile"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodMemberSignInsExport, permissions.Launch, nil, (*Server).memberSignInsExport)
}

// signInFileLimit bounds each login file read for an export; a real one is
// a few KiB.
const signInFileLimit = 128 << 10

// signInsNeverIncluded is what no sign-ins file holds.
var signInsNeverIncluded = []string{"workspace secrets", "the server's keys"}

// signInAgain is the reason for a sign-in an export leaves out because no
// list of its fields exists.
const signInAgain = "no list of its fields exists yet; sign in again on the other server"

// memberSignInsExport builds the caller's sign-ins file in memory,
// encrypted with their passphrase, and returns it; nothing is written on
// the server. The member hears of every file made on each of their devices
// and in Slack before it is returned, and in the assistant panel when the
// Assistant is on for them.
func (s *Server) memberSignInsExport(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodMemberSignInsExport
	if !signInsInPerson(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": only you export your sign-ins, with the cloudfield CLI or the dashboard; no connector, app or assistant can"}
	}
	p, perr := decodeParams[protocol.MemberSignInsExportParams](raw)
	if perr != nil {
		return nil, perr
	}
	if !p.DryRun && utf8.RuneCountInString(p.Passphrase) < signinfile.MinPassphrase {
		return nil, invalidParams(fmt.Sprintf("%s: the passphrase needs at least %d characters", method, signinfile.MinPassphrase))
	}
	if s.cfg.Homes == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": this server keeps no member homes"}
	}
	payload, out, err := s.readSignIns(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	if p.DryRun {
		return out, nil
	}
	if p.Inventory != out.Inventory {
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: method + ": your sign-ins changed since the list; run the export again"}
	}
	s.sealWaiting.Add(1)
	select {
	case s.sealing <- struct{}{}:
		s.sealWaiting.Add(-1)
	case <-ctx.Done():
		s.sealWaiting.Add(-1)
		return nil, rpcError(fmt.Errorf("%s: waiting for another sign-ins file to be encrypted: %w", method, ctx.Err()))
	}
	sealed, err := signinfile.Seal(payload, p.Passphrase)
	<-s.sealing
	if err != nil {
		return nil, rpcError(err)
	}
	slackErr, panelErr, err := s.tellSignInsExported(ctx, member)
	if err != nil {
		return nil, rpcError(fmt.Errorf("%s: no file was returned, since telling you of it failed: %w", method, err))
	}
	if slackErr != nil {
		out.SlackError = slackErr.Error()
	}
	if panelErr != nil {
		out.PanelError = panelErr.Error()
	}
	sum := sha256.Sum256(sealed)
	out.Content, out.Size, out.SHA256 = sealed, len(sealed), hex.EncodeToString(sum[:])
	if err = s.auditSignIns(ctx, member, method, out.SHA256); err != nil {
		return nil, rpcError(fmt.Errorf("%s: no file was returned, since its audit entry could not be written: %w", method, err))
	}
	return out, nil
}

// signInsInPerson reports whether the call behind ctx is the member's own,
// from the cloudfield CLI or the dashboard: no connector, no app relaying
// for them and no assistant.
func signInsInPerson(ctx context.Context) bool {
	id, ok := ctx.Value(connIdentityKey{}).(connIdentity)
	return (!ok || id.connector == "") && domain.ViaFrom(ctx) == "" && !fromAssistant(ctx)
}

// auditSignIns writes the security entry of a sign-ins file exported or
// imported by method, before the file is returned or its sign-ins
// written; auditCall, which only logs a failed write, then records no
// second one.
func (s *Server) auditSignIns(ctx context.Context, member domain.MemberID, method, digest string) error {
	as, ok := s.cfg.Store.(store.AuditStore)
	if !ok {
		return errors.New("this server's store keeps no audit history")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	via, connector, client := auditVia(ctx)
	if via == ViaCLI {
		client = clientRelease(ctx)
	}
	return as.AddAudit(ctx, &store.AuditEntry{At: time.Now(), Member: member, Via: via, ConnectorID: connector, Client: client,
		Method: method, Target: digest, Security: true})
}

// fieldNames names the fields a sign-in carries, with the keys of each
// that is an object, sorted.
func fieldNames(fields map[string]json.RawMessage) []string {
	var names []string
	for name, raw := range fields {
		names = append(names, name)
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) == nil {
			for key := range maps.Keys(object) {
				names = append(names, name+"."+key)
			}
		}
	}
	slices.Sort(names)
	return names
}

// readSignIns reads member's sign-ins from their login places: the named
// fields of each, what the server recorded of its account, and what is
// left out and why, with the digest of what it lists.
func (s *Server) readSignIns(ctx context.Context, member domain.MemberID) (payload signinfile.Payload, out protocol.MemberSignInsExportResult, err error) {
	payload = signinfile.Payload{Format: signinfile.Format, ExportedAt: time.Now().UTC(), SignIns: []signinfile.SignIn{}}
	out = protocol.MemberSignInsExportResult{SignIns: []protocol.MemberSignIn{}, LeftOut: []portable.LeftOut{}, NeverIncluded: signInsNeverIncluded}
	add := func(in signinfile.SignIn, kind, account string, moves bool, dropped int) {
		payload.SignIns = append(payload.SignIns, in)
		login := in.Slot
		if in.Agent == signinfile.GitHub {
			login = in.Account.User
		}
		out.SignIns = append(out.SignIns, protocol.MemberSignIn{Agent: in.Agent, Login: login, Kind: kind, Account: account, Moves: moves, Dropped: dropped})
	}
	leave := func(item, reason string) {
		out.LeftOut = append(out.LeftOut, portable.LeftOut{Item: item, Reason: reason})
	}
	inventory := sha256.New()
	defer func() { out.Inventory = hex.EncodeToString(inventory.Sum(nil)) }()
	addListed := add
	add = func(in signinfile.SignIn, kind, account string, moves bool, dropped int) {
		addListed(in, kind, account, moves, dropped)
		listed := out.SignIns[len(out.SignIns)-1]
		// The accounts, never a token: a refresh does not change the list.
		var tokens struct {
			AccountID string `json:"account_id"`
		}
		_ = json.Unmarshal(in.Fields["tokens"], &tokens)
		line, _ := json.Marshal([]any{listed.Agent, in.Slot, listed.Login, kind, account, in.Account, tokens.AccountID, fieldNames(in.Fields)})
		inventory.Write(append(line, '\n'))
	}
	homes := s.cfg.Homes
	home := func(rel string) ([]byte, bool) {
		data, err := homes.ReadExistingCredential(member, rel, signInFileLimit)
		if err != nil {
			leave("~/"+rel, err.Error())
			return nil, false
		}
		return data, len(data) > 0
	}
	named := func(item string, data []byte, allow map[string][]string) (map[string]json.RawMessage, []string, bool) {
		fields, dropped, err := signinfile.Keep(data, allow)
		if err != nil {
			leave(item, "it does not parse as JSON; sign in again on the other server")
			return nil, nil, false
		}
		return fields, dropped, true
	}

	if data, ok := home(signinfile.ClaudeFile); ok {
		if fields, dropped, ok := named("~/"+signinfile.ClaudeFile, data, signinfile.Fields[signinfile.ClaudeFile]); ok && claudeSubscription(fields) {
			// The account is what Claude Code cached; one it cannot read is
			// unknown, which the output shows as no account.
			identity, _ := homes.DefaultIdentity(member, signinfile.Claude)
			account := claudeAccount(identity)
			account.Plan = claudePlan(fields)
			add(signinfile.SignIn{Agent: signinfile.Claude, Slot: signinfile.DefaultSlot, Account: account, Fields: fields},
				memberhome.LoginSubscription, accountText(account), true, len(dropped))
		}
	}
	switch console, err := homes.OwnerLogin(member, signinfile.Claude); {
	case err != nil:
		leave("Claude Code Console sign-in", err.Error())
	case console != nil:
		leave("Claude Code Console sign-in", signInAgain)
	}
	if err := s.readAddedSignIns(ctx, member, add, leave, named); err != nil {
		return signinfile.Payload{}, protocol.MemberSignInsExportResult{}, err
	}
	if data, ok := home(signinfile.CodexFile); ok {
		fields, kind, moves, dropped, why := codexSignIn(data)
		switch {
		case why != "":
			leave("~/"+signinfile.CodexFile, why)
		case kind != "":
			add(signinfile.SignIn{Agent: signinfile.Codex, Slot: signinfile.DefaultSlot, Fields: fields}, kind, "", moves, len(dropped))
		}
	}
	if data, ok := home(signinfile.GitHubFile); ok {
		fields, dropped, err := signinfile.GitHubFields(data)
		switch {
		case err != nil:
			leave("~/"+signinfile.GitHubFile, err.Error()+"; sign in again on the other server")
		case fields != nil:
			var user string
			_ = json.Unmarshal(fields["user"], &user)
			add(signinfile.SignIn{Agent: signinfile.GitHub, Slot: signinfile.DefaultSlot, Account: signinfile.Account{User: user}, Fields: fields},
				"gh token", "", false, len(dropped))
		}
	}
	if svc := s.cfg.Services.Linear; svc != nil {
		key, err := svc.Key(member)
		switch {
		case errors.Is(err, api.ErrNotConnected):
		case err != nil:
			leave("Linear API key", err.Error())
		default:
			raw, err := json.Marshal(key)
			if err != nil {
				return signinfile.Payload{}, protocol.MemberSignInsExportResult{}, err
			}
			add(signinfile.SignIn{Agent: signinfile.Linear, Slot: signinfile.DefaultSlot, Fields: map[string]json.RawMessage{"api_key": raw}}, "API key", "", false, 0)
		}
	}
	if err := s.leaveMemberAgents(ctx, member, leave); err != nil {
		return signinfile.Payload{}, protocol.MemberSignInsExportResult{}, err
	}
	for _, profile := range harness.Profiles() {
		if profile.Name == signinfile.Claude || profile.Name == signinfile.Codex {
			continue
		}
		paths, err := profile.LoginPaths()
		if err != nil || len(paths) == 0 {
			continue
		}
		found, err := homes.LoginPresent(member, paths)
		if err != nil {
			leave(profile.Name, err.Error())
		} else if found {
			leave(profile.Name, signInAgain)
		}
	}
	leave("your assistant's sign-in, if any", "sign in again on Assistant on the other server")
	leave("your commit signing key", "cloudfield github connect makes a new one there")
	return payload, out, nil
}

// leaveMemberAgents leaves out, by name, each agent member added with
// login files; their directories are not read.
func (s *Server) leaveMemberAgents(ctx context.Context, member domain.MemberID, leave func(item, reason string)) error {
	rows, err := s.cfg.Store.ListHarnessDefinitions(ctx, member)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if _, shipped := harness.Lookup(row.Name); shipped {
			continue
		}
		var def harness.Definition
		if err := json.Unmarshal(row.Definition, &def); err != nil {
			return fmt.Errorf("decode harness %q definition: %w", row.Name, err)
		}
		if len(def.CredentialPaths) > 0 {
			leave(row.Name, "an agent you added, whose login is never exported; sign in again on the other server")
		}
	}
	return nil
}

// readAddedSignIns adds each of member's added Claude Code logins that
// holds a subscription sign-in, by its name; a Console one is left out.
func (s *Server) readAddedSignIns(ctx context.Context, member domain.MemberID, add func(signinfile.SignIn, string, string, bool, int),
	leave func(item, reason string), named func(string, []byte, map[string][]string) (map[string]json.RawMessage, []string, bool),
) error {
	if s.cfg.Logins == nil {
		return nil
	}
	logins, err := s.cfg.Store.ListAgentLogins(ctx, member, signinfile.Claude)
	if err != nil {
		return err
	}
	for _, l := range logins {
		if !l.ID.Added() {
			continue
		}
		item := fmt.Sprintf("Claude Code login %q", l.Name)
		identity, err := s.cfg.Logins.Identity(member, signinfile.Claude, l.ID)
		if err != nil {
			leave(item, err.Error())
			continue
		}
		if identity.Kind == memberhome.LoginConsole {
			leave(item, "a Console sign-in: "+signInAgain)
			continue
		}
		data, err := s.cfg.Logins.ReadCredential(member, signinfile.Claude, l.ID, signInFileLimit)
		if err != nil {
			leave(item, err.Error())
			continue
		}
		var fields map[string]json.RawMessage
		var dropped []string
		if len(data) > 0 {
			var ok bool
			if fields, dropped, ok = named(item, data, signinfile.Fields[signinfile.ClaudeFile]); !ok {
				continue
			}
		}
		if !claudeSubscription(fields) {
			leave(item, "it holds no subscription sign-in")
			continue
		}
		account := claudeAccount(identity)
		account.Plan = claudePlan(fields)
		add(signinfile.SignIn{Agent: signinfile.Claude, Slot: l.Name, Account: account, Fields: fields},
			memberhome.LoginSubscription, accountText(account), true, len(dropped))
	}
	return nil
}

// claudeSubscription reports whether fields hold a subscription sign-in, as
// memberhome reads one: an access or a refresh token.
func claudeSubscription(fields map[string]json.RawMessage) bool {
	var oauth struct {
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
	}
	_ = json.Unmarshal(fields["claudeAiOauth"], &oauth)
	return strings.TrimSpace(oauth.AccessToken) != "" || strings.TrimSpace(oauth.RefreshToken) != ""
}

// codexModes names each Codex login a sign-ins file does not carry; the
// file's own text for any other mode is never shown.
var codexModes = map[string]string{
	"personalAccessToken": "a personal access token",
	"bedrockApiKey":       "a Bedrock API key",
	"bedrockAccessKeys":   "Bedrock access keys",
	"chatgptAuthTokens":   "ChatGPT tokens from another app",
	"headers":             "request headers",
	"agentIdentity":       "an agent identity",
}

// codexSignIn reads Codex's auth.json data as Codex picks its login, and
// keeps that login's fields alone: an API key, a copy, or a ChatGPT
// sign-in, which moves. A login of another mode is left out, why says
// why, and none of its values is kept. Kind is empty when the login Codex
// uses has no key or token.
func codexSignIn(data []byte) (fields map[string]json.RawMessage, kind string, moves bool, dropped []string, why string) {
	const again = "; sign in again on the other server"
	mode, err := signinfile.CodexMode(data)
	switch {
	case errors.Is(err, signinfile.ErrNotObject):
		return nil, "", false, nil, "it does not parse as JSON" + again
	case err != nil:
		return nil, "", false, nil, err.Error() + again
	case mode != signinfile.CodexAPIKey && mode != signinfile.CodexChatGPT:
		label, known := codexModes[mode]
		if !known {
			label = "an unrecognized auth_mode"
		}
		return nil, "", false, nil, "Codex signs in here with " + label + ", which a sign-ins file does not carry" + again
	}
	fields, dropped, err = signinfile.Keep(data, signinfile.CodexFields(mode))
	if err != nil {
		return nil, "", false, nil, "it does not parse as JSON" + again
	}
	if kind = signinfile.CodexKind(fields); kind == "" {
		return nil, "", false, nil, ""
	}
	return fields, kind, mode == signinfile.CodexChatGPT, dropped, ""
}

// claudePlan is the subscription type of fields, which Keep left with only
// the exact field names.
func claudePlan(fields map[string]json.RawMessage) string {
	var oauth struct {
		SubscriptionType string `json:"subscriptionType"`
	}
	_ = json.Unmarshal(fields["claudeAiOauth"], &oauth)
	return oauth.SubscriptionType
}

func claudeAccount(id memberhome.LoginIdentity) signinfile.Account {
	return signinfile.Account{Plan: id.Plan, Email: id.Email, OrganizationID: id.OrganizationID, OrganizationName: id.OrganizationName}
}

// accountText is an account as a person reads it: plan, email and
// organisation, those recorded.
func accountText(a signinfile.Account) string {
	var parts []string
	for _, s := range []string{a.Plan, a.Email, a.OrganizationName} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ", ")
}

// tellSignInsExported tells member, on each of their devices and in Slack
// when linked, that their sign-ins were exported, when and how, and in the
// assistant panel when the Assistant is on for them. err is a failure to
// reach their devices from the server's own store, which holds the export
// back; slackErr and panelErr are Slack's and the panel's, which do not. A
// server without the push service, and so without Slack, tells no device.
func (s *Server) tellSignInsExported(ctx context.Context, member domain.MemberID) (slackErr, panelErr, err error) {
	return s.tellSignIns(ctx, member, push.Notice{
		Title: "Your sign-ins were exported",
		Body: fmt.Sprintf("At %s from %s. Not you? Revoke the API keys and GitHub token at their providers and sign out of the agents; signing in again does not end a copied key.",
			time.Now().UTC().Format("2006-01-02 15:04 UTC"), s.callerText(ctx)),
	})
}

// tellSignIns tells member n on their devices and in Slack, then in the
// assistant panel as a notice with no session. The panel is tried only for
// a member with a stored assistant session who has the assistant on; no
// failure of it is returned as err.
func (s *Server) tellSignIns(ctx context.Context, member domain.MemberID, n push.Notice) (slackErr, panelErr, err error) {
	if svc := s.cfg.Services.Push; svc != nil {
		if slackErr, err = svc.Inform(ctx, member, "sign-ins", n); err != nil {
			return nil, nil, err
		}
	}
	return slackErr, s.tellAssistantPanel(ctx, member, n), nil
}

func (s *Server) tellAssistantPanel(ctx context.Context, member domain.MemberID, n push.Notice) error {
	if _, err := s.cfg.Store.GetAssistantSession(ctx, member); errors.Is(err, store.ErrNotFound) {
		return nil
	} else if err != nil {
		return fmt.Errorf("look up the assistant conversation: %w", err)
	}
	if st, err := s.cfg.Store.AssistantSettings(ctx, member); err != nil {
		return fmt.Errorf("read whether the assistant is on: %w", err)
	} else if st.Off {
		return nil
	}
	if _, err := s.cfg.Bus.Publish(ctx, events.Event{WorkspaceID: events.ServerScope, ActorID: member,
		Payload: events.AssistantNoticePayload{MemberID: member, Kind: events.AssistantNoticeNeedsAttention, Title: n.Title, Body: n.Body}}); err != nil {
		return fmt.Errorf("publish the assistant panel notice: %w", err)
	}
	return nil
}

// callerText is how the call behind ctx came, as a person reads it: the
// dashboard, or a cloudfield client and the release it gives.
func (s *Server) callerText(ctx context.Context) string {
	via, _, _ := auditVia(ctx)
	if via != ViaCLI {
		return "the dashboard this server hosts"
	}
	if release := clientRelease(ctx); release != "" {
		return "a cloudfield client at release " + release
	}
	return "a cloudfield client"
}

// clientRelease is the release a cloudfield client gives for itself, when
// that is a release tag of at most 40 bytes, and "" otherwise.
func clientRelease(ctx context.Context) string {
	if id, ok := ctx.Value(connIdentityKey{}).(connIdentity); ok && !id.legacyClient && len(id.client.Version) <= 40 && selfupdate.ValidTag(id.client.Version) {
		return id.client.Version
	}
	return ""
}
