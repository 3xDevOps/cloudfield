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

// homeSignInFiles are the home login files a sign-ins file writes, by
// agent.
var homeSignInFiles = map[string]string{
	signinfile.Claude: signinfile.ClaudeFile,
	signinfile.Codex:  signinfile.CodexFile,
	signinfile.GitHub: signinfile.GitHubFile,
}

// memberSignInsImport opens the caller's sign-ins file and writes each
// sign-in to their own login places: a home login in place, an added
// Claude Code login only as a new one, Linear through Linear. Every call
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
	for _, it := range out.SignIns {
		if it.Reason == noHomeReason {
			out.NoHome++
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

// planSignIns is what an import would do with each sign-in. A sign-in
// already at a home login place or in Linear is kept.
func (s *Server) planSignIns(ctx context.Context, member domain.MemberID, ins []signinfile.SignIn) ([]protocol.MemberSignInImport, error) {
	out := make([]protocol.MemberSignInImport, 0, len(ins))
	hasHome, err := s.cfg.Homes.HasHome(member)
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
			switch present, readErr := s.homeSignInPresent(member, file); {
			case readErr != nil:
				skip(readErr.Error())
			case present:
				skip(signedInReason(in.Agent))
			}
		case in.Agent == signinfile.Linear:
			it.Outcome = protocol.SignInConnect
			svc := s.cfg.Services.Linear
			if svc == nil {
				skip("this server has no Linear integration")
				break
			}
			switch connected, keyErr := linearConnected(svc, member); {
			case keyErr != nil:
				skip(keyErr.Error())
			case connected:
				skip("you connected Linear here; to import the key, Disconnect it in Settings, Connections, Linear first")
			}
		}
		out = append(out, it)
	}
	return out, nil
}

// signedInReason is why a home sign-in of agent is kept.
func signedInReason(agent string) string {
	if agent == signinfile.GitHub {
		return "you are signed in here; to import this one, run gh auth logout in cloudfield terminal first"
	}
	return "you are signed in here; to import this one, sign out of it there first"
}

func linearConnected(svc LinearService, member domain.MemberID) (bool, error) {
	_, err := svc.Key(member)
	if errors.Is(err, api.ErrNotConnected) {
		return false, nil
	}
	return err == nil, err
}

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

// homeSignInPresent reports whether member's home holds a sign-in at file:
// a non-empty login file, or for gh a github.com entry with a token of any
// user. An empty placeholder is no login.
func (s *Server) homeSignInPresent(member domain.MemberID, file string) (bool, error) {
	if file != signinfile.GitHubFile {
		return s.cfg.Homes.LoginPresent(member, []string{file})
	}
	data, err := s.cfg.Homes.ReadExistingCredential(member, file, signInFileLimit)
	if err != nil {
		return false, err
	}
	return githubSignedIn(data)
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
// that fails. Under the launch authorization lock, which a role change and
// a removal take, it checks the member may still launch sessions, then
// writes home logins and adds logins. Linear is connected after, outside it
// while Linear checks the key.
func (s *Server) writeSignIns(ctx context.Context, member domain.MemberID, ins []signinfile.SignIn, out []protocol.MemberSignInImport) *protocol.Error {
	const method = protocol.MethodMemberSignInsImport
	fail := func(i int, err error) { out[i].Outcome, out[i].Reason = protocol.SignInFailed, err.Error() }
	if perr := func() *protocol.Error {
		s.authorizationMu.Lock()
		defer s.authorizationMu.Unlock()
		if perr := s.requireIn(ctx, member, permissions.Launch, "", method); perr != nil {
			perr.Message += "; nothing was imported"
			return perr
		}
		for i, in := range ins {
			switch out[i].Outcome {
			case protocol.SignInWrite:
				file := homeSignInFiles[in.Agent]
				if err := s.cfg.Homes.WriteCredential(member, file, signInFileLimit, homeSignInWrite(in, file)); err != nil {
					fail(i, err)
				}
			case protocol.SignInAdd:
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
	}(); perr != nil {
		return perr
	}
	for i, in := range ins {
		if out[i].Outcome != protocol.SignInConnect {
			continue
		}
		var key string
		_ = json.Unmarshal(in.Fields["api_key"], &key)
		if err := s.connectImportedLinear(ctx, member, key); err != nil {
			fail(i, err)
		}
	}
	return nil
}

// connectImportedLinear saves key once Linear accepts it, as linear.connect
// does. It saves under the launch authorization lock, not held while Linear
// checks, after checking again that member may launch sessions, so a member
// made a viewer or removed meanwhile gets no key, and only while no key is
// saved.
func (s *Server) connectImportedLinear(ctx context.Context, member domain.MemberID, key string) error {
	svc := s.cfg.Services.Linear
	if _, err := svc.Check(ctx, key); err != nil {
		return err
	}
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	if perr := s.requireIn(ctx, member, permissions.Launch, "", protocol.MethodMemberSignInsImport); perr != nil {
		return perr
	}
	err := svc.SaveNew(member, key)
	if errors.Is(err, api.ErrConnected) {
		return errSignInChanged
	}
	return err
}

// homeSignInWrite is what a home sign-in writes into the file's current
// content, refused when that holds a sign-in.
func homeSignInWrite(in signinfile.SignIn, file string) func(current []byte) ([]byte, error) {
	return func(current []byte) ([]byte, error) {
		if file == signinfile.GitHubFile {
			signedIn, err := githubSignedIn(current)
			if err != nil {
				return nil, err
			}
			if signedIn {
				return nil, errSignInChanged
			}
			return signinfile.GitHubHosts(current, in.Fields)
		}
		if len(current) > 0 {
			return nil, errSignInChanged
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
