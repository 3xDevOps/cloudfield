package sshd

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/portable"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodMemberExport, permissions.View, nil, preferenceMethod(func(s *Server, prefs PreferenceService, ctx context.Context, m domain.MemberID, p protocol.MemberExportParams) (any, error) {
		return s.memberExport(ctx, prefs, m, p)
	}))
}

// noteKinds is the version-1 kind of an item no note made.
var noteKinds = map[store.KnowledgeType]store.MemoryKind{
	store.KnowledgeRule: store.MemoryConvention, store.KnowledgeDecision: store.MemoryDecision,
	store.KnowledgeFact: store.MemoryGotcha, store.KnowledgeLesson: store.MemoryGotcha,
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
			kind := cmp.Or(n.NoteKind, noteKinds[n.Type])
			item := fmt.Sprintf("%s note in %s, added %s", kind, name, n.CreatedAt.Format(time.DateOnly))
			// A note's copy names whoever pinned it for themselves, who may
			// be an admin; the note is still its author's, as before.
			foreign := false
			if n.NoteKind == "" && n.ScopeKind == store.KnowledgeScopeMember {
				holder, survivorErr := s.survivor(ctx, domain.MemberID(n.ScopeRef))
				if survivorErr != nil {
					return protocol.MemberExportResult{}, survivorErr
				}
				foreign = holder != member
			}
			switch {
			case foreign:
				f.Leave(item, "it is for another member; a version-1 member note is its holder's own")
			case n.Directive:
				f.Leave(item, "it is a directive, which expires; version 1 has no expiry")
			case n.ScopeKind != store.KnowledgeScopeWorkspace && n.ScopeKind != store.KnowledgeScopeMember:
				f.Leave(item, fmt.Sprintf("its scope is %s; version 1 holds only workspace and member notes", n.ScopeKind))
			case len(n.Current.Body) > protocol.MemoryMaxBodyBytes:
				f.Leave(item, fmt.Sprintf("its text is %d bytes; version 1 holds at most %d", len(n.Current.Body), protocol.MemoryMaxBodyBytes))
			default:
				f.AddNote(item, portable.Note{
					Workspace: name, Kind: string(kind), Text: n.Current.Body, Files: n.Current.Files, Scope: string(n.ScopeKind),
					PinnedForMe: n.PinnedAt != nil && n.PinnedBy == member && n.ScopeKind == store.KnowledgeScopeMember,
				})
			}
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
