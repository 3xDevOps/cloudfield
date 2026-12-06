package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/linear/api"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/signinfile"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodMemberSignInsImport, permissions.Launch, nil, (*Server).memberSignInsImport)
}

// importedDefaultName is the name the file's default Claude Code login is
// added under, since an import never writes a login file in the home.
const importedDefaultName = "imported"

// signInAgainHere is how a Codex or GitHub sign-in an import leaves out is
// signed in again here; cloudfield agent login codex signs in with ChatGPT
// only.
func signInAgainHere(it protocol.MemberSignInImport) string {
	switch {
	case it.Agent == signinfile.GitHub:
		return "sign in again here: run cloudfield github connect"
	case it.Kind == "API key":
		return "sign in again here: in cloudfield terminal, run codex login --with-api-key, which reads the key from stdin"
	default:
		return "sign in again here: run cloudfield agent login codex"
	}
}

// unrecordable is why a Claude Code login whose account in the file
// memberhome would not record is left out.
const unrecordable = "the file gives its account a field over 256 bytes or with a control character, which this server does not record"

// linearKept is why the file's Linear key is left out when the member has
// a key saved here.
const linearKept = "you have a Linear key saved here, which is kept; to use the file's instead, disconnect Linear in Settings, Connections, Linear and import again"

// memberSignInsImport opens the caller's sign-ins file and adds each of
// its Claude Code sign-ins as a new added login, and saves its Linear key
// when the caller has none; it writes nothing in the home, so Codex and
// GitHub are left out to be signed in again.
// Every call plans each sign-in as a preview; a write carries the plan of
// the preview it follows and is refused when the plan has changed. Before
// anything is added the member is told, and the security entry recorded.
// Each sign-in then succeeds or fails alone.
func (s *Server) memberSignInsImport(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodMemberSignInsImport
	if !signInsInPerson(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": only you import your sign-ins, with the cloudfield CLI or the dashboard; no connector, app or assistant can"}
	}
	p, perr := decodeParams[protocol.MemberSignInsImportParams](raw)
	if perr != nil {
		return nil, perr
	}
	if !p.DryRun && p.Plan == "" {
		return nil, invalidParams(method + ": a write needs the plan of its preview; preview first with dry_run")
	}
	if len(p.Content) > signinfile.MaxFile {
		return nil, invalidParams(fmt.Sprintf("%s: the file is %d bytes, over the %d-byte limit of a sign-ins file", method, len(p.Content), signinfile.MaxFile))
	}
	payload, perr := s.openSignIns(ctx, p.Content, p.Passphrase)
	if perr != nil {
		return nil, perr
	}
	sum := sha256.Sum256(p.Content)
	out := protocol.MemberSignInsImportResult{SHA256: hex.EncodeToString(sum[:]), ExportedAt: payload.ExportedAt, Format: payload.Format}
	out.SignIns, out.SignInAgain = s.planSignIns(ctx, member, payload.SignIns)
	plan, err := json.Marshal(struct {
		SHA256  string
		SignIns []protocol.MemberSignInImport
	}{out.SHA256, out.SignIns})
	if err != nil {
		return nil, rpcError(err)
	}
	digest := sha256.Sum256(plan)
	out.Plan = hex.EncodeToString(digest[:])
	if p.DryRun {
		return out, nil
	}
	if p.Plan != out.Plan {
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: method + ": what this server would do changed since the preview, so nothing was imported; run the import again to see the new preview"}
	}
	slackErr, panelErr, err := s.tellSignInsImported(ctx, member)
	if err != nil {
		return nil, rpcError(fmt.Errorf("%s: nothing was imported, since telling you of it failed: %w", method, err))
	}
	if slackErr != nil {
		out.SlackError = slackErr.Error()
	}
	if panelErr != nil {
		out.PanelError = panelErr.Error()
	}
	if err = s.auditSignIns(ctx, member, method, out.SHA256); err != nil {
		return nil, rpcError(fmt.Errorf("%s: nothing was imported, since its audit entry could not be written: %w", method, err))
	}
	if perr = s.addSignIns(ctx, member, payload.SignIns, out.SignIns); perr != nil {
		return nil, perr
	}
	return out, nil
}

// openSignIns decrypts a sign-ins file, one at a time on the whole server
// with every export's encryption, since each takes about 256 MiB.
func (s *Server) openSignIns(ctx context.Context, content []byte, passphrase string) (signinfile.Payload, *protocol.Error) {
	const method = protocol.MethodMemberSignInsImport
	s.sealWaiting.Add(1)
	select {
	case s.sealing <- struct{}{}:
		s.sealWaiting.Add(-1)
	case <-ctx.Done():
		s.sealWaiting.Add(-1)
		return signinfile.Payload{}, rpcError(fmt.Errorf("%s: waiting for another sign-ins file to be encrypted or opened: %w", method, ctx.Err()))
	}
	payload, err := signinfile.Open(content, passphrase)
	<-s.sealing
	if err != nil {
		return signinfile.Payload{}, invalidParams(method + ": " + err.Error())
	}
	return payload, nil
}

// signInLabel is how a sign-in of the file is listed: its login, kind, the
// account the file says, and whether it moves. A Claude Code login is
// listed by the name it is added under.
func signInLabel(in signinfile.SignIn) protocol.MemberSignInImport {
	out := protocol.MemberSignInImport{Agent: in.Agent, Login: in.Slot}
	switch in.Agent {
	case signinfile.Claude:
		out.Kind, out.Account, out.Moves = memberhome.LoginSubscription, accountText(in.Account), true
		if in.Slot == signinfile.DefaultSlot {
			out.Login = importedDefaultName
		}
	case signinfile.Codex:
		out.Kind = signinfile.CodexKind(in.Fields)
		out.Moves = out.Kind == "ChatGPT sign-in"
	case signinfile.GitHub:
		out.Kind = "gh token"
		_ = json.Unmarshal(in.Fields["user"], &out.Login)
	case signinfile.Linear:
		out.Kind = "API key"
	}
	return out
}

// planSignIns is what an import would do with each sign-in, and the agents
// to sign in again here, in the file's order. A login planned to be added
// takes its name and account from those after it, as adding it would.
func (s *Server) planSignIns(ctx context.Context, member domain.MemberID, ins []signinfile.SignIn) (out []protocol.MemberSignInImport, again []string) {
	out = make([]protocol.MemberSignInImport, 0, len(ins))
	planned := map[string]memberhome.LoginIdentity{}
	for _, in := range ins {
		it := signInLabel(in)
		it.Outcome = protocol.SignInSkip
		switch in.Agent {
		case signinfile.Claude:
			if account := recordedAccount(in.Account); !account.Recordable() || !(memberhome.LoginIdentity{Plan: in.Account.Plan}).Recordable() {
				it.Account, it.Reason = "", unrecordable
			} else if it.Reason = plannedRefusal(planned, it.Login, account); it.Reason == "" {
				it.Reason = s.addedSignInRefusal(ctx, member, it.Login, in)
			}
			if it.Reason == "" {
				it.Outcome = protocol.SignInAdd
				planned[it.Login] = recordedAccount(in.Account)
			}
		case signinfile.Linear:
			if it.Reason = s.linearRefusal(member); it.Reason == "" {
				it.Outcome = protocol.SignInAdd
			}
		default:
			it.Reason = signInAgainHere(it)
			again = append(again, in.Agent)
		}
		out = append(out, it)
	}
	return out, again
}

// plannedRefusal is why a login of the file would not be added as name
// after the logins planned before it; empty when it would.
func plannedRefusal(planned map[string]memberhome.LoginIdentity, name string, account memberhome.LoginIdentity) string {
	if _, taken := planned[name]; taken {
		return fmt.Sprintf("the file's login named %q comes before this one", name)
	}
	for other, recorded := range planned {
		if account.SameAccount(recorded) {
			return fmt.Sprintf("the file's login %q is the account the file says this one is", other)
		}
	}
	return ""
}

// addedSignInRefusal is why a Claude Code login of the file would not be
// added as name; empty when it would.
func (s *Server) addedSignInRefusal(ctx context.Context, member domain.MemberID, name string, in signinfile.SignIn) string {
	if s.cfg.LoginSignIns == nil || s.cfg.Logins == nil {
		return "this server keeps no added logins"
	}
	_, err := s.cfg.LoginSignIns.ImportLogin(ctx, member, signinfile.Claude, name, nil, recordedAccount(in.Account), true)
	if err != nil {
		return err.Error()
	}
	return ""
}

// linearRefusal is why the file's Linear key would not be saved; empty
// when it would.
func (s *Server) linearRefusal(member domain.MemberID) string {
	svc := s.cfg.Services.Linear
	if svc == nil {
		return "this server keeps no Linear keys"
	}
	_, err := svc.Key(member)
	switch {
	case errors.Is(err, api.ErrNotConnected):
		return ""
	case err != nil:
		return err.Error()
	}
	return linearKept
}

// saveLinearKey saves the file's Linear key, keeping a key saved since the
// plan.
func (s *Server) saveLinearKey(member domain.MemberID, in signinfile.SignIn, out *protocol.MemberSignInImport) {
	var key string
	_ = json.Unmarshal(in.Fields["api_key"], &key)
	err := s.cfg.Services.Linear.SaveIfNone(member, strings.TrimSpace(key))
	switch {
	case errors.Is(err, api.ErrConnected):
		out.Outcome, out.Reason = protocol.SignInSkip, linearKept
	case err != nil:
		out.Outcome, out.Reason = protocol.SignInFailed, err.Error()
	}
}

func recordedAccount(a signinfile.Account) memberhome.LoginIdentity {
	return memberhome.LoginIdentity{Email: a.Email, OrganizationID: a.OrganizationID, OrganizationName: a.OrganizationName}
}

// addSignIns adds each login and saves the Linear key planned, and marks
// one that fails. Under the launch authorization lock, which a role change
// and a removal take, it first checks the member may still launch
// sessions. A removal and a merge delete the member's Linear key under
// that lock too, so a key saved here is never left for a member gone.
func (s *Server) addSignIns(ctx context.Context, member domain.MemberID, ins []signinfile.SignIn, out []protocol.MemberSignInImport) *protocol.Error {
	const method = protocol.MethodMemberSignInsImport
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	if perr := s.requireIn(ctx, member, permissions.Launch, "", method); perr != nil {
		perr.Message += "; nothing was imported"
		return perr
	}
	for i, in := range ins {
		if out[i].Outcome != protocol.SignInAdd {
			continue
		}
		if in.Agent == signinfile.Linear {
			s.saveLinearKey(member, in, &out[i])
			continue
		}
		credentials, err := json.MarshalIndent(in.Fields, "", "  ")
		if err == nil {
			var login domain.AgentLogin
			login, err = s.cfg.LoginSignIns.ImportLogin(ctx, member, signinfile.Claude, out[i].Login, credentials, recordedAccount(in.Account), false)
			if err == nil {
				via, _, _ := auditVia(ctx)
				s.recordAudit(ctx, &store.AuditEntry{At: time.Now(), Member: member, Via: via, Method: MethodAgentLoginAdded, Target: string(login.ID), Security: true})
			}
		}
		if err != nil {
			out[i].Outcome, out[i].Reason = protocol.SignInFailed, err.Error()
		}
	}
	return nil
}

// tellSignInsImported tells member, as tellSignInsExported does, that
// sign-ins were imported into their login places, when and how.
func (s *Server) tellSignInsImported(ctx context.Context, member domain.MemberID) (slackErr, panelErr, err error) {
	return s.tellSignIns(ctx, member, push.Notice{
		Title: "Your sign-ins were imported",
		Body: fmt.Sprintf("At %s from %s. Not you? Sign your agents in again, remove logins you did not add, reconnect Linear and GitHub, and revoke that device.",
			time.Now().UTC().Format("2006-01-02 15:04 UTC"), s.callerText(ctx)),
	})
}
