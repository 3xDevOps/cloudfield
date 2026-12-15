package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// accessTiers are the methods the assistant reaches only while the
// server's assistant-access option is on, by the bridge, the raw socket or
// an approved card.
var accessTiers = map[string]string{
	protocol.MethodFilesTree:         tierRead,
	protocol.MethodFilesRead:         tierRead,
	protocol.MethodFilesFind:         tierRead,
	protocol.MethodRunGitStatus:      tierRead,
	protocol.MethodRunEvidenceGet:    tierRead,
	protocol.MethodPresenceRoster:    tierRead,
	protocol.MethodQuestionHistory:   tierRead,
	protocol.MethodRunSideList:       tierRead,
	protocol.MethodRunRoomStatus:     tierRead,
	protocol.MethodLaunchWaitingList: tierRead,
	protocol.MethodScheduleList:      tierRead,
}

// fields is, per method of accessTiers, its params type and what
// secretscreen.Reply keeps of its reply: the fields the assistant
// receives, and where it names files. A method without an entry returns
// nothing.
var fields = map[string]secretscreen.Shape{
	protocol.MethodFilesTree: {Params: protocol.FilesTreeParams{}, Fields: []string{"entries[].name", "entries[].kind", "entries[].size"},
		Files: secretscreen.Files{List: "entries", Keys: []string{"name"}, Dir: "path"}},
	protocol.MethodFilesRead: {Params: protocol.FilesReadParams{}, Fields: []string{"content", "truncated", "binary", "size", "revision"},
		Files: secretscreen.Files{Read: "path"}},
	protocol.MethodFilesFind: {Params: protocol.FilesFindParams{}, Fields: []string{"paths", "truncated"},
		Files: secretscreen.Files{List: "paths"}},
	protocol.MethodRunGitStatus: {Params: protocol.RunGitStatusParams{}, Fields: []string{"branch", "head", "detached", "unborn",
		"changes[].path", "changes[].original_path", "changes[].index", "changes[].worktree", "changes[].untracked", "changes[].conflicted",
		"truncated", "upstream.remote", "upstream.branch", "error"},
		Files: secretscreen.Files{List: "changes", Keys: []string{"path", "original_path"}}},
	protocol.MethodRunEvidenceGet: {Params: protocol.RunEvidenceGetParams{}, Fields: []string{"packet.id", "packet.run_id", "packet.trigger",
		"packet.objective", "packet.captured_at", "packet.expires_at", "packet.availability", "packet.expired_at",
		"packet.changed_files[].path", "packet.changed_files[].status", "packet.changed_files[].additions", "packet.changed_files[].deletions",
		"packet.sources[].name", "packet.sources[].available", "packet.sources[].truncated", "packet.sources[].reason",
		"packet.captures[].id", "packet.captures[].source", "packet.captures[].captured_at", "packet.captures[].content_type",
		"packet.captures[].bytes", "packet.captures[].width", "packet.captures[].height", "packet.captures[].truncated",
		"packet.verification_notes", "packet.unresolved_facts", "packet.next_action"}},
	protocol.MethodPresenceRoster: {Params: protocol.PresenceRosterParams{},
		Fields: []string{"members[].member_id", "members[].state", "members[].watching", "members[].last_seen"}},
	protocol.MethodQuestionHistory: {Params: protocol.QuestionHistoryParams{},
		Fields: []string{"items[].run_id", "items[].workspace_id", "items[].title", "items[].harness", "items[].asked_at", "items[].closed_at", "items[].question",
			"items[].answer_option", "items[].answer_text", "items[].answered_by", "items[].answered_through", "next"}},
	protocol.MethodRunSideList: {Params: protocol.RunIDParams{},
		Fields: []string{"side_questions[].id", "side_questions[].run_id", "side_questions[].asker_member_id", "side_questions[].question", "side_questions[].answer",
			"side_questions[].state", "side_questions[].error", "side_questions[].created_at", "side_questions[].answered_at"}},
	protocol.MethodRunRoomStatus: {Params: protocol.RunRoomStatusParams{},
		Fields: []string{"workspace_id", "run_id", "protected", "controller.member_id", "controller.connected", "controller.acquired_at", "controller.expires_at",
			"watchers", "queued_steers"}},
	// No params: by id the handler answers a super admin with any member's
	// waiting launch.
	protocol.MethodLaunchWaitingList: {
		Fields: []string{"waiting[].id", "waiting[].workspace_id", "waiting[].harness", "waiting[].task", "waiting[].state", "waiting[].refusal",
			"waiting[].attempts", "waiting[].passed", "waiting[].created_at", "waiting[].expires_at", "waiting[].ended_at"}},
	protocol.MethodScheduleList: {Params: protocol.ScheduleListParams{},
		Fields: []string{"schedules[].id", "schedules[].workspace_id", "schedules[].template", "schedules[].cron", "schedules[].member_id",
			"schedules[].created_at", "schedules[].last_fire_at", "schedules[].next_fire_at"}},
}

// tier is method's tier and whether the socket serves it: tiers always,
// accessTiers only with Access.
func (s *Server) tier(method string) (string, bool) {
	if tier, ok := tiers[method]; ok {
		return tier, true
	}
	tier, ok := accessTiers[method]
	return tier, ok && s.Access
}

// Reachable refuses a method the socket does not serve, as dispatch does,
// for a call that runs outside dispatch, such as an approved card's.
func (s *Server) Reachable(method string) *protocol.Error {
	if _, ok := s.tier(method); ok {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeMethodNotFound, Message: fmt.Sprintf(
		"method not found: %s; allowed methods: %s", method, strings.Join(s.allowedMethods(), ", "))}
}

func (s *Server) allowedMethods() []string {
	names := slices.Collect(maps.Keys(tiers))
	if s.Access {
		names = slices.AppendSeq(names, maps.Keys(accessTiers))
	}
	slices.Sort(names)
	return names
}

func (s *Server) marked(ctx context.Context) bool {
	return s.Marked != nil && s.Marked(ctx)
}

func (s *Server) admitRead(ctx context.Context, method string) (func(), *protocol.Error) {
	if s.AdmitRead == nil {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + " needs a turn the member started"}
	}
	return s.AdmitRead(ctx, method)
}

// accessShape is what the screen keeps of method's reply, for a method of
// accessTiers, which is screened whatever its tier.
func accessShape(method string) (secretscreen.Shape, bool) {
	if _, ok := accessTiers[method]; !ok {
		return secretscreen.Shape{}, false
	}
	return fields[method], true
}

func screenError(method string, err error) *protocol.Error {
	code := protocol.CodeInternal
	switch {
	case errors.Is(err, secretscreen.ErrCredentialFile):
		code = protocol.CodeDenied
	case errors.Is(err, secretscreen.ErrParams):
		code = protocol.CodeInvalidParams
	}
	return &protocol.Error{Code: code, Message: method + ": " + err.Error()}
}

// screenReply is what leaves the socket of a call of accessTiers: its
// result through the screen, or its error through the text rule, without
// the error's data. returned reports whether that holds text the call
// returned, which a reply the screen refused does not.
func screenReply(method string, shape secretscreen.Shape, params, result json.RawMessage, rpcErr *protocol.Error) (_ json.RawMessage, _ *protocol.Error, returned bool) {
	if rpcErr != nil {
		return nil, &protocol.Error{Code: rpcErr.Code, Message: secretscreen.Text(rpcErr.Message)}, true
	}
	result, err := secretscreen.Reply(shape, params, result)
	if err != nil {
		return nil, screenError(method, err), false
	}
	return result, nil, true
}

// ScreenedText is text, an error a call of method returned or reported in
// its result, through the text rule when method is one of accessTiers,
// before anything stores or shows it.
func ScreenedText(method, text string) string {
	if _, ok := accessTiers[method]; ok {
		return secretscreen.Text(text)
	}
	return text
}

// AccessMethodForTest adds method to accessTiers, confirmed or a read, and
// its shape to fields, until restore: no method is behind the option yet.
func AccessMethodForTest(method string, confirmed bool, shape secretscreen.Shape) (restore func()) {
	tier := tierRead
	if confirmed {
		tier = tierConfirmed
	}
	accessTiers[method], fields[method] = tier, shape
	return func() {
		delete(accessTiers, method)
		delete(fields, method)
	}
}
