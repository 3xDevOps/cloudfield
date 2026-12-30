package sshd

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/portable"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// homeRefusal is why the caller may not use their own home, as home.*
// refuses it, or nil when they may.
func (s *Server) homeRefusal(actor permissions.Actor) *protocol.Error {
	if err := permissions.Check(permissions.Launch, actor, permissions.Target{}); err != nil {
		return &protocol.Error{Code: protocol.CodeDenied, Message: err.Error()}
	}
	if s.cfg.Homes == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "persistent homes are not enabled"}
	}
	return nil
}

// agentFilesAllowed refuses agent files to a caller who may not use their
// home.
func (s *Server) agentFilesAllowed(method string, actor permissions.Actor) error {
	refusal := s.homeRefusal(actor)
	switch {
	case refusal == nil:
		return nil
	case refusal.Code == protocol.CodeDenied:
		return &protocol.Error{Code: refusal.Code, Message: method + ": agent files: " + refusal.Message}
	}
	return &protocol.Error{Code: refusal.Code, Message: method + ": " + refusal.Message}
}

// agentRoot is the agent's directory, relative to the home.
func agentRoot(agent string) string {
	p, _ := harness.Lookup(agent)
	return harness.HomeRelative(p.LocalRoot)
}

// homeFailure is err as the reply carries it: a refusal names only
// home-relative paths, anything else no path at all.
func homeFailure(err error) error {
	var refusal *memberhome.HomeError
	if errors.As(err, &refusal) {
		return &protocol.Error{Code: configError(refusal.Err).Code, Message: refusal.Reason}
	}
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: configFailureDetail(err)}
}

// fileReason is homeFailure's message for the agent file at p, with the
// path the home names bare at its start, p or one of its folders, in Go's
// quoted form, as an import reason gives every value from the file.
func fileReason(p string, err error) string {
	msg := rpcError(homeFailure(err)).Message
	for q := p; q != "."; q = path.Dir(q) {
		if rest, ok := strings.CutPrefix(msg, q+" "); ok {
			return strconv.Quote(q) + " " + rest
		}
	}
	return msg
}

// exportAgentFiles adds the caller's files on the slots asked for to f,
// read from their own home only. Nothing off a slot is opened, a symlink
// is never followed, and a file the home refuses, that is too large or
// binary, or in which the scanner finds something is left out by label.
func (s *Server) exportAgentFiles(ctx context.Context, member domain.MemberID, f *portable.File, files, memory bool) error {
	w := &slotWalk{s: s, member: member, f: f, before: len(f.LeftOut)}
	for _, slot := range portable.Slots {
		if slot.Memory && memory || !slot.Memory && files {
			if err := w.walk(ctx, slot, "", strings.Split(slot.Pattern, "/")); err != nil {
				return err
			}
		}
	}
	return nil
}

// slotWalk reads slot files into f, holding at most what one export file
// can: it stops with an error past MaxFileItems entries or MaxBytes of
// content, before reading more. before is how many left_out records f
// held when the walk began.
type slotWalk struct {
	s      *Server
	member domain.MemberID
	f      *portable.File
	bytes  int64
	before int
}

func (w *slotWalk) over(size int64) error {
	if len(w.f.Files)+len(w.f.LeftOut)-w.before >= portable.MaxFileItems {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: more than %d agent files match the allow list", protocol.MethodMemberExport, portable.MaxFileItems)}
	}
	if w.bytes+size > portable.MaxBytes {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: the agent files are over the %d-byte limit of an export file; export without --agent-files or --agent-memory", protocol.MethodMemberExport, portable.MaxBytes)}
	}
	return nil
}

// refused is why the home refused a file, naming no path.
func refused(err error) string {
	if errors.Is(err, memberhome.ErrConfigDenied) {
		return "refused: only regular files and folders are read, and symlinks or hard links are never followed"
	}
	return "could not be read"
}

func (w *slotWalk) walk(ctx context.Context, slot portable.Slot, rel string, rest []string) error {
	root := agentRoot(slot.Agent)
	entries, err := w.s.cfg.Homes.HomeTreeExisting(ctx, w.member, path.Join(root, rel))
	var refusal *memberhome.HomeError
	switch {
	case errors.Is(err, memberhome.ErrConfigNotFound):
		return nil
	case errors.As(err, &refusal):
		w.f.Leave(portable.Label(slot.Agent, cmp.Or(rel, ".")), refused(err))
		return nil
	case err != nil:
		return homeFailure(err)
	}
	for _, e := range entries {
		if !portable.MatchName(rest[0], e.Name) || e.Kind == "dir" && len(rest) == 1 || e.Kind == "file" && len(rest) > 1 {
			continue
		}
		name := path.Join(rel, e.Name)
		if e.Kind == "dir" {
			if err := w.walk(ctx, slot, name, rest[1:]); err != nil {
				return err
			}
			continue
		}
		var size int64
		if e.Kind == "file" && e.Size <= portable.MaxAgentFileBytes {
			size = e.Size
		}
		if err := w.over(size); err != nil {
			return err
		}
		label := portable.Label(slot.Agent, name)
		if e.Kind == "link" {
			w.f.Leave(label, "symlink, not followed")
			continue
		}
		if size != e.Size {
			w.f.Leave(label, "over the 256 KiB limit")
			continue
		}
		content, err := w.s.cfg.Homes.HomeReadExisting(w.member, path.Join(root, name), portable.MaxAgentFileBytes)
		if err == nil {
			if overErr := w.over(int64(len(content))); overErr != nil {
				return overErr
			}
		}
		switch {
		case errors.Is(err, memberhome.ErrConfigTooLarge):
			w.f.Leave(label, "over the 256 KiB limit")
		case errors.As(err, &refusal):
			w.f.Leave(label, refused(err))
		case err != nil:
			return homeFailure(err)
		default:
			w.bytes += int64(len(content))
			w.f.AddAgentFile(slot.Agent, name, content)
		}
	}
	return nil
}

// planFiles plans each agent file of the file, with its content by item.
// One whose part was not opted into is left out; the rest go to their
// slot's path in the caller's home and never over a different file
// without overwrite.
func (s *Server) planFiles(member domain.MemberID, list []portable.AgentFile, p protocol.MemberImportParams) ([]protocol.MemberImportItem, map[string][]byte) {
	items := make([]protocol.MemberImportItem, 0, len(list))
	contents := map[string][]byte{}
	for i, a := range list {
		slot, _ := portable.SlotOf(a.Agent, a.Path)
		content := a.Content()
		it := protocol.MemberImportItem{Item: fmt.Sprintf("file %d", i+1), Path: path.Join(agentRoot(a.Agent), a.Path),
			Size: len(content), SHA256: a.SHA256, Memory: slot.Memory}
		reason, frontmatter := a.Secret(), a.Frontmatter()
		switch {
		case reason != "":
			it = hidden(it, reason)
		case frontmatter != "":
			it.Outcome, it.Reason = protocol.ImportLeave, frontmatter
		case slot.Memory && !p.AgentMemory:
			it.Outcome, it.Reason = protocol.ImportLeave, "agent memory; add --agent-memory to write it"
		case !slot.Memory && !p.AgentFiles:
			it.Outcome, it.Reason = protocol.ImportLeave, "an agent file; add --agent-files to write it"
		case len(content) > portable.MaxAgentFileBytes:
			it.Outcome, it.Reason = protocol.ImportLeave, "over the 256 KiB limit"
		case portable.Binary(content):
			it.Outcome, it.Reason = protocol.ImportLeave, "binary file"
		default:
			s.planWrite(member, &it, content, p.Overwrite)
		}
		if it.Outcome == protocol.ImportAdd {
			contents[it.Item] = content
		}
		items = append(items, it)
	}
	return items, contents
}

// planWrite plans content at it.Path in the caller's home: added where
// nothing is, skipped where the same bytes are, and over a different text
// file only with overwrite, recording the SHA-256 it replaces.
func (s *Server) planWrite(member domain.MemberID, it *protocol.MemberImportItem, content []byte, overwrite bool) {
	have, err := s.cfg.Homes.HomeReadExisting(member, it.Path, memberhome.ConfigMaxFileBytes)
	switch {
	case errors.Is(err, memberhome.ErrConfigNotFound):
		it.Outcome = protocol.ImportAdd
	case err != nil:
		it.Outcome, it.Reason = protocol.ImportLeave, fileReason(it.Path, err)
	case bytes.Equal(have, content):
		it.Outcome, it.Reason = protocol.ImportSkip, "already there"
	case portable.Binary(have):
		it.Outcome, it.Reason = protocol.ImportLeave, "the file already there is binary or not valid UTF-8, so import does not replace it"
	case !overwrite:
		it.Outcome, it.Reason = protocol.ImportLeave, "a different file is already there; --overwrite replaces it"
	default:
		sum := sha256.Sum256(have)
		it.Outcome, it.Replaces = protocol.ImportAdd, hex.EncodeToString(sum[:])
	}
}

// writeFile writes one planned file through the home's own writers, which
// follow no symlink, own what they create like the home and create only
// where nothing is. A replace goes through the editor writer, which keeps
// the file's mode and replaces only the content the preview showed; a new
// recipe is created mode 0755, as cloudfield env draft creates it.
func (s *Server) writeFile(member domain.MemberID, it *protocol.MemberImportItem, content []byte) {
	var err error
	if it.Item == portable.SectionRecipe && it.Replaces == "" {
		err = s.cfg.Homes.HomeUpload(member, it.Path, content, false, 0o755)
	} else {
		_, err = s.cfg.Homes.HomeWrite(member, it.Path, content, it.Replaces)
	}
	if err != nil {
		it.Outcome, it.Reason = protocol.ImportLeave, fileReason(it.Path, err)
	}
}
