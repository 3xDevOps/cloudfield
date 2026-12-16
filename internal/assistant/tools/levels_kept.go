package tools

import (
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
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

// under is list with each path under prefix.
func under(prefix, list string) string {
	paths := strings.Fields(list)
	for i, p := range paths {
		paths[i] = prefix + p
	}
	return strings.Join(paths, " ")
}

// kept are, by method, the fields of a success reply the server writes or
// its source row resolves by who wrote them. Any other field set in a
// reply counts as outside text, and so does every success reply of a
// method with no entry. Labels a person or another system sets, such as
// display names, workspace names, a connector's client name, Slack's team
// and bot names, a login's organisation name and a host's name, are not
// kept.
var kept = map[string]fieldSet{
	protocol.MethodRunGet: keepPaths(under("run.", runKept),
		under("pull_requests[].", "repo repository number url state head_branch base_branch draft merged_at checked_at")),
	protocol.MethodRunList: keepPaths(under("runs[].", runKept), under("history[].", `workspace_id next_before finished finished_mine
		archived archived_mine failed failed_mine archived_failed archived_failed_mine owners[].member_id owners[].finished
		owners[].archived owners[].failed owners[].archived_failed`)),
	protocol.MethodChangesList: keepPaths("next_cursor more head", under("changes[].", `seq ts kind type workspace_id run_id actor
		status.from status.to status.state status.cause status.wait input.pending report.outcome report.waiting_for
		message.message_id message.from_run_id message.to_run_id message.kind message.correlation_id
		pr.number pr.state pr.url pr.merged lifecycle.action lifecycle.to_member_id untrusted.report_id`)),
	protocol.MethodInsightsGet: keepPaths(`generated_at from to time_zone bucket needs_you coverage.state_times_since
		coverage.pull_requests_since pull_requests.opened pull_requests.merged`,
		under("totals.", runTotals), under("previous.", runTotals),
		under("series[].", "start launched completed merged failed interrupted abandoned"), "heatmap[].date heatmap[].runs",
		under("by_workspace[].", "workspace_id launched finished failed"), under("by_agent[].", "harness model launched finished failed"),
		under("durations.", `runs_measured median_run_seconds p90_run_seconds state_runs_measured median_working_seconds
			median_waiting_seconds median_response_seconds`),
		under("cost.", costKept), under("cost.by_agent[].", "harness "+costKept), "success.runs.succeeded success.runs.finished",
		under("outcomes.", under("runs.", outcomeKept)+" series[].start "+under("series[].runs.", outcomeKept)),
		under("outcomes.members[].", "member_id color "+under("runs.", outcomeKept)+" series[].start "+under("series[].runs.", outcomeKept)),
		under("recent[].", "run_id title workspace_id status harness model created_at finished_at duration_seconds pr_url pr_state")),
	protocol.MethodWatchList:        keepPaths(under("watches[].", watchKept)),
	protocol.MethodWatchGet:         keepPaths(under("watch.", watchKept), under("notifications[].", notificationKept)),
	protocol.MethodWatchCreate:      keepPaths(under("watch.", watchKept), "receipt"),
	protocol.MethodWatchUpdate:      keepPaths(under("watch.", watchKept), "receipt"),
	protocol.MethodWatchDelete:      keepPaths(),
	protocol.MethodAttentionList:    keepPaths("read_at", under("items[].", attentionKept), under("defaulted[].", attentionKept)),
	protocol.MethodAttentionRequest: keepPaths("run_id answer_id kind options"),
	protocol.MethodRunCloseCheck: keepPaths(under("runs[].", `run_id merged_pull_request idle_since error.code
		warnings[].kind warnings[].url warnings[].count warnings[].run_ids[] warnings[].subsession warnings[].number warnings[].observed_at`)),
	protocol.MethodAccountUsage: keepPaths("account_member_id login",
		under("providers[].", "provider status updated_at checked_at retry_at windows[].id windows[].used_percent windows[].resets_at")),
	protocol.MethodDailyEnvironment: keepPaths("revision installed enhanced_installed removed[]"),
	protocol.MethodRunRoomList:      keepPaths("next_before by_key", under("messages[].", roomMessageKept)),
	protocol.MethodRunRoomPost:      keepPaths("receipt outcome not_delivered", under("message.", roomMessageKept)),
	protocol.MethodRunInject:        keepPaths("receipt outcome not_delivered", under("message.", roomMessageKept)),
	protocol.MethodAccountList:      keepPaths(under("accounts[].", "id color role pending"), under("shared_with[].", "id color role pending")),
	protocol.MethodWorkspaceList:    keepPaths(under("workspaces[].", workspaceKept)),
	protocol.MethodWorkspaceGet:     keepPaths(under("workspace.", workspaceKept)),
	protocol.MethodConnectorList: keepPaths("url universal_url universal_urls[] sign_in", under("connectors[].", `id member_id client_id
		device_id resource scopes[] created_at last_used_at notice.state notice.url notice.date`)),
	protocol.MethodSlackStatus: keepPaths("configured connected link.user_id link.team_id link.linked_at"),
	protocol.MethodAgentLoginList: keepPaths("agent share_new sign_in.login_id sign_in.replaces sign_in.console sign_in.ends_at",
		under("logins[].", "id kind organization_id per_use automatic shared position")),
	protocol.MethodHostList: keepPaths(under("hosts[].", `id fingerprint mode session_cap protocol link link_since round_trip_ms
		needs_update refusal_at second_connection_at report_at joined_at home_allowed workspaces[]
		report.mem_total_bytes report.mem_available_bytes report.mem_floor_bytes report.stall_avg60 report.stall_measured
		report.disk_total_bytes report.disk_free_bytes report.disk_floor_bytes report.cpu_count report.load1
		report.vms_awake report.vms_paused report.vms_frozen report.vms_saved report.kvm`)),
}

// runKept are the kept fields of a session object: the server's, and the
// words of the session's tree, which its row resolves by that tree. Its
// diagnostics, the titles a forge or a request's command sets, a wait
// condition's forge text and a connector's or login's name are not.
const runKept = `id workspace_id member_id account_member_id account_login account_login_per_use task task_bytes
	subsessions.finished subsessions.failed subsessions.next_before title harness mode model refused_model effort permission
	prompt_policy auto_allow.from auto_allow.set_by auto_allow.set_at auto_allow.source auto_allow_off auto_allow_lost_by
	launched_by acp status reason state status_seq cause stalled wait.kind wait.detail wait.verified_at
	liveness.phase liveness.last_progress_at liveness.connected_at liveness.transport turn_started_at
	requested_account_member_id fallback_account_member_ids[] no_fallback paused asleep_since asleep_saved asleep_in_memory
	waking waking_since wake_error_since conversation_resumable
	sandbox.state sandbox.step sandbox.retry_at sandbox.released_at sandbox.ended_before sandbox.released_for sandbox.instance
	sandbox.disk.bytes sandbox.disk.limit_bytes sandbox.disk.allowance_bytes sandbox.disk.measured_at
	sandbox.disk.parts.root sandbox.disk.parts.data sandbox.disk.parts.cache sandbox.disk.parts.state
	sandbox.disk.parts.checkouts sandbox.disk.parts.memory sandbox.disk.parts.base
	publish_refusals[].branch publish_refusals[].outcome publish_refusals[].head publish_refusals[].size
	publish_refusals[].whole publish_refusals[].bound publish_refusals[].retry publish_refusals[].kept
	checkout_refused.since checkout_refused.reported controller_member_id last_controller_member_id switching
	pending_inputs[].id pending_inputs[].session_id pending_inputs[].kind pending_inputs[].for
	wait_conditions[].id wait_conditions[].revision wait_conditions[].spec wait_conditions[].kind wait_conditions[].repo
	wait_conditions[].number wait_conditions[].run_id wait_conditions[].state wait_conditions[].outcome
	wait_conditions[].observed.pr_state wait_conditions[].observed.head_sha wait_conditions[].observed.merged_at
	wait_conditions[].observed.checks.passed wait_conditions[].observed.checks.failed wait_conditions[].observed.checks.pending
	wait_conditions[].observed.checks.cancelled wait_conditions[].observed.checks.required_only
	wait_conditions[].observed.run_status wait_conditions[].observed.in_merge_queue wait_conditions[].observed.ready_since
	wait_conditions[].observed.queue_checked_at wait_conditions[].observed.conflict_since wait_conditions[].head_sha
	wait_conditions[].created_at wait_conditions[].last_checked_at wait_conditions[].source_checked_at
	wait_conditions[].next_check_at wait_conditions[].consecutive_failures wait_conditions[].last_error_at
	wait_conditions[].resolved_at wait_conditions[].delivered_at wait_conditions[].delivery_attempts
	wait_conditions[].expires_at wait_conditions[].ended_cause wait_conditions[].ended_by_member_id
	branch branch_source last_commit last_commit_at protected archived_at outcome_unseen finish_unopened review review_changed_at
	created_at started_at finished_at status_changed_at needs_you_since profile_snapshot_id unanswered_questions
	unacked_messages oldest_unacked_at parent_run_id root_run_id child_purpose detached children
	base_commit base_branch base_source base_checked_at repos[].workspace_id repos[].branch repos[].base_branch repos[].primary`

const (
	runTotals   = "launched completed merged failed interrupted abandoned killed active finished"
	costKept    = "metered_runs unmetered_runs cost_usd input_tokens output_tokens total_tokens"
	outcomeKept = "done failed abandoned"
)

// watchKept are a watch's kept fields. Its target's title, its label, its
// error, a forge's check names, the summary of what it observed and a
// notice's words are not.
var watchKept = `id member_id workspace_id target.kind target.run_id target.repo target.number conditions[] state source
	adopted created_at updated_at expires_at last_check_at next_check_at link relay_to[]
	observed.run_status observed.activity observed.need observed.pr_state observed.head_sha observed.review_state
	observed.checks.passed observed.checks.failed observed.checks.pending observed.checks.cancelled observed.checks.required_only
	observed.checks.required.passed observed.checks.required.failed observed.checks.required.pending
	observed.checks.required.cancelled ` + under("last_notification.", notificationKept)

const notificationKept = `id watch_id condition link created_at deliveries[].channel deliveries[].status deliveries[].at
	deliveries[].run_id`

// attentionKept are an attention item's kept fields: a session's words by
// its tree and a message by its sender. Its reason, which can quote a
// failure, and a request's title, schema and link are not.
const attentionKept = `kind run_id workspace_id title harness since stalled released_for
	request.id request.kind request.options[].id request.options[].label request.options[].kind request.tool_kind request.carry
	message.id message.body message.from message.via
	question.id question.version question.group.id question.group.name question.current_revision question.current_dirty
	question.text question.source question.options[].id question.options[].label
	question.options[].pictures[].packet_id question.options[].pictures[].artifact_id question.options[].pictures[].viewport
	question.options[].pictures[].caption question.options[].pictures[].alt question.options[].pictures[].digest
	question.options[].pictures[].revision question.options[].pictures[].verified question.options[].pictures[].width
	question.options[].pictures[].height question.options[].pictures[].expired
	question.pick question.reason question.default question.deadline question.urgency question.in_person question.state
	question.ended question.to_parent question.answers question.pictures_requested.at card.id card.expires_at`

// roomMessageKept are a room message's kept fields: its body by its
// sender, including the notes a person sends on a capture. The sender's
// display name and a delivery failure are not.
const roomMessageKept = `id workspace_id run_id actor_id via body kind attachments[] anchor.kind anchor.path anchor.start_line
	anchor.end_line anchor.transcript_offset correlation_id idempotency_key state deliver_after decided_by decided_at
	delivered_at agent_delivery resolved_at resolved_by resolution created_at updated_at behind_turn_since
	behind_turn_steerable awaits_conversation cause`

// workspaceKept are a workspace's kept fields; its name, origin and branch
// names are a person's.
const workspaceKept = "id steer_others owner_member_id questions knowledge role created_at"
