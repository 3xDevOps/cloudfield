package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/linear/api"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/portable"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/signinfile"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodMemberSignInsExport, permissions.Launch, nil, (*Server).memberSignInsExport)
}

// signInFileLimit bounds each login file read for an export; a real one is
// a few KiB.
const signInFileLimit = 128 << 10

// signInsNeverIncluded is what no sign-ins file holds.
var signInsNeverIncluded = []string{"accounts teammates share with you", "workspace secrets", "the server's keys"}

// signInAgain is the reason for a sign-in an export leaves out because no
// list of its fields exists.
const signInAgain = "no list of its fields exists yet; sign in again on the other server"

// memberSignInsExport builds the caller's sign-ins file in memory,
// encrypted with their passphrase, and returns it; nothing is written on
// the server. The member hears of every file made on each of their devices
// and in Slack before it is returned.
func (s *Server) memberSignInsExport(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodMemberSignInsExport
	if id, ok := ctx.Value(connIdentityKey{}).(connIdentity); (ok && id.connector != "") || domain.ViaFrom(ctx) != "" || fromAssistant(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": only you export your sign-ins, with the cloudfield CLI; no connector, app or assistant can"}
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
	slackErr, err := s.tellSignInsExported(ctx, member)
	if err != nil {
		return nil, rpcError(fmt.Errorf("%s: no file was returned, since telling you of it failed: %w", method, err))
	}
	if slackErr != nil {
		out.SlackError = slackErr.Error()
	}
	sum := sha256.Sum256(sealed)
	out.Content, out.Size, out.SHA256 = sealed, len(sealed), hex.EncodeToString(sum[:])
	if err = s.auditSignInsExport(ctx, member, out.SHA256); err != nil {
		return nil, rpcError(fmt.Errorf("%s: no file was returned, since its audit entry could not be written: %w", method, err))
	}
	return out, nil
}

// auditSignInsExport writes the security entry of a sign-ins file before
// it is returned; auditCall, which only logs a failed write, then records
// no second one.
func (s *Server) auditSignInsExport(ctx context.Context, member domain.MemberID, digest string) error {
	as, ok := s.cfg.Store.(store.AuditStore)
	if !ok {
		return errors.New("this server's store keeps no audit history")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	via, connector, client := auditVia(ctx)
	return as.AddAudit(ctx, &store.AuditEntry{At: time.Now(), Member: member, Via: via, ConnectorID: connector, Client: client,
		Method: protocol.MethodMemberSignInsExport, Target: digest, Security: true})
}

// readSignIns reads member's sign-ins from their login places: the named
// fields of each, what the server recorded of its account, and what is
// left out and why.
func (s *Server) readSignIns(ctx context.Context, member domain.MemberID) (signinfile.Payload, protocol.MemberSignInsExportResult, error) {
	payload := signinfile.Payload{Format: signinfile.Format, ExportedAt: time.Now().UTC(), SignIns: []signinfile.SignIn{}}
	out := protocol.MemberSignInsExportResult{SignIns: []protocol.MemberSignIn{}, LeftOut: []portable.LeftOut{}, NeverIncluded: signInsNeverIncluded}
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
		fields, dropped, ok := named("~/"+signinfile.CodexFile, data, signinfile.Fields[signinfile.CodexFile])
		kind, moves, unused := codexKind(fields)
		switch {
		case !ok:
		case slices.ContainsFunc(dropped, func(d string) bool { return strings.HasPrefix(d, "auth_mode ") }):
			leave(signinfile.Codex, "its auth_mode is neither chatgpt nor apikey; "+signInAgain)
		case kind != "":
			if raw, held := fields[unused]; held && string(raw) != "null" {
				delete(fields, unused)
				dropped = append(dropped, unused)
			}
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
		found, err := homes.LoginFound(member, paths)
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

// codexKind is the kind of the login Codex uses from fields, chosen as
// Codex does: auth_mode, else an API key when the file has one, else a
// ChatGPT sign-in, which moves; unused names the other login's field. Kind
// is empty when the login Codex uses has no key or token.
func codexKind(fields map[string]json.RawMessage) (kind string, moves bool, unused string) {
	var mode, key string
	var tokens struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
	}
	_ = json.Unmarshal(fields["auth_mode"], &mode)
	_ = json.Unmarshal(fields["OPENAI_API_KEY"], &key)
	_ = json.Unmarshal(fields["tokens"], &tokens)
	if mode == "" && key != "" {
		mode = "apikey"
	}
	switch {
	case mode == "apikey" && key != "":
		return "API key", false, "tokens"
	case mode != "apikey" && (tokens.Access != "" || tokens.Refresh != ""):
		return "ChatGPT sign-in", true, "OPENAI_API_KEY"
	}
	return "", false, ""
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
// when linked, that their sign-ins were exported, when and how. err is a
// failure to reach their devices from the server's own store; slackErr is
// Slack's, which does not hold the export back. A server without the push
// service, and so without Slack, tells nobody.
func (s *Server) tellSignInsExported(ctx context.Context, member domain.MemberID) (slackErr, err error) {
	svc := s.cfg.Services.Push
	if svc == nil {
		return nil, nil
	}
	via, _, _ := auditVia(ctx)
	from := "the dashboard this server hosts"
	if via == ViaCLI {
		from = "a cloudfield client (the CLI, the desktop app or cloudfield gui)"
		if id, ok := ctx.Value(connIdentityKey{}).(connIdentity); ok && !id.legacyClient && id.client.Version != "" {
			from += " at release " + id.client.Version
		}
	}
	return svc.Inform(ctx, member, "sign-ins", push.Notice{
		Title: "Your sign-ins were exported",
		Body: fmt.Sprintf("At %s from %s. If it was not you, sign out of each service and in again, and read cloudfield audit.",
			time.Now().UTC().Format("2006-01-02 15:04 UTC"), from),
	})
}
