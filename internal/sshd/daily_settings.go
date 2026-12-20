package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/attribution"
	"github.com/3xDevOps/cloudfield/internal/domain"
	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/linear/api"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	adminCards[protocol.MethodNotifyPrefsSet] = memberCard((*Server).notifyCard)
	adminCards[protocol.MethodMemberRename] = memberCard((*Server).memberRenameCard)
	adminCards[protocol.MethodMemberColor] = memberCard((*Server).colorCard)
	adminCards[protocol.MethodMemberGit] = memberCard((*Server).gitIdentityCard)
	adminCards[protocol.MethodAgentLoginRename] = memberCard((*Server).loginRenameCard)
	adminCards[protocol.MethodLinearDisconnect] = memberCard((*Server).linearDisconnectCard)
	adminCards[protocol.MethodSlackUnlink] = memberCard((*Server).slackUnlinkCard)
	adminCards[protocol.MethodConnectorRevoke] = memberCard((*Server).connectorRevokeCard)
	adminCards[protocol.MethodMemberInvitationRevoke] = memberCard((*Server).invitationRevokeCard)
	adminCards[protocol.MethodGrantRevoke] = memberCard((*Server).grantRevokeCard)
	adminCards[protocol.MethodAssistantRuleRevoke] = memberCard((*Server).ruleRevokeCard)
}

// Wording a settings card shows.
const (
	profileOthers   = "Only you change another member's profile, from Members."
	connectorOthers = "Only the connector's owner revokes it from the Assistant."
	cardsStillPush  = "Cards waiting for you still push."
)

// paysInPerson refuses the Assistant a call that changes which login a
// session uses and bills: the order and automatic use of logins, removing
// one, and stopping an account share. Only the member makes these, even
// with a card.
func paysInPerson(ctx context.Context, method string) *protocol.Error {
	if !fromAssistant(ctx) {
		return nil
	}
	if method == protocol.MethodAccountRevoke {
		return denied(method + ": only you stop sharing your account, with cloudfield account revoke; the Assistant does not")
	}
	return denied(method + ": only you change which login your sessions use and bill, on the Agents page; the Assistant does not")
}

// memberCard is the writer of a card on the member's own settings: the
// call's params decoded as its handler does, refusing an unknown field.
func memberCard[P any](write func(*Server, context.Context, domain.MemberID, P) (protocol.DailyCard, *protocol.Error)) adminCardWriter {
	return func(s *Server, ctx context.Context, member domain.MemberID, call protocol.DailyAdminCardParams) (protocol.DailyCard, *protocol.Error) {
		p, perr := decodeLaunchParams[P](call.Params)
		if perr != nil {
			return protocol.DailyCard{}, perr
		}
		card, perr := write(s, ctx, member, p)
		if perr != nil {
			return protocol.DailyCard{}, perr
		}
		card.Target = protocol.DailyTarget{Kind: protocol.DailyTargetMember, ID: string(member), Label: "you"}
		return card, nil
	}
}

// ownFromAssistant refuses a call of the Assistant that acts on a member
// other than its own.
func ownFromAssistant(ctx context.Context, member, owner domain.MemberID, refusal string) *protocol.Error {
	if fromAssistant(ctx) && owner != member {
		return denied(refusal)
	}
	return nil
}

// narrowFromAssistant lets the Assistant, while assistant-actions is on,
// make a call that narrows what it may do alone, only under the running
// card a person approved for that very call and while the card's facts
// hold. Every other call keeps memberOnly's rule.
func (s *Server) narrowFromAssistant(ctx context.Context, member domain.MemberID, method string, params json.RawMessage) *protocol.Error {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if !fromAssistant(ctx) || id.connector != "" || !s.cfg.AssistantActions {
		return memberOnly(ctx, method)
	}
	return s.factsHold(ctx, member, method, params)
}

// rulesFromAssistant lets the Assistant, while assistant-actions is on,
// read the member's approval rules, so that it can name the one to remove.
func (s *Server) rulesFromAssistant(ctx context.Context) *protocol.Error {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if fromAssistant(ctx) && id.connector == "" && s.cfg.AssistantActions {
		return nil
	}
	return memberOnly(ctx, protocol.MethodAssistantRules)
}

func fact(name, label, value string) protocol.DailyFact {
	return protocol.DailyFact{Name: name, Label: label, Value: value}
}

func line(label, value string) protocol.DailyLine {
	return protocol.DailyLine{Label: label, Value: value}
}

func (s *Server) notifyCard(ctx context.Context, member domain.MemberID, p protocol.NotifyPrefs) (protocol.DailyCard, *protocol.Error) {
	svc := s.cfg.Services.Watches
	if svc == nil {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeUnavailable, Message: "watch service not configured"}
	}
	now, err := svc.Prefs(ctx, member)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	push := func(on *bool) string {
		if on == nil {
			return "off"
		}
		return onOff(*on)
	}
	digest := func(d *protocol.NotifyDigest) string {
		if d == nil {
			return "none"
		}
		return d.At + " " + d.TZ
	}
	quiet := func(q *protocol.QuietHours) string {
		if q == nil || q.Start == "" {
			return "none"
		}
		return q.Start + " to " + q.End + " " + q.TZ
	}
	card := protocol.DailyCard{Title: "Change your notifications", Confirm: "Change"}
	before := []string{push(now.Push), now.Level, digest(now.Digest), quiet(now.QuietHours)}
	for i, f := range []struct {
		label string
		set   bool
		after string
	}{
		{"Push", p.Push != nil, push(p.Push)},
		{"Level", p.Level != "", p.Level},
		{"Digest", p.Digest != nil, digest(p.Digest)},
		{"Quiet hours", p.QuietHours != nil || quiet(now.QuietHours) != "none", quiet(p.QuietHours)},
	} {
		card.Facts = append(card.Facts, fact(strings.ToLower(strings.ReplaceAll(f.label, " ", "_")), f.label, before[i]))
		if f.set {
			card.Lines = append(card.Lines, line(f.label, beforeAfter(before[i], f.after)))
		}
	}
	if len(card.Lines) == 0 {
		return protocol.DailyCard{}, invalidParams("set push, level, digest or quiet_hours")
	}
	if p.Push != nil && !*p.Push {
		card.Warning = cardsStillPush
	}
	return card, nil
}

func (s *Server) profileOf(ctx context.Context, member domain.MemberID, target string) (*domain.Member, *protocol.Error) {
	if target != "" && domain.MemberID(target) != member {
		return nil, denied(profileOthers)
	}
	m, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	return m, nil
}

func (s *Server) memberRenameCard(ctx context.Context, member domain.MemberID, p protocol.MemberRenameParams) (protocol.DailyCard, *protocol.Error) {
	m, perr := s.profileOf(ctx, member, p.MemberID)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	name, err := cleanDisplayName(p.DisplayName)
	if err != nil {
		return protocol.DailyCard{}, invalidParams(err.Error())
	}
	return protocol.DailyCard{Title: "Rename you to " + name, Confirm: "Change", Lines: []protocol.DailyLine{line("Name", beforeAfter(m.DisplayName, name))},
		Facts: []protocol.DailyFact{fact("name", "Your name", m.DisplayName)}}, nil
}

func (s *Server) colorCard(ctx context.Context, member domain.MemberID, p protocol.MemberColorParams) (protocol.DailyCard, *protocol.Error) {
	m, perr := s.profileOf(ctx, member, p.MemberID)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	color, err := attribution.Normalize(p.Color)
	if err != nil {
		return protocol.DailyCard{}, invalidParams(err.Error())
	}
	return protocol.DailyCard{Title: "Change your color", Confirm: "Change", Lines: []protocol.DailyLine{line("Color", beforeAfter(m.Color, color))},
		Facts: []protocol.DailyFact{fact("color", "Your color", m.Color)}}, nil
}

func (s *Server) gitIdentityCard(ctx context.Context, member domain.MemberID, p protocol.MemberGitParams) (protocol.DailyCard, *protocol.Error) {
	m, perr := s.profileOf(ctx, member, p.MemberID)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	if p.Name != "" && !domain.ValidGitName(p.Name) {
		return protocol.DailyCard{}, invalidParams("invalid git name: no angle brackets, line breaks, or surrounding spaces")
	}
	if p.Email != "" && !domain.ValidGitEmail(p.Email) {
		return protocol.DailyCard{}, invalidParams("invalid git email: want one address of the form user@example.com")
	}
	or := func(v string) string { return cmp.Or(v, "the fallback") }
	return protocol.DailyCard{Title: "Set your git identity", Confirm: "Change", Lines: []protocol.DailyLine{
		line("Git name", beforeAfter(or(m.GitName), or(p.Name))), line("Git email", beforeAfter(or(m.GitEmail), or(p.Email)))},
		Facts: []protocol.DailyFact{fact("git_name", "Your git name", or(m.GitName)), fact("git_email", "Your git email", or(m.GitEmail))}}, nil
}

// claudeLogins is the member's added Claude logins, in their order; the
// Assistant changes no Codex login.
func (s *Server) claudeLogins(ctx context.Context, member domain.MemberID, agent string) ([]domain.AgentLogin, *protocol.Error) {
	if agent != "claude" {
		return nil, denied("only you change your " + cmp.Or(agent, "agent") + " logins; the Assistant changes Claude logins")
	}
	return s.agentLoginCaller(ctx, member, agent)
}

func loginsLine(logins []domain.AgentLogin) string {
	names := make([]string, len(logins))
	for i, l := range logins {
		names[i] = fmt.Sprintf("%s (%s, automatic %s)", l.Name, l.ID, onOff(l.Automatic))
	}
	return cmp.Or(strings.Join(names, ", "), "only the default")
}

func loginFacts(logins []domain.AgentLogin) []protocol.DailyFact {
	return []protocol.DailyFact{fact("logins", "Your Claude logins", loginsLine(logins))}
}

func (s *Server) loginRenameCard(ctx context.Context, member domain.MemberID, p protocol.AgentLoginRenameParams) (protocol.DailyCard, *protocol.Error) {
	logins, perr := s.claudeLogins(ctx, member, p.Agent)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	login, perr := addedLogin(logins, p.LoginID)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	if err := domain.ValidateLoginName(p.Name); err != nil {
		return protocol.DailyCard{}, invalidParams(err.Error())
	}
	return protocol.DailyCard{Title: "Rename login " + login.Name, Confirm: "Change", Lines: []protocol.DailyLine{line("Name", beforeAfter(login.Name, p.Name))},
		Facts: loginFacts(logins)}, nil
}

func (s *Server) linearDisconnectCard(_ context.Context, member domain.MemberID, _ struct{}) (protocol.DailyCard, *protocol.Error) {
	svc := s.cfg.Services.Linear
	if svc == nil {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeUnavailable, Message: "Linear is not configured on this server"}
	}
	key, err := svc.Key(member)
	if errors.Is(err, api.ErrNotConnected) {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeNotFound, Message: "You have no Linear key saved."}
	} else if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	return protocol.DailyCard{Title: "Disconnect Linear", Confirm: "Disconnect", Keep: "Keep it",
		Warning: "Cloudfield deletes the Linear key you saved.",
		Facts:   []protocol.DailyFact{linearKeyFact(key)}}, nil
}

func linearKeyFact(key string) protocol.DailyFact {
	return fact("linear", "Your saved Linear key (SHA-256)", cardDigest(sha256Hex([]byte(key))))
}

// linearDisconnect deletes member's saved Linear key. From the Assistant
// it deletes only the key its approved card showed, compared as it
// deletes: a key saved again since is kept, and the reply's error says
// nothing was removed.
func (s *Server) linearDisconnect(ctx context.Context, svc LinearService, member domain.MemberID, params json.RawMessage) (any, error) {
	if !fromAssistant(ctx) {
		return struct{}{}, svc.Disconnect(member)
	}
	shown, perr := s.approvedCard(ctx, member, protocol.MethodLinearDisconnect, params)
	if perr != nil {
		return nil, perr
	}
	key, err := svc.Key(member)
	if err != nil {
		return nil, err
	}
	if perr := factsStill(shown.Facts, []protocol.DailyFact{linearKeyFact(key)}); perr != nil {
		return nil, perr
	}
	err = svc.DisconnectKey(member, key)
	if errors.Is(err, api.ErrKeyChanged) {
		return struct {
			Error string `json:"error"`
		}{"Nothing was removed: your saved Linear key changed while it was being removed."}, nil
	}
	return struct{}{}, err
}

func (s *Server) slackUnlinkCard(ctx context.Context, member domain.MemberID, _ struct{}) (protocol.DailyCard, *protocol.Error) {
	svc, perr := s.slack(protocol.MethodSlackUnlink)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	st, err := svc.Status(ctx, member)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	if st.Link == nil {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeNotFound, Message: "You have no Slack account linked."}
	}
	linked := slackLinkFact(*st.Link)
	return protocol.DailyCard{Title: "Unlink Slack", Confirm: "Disconnect", Keep: "Keep it",
		Lines: []protocol.DailyLine{line("Slack", linked.Value)}, Facts: []protocol.DailyFact{linked}}, nil
}

func slackLinkFact(l protocol.SlackLink) protocol.DailyFact {
	return fact("slack", "Slack link", fmt.Sprintf("user %s in team %s, linked %s", l.UserID, l.TeamID, l.LinkedAt))
}

func (s *Server) connectorRevokeCard(ctx context.Context, member domain.MemberID, p protocol.ConnectorRevokeParams) (protocol.DailyCard, *protocol.Error) {
	if p.ConnectorID == "" {
		return protocol.DailyCard{}, invalidParams("connector_id is required")
	}
	cs, perr := s.connectorStore()
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	c, err := cs.GetConnector(ctx, p.ConnectorID)
	if errors.Is(err, store.ErrNotFound) || err == nil && c.Member != member && !s.superAdmin(ctx, member) {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeNotFound, Message: "no connector " + p.ConnectorID}
	}
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	if perr = ownFromAssistant(ctx, member, c.Member, connectorOthers); perr != nil {
		return protocol.DailyCard{}, perr
	}
	client := cmp.Or(c.ClientName, c.ClientID)
	return protocol.DailyCard{Title: "Revoke connector " + client, Confirm: "Revoke", Keep: "Keep it", Warning: client + "'s connection to Cloudfield as you is deleted.",
		Lines: []protocol.DailyLine{line("Connector", fmt.Sprintf("%s (%s), scopes %s", client, c.ID, strings.Join(c.Scopes, ", ")))},
		Facts: []protocol.DailyFact{fact("connector", "Connector", c.ID)}}, nil
}

func (s *Server) invitationRevokeCard(ctx context.Context, member domain.MemberID, p protocol.MemberInvitationRevokeParams) (protocol.DailyCard, *protocol.Error) {
	if p.InvitationID == "" {
		return protocol.DailyCard{}, invalidParams("invitation_id is required")
	}
	ids, perr := s.rpcIdentityStore()
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	inv, err := ids.GetInvitation(ctx, domain.InvitationID(p.InvitationID))
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	if inv.CreatedBy != member && !s.superAdmin(ctx, member) {
		return protocol.DailyCard{}, rpcError(store.ErrNotFound)
	}
	invitee := cmp.Or(inv.Login, inv.Email, string(inv.ID))
	return protocol.DailyCard{Title: "Revoke the invitation for " + invitee, Confirm: "Revoke", Keep: "Keep it",
		Lines: []protocol.DailyLine{line("Invited", fmt.Sprintf("%s as %s", invitee, inv.Role)), line("Made by", s.adminMemberName(ctx, member, inv.CreatedBy))},
		Facts: []protocol.DailyFact{fact("invitation", "Invitation", fmt.Sprintf("%s for %s", inv.ID, invitee))}}, nil
}

func (s *Server) grantRevokeCard(ctx context.Context, member domain.MemberID, p protocol.GrantWorkspaceParams) (protocol.DailyCard, *protocol.Error) {
	ws, perr := s.grantWorkspace(ctx, member, protocol.MethodGrantRevoke, p.WorkspaceID, permissions.View)
	if perr != nil {
		return protocol.DailyCard{}, perr
	}
	g, err := s.cfg.Store.GetGrant(ctx, member, ws)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return protocol.DailyCard{}, rpcError(err)
	}
	w, err := s.cfg.Store.GetWorkspace(ctx, ws)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	if g == nil || g.Revoked {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeNotFound, Message: "You hold no grant in " + w.Name + "."}
	}
	now := strings.Join(capabilityNames(g.Capabilities), ", ")
	if g.ExpiresAt != nil {
		now += "; expires " + g.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC")
	}
	return protocol.DailyCard{Title: "Revoke my grant in " + w.Name, Confirm: "Revoke", Keep: "Keep it",
		Lines: []protocol.DailyLine{line("Now", now), line("After", "No grant in "+w.Name+": I act there only on cards you approve and your approval rules.")},
		Facts: []protocol.DailyFact{fact("grant_version", "Your grant", fmt.Sprintf("version %d", g.Version))}}, nil
}

func (s *Server) ruleRevokeCard(ctx context.Context, member domain.MemberID, p protocol.AssistantRuleRevokeParams) (protocol.DailyCard, *protocol.Error) {
	if p.ID == "" {
		return protocol.DailyCard{}, invalidParams("id is required")
	}
	rules, err := s.cfg.Store.AssistantRules(ctx, member)
	if err != nil {
		return protocol.DailyCard{}, rpcError(err)
	}
	i := slices.IndexFunc(rules, func(r store.AssistantRule) bool { return r.ID == p.ID })
	if i < 0 {
		return protocol.DailyCard{}, &protocol.Error{Code: protocol.CodeNotFound, Message: "That rule no longer exists."}
	}
	r := rules[i]
	return protocol.DailyCard{Title: "Remove approval rule", Confirm: "Remove rule", Keep: "Keep it",
		Lines: []protocol.DailyLine{line("Rule", r.Wording), line("Covers", r.Summary), line("Method", r.Key.Method)},
		Facts: []protocol.DailyFact{fact("rule", "The rule", cardDigest(sha256Hex([]byte(r.ID+"\n"+r.Wording+"\n"+r.Summary))))}}, nil
}

type grantRevokerAt interface {
	RevokeGrantAt(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID, version int, w store.GrantWriter) (*store.Grant, error)
}

// revokeGrant revokes member's grant in ws. From the Assistant it revokes
// only the version its approved card showed, compared in the write: a
// grant set again since is kept. The card is named in the grant's history
// and its security audit entry.
func (s *Server) revokeGrant(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID, params json.RawMessage) (*store.Grant, error) {
	if !fromAssistant(ctx) {
		return s.cfg.Store.RevokeGrant(ctx, member, ws, grantWriter(ctx, member))
	}
	shown, perr := s.approvedCard(ctx, member, protocol.MethodGrantRevoke, params)
	if perr != nil {
		return nil, perr
	}
	i := slices.IndexFunc(shown.Facts, func(f protocol.DailyFact) bool { return f.Name == "grant_version" })
	var version int
	if i < 0 {
		return nil, denied(protocol.MethodGrantRevoke + ": the approved card showed no grant version")
	}
	if _, err := fmt.Sscanf(shown.Facts[i].Value, "version %d", &version); err != nil {
		return nil, denied(protocol.MethodGrantRevoke + ": the approved card showed no grant version")
	}
	at, ok := s.cfg.Store.(grantRevokerAt)
	if !ok {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: protocol.MethodGrantRevoke + ": this server cannot revoke a grant at a version"}
	}
	w := grantWriter(ctx, member)
	w.Card = grants.VoucherOf(ctx).Card
	return at.RevokeGrantAt(ctx, member, ws, version, w)
}
