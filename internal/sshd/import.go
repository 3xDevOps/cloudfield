package sshd

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/portable"
	"github.com/cloudfield-ai/cloudfield/internal/preference"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodMemberImport, permissions.View, nil, preferenceMethod(func(s *Server, prefs PreferenceService, ctx context.Context, m domain.MemberID, p protocol.MemberImportParams) (any, error) {
		return s.memberImport(ctx, prefs, m, p)
	}))
}

// memberImport adds the file's preferences and notes as the caller's own,
// through the services that check them, in workspaces matched by name
// among those the caller reaches. Nothing in the file names a member, a
// session or an id. Every call plans each item as a preview; a write
// carries the plan digest of the preview it follows and is refused when
// the plan has changed since, so nothing is written that was not shown.
func (s *Server) memberImport(ctx context.Context, prefs PreferenceService, member domain.MemberID, p protocol.MemberImportParams) (protocol.MemberImportResult, error) {
	const method = protocol.MethodMemberImport
	invalid := func(msg string) error {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": " + msg}
	}
	include, err := portable.Select(p.Only)
	if err != nil {
		return protocol.MemberImportResult{}, invalid(err.Error())
	}
	if !p.DryRun && p.Plan == "" {
		return protocol.MemberImportResult{}, invalid("a write needs the plan of its preview; preview first with dry_run")
	}
	f, leftAlone, err := portable.Read(p.Content, p.Recipe)
	if err != nil {
		return protocol.MemberImportResult{}, invalid(err.Error())
	}
	leaveOut, err := leaveOutNames(f, include, p)
	if err != nil {
		return protocol.MemberImportResult{}, invalid(err.Error())
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	if err != nil {
		return protocol.MemberImportResult{}, err
	}
	if p.AgentFiles || p.AgentMemory {
		if deniedErr := s.agentFilesAllowed(method, actor); deniedErr != nil {
			return protocol.MemberImportResult{}, deniedErr
		}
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
		if leaveOut[old] {
			return old, "", fmt.Sprintf("you chose to leave out workspace %q", old)
		}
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
			return name, "", fmt.Sprintf("%d workspaces you reach are named %q; pick one by id with --workspace %q=<id> (cloudfield workspace list shows ids)",
				len(ids), name, old)
		}
	}
	sum := sha256.Sum256(p.Content)
	out := protocol.MemberImportResult{SHA256: hex.EncodeToString(sum[:]), ExportedAt: f.ExportedAt, Version: f.Version,
		Items: []protocol.MemberImportItem{}, LeftAlone: []string{}}
	for _, key := range leftAlone {
		if portable.Secret(key) != "" {
			out.LeftAloneFlagged++
			continue
		}
		out.LeftAlone = append(out.LeftAlone, key)
	}
	var notes MemoryService
	if include[portable.SectionPreferences] {
		items, perr := planPreferences(ctx, prefs, member, f.Preferences, workspace)
		if perr != nil {
			return protocol.MemberImportResult{}, perr
		}
		out.Items = append(out.Items, items...)
	}
	if include[portable.SectionNotes] {
		var perr *protocol.Error
		if notes, perr = s.memory(method); perr != nil {
			return protocol.MemberImportResult{}, perr
		}
		out.Items = append(out.Items, planNotes(ctx, notes, member, f.Notes, workspace, s.memberName(ctx, actor))...)
	}
	files, contents := s.planFiles(member, f.Files, p)
	out.Items = append(out.Items, files...)
	if f.Recipe != nil && include[portable.SectionRecipe] {
		it, content := s.planRecipe(member, f.Recipe, s.homeRefusal(actor), p.Overwrite)
		if it.Outcome == protocol.ImportAdd {
			contents[it.Item] = content
		}
		out.Items = append(out.Items, it)
	}
	var chosen []string
	for name := range leaveOut {
		chosen = append(chosen, name)
	}
	slices.Sort(chosen)
	plan, err := json.Marshal(struct {
		Items    []protocol.MemberImportItem
		LeaveOut []string
	}{out.Items, chosen})
	if err != nil {
		return protocol.MemberImportResult{}, err
	}
	digest := sha256.Sum256(plan)
	out.Plan = hex.EncodeToString(digest[:])
	if p.DryRun {
		return out, nil
	}
	if p.Plan != out.Plan {
		return protocol.MemberImportResult{}, &protocol.Error{Code: protocol.CodeConflict,
			Message: method + ": what this server would do changed since the preview, so nothing was imported; run the import again to see the new preview"}
	}
	for i := range out.Items {
		it := &out.Items[i]
		switch content, file := contents[it.Item]; {
		case it.Outcome != protocol.ImportAdd:
		case it.Item == portable.SectionRecipe && p.RecipeSHA256 != it.SHA256:
			it.Outcome, it.Reason = protocol.ImportLeave, "not written: the client that confirmed this import did not show this recipe (no matching recipe_sha256); import it with a current cloudfield"
		case file:
			s.writeFile(member, it, content)
		default:
			s.importItem(ctx, prefs, notes, member, it)
		}
	}
	return out, nil
}

// leaveOutNames is p's leave_out as a set, refusing an entry that is
// empty, repeated, also mapped, or the workspace of no item in the
// sections imported: a typo or a case slip would otherwise import what the
// person meant to leave out. Refusals name the entry by position, never by
// its text.
func leaveOutNames(f *portable.File, include map[string]bool, p protocol.MemberImportParams) (map[string]bool, error) {
	inFile := map[string]bool{}
	if include[portable.SectionPreferences] {
		for _, pref := range f.Preferences {
			inFile[pref.Workspace] = true
		}
	}
	if include[portable.SectionNotes] {
		for _, n := range f.Notes {
			inFile[n.Workspace] = true
		}
	}
	set := map[string]bool{}
	for i, name := range p.LeaveOut {
		_, mapped := p.Workspaces[name]
		switch {
		case name == "":
			return nil, fmt.Errorf("leave_out entry %d is empty", i+1)
		case set[name]:
			return nil, fmt.Errorf("leave_out entry %d repeats an earlier one", i+1)
		case mapped:
			return nil, fmt.Errorf("leave_out entry %d is also mapped in workspaces; leave it out or map it, not both", i+1)
		case !inFile[name]:
			return nil, fmt.Errorf("leave_out entry %d is not the workspace of any item imported from the file; names must match the file exactly, case included", i+1)
		}
		set[name] = true
	}
	return set, nil
}

// importItem writes one planned item and records what happened. A scoped
// preference is checked against reach again, as preference.add checks it.
func (s *Server) importItem(ctx context.Context, prefs PreferenceService, notes MemoryService, member domain.MemberID, it *protocol.MemberImportItem) {
	if strings.HasPrefix(it.Item, "preference ") {
		err := s.preferenceWorkspace(ctx, member, it.WorkspaceID)
		var res protocol.PreferenceResult
		if err == nil {
			res, err = prefs.Add(ctx, member, it.Text, it.WorkspaceID, protocol.PreferenceSourceImport, "", it.Enabled)
		}
		switch {
		case err == nil:
			it.ID = res.Preference.ID
		case rpcError(err).Code == protocol.CodeConflict:
			it.Outcome, it.Reason = protocol.ImportSkip, "already saved"
		default:
			it.Outcome, it.Reason = protocol.ImportLeave, rpcError(err).Message
		}
		return
	}
	res, err := notes.Add(ctx, member, protocol.MemoryAddParams{WorkspaceID: it.WorkspaceID, Kind: it.Kind, Scope: it.Scope, Text: it.Text, Files: it.Files})
	switch {
	case err != nil:
		it.Outcome, it.Reason = protocol.ImportLeave, rpcError(err).Message
	case res.Duplicate:
		it.Outcome, it.Reason, it.ID = protocol.ImportSkip, "already a note", res.Item.ID
	default:
		it.ID = res.Item.ID
	}
}

// hidden blanks everything of an item but its place in the file, for an
// item where the scanner found a secret in a text the reply would echo.
func hidden(it protocol.MemberImportItem, reason string) protocol.MemberImportItem {
	return protocol.MemberImportItem{Item: it.Item, Outcome: protocol.ImportLeave, Reason: reason}
}

type workspaceMatch func(name string) (mapped string, id domain.WorkspaceID, miss string)

func planPreferences(ctx context.Context, prefs PreferenceService, member domain.MemberID, list []portable.Preference, workspace workspaceMatch) ([]protocol.MemberImportItem, error) {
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
		it := protocol.MemberImportItem{Item: fmt.Sprintf("preference %d", i+1), Text: pref.Text, Enabled: pref.Enabled}
		var id domain.WorkspaceID
		var miss string
		if pref.Workspace != "" {
			it.Workspace, id, miss = workspace(pref.Workspace)
		}
		it.WorkspaceID = string(id)
		text, cleanErr := preference.Clean(pref.Text)
		if cleanErr == nil {
			it.Text = text
		}
		k := key{string(id), text}
		reason := cmp.Or(pref.Secret(), portable.Secret(preference.Normalize(pref.Text)), portable.Secret(pref.Workspace))
		switch {
		case reason != "":
			it = hidden(it, reason)
		case miss != "":
			it.Outcome, it.Reason = protocol.ImportLeave, miss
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
		items = append(items, it)
	}
	return items, nil
}

func planNotes(ctx context.Context, svc MemoryService, member domain.MemberID, list []portable.Note, workspace workspaceMatch, name func(domain.MemberID) (string, error)) []protocol.MemberImportItem {
	type key struct {
		workspace domain.WorkspaceID
		hash      string
	}
	planned := map[key]bool{}
	items := make([]protocol.MemberImportItem, 0, len(list))
	for i, n := range list {
		text := strings.TrimSpace(n.Text)
		it := protocol.MemberImportItem{Item: fmt.Sprintf("note %d", i+1), Text: text, Kind: n.Kind, Scope: n.Scope, Files: n.Files, PinnedForMe: n.PinnedForMe}
		var id domain.WorkspaceID
		var miss string
		it.Workspace, id, miss = workspace(n.Workspace)
		it.WorkspaceID = string(id)
		if reason := cmp.Or(n.Secret(), portable.Secret(strings.Join([]string{n.Workspace, n.Kind, n.Scope}, "\n"))); reason != "" {
			items = append(items, hidden(it, reason))
			continue
		}
		if miss != "" {
			it.Outcome, it.Reason = protocol.ImportLeave, miss
			items = append(items, it)
			continue
		}
		dup, err := svc.Check(ctx, member, protocol.MemoryAddParams{WorkspaceID: string(id), Kind: n.Kind, Scope: n.Scope, Text: text, Files: n.Files})
		var match *store.KnowledgeMatch
		var gone string
		if err == nil && dup == "" {
			if match, err = svc.Match(ctx, member, id, text); err == nil && match != nil && match.State == "live" {
				dup = match.ItemID
			} else if match != nil {
				gone, err = skipLabel(match, name)
			}
		}
		k := key{id, store.MemoryHash(text)}
		switch {
		case err != nil:
			it.Outcome, it.Reason = protocol.ImportLeave, rpcError(err).Message
		case dup != "" || planned[k]:
			it.Outcome, it.Reason, it.ID = protocol.ImportSkip, "already a note", dup
		case gone != "":
			it.Outcome, it.Reason = protocol.ImportSkip, gone
		default:
			it.Outcome, planned[k] = protocol.ImportAdd, true
		}
		items = append(items, it)
	}
	return items
}

// skipLabel is why a note matching m is skipped. It asks name for the
// member a removal or supersession recorded, and names them only when
// name gives one.
func skipLabel(m *store.KnowledgeMatch, name func(domain.MemberID) (string, error)) (string, error) {
	on := m.At.Format(time.DateOnly)
	switch m.State {
	case "removed", string(store.KnowledgeSuperseded):
		who, err := name(m.By)
		switch {
		case err != nil:
			return "", err
		case who != "" && m.State == "removed":
			return "removed by " + who + " on " + on, nil
		case who != "":
			return fmt.Sprintf("superseded on %s by %s", on, who), nil
		}
	case string(store.KnowledgeInvalidated):
		if m.Why != "" {
			return fmt.Sprintf("invalidated on %s (%s)", on, m.Why), nil
		}
	}
	return m.State + " on " + on, nil
}

// memberName is the display name of the member id is now, after any merge
// that absorbed it, when actor sees them; empty for one actor does not see
// or who no longer exists. Who actor sees is read on the first id.
func (s *Server) memberName(ctx context.Context, actor permissions.Actor) func(domain.MemberID) (string, error) {
	var sees func(domain.MemberID) bool
	return func(id domain.MemberID) (string, error) {
		if id == "" {
			return "", nil
		}
		if sees == nil {
			var err error
			if sees, err = s.visibleMembers(ctx, actor); err != nil {
				return "", err
			}
		}
		id, err := s.survivor(ctx, id)
		if err != nil || !sees(id) {
			return "", err
		}
		m, err := s.cfg.Store.GetMember(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		return m.DisplayName, nil
	}
}

// survivor is id, or the member a merge that absorbed it made it; a merge
// moves the earlier merges into its survivor too, so one step is enough.
func (s *Server) survivor(ctx context.Context, id domain.MemberID) (domain.MemberID, error) {
	ms, ok := s.cfg.Store.(store.MergeStore)
	if !ok {
		return id, nil
	}
	into, err := ms.MergedInto(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return id, nil
	case err != nil:
		return "", err
	case into != "":
		return into, nil
	}
	return id, nil
}
