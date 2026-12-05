package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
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

// homeSignInFiles are the home login files a sign-ins file writes, by
// agent.
var homeSignInFiles = map[string]string{
	signinfile.Claude: signinfile.ClaudeFile,
	signinfile.Codex:  signinfile.CodexFile,
	signinfile.GitHub: signinfile.GitHubFile,
}

// memberSignInsImport opens the caller's sign-ins file and writes each
// sign-in to their own login places: a home login in place, and an added
// Claude Code login only as a new one; a Linear key is left out. Every call
// plans each sign-in as a preview; a write carries the plan of the preview
// it follows and is refused when the plan has changed. Before anything is
// written the member is told, and the security entry recorded. Each
// sign-in then succeeds or fails alone.
func (s *Server) memberSignInsImport(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodMemberSignInsImport
	if !signInsInPerson(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": only you import your sign-ins, with the cloudfield CLI; no connector, app or assistant can"}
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
	if s.cfg.Homes == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": this server keeps no member homes"}
	}
	payload, perr := s.openSignIns(ctx, p.Content, p.Passphrase)
	if perr != nil {
		return nil, perr
	}
	sum := sha256.Sum256(p.Content)
	out := protocol.MemberSignInsImportResult{SHA256: hex.EncodeToString(sum[:]), ExportedAt: payload.ExportedAt, Format: payload.Format}
	var err error
	if out.SignIns, err = s.planSignIns(ctx, member, payload.SignIns); err != nil {
		return nil, rpcError(err)
	}
	shared, err := s.sharedDefaultReason(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	for _, it := range out.SignIns {
		switch {
		case it.Reason == noHomeReason:
			out.NoHome++
		case shared != "" && it.Reason == shared:
			out.Shared++
		}
	}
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
	slackErr, err := s.tellSignInsImported(ctx, member)
	if err != nil {
		return nil, rpcError(fmt.Errorf("%s: nothing was imported, since telling you of it failed: %w", method, err))
	}
	if slackErr != nil {
		out.SlackError = slackErr.Error()
	}
	if err = s.auditSignIns(ctx, member, method, out.SHA256); err != nil {
		return nil, rpcError(fmt.Errorf("%s: nothing was imported, since its audit entry could not be written: %w", method, err))
	}
	if perr = s.writeSignIns(ctx, member, payload.SignIns, out.SignIns); perr != nil {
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
// account the file says, and whether it moves.
func signInLabel(in signinfile.SignIn) protocol.MemberSignInImport {
	out := protocol.MemberSignInImport{Agent: in.Agent, Login: in.Slot}
	switch in.Agent {
	case signinfile.Claude:
		out.Kind, out.Account, out.Moves = memberhome.LoginSubscription, accountText(in.Account), true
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

// noHomeReason is why a home sign-in is skipped for a member with no home
// here; import never makes one.
const noHomeReason = "you have no home on this server yet; it is made when you first start a session or your environment terminal here"

// linearReason is why a Linear key of the file is left out.
const linearReason = "Linear keys are not imported yet; connect it in Settings, Connections, Linear"

// planSignIns is what an import would do with each sign-in. A sign-in
// already at a home login place is kept, and none is written while
// sharedDefaultReason or terminalReason says why not.
func (s *Server) planSignIns(ctx context.Context, member domain.MemberID, ins []signinfile.SignIn) ([]protocol.MemberSignInImport, error) {
	out := make([]protocol.MemberSignInImport, 0, len(ins))
	hasHome, err := s.cfg.Homes.HasHome(member)
	if err != nil {
		return nil, err
	}
	shared, err := s.sharedDefaultReason(ctx, member)
	if err != nil {
		return nil, err
	}
	status, err := s.cfg.Runs.TerminalStatus(ctx, member)
	if err != nil {
		return nil, err
	}
	for _, in := range ins {
		it := signInLabel(in)
		skip := func(reason string) { it.Outcome, it.Reason = protocol.SignInSkip, reason }
		switch file, home := homeSignInFiles[in.Agent]; {
		case in.Agent == signinfile.Claude && in.Slot != signinfile.DefaultSlot:
			it.Outcome = protocol.SignInAdd
			if reason := s.addedSignInRefusal(ctx, member, in); reason != "" {
				skip(reason)
			}
		case home:
			it.Outcome = protocol.SignInWrite
			if !hasHome {
				skip(noHomeReason)
				break
			}
			if in.Agent == signinfile.Claude && shared != "" {
				skip(shared)
				break
			}
			data, readErr := s.cfg.Homes.ReadExistingCredential(member, file, signInFileLimit)
			if readErr == nil {
				var kept string
				if kept, readErr = keptReason(in.Agent, data); kept != "" {
					skip(kept)
					break
				}
			}
			switch {
			case readErr != nil:
				skip(readErr.Error())
			case status.Running:
				skip(terminalReason)
			}
		case in.Agent == signinfile.Linear:
			skip(linearReason)
		}
		out = append(out, it)
	}
	return out, nil
}

// keptReason is why the import keeps what a home login file holds: a
// sign-in, or for Claude Code other content such as MCP tokens; empty for
// an absent or empty file, such as the placeholder a teammate's shared
// account is mounted over, or a hosts.yml with no github.com token.
func keptReason(agent string, data []byte) (string, error) {
	switch {
	case agent == signinfile.GitHub:
		signedIn, err := githubSignedIn(data)
		if err != nil || !signedIn {
			return "", err
		}
		return "you are signed in here; to import this one, run gh auth logout in cloudfield terminal first", nil
	case len(data) == 0:
		return "", nil
	case agent == signinfile.Claude && !claudeSignedIn(data):
		return "~/" + signinfile.ClaudeFile + " here is not empty, and an import keeps it", nil
	}
	return "you are signed in here; to import this one, sign out of it there first", nil
}

// claudeSignedIn reports whether a Claude Code credentials file holds a
// claudeAiOauth sign-in; one that is not JSON counts as one.
func claudeSignedIn(data []byte) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return true
	}
	_, ok := fields["claudeAiOauth"]
	return ok
}

// sharedDefaultReason is why the member's default Claude Code login is not
// written: their account is shared with teammates, whose sessions on it
// mount that file, so a write would hand them the imported sign-in. Empty
// when it is shared with nobody.
func (s *Server) sharedDefaultReason(ctx context.Context, member domain.MemberID) (string, error) {
	grantees, err := s.cfg.Store.ListAccountGrantees(ctx, member)
	if err != nil || len(grantees) == 0 {
		return "", err
	}
	teammates := "1 teammate"
	if len(grantees) > 1 {
		teammates = fmt.Sprintf("%d teammates", len(grantees))
	}
	return "your account is shared with " + teammates + ", whose sessions on it can use your default Claude Code login; an import must not hand them a new sign-in, so stop sharing it (Share my account in Members, or cloudfield account revoke <member-id>), then import again", nil
}

// terminalReason is why no home login is written while the member's
// environment terminal runs: a sign-in in it, typed or started by Agents,
// Sign in, could write the same file. The container of a sign-in of a new
// login mounts that login over the default one, so it writes none of them.
const terminalReason = "your environment terminal is running, and a sign-in in it could write this file; stop it with cloudfield terminal stop, then import again"

// addedSignInRefusal is why an added Claude Code login of the file would
// not be added; empty when it would.
func (s *Server) addedSignInRefusal(ctx context.Context, member domain.MemberID, in signinfile.SignIn) string {
	if s.cfg.LoginSignIns == nil || s.cfg.Logins == nil {
		return "this server keeps no added logins"
	}
	_, err := s.cfg.LoginSignIns.ImportLogin(ctx, member, signinfile.Claude, in.Slot, nil, recordedAccount(in.Account), true)
	if err != nil {
		return err.Error()
	}
	return ""
}

func recordedAccount(a signinfile.Account) memberhome.LoginIdentity {
	return memberhome.LoginIdentity{Email: a.Email, OrganizationID: a.OrganizationID, OrganizationName: a.OrganizationName}
}

func githubSignedIn(data []byte) (bool, error) {
	signedIn, err := signinfile.GitHubSignedIn(data)
	if err != nil {
		return false, fmt.Errorf("~/%s is %w; fix or remove it first", signinfile.GitHubFile, err)
	}
	return signedIn, nil
}

// errSignInChanged fails a sign-in whose place changed after the plan was
// checked.
var errSignInChanged = errors.New("this sign-in here changed since the preview, so it was left as it is; run the import again")

// writeSignIns writes each sign-in planned to be written, and marks one
// that fails. It holds the launch authorization lock, which a role change,
// a removal and a share take, and checks the member may still launch
// sessions. It writes home logins while the member's account is shared
// with nobody and their environment terminal is not running, holding the
// terminal lock so none starts meanwhile, then adds logins.
func (s *Server) writeSignIns(ctx context.Context, member domain.MemberID, ins []signinfile.SignIn, out []protocol.MemberSignInImport) *protocol.Error {
	const method = protocol.MethodMemberSignInsImport
	fail := func(i int, err error) { out[i].Outcome, out[i].Reason = protocol.SignInFailed, err.Error() }
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	if perr := s.requireIn(ctx, member, permissions.Launch, "", method); perr != nil {
		perr.Message += "; nothing was imported"
		return perr
	}
	shared, sharedErr := s.sharedDefaultReason(ctx, member)
	statusErr := s.cfg.Runs.WithTerminalStatus(ctx, member, func(status domain.TerminalStatus) error {
		for i, in := range ins {
			switch {
			case out[i].Outcome != protocol.SignInWrite:
			case in.Agent == signinfile.Claude && (sharedErr != nil || shared != ""):
				fail(i, orReason(sharedErr, shared))
			case status.Running:
				fail(i, errors.New(terminalReason))
			default:
				file := homeSignInFiles[in.Agent]
				if err := s.cfg.Homes.WriteCredential(member, file, signInFileLimit, homeSignInWrite(in, file)); err != nil {
					fail(i, err)
				}
			}
		}
		return nil
	})
	for i, in := range ins {
		switch {
		case out[i].Outcome == protocol.SignInWrite && statusErr != nil:
			fail(i, statusErr)
		case out[i].Outcome == protocol.SignInAdd:
			credentials, err := signinfile.LoginFile(signinfile.ClaudeFile, nil, in.Fields)
			if err == nil {
				var login domain.AgentLogin
				login, err = s.cfg.LoginSignIns.ImportLogin(ctx, member, signinfile.Claude, in.Slot, credentials, recordedAccount(in.Account), false)
				if err == nil {
					via, _, _ := auditVia(ctx)
					s.recordAudit(ctx, &store.AuditEntry{At: time.Now(), Member: member, Via: via, Method: MethodAgentLoginAdded, Target: string(login.ID), Security: true})
				}
			}
			if err != nil {
				fail(i, err)
			}
		}
	}
	return nil
}

// orReason is err, or reason as an error when err is nil.
func orReason(err error, reason string) error {
	if err != nil {
		return err
	}
	return errors.New(reason)
}

// homeSignInWrite is what a home sign-in writes into the file's current
// content, refused when keptReason would keep it.
func homeSignInWrite(in signinfile.SignIn, file string) func(current []byte) ([]byte, error) {
	return func(current []byte) ([]byte, error) {
		kept, err := keptReason(in.Agent, current)
		if err != nil {
			return nil, err
		}
		if kept != "" {
			return nil, errSignInChanged
		}
		if file == signinfile.GitHubFile {
			return signinfile.GitHubHosts(current, in.Fields)
		}
		return signinfile.LoginFile(file, current, in.Fields)
	}
}

// tellSignInsImported tells member, as tellSignInsExported does, that
// sign-ins were imported into their login places, when and how.
func (s *Server) tellSignInsImported(ctx context.Context, member domain.MemberID) (slackErr, err error) {
	svc := s.cfg.Services.Push
	if svc == nil {
		return nil, nil
	}
	return svc.Inform(ctx, member, "sign-ins", push.Notice{
		Title: "Your sign-ins were imported",
		Body: fmt.Sprintf("At %s from %s. Not you? Sign your agents in again, remove logins you did not add, reconnect Linear and GitHub, and revoke that device.",
			time.Now().UTC().Format("2006-01-02 15:04 UTC"), s.callerText(ctx)),
	})
}
