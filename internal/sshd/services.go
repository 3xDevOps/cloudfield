package sshd

import (
	"github.com/3xDevOps/cloudfield/internal/fallback"
	"github.com/3xDevOps/cloudfield/internal/resourcemap"
)

// Services carries the team-feature service seams the control-channel
// handlers reach. Every field is optional: a handler whose service is nil
// answers CodeUnavailable, the same degradation Config.Profiles uses.
// Each interface is declared in the file of the feature that owns it, so
// features extend this seam set without contending for one file.
type Services struct {
	// Wake stops the turns the Assistant started on its own; nil with
	// assistant-wake off.
	Wake WakeCanceller
	// Approvals is the presence roster ().
	Approvals ApprovalService
	// Overlaps is the cross-run file overlap index ().
	Overlaps OverlapIndex
	// Timeline reads persisted workspace history ().
	Timeline TimelineReader
	// Costs is token metering, rollups, and workspace budgets ().
	Costs CostService
	// Templates is task templates and their cron schedules ().
	Templates TemplateService
	// Patch renders a run checkout's diff against its fork point ().
	Patch RunPatcher
	// Disk reads the data directory's disk usage ().
	Disk DiskReader
	// System reads live host and per-container resource usage.
	System SystemReader
	// Held reads what held a session's VM back for CPU.
	Held HeldReader
	// ResourceMap reads each session VM's host readings; nil without
	// -resource-map.
	ResourceMap ResourceMapReader
	// TeamLimits is the team's limits in force, zero where it has none;
	// nil on a server with no limits lookup.
	TeamLimits func() resourcemap.Limits
	// Files reads workspace trees and run checkouts without exposing host paths.
	Files FileReader
	// ServerUpdate replaces the server's own binaries and restarts ().
	ServerUpdate ServerUpdateService
	// Sysbox installs the Sysbox container runtime on the host.
	Sysbox SysboxService
	// Mirrors configures and refreshes workspace upstream mirrors and captures
	// immutable base provenance for launches.
	Mirrors MirrorService
	// Rooms is the durable run-room collaboration service.
	Rooms RoomService
	// Evidence is the durable evidence packet service.
	Evidence EvidenceService
	// Children is child runs: settings, trees and limits.
	Children ChildService
	// Usage reads read-only Claude Code and Codex subscription quota.
	Usage fallback.QuotaReader
	// Development is the live run terminal, browser, and capture broker.
	Development DevelopmentService
	// RunSSH starts the processes behind ssh into a run.
	RunSSH RunSSHService
	// RunRepo executes native Git/GitHub commands in the selected run account.
	RunRepo RunRepoService
	// GitHub reads repositories accessible to the caller's native gh account.
	GitHub GitHubService
	// GitHubOAuth manages browser authorization for the caller's native gh account.
	GitHubOAuth GitHubOAuthController
	// Carry is the carry facts and requests of confined sessions; nil
	// confines none.
	Carry CarryRuns
	// ForgeWrite opens and merges a confined session's pull request with its
	// home member's login.
	ForgeWrite ForgeWriter
	// CarryCI keeps a workspace admin's statement of whether GitHub Actions
	// in a repository may write.
	CarryCI CarryCIStatement
	// Assistant hosts each member's built-in assistant.
	Assistant   AssistantService
	Connections *ConnectionService
	// Push notifies a run's owner on their subscribed devices.
	Push PushService
	// Slack is the server's Slack bot, which members link their Slack
	// accounts to.
	Slack SlackService
	// Linear keeps each member's personal Linear API key and reads their
	// issues with it.
	Linear LinearService
	// Memory is team memory: notes, pins and the launch brief.
	Memory MemoryService
	// Watches keeps each member's watches and notification preferences.
	Watches WatchService
	// Preferences keeps each member's private assistant preferences.
	Preferences PreferenceService
	// Dictation turns recorded clips and live speech into text.
	Dictation DictationService
	// Questions keeps the questions sessions ask their owners.
	Questions QuestionService
	// MemberRules keeps each member's rules for the Rules page.
	MemberRules MemberRuleService
	// Log reads the running server's own log, redacted as it was written.
	Log LogReader
}
