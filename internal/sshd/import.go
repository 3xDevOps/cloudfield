package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/portable"
	"github.com/3xDevOps/cloudfield/internal/preference"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodMemberImport, permissions.View, nil, preferenceMethod(func(s *Server, prefs PreferenceService, ctx context.Context, m domain.MemberID, p protocol.MemberImportParams) (any, error) {
		return s.memberImport(ctx, prefs, m, p)
	}))
}

// memberImport adds the file's preferences and notes as the caller's own,
// through the services that check them, in workspaces matched by name
// among those the caller reaches. Nothing in the file names a member, a
// session or an id. A dry run reports the same outcomes and writes
// nothing.
func (s *Server) memberImport(ctx context.Context, prefs PreferenceService, member domain.MemberID, p protocol.MemberImportParams) (protocol.MemberImportResult, error) {
	const method = protocol.MethodMemberImport
	include, err := portable.Select(p.Only)
	if err != nil {
		return protocol.MemberImportResult{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": " + err.Error()}
	}
	f, leftAlone, err := portable.Read(p.Content)
	if err != nil {
		return protocol.MemberImportResult{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": " + err.Error()}
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return protocol.MemberImportResult{}, err
	}
	reached, err := s.reachableWorkspaces(ctx, actor)
	if err != nil {
		return protocol.MemberImportResult{}, err
	}
	byName, byID := map[string][]domain.WorkspaceID{}, map[string]string{}
	for _, w := range reached {
		byName[w.Name] = append(byName[w.Name], w.ID)
		byID[string(w.ID)] = w.Name
	}
	// workspace is the id the file's name maps to, or why there is none;
	// a name the caller cannot reach reads the same whether it exists. Only
	// the caller's own mapping may name a workspace by id, since names are
	// not unique.
	workspace := func(old string) (string, domain.WorkspaceID, string) {
		name := old
		if to, ok := p.Workspaces[old]; ok {
			if mapped, isID := byID[to]; isID {
				return mapped, domain.WorkspaceID(to), ""
			}
			name = to
		}
		switch ids := byName[name]; len(ids) {
		case 0:
			return name, "", fmt.Sprintf("no workspace named %q that you reach", name)
		case 1:
			return name, ids[0], ""
		default:
			return name, "", fmt.Sprintf("%d workspaces you reach are named %q; pick one by id with --workspace %s=<id> (cloudfield workspace list shows ids)",
				len(ids), name, old)
		}
	}
	sum := sha256.Sum256(p.Content)
	out := protocol.MemberImportResult{SHA256: hex.EncodeToString(sum[:]), ExportedAt: f.ExportedAt, Version: f.Version,
		Items: []protocol.MemberImportItem{}, LeftAlone: append([]string{}, leftAlone...)}
	if include[portable.SectionPreferences] {
		items, perr := importPreferences(ctx, prefs, member, f.Preferences, workspace, p.DryRun)
		if perr != nil {
			return protocol.MemberImportResult{}, perr
		}
		out.Items = append(out.Items, items...)
	}
	if include[portable.SectionNotes] {
		svc, perr := s.memory(method)
		if perr != nil {
			return protocol.MemberImportResult{}, perr
		}
		out.Items = append(out.Items, importNotes(ctx, svc, member, f.Notes, workspace, p.DryRun)...)
	}
	return out, nil
}

type workspaceMatch func(name string) (mapped string, id domain.WorkspaceID, miss string)

func importPreferences(ctx context.Context, prefs PreferenceService, member domain.MemberID, list []portable.Preference, workspace workspaceMatch, dryRun bool) ([]protocol.MemberImportItem, error) {
	saved, err := prefs.List(ctx, member, protocol.PreferenceListParams{IncludeDisabled: true})
	if err != nil {
		return nil, err
	}
	type key struct{ workspace, text string }
	have := map[key]bool{}
	for _, pref := range saved.Preferences {
		have[key{pref.WorkspaceID, pref.Text}] = true
	}
	count := len(saved.Preferences)
	items := make([]protocol.MemberImportItem, 0, len(list))
	for i, pref := range list {
		it := protocol.MemberImportItem{Item: fmt.Sprintf("preference %d", i+1), Text: pref.Text, Workspace: pref.Workspace, Enabled: pref.Enabled}
		var id domain.WorkspaceID
		var miss string
		if pref.Workspace != "" {
			it.Workspace, id, miss = workspace(pref.Workspace)
		}
		switch reason := pref.Secret(); {
		case reason != "":
			it.Text, it.Outcome, it.Reason = "", protocol.ImportLeave, reason
		case miss != "":
			it.Outcome, it.Reason = protocol.ImportLeave, miss
		case !dryRun:
			res, addErr := prefs.Add(ctx, member, pref.Text, string(id), protocol.PreferenceSourceImport, "", pref.Enabled)
			switch {
			case addErr == nil:
				it.Outcome, it.ID = protocol.ImportAdd, res.Preference.ID
			case rpcError(addErr).Code == protocol.CodeConflict:
				it.Outcome, it.Reason = protocol.ImportSkip, "already saved"
			default:
				it.Outcome, it.Reason = protocol.ImportLeave, rpcError(addErr).Message
			}
		default:
			text, cleanErr := preference.Clean(pref.Text)
			k := key{string(id), text}
			switch {
			case cleanErr != nil:
				it.Outcome, it.Reason = protocol.ImportLeave, rpcError(cleanErr).Message
			case have[k]:
				it.Outcome, it.Reason = protocol.ImportSkip, "already saved"
			case count >= store.MaxPreferences:
				it.Outcome, it.Reason = protocol.ImportLeave, store.ErrPreferenceCap.Error()
			default:
				it.Outcome, have[k] = protocol.ImportAdd, true
				count++
			}
		}
		items = append(items, it)
	}
	return items, nil
}

func importNotes(ctx context.Context, svc MemoryService, member domain.MemberID, list []portable.Note, workspace workspaceMatch, dryRun bool) []protocol.MemberImportItem {
	type key struct {
		workspace domain.WorkspaceID
		hash      string
	}
	planned := map[key]bool{}
	items := make([]protocol.MemberImportItem, 0, len(list))
	for i, n := range list {
		it := protocol.MemberImportItem{Item: fmt.Sprintf("note %d", i+1), Text: n.Text, Kind: n.Kind, PinnedForMe: n.PinnedForMe}
		var id domain.WorkspaceID
		var miss string
		it.Workspace, id, miss = workspace(n.Workspace)
		params := protocol.MemoryAddParams{WorkspaceID: string(id), Kind: n.Kind, Scope: n.Scope, Text: n.Text, Files: n.Files}
		switch reason := n.Secret(); {
		case reason != "":
			it.Text, it.Outcome, it.Reason = "", protocol.ImportLeave, reason
		case miss != "":
			it.Outcome, it.Reason = protocol.ImportLeave, miss
		case !dryRun:
			res, err := svc.Add(ctx, member, params)
			switch {
			case err != nil:
				it.Outcome, it.Reason = protocol.ImportLeave, rpcError(err).Message
			case res.Duplicate:
				it.Outcome, it.Reason, it.ID = protocol.ImportSkip, "already a note", res.Item.ID
			default:
				it.Outcome, it.ID = protocol.ImportAdd, res.Item.ID
			}
		default:
			dup, err := svc.Check(ctx, member, params)
			k := key{id, store.MemoryHash(n.Text)}
			switch {
			case err != nil:
				it.Outcome, it.Reason = protocol.ImportLeave, rpcError(err).Message
			case dup != "" || planned[k]:
				it.Outcome, it.Reason, it.ID = protocol.ImportSkip, "already a note", dup
			default:
				it.Outcome, planned[k] = protocol.ImportAdd, true
			}
		}
		items = append(items, it)
	}
	return items
}
