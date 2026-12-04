package sshd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/portable"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodMemberExport, permissions.View, nil, preferenceMethod(func(s *Server, prefs PreferenceService, ctx context.Context, m domain.MemberID, p protocol.MemberExportParams) (any, error) {
		return s.memberExport(ctx, prefs, m, p)
	}))
}

// memberExport builds the caller's portable file in memory and returns it;
// nothing is written on the server. Preferences and notes are read as the
// caller reads them: a workspace they no longer reach does not exist.
func (s *Server) memberExport(ctx context.Context, prefs PreferenceService, member domain.MemberID, p protocol.MemberExportParams) (protocol.MemberExportResult, error) {
	const method = protocol.MethodMemberExport
	include, err := portable.Select(p.Only)
	if err != nil {
		return protocol.MemberExportResult{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": " + err.Error()}
	}
	if len(p.Only) == 0 && !p.Recipe {
		delete(include, portable.SectionRecipe)
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return protocol.MemberExportResult{}, err
	}
	if p.AgentFiles || p.AgentMemory {
		if deniedErr := s.agentFilesAllowed(method, actor); deniedErr != nil {
			return protocol.MemberExportResult{}, deniedErr
		}
		include[portable.SectionFiles] = true
	}
	var noRecipe string
	if refusal := s.homeRefusal(actor); include[portable.SectionRecipe] && refusal != nil {
		delete(include, portable.SectionRecipe)
		if len(p.Only) > 0 {
			noRecipe = refusal.Message
		}
	}
	reached, err := s.reachableWorkspaces(ctx, actor)
	if err != nil {
		return protocol.MemberExportResult{}, err
	}
	names := make(map[domain.WorkspaceID]string, len(reached))
	for _, w := range reached {
		names[w.ID] = w.Name
	}
	f := portable.New(time.Now(), s.cfg.release, include)
	if include[portable.SectionPreferences] {
		list, listErr := prefs.List(ctx, member, protocol.PreferenceListParams{IncludeDisabled: true})
		if listErr != nil {
			return protocol.MemberExportResult{}, listErr
		}
		for _, pref := range list.Preferences {
			item := "preference added " + pref.CreatedAt.Format(time.DateOnly)
			name, ok := names[domain.WorkspaceID(pref.WorkspaceID)]
			if pref.WorkspaceID != "" && !ok {
				f.Leave(item, "its workspace is not one you reach")
				continue
			}
			f.AddPreference(item, portable.Preference{Text: pref.Text, Enabled: pref.Enabled, Workspace: name})
		}
	}
	if include[portable.SectionNotes] {
		svc, perr := s.memory(method)
		if perr != nil {
			return protocol.MemberExportResult{}, perr
		}
		notes, typedErr := svc.Typed(ctx, member)
		if typedErr != nil {
			return protocol.MemberExportResult{}, typedErr
		}
		for _, n := range notes {
			// Access can change between the two reads.
			name, ok := names[n.WorkspaceID]
			if !ok {
				continue
			}
			f.AddNote(fmt.Sprintf("%s note in %s, added %s", n.Kind, name, n.CreatedAt.Format(time.DateOnly)), portable.Note{
				Workspace: name, Kind: string(n.Kind), Text: n.Body, Files: n.Files, Scope: string(n.Scope),
				PinnedForMe: n.PinnedAt != nil && n.PinnedBy == member && n.Scope == store.MemoryScopeMember,
			})
		}
	}
	if include[portable.SectionFiles] {
		if filesErr := s.exportAgentFiles(ctx, member, f, p.AgentFiles, p.AgentMemory); filesErr != nil {
			return protocol.MemberExportResult{}, filesErr
		}
	}
	if noRecipe != "" {
		f.Leave(recipeLabel, noRecipe)
	}
	if include[portable.SectionRecipe] {
		if recipeErr := s.exportRecipe(member, f); recipeErr != nil {
			return protocol.MemberExportResult{}, recipeErr
		}
	}
	if p.AgentMemory {
		f.NeverIncluded = portable.NeverIncludedWithAgentMemory
	}
	b, err := f.Encode()
	if tooLarge := (*portable.TooLargeError)(nil); errors.As(err, &tooLarge) {
		return protocol.MemberExportResult{}, &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": " + err.Error()}
	}
	if err != nil {
		return protocol.MemberExportResult{}, err
	}
	out := protocol.MemberExportResult{Size: len(b), Sections: []string{}, Preferences: len(f.Preferences), Notes: len(f.Notes),
		Scan: f.Scan, LeftOut: f.LeftOut, NeverIncluded: f.NeverIncluded}
	for _, section := range portable.Sections {
		if include[section] {
			out.Sections = append(out.Sections, section)
		}
	}
	if include[portable.SectionFiles] {
		out.Sections = append(out.Sections, portable.SectionFiles)
	}
	inWorkspace := map[string]bool{}
	for _, n := range f.Notes {
		inWorkspace[n.Workspace] = true
	}
	out.NoteWorkspaces = len(inWorkspace)
	for _, a := range f.Files {
		slot, _ := portable.SlotOf(a.Agent, a.Path)
		out.Files = append(out.Files, protocol.MemberExportFile{Label: portable.Label(a.Agent, a.Path), Size: len(a.Content()), Memory: slot.Memory})
	}
	if f.Recipe != nil {
		out.Recipe = &protocol.MemberExportFile{Label: recipeLabel, Size: len(f.Recipe.Content())}
	}
	if !p.DryRun {
		sum := sha256.Sum256(b)
		out.Content, out.SHA256 = b, hex.EncodeToString(sum[:])
	}
	return out, nil
}
