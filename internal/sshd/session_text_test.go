package sshd

import (
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// readsSessionText names each control method whose result, or refusal,
// holds what a carried session wrote only as the caller reads it through
// carry.Reads (carryViewer), with the function that reads it.
var readsSessionText = map[string]string{
	protocol.MethodRunGet:                "runSnapshot: WireRun, Inputs; runGet: each pull request's title and head (Text, Head); lastInterruption: transcriptRefusal",
	protocol.MethodRunSizeRequest:        "runSizeRequest: person and transcriptRefusal",
	protocol.MethodRunConsole:            "runConsole: owner in person and transcriptRefusal",
	protocol.MethodRunList:               "runSnapshot: WireRun, Inputs; listRuns: carrySearcher",
	protocol.MethodRunArchive:            "runSnapshot: WireRun, Inputs",
	protocol.MethodRunClose:              "runSnapshot: WireRun, Inputs",
	protocol.MethodRunLaunch:             "runSnapshot: WireRun, Inputs",
	protocol.MethodRunReview:             "runSnapshot: WireRun, Inputs",
	protocol.MethodRunSeen:               "runSnapshot: WireRun, Inputs",
	protocol.MethodRunResume:             "runSnapshot: WireRun, Inputs",
	protocol.MethodRunRelaunch:           "runSnapshot: WireRun, Inputs",
	protocol.MethodRunStartElsewhere:     "runSnapshot: WireRun, Inputs",
	protocol.MethodRunModeSwitch:         "runSnapshot: WireRun, Inputs",
	protocol.MethodRunHarnessSwitch:      "runSnapshot: WireRun, Inputs",
	protocol.MethodRunUnwind:             "runSnapshot: WireRun, Inputs",
	protocol.MethodRunSubscriptionSwitch: "runSnapshot: WireRun, Inputs",
	protocol.MethodRunAutoAllowSet:       "runSnapshot: WireRun, Inputs",
	protocol.MethodRunProtect:            "runSnapshot: WireRun, Inputs",
	protocol.MethodTemplateLaunch:        "runSnapshot: WireRun, Inputs",
	protocol.MethodTriggerRequests:       "runSnapshot: WireRun, Inputs, of each session started",
	protocol.MethodRunPRStatus:           "prReads: readPR",
	protocol.MethodRunPRCreate:           "prReads: readPR",
	protocol.MethodRunPRFeedback:         "prReads: readPR, and the line in each comment and review",
	protocol.MethodRunPRMerge:            "prReads: readPR",
	protocol.MethodPRDetails:             "prDetails: prLine",
	protocol.MethodPRCheckLog:            "prCheckLog: prLine",
	protocol.MethodPRQueue:               "prQueue: prLine of each entry",
	protocol.MethodRunChildren:           "runChildren: WireChild",
	protocol.MethodRunCloseCheck:         "visibleRuns: Title; unpublishedWarnings: Line",
	protocol.MethodRunReviewFinished:     "finishedRow: Title; finishedWarnings: closeWarnings (visibleRuns, workWarnings); unpublishedWarnings: Line",
	protocol.MethodServerAwake:           "serverAwake: DomainRun, then its title or task",
	protocol.MethodRunEvidenceGet:        "wirePackets: WirePacket",
	protocol.MethodRunEvidenceList:       "wirePackets: WirePacket",
	protocol.MethodRunEvidenceTranscript: "runEvidenceTranscript: refuses with Line",
	protocol.MethodRunACPHistory:         "runACPHistory: transcriptRefusal",
	protocol.MethodRunACPItem:            "runACPItem: transcriptRefusal",
	protocol.MethodTerminalHistory:       "terminalHistory: transcriptRefusal",
	protocol.MethodCaptureImage:          "developmentAuthority and openDevelopmentArtifact: transcriptRefusal",
	protocol.MethodRunGitStatus:          "runRepoAuthority with checkout: transcriptRefusal",
	protocol.MethodRunGitDiff:            "runRepoAuthority with checkout: transcriptRefusal",
	protocol.MethodRunGitLog:             "runRepoAuthority with checkout: transcriptRefusal",
	protocol.MethodRunGitCommit:          "runRepoAuthority with checkout: transcriptRefusal",
	protocol.MethodRunGitPush:            "runRepoAuthority with checkout: transcriptRefusal",
	protocol.MethodDailyCheckoutCard:     "readCheckoutChange: transcriptRefusal",
	protocol.MethodDailyDriveCard:        "the card's page, terminal and captures: devCallErr and startCard, developmentAuthority: transcriptRefusal",
	protocol.MethodDailyDrive:            "each step and its error: devCallErr, developmentAuthority: transcriptRefusal",
	protocol.MethodDailyCheckoutChange:   "readCheckoutChange: transcriptRefusal",
	protocol.MethodFilesTree:             "readRepo: transcriptRefusal",
	protocol.MethodFilesRead:             "readRepo: transcriptRefusal",
	protocol.MethodFilesDownload:         "readRepo: transcriptRefusal",
	protocol.MethodFilesFind:             "readRepo: transcriptRefusal",
	protocol.MethodFilesSearch:           "readRepo: transcriptRefusal",
	protocol.MethodFilesDiff:             "readRepo: transcriptRefusal",
	protocol.MethodRunPatch:              "readRepo: transcriptRefusal",
	protocol.MethodRunEvidencePatch:      "runEvidencePatch: transcriptRefusal",
	protocol.MethodRunPull:               "runPull: transcriptRefusal",
	protocol.MethodRunOverlaps:           "runOverlaps: a pair naming a session the caller reads as Line is refused with it; the list leaves it out",
	protocol.MethodRunRepublish:          "runRepublish: refuses the Assistant, no connector scope names it, the run socket does not serve it",
	protocol.MethodCoordMessagesList:     "coordMessagesList: WireMessage",
	protocol.MethodRunReportGet:          "runReportGet: WireReport",
	protocol.MethodInsightsGet:           "insightsGet: Reason, Task, Title, Model",
	protocol.MethodSystemResourceMap:     "systemResourceMap: Title for each visible session and helper",
	protocol.MethodSystemStats:           "systemStats: Title",
	protocol.MethodWatchCreate:           "watchMethod: carriedWatches",
	protocol.MethodWatchList:             "watchMethod: carriedWatches",
	protocol.MethodWatchGet:              "watchMethod: carriedWatches",
	protocol.MethodWatchUpdate:           "watchMethod: carriedWatches",
	protocol.MethodWatchDelete:           "watchMethod: carriedWatches",
	protocol.MethodWorkspaceTimeline:     "eventScope: Event",
	protocol.MethodChangesList:           "eventScope: Event",
	protocol.MethodAttentionList:         "attentionReads",
	protocol.MethodAttentionRequest:      "attentionReads",
	protocol.MethodQuestionHistory:       "questionHistory: DomainRun, hideQuestion",
	protocol.MethodRunSideList:           "sideQuestionWire: Text of the selection, answer and error",
	protocol.MethodRunSideAsk:            "sideQuestionWire: Text of the selection, answer and error",
	protocol.MethodMemoryBrief:           "memory.Service DescribeBrief: hideTasks",
	protocol.MethodKnowledgeContext:      "memory.Service KnowledgeContext: hideTasks",
	protocol.MethodKnowledgeDelivery:     "knowledgeDelivery: Task of each session line, Text of the pack",
	protocol.MethodRunWaitCancel:         "runWaitCancel: Text of the detail of a condition on a session",
}

// noSessionText names every other control method, with why its result
// holds no text a session wrote.
var noSessionText = map[string]string{}

// serverLogMethods are read by super admins only and are judged apart from
// noSessionText.
var serverLogMethods = map[string]string{
	protocol.MethodServerLogTail: "the server's log, for super admins only",
}

func init() {
	for reason, methods := range map[string][]string{
		"answers with members, their devices, identities, invitations, colors, pictures, names, git identities, roles and reviewers; names no session": {
			protocol.MethodMemberList, protocol.MethodMemberRemove, protocol.MethodMemberColor, protocol.MethodMemberRename,
			protocol.MethodMemberPicture, protocol.MethodMemberPictureRefresh,
			protocol.MethodMemberGit, protocol.MethodMemberRole, protocol.MethodMemberReviewerLink,
			protocol.MethodMemberDeviceList, protocol.MethodMemberDeviceRevoke,
			protocol.MethodMemberIdentityLink, protocol.MethodMemberIdentityList, protocol.MethodMemberIdentityRemove,
			protocol.MethodMemberInvitationCreate, protocol.MethodMemberInvitationList, protocol.MethodMemberInvitationRevoke,
			protocol.MethodMemberMergeStart, protocol.MethodMemberMergePreview, protocol.MethodMemberMergePropose,
			protocol.MethodMemberMergePending, protocol.MethodMemberMergeAccept, protocol.MethodMemberMergeCancel,
			protocol.MethodMemberMergeList, protocol.MethodRunRoomMentionable,
		},
		"answers with the caller's agents, their logins, models and accounts, and who may use them; names no session": {
			protocol.MethodAgentInstall, protocol.MethodAgentInstallOutput, protocol.MethodAgentList, protocol.MethodAgentModels, protocol.MethodAgentRegister,
			protocol.MethodAgentRemove, protocol.MethodAgentLoginAdd, protocol.MethodAgentLoginAPIKey, protocol.MethodAgentLoginAutomatic,
			protocol.MethodAgentLoginCancel, protocol.MethodAgentLoginCheck, protocol.MethodAgentLoginList, protocol.MethodAgentLoginOrder,
			protocol.MethodAgentLoginRemove, protocol.MethodAgentLoginRename, protocol.MethodAgentLoginResult, protocol.MethodAgentLoginUseAtLimit,
			protocol.MethodAccountList, protocol.MethodAccountUsage,
			protocol.MethodAssistantAccount,
		},
		"exports or imports the caller's own sign-ins, preferences, memory and agent files, for the member in person": {
			protocol.MethodMemberExport, protocol.MethodMemberImport, protocol.MethodMemberSignInsExport, protocol.MethodMemberSignInsImport,
		},
		"answers with the server, its hosts, limits, disks, updates and the calls members made; names no session's text": {
			protocol.MethodServerInfo, protocol.MethodServerCapacity, protocol.MethodServerDisk, protocol.MethodServerEdge,
			protocol.MethodServerEdgeClaimCode, protocol.MethodServerLiveSessionLimit, protocol.MethodServerRunLimits,
			protocol.MethodServerAwakeSettings,
			protocol.MethodServerOwnerTransfer, protocol.MethodServerReleaseChannelSet, protocol.MethodServerAutoUpdateSet,
			protocol.MethodServerUpdate, protocol.MethodServerUpdateStatus, protocol.MethodServerSysboxInstall,
			protocol.MethodServerSysboxStatus, protocol.MethodHostList, protocol.MethodHostSet, protocol.MethodHostRemove,
			protocol.MethodHostWorkspaceSet, protocol.MethodHostMemberSet, protocol.MethodHostJoinCode, protocol.MethodAuditList,
		},
		"answers with workspaces, their settings, icons, access, mirrors, environments, profiles, limits, budgets and costs; names no session's text": {
			protocol.MethodWorkspaceAdd, protocol.MethodWorkspaceDelete, protocol.MethodWorkspaceGet, protocol.MethodWorkspaceList,
			protocol.MethodWorkspaceIcon,
			protocol.MethodWorkspaceImport, protocol.MethodWorkspaceMirrorAdopt, protocol.MethodWorkspaceMirrorConfigure,
			protocol.MethodWorkspaceMirrorDisable, protocol.MethodWorkspaceMirrorRefresh, protocol.MethodWorkspaceMirrorStatus,
			protocol.MethodWorkspaceMirrorWarm, protocol.MethodWorkspaceOrigin, protocol.MethodWorkspaceSettings,
			protocol.MethodWorkspaceEnvironmentGet, protocol.MethodWorkspaceEnvironmentSet, protocol.MethodWorkspaceAccessGrant,
			protocol.MethodWorkspaceAccessList, protocol.MethodWorkspaceAccessRevoke, protocol.MethodWorkspaceOwnerSet,
			protocol.MethodWorkspaceChildLimits, protocol.MethodCarryCIState, protocol.MethodEnvDraft, protocol.MethodEnvReset,
			protocol.MethodEnvSave, protocol.MethodLaunchDefaultsGet, protocol.MethodLaunchDefaultsSet, protocol.MethodProfilePush,
			protocol.MethodProfileRollback, protocol.MethodProfileStatus, protocol.MethodChildSettings, protocol.MethodBudgetGet,
			protocol.MethodBudgetSet, protocol.MethodCostReport,
		},
		"answers with what the caller's Assistant may do: grants, ceilings, levels, setup, rules and pauses; names no session's text": {
			protocol.MethodGrantGet, protocol.MethodGrantSet, protocol.MethodGrantRevoke, protocol.MethodCeilingGet,
			protocol.MethodCeilingSet, protocol.MethodDelegatePause, protocol.MethodDelegateResume, protocol.MethodDelegateScopePause,
			protocol.MethodDelegateScopeResume, protocol.MethodAssistantLevelGet, protocol.MethodAssistantLevelSet,
			protocol.MethodAssistantSetupGet, protocol.MethodAssistantSetupSave, protocol.MethodAssistantSettings,
			protocol.MethodAssistantRules, protocol.MethodAssistantRuleRevoke, protocol.MethodMemberRulesList,
			protocol.MethodMemberRulesRead, protocol.MethodMemberRulesAdd, protocol.MethodMemberRulesEdit,
			protocol.MethodMemberRulesSetState, protocol.MethodMemberRulesUndo, protocol.MethodMemberRulesLiftHold,
			protocol.MethodMemberRulesRemove, protocol.MethodMemberRulesDismiss, protocol.MethodMemberRulesRequest,
			protocol.MethodAssistantResume,
		},
		"counts of the caller's own sessions and Needs you items with where each opens, or nothing": {
			protocol.MethodAssistantBrief, protocol.MethodAssistantBriefSeen,
		},
		"answers with the caller's own preferences, notifications, push devices, templates and schedules; names no session's text": {
			protocol.MethodPreferenceAdd, protocol.MethodPreferenceDelete, protocol.MethodPreferenceList, protocol.MethodPreferenceUpdate,
			protocol.MethodNotifyPrefsGet, protocol.MethodNotifyPrefsSet, protocol.MethodPushActive, protocol.MethodPushStatus,
			protocol.MethodPushSubscribe, protocol.MethodPushTest, protocol.MethodPushUnsubscribe, protocol.MethodTemplateDelete,
			protocol.MethodTemplateList, protocol.MethodTemplateSave, protocol.MethodScheduleDelete, protocol.MethodScheduleList,
			protocol.MethodScheduleSave, protocol.MethodTriggerDelete, protocol.MethodTriggerList, protocol.MethodTriggerSave,
		},
		"answers with the caller's links to Slack, Linear, GitHub, connections and connectors; names no session": {
			protocol.MethodSlackLink, protocol.MethodSlackStatus, protocol.MethodSlackUnlink, protocol.MethodLinearConnect,
			protocol.MethodLinearDisconnect, protocol.MethodLinearIssue, protocol.MethodLinearIssues, protocol.MethodLinearStatus,
			protocol.MethodLinearTeams, protocol.MethodGitHubConnect, protocol.MethodGitHubOAuthCancel, protocol.MethodGitHubOAuthStart,
			protocol.MethodGitHubOAuthStatus, protocol.MethodGitHubProbe, protocol.MethodGitHubRepositoriesList,
			protocol.MethodConnectionAdd, protocol.MethodConnectionCatalog, protocol.MethodConnectionPreview, protocol.MethodConnectionRefresh,
			protocol.MethodConnectionReview, protocol.MethodConnectionReviewRequest, protocol.MethodConnectionReviewWithdraw,
			protocol.MethodConnectionUpdate, protocol.MethodConnectionSignInStart, protocol.MethodConnectionSignInFinish,
			protocol.MethodConnectionSignInToken, protocol.MethodConnectionSignInCancel, protocol.MethodConnectionSignOut,
			protocol.MethodConnectorCode, protocol.MethodConnectorList, protocol.MethodConnectorRevoke,
		},
		"the caller's own home, its agent configuration and terminal: only the caller's own sessions write it, " +
			"whose text the caller's agents read": {
			protocol.MethodHomeDownload, protocol.MethodHomeLocks, protocol.MethodHomeMkdir, protocol.MethodHomeRead,
			protocol.MethodHomeRemove, protocol.MethodHomeRename, protocol.MethodHomeTree, protocol.MethodHomeUpload,
			protocol.MethodHomeWrite, protocol.MethodConfigImport, protocol.MethodConfigRead, protocol.MethodConfigRoots,
			protocol.MethodConfigStat, protocol.MethodConfigTree, protocol.MethodConfigWrite, protocol.MethodTerminalStatus,
			protocol.MethodTerminalStop, protocol.MethodTerminalExec, protocol.MethodTerminalImage, protocol.MethodTerminalFile,
		},
		"the caller's own Assistant: its conversation, queue, cards, memory and carried sets, which the member reads in person; " +
			"what it wrote it read as the member's agent (carry.Reads)": {
			protocol.MethodAssistantHistory, protocol.MethodAssistantItem, protocol.MethodAssistantView, protocol.MethodAssistantPrompt,
			protocol.MethodAssistantAsk, protocol.MethodAssistantStatus, protocol.MethodAssistantStart, protocol.MethodAssistantAnswer,
			protocol.MethodAssistantConfirm, protocol.MethodAssistantCancel, protocol.MethodAssistantReset,
			protocol.MethodAssistantQueueRemove, protocol.MethodAssistantCarrySet, protocol.MethodAssistantCarryAdopt,
			protocol.MethodAssistantMemoryList, protocol.MethodAssistantMemoryRead, protocol.MethodAssistantMemoryHistory,
			protocol.MethodAssistantMemoryEdit, protocol.MethodAssistantMemoryForget, protocol.MethodAssistantMemoryShare,
			protocol.MethodAssistantMemoryQuarantineKeep, protocol.MethodAssistantMemoryQuarantineDrop,
			protocol.MethodAssistantMemorySearch, protocol.MethodAssistantMemoryUndo, protocol.MethodAssistantMemoryReview,
		},
		"the caller's own audio and its transcript": {protocol.MethodDictationStream, protocol.MethodDictationTranscribe},
		"the caller's own Assistant memory as files, for the member in person on a signed-in device; refuses the Assistant and connectors": {
			protocol.MethodMemoryExportFolder, protocol.MethodMemoryPush,
		},
		"refuses the Assistant and connectors, so a person reads every branch name it answers with: the workspace's branches and pull requests to start from, and the session owner's own saved branch tips": {
			protocol.MethodWorkspaceBranches, protocol.MethodRunSavedBranches, protocol.MethodRunRestoreBranch,
		},
		"parkOwner admits only the session owner in person to read checkout metadata and the server's reason for parking": {
			protocol.MethodRunParks,
		},
		"answers with who is present and typing: member and session ids": {
			protocol.MethodPresenceHeartbeat, protocol.MethodPresenceRoster, protocol.MethodPresenceTyping,
		},
		"acts on a session and answers with its state, a setting, what the caller sent, lines the server wrote or nothing": {
			protocol.MethodRunKill, protocol.MethodRunPause, protocol.MethodRunRelease, protocol.MethodRunDelete,
			protocol.MethodRunDiscard, protocol.MethodRunAdopt, protocol.MethodRunInterrupt, protocol.MethodRunHandoff,
			protocol.MethodRunParksDiscard, protocol.MethodRunParksRetry,
			protocol.MethodRunWake, protocol.MethodRunConversation, protocol.MethodRunInject, protocol.MethodRunCaptureFeedback,
			protocol.MethodRunInputAnswer, protocol.MethodRunInputRespond, protocol.MethodRunACPCancel, protocol.MethodRunACPSetOption, protocol.MethodRunOptionSet,
			protocol.MethodRunChildrenAllow, protocol.MethodRunSubscriptionList, protocol.MethodRunHeld,
			protocol.MethodPermissionPromptsSet, protocol.MethodMemberAllowForNow, protocol.MethodServerAllowForNow, protocol.MethodSyncConflict, protocol.MethodCarryLift, protocol.MethodCarryLiftUndo,
			protocol.MethodQuestionAnswer, protocol.MethodQuestionDismiss, protocol.MethodQuestionPicturesRequest,
			protocol.MethodLaunchWaitingList, protocol.MethodLaunchWaitingCancel,
			protocol.MethodRunRoomList, protocol.MethodRunRoomPost, protocol.MethodRunRoomStatus, protocol.MethodRunRoomDecide,
			protocol.MethodRunRoomResolve, protocol.MethodRunRoomTakeBack, protocol.MethodRunRoomMentionSeen, protocol.MethodDailyDriveStop,
		},
		"one room message, which people, their Assistants, connectors and the server write; no session writes one": {
			protocol.MethodDailyRoomMessage,
		},
		"the caller's own environment card and change: its home's recipe and agents, which only the caller's own sessions write": {
			protocol.MethodDailyEnvironment, protocol.MethodDailyEnvironmentCard,
		},
		"a template, schedule or team note card: templates and schedules name no session's text, and a carried session cannot write team memory": {
			protocol.MethodDailyAdminCard,
		},
		"writes what the caller gave into a session's checkout and answers with its revision or nothing": {
			protocol.MethodFilesWrite, protocol.MethodFilesUpload, protocol.MethodFilesRename, protocol.MethodFilesRemove,
		},
		"team memory and knowledge, which a carried session cannot write (carry RefuseMemory); what it wrote before its tree was carried stays as written": {
			protocol.MethodMemoryAdd, protocol.MethodMemoryPin, protocol.MethodMemoryUnpin, protocol.MethodMemoryRm,
			protocol.MethodMemorySearch, protocol.MethodMemoryShow, protocol.MethodKnowledgeList, protocol.MethodKnowledgeSearch,
			protocol.MethodKnowledgeShow, protocol.MethodKnowledgeWrite, protocol.MethodKnowledgePropose,
			protocol.MethodKnowledgeActivate, protocol.MethodKnowledgeSupersede, protocol.MethodKnowledgeInvalidate,
			protocol.MethodKnowledgeRestore, protocol.MethodDailyKnowledgeRead, protocol.MethodDailyKnowledgeCard,
			protocol.MethodDailyKnowledgePropose,
		},
	} {
		for _, m := range methods {
			noSessionText[m] = reason
		}
	}
}

// TestEveryControlMethodSaysHowItReadsCarriedText: every control method
// either reads a carried session's text through carry.Reads for its
// caller or says why its result holds none, never both; every dev.* method
// is judged in developmentAuthority.
func TestEveryControlMethodSaysHowItReadsCarriedText(t *testing.T) {
	methods := Methods()
	for _, m := range methods {
		_, reads := readsSessionText[m]
		_, none := noSessionText[m]
		_, logged := serverLogMethods[m]
		none = none || logged
		reads = reads || strings.HasPrefix(m, "dev.")
		switch {
		case reads && none:
			t.Errorf("%s is in both readsSessionText and noSessionText", m)
		case !reads && !none:
			t.Errorf("%s is in neither readsSessionText nor noSessionText: say where its result reads a carried session's text through carry.Reads, or why it holds none", m)
		}
	}
	for _, listed := range []map[string]string{readsSessionText, noSessionText, serverLogMethods} {
		for m := range listed {
			if !slices.Contains(methods, m) {
				t.Errorf("%s is listed but the control channel serves no such method", m)
			}
		}
	}
}
