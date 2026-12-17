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

// kept are, by method, the fields of a success reply whose every writer is
// the server, or someone the method's source row resolves: numbers,
// booleans and times, ids the store makes, values a schema constraint or
// a check before the write holds to a fixed set, and words the row counts
// by who wrote them. Any other field set in a reply counts as outside
// text, and so does every success reply of a method with no entry.
var kept = map[string]fieldSet{
	protocol.MethodRunGet: keepPaths(under("run.", runKept), "pull_requests[].repo pull_requests[].number pull_requests[].draft",
		"pull_requests[].merged_at pull_requests[].checked_at"),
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
	protocol.MethodAttentionList:    keepPaths("read_at", under("items[].", attentionKept), under("defaulted[].", attentionKept)),
	protocol.MethodAttentionRequest: keepPaths("run_id options"),
	protocol.MethodRunCloseCheck: keepPaths(under("runs[].", `run_id merged_pull_request warnings[].count
		warnings[].number`)),
	protocol.MethodAccountUsage:     keepPaths("providers[].windows[].used_percent"),
	protocol.MethodDailyEnvironment: keepPaths("revision installed enhanced_installed"),
	protocol.MethodRunRoomList:      keepPaths("by_key", under("messages[].", roomMessageKept)),
	protocol.MethodRunRoomPost:      keepPaths(under("message.", roomMessageKept)),
	protocol.MethodRunInject:        keepPaths(under("message.", roomMessageKept)),
	protocol.MethodAccountList:      keepPaths("accounts[].id accounts[].pending shared_with[].id shared_with[].pending"),
	protocol.MethodWorkspaceList:    keepPaths(under("workspaces[].", workspaceKept)),
	protocol.MethodWorkspaceGet:     keepPaths(under("workspace.", workspaceKept)),
	protocol.MethodConnectorList:    keepPaths("sign_in"),
	protocol.MethodSlackStatus:      keepPaths("configured connected"),
	protocol.MethodAgentLoginList: keepPaths("share_new sign_in.console sign_in.ends_at",
		under("logins[].", "per_use automatic shared position")),
	protocol.MethodHostList: keepPaths(under("hosts[].", `id session_cap protocol round_trip_ms needs_update home_allowed
		link_since refusal_at second_connection_at report_at joined_at
		report.mem_total_bytes report.mem_available_bytes report.mem_floor_bytes report.stall_avg60 report.stall_measured
		report.disk_total_bytes report.disk_free_bytes report.disk_floor_bytes report.cpu_count report.load1
		report.vms_awake report.vms_paused report.vms_frozen report.vms_saved report.kvm`)),
}

// runKept are the kept fields of a session object. Its words, the strings
// its agent, adapter, terminal, git or a forge report, and what a
// workspace's settings give it are not.
const runKept = `id workspace_id member_id account_member_id launched_by requested_account_member_id
	controller_member_id last_controller_member_id parent_run_id root_run_id
	profile_snapshot_id status prompt_policy branch_source
	created_at started_at finished_at status_changed_at archived_at review_changed_at last_commit_at
	oldest_unacked_at base_checked_at asleep_since waking_since wake_error_since needs_you_since wait.verified_at
	account_login_per_use task_bytes subsessions.finished subsessions.failed acp status_seq no_fallback paused
	asleep_saved asleep_in_memory waking conversation_resumable protected outcome_unseen finish_unopened
	unanswered_questions unacked_messages detached repos[].primary
	sandbox.disk.bytes sandbox.disk.limit_bytes sandbox.disk.allowance_bytes sandbox.disk.parts.root
	sandbox.disk.parts.data sandbox.disk.parts.cache sandbox.disk.parts.state sandbox.disk.parts.checkouts
	sandbox.disk.parts.memory sandbox.disk.parts.base
	publish_refusals[].size publish_refusals[].whole publish_refusals[].bound publish_refusals[].retry
	publish_refusals[].kept wait_conditions[].revision wait_conditions[].number
	wait_conditions[].observed.checks.passed wait_conditions[].observed.checks.failed
	wait_conditions[].observed.checks.pending wait_conditions[].observed.checks.cancelled
	wait_conditions[].observed.checks.required_only wait_conditions[].observed.in_merge_queue
	wait_conditions[].consecutive_failures wait_conditions[].delivery_attempts
	title_redacted reason_redacted task_redacted branch_redacted carry.mode carry.reason carry.mark
	carry.version carry.liftable carry.lifted_at carry.pre_setup carry.ordinary carry.subsessions carry.paused carry.no_device carry.still_carried`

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
const attentionKept = `kind run_id workspace_id since request.carry message.id message.body message.from message.via
	question.text question.options[].label question.reason question.version question.current_dirty
	question.options[].pictures[].verified question.options[].pictures[].width question.options[].pictures[].height
	question.options[].pictures[].expired question.in_person question.ended question.to_parent question.answers
	request.carry_kind hold.state hold.until hold.waited hold.why`

// roomMessageKept are a room message's kept fields: its body and key by
// its sender, including the notes a person sends on a capture.
const roomMessageKept = `id workspace_id run_id actor_id via body kind state idempotency_key decided_by resolved_by
	deliver_after decided_at delivered_at resolved_at created_at updated_at
	anchor.start_line anchor.end_line anchor.transcript_offset behind_turn_steerable awaits_conversation`

const workspaceKept = "id owner_member_id questions knowledge"
