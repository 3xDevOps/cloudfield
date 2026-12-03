package sshd

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/portable"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// agentFilesAllowed refuses agent files to a caller who may not use their
// home, as home.* refuses them.
func (s *Server) agentFilesAllowed(method string, actor permissions.Actor) error {
	if err := permissions.Check(permissions.Launch, actor, permissions.Target{}); err != nil {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": agent files: " + err.Error()}
	}
	if s.cfg.Homes == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: method + ": persistent homes are not enabled"}
	}
	return nil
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

// exportAgentFiles adds the caller's files on the slots asked for to f,
// read from their own home only. Nothing off a slot is opened, a symlink
// is never followed, and a file the home refuses, that is too large or
// binary, or in which the scanner finds something is left out by label.
func (s *Server) exportAgentFiles(ctx context.Context, member domain.MemberID, f *portable.File, files, memory bool) error {
	for _, slot := range portable.Slots {
		if slot.Memory && memory || !slot.Memory && files {
			if err := s.walkSlot(ctx, member, f, slot, "", strings.Split(slot.Pattern, "/")); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) walkSlot(ctx context.Context, member domain.MemberID, f *portable.File, slot portable.Slot, rel string, rest []string) error {
	root := agentRoot(slot.Agent)
	entries, err := s.cfg.Homes.HomeTree(ctx, member, path.Join(root, rel))
	var refusal *memberhome.HomeError
	switch {
	case errors.Is(err, memberhome.ErrConfigNotFound):
		return nil
	case errors.As(err, &refusal):
		f.Leave(portable.Label(slot.Agent, cmp.Or(rel, ".")), refusal.Reason)
		return nil
	case err != nil:
		return homeFailure(err)
	}
	for _, e := range entries {
		if !portable.MatchName(rest[0], e.Name) {
			continue
		}
		name := path.Join(rel, e.Name)
		switch {
		case e.Kind == "link":
			f.Leave(portable.Label(slot.Agent, name), "symlink, not followed")
		case e.Kind == "dir" && len(rest) > 1:
			if err := s.walkSlot(ctx, member, f, slot, name, rest[1:]); err != nil {
				return err
			}
		case e.Kind != "file" || len(rest) > 1:
		case len(f.Files)+len(f.LeftOut) >= portable.MaxFileItems:
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: more than %d agent files match the allow list", protocol.MethodMemberExport, portable.MaxFileItems)}
		case e.Size > portable.MaxAgentFileBytes:
			f.Leave(portable.Label(slot.Agent, name), "over the 256 KiB limit")
		default:
			content, err := s.cfg.Homes.HomeDownload(member, path.Join(root, name))
			switch {
			case errors.As(err, &refusal):
				f.Leave(portable.Label(slot.Agent, name), refusal.Reason)
			case err != nil:
				return homeFailure(err)
			case len(content) > portable.MaxAgentFileBytes:
				f.Leave(portable.Label(slot.Agent, name), "over the 256 KiB limit")
			default:
				f.AddAgentFile(slot.Agent, name, content)
			}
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
		reason := a.Secret()
		switch {
		case reason != "":
			it = hidden(it, reason)
		case slot.Memory && !p.AgentMemory:
			it.Outcome, it.Reason = protocol.ImportLeave, "agent memory; add --agent-memory to write it"
		case !slot.Memory && !p.AgentFiles:
			it.Outcome, it.Reason = protocol.ImportLeave, "an agent file; add --agent-files to write it"
		case len(content) > portable.MaxAgentFileBytes:
			it.Outcome, it.Reason = protocol.ImportLeave, "over the 256 KiB limit"
		case bytes.IndexByte(content, 0) >= 0:
			it.Outcome, it.Reason = protocol.ImportLeave, "binary file"
		default:
			have, err := s.cfg.Homes.HomeDownload(member, it.Path)
			switch {
			case errors.Is(err, memberhome.ErrConfigNotFound):
				it.Outcome = protocol.ImportAdd
			case err != nil:
				it.Outcome, it.Reason = protocol.ImportLeave, rpcError(homeFailure(err)).Message
			case bytes.Equal(have, content):
				it.Outcome, it.Reason = protocol.ImportSkip, "already there"
			case !p.Overwrite:
				it.Outcome, it.Reason = protocol.ImportLeave, "a different file is already there; --overwrite replaces it"
			default:
				it.Outcome, it.Replace = protocol.ImportAdd, true
			}
		}
		if it.Outcome == protocol.ImportAdd {
			contents[it.Item] = content
		}
		items = append(items, it)
	}
	return items, contents
}

// writeFile writes one planned agent file through the home's own writer,
// which follows no symlink and owns what it creates like the home.
func (s *Server) writeFile(member domain.MemberID, it *protocol.MemberImportItem, content []byte) {
	if err := s.cfg.Homes.HomeUpload(member, it.Path, content, it.Replace); err != nil {
		it.Outcome, it.Reason = protocol.ImportLeave, rpcError(homeFailure(err)).Message
	}
}
