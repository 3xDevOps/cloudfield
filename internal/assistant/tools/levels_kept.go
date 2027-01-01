package tools

import (
	"encoding/json"
	"maps"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// fieldSet is a set of reply paths.
type fieldSet map[string]bool

// keepPaths is the paths of lists, each a space-separated list.
func keepPaths(lists ...string) fieldSet {
	out := fieldSet{}
	for _, l := range lists {
		for _, p := range strings.Fields(l) {
			out[p] = true
		}
	}
	return out
}

// joined is the paths of every set.
func joined(sets ...fieldSet) fieldSet {
	out := fieldSet{}
	for _, s := range sets {
		maps.Copy(out, s)
	}
	return out
}

// under is list with each path under prefix.
func under(prefix, list string) string {
	paths := strings.Fields(list)
	for i, p := range paths {
		paths[i] = prefix + p
	}
	return strings.Join(paths, " ")
}

// kept are, by method, the fields of a success reply whose every writer is
// the server, or someone the method's source row resolves: numbers,
// booleans and times, ids the store makes, values a schema constraint or
// a check before the write holds to a fixed set, and words the row counts
// by who wrote them. Any other field set in a reply, but a label or an
// echo equal to its param, counts as outside text, and so does every
// success reply of a method with no entry.
var kept = map[string]fieldSet{
	MethodInstall:                keepPaths("id state"),
	protocol.MethodRunGet:        runResultKept,
	protocol.MethodRunArchive:    runResultKept,
	protocol.MethodRunClose:      runResultKept,
	protocol.MethodRunProtect:    runResultKept,
	protocol.MethodRunRelaunch:   runResultKept,
	protocol.MethodRunResume:     runResultKept,
	protocol.MethodRunModeSwitch: runResultKept,
	protocol.MethodRunLaunch: keepPaths(under("run.", runKept), "replayed",
		under("waiting.", "id workspace_id state created_at expires_at ended_at attempts passed"),
		under("limits.", "cpus memory_bytes pids"), under("limits_asked.", "cpus memory_bytes pids")),
	protocol.MethodTemplateLaunch:   keepPaths(under("run.", runKept), "replayed base_checked_at"),
	protocol.MethodRunKill:          keepPaths(),
	protocol.MethodRunPause:         keepPaths(),
	protocol.MethodRunRelease:       keepPaths(),
	protocol.MethodRunWake:          keepPaths(),
	protocol.MethodRunInterrupt:     keepPaths(),
	protocol.MethodRunDiscard:       keepPaths(),
	protocol.MethodRunHandoff:       keepPaths(),
	protocol.MethodRunConversation:  keepPaths("opened"),
	protocol.MethodRunChildrenAllow: keepPaths("children"),
	protocol.MethodRunInputRespond:  keepPaths("status"),
	protocol.MethodEnvSave:          keepPaths("image"),
	protocol.MethodRunReportGet:     keepPaths(under("report.", "id run_id outcome summary next_action body created_at summary_redacted")),
	protocol.MethodRunRepublish:     keepPaths(under("publish_refusals[].", "size whole bound retry kept outcome retry_reason")),
	protocol.MethodRunOverlaps:      keepPaths(under("overlaps[].", "run_id file_count with[].run_id with[].member_id with[].file_count")),
	protocol.MethodRunHeld: keepPaths(`lines[] window_seconds periods throttled_periods limit_cpus cpu_waited_percent
		frozen_before_restart frozen_since memory_saved_at last_frozen.from last_frozen.to last_memory_save.from
		last_memory_save.to`),
	protocol.MethodRunList: keepPaths(under("runs[].", runKept), under("history[].", `workspace_id finished finished_mine archived
		archived_mine failed failed_mine archived_failed archived_failed_mine owners[].member_id owners[].finished
		owners[].archived owners[].failed owners[].archived_failed`)),
	protocol.MethodChangesList: keepPaths("more", under("changes[].", `seq workspace_id run_id input.pending pr.number pr.merged
		untrusted.summary_redacted untrusted.reason_redacted`)),
	protocol.MethodInsightsGet: keepPaths("needs_you pull_requests.opened pull_requests.merged",
		under("totals.", runTotals), under("previous.", runTotals),
		under("series[].", "launched completed merged failed interrupted abandoned"), "heatmap[].runs",
		under("by_workspace[].", "workspace_id launched finished failed"), under("by_agent[].", "launched finished failed"),
		under("durations.", `runs_measured median_run_seconds p90_run_seconds state_runs_measured median_working_seconds
			median_waiting_seconds median_response_seconds`),
		under("cost.", costKept), under("cost.by_agent[].", costKept), "success.runs.succeeded success.runs.finished",
		under("outcomes.", under("runs.", outcomeKept)+" "+under("series[].runs.", outcomeKept)),
		under("outcomes.members[].", "member_id "+under("runs.", outcomeKept)+" "+under("series[].runs.", outcomeKept)),
		"recent[].run_id recent[].workspace_id recent[].duration_seconds recent[].title_redacted recent[].reason_redacted"),
	protocol.MethodWatchList:        keepPaths(under("watches[].", watchKept)),
	protocol.MethodWatchGet:         keepPaths(under("watch.", watchKept), under("notifications[].", notificationKept)),
	protocol.MethodWatchCreate:      keepPaths(under("watch.", watchKept)),
	protocol.MethodWatchUpdate:      keepPaths(under("watch.", watchKept)),
	protocol.MethodWatchDelete:      keepPaths(),
	protocol.MethodAttentionList:    keepPaths("read_at", under("items[].", attentionKept), under("optional[].", attentionKept), under("defaulted[].", attentionKept)),
	protocol.MethodAttentionRequest: keepPaths("run_id options"),
	protocol.MethodRunCloseCheck: keepPaths(under("runs[].", `run_id merged_pull_request warnings[].count
		warnings[].number warnings[].unconfirmed warnings[].other_sessions`)),
	protocol.MethodAccountUsage:     keepPaths("providers[].windows[].used_percent"),
	protocol.MethodDailyEnvironment: keepPaths("revision installed enhanced_installed"),
	protocol.MethodRunRoomList:      keepPaths("by_key", under("messages[].", roomMessageKept)),
	protocol.MethodRunRoomPost:      keepPaths(under("message.", roomMessageKept), "receipt"),
	protocol.MethodRunInject:        keepPaths(under("message.", roomMessageKept), "receipt"),
	protocol.MethodRunRoomResolve:   keepPaths(under("message.", roomMessageIDs)),
	protocol.MethodRunRoomTakeBack:  keepPaths(under("message.", roomMessageIDs)),
	protocol.MethodRunRoomStatus: keepPaths(`workspace_id run_id protected queued_steers watchers[] controller.member_id
		controller.connected controller.acquired_at controller.expires_at`),
	protocol.MethodPresenceRoster:         keepPaths(under("members[].", "member_id state watching[] last_seen")),
	protocol.MethodQuestionAnswer:         keepPaths("state version delivery"),
	protocol.MethodQuestionDismiss:        keepPaths("state version delivery"),
	protocol.MethodAccountList:            keepPaths("accounts[].id accounts[].pending"),
	protocol.MethodAgentLoginRename:       keepPaths(),
	protocol.MethodMemberInvitationRevoke: keepPaths(),
	protocol.MethodMemberColor:            keepPaths(under("member.", memberKept)),
	protocol.MethodMemberGit:              keepPaths(under("member.", memberKept)),
	protocol.MethodMemberRename:           keepPaths(under("member.", memberKept)),
	protocol.MethodMemberList:             keepPaths(under("members[].", memberKept), "merged_into"),
	protocol.MethodMemberDeviceList:       keepPaths(under("devices[].", "id member_id status created_at last_seen_at")),
	protocol.MethodAgentList: keepPaths(under("agents[].", `installed enhanced_installed switchable requires_new_vm unwindable side_questions
		standard_side_questions assistant_side_questions login_found login_blocks_launch enhanced_default api_key_login
		sign_in_sandbox`)),
	protocol.MethodGrantGet:    keepPaths(under("grant.", grantKept), under("ceiling.", ceilingKept), "pause.paused_at pause.via"),
	protocol.MethodGrantRevoke: keepPaths(under("grant.", grantKept)),
	protocol.MethodCeilingGet: keepPaths(under("ceiling.", ceilingKept), under("pause.", scopePauseKept),
		under("server_pause.", scopePauseKept)),
	protocol.MethodCostReport: keepPaths("workspace_id members[].member_id runs[].run_id runs[].member_id runs[].recorded_at",
		under("total.", costRollup), under("members[].rollup.", costRollup),
		"runs[].input_tokens runs[].output_tokens runs[].cost_usd runs[].metered"),
	protocol.MethodBudgetGet: keepPaths(`workspace_id state advisory budget.workspace_id budget.limit_usd budget.warn_usd
		budget.override budget.updated_by budget.updated_at`, under("spend.", costRollup)),
	protocol.MethodAuditList:       keepPaths("next_before", under("entries[].", "seq code security at member_id connector_id outcome")),
	protocol.MethodNotifyPrefsGet:  keepPaths(notifyKept),
	protocol.MethodNotifyPrefsSet:  keepPaths(notifyKept),
	protocol.MethodConnectorRevoke: keepPaths(under("connector.", "id member_id device_id scopes[] created_at last_used_at")),
	protocol.MethodDailyKnowledgePropose: keepPaths(under("item.", `id type workspace_id scope state trust owner_id source author_id
		directive version created_at updated_at`)),
	protocol.MethodWorkspaceList:            keepPaths(under("workspaces[].", workspaceKept)),
	protocol.MethodWorkspaceGet:             keepPaths(under("workspace.", workspaceKept)),
	protocol.MethodWorkspaceAdd:             keepPaths(under("workspace.", workspaceKept)),
	protocol.MethodWorkspaceSettings:        keepPaths(under("workspace.", workspaceKept)),
	protocol.MethodWorkspaceOrigin:          keepPaths(under("workspace.", workspaceKept)),
	protocol.MethodWorkspaceDelete:          keepPaths("ok"),
	protocol.MethodWorkspaceAccessList:      keepPaths(workspaceAccessKept),
	protocol.MethodWorkspaceAccessRevoke:    keepPaths(workspaceAccessKept),
	protocol.MethodWorkspaceMirrorConfigure: keepPaths(mirrorKept),
	protocol.MethodWorkspaceMirrorRefresh:   keepPaths(mirrorKept),
	protocol.MethodWorkspaceMirrorAdopt:     keepPaths(mirrorKept),
	protocol.MethodWorkspaceMirrorDisable:   keepPaths(mirrorKept),
	protocol.MethodWorkspaceMirrorWarm:      keepPaths(),
	protocol.MethodLaunchDefaultsGet:        keepPaths(launchDefaultsKept),
	protocol.MethodLaunchDefaultsSet:        keepPaths(launchDefaultsKept),
	protocol.MethodTemplateList:             keepPaths(under("templates[].", templateKept)),
	protocol.MethodTemplateSave:             keepPaths(under("template.", templateKept)),
	protocol.MethodTemplateDelete:           keepPaths(),
	protocol.MethodScheduleSave:             keepPaths(under("schedule.", "id workspace_id member_id created_at last_fire_at next_fire_at")),
	protocol.MethodScheduleDelete:           keepPaths(),
	protocol.MethodFilesTree:                keepPaths("entries[].kind entries[].size"),
	protocol.MethodFilesRead:                keepPaths("truncated binary size writable"),
	protocol.MethodFilesFind:                keepPaths("truncated"),
	protocol.MethodConnectorList:            keepPaths("sign_in"),
	protocol.MethodSlackStatus:              keepPaths("configured connected"),
	protocol.MethodAgentLoginList: keepPaths("sign_in.console sign_in.ends_at",
		under("logins[].", "per_use automatic use_at_limit position")),
	protocol.MethodHostList: keepPaths(under("hosts[].", `id sessions session_cap environments environments_copied
		protocol round_trip_ms needs_update home_allowed
		link_since session_link_down refusal_at second_connection_at report_at joined_at
		report.mem_total_bytes report.mem_available_bytes report.mem_floor_bytes report.stall_avg60 report.stall_measured
		report.disk_total_bytes report.disk_free_bytes report.disk_floor_bytes report.cpu_count report.load1
		report.vms_awake report.vms_paused report.vms_frozen report.vms_saved report.kvm`)),
	protocol.MethodServerInfo: keepPaths(`server_version protocol_version time min_client_version features[]
		tailnet_identity_auth build hotfix min_client_build min_client_hotfix staging_git_unconfined carry_answers_note`, under("member.", memberKept)),
	protocol.MethodServerSysboxStatus: keepPaths("state"),
	protocol.MethodTerminalStatus:     keepPaths("running started_at saved_image"),
	protocol.MethodServerEdge: keepPaths(`server_id access_policy connected claimed notice.state notice.first_use
		notice.restart_pending pending.state pending.first_use`),
	protocol.MethodServerUpdateStatus: keepPaths(`server_version server_build server_hotfix auto_update_note checked_at
		channel_pending channel_wait declined.build declined.hotfix latest_build latest_hotfix notes.cut update_available
		capable pending.by_server waiting.runs waiting.paused waiting.shells waiting.starting`),
	protocol.MethodServerDisk: keepPaths(`used_bytes total_bytes free_bytes worktree_bytes transcript_bytes database_bytes
		repo_bytes home_bytes cache_bytes evidence_bytes scratch_bytes other_bytes snapshot_bytes vm_bytes vm_state_bytes
		truncated containers_measured_at containers[].owner_kind containers[].owner_id containers[].bytes sessions[].run_id
		sessions[].bytes sessions[].limit_bytes sessions[].kept entries[].owner_kind entries[].bytes entries[].retained_until`,
		under("docker.", `used_bytes total_bytes free_bytes images_bytes containers_bytes volumes_bytes build_cache_bytes
			reclaimable_bytes shared_filesystem`)),
	protocol.MethodSystemStats: keepPaths(`interval_ms retention_ms containers_at_ms others.containers others.cpu_cores
		others.memory_bytes`, under("host.", "cpu_cores memory_total_bytes swap_total_bytes uptime_seconds"),
		under("samples[].", `t_ms cpu_user cpu_system cpu_iowait cpu_steal memory_used_bytes memory_available_bytes
			memory_free_bytes swap_used_bytes load1 load5 load15 net_rx_bps net_tx_bps disk_read_bps disk_write_bps
			pressure_cpu pressure_memory pressure_io`),
		under("containers[].", `title_redacted owner_kind owner_id member_id workspace_id status cpu_cores cpu_limit_cores
			cpu_throttled_percent memory_bytes host_memory_bytes memory_limit_bytes pids pids_limit net_rx_bps net_tx_bps
			disk_read_bps disk_write_bps`)),
	protocol.MethodServerCapacity: keepPaths(`cpu_count memory_total_bytes memory_available_bytes memory_floor_bytes start_memory_bytes
		server_stall server_stall_limit host_stall host_stall_limit start_disk_bytes disk_unchecked awake_vm_seconds_day
		awake_vm_seconds_fortnight last_launch_refusal.at last_wake_refusal.at`,
		under("disks[].", "total_bytes free_bytes reserve_bytes save_band_bytes booked_bytes"),
		under("vms.", "awake frozen paused saved stopped closed"), under("day[].", capacityCount),
		under("fortnight[].", capacityCount)),
	protocol.MethodAssistantDocs: keepPaths("topics[] text"),
	protocol.MethodAssistantViewContext: keepPaths(under("view_context.", "version captured_at route.at"),
		"source age_seconds connected"),
	protocol.MethodAssistantPreferences: keepPaths(under("preferences[].", "id text scope source updated_at")),
	protocol.MethodAssistantRemember:    keepPaths(under("preference.", preferenceKept), under("previous.", preferenceKept)),
	protocol.MethodAssistantForget:      keepPaths(under("deleted.", preferenceKept)),
	protocol.MethodAssistantPresent:     keepPaths("request_id state limit rule.state rule.rule_id rule.enforcement"),
	protocol.MethodAssistantRules:       keepPaths(under("rules[].", "id created_at last_used_at uses")),
	protocol.MethodAssistantRuleRevoke:  keepPaths(),
	protocol.MethodAssistantMyMemoryRead: keepPaths("level", under("entry.", `id path kind effect rule_id workspace_id share state
		written_by source trust reason reason_by until supersedes superseded_by body unreached confirmed touched_private
		person_only version use_count said_at kept_at last_used_at created_at updated_at`)),
	protocol.MethodAssistantMyMemorySearch: keepPaths("level more", under("results[].", "source path kind state trust text version date")),
	protocol.MethodAssistantMyMemoryWrite:  keepPaths("id state version created previous"),
	protocol.MethodAssistantMyMemoryRetire: keepPaths("id state version created previous"),
	protocol.MethodMemoryAdd:               keepPaths("duplicate", under("item.", memoryKept), under("similar[].", memoryKept)),
	protocol.MethodMemoryPin:               keepPaths(under("item.", memoryKept)),
	protocol.MethodMemoryUnpin:             keepPaths(under("item.", memoryKept)),
	protocol.MethodMemoryShow:              keepPaths(under("item.", memoryKept), under("chain[].", memoryKept)),
	protocol.MethodMemorySearch:            keepPaths("next_cursor", under("items[].", memoryKept)),
	protocol.MethodMemoryRm:                keepPaths("ids[]"),
	protocol.MethodRunSideAsk:              keepPaths(under("side_question.", "id run_id asker_member_id state created_at answered_at")),
}

// echo is a reply field that repeats the call's param. It is kept only
// when its value equals the param and, with asker set, when the reply's
// asker field names the member the Assistant acts for.
type echo struct{ path, param, asker string }

// echoes are, by method, the reply fields kept only as an echo.
var echoes = map[string][]echo{
	protocol.MethodAssistantMyMemorySearch: {{path: "query", param: "query"}},
	protocol.MethodAssistantMyMemoryWrite:  {{path: "path", param: "path"}},
	protocol.MethodAssistantMyMemoryRetire: {{path: "path", param: "path"}},
	protocol.MethodScheduleSave:            {{path: "schedule.cron", param: "cron"}},
	protocol.MethodRunSideAsk: {{path: "side_question.question", param: "question",
		asker: "side_question.asker_member_id"}},
}

// echoed is the echoes of method in reply that equal the call's params,
// for member.
func echoed(method, member string, params json.RawMessage, reply any) fieldSet {
	var p any
	_ = json.Unmarshal(params, &p)
	out := fieldSet{}
	for _, e := range echoes[method] {
		v, ok := at(reply, e.path).(string)
		if ok && v == at(p, e.param) && (e.asker == "" || at(reply, e.asker) == member) {
			out[e.path] = true
		}
	}
	return out
}

// at is the value at path, dot-separated, in v, or nil.
func at(v any, path string) any {
	for k := range strings.SplitSeq(path, ".") {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	return v
}

// labels are, by method, the reply fields that hold a name a member set:
// a teammate's words, whoever's name it is.
var labels = map[string]fieldSet{
	protocol.MethodRunGet:            runLabels,
	protocol.MethodRunArchive:        runLabels,
	protocol.MethodRunClose:          runLabels,
	protocol.MethodRunProtect:        runLabels,
	protocol.MethodRunRelaunch:       runLabels,
	protocol.MethodRunResume:         runLabels,
	protocol.MethodRunModeSwitch:     runLabels,
	protocol.MethodRunLaunch:         runLabels,
	protocol.MethodTemplateLaunch:    runLabels,
	protocol.MethodRunList:           keepPaths("runs[].carry.locked runs[].carry.paused_workspace"),
	protocol.MethodRunRoomList:       keepPaths("messages[].actor_display_name"),
	protocol.MethodRunRoomPost:       keepPaths("message.actor_display_name"),
	protocol.MethodRunInject:         keepPaths("message.actor_display_name"),
	protocol.MethodRunRoomResolve:    keepPaths("message.actor_display_name"),
	protocol.MethodRunRoomTakeBack:   keepPaths("message.actor_display_name"),
	protocol.MethodWorkspaceList:     keepPaths("workspaces[].name"),
	protocol.MethodWorkspaceGet:      keepPaths("workspace.name"),
	protocol.MethodWorkspaceAdd:      keepPaths("workspace.name"),
	protocol.MethodWorkspaceSettings: keepPaths("workspace.name"),
	protocol.MethodWorkspaceOrigin:   keepPaths("workspace.name"),
	protocol.MethodMemberColor:       keepPaths("member.display_name"),
	protocol.MethodMemberGit:         keepPaths("member.display_name"),
	protocol.MethodMemberRename:      keepPaths("member.display_name"),
	protocol.MethodMemberList:        keepPaths("members[].display_name"),
	protocol.MethodServerInfo:        keepPaths("member.display_name"),
	protocol.MethodAccountList:       keepPaths("accounts[].display_name"),
	protocol.MethodInsightsGet:       keepPaths("by_workspace[].name outcomes.members[].display_name"),
	protocol.MethodAttentionList: keepPaths("items[].question.pictures_requested.by_name",
		"optional[].question.pictures_requested.by_name", "defaulted[].question.pictures_requested.by_name"),
	protocol.MethodAgentLoginList: keepPaths("logins[].name sign_in.name"),
	protocol.MethodTemplateList:   keepPaths("templates[].name"),
	protocol.MethodTemplateSave:   keepPaths("template.name"),
	protocol.MethodScheduleSave:   keepPaths("schedule.template"),
	protocol.MethodMemoryAdd:      keepPaths(under("item.", noteLabels), under("similar[].", noteLabels)),
	protocol.MethodMemoryPin:      keepPaths(under("item.", noteLabels)),
	protocol.MethodMemoryUnpin:    keepPaths(under("item.", noteLabels)),
	protocol.MethodMemoryShow:     keepPaths(under("item.", noteLabels), under("chain[].", noteLabels)),
	protocol.MethodMemorySearch:   keepPaths(under("items[].", noteLabels)),
}

const noteLabels = "author_name pinned_by_name"

// runLabels are the labels of a reply that holds one session: who controls
// it, by name, when that keeps its owner from changing its carry mark, and
// the name of the workspace whose Pause holds its Assistant.
var runLabels = keepPaths("run.carry.locked run.carry.paused_workspace")

// memoryKept are a team note's kept fields. Its title and body are not: a
// connector or a teammate's answer may have written them.
const memoryKept = `id workspace_id kind scope source author_id run_id pr_number superseded_by invalid_at
	pinned_by pinned_at created_at updated_at`

// runResultKept are the kept fields of a reply that holds one session.
var runResultKept = keepPaths(under("run.", runKept), `pull_requests[].repo pull_requests[].number pull_requests[].draft
	pull_requests[].merged_at pull_requests[].checked_at`)

// runKept are the kept fields of a session object. Its words, the strings
// its agent, adapter, terminal, git or a forge report, and what a
// workspace's settings give it are not.
const runKept = `id workspace_id member_id account_member_id launched_by requested_account_member_id
	controller_member_id last_controller_member_id parent_run_id root_run_id
	profile_snapshot_id status prompt_policy branch_source
	created_at started_at finished_at status_changed_at archived_at review_changed_at last_commit_at
	oldest_unacked_at base_checked_at asleep_since waking_since wake_error_since needs_you_since wait.verified_at
	account_login_per_use task_bytes subsessions.finished subsessions.failed open_subsessions acp status_seq paused resume_waiting
	asleep_saved asleep_in_memory waking conversation_resumable protected outcome_unseen finish_unopened
	unanswered_questions unacked_messages detached repos[].primary
	machine.id machine.state machine.since machine.saved_at
	sandbox.waits_for_room
	sandbox.disk.bytes sandbox.disk.limit_bytes sandbox.disk.allowance_bytes sandbox.disk.bound_bytes sandbox.disk.parts.root
	sandbox.disk.parts.data sandbox.disk.parts.cache sandbox.disk.parts.state sandbox.disk.parts.checkouts
	sandbox.disk.parts.memory sandbox.disk.parts.base
	publish_refusals[].size publish_refusals[].whole publish_refusals[].bound publish_refusals[].retry
	publish_refusals[].kept wait_conditions[].revision wait_conditions[].number
	wait_conditions[].observed.checks.passed wait_conditions[].observed.checks.failed
	wait_conditions[].observed.checks.pending wait_conditions[].observed.checks.cancelled
	wait_conditions[].observed.checks.required_only wait_conditions[].observed.in_merge_queue
	wait_conditions[].consecutive_failures wait_conditions[].delivery_attempts
	title_redacted reason_redacted task_redacted branch_redacted carry.mode carry.reason carry.mark
	carry.version carry.liftable carry.lifted_at carry.pre_setup carry.ordinary carry.subsessions carry.paused carry.paused_by[] carry.paused_elsewhere
	carry.unconfined carry.no_device carry.still_carried`

const (
	runTotals   = "launched completed merged failed interrupted abandoned killed active finished"
	costKept    = "metered_runs unmetered_runs cost_usd input_tokens output_tokens total_tokens"
	outcomeKept = "done failed abandoned"
)

// watchKept are a watch's kept fields.
var watchKept = `id member_id workspace_id target.kind target.run_id state created_at updated_at expires_at last_check_at next_check_at link
	target.number adopted observed.checks.passed observed.checks.failed observed.checks.pending observed.checks.cancelled
	observed.checks.required_only observed.checks.required.passed observed.checks.required.failed
	observed.checks.required.pending observed.checks.required.cancelled ` + under("last_notification.", notificationKept)

const notificationKept = "id watch_id created_at"

// attentionKept are an attention item's kept fields: a room message by its
// sender, and a session's question by its tree.
const attentionKept = `kind run_id workspace_id since status_seq status_changed_at request.carry message.id message.body message.from message.via
	question.text question.source question.options[].label question.reason question.version question.current_dirty
	question.options[].pictures[].verified question.options[].pictures[].width question.options[].pictures[].height
	question.options[].pictures[].expired question.in_person question.ended question.to_parent question.answers
	request.carry_kind hold.state hold.until hold.waited hold.why`

// roomMessageKept are a room message's kept fields: its body and key by
// its sender, including the notes a person sends on a capture.
const roomMessageKept = "via body idempotency_key " + roomMessageIDs

// roomMessageIDs are the fields of a room message the server writes.
const roomMessageIDs = `id workspace_id run_id actor_id kind state decided_by resolved_by
	deliver_after decided_at delivered_at resolved_at created_at updated_at
	anchor.start_line anchor.end_line anchor.transcript_offset behind_turn_steerable awaits_conversation
	mentions[].member_id mentions[].start mentions[].length`

const workspaceKept = "id owner_member_id questions knowledge"

const (
	workspaceAccessKept = "workspace_id owner_member_id grants[].member_id grants[].granted_by grants[].created_at"
	mirrorKept          = `enabled generation github_user_id github_member_id auth status warning created_at updated_at
		last_attempt_at last_success_at`
	launchDefaultsKept = `revision source updated_at defaults.account_member_id defaults.fallback.policy
		defaults.fallback.order[] defaults.permission permission_prompts.state permission_prompts.set_at
		permission_prompts.sessions launch_permission_prompts`
	templateKept   = "id workspace_id mode permission created_at version budget_usd"
	memberKept     = "id role pending"
	grantKept      = "id workspace_id version capabilities[] expires_at revoked written_via updated_at level level_version rule_id"
	ceilingKept    = "workspace_id version capabilities[] written_by updated_at level"
	scopePauseKept = "server workspace_id paused_at paused_by via"
	costRollup     = "runs metered_runs unmetered_runs input_tokens output_tokens cost_usd"
	notifyKept     = "push level digest.at digest.tz quiet_hours.start quiet_hours.end quiet_hours.tz destinations.push_devices"
	preferenceKept = "id workspace_id text source source_ref enabled created_at updated_at last_used_at"
	capacityCount  = `count available_bytes floor_bytes used_bytes idle_hour_bytes vm_bytes waited_seconds max_waited_seconds
		last_at`
)
