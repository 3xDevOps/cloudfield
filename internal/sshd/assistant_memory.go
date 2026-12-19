package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/pmezard/go-difflib/difflib"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/present"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// The member's own memory, for Settings → Memory. No method takes a member:
// each acts on the caller, so an admin reads only their own memory.

const memoryExcerpt = 2048

func init() {
	registerGuarded(protocol.MethodAssistantMemoryPeerPreview, permissions.View, nil, peerPreview(func(s *Server) PeerPreviewFunc { return s.cfg.PeerPreview }))
	memoryMethod(protocol.MethodAssistantMemoryList, memoryList)
	memoryMethod(protocol.MethodAssistantMemoryRead, memoryRead)
	memoryMethod(protocol.MethodAssistantMemoryHistory, memoryHistory)
	memoryMethod(protocol.MethodAssistantMemoryEdit, memoryEdit)
	memoryMethod(protocol.MethodAssistantMemoryForget, memoryForget)
	memoryMethod(protocol.MethodAssistantMemoryShare, memoryShare)
	memoryMethod(protocol.MethodAssistantMemoryQuarantineKeep, memoryKeep)
	memoryMethod(protocol.MethodAssistantMemoryQuarantineDrop, memoryDrop)
	memoryMethod(protocol.MethodAssistantMemorySearch, memorySearch)
	memoryMethod(protocol.MethodAssistantMemoryUndo, memoryUndo)
	memoryMethod(protocol.MethodAssistantMemoryReview, memoryReview)
}

// memoryCall is one memory method's call: the caller's member and the
// device the call came from.
type memoryCall struct {
	s      *Server
	member domain.MemberID
	device string
}

// memoryMethod registers a memory method that refuses a connector and a
// connector client, a call with no person present (the person the rules
// methods take), and every call while -assistant-memory is off.
func memoryMethod[P any](name string, call func(context.Context, memoryCall, P) (any, error)) {
	registerGuarded(name, permissions.View, nil, memoryHandler(name, call))
}

// memoryHandler is memoryMethod's handler.
func memoryHandler[P any](name string, call func(context.Context, memoryCall, P) (any, error)) methodHandler {
	return func(s *Server, ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
		if id, ok := ctx.Value(connIdentityKey{}).(connIdentity); (ok && id.connector != "") || domain.ViaFrom(ctx) != "" {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: memstore.ErrConnector.Error()}
		}
		// Forget stays open while the switch is off so a rule's words saved
		// while it was on can still be forgotten; memoryForget allows only that.
		if !s.cfg.AssistantMemory && name != protocol.MethodAssistantMemoryForget {
			return nil, switchedOff()
		}
		device, ok := s.PersonPresent(ctx)
		if !ok {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: memstore.ErrNoDevice.Error()}
		}
		p, perr := decodeParams[P](raw)
		if perr != nil {
			return nil, perr
		}
		out, err := call(ctx, memoryCall{s: s, member: member, device: device}, p)
		if err != nil {
			return nil, memoryError(err)
		}
		return out, nil
	}
}

// memoryError is err on the wire, with the store's text for a person.
func memoryError(err error) *protocol.Error {
	var (
		typed    *protocol.Error
		notFound *memstore.NotFoundError
		stale    *memstore.StaleError
		limit    *memstore.LimitError
		path     *memstore.PathError
		share    *memstore.ShareRefusal
		undo     *memstore.UndoError
	)
	switch {
	case errors.As(err, &typed):
		return typed
	case errors.As(err, &notFound):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: notFound.Error()}
	case errors.As(err, &undo):
		return &protocol.Error{Code: protocol.CodeConflict, Message: undo.Error()}
	case errors.As(err, &stale):
		return &protocol.Error{Code: protocol.CodeConflict, Message: stale.Error()}
	case errors.As(err, &limit):
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: limit.Error()}
	case errors.As(err, &share):
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: share.Error()}
	case errors.As(err, &path), errors.Is(err, memstore.ErrReadOnlyFolder), errors.Is(err, memstore.ErrPageAddFolder),
		errors.Is(err, memstore.ErrReviewAction), errors.Is(err, memstore.ErrUntilEvent):
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: err.Error()}
	case errors.Is(err, memstore.ErrEditRule), errors.Is(err, memstore.ErrEditDecision), errors.Is(err, memstore.ErrEditQuarantined),
		errors.Is(err, memstore.ErrNotQuarantined):
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: err.Error()}
	}
	return rpcError(err)
}

func switchedOff() *protocol.Error {
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: memstore.ErrSwitchOff.Error()}
}

func invalidMemoryParams(msg string) error {
	return &protocol.Error{Code: protocol.CodeInvalidParams, Message: msg}
}

// memoryWire is e on the wire, marking a scope the member no longer
// reaches.
func memoryWire(ctx context.Context, c memoryCall, entries ...memstore.Entry) ([]protocol.AssistantMemoryEntry, error) {
	actor, err := resolveActor(ctx, c.s.cfg.Store, c.member)
	if err != nil {
		return nil, err
	}
	out := make([]protocol.AssistantMemoryEntry, 0, len(entries))
	for _, e := range entries {
		w := protocol.AssistantMemoryEntryFrom(e)
		w.Unreached = e.WorkspaceID != "" && !actor.Reaches(e.WorkspaceID)
		out = append(out, w)
	}
	return out, nil
}

func memoryEntryResult(ctx context.Context, c memoryCall, e memstore.Entry) (any, error) {
	w, err := memoryWire(ctx, c, e)
	if err != nil {
		return nil, err
	}
	return protocol.AssistantMemoryEntryResult{Entry: w[0]}, nil
}

func memoryList(ctx context.Context, c memoryCall, p protocol.AssistantMemoryListParams) (any, error) {
	st := c.s.cfg.Store
	if p.Folder == "" {
		counts, err := st.MemoryFolderCounts(ctx, c.member)
		if err != nil {
			return nil, err
		}
		out := protocol.AssistantMemoryListResult{Review: counts.Review, Limits: &protocol.AssistantMemoryLimits{
			Active: counts.Active, ActiveLimit: memstore.MaxActiveEntries, Bytes: counts.ActiveBytes,
			BytesLimit: memstore.MaxActiveBytes, Quarantined: counts.Quarantined, QuarantinedLimit: memstore.MaxQuarantined,
		}}
		for _, f := range counts.Folders {
			out.Folders = append(out.Folders, protocol.AssistantMemoryFolder{Folder: f.Kind.Folder(), Active: f.Active,
				Quarantined: f.Quarantined, Retired: f.Retired, Superseded: f.Superseded})
		}
		return out, nil
	}
	kind, ok := memstore.KindOfFolder(p.Folder)
	if !ok {
		return nil, &memstore.PathError{Path: p.Folder + "/"}
	}
	entries, page, err := st.ListMemoryEntries(ctx, c.member, memstore.List{Kind: kind, State: memstore.State(p.State),
		WorkspaceID: domain.WorkspaceID(p.WorkspaceID), Audience: memstore.AudiencePage, Cursor: p.Page})
	if err != nil {
		return nil, err
	}
	wire, err := memoryWire(ctx, c, entries...)
	if err != nil {
		return nil, err
	}
	for i := range wire {
		wire[i].Body = excerpt(wire[i].Body)
	}
	return protocol.AssistantMemoryListResult{Entries: wire, NextPage: page.Next}, nil
}

// excerpt cuts body to at most memoryExcerpt bytes at a rune boundary.
func excerpt(body string) string {
	if len(body) <= memoryExcerpt {
		return body
	}
	cut := memoryExcerpt
	for cut > 0 && (body[cut]&0xC0) == 0x80 {
		cut--
	}
	return body[:cut] + "…"
}

// memoryEntry reads the entry a page names by path or by id.
func memoryEntry(ctx context.Context, c memoryCall, path, id string) (memstore.Entry, error) {
	switch {
	case id != "":
		return c.s.cfg.Store.GetMemoryEntry(ctx, c.member, id, memstore.AudiencePage)
	case path != "":
		kind, slug, err := memstore.ParsePath(path)
		if err != nil {
			return memstore.Entry{}, err
		}
		return c.s.cfg.Store.GetMemoryEntryByPath(ctx, c.member, kind, slug, memstore.AudiencePage)
	}
	return memstore.Entry{}, invalidMemoryParams("path or id is required")
}

func memoryRead(ctx context.Context, c memoryCall, p protocol.AssistantMemoryEntryParams) (any, error) {
	e, err := memoryEntry(ctx, c, p.Path, p.ID)
	if err != nil {
		return nil, err
	}
	w, err := memoryWire(ctx, c, e)
	if err != nil {
		return nil, err
	}
	return protocol.AssistantMemoryReadResult{Entry: w[0], Markdown: string(memstore.Render(e))}, nil
}

func memoryHistory(ctx context.Context, c memoryCall, p protocol.AssistantMemoryHistoryParams) (any, error) {
	e, err := memoryEntry(ctx, c, p.Path, p.ID)
	if err != nil {
		return nil, err
	}
	versions, err := c.s.cfg.Store.MemoryVersions(ctx, c.member, e.ID)
	if err != nil {
		return nil, err
	}
	out := protocol.AssistantMemoryHistoryResult{ID: e.ID, Path: e.Path()}
	bodies := map[int]string{}
	for _, v := range versions {
		bodies[v.Version] = v.Body
		wv := protocol.AssistantMemoryVersion{Version: v.Version, Change: v.Change, Body: v.Body, Reason: v.Reason, ReasonBy: v.ReasonBy,
			State: string(v.State), Share: string(v.Share), WrittenBy: v.WrittenBy, Source: v.SourceKind, Trust: v.Trust,
			TouchedPrivate: v.TouchedPrivate, WorkspaceID: string(v.WorkspaceID), ChangedBy: v.ChangedBy, CreatedAt: v.CreatedAt}
		if v.SourceRef != "" {
			wv.Source += ":" + v.SourceRef
		}
		switch {
		case v.UntilEvent != nil:
			wv.Until = v.UntilEvent.String()
		case !v.UntilAt.IsZero():
			wv.Until = v.UntilAt.Format(time.DateOnly)
		}
		out.Versions = append(out.Versions, wv)
	}
	if p.From != 0 || p.To != 0 {
		from, okFrom := bodies[p.From]
		to, okTo := bodies[p.To]
		if !okFrom || !okTo {
			return nil, invalidMemoryParams("from and to must name versions the entry keeps")
		}
		path := e.Path()
		patch, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{A: difflib.SplitLines(from), B: difflib.SplitLines(to),
			FromFile: "a/" + path, ToFile: "b/" + path, Context: 3})
		if err != nil {
			return nil, err
		}
		out.Patch = "diff --git a/" + path + " b/" + path + "\n" + patch
	}
	return out, nil
}

// pageAddKinds are the folders a person adds entries to on the Memory
// page.
var pageAddKinds = map[memstore.Kind]bool{memstore.KindLesson: true, memstore.KindProcedure: true,
	memstore.KindContext: true, memstore.KindPromise: true, memstore.KindPrivate: true}

func memoryEdit(ctx context.Context, c memoryCall, p protocol.AssistantMemoryEditParams) (any, error) {
	if err := sameMember(c.member, p.ExpectedMemberID); err != nil {
		return nil, err
	}
	untilAt, untilEvent, err := memstore.ParseUntil(p.Until)
	if err != nil {
		return nil, err
	}
	if p.WorkspaceID != "" {
		if err = c.s.preferenceWorkspace(ctx, c.member, p.WorkspaceID); err != nil {
			return nil, err
		}
	}
	reason := ""
	if p.Reason != nil {
		reason = *p.Reason
	}
	if p.ID == "" {
		if p.Path == "" || p.ExpectedVersion != 0 {
			return nil, invalidMemoryParams("id and expected_version are required; only a new entry takes a path, with expected_version 0")
		}
		kind, slug, perr := memstore.ParsePath(p.Path)
		if perr != nil {
			return nil, perr
		}
		if !pageAddKinds[kind] {
			return nil, memstore.ErrPageAddFolder
		}
		w := memstore.Write{Kind: kind, Slug: slug, Body: p.Body, Reason: reason, WrittenBy: memstore.ByPerson,
			SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson, WorkspaceID: domain.WorkspaceID(p.WorkspaceID),
			UntilAt: untilAt, UntilEvent: untilEvent, Device: c.device}
		if reason != "" {
			w.ReasonBy = memstore.ByPerson
		}
		e, werr := c.s.cfg.Store.PutMemoryEntry(ctx, c.member, w)
		if werr != nil {
			return nil, werr
		}
		return memoryEntryResult(ctx, c, e)
	}
	ed := memstore.Edit{Body: &p.Body, Reason: p.Reason, ReasonBy: memstore.ByPerson, ClearUntil: p.ClearUntil, Device: c.device}
	if !untilAt.IsZero() {
		ed.UntilAt = &untilAt
	}
	ed.UntilEvent = untilEvent
	if p.WorkspaceID != "" {
		ws := domain.WorkspaceID(p.WorkspaceID)
		ed.WorkspaceID = &ws
	}
	_, cur, err := c.s.cfg.Store.EditMemoryEntry(ctx, c.member, p.ID, p.ExpectedVersion, ed)
	if err != nil {
		return nil, err
	}
	return memoryEntryResult(ctx, c, cur)
}

func memoryForget(ctx context.Context, c memoryCall, p protocol.AssistantMemoryForgetParams) (any, error) {
	if err := sameMember(c.member, p.ExpectedMemberID); err != nil {
		return nil, err
	}
	if !c.s.cfg.AssistantMemory {
		e, err := c.s.cfg.Store.GetMemoryEntry(ctx, c.member, p.ID, memstore.AudiencePage)
		var missing *memstore.NotFoundError
		if errors.As(err, &missing) || (err == nil && e.Kind != memstore.KindRule) {
			return nil, switchedOff()
		}
		if err != nil {
			return nil, err
		}
	}
	if !p.Confirm {
		pv, err := c.s.cfg.Store.MemoryForgetPreview(ctx, c.member, p.ID, p.ExpectedVersion)
		if err != nil {
			return nil, err
		}
		return protocol.AssistantMemoryForgetResult{Preview: &protocol.AssistantMemoryForgetPreview{Entries: pv.Entries,
			Versions: pv.Versions, SearchRows: pv.SearchRows, EarlierWordings: pv.EarlierWordings, Effect: pv.Effect,
			KeepsRestriction: pv.KeepsRestriction, Shareable: pv.Shareable}}, nil
	}
	return c.purge(ctx, p.ID, p.ExpectedVersion, memstore.PurgeForget)
}

// purge forgets the entry's lineage, tombstoning every id before the
// commit and scrubbing the log after it; the chip of each rule request the
// purge closed is replaced by a closed one.
func (c memoryCall) purge(ctx context.Context, id string, version int, why string) (any, error) {
	prefs := c.s.cfg.Services.Preferences
	if prefs == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "preference service not configured"}
	}
	purged, chips, err := c.s.cfg.Store.ForgetMemoryEntry(context.WithoutCancel(ctx), c.member, id, version, why, c.device, func(purged []memstore.PurgedEntry) error {
		ids := make([]string, len(purged))
		for i, e := range purged {
			ids[i] = e.EntryID
		}
		return prefs.RecordDeleted(ids...)
	})
	if err != nil {
		return nil, err
	}
	prefs.Scrub()
	if rewrite := c.s.cfg.RewriteMemoryFiles; rewrite != nil {
		if err = rewrite(context.WithoutCancel(ctx), c.member); err != nil {
			return nil, fmt.Errorf("sshd: rewrite the instruction files after a forget: %w", err)
		}
	}
	screens := make([]protocol.Screen, 0, len(chips))
	for _, r := range chips {
		screens = append(screens, present.Replaced(r, protocol.PresentClosed, "", nil))
	}
	if err = c.s.recordScreens(context.WithoutCancel(ctx), c.member, screens); err != nil {
		return nil, err
	}
	out := protocol.AssistantMemoryForgetResult{Forgotten: []string{}}
	for _, e := range purged {
		out.Forgotten = append(out.Forgotten, e.EntryID)
	}
	return out, nil
}

func memoryShare(ctx context.Context, c memoryCall, p protocol.AssistantMemoryShareParams) (any, error) {
	if err := sameMember(c.member, p.ExpectedMemberID); err != nil {
		return nil, err
	}
	teamShare := c.s.cfg.PeerPreview != nil && p.Share == string(memstore.ShareShareable)
	if teamShare {
		var cancel context.CancelFunc
		var ok bool
		ctx, cancel, ok = c.s.peerDeviceContext(ctx, c.member)
		if !ok {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: memstore.ErrNoDevice.Error()}
		}
		defer cancel()
	} else if p.Share == string(memstore.ShareShareable) {
		until, ok := c.s.peerDeviceLease(ctx, c.member)
		if !ok || !until.IsZero() {
			ctx = store.WithTeamShareDeadline(ctx, until)
		}
	}
	e, err := c.s.cfg.Store.SetMemoryShare(ctx, c.member, p.ID, memstore.Share(p.Share), p.ExpectedVersion, c.device)
	if err != nil {
		if teamShare && (ctx.Err() != nil || !c.s.peerDevice(ctx, c.member)) {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: memstore.ErrNoDevice.Error()}
		}
		return nil, err
	}
	out, err := memoryEntryResult(ctx, c, e)
	if teamShare && (err != nil || ctx.Err() != nil || !c.s.peerDevice(ctx, c.member)) {
		return protocol.AssistantMemoryEntryResult{Refresh: true, Entry: protocol.AssistantMemoryEntry{
			ID: e.ID, Version: e.Version, Share: string(e.Share),
		}}, nil
	}
	return out, err
}

func memoryKeep(ctx context.Context, c memoryCall, p protocol.AssistantMemoryChangeParams) (any, error) {
	if err := sameMember(c.member, p.ExpectedMemberID); err != nil {
		return nil, err
	}
	e, err := c.s.cfg.Store.KeepQuarantined(ctx, c.member, p.ID, p.ExpectedVersion, c.device)
	if err != nil {
		return nil, err
	}
	return memoryEntryResult(ctx, c, e)
}

func memoryDrop(ctx context.Context, c memoryCall, p protocol.AssistantMemoryChangeParams) (any, error) {
	if err := sameMember(c.member, p.ExpectedMemberID); err != nil {
		return nil, err
	}
	return c.purge(ctx, p.ID, p.ExpectedVersion, memstore.PurgeDrop)
}

// memorySearchLimit is the most results one page of the search box holds.
const memorySearchLimit = 20

func memorySearch(ctx context.Context, c memoryCall, p protocol.AssistantMemorySearchParams) (any, error) {
	if p.Query == "" {
		return nil, invalidMemoryParams("query is required")
	}
	q := memstore.Search{Query: p.Query, State: memstore.State(p.State), Audience: memstore.AudiencePage, Limit: memorySearchLimit}
	if p.Limit > 0 && p.Limit < memorySearchLimit {
		q.Limit = p.Limit
	}
	if p.Cursor != "" {
		offset, err := strconv.Atoi(p.Cursor)
		if err != nil || offset < 0 {
			return nil, invalidMemoryParams(store.ErrInvalidCursor.Error())
		}
		q.Offset = offset
	}
	limit := q.Limit
	q.Limit++
	if p.Folder != "" {
		kind, ok := memstore.KindOfFolder(p.Folder)
		if !ok {
			return nil, &memstore.PathError{Path: p.Folder + "/"}
		}
		q.Kind = kind
	}
	found, err := c.s.cfg.Store.SearchAssistantMemory(ctx, c.member, q)
	if err != nil {
		return nil, err
	}
	wire, err := memoryWire(ctx, c, found...)
	if err != nil {
		return nil, err
	}
	for i := range wire {
		wire[i].Body = excerpt(wire[i].Body)
	}
	out := protocol.AssistantMemorySearchResult{Entries: wire}
	if len(wire) > limit {
		out.Entries, out.Cursor = wire[:limit], strconv.Itoa(q.Offset+limit)
	}
	return out, nil
}

func memoryUndo(ctx context.Context, c memoryCall, p protocol.AssistantMemoryUndoParams) (any, error) {
	svc := c.s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	e, err := svc.UndoMemoryWrite(ctx, c.member, p.ID, p.Version, domain.DeviceID(c.device))
	if err != nil {
		return nil, err
	}
	return protocol.AssistantMemoryEntryResult{Entry: e}, nil
}

func memoryReview(ctx context.Context, c memoryCall, p protocol.AssistantMemoryReviewParams) (any, error) {
	if err := sameMember(c.member, p.ExpectedMemberID); err != nil {
		return nil, err
	}
	e, err := c.s.cfg.Store.ReviewMemoryEntry(ctx, c.member, p.ID, p.Action, p.ExpectedVersion, c.device)
	if err != nil {
		return nil, err
	}
	return memoryEntryResult(ctx, c, e)
}
