package sshd

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha1" //nolint:gosec // git names objects by SHA-1 in a SHA-1 repository.
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/push"
	"github.com/cloudfield-ai/cloudfield/internal/runrepo"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

func init() {
	registerMethod(protocol.MethodDailyCheckoutCard, (*Server).dailyCheckoutCard)
	registerMethod(protocol.MethodDailyCheckoutChange, (*Server).dailyCheckoutChange)
}

const checkoutMethod = protocol.MethodDailyCheckoutChange

// checkoutChange is a daily.checkout.change as its card shows it: the
// params with the pin the card was made on, and for a write the file after
// the edit.
type checkoutChange struct {
	p       protocol.DailyCheckoutParams
	run     *domain.Run
	card    protocol.DailyCard
	content []byte
	// blobs is the git object ID of each file a commit card lists, empty
	// for one it deletes.
	blobs map[string]string
}

func decodeCheckout(raw json.RawMessage) (protocol.DailyCheckoutParams, *protocol.Error) {
	if len(raw) > protocol.DailyCheckoutMaxParamsBytes {
		return protocol.DailyCheckoutParams{}, invalidParams(fmt.Sprintf("%s: params are %d bytes; at most %d", checkoutMethod, len(raw), protocol.DailyCheckoutMaxParamsBytes))
	}
	return decodeLaunchParams[protocol.DailyCheckoutParams](raw)
}

// assistantCardRead refuses a card read to all but the member's Assistant,
// and to it while the server's assistant-actions option is off.
func (s *Server) assistantCardRead(ctx context.Context, method string) *protocol.Error {
	if fromAssistant(ctx) && s.cfg.AssistantActions {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": only the Assistant reads this card, while the server's assistant-actions option is on"}
}

func (s *Server) dailyCheckoutCard(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := s.assistantCardRead(ctx, protocol.MethodDailyCheckoutCard); perr != nil {
		return nil, perr
	}
	p, perr := decodeCheckout(raw)
	if perr != nil {
		return nil, perr
	}
	p.Pin = nil
	c, perr := s.readCheckoutChange(ctx, member, p, nil)
	if perr != nil {
		return nil, perr
	}
	params, err := json.Marshal(c.p)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: checkoutMethod + ": " + err.Error()}
	}
	return protocol.DailyCheckoutCardResult{Params: params, Card: c.card}, nil
}

// dailyCheckoutChange runs a change only while everything its card pinned
// still holds: each file's SHA-256, the branch head and the commits a push
// adds.
func (s *Server) dailyCheckoutChange(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if !fromAssistant(ctx) || !s.cfg.AssistantActions {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: checkoutMethod + ": only the Assistant calls this, from a card you approve, while the server's assistant-actions option is on"}
	}
	if perr := s.cardCall(ctx, member, checkoutMethod, raw); perr != nil {
		return nil, perr
	}
	p, perr := decodeCheckout(raw)
	if perr != nil {
		return nil, perr
	}
	if p.Pin == nil {
		return nil, invalidParams(checkoutMethod + ": pin is required: a change runs only as the card " + protocol.MethodDailyCheckoutCard + " writes shows it")
	}
	was := *p.Pin
	p.Pin = nil
	c, perr := s.readCheckoutChange(ctx, member, p, &was)
	if perr != nil {
		return nil, perr
	}
	if !slices.Equal(was.Commits, c.p.Pin.Commits) {
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: "Not run: the commits to push changed after this card was made."}
	}
	if was.After != c.p.Pin.After {
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("Not run: %s changed after this card was made.", p.Path)}
	}
	ws := string(c.run.WorkspaceID)
	switch p.Action {
	case protocol.DailyCheckoutWrite:
		write := protocol.FilesWriteParams{Repo: p.Repo, WorkspaceID: ws, RunID: p.RunID, Path: p.Path, Revision: c.p.Pin.Files[0].SHA256}
		written, werr := s.writeRepoFile(ctx, member, checkoutMethod, write, c.content, false)
		if werr != nil {
			return nil, werr
		}
		return protocol.DailyCheckoutResult{Revision: cardDigest(written.Revision)}, nil
	case protocol.DailyCheckoutRename:
		files, ferr := s.pinnedFiles(c.run.ID)
		if ferr != nil {
			return nil, ferr
		}
		perr = s.changeFiles(ctx, member, checkoutMethod, p.Repo, ws, p.RunID, []string{p.Path, p.To}, func(fc fileChange) *protocol.Error {
			if err := files.FilesRenamePinned(ctx, fc.workspace, fc.checkout, p.Path, p.To, c.p.Pin.Files[0].SHA256); err != nil {
				return pinnedChangeError(p.RunID, p.Path, err)
			}
			return nil
		})
	case protocol.DailyCheckoutRemove:
		files, ferr := s.pinnedFiles(c.run.ID)
		if ferr != nil {
			return nil, ferr
		}
		perr = s.changeFiles(ctx, member, checkoutMethod, p.Repo, ws, p.RunID, p.Paths, func(fc fileChange) *protocol.Error {
			for i, f := range c.p.Pin.Files {
				err := files.FilesRemovePinned(ctx, fc.workspace, fc.checkout, f.Path, f.SHA256)
				if err == nil {
					continue
				}
				stop := pinnedChangeError(p.RunID, f.Path, err)
				if i == 0 {
					return stop
				}
				reason := stop.Message
				if errors.Is(err, gitengine.ErrRevisionConflict) {
					reason = "it changed after this card was made"
				}
				removed := make([]string, i)
				for j, done := range c.p.Pin.Files[:i] {
					removed[j] = done.Path
				}
				return &protocol.Error{Code: stop.Code, Message: fmt.Sprintf("Stopped at %s: %s. Files removed before it (%d): %s.", f.Path, strings.TrimSuffix(reason, "."), i, strings.Join(removed, ", "))}
			}
			return nil
		})
	case protocol.DailyCheckoutCommit:
		call, err := s.runRepoAuthority(ctx, member, p.RunID, p.Repo, true, true)
		if err != nil {
			return nil, rpcError(err)
		}
		commit, err := call.native.Commit(ctx, call.execution, runrepo.CommitRequest{Expected: *c.p.Pin.Expected, Paths: p.Paths, Message: p.Message, Blobs: c.blobs})
		return protocol.DailyCheckoutResult{Commit: &protocol.RunGitCommitResult{Repo: p.Repo, Committed: commit.Committed, Head: commit.Head, IndexUpdated: commit.IndexUpdated,
			Output: runrepo.FailureOutput(commit.Output, err), Error: repoError(err), Actual: repoActual(err)}}, nil
	case protocol.DailyCheckoutPush:
		params, _ := json.Marshal(protocol.RunGitPushParams{Repo: p.Repo, RunID: p.RunID, Expected: *c.p.Pin.Expected, Target: *p.Target})
		result, gerr := s.runGitPush(ctx, member, params)
		if gerr != nil {
			return nil, gerr
		}
		push := result.(protocol.RunGitPushResult)
		return protocol.DailyCheckoutResult{Push: &push}, nil
	}
	if perr != nil {
		return nil, perr
	}
	return protocol.DailyCheckoutResult{}, nil
}

// readCheckoutChange reads what p changes and writes its card. With was,
// the pin of an approved card, it refuses as soon as a file or the branch
// head it reads differs from the pinned one.
func (s *Server) readCheckoutChange(ctx context.Context, member domain.MemberID, p protocol.DailyCheckoutParams, was *protocol.DailyCheckoutPin) (checkoutChange, *protocol.Error) {
	if p.RunID == "" {
		return checkoutChange{}, invalidParams(checkoutMethod + ": The Assistant edits a session's checkout, not a workspace base.")
	}
	if p.Repo != "" {
		return checkoutChange{}, invalidParams(checkoutMethod + ": The Assistant changes only the session's own checkout, not an extra repository.")
	}
	for _, name := range append([]string{p.Path, p.To}, p.Paths...) {
		if name == "" {
			continue
		}
		if err := gitengine.ValidatePath(name); err != nil {
			return checkoutChange{}, invalidParams(checkoutMethod + ": " + err.Error())
		}
		if secretscreen.CredentialFile(name) {
			return checkoutChange{}, &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("%s: %s is a credential file; the Assistant does not change it", checkoutMethod, name)}
		}
		if agentConfigPath(name) {
			return checkoutChange{}, &protocol.Error{Code: protocol.CodeDenied, Message: checkoutMethod + ": The Assistant does not change an agent's settings or sign-in files. Change them yourself."}
		}
	}
	run, err := s.reachableRun(ctx, member, domain.RunID(p.RunID))
	if err != nil {
		return checkoutChange{}, rpcError(err)
	}
	if perr := s.transcriptRefusal(ctx, member, run.ID); perr != nil {
		return checkoutChange{}, perr
	}
	label := []rune(secretscreen.Text(push.RunTitle(run)))
	if len(label) > 120 {
		label = append(label[:119], '…')
	}
	owner := "yours"
	if run.MemberID != member {
		m, err := s.cfg.Store.GetMember(ctx, run.MemberID)
		if err != nil {
			return checkoutChange{}, rpcError(err)
		}
		owner = cmp.Or(m.DisplayName, string(m.ID)) + "'s"
	}
	p.Pin = &protocol.DailyCheckoutPin{}
	c := checkoutChange{p: p, run: run, card: protocol.DailyCard{
		Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: p.RunID, Label: string(label)},
		Lines:  []protocol.DailyLine{{Label: "Session", Value: owner}},
	}}
	var perr *protocol.Error
	switch p.Action {
	case protocol.DailyCheckoutWrite:
		perr = s.writeCard(ctx, member, &c, was)
	case protocol.DailyCheckoutRename:
		perr = s.renameCard(ctx, member, &c, was)
	case protocol.DailyCheckoutRemove:
		perr = s.removeCard(ctx, member, &c, was)
	case protocol.DailyCheckoutCommit:
		perr = s.commitCard(ctx, member, &c, was)
	case protocol.DailyCheckoutPush:
		perr = s.pushCard(ctx, member, &c, was)
	default:
		perr = invalidParams(fmt.Sprintf("%s: action %q: the actions are write, rename, remove, commit and push. The Assistant writes text files only; upload a file yourself.", checkoutMethod, p.Action))
	}
	if perr != nil {
		return c, perr
	}
	return c, screenedCard(checkoutMethod, &c.card)
}

// agentConfigPath reports whether name is a file that sets how a
// supported agent runs or signs in, or a folder on the way to one, at the
// checkout's root or in any folder of it.
func agentConfigPath(name string) bool {
	parts := strings.Split(strings.ToLower(path.Clean(name)), "/")
	for _, config := range harness.AgentConfigPaths() {
		want := strings.Split(strings.ToLower(config), "/")
		for i := range parts {
			if tail := parts[i:]; len(tail) <= len(want) && slices.Equal(tail, want[:len(tail)]) {
				return true
			}
		}
	}
	return false
}

func (s *Server) writeCard(ctx context.Context, member domain.MemberID, c *checkoutChange, was *protocol.DailyCheckoutPin) *protocol.Error {
	p := c.p
	read, perr := s.checkoutReader(ctx, member, c)
	if perr != nil {
		return perr
	}
	old, exists, perr := read(p.Path)
	if perr != nil {
		return perr
	}
	pinned := pinFile(p.Path, old, exists)
	if perr = filesHold(was, pinned); perr != nil {
		return perr
	}
	if exists && p.Content != nil {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s: %s exists; send edits to change it", checkoutMethod, p.Path)}
	}
	next, diff, perr := editedText(checkoutMethod, p.Path, string(old), exists, p.Content, p.Edits)
	if perr != nil {
		return perr
	}
	c.content = []byte(next)
	c.p.Pin.Files, c.p.Pin.After = []protocol.DailyPinnedFile{pinned}, sha256Hex([]byte(next))
	c.card.Title, c.card.Confirm = titled("Edit", p.Path, "a file"), "Save edit"
	if !exists {
		c.card.Title, c.card.Confirm = titled("Create", p.Path, "a file"), "Create file"
	}
	c.card.Lines = append(c.card.Lines, protocol.DailyLine{Label: "File", Value: p.Path})
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyDiff, Label: "Diff", Text: diff}
	if diff == "" {
		c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Content", Text: "An empty file."}
	}
	c.card.Facts = fileFacts(c.p.Pin.Files)
	return nil
}

func (s *Server) renameCard(ctx context.Context, member domain.MemberID, c *checkoutChange, was *protocol.DailyCheckoutPin) *protocol.Error {
	p := c.p
	if p.Path == "" || p.To == "" {
		return invalidParams(checkoutMethod + ": rename takes path and to")
	}
	if _, perr := s.pinnedFiles(c.run.ID); perr != nil {
		return perr
	}
	read, perr := s.checkoutReader(ctx, member, c)
	if perr != nil {
		return perr
	}
	from, exists, perr := read(p.Path)
	if perr != nil {
		return perr
	}
	if !exists {
		return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: %s does not exist", checkoutMethod, p.Path)}
	}
	_, taken, perr := read(p.To)
	if perr != nil {
		return perr
	}
	if taken {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s: %s exists", checkoutMethod, p.To)}
	}
	pinned := []protocol.DailyPinnedFile{pinFile(p.Path, from, true), pinFile(p.To, nil, false)}
	if perr = filesHold(was, pinned...); perr != nil {
		return perr
	}
	c.p.Pin.Files = pinned
	c.card.Title, c.card.Confirm = titled("Rename", p.Path, "a file"), "Rename"
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Rename", Text: p.Path + " → " + p.To}
	c.card.Facts = fileFacts(pinned)
	return nil
}

func (s *Server) removeCard(ctx context.Context, member domain.MemberID, c *checkoutChange, was *protocol.DailyCheckoutPin) *protocol.Error {
	p := c.p
	switch {
	case len(p.Paths) == 0:
		return invalidParams(checkoutMethod + ": remove takes the paths of the files it removes")
	case len(p.Paths) > protocol.DailyRemoveMaxFiles:
		return invalidParams(fmt.Sprintf("%d files is more than the Assistant removes at once (at most 200).", len(p.Paths)))
	}
	if _, perr := s.pinnedFiles(c.run.ID); perr != nil {
		return perr
	}
	read, perr := s.checkoutReader(ctx, member, c)
	if perr != nil {
		return perr
	}
	var listed []string
	var pinned []protocol.DailyPinnedFile
	for _, name := range p.Paths {
		if slices.ContainsFunc(pinned, func(f protocol.DailyPinnedFile) bool { return f.Path == name }) {
			return invalidParams(fmt.Sprintf("%s: %s is listed twice", checkoutMethod, name))
		}
		content, exists, rerr := read(name)
		if rerr != nil {
			return rerr
		}
		if !exists {
			return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: %s does not exist", checkoutMethod, name)}
		}
		f := pinFile(name, content, true)
		pinned = append(pinned, f)
		listed = append(listed, fmt.Sprintf("%s, %d bytes", name, len(content)))
	}
	if perr = filesHold(was, pinned...); perr != nil {
		return perr
	}
	c.p.Pin.Files = pinned
	c.card.Title, c.card.Confirm = fmt.Sprintf("Remove %d files", len(pinned)), fmt.Sprintf("Remove %d files", len(pinned))
	if len(pinned) == 1 {
		c.card.Title, c.card.Confirm = titled("Remove", pinned[0].Path, "a file"), "Remove file"
	}
	c.card.Lost = "the files are deleted from the session's checkout, with any change not committed."
	list := strings.Join(listed, "\n")
	if len(list) > protocol.DailyEditMaxDiffBytes {
		return invalidParams(fmt.Sprintf("The list of files is %d KiB; a card shows at most 32 KiB. Remove fewer files at once.", (len(list)+1023)/1024))
	}
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Files it removes", Text: list}
	c.card.Facts = fileFacts(pinned)
	return nil
}

func (s *Server) commitCard(ctx context.Context, member domain.MemberID, c *checkoutChange, was *protocol.DailyCheckoutPin) *protocol.Error {
	p := c.p
	switch {
	case len(p.Paths) == 0 || len(p.Paths) > protocol.DailyCommitMaxPaths:
		return invalidParams(fmt.Sprintf("%s: a commit names between 1 and %d paths", checkoutMethod, protocol.DailyCommitMaxPaths))
	case strings.TrimSpace(p.Message) == "":
		return invalidParams(checkoutMethod + ": a commit needs a message")
	case utf8.RuneCountInString(p.Message) > protocol.DailyLineMaxRunes:
		return invalidParams(fmt.Sprintf("The commit message is %d characters; a card shows at most %d.", utf8.RuneCountInString(p.Message), protocol.DailyLineMaxRunes))
	case strings.IndexByte(p.Message, 0) >= 0:
		return invalidParams(checkoutMethod + ": the commit message holds a NUL byte")
	}
	state, perr := s.checkoutHead(ctx, member, c, was)
	if perr != nil {
		return perr
	}
	read, perr := s.checkoutReader(ctx, member, c)
	if perr != nil {
		return perr
	}
	var pinned []protocol.DailyPinnedFile
	c.blobs = make(map[string]string, len(p.Paths))
	rows := [][]string{{"Path", "Change", "Size"}}
	for _, name := range p.Paths {
		i := slices.IndexFunc(state.Changes, func(ch protocol.RunGitChange) bool { return ch.Path == name || ch.Renamed() && ch.OriginalPath == name })
		if i < 0 {
			return invalidParams(fmt.Sprintf("%s: %s has no change to commit", checkoutMethod, name))
		}
		ch := state.Changes[i]
		kind := changeKind(ch)
		if ch.Renamed() {
			if !slices.Contains(p.Paths, ch.Path) || !slices.Contains(p.Paths, ch.OriginalPath) {
				return invalidParams(fmt.Sprintf("%s: %s and %s are the two sides of a rename; a commit selects both", checkoutMethod, ch.OriginalPath, ch.Path))
			}
			kind = "renamed from " + ch.OriginalPath
			if name == ch.OriginalPath {
				kind = "renamed to " + ch.Path
			}
		}
		content, exists, rerr := read(name)
		if rerr != nil {
			return rerr
		}
		f := pinFile(name, content, exists)
		pinned = append(pinned, f)
		c.blobs[name] = ""
		if exists {
			c.blobs[name] = gitBlobID(content, len(state.Head) == 2*sha256.Size)
		}
		size := fmt.Sprintf("%d bytes", len(content))
		if !exists {
			size = "-"
		} else if ch.Renamed() && name == ch.OriginalPath {
			kind += ", then written again"
		}
		rows = append(rows, []string{name, kind, size})
	}
	if perr = filesHold(was, pinned...); perr != nil {
		return perr
	}
	c.p.Pin.Files = pinned
	c.card.Title, c.card.Confirm = titled("Commit to", state.Branch, "a branch"), "Commit"
	c.card.Lines = append(c.card.Lines, protocol.DailyLine{Label: "Head", Value: shortSHA(state.Head)}, protocol.DailyLine{Label: "Message", Value: p.Message})
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Files it commits", Rows: rows}
	c.card.Facts = append(headFacts(*c.p.Pin.Expected), fileFacts(pinned)...)
	return nil
}

func (s *Server) pushCard(ctx context.Context, member domain.MemberID, c *checkoutChange, was *protocol.DailyCheckoutPin) *protocol.Error {
	p := c.p
	if p.Target == nil || p.Target.HeadBranch == "" {
		return invalidParams(checkoutMethod + ": push takes target: remote, repository and head_branch")
	}
	refuse := func(branch string) *protocol.Error {
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("The Assistant does not push to %s. Open a pull request instead.", branch)}
	}
	call, err := s.runRepoAuthority(ctx, member, p.RunID, p.Repo, false, true)
	if err != nil {
		return rpcError(err)
	}
	ws, err := s.cfg.Store.GetWorkspace(ctx, call.repo.WorkspaceID)
	if err != nil {
		return rpcError(err)
	}
	for _, base := range []string{cmp.Or(ws.BaseBranch, domain.DefaultBaseBranch), call.repo.BaseBranch} {
		if p.Target.HeadBranch == base {
			return refuse(base)
		}
	}
	state, perr := s.checkoutHead(ctx, member, c, was)
	if perr != nil {
		return perr
	}
	defaultBranch, commits, err := call.native.PushRange(ctx, call.execution, runrepo.PushTarget(*p.Target), state.Head, protocol.DailyPushMaxCommits)
	switch {
	case err != nil:
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: checkoutMethod + ": read what the push adds: " + err.Error()}
	case p.Target.HeadBranch == defaultBranch:
		return refuse(defaultBranch)
	case len(commits) > protocol.DailyPushMaxCommits:
		return invalidParams("The push has more than 50 commits; a card lists at most 50.")
	case len(commits) == 0:
		return invalidParams(fmt.Sprintf("%s: nothing to push: %s at %s already holds %s", checkoutMethod, p.Target.HeadBranch, p.Target.Repository, shortSHA(state.Head)))
	}
	rows := [][]string{{"Commit", "Subject", "Author"}}
	shorts := make([]string, len(commits))
	for i, commit := range commits {
		c.p.Pin.Commits = append(c.p.Pin.Commits, commit.SHA)
		shorts[i] = commit.Short
		rows = append(rows, []string{commit.Short, commit.Subject, commit.Author})
	}
	c.card.Title, c.card.Confirm = titled("Push", state.Branch, "a branch"), "Push"
	c.card.Lines = append(c.card.Lines,
		protocol.DailyLine{Label: "Head", Value: shortSHA(state.Head)},
		protocol.DailyLine{Label: "To", Value: fmt.Sprintf("%s (%s), branch %s", p.Target.Remote, p.Target.Repository, p.Target.HeadBranch)})
	c.card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyTable, Label: "Commits it pushes", Rows: rows}
	c.card.Facts = append(headFacts(*c.p.Pin.Expected), protocol.DailyFact{Name: "commits", Label: "Commits to push", Value: strings.Join(shorts, " ")})
	return nil
}

// checkoutHead reads the branch and head of c's checkout and pins them, as
// a caller who may push to the session; with was it refuses a moved head.
func (s *Server) checkoutHead(ctx context.Context, member domain.MemberID, c *checkoutChange, was *protocol.DailyCheckoutPin) (runrepo.Status, *protocol.Error) {
	if perr := s.mayChange(ctx, member, c.run.ID, permissions.Push, permissions.Steer); perr != nil {
		return runrepo.Status{}, perr
	}
	call, err := s.runRepoAuthority(ctx, member, c.p.RunID, c.p.Repo, false, true)
	if err != nil {
		return runrepo.Status{}, rpcError(err)
	}
	state, err := call.native.Status(ctx, call.execution)
	switch {
	case err != nil:
		return state, &protocol.Error{Code: protocol.CodeUnavailable, Message: checkoutMethod + ": read the session's branch: " + err.Error()}
	case state.Detached || state.Unborn:
		return state, invalidParams(checkoutMethod + ": the session's checkout has no branch head")
	}
	head := protocol.RunGitExpected{Branch: state.Branch, Head: state.Head}
	if was != nil && (was.Expected == nil || *was.Expected != head) {
		from := "none"
		if was.Expected != nil {
			from = shortSHA(was.Expected.Head)
		}
		return state, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("Not run: the branch head moved from %s to %s.", from, shortSHA(head.Head))}
	}
	c.p.Pin.Expected = &head
	return state, nil
}

// checkoutReader checks that member may change c's checkout and returns a
// reader of its files: the content, or false for a file that does not
// exist.
func (s *Server) checkoutReader(ctx context.Context, member domain.MemberID, c *checkoutChange) (func(string) ([]byte, bool, *protocol.Error), *protocol.Error) {
	files := s.cfg.Services.Files
	if files == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: checkoutMethod + ": file editing is not enabled"}
	}
	if perr := s.mayChange(ctx, member, c.run.ID, permissions.Steer); perr != nil {
		return nil, perr
	}
	checkout, workspace, perr := s.resolveRepo(ctx, member, c.p.RunID, string(c.run.WorkspaceID), c.p.Repo)
	if perr != nil {
		return nil, perr
	}
	return func(name string) ([]byte, bool, *protocol.Error) {
		read, err := files.FilesRead(ctx, workspace, checkout, "", name, gitengine.MaxFileBytes)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, false, nil
		case errors.Is(err, gitengine.ErrCheckoutNotFound), errors.Is(err, gitengine.ErrRunMetadataNotFound), errors.Is(err, gitengine.ErrWorkspaceMismatch):
			return nil, false, filesReadError(checkoutMethod, c.p.RunID, err)
		case err != nil:
			return nil, false, invalidParams(fmt.Sprintf("%s: %s is not a file the Assistant can change", checkoutMethod, name))
		case read.Truncated:
			return nil, false, cannotShow(checkoutMethod)
		}
		return read.Content, true, nil
	}, nil
}

// pinnedFiles is the files engine of a checkout that removes and renames a
// file only while it holds its pin.
type pinnedFiles interface {
	IsVMCheckout(run domain.RunID) bool
	FilesRenamePinned(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, from, to, sum string) error
	FilesRemovePinned(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, name, sum string) error
}

// pinnedFiles is the files engine that checks run's checkout against a
// card's pins as it removes or renames a file: one on the server, as a
// VM's checkout changes in the VM.
func (s *Server) pinnedFiles(run domain.RunID) (pinnedFiles, *protocol.Error) {
	files, ok := s.cfg.Services.Files.(pinnedFiles)
	if !ok || files.IsVMCheckout(run) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: checkoutMethod + ": The Assistant removes and renames files only in a checkout on the server, not in a session's VM. Do it yourself there."}
	}
	return files, nil
}

func pinnedChangeError(run, name string, err error) *protocol.Error {
	if errors.Is(err, gitengine.ErrRevisionConflict) {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("Not run: %s changed after this card was made.", name)}
	}
	return filesWriteError(checkoutMethod, run, err)
}

// gitBlobID is the object ID git gives content as a file: SHA-256 in a
// repository of SHA-256 objects, SHA-1 otherwise.
func gitBlobID(content []byte, sha256Objects bool) string {
	h := sha1.New()
	if sha256Objects {
		h = sha256.New()
	}
	h.Write(append(fmt.Appendf(nil, "blob %d\x00", len(content)), content...))
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Server) mayChange(ctx context.Context, member domain.MemberID, run domain.RunID, caps ...permissions.Capability) *protocol.Error {
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return rpcError(err)
	}
	target, err := resolveRunTarget(ctx, s.cfg.Store, run)
	if err != nil {
		return rpcError(err)
	}
	for _, capability := range caps {
		if err = permissions.Check(capability, actor, target); err != nil {
			return checkError(checkoutMethod, err)
		}
	}
	return nil
}

// filesHold refuses files whose SHA-256 differs from the one was pinned.
func filesHold(was *protocol.DailyCheckoutPin, files ...protocol.DailyPinnedFile) *protocol.Error {
	if was == nil {
		return nil
	}
	for i, f := range files {
		if i >= len(was.Files) || was.Files[i] != f {
			return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("Not run: %s changed after this card was made.", f.Path)}
		}
	}
	if len(was.Files) != len(files) {
		return &protocol.Error{Code: protocol.CodeConflict, Message: "Not run: the files changed after this card was made."}
	}
	return nil
}

func pinFile(name string, content []byte, exists bool) protocol.DailyPinnedFile {
	f := protocol.DailyPinnedFile{Path: name}
	if exists {
		f.SHA256 = sha256Hex(content)
	}
	return f
}

func sha256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// fileFacts is the fact of a card that lists files: the file's SHA-256, or
// one SHA-256 over every listed path and its SHA-256.
func fileFacts(files []protocol.DailyPinnedFile) []protocol.DailyFact {
	if len(files) == 1 || len(files) == 2 && files[1].SHA256 == "" {
		return []protocol.DailyFact{{Name: "file_sha256", Label: "SHA-256 of " + truncatedPath(files[0].Path), Value: cmp.Or(cardDigest(files[0].SHA256), "no file")}}
	}
	var list bytes.Buffer
	for _, f := range files {
		fmt.Fprintf(&list, "%s\x00%s\n", f.Path, f.SHA256)
	}
	return []protocol.DailyFact{{Name: "files_sha256", Label: "SHA-256 of the listed files", Value: cardDigest(sha256Hex(list.Bytes()))}}
}

func headFacts(head protocol.RunGitExpected) []protocol.DailyFact {
	return []protocol.DailyFact{{Name: "branch", Label: "Branch", Value: head.Branch}, {Name: "head", Label: "Head commit", Value: cardCommit(head.Head)}}
}

// truncatedPath fits a path into a fact's label, keeping its end.
func truncatedPath(name string) string {
	if r := []rune(name); len(r) > 30 {
		return "…" + string(r[len(r)-29:])
	}
	return name
}

// titled is verb and name as a card's title, or verb and fallback when
// name is too long for one: the card names it in full below.
func titled(verb, name, fallback string) string {
	if title := verb + " " + name; utf8.RuneCountInString(title) <= 120 {
		return title
	}
	return verb + " " + fallback
}

// diffLines is text's lines for a unified diff, each with its newline; a
// last line without one carries git's marker for that.
func diffLines(text string) []string {
	lines := strings.SplitAfter(text, "\n")
	if last := lines[len(lines)-1]; last == "" {
		lines = lines[:len(lines)-1]
	} else {
		lines[len(lines)-1] = last + "\n\\ No newline at end of file\n"
	}
	return lines
}

func textFile(content []byte) bool {
	return utf8.Valid(content) && bytes.IndexByte(content, 0) < 0
}

func shortSHA(sha string) string {
	return sha[:min(len(sha), 12)]
}

// cardDigest is a SHA-256 hex digest, or a container id, as a card shows
// and compares it: 32 hex digits, under the secret screen's 48-character
// run.
func cardDigest(sha string) string {
	return sha[:min(len(sha), 32)]
}

// cardCommit is a commit id as a card shows it: a SHA-1 id whole, a
// SHA-256 id as its first 40 hex digits, under the secret screen's
// 48-character run. What runs compares the whole id from its params.
func cardCommit(sha string) string {
	return sha[:min(len(sha), 40)]
}

func changeKind(ch protocol.RunGitChange) string {
	switch {
	case ch.Untracked || ch.Index == "A":
		return "added"
	case ch.Index == "D" || ch.Worktree == "D":
		return "deleted"
	case ch.OriginalPath != "":
		return "renamed"
	}
	return "modified"
}
