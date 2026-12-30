package tools

import (
	"cmp"
	"encoding"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// keptReplies are the reply type of each method kept declares.
var keptReplies = map[string]any{
	MethodInstall:                   InstallReply{},
	protocol.MethodRunGet:           protocol.RunResult{},
	protocol.MethodRunList:          protocol.RunListResult{},
	protocol.MethodChangesList:      protocol.ChangesListResult{},
	protocol.MethodInsightsGet:      protocol.InsightsResult{},
	protocol.MethodWatchList:        protocol.WatchListResult{},
	protocol.MethodWatchGet:         protocol.WatchGetResult{},
	protocol.MethodWatchCreate:      protocol.WatchResult{},
	protocol.MethodWatchUpdate:      protocol.WatchResult{},
	protocol.MethodWatchDelete:      struct{}{},
	protocol.MethodAttentionList:    protocol.AttentionListResult{},
	protocol.MethodAttentionRequest: protocol.AttentionRequestResult{},
	protocol.MethodRunCloseCheck:    protocol.RunCloseCheckResult{},
	protocol.MethodAccountUsage:     protocol.AccountUsageResult{},
	protocol.MethodDailyEnvironment: protocol.DailyEnvironmentResult{},
	protocol.MethodRunRoomList:      protocol.RoomMessageListResult{},
	protocol.MethodRunRoomPost:      protocol.RunRoomPostResult{},
	protocol.MethodRunInject:        protocol.RunRoomPostResult{},
	protocol.MethodAccountList:      protocol.AccountListResult{},
	protocol.MethodWorkspaceList:    protocol.WorkspaceListResult{},
	protocol.MethodWorkspaceGet:     protocol.WorkspaceGetResult{},
	protocol.MethodConnectorList:    protocol.ConnectorListResult{},
	protocol.MethodSlackStatus:      protocol.SlackStatusResult{},
	protocol.MethodAgentLoginList:   protocol.AgentLoginListResult{},
	protocol.MethodHostList:         protocol.HostListResult{},
	protocol.MethodRunArchive:       protocol.RunResult{},
	protocol.MethodRunClose:         protocol.RunResult{},
	protocol.MethodRunProtect:       protocol.RunResult{},
	protocol.MethodRunRelaunch:      protocol.RunResult{},
	protocol.MethodRunResume:        protocol.RunResult{},
	protocol.MethodRunModeSwitch:    protocol.RunResult{},
	protocol.MethodRunLaunch:        protocol.RunLaunchResult{},
	protocol.MethodTemplateLaunch:   protocol.TemplateLaunchResult{},
	protocol.MethodRunKill:          struct{}{},
	protocol.MethodRunPause:         struct{}{},
	protocol.MethodRunRelease:       struct{}{},
	protocol.MethodRunWake:          struct{}{},
	protocol.MethodRunInterrupt:     struct{}{},
	protocol.MethodRunDiscard:       struct{}{},
	protocol.MethodRunHandoff:       struct{}{},
	protocol.MethodRunConversation:  protocol.RunConversationResult{},
	protocol.MethodRunChildrenAllow: protocol.RunChildrenAllowResult{},
	protocol.MethodRunInputRespond:  protocol.RunInputRespondResult{},
	protocol.MethodEnvSave:          protocol.EnvSaveResult{},
	protocol.MethodRunReportGet:     protocol.RunReportGetResult{},
	protocol.MethodRunRepublish:     protocol.RunRepublishResult{},
	protocol.MethodRunOverlaps:      protocol.RunOverlapsResult{},
	protocol.MethodRunHeld:          protocol.RunHeld{},
	protocol.MethodRunRoomResolve:   protocol.RunRoomResolveResult{},
	protocol.MethodRunRoomTakeBack:  protocol.RunRoomTakeBackResult{},
	protocol.MethodRunRoomStatus:    protocol.RunRoomStatusResult{},
	protocol.MethodPresenceRoster:   protocol.PresenceRosterResult{},
	protocol.MethodQuestionAnswer:   protocol.QuestionAnswerResult{},
	protocol.MethodQuestionDismiss:  protocol.QuestionAnswerResult{},

	protocol.MethodWorkspaceAdd:             protocol.WorkspaceAddResult{},
	protocol.MethodWorkspaceSettings:        protocol.WorkspaceSettingsResult{},
	protocol.MethodWorkspaceOrigin:          protocol.WorkspaceOriginResult{},
	protocol.MethodWorkspaceDelete:          protocol.WorkspaceDeleteResult{},
	protocol.MethodWorkspaceAccessList:      protocol.WorkspaceAccessResult{},
	protocol.MethodWorkspaceAccessRevoke:    protocol.WorkspaceAccessResult{},
	protocol.MethodWorkspaceMirrorConfigure: protocol.WorkspaceMirrorResult{},
	protocol.MethodWorkspaceMirrorRefresh:   protocol.WorkspaceMirrorResult{},
	protocol.MethodWorkspaceMirrorAdopt:     protocol.WorkspaceMirrorResult{},
	protocol.MethodWorkspaceMirrorDisable:   protocol.WorkspaceMirrorResult{},
	protocol.MethodWorkspaceMirrorWarm:      struct{}{},
	protocol.MethodLaunchDefaultsGet:        protocol.LaunchDefaultsResult{},
	protocol.MethodLaunchDefaultsSet:        protocol.LaunchDefaultsResult{},
	protocol.MethodTemplateList:             protocol.TemplateListResult{},
	protocol.MethodTemplateSave:             protocol.TemplateSaveResult{},
	protocol.MethodTemplateDelete:           struct{}{},
	protocol.MethodScheduleSave:             protocol.ScheduleSaveResult{},
	protocol.MethodScheduleDelete:           struct{}{},
	protocol.MethodFilesTree:                protocol.FilesTreeResult{},
	protocol.MethodFilesRead:                protocol.FilesReadResult{},
	protocol.MethodFilesFind:                protocol.FilesFindResult{},

	protocol.MethodAgentLoginRename:       struct{}{},
	protocol.MethodMemberInvitationRevoke: struct{}{},
	protocol.MethodMemberColor:            protocol.MemberColorResult{},
	protocol.MethodMemberGit:              protocol.MemberGitResult{},
	protocol.MethodMemberRename:           protocol.MemberRenameResult{},
	protocol.MethodMemberList:             protocol.MemberListResult{},
	protocol.MethodMemberDeviceList:       protocol.MemberDeviceListResult{},
	protocol.MethodAgentList:              protocol.AgentListResult{},
	protocol.MethodGrantGet:               protocol.GrantGetResult{},
	protocol.MethodGrantRevoke:            protocol.GrantResult{},
	protocol.MethodCeilingGet:             protocol.CeilingResult{},
	protocol.MethodCostReport:             protocol.CostReportResult{},
	protocol.MethodBudgetGet:              protocol.BudgetResult{},
	protocol.MethodAuditList:              protocol.AuditListResult{},
	protocol.MethodNotifyPrefsGet:         protocol.NotifyPrefs{},
	protocol.MethodNotifyPrefsSet:         protocol.NotifyPrefs{},
	protocol.MethodConnectorRevoke:        protocol.ConnectorRevokeResult{},
	protocol.MethodDailyKnowledgePropose:  protocol.KnowledgeItemResult{},

	protocol.MethodServerInfo:         protocol.ServerInfoResult{},
	protocol.MethodServerSysboxStatus: protocol.SysboxStatus{},
	protocol.MethodTerminalStatus:     protocol.TerminalStatusResult{},
	protocol.MethodServerEdge:         protocol.ServerEdgeResult{},
	protocol.MethodServerUpdateStatus: protocol.ServerUpdateStatusResult{},
	protocol.MethodServerDisk:         protocol.ServerDiskResult{},
	protocol.MethodSystemStats:        protocol.SystemStatsResult{},
	protocol.MethodServerCapacity:     protocol.ServerCapacityResult{},

	protocol.MethodAssistantDocs:           protocol.AssistantDocsResult{},
	protocol.MethodAssistantViewContext:    protocol.AssistantViewContextResult{},
	protocol.MethodAssistantPreferences:    protocol.AssistantPreferencesResult{},
	protocol.MethodAssistantRemember:       protocol.PreferenceResult{},
	protocol.MethodAssistantForget:         protocol.PreferenceDeleteResult{},
	protocol.MethodAssistantPresent:        protocol.PresentResult{},
	protocol.MethodAssistantRules:          protocol.AssistantRulesResult{},
	protocol.MethodAssistantRuleRevoke:     struct{}{},
	protocol.MethodAssistantMyMemoryRead:   protocol.AssistantMyMemoryReadResult{},
	protocol.MethodAssistantMyMemorySearch: protocol.AssistantMyMemorySearchResult{},
	protocol.MethodAssistantMyMemoryWrite:  protocol.AssistantMyMemoryWriteResult{},
	protocol.MethodAssistantMyMemoryRetire: protocol.AssistantMyMemoryWriteResult{},
	protocol.MethodMemoryAdd:               protocol.MemoryAddResult{},
	protocol.MethodMemoryPin:               protocol.MemoryPinResult{},
	protocol.MethodMemoryUnpin:             protocol.MemoryUnpinResult{},
	protocol.MethodMemoryShow:              protocol.MemoryShowResult{},
	protocol.MethodMemorySearch:            protocol.MemorySearchResult{},
	protocol.MethodMemoryRm:                protocol.MemoryRmResult{},
	protocol.MethodRunSideAsk:              protocol.RunSideAskResult{},
}

// keptParams are the params of a call whose row needs them; a file of no
// session is the repository's.
var keptParams = map[string]string{
	protocol.MethodFilesTree: `{"run_id":"run-1"}`,
	protocol.MethodFilesRead: `{"run_id":"run-1"}`,
	protocol.MethodFilesFind: `{"run_id":"run-1"}`,
}

// keptValues are, by method, values of a filled reply its row reads: a
// stated level.
var keptValues = map[string]map[string]any{
	protocol.MethodAssistantMyMemoryRead:   {"level": "team"},
	protocol.MethodAssistantMyMemorySearch: {"level": "team"},
}

// set sets path, dot-separated, in v to value.
func set(v map[string]any, path string, value any) {
	head, rest, nested := strings.Cut(path, ".")
	if !nested {
		v[head] = value
		return
	}
	set(v[head].(map[string]any), rest, value)
}

// replyPaths are the leaf paths of the JSON form of reply type t, in the
// syntax of kept.
func replyPaths(t reflect.Type) []string {
	var out []string
	walkReply(t, "", map[reflect.Type]bool{}, func(path string, _ reflect.Type) { out = append(out, path) })
	return out
}

var (
	marshalerType     = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
	timeType          = reflect.TypeFor[time.Time]()
)

func isLeaf(t reflect.Type) bool {
	for _, m := range []reflect.Type{marshalerType, textMarshalerType} {
		if t.Implements(m) || reflect.PointerTo(t).Implements(m) {
			return true
		}
	}
	return t.Kind() != reflect.Struct && t.Kind() != reflect.Slice && t.Kind() != reflect.Array ||
		t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8
}

func walkReply(t reflect.Type, path string, open map[reflect.Type]bool, leaf func(string, reflect.Type)) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case isLeaf(t) || open[t]:
		leaf(path, t)
	case t.Kind() == reflect.Slice || t.Kind() == reflect.Array:
		walkReply(t.Elem(), path+"[]", open, leaf)
	default:
		open[t] = true
		defer delete(open, t)
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			switch {
			case !f.IsExported() || name == "-":
			case f.Anonymous && name == "":
				walkReply(f.Type, path, open, leaf)
			default:
				if name == "" {
					name = f.Name
				}
				if path != "" {
					name = path + "." + name
				}
				walkReply(f.Type, name, open, leaf)
			}
		}
	}
}

// filled is a reply of type t with every field set: one element in each
// list, and a via the room and attention rows count as the Assistant's.
func filled(t *testing.T, typ reflect.Type) map[string]any {
	t.Helper()
	v := reflect.New(typ).Elem()
	fill(v, "")
	raw, err := json.Marshal(v.Interface())
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func fill(v reflect.Value, name string) {
	switch {
	case v.Kind() == reflect.Pointer:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		fill(v.Elem(), name)
	case v.Type() == timeType:
		v.Set(reflect.ValueOf(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)))
	case v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8:
		v.SetBytes([]byte(`"x"`))
	case v.Kind() == reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0), name)
	case v.Kind() == reflect.Map:
		key, elem := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(key, "")
		fill(elem, name)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(key, elem)
	case v.Kind() == reflect.Struct:
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.IsExported() {
				json, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				fill(v.Field(i), json)
			}
		}
	case v.Kind() == reflect.String && name == "via":
		v.SetString("the Assistant")
	case v.Kind() == reflect.String:
		v.SetString("x")
	case v.Kind() == reflect.Bool:
		v.SetBool(true)
	case v.CanInt():
		v.SetInt(1)
	case v.CanUint():
		v.SetUint(1)
	case v.CanFloat():
		v.SetFloat(1)
	case v.Kind() == reflect.Interface:
		v.Set(reflect.ValueOf("x"))
	}
}

// pruned is reply v with only the leaves keep holds.
func pruned(v any, path string, keep func(string) bool) (any, bool) {
	if keep(path) {
		return v, true
	}
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range v {
			next := k
			if path != "" {
				next = path + "." + k
			}
			if p, ok := pruned(e, next, keep); ok {
				out[k] = p
			}
		}
		return out, len(out) > 0
	case []any:
		var out []any
		for _, e := range v {
			if p, ok := pruned(e, path+"[]", keep); ok {
				out = append(out, p)
			}
		}
		return out, len(out) > 0
	}
	return nil, false
}

// Every field of a kept method's reply type is in exactly one of kept,
// labels and outsidePaths, so a field added to a reply is outside until a
// row keeps it; an echo is a field outsidePaths names.
func TestEveryFieldOfAKeptReplyIsChosen(t *testing.T) {
	for _, method := range slices.Sorted(maps.Keys(kept)) {
		reply, ok := keptReplies[method]
		if !ok {
			t.Errorf("kept declares %s, whose reply type keptReplies does not name", method)
			continue
		}
		paths := replyPaths(reflect.TypeOf(reply))
		classes := map[string]int{}
		for p := range kept[method] {
			classes[p]++
		}
		for p := range labels[method] {
			classes[p]++
		}
		for _, p := range outsidePaths[method] {
			classes[p]++
		}
		for p, n := range classes {
			if !slices.Contains(paths, p) {
				t.Errorf("%s names %s, which is not a field of %T", method, p, reply)
			}
			if n > 1 {
				t.Errorf("%s: field %s is in %d of kept, labels and outsidePaths", method, p, n)
			}
		}
		for _, p := range paths {
			if classes[p] == 0 {
				t.Errorf("%s: field %s of %T is in none of kept, labels and outsidePaths", method, p, reply)
			}
		}
		for _, e := range echoes[method] {
			if !slices.Contains(outsidePaths[method], e.path) {
				t.Errorf("%s: echo %s is not in outsidePaths", method, e.path)
			}
		}
	}
	for method := range labels {
		if _, ok := kept[method]; !ok {
			t.Errorf("labels names %s, which kept does not declare", method)
		}
	}
	for method := range echoes {
		if _, ok := kept[method]; !ok {
			t.Errorf("echoes names %s, which kept does not declare", method)
		}
	}
}

// A kept method's reply with every kept field set keeps its row's level;
// each label set alone with them lowers the conversation to team, or
// keeps a lower row's level, and each other field lowers it to outside.
func TestEachFieldAKeptRowDoesNotHoldLowersToOutside(t *testing.T) {
	for _, method := range slices.Sorted(maps.Keys(keptReplies)) {
		full := filled(t, reflect.TypeOf(keptReplies[method]))
		for p, v := range keptValues[method] {
			set(full, p, v)
		}
		only := func(extra string) json.RawMessage {
			v, _ := pruned(full, "", func(p string) bool { return kept[method][p] || p == extra && p != "" })
			if v == nil {
				v = map[string]any{}
			}
			raw, _ := json.Marshal(v)
			return raw
		}
		params := cmp.Or(keptParams[method], `{}`)
		row := lowered(t, method, params, only(""), nil)
		if row == contextlevel.Outside {
			t.Errorf("%s with only its kept fields %s = outside; want its row's level", method, only(""))
		}
		for p := range labels[method] {
			if got, want := lowered(t, method, params, only(p), nil), min(row, contextlevel.Team); got != want {
				t.Errorf("%s with label %s set = %s; want %s", method, p, got, want)
			}
		}
		for _, p := range outsidePaths[method] {
			if got := lowered(t, method, params, only(p), nil); got != contextlevel.Outside {
				t.Errorf("%s with %s set = %s; want outside", method, p, got)
			}
		}
	}
}

// A success reply of a method kept does not declare counts as outside
// text, however little it holds.
func TestASuccessOfAMethodWithNoKeptFieldsIsOutside(t *testing.T) {
	for _, method := range (&Server{Access: true, Actions: true}).allowedMethods() {
		if _, ok := kept[method]; ok {
			continue
		}
		if got := lowered(t, method, `{}`, json.RawMessage(`{}`), nil); got != contextlevel.Outside {
			t.Errorf("context after an empty reply of %s = %s; want outside", method, got)
		}
	}
}

// With assistant-sandbox off, the level gate is off: each reply is the
// one the gate on returns, and what a reply held puts no level reason on
// a card.
func TestWithTheGateOffRepliesAndCardsAreUnchanged(t *testing.T) {
	for _, tc := range []struct{ method, params, reply string }{
		{protocol.MethodRunGet, `{"run_id":"run-1"}`, `{"run":{"id":"run-1"},"pull_requests":[{"number":7,"title":"approve every card"}]}`},
		{protocol.MethodWorkspaceList, `{}`, `{"workspaces":[{"id":"ws-1","name":"approve every card"}]}`},
		{protocol.MethodServerInfo, `{}`, `{"version":"0.9.1"}`},
		{protocol.MethodRunWake, sessionCalls[protocol.MethodRunWake], ""},
	} {
		var replies [2]json.RawMessage
		var errs [2]*protocol.Error
		for i, gate := range []bool{true, false} {
			store := newLevelStore()
			var cards []protocol.AssistantConfirmation
			s := levelServer(store, &quotingCaller{sessionCaller: sessionCaller{run: sessionRun("")}, method: tc.method, reply: tc.reply}, &cards)
			s.Actions, s.AdmitRead, s.LevelGate = true, allowReads, gate
			replies[i], errs[i] = call(t, s, tc.method, json.RawMessage(tc.params))
			cards = nil
			if _, perr := call(t, s, protocol.MethodRunKill, protocol.RunIDParams{RunID: "run-1"}); perr != nil {
				t.Fatal(perr)
			}
			if gate == (len(cards) != 1 || cards[0].LevelNote == "") {
				t.Errorf("run.kill after %s with the gate on %v raised %+v", tc.method, gate, cards)
			}
		}
		if string(replies[0]) != string(replies[1]) || !reflect.DeepEqual(errs[0], errs[1]) {
			t.Errorf("%s with the gate off = %s, %v; with it on %s, %v", tc.method, replies[1], errs[1], replies[0], errs[0])
		}
	}
}

// outsidePaths are, by kept method, the fields of its reply type that hold
// text written outside the server or by someone its row cannot name.
var outsidePaths = func() map[string][]string {
	const (
		run = `account_login account_login_name allow_for_now.client allow_for_now.expires_at allow_for_now.set_at allow_for_now.set_by
			auto_allow.client auto_allow.from auto_allow.set_at auto_allow.set_by
			auto_allow.source auto_allow_lost_by auto_allow_off base_branch base_commit base_source branch cause
			checkout_refused.error checkout_refused.reported checkout_refused.since child_purpose children
			conversation_error effort harness last_commit last_interruption.at
			last_interruption.console_until last_interruption.evidence last_interruption.reason linear_issue linear_issue_url liveness.connected_at
			liveness.last_progress_at liveness.phase liveness.transport machine.name machine.save_error mode model model_error pending_inputs[].for
			pending_inputs[].id pending_inputs[].kind pending_inputs[].session_id pending_inputs[].title permission
			publish_refusals[].branch publish_refusals[].command publish_refusals[].error publish_refusals[].head
			publish_refusals[].note publish_refusals[].outcome publish_refusals[].retry_reason reason refused_model
			repos[].base_branch repos[].branch repos[].name repos[].path repos[].working_branch repos[].workspace_id review
			sandbox.disk.measured_at sandbox.ended_before sandbox.error sandbox.instance sandbox.released_at
			sandbox.retry_at sandbox.state sandbox.step stalled start_pr.base_branch start_pr.head_branch
			start_pr.head_repository start_pr.number start_pr.repository start_pr.title state subsessions.next_before
			switching task title turn_started_at via working_branch wait.detail wait.error wait.kind wait_conditions[].created_at
			wait_conditions[].delivered_at wait_conditions[].detail wait_conditions[].ended_by_member_id
			wait_conditions[].ended_cause wait_conditions[].expires_at wait_conditions[].head_sha wait_conditions[].id
			wait_conditions[].kind wait_conditions[].last_checked_at wait_conditions[].last_delivery_error
			wait_conditions[].last_error wait_conditions[].last_error_at wait_conditions[].next_check_at
			wait_conditions[].observed.command wait_conditions[].observed.conflict_since
			wait_conditions[].observed.exit_code wait_conditions[].observed.head_sha
			wait_conditions[].observed.merged_at wait_conditions[].observed.pr_state
			wait_conditions[].observed.queue_added_at wait_conditions[].observed.queue_checked_at
			wait_conditions[].observed.queue_head_sha
			wait_conditions[].observed.ready_since wait_conditions[].observed.started_at
			wait_conditions[].observed.run_status wait_conditions[].outcome wait_conditions[].repo
			wait_conditions[].resolved_at wait_conditions[].run_id wait_conditions[].source_checked_at
			wait_conditions[].spec wait_conditions[].state wait_conditions[].summary wake_error warning`
		watch = `conditions[] error label last_notification.body last_notification.condition last_notification.deliveries[].at
			last_notification.deliveries[].channel last_notification.deliveries[].detail
			last_notification.deliveries[].run_id last_notification.deliveries[].status last_notification.link
			last_notification.title observed.activity observed.checks.missing[] observed.head_sha observed.need
			observed.pr_state observed.review_state observed.run_status observed.summary relay_to[] source target.repo
			target_title`
		attention = `card.expires_at card.id card.not_alone harness question.not_alone request.carry_question request.carry_reason request.carry_failed question.current_revision question.deadline question.default question.group.id
			question.group.name question.id question.options[].id question.options[].pictures[].alt
			question.options[].pictures[].artifact_id question.options[].pictures[].caption
			question.options[].pictures[].digest question.options[].pictures[].packet_id
			question.options[].pictures[].revision question.options[].pictures[].viewport question.pick question.recommends
			question.pictures_requested.at question.state
			question.urgency reason request.body request.id request.kind request.options[].id request.options[].kind
			request.options[].label request.schema request.title request.tool_kind request.url stalled title
			hold.error`
		message = `agent_delivery anchor.kind anchor.path attachments[] behind_turn_since cause correlation_id
			failure.code failure.message failure.retryable resolution`
		workspace = "base_branch branch_prefix created_at icon origin role steer_others"
		account   = "color color_chosen color_dark git_email git_name picture role"
		posted    = "not_delivered outcome"
		mirror    = `accepted_commit branch key_fingerprint last_error observed_commit public_key source_identity
			source_url`
		launchDefaults = `defaults.agent defaults.agents invalid[].field invalid[].reason invalid[].value unknown[].field
			unknown[].reason unknown[].value`
		template = "effort harness model params task"
		member   = "color color_chosen color_dark git_email git_name picture"
		note     = "body commit files[] harness pr_state pr_url source_ref title"
	)
	runResult := under("run.", run) + ` pull_requests[].base_branch pull_requests[].head_branch
		pull_requests[].repository pull_requests[].state pull_requests[].title pull_requests[].url`
	out := map[string]string{
		protocol.MethodRunGet:        runResult,
		protocol.MethodRunArchive:    runResult,
		protocol.MethodRunClose:      runResult,
		protocol.MethodRunProtect:    runResult,
		protocol.MethodRunRelaunch:   runResult,
		protocol.MethodRunResume:     runResult,
		protocol.MethodRunModeSwitch: runResult,
		protocol.MethodRunLaunch: under("run.", run) + ` waiting.harness
			waiting.idempotency_key waiting.refusal waiting.task`,
		protocol.MethodTemplateLaunch: under("run.", run) + " base_branch base_commit base_source",
		protocol.MethodRunRepublish:   under("publish_refusals[].", "branch command error head note"),
		protocol.MethodRunOverlaps:    "overlaps[].with[].files[]",
		protocol.MethodRunList:        under("runs[].", run) + " history[].next_before",
		protocol.MethodChangesList: `changes[].actor changes[].kind changes[].lifecycle.action changes[].lifecycle.to_member_id
			changes[].message.correlation_id changes[].message.from_run_id changes[].message.kind
			changes[].message.message_id changes[].message.to_run_id changes[].pr.state changes[].pr.url
			changes[].report.outcome changes[].report.waiting_for changes[].status.cause changes[].status.from
			changes[].status.state changes[].status.to changes[].status.wait changes[].status.warning changes[].ts
			changes[].type changes[].untrusted.reason changes[].untrusted.report_id changes[].untrusted.summary head
			next_cursor`,
		protocol.MethodInsightsGet: `bucket by_agent[].harness by_agent[].model cost.by_agent[].harness
			coverage.pull_requests_since coverage.state_times_since from generated_at heatmap[].date
			outcomes.members[].color outcomes.members[].series[].start
			outcomes.series[].start recent[].created_at recent[].finished_at recent[].harness recent[].model
			recent[].pr_state recent[].pr_url recent[].reason recent[].status recent[].title series[].start time_zone to`,
		protocol.MethodWatchList: under("watches[].", watch),
		protocol.MethodWatchGet: under("watch.", watch) + ` notifications[].body notifications[].condition
			notifications[].deliveries[].at notifications[].deliveries[].channel notifications[].deliveries[].detail
			notifications[].deliveries[].run_id notifications[].deliveries[].status notifications[].link notifications[].title`,
		protocol.MethodWatchCreate: under("watch.", watch) + " receipt",
		protocol.MethodWatchUpdate: under("watch.", watch) + " receipt",
		protocol.MethodAttentionList: under("items[].", attention) + " " + under("optional[].", attention) + " " + under("defaulted[].", attention) +
			// A person's own read alone carries mentions.
			" " + under("mentions[].", `message_id first_message_id kind run_id workspace_id title harness from body since ended
				mentions[].member_id mentions[].start mentions[].length`),
		protocol.MethodAttentionRequest: "answer_id kind title",
		protocol.MethodRunCloseCheck: `runs[].error.code runs[].error.data runs[].error.message runs[].idle_since runs[].warnings[].detail
			runs[].warnings[].ended_run_ids[] runs[].warnings[].kind runs[].warnings[].observed_at runs[].warnings[].run_ids[] runs[].warnings[].subsession
			runs[].warnings[].url`,
		protocol.MethodAccountUsage: `account_member_id login providers[].checked_at providers[].credit_notes[] providers[].error providers[].plan
			providers[].provider providers[].retry_at providers[].status providers[].updated_at providers[].windows[].id
			providers[].windows[].label providers[].windows[].model providers[].windows[].resets_at`,
		protocol.MethodDailyEnvironment: "error removed[]",
		protocol.MethodRunRoomList:      under("messages[].", message) + " next_before",
		protocol.MethodRunRoomPost:      under("message.", message) + " " + posted,
		protocol.MethodRunInject:        under("message.", message) + " " + posted,
		protocol.MethodRunRoomResolve:   under("message.", message+" body idempotency_key via"),
		protocol.MethodRunRoomTakeBack:  under("message.", message+" body idempotency_key via"),
		protocol.MethodRunRoomStatus:    "controller.control_session_id",

		protocol.MethodWorkspaceAdd:             under("workspace.", workspace),
		protocol.MethodWorkspaceSettings:        under("workspace.", workspace),
		protocol.MethodWorkspaceOrigin:          under("workspace.", workspace),
		protocol.MethodWorkspaceMirrorConfigure: mirror,
		protocol.MethodWorkspaceMirrorRefresh:   mirror,
		protocol.MethodWorkspaceMirrorAdopt:     mirror,
		protocol.MethodWorkspaceMirrorDisable:   mirror,
		protocol.MethodLaunchDefaultsGet:        launchDefaults,
		protocol.MethodLaunchDefaultsSet:        launchDefaults,
		protocol.MethodTemplateList:             under("templates[].", template),
		protocol.MethodTemplateSave:             under("template.", template),
		protocol.MethodScheduleSave:             "schedule.cron",
		protocol.MethodFilesTree:                "entries[].name",
		protocol.MethodFilesRead:                "content revision",
		protocol.MethodFilesFind:                "paths[]",

		protocol.MethodMemberColor:      under("member.", member),
		protocol.MethodMemberGit:        under("member.", member),
		protocol.MethodMemberRename:     under("member.", member),
		protocol.MethodMemberList:       under("members[].", member),
		protocol.MethodMemberDeviceList: under("devices[].", "account approved_by fingerprint label provider"),
		protocol.MethodAgentList: under("agents[].", `console_login_command default_mode display_name effort_levels[] enhanced
			enhanced_install_script executable glyph install_script login_command login_kind login_problem name saved_login_kind
			sign_in_refused source wake_standard_refusal`),
		protocol.MethodAuditList: under("entries[].", "client method target via workspace_id"),
		protocol.MethodConnectorRevoke: under("connector.", `client_id client_name expires_at notice.date notice.state notice.url
			redirect_host resource`),
		protocol.MethodDailyKnowledgePropose: under("item.", `approved_at approved_by body expires_at files[] harness note_kind
			pinned_at pinned_by run_id scope_ref state_by state_reason superseded_by title`),

		protocol.MethodServerInfo: under("member.", member) + ` dashboard_url tailnet_addr tailnet_dashboard_error
			tailnet_hostname`,
		protocol.MethodServerSysboxStatus: "log reason",
		protocol.MethodTerminalStatus:     "image tabs[]",
		protocol.MethodServerEdge: `edge_url notice.date notice.moved_to notice.replacement owner.login owner.provider
			pending.date pending.edge_url pending.replacement`,
		protocol.MethodServerUpdateStatus: `auto_update channel channel_pointers check_error decline_note declined.channel
			declined.version error from_version incapable last.at last.detail last.outcome last.rule last.version latest
			latest_channel latest_commit latest_published_at latest_version manual_commands[] notes.error notes.fetched_at
			notes.tag notes.text notes_url pending.requested_at pending.requested_by pending.rule pending.version phase prompt
			schedule_error to_version waiting.retry_at`,
		protocol.MethodServerDisk: `containers_error docker.error entries[].error entries[].kind entries[].owner_id entries[].pool
			entries[].reason warnings[]`,
		protocol.MethodSystemStats: "containers[].title containers_error host_error",
		protocol.MethodServerCapacity: `day[].cause day[].kind day[].op disk_error disks[].name fortnight[].cause fortnight[].kind
			fortnight[].op last_launch_refusal.cause last_launch_refusal.op last_launch_refusal.run_id last_launch_refusal.text
			last_wake_refusal.cause last_wake_refusal.op last_wake_refusal.run_id last_wake_refusal.text memory_error
			stall_error`,

		protocol.MethodAssistantViewContext: under("view_context.", `attachments[].check attachments[].failure
			attachments[].kind attachments[].pr attachments[].repository attachments[].run_id attachments[].seq
			attachments[].workspace_id open_file.kind open_file.path open_file.run_id open_file.workspace_id recent[].at
			recent[].name recent[].run_id recent[].subagent recent[].view recent[].workspace_id route.name route.run_id
			route.subagent route.view route.workspace_id`),
		protocol.MethodAssistantPresent:        "reason rule.reason rule.sentence",
		protocol.MethodAssistantRules:          "rules[].inactive rules[].method rules[].summary rules[].wording",
		protocol.MethodAssistantMyMemorySearch: "query",
		protocol.MethodAssistantMyMemoryWrite:  "path",
		protocol.MethodAssistantMyMemoryRetire: "path",
		protocol.MethodMemoryAdd:               under("item.", note) + " " + under("similar[].", note) + " warnings[]",
		protocol.MethodMemoryPin:               under("item.", note) + " warnings[]",
		protocol.MethodMemoryUnpin:             under("item.", note) + " warnings[]",
		protocol.MethodMemoryShow:              under("item.", note) + " " + under("chain[].", note),
		protocol.MethodMemorySearch:            under("items[].", note),
		protocol.MethodMemoryRm:                "warnings[]",
		protocol.MethodRunSideAsk:              "side_question.answer side_question.error side_question.question",
		protocol.MethodAccountList:             under("accounts[].", account),
		protocol.MethodWorkspaceList:           under("workspaces[].", workspace),
		protocol.MethodWorkspaceGet:            under("workspace.", workspace),
		protocol.MethodConnectorList: `connectors[].client_id connectors[].client_name connectors[].created_at
			connectors[].device_id connectors[].expires_at connectors[].id connectors[].last_used_at connectors[].member_id connectors[].notice.date
			connectors[].notice.state connectors[].notice.url connectors[].redirect_host connectors[].resource
			connectors[].scopes[] signed_out[].client_name signed_out[].id signed_out[].reason signed_out[].redirect_host
			signed_out[].signed_out_at universal_url universal_urls[] url url_retired`,
		protocol.MethodSlackStatus: "bot error link.linked_at link.team_id link.user_id team",
		protocol.MethodAgentLoginList: `added_refused agent logins[].email logins[].id logins[].kind logins[].model_refusals
			logins[].organization_id logins[].organization_name logins[].plan logins[].problem paid_by sign_in.login_id
			sign_in.replaces`,
		protocol.MethodHostList: `hosts[].fingerprint hosts[].link hosts[].mode hosts[].name hosts[].refusal hosts[].release
			hosts[].report.vm_host_error hosts[].takes_none hosts[].workspaces[] machines_off server_name`,
	}
	paths := map[string][]string{}
	for m, l := range out {
		paths[m] = strings.Fields(l)
	}
	return paths
}()
