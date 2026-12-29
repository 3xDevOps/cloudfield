package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/fallback"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerMethod(protocol.MethodAgentLoginList, (*Server).agentLoginList)
	registerMethod(protocol.MethodAgentLoginAdd, (*Server).agentLoginAdd)
	registerMethod(protocol.MethodAgentLoginResult, (*Server).agentLoginResult)
	registerMethod(protocol.MethodAgentLoginCancel, (*Server).agentLoginCancel)
	registerMethod(protocol.MethodAgentLoginCheck, (*Server).agentLoginCheck)
	registerMethod(protocol.MethodAgentLoginAPIKey, (*Server).agentLoginAPIKey)
	registerMethod(protocol.MethodAgentLoginRename, (*Server).agentLoginRename)
	registerMethod(protocol.MethodAgentLoginRemove, (*Server).agentLoginRemove)
	registerMethod(protocol.MethodAgentLoginOrder, (*Server).agentLoginOrder)
	registerMethod(protocol.MethodAgentLoginAutomatic, (*Server).agentLoginAutomatic)
	registerMethod(protocol.MethodAgentLoginUseAtLimit, (*Server).agentLoginUseAtLimit)
}

// LoginSignIns runs the sign-ins of new logins, each in a container of its
// own; the scheduler implements it beside RunController.
type LoginSignIns interface {
	SupportsCodexAPIKey() bool
	SignInCodexKey(ctx context.Context, member domain.MemberID, name string, replace domain.LoginID, key string) (domain.AgentLogin, error)
	StageCodexAPIKey(ctx context.Context, member domain.MemberID, key string) ([]byte, error)
	BeginLoginSignIn(ctx context.Context, member domain.MemberID, agent, name string, console bool, added func(domain.AgentLogin)) (domain.LoginID, error)
	BeginLoginReplace(ctx context.Context, member domain.MemberID, agent string, replaces domain.LoginID, console bool, replaced func(domain.AgentLogin)) (domain.LoginID, error)
	// LockLogins orders removing one of member's logins with a sign-in
	// replacing it and with building a session's mounts of it.
	LockLogins(member domain.MemberID) (unlock func())
	StartLoginSignIn(ctx context.Context, member domain.MemberID, id domain.LoginID, cols, rows uint) (ptyhost.SessionKey, error)
	LoginSignInResult(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID) (domain.AgentLogin, error)
	CancelLoginSignIn(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID) error
	RunningLoginSignIn(member domain.MemberID, agent string) *protocol.AgentLoginSignIn
	// AddedLoginsRefusal is why no added login of agent can start member's
	// own sessions here; empty when one can.
	AddedLoginsRefusal(ctx context.Context, member domain.MemberID, agent string) string
	// DefaultSignIn says where member signs in the default login of agent
	// when not in their terminal: in a sandbox of its own, which
	// BeginLoginReplace of domain.DefaultLogin reserves, or nowhere, with
	// the reason.
	DefaultSignIn(ctx context.Context, member domain.MemberID, agent string) (sandbox bool, refusal string)
	// EndLoginSignIns ends member's running sign-ins before the member is
	// removed or merged into another.
	EndLoginSignIns(ctx context.Context, member domain.MemberID) error
	// ReconcileLogins moves the login directories a merge gave another
	// member to them and removes those with no row.
	ReconcileLogins(ctx context.Context, member domain.MemberID) error
	// LoginInUse lists agent's sessions on a login, moving to it, or queued
	// to start on it, each with the member who owns it; spares are not
	// listed.
	LoginInUse(ctx context.Context, account domain.Account, agent string) (map[domain.RunID]domain.MemberID, error)
	// RemoveLoginVolume removes the volume the mounts of a login's
	// directory come from.
	RemoveLoginVolume(ctx context.Context, member domain.MemberID, agent string, id domain.LoginID) error
	// ImportLogin adds a login named name from a sign-ins file, never over
	// one member has; with dryRun it only checks it would.
	ImportLogin(ctx context.Context, member domain.MemberID, agent, name string, credentials []byte, recorded memberhome.LoginIdentity, dryRun bool) (domain.AgentLogin, error)
}

var errNoAddedLogins = &protocol.Error{Code: protocol.CodeUnavailable, Message: "this server keeps no added logins"}

func (s *Server) loginSignIns() (LoginSignIns, *protocol.Error) {
	if s.cfg.LoginSignIns == nil || s.cfg.Logins == nil {
		return nil, errNoAddedLogins
	}
	return s.cfg.LoginSignIns, nil
}

// agentLoginCaller checks the caller and the agent, and returns the
// caller's logins of it.
func (s *Server) agentLoginCaller(ctx context.Context, member domain.MemberID, agent string) ([]domain.AgentLogin, *protocol.Error) {
	if agent != "claude" && agent != "codex" {
		return nil, invalidParams(fmt.Sprintf("only claude and codex have added logins, not %q", agent))
	}
	if agent == "codex" && !signInsInPerson(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "only the owner can manage named Codex logins"}
	}
	if err := s.checkMember(ctx, member); err != nil {
		return nil, rpcError(err)
	}
	logins, err := s.cfg.Store.ListAgentLogins(ctx, member, agent)
	if err != nil {
		return nil, rpcError(err)
	}
	return logins, nil
}

// addedLogin finds the caller's added login id among logins.
func addedLogin(logins []domain.AgentLogin, id string) (domain.AgentLogin, *protocol.Error) {
	if domain.LoginID(id) == domain.DefaultLogin {
		return domain.AgentLogin{}, invalidParams("the default login is the one in your home; it is not renamed or removed here")
	}
	for _, l := range logins {
		if l.ID == domain.LoginID(id) {
			return l, nil
		}
	}
	return domain.AgentLogin{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("you have no login %q", id)}
}

func (s *Server) agentLoginList(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.AgentLoginListParams](raw)
	if perr != nil {
		return nil, perr
	}
	// The sign-in is read before the rows, so one that adds its login
	// between the two reads is listed as the login.
	out := protocol.AgentLoginListResult{Agent: p.Agent}
	if s.cfg.LoginSignIns != nil {
		out.SignIn = s.cfg.LoginSignIns.RunningLoginSignIn(member, p.Agent)
	}
	logins, perr := s.agentLoginCaller(ctx, member, p.Agent)
	if perr != nil {
		return nil, perr
	}
	if p.WorkspaceID != "" {
		workspace := domain.WorkspaceID(p.WorkspaceID)
		actor, err := resolveActor(ctx, s.cfg.Store, member)
		if err == nil {
			err = checkLaunchIn(actor, []domain.WorkspaceID{workspace})
		}
		if err != nil {
			return nil, rpcError(err)
		}
		paidBy, err := s.cfg.Runs.LoginPayer(ctx, workspace, member, p.Agent, "")
		if err != nil {
			return nil, rpcError(err)
		}
		out.PaidBy = &paidBy
	}
	if len(logins) == 0 {
		logins = []domain.AgentLogin{{MemberID: member, Agent: p.Agent, ID: domain.DefaultLogin, Name: string(domain.DefaultLogin), Automatic: true}}
	}
	if s.cfg.LoginSignIns != nil {
		out.AddedRefused = s.cfg.LoginSignIns.AddedLoginsRefusal(ctx, member, p.Agent)
	}
	out.Logins = make([]protocol.AgentLogin, 0, len(logins))
	for _, l := range logins {
		wire := s.agentLoginWire(l)
		if wire.Kind == memberhome.LoginSubscription && p.Agent == "claude" {
			if signInsInPerson(ctx) && !s.cfg.Operator.Current().Settings.KeysOnly(p.Agent, l.ID.Added()) {
				on, err := s.cfg.Store.AgentLoginUseAtLimit(ctx, member, p.Agent, l.ID)
				if err != nil {
					return nil, rpcError(err)
				}
				wire.UseAtLimit = &on
			}
			if refusals := fallback.ModelRefusals(loginAccount(member, l.ID)); len(refusals) > 0 {
				wire.ModelRefusals = make(map[string]protocol.ModelRefusal, len(refusals))
				for model, refusal := range refusals {
					wire.ModelRefusals[model] = protocol.ModelRefusal(refusal)
				}
			}
		}
		out.Logins = append(out.Logins, wire)
		if out.SignIn != nil && string(l.ID) == out.SignIn.LoginID {
			out.SignIn = nil
		}
	}
	return out, nil
}

// agentLoginWire describes the caller's own login l, with what Claude Code
// recorded at sign-in. An added login's credentials are read only for its
// problem, which carries nothing of them.
func (s *Server) agentLoginWire(l domain.AgentLogin) protocol.AgentLogin {
	var problem string
	identity, err := s.loginIdentity(l)
	if l.ID.Added() && s.cfg.Logins != nil {
		if err == nil {
			problem, err = scheduler.AddedLoginProblem(s.cfg.Logins, domain.Account{Member: l.MemberID, Login: l.ID}, l.Agent)
		}
		if err != nil {
			problem = err.Error()
		}
	}
	if err != nil {
		slog.Warn("sshd: read a login's identity", "member", l.MemberID, "login", l.ID, "error", err)
	}
	return protocol.AgentLogin{
		ID: string(l.ID), Name: l.Name, Kind: identity.Kind, Plan: identity.Plan, Email: identity.Email,
		OrganizationID: identity.OrganizationID, OrganizationName: identity.OrganizationName,
		PerUse: identity.PerUse(), Automatic: l.Automatic, Position: l.Position, Problem: problem,
	}
}

// loginIdentity is what the agent recorded at the sign-in of the caller's
// own login l.
func (s *Server) loginIdentity(l domain.AgentLogin) (memberhome.LoginIdentity, error) {
	switch {
	case l.ID.Added() && s.cfg.Logins != nil:
		return s.cfg.Logins.Identity(l.MemberID, l.Agent, l.ID)
	case !l.ID.Added() && s.cfg.Homes != nil:
		return s.cfg.Homes.DefaultIdentity(l.MemberID, l.Agent)
	}
	return memberhome.LoginIdentity{}, nil
}

// signInInPerson refuses the assistant what signs an agent in: only the
// member does, from the Cloudfield app or the cloudfield CLI. Connectors
// are refused at dispatch.
func signInInPerson(ctx context.Context, what string) *protocol.Error {
	if fromAssistant(ctx) {
		return &protocol.Error{Code: protocol.CodeDenied, Message: what + ": only you sign an agent in, from the Cloudfield app or the cloudfield CLI; the assistant cannot"}
	}
	return nil
}

func (s *Server) agentLoginAdd(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := signInInPerson(ctx, protocol.MethodAgentLoginAdd); perr != nil {
		return nil, perr
	}
	p, perr := decodeLaunchParams[protocol.AgentLoginAddParams](raw)
	if perr != nil {
		return nil, perr
	}
	// The default login, which a server with scoped sessions signs in in a
	// sandbox of its own, is no added login.
	def := false
	if domain.LoginID(p.Replace) == domain.DefaultLogin && s.cfg.LoginSignIns != nil {
		var refusal string
		if def, refusal = s.cfg.LoginSignIns.DefaultSignIn(ctx, member, p.Agent); refusal != "" {
			return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: refusal}
		}
	}
	if !def && !p.Console && s.cfg.Operator.Current().Settings.KeysOnly(p.Agent, true) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "added logins set by your operator"}
	}
	logins, perr := s.agentLoginCaller(ctx, member, p.Agent)
	if perr != nil {
		return nil, perr
	}
	signIns, perr := s.loginSignIns()
	if perr != nil {
		return nil, perr
	}
	if perr = s.mayLaunch(ctx, member, protocol.MethodAgentLoginAdd); perr != nil {
		return nil, perr
	}
	if p.Agent == "codex" && (p.Console || p.Replace != "" && p.Name != "") {
		return nil, invalidParams("a private Codex login takes name or replace, without console")
	}
	var replaced domain.AgentLogin
	switch {
	case def && p.Name != "":
		return nil, invalidParams("a sign-in of the default login takes no name")
	case def:
	case domain.LoginID(p.Replace) == domain.DefaultLogin:
		return nil, invalidParams("the default login is the one in your home; sign it in again with cloudfield agent login " + p.Agent)
	case p.Replace != "":
		if replaced, perr = addedLogin(logins, p.Replace); perr != nil {
			return nil, perr
		}
	default:
		if refusal := signIns.AddedLoginsRefusal(ctx, member, p.Agent); refusal != "" {
			return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: refusal}
		}
		if err := domain.ValidateLoginName(p.Name); err != nil {
			return nil, invalidParams(err.Error())
		}
	}
	via, _, _ := auditVia(ctx)
	audit := func(method string) func(domain.AgentLogin) {
		return func(login domain.AgentLogin) {
			if method == MethodAgentLoginReplaced && p.Agent == "claude" {
				fallback.ForgetLoginRunOuts(loginAccount(member, login.ID), p.Agent)
			}
			s.recordAudit(context.Background(), &store.AuditEntry{At: time.Now(), Member: member, Via: via,
				Method: method, Target: string(login.ID), Security: true})
		}
	}
	var id domain.LoginID
	var err error
	if def {
		id, err = signIns.BeginLoginReplace(ctx, member, p.Agent, domain.DefaultLogin, p.Console, audit(MethodAgentLoginReplaced))
	} else if replaced.ID != "" {
		id, err = signIns.BeginLoginReplace(ctx, member, p.Agent, replaced.ID, p.Console, audit(MethodAgentLoginReplaced))
	} else {
		id, err = signIns.BeginLoginSignIn(ctx, member, p.Agent, p.Name, p.Console, audit(MethodAgentLoginAdded))
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.AgentLoginAddResult{LoginID: string(id)}, nil
}

func (s *Server) agentLoginCancel(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := signInInPerson(ctx, protocol.MethodAgentLoginCancel); perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.AgentLoginParams](raw)
	if perr != nil {
		return nil, perr
	}
	if _, perr = s.agentLoginCaller(ctx, member, p.Agent); perr != nil {
		return nil, perr
	}
	signIns, perr := s.loginSignIns()
	if perr != nil {
		return nil, perr
	}
	if err := signIns.CancelLoginSignIn(ctx, member, p.Agent, domain.LoginID(p.LoginID)); err != nil {
		return nil, rpcError(err)
	}
	return struct{}{}, nil
}

// agentLoginCheck answers before the caller's default login is signed in
// again: that sign-in runs in their Environment terminal, outside the
// server, and rewrites the files the sessions on the login read.
func (s *Server) agentLoginCheck(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := signInInPerson(ctx, protocol.MethodAgentLoginCheck); perr != nil {
		return nil, perr
	}
	p, perr := decodeLaunchParams[struct {
		Agent string `json:"agent"`
	}](raw)
	if perr != nil {
		return nil, perr
	}
	if p.Agent != "claude" && p.Agent != "codex" {
		return nil, invalidParams(fmt.Sprintf("only claude and codex have added logins, not %q", p.Agent))
	}
	if !signInsInPerson(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "only you can check your default login"}
	}
	if err := s.checkMember(ctx, member); err != nil {
		return nil, rpcError(err)
	}
	if s.cfg.LoginSignIns == nil {
		return nil, errNoAddedLogins
	}
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	return struct{}{}, s.defaultLoginInUse(ctx, member, p.Agent)
}

func (s *Server) defaultLoginInUse(ctx context.Context, member domain.MemberID, agent string) *protocol.Error {
	inUse, err := s.cfg.LoginSignIns.LoginInUse(ctx, domain.Account{Member: member}, agent)
	if err != nil {
		return rpcError(err)
	}
	if len(inUse) > 0 {
		if agent == "codex" {
			return &protocol.Error{Code: protocol.CodeConflict, Message: "your Codex login path is in use by " + inUseBy(member, inUse) + "."}
		}
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("your default login is in use by %s, and signing it in again rewrites the files they sign in with; sign it in again once no session uses it", inUseBy(member, inUse))}
	}
	return nil
}

// inUseBy names the sessions on one of member's logins as member may see
// them: their own by id, a teammate's only counted.
func inUseBy(member domain.MemberID, inUse map[domain.RunID]domain.MemberID) string {
	var own []string
	teammates := 0
	for id, owner := range inUse {
		if owner == member {
			own = append(own, string(id))
		} else {
			teammates++
		}
	}
	slices.Sort(own)
	var parts []string
	if len(own) > 0 {
		parts = append(parts, "your sessions "+strings.Join(own, ", ")+" (they hold it until they end and their sandboxes are removed)")
	}
	if teammates > 0 {
		parts = append(parts, fmt.Sprintf("%d of your teammates' sessions (ask their owners to end them)", teammates))
	}
	return strings.Join(parts, " and ")
}

func (s *Server) agentLoginResult(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := signInInPerson(ctx, protocol.MethodAgentLoginResult); perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.AgentLoginParams](raw)
	if perr != nil {
		return nil, perr
	}
	if _, perr = s.agentLoginCaller(ctx, member, p.Agent); perr != nil {
		return nil, perr
	}
	signIns, perr := s.loginSignIns()
	if perr != nil {
		return nil, perr
	}
	login, err := signIns.LoginSignInResult(ctx, member, p.Agent, domain.LoginID(p.LoginID))
	if err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	return s.agentLoginWire(login), nil
}

func (s *Server) agentLoginRename(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.AgentLoginRenameParams](raw)
	if perr != nil {
		return nil, perr
	}
	logins, perr := s.agentLoginCaller(ctx, member, p.Agent)
	if perr != nil {
		return nil, perr
	}
	login, perr := addedLogin(logins, p.LoginID)
	if perr != nil {
		return nil, perr
	}
	if err := domain.ValidateLoginName(p.Name); err != nil {
		return nil, invalidParams(err.Error())
	}
	if err := s.cfg.Store.RenameAgentLogin(ctx, member, p.Agent, login.ID, p.Name); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("you already have a login named %q; choose another name", p.Name)}
		}
		return nil, rpcError(err)
	}
	noteChange(ctx)
	return struct{}{}, nil
}

// agentLoginRemove deletes an added login's directory and then its row,
// under the launch authorization lock and the scheduler's lock on the
// member's logins. It does not sign the login out at Anthropic.
func (s *Server) agentLoginRemove(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := paysInPerson(ctx, protocol.MethodAgentLoginRemove); perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.AgentLoginParams](raw)
	if perr != nil {
		return nil, perr
	}
	if s.cfg.Logins == nil || p.Agent == "codex" && s.cfg.LoginSignIns == nil {
		return nil, errNoAddedLogins
	}
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	if signIns := s.cfg.LoginSignIns; signIns != nil {
		defer signIns.LockLogins(member)()
	}
	logins, perr := s.agentLoginCaller(ctx, member, p.Agent)
	if perr != nil {
		return nil, perr
	}
	login, perr := addedLogin(logins, p.LoginID)
	if perr != nil {
		return nil, perr
	}
	if signIns := s.cfg.LoginSignIns; signIns != nil {
		inUse, err := signIns.LoginInUse(ctx, domain.Account{Member: member, Login: login.ID}, p.Agent)
		if err != nil {
			return nil, rpcError(err)
		}
		if len(inUse) > 0 {
			return nil, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("login %q is in use by %s", login.Name, inUseBy(member, inUse))}
		}
	}
	// The directory goes first, wherever a merge left it, so a removal that
	// fails half way keeps the row and can be asked again.
	stored, err := s.cfg.Logins.List("")
	if err != nil {
		return nil, rpcError(err)
	}
	for _, l := range stored {
		if l.Agent == p.Agent && l.ID == login.ID {
			if signIns := s.cfg.LoginSignIns; signIns != nil {
				if err := signIns.RemoveLoginVolume(ctx, l.Member, l.Agent, l.ID); err != nil {
					return nil, rpcError(fmt.Errorf("remove login %q: %w", login.Name, err))
				}
			}
			if err := s.cfg.Logins.Remove(l.Member, l.Agent, l.ID); err != nil {
				return nil, rpcError(fmt.Errorf("remove login %q: %w", login.Name, err))
			}
		}
	}
	if err := s.cfg.Store.DeleteAgentLogin(ctx, member, p.Agent, login.ID); err != nil {
		return nil, rpcError(err)
	}
	fallback.ForgetRunOuts(member, p.Agent)
	noteChange(ctx)
	return struct{}{}, nil
}

func (s *Server) agentLoginOrder(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := paysInPerson(ctx, protocol.MethodAgentLoginOrder); perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.AgentLoginOrderParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.Agent == "codex" {
		return nil, invalidParams("named Codex logins are private and explicit only")
	}
	logins, perr := s.agentLoginCaller(ctx, member, p.Agent)
	if perr != nil {
		return nil, perr
	}
	if len(logins) == 0 {
		return nil, invalidParams("you have only the default login; add a login first")
	}
	ids := make([]domain.LoginID, len(p.LoginIDs))
	for i, id := range p.LoginIDs {
		ids[i] = domain.LoginID(id)
	}
	if err := s.cfg.Store.OrderAgentLogins(ctx, member, p.Agent, ids); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, invalidParams("name each of your logins once, default included, in the order you want them")
		}
		return nil, rpcError(err)
	}
	noteChange(ctx)
	return struct{}{}, nil
}

func (s *Server) agentLoginAutomatic(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := paysInPerson(ctx, protocol.MethodAgentLoginAutomatic); perr != nil {
		return nil, perr
	}
	p, perr := decodeParams[protocol.AgentLoginAutomaticParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.Automatic == nil {
		return nil, invalidParams("automatic is required: true or false")
	}
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	if p.Agent == "codex" {
		return nil, invalidParams("named Codex logins are private and explicit only")
	}
	logins, perr := s.agentLoginCaller(ctx, member, p.Agent)
	if perr != nil {
		return nil, perr
	}
	if len(logins) == 0 {
		return nil, invalidParams("you have only the default login; add a login first")
	}
	if err := s.cfg.Store.SetAgentLoginAutomatic(ctx, member, p.Agent, domain.LoginID(p.LoginID), *p.Automatic); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("you have no login %q", p.LoginID)}
		}
		return nil, rpcError(err)
	}
	noteChange(ctx)
	return struct{}{}, nil
}

func (s *Server) agentLoginUseAtLimit(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodAgentLoginUseAtLimit
	if perr := paysInPerson(ctx, method); perr != nil {
		return nil, perr
	}
	if !signInsInPerson(ctx) {
		return nil, denied(method + ": only you can change this setting from the Cloudfield dashboard or CLI")
	}
	p, perr := decodeLaunchParams[protocol.AgentLoginUseAtLimitParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.Agent != "claude" || p.LoginID == "" || p.UseAtLimit == nil {
		return nil, invalidParams(method + " requires agent claude, login_id and use_at_limit (true or false)")
	}
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	if signIns := s.cfg.LoginSignIns; signIns != nil {
		defer signIns.LockLogins(member)()
	}
	logins, perr := s.agentLoginCaller(ctx, member, p.Agent)
	if perr != nil {
		return nil, perr
	}
	login := domain.AgentLogin{MemberID: member, Agent: p.Agent, ID: domain.DefaultLogin}
	if domain.LoginID(p.LoginID) != domain.DefaultLogin {
		login, perr = addedLogin(logins, p.LoginID)
		if perr != nil {
			return nil, perr
		}
	}
	if s.cfg.Operator.Current().Settings.KeysOnly(p.Agent, login.ID.Added()) {
		return nil, denied("subscription login unavailable: set by your operator")
	}
	identity, err := s.loginIdentity(login)
	if identity.Kind != memberhome.LoginSubscription {
		if err != nil {
			return nil, rpcError(err)
		}
		return nil, invalidParams("use_at_limit requires a Claude subscription login")
	}
	if err := s.cfg.Store.SetAgentLoginUseAtLimit(ctx, member, p.Agent, login.ID, *p.UseAtLimit); err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	return struct{}{}, nil
}

func loginAccount(member domain.MemberID, id domain.LoginID) domain.Account {
	if !id.Added() {
		return domain.AccountOf(member)
	}
	return domain.Account{Member: member, Login: id}
}

// launchLogin resolves a named login or the member's preferred login.
func (s *Server) launchLogin(ctx context.Context, workspace domain.WorkspaceID, member, account domain.MemberID, harness, named string, mode domain.LaunchMode, permission domain.Permission) (domain.LoginID, *protocol.Error) {
	account, perr := s.launchAccount(ctx, member, string(account))
	if perr != nil {
		return "", perr
	}
	logins, err := s.cfg.Store.ListAgentLogins(ctx, account, harness)
	if err != nil {
		return "", rpcError(err)
	}
	if named != "" {
		if domain.LoginID(named) == domain.DefaultLogin {
			return "", nil
		}
		if harness == "codex" {
			signIns, perr := s.loginSignIns()
			if perr != nil {
				return "", perr
			}
			if refusal := signIns.AddedLoginsRefusal(ctx, member, harness); refusal != "" {
				return "", &protocol.Error{Code: protocol.CodeInvalidState, Message: refusal}
			}
		}
		login, perr := addedLogin(logins, named)
		if perr != nil {
			return "", perr
		}
		return login.ID, nil
	}
	if harness == "codex" || len(logins) == 0 {
		return "", nil
	}
	login, err := s.cfg.Runs.StartLogin(ctx, workspace, member, account, harness, mode, permission)
	if errors.Is(err, permissions.ErrDenied) {
		return "", &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunLaunch + ": " + err.Error()}
	}
	if err != nil {
		return "", rpcError(err)
	}
	return login, nil
}

// mayLaunch requires the permission a launch needs: a sign-in runs a
// container, as a session does.
func (s *Server) mayLaunch(ctx context.Context, member domain.MemberID, method string) *protocol.Error {
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return rpcError(err)
	}
	if err := permissions.Check(permissions.Launch, actor, permissions.Target{}); err != nil {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": " + err.Error()}
	}
	return nil
}
