//go:build integration

package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// sweepCanary starts every word a carried session writes in the sweep.
const sweepCanary = "quokka"

// sweepIDs are the params of a method whose handler reads no params type
// of its own: the ids such a handler reads, decoded leniently.
type sweepIDs struct {
	WorkspaceID string `json:"workspace_id"`
	RunID       string `json:"run_id"`
	MemberID    string `json:"member_id"`
	Query       string `json:"query"`
}

// sweepParams are the params of every method the sweep calls, filled by
// fillSweepParams. A method of the registry with no row here or in
// sweepSkips fails the sweep.
var sweepParams = map[string]any{
	protocol.MethodAccountList:              sweepIDs{},
	protocol.MethodAccountShare:             sweepIDs{},
	protocol.MethodAccountUsage:             protocol.AccountUsageParams{},
	protocol.MethodAgentList:                protocol.AgentListParams{},
	protocol.MethodAgentLoginAPIKey:         sweepIDs{},
	protocol.MethodAgentLoginAdd:            sweepIDs{},
	protocol.MethodAgentLoginAutomatic:      protocol.AgentLoginAutomaticParams{},
	protocol.MethodAgentLoginCancel:         protocol.AgentLoginParams{},
	protocol.MethodAgentLoginCheck:          sweepIDs{},
	protocol.MethodAgentLoginList:           protocol.AgentLoginParams{},
	protocol.MethodAgentLoginOrder:          protocol.AgentLoginOrderParams{},
	protocol.MethodAgentLoginRemove:         protocol.AgentLoginParams{},
	protocol.MethodAgentLoginRename:         protocol.AgentLoginRenameParams{},
	protocol.MethodAgentLoginResult:         protocol.AgentLoginParams{},
	protocol.MethodAgentLoginShare:          protocol.AgentLoginShareParams{},
	protocol.MethodAgentModels:              protocol.AgentModelsParams{},
	protocol.MethodAgentRegister:            sweepIDs{},
	protocol.MethodAgentRemove:              protocol.AgentRemoveParams{},
	protocol.MethodAssistantAccount:         protocol.AssistantAccountParams{},
	protocol.MethodAssistantAnswer:          protocol.AssistantAnswerParams{},
	protocol.MethodAssistantAsk:             protocol.AssistantAskParams{},
	protocol.MethodAssistantCancel:          sweepIDs{},
	protocol.MethodAssistantCarryAdopt:      protocol.CarryAdoptParams{},
	protocol.MethodAssistantCarrySet:        protocol.CarrySetParams{},
	protocol.MethodAssistantConfirm:         protocol.AssistantConfirmParams{},
	protocol.MethodAssistantHistory:         protocol.AssistantHistoryParams{},
	protocol.MethodAssistantItem:            protocol.AssistantItemParams{},
	protocol.MethodAssistantPrompt:          protocol.AssistantPromptParams{},
	protocol.MethodAssistantQueueRemove:     protocol.AssistantQueueRemoveParams{},
	protocol.MethodAssistantReset:           sweepIDs{},
	protocol.MethodAssistantRuleRevoke:      protocol.AssistantRuleRevokeParams{},
	protocol.MethodAssistantRules:           sweepIDs{},
	protocol.MethodAssistantSettings:        protocol.AssistantSettingsParams{},
	protocol.MethodAssistantStart:           protocol.AssistantStartParams{},
	protocol.MethodAssistantStatus:          sweepIDs{},
	protocol.MethodAssistantView:            protocol.AssistantViewParams{},
	protocol.MethodAttentionList:            protocol.AttentionListParams{},
	protocol.MethodAttentionRequest:         protocol.AttentionRequestParams{},
	protocol.MethodAuditList:                protocol.AuditListParams{},
	protocol.MethodBudgetGet:                protocol.BudgetGetParams{},
	protocol.MethodBudgetSet:                protocol.BudgetSetParams{},
	protocol.MethodCaptureImage:             sweepIDs{},
	protocol.MethodCarryCIState:             sweepIDs{},
	protocol.MethodCarryLift:                protocol.RunIDParams{},
	protocol.MethodCarryLiftUndo:            protocol.RunIDParams{},
	protocol.MethodCeilingGet:               protocol.GrantWorkspaceParams{},
	protocol.MethodCeilingSet:               sweepIDs{},
	protocol.MethodChangesList:              protocol.ChangesListParams{},
	protocol.MethodChildSettings:            protocol.ChildSettingsParams{},
	protocol.MethodConfigRead:               protocol.ConfigReadParams{},
	protocol.MethodConfigRoots:              sweepIDs{},
	protocol.MethodConfigStat:               protocol.ConfigStatParams{},
	protocol.MethodConfigTree:               protocol.ConfigTreeParams{},
	protocol.MethodConnectionAdd:            protocol.ConnectionConfigParams{},
	protocol.MethodConnectionCatalog:        protocol.ConnectionCatalogParams{},
	protocol.MethodConnectionPreview:        protocol.ConnectionPreviewParams{},
	protocol.MethodConnectionRefresh:        protocol.ConnectionRefreshParams{},
	protocol.MethodConnectionReview:         protocol.ConnectionReviewParams{},
	protocol.MethodConnectionReviewRequest:  protocol.ConnectionReviewParams{},
	protocol.MethodConnectionReviewWithdraw: protocol.ConnectionReviewParams{},
	protocol.MethodConnectionUpdate:         protocol.ConnectionConfigParams{},
	protocol.MethodConnectorCode:            sweepIDs{},
	protocol.MethodConnectorList:            sweepIDs{},
	protocol.MethodCoordMessagesList:        protocol.CoordMessagesListParams{},
	protocol.MethodCostReport:               protocol.CostReportParams{},
	protocol.MethodDelegatePause:            sweepIDs{},
	protocol.MethodDelegateResume:           sweepIDs{},
	protocol.MethodDictationStream:          protocol.DictationStreamParams{},
	protocol.MethodDictationTranscribe:      protocol.DictationTranscribeParams{},
	protocol.MethodEnvDraft:                 protocol.EnvDraftParams{},
	protocol.MethodEnvReset:                 sweepIDs{},
	protocol.MethodEnvSave:                  sweepIDs{},
	protocol.MethodFilesDiff:                protocol.FilesDiffParams{},
	protocol.MethodFilesDownload:            protocol.FilesReadParams{},
	protocol.MethodFilesFind:                protocol.FilesFindParams{},
	protocol.MethodFilesRead:                protocol.FilesReadParams{},
	protocol.MethodFilesRemove:              protocol.FilesRemoveParams{},
	protocol.MethodFilesRename:              protocol.FilesRenameParams{},
	protocol.MethodFilesSearch:              protocol.FilesSearchParams{},
	protocol.MethodFilesTree:                protocol.FilesTreeParams{},
	protocol.MethodFilesUpload:              protocol.FilesUploadParams{},
	protocol.MethodFilesWrite:               protocol.FilesWriteParams{},
	protocol.MethodGitHubOAuthCancel:        protocol.GitHubOAuthCancelParams{},
	protocol.MethodGitHubOAuthStatus:        protocol.GitHubOAuthStatusParams{},
	protocol.MethodGrantGet:                 protocol.GrantWorkspaceParams{},
	protocol.MethodGrantSet:                 sweepIDs{},
	protocol.MethodHomeDownload:             sweepIDs{},
	protocol.MethodHomeLocks:                sweepIDs{},
	protocol.MethodHomeMkdir:                sweepIDs{},
	protocol.MethodHomeRead:                 sweepIDs{},
	protocol.MethodHomeRemove:               sweepIDs{},
	protocol.MethodHomeRename:               sweepIDs{},
	protocol.MethodHomeTree:                 sweepIDs{},
	protocol.MethodHomeUpload:               sweepIDs{},
	protocol.MethodHomeWrite:                sweepIDs{},
	protocol.MethodHostList:                 sweepIDs{},
	protocol.MethodHostMemberSet:            protocol.HostMemberSetParams{},
	protocol.MethodHostRemove:               protocol.HostRemoveParams{},
	protocol.MethodHostSet:                  protocol.HostSetParams{},
	protocol.MethodHostWorkspaceSet:         protocol.HostWorkspaceSetParams{},
	protocol.MethodInsightsGet:              protocol.InsightsParams{},
	protocol.MethodKnowledgeActivate:        protocol.KnowledgeActivateParams{},
	protocol.MethodKnowledgeContext:         protocol.KnowledgeContextParams{},
	protocol.MethodKnowledgeDelivery:        protocol.KnowledgeDeliveryParams{},
	protocol.MethodKnowledgeInvalidate:      protocol.KnowledgeInvalidateParams{},
	protocol.MethodKnowledgeList:            protocol.KnowledgeListParams{},
	protocol.MethodKnowledgePropose:         protocol.KnowledgeWriteParams{},
	protocol.MethodKnowledgeRestore:         protocol.KnowledgeRestoreParams{},
	protocol.MethodKnowledgeSearch:          protocol.KnowledgeSearchParams{},
	protocol.MethodKnowledgeShow:            protocol.KnowledgeShowParams{},
	protocol.MethodKnowledgeSupersede:       protocol.KnowledgeSupersedeParams{},
	protocol.MethodKnowledgeWrite:           protocol.KnowledgeWriteParams{},
	protocol.MethodLaunchDefaultsGet:        sweepIDs{},
	protocol.MethodLaunchDefaultsSet:        protocol.LaunchDefaultsSetParams{},
	protocol.MethodLaunchWaitingCancel:      protocol.LaunchWaitingCancelParams{},
	protocol.MethodLaunchWaitingList:        protocol.LaunchWaitingListParams{},
	protocol.MethodLinearDisconnect:         struct{}{},
	protocol.MethodLinearStatus:             struct{}{},
	protocol.MethodMemberColor:              protocol.MemberColorParams{},
	protocol.MethodMemberDeviceList:         sweepIDs{},
	protocol.MethodMemberExport:             protocol.MemberExportParams{},
	protocol.MethodMemberGit:                protocol.MemberGitParams{},
	protocol.MethodMemberIdentityLink:       protocol.MemberIdentityLinkParams{},
	protocol.MethodMemberIdentityList:       protocol.MemberIdentityListParams{},
	protocol.MethodMemberImport:             protocol.MemberImportParams{},
	protocol.MethodMemberInvitationCreate:   protocol.MemberInvitationCreateParams{},
	protocol.MethodMemberInvitationList:     sweepIDs{},
	protocol.MethodMemberInvitationRevoke:   protocol.MemberInvitationRevokeParams{},
	protocol.MethodMemberList:               sweepIDs{},
	protocol.MethodMemberMergeCancel:        protocol.MemberMergeCancelParams{},
	protocol.MethodMemberMergeList:          sweepIDs{},
	protocol.MethodMemberMergePending:       sweepIDs{},
	protocol.MethodMemberMergePreview:       protocol.MemberMergePreviewParams{},
	protocol.MethodMemberRename:             protocol.MemberRenameParams{},
	protocol.MethodMemberReviewerLink:       protocol.MemberReviewerLinkParams{},
	protocol.MethodMemberRole:               protocol.MemberRoleParams{},
	protocol.MethodMemberSignInsExport:      protocol.MemberSignInsExportParams{},
	protocol.MethodMemberSignInsImport:      protocol.MemberSignInsImportParams{},
	protocol.MethodMemoryAdd:                protocol.MemoryAddParams{},
	protocol.MethodMemoryBrief:              protocol.MemoryBriefParams{},
	protocol.MethodMemoryPin:                protocol.MemoryPinParams{},
	protocol.MethodMemoryRm:                 protocol.MemoryRmParams{},
	protocol.MethodMemorySearch:             protocol.MemorySearchParams{},
	protocol.MethodMemoryShow:               protocol.MemoryShowParams{},
	protocol.MethodMemoryUnpin:              protocol.MemoryUnpinParams{},
	protocol.MethodNotifyPrefsGet:           struct{}{},
	protocol.MethodPRCheckLog:               protocol.PRCheckLogParams{},
	protocol.MethodPRDetails:                protocol.PRDetailsParams{},
	protocol.MethodPRQueue:                  protocol.PRTarget{},
	protocol.MethodPermissionPromptsSet:     protocol.PermissionPromptsSetParams{},
	protocol.MethodPreferenceAdd:            protocol.PreferenceAddParams{},
	protocol.MethodPreferenceDelete:         protocol.PreferenceDeleteParams{},
	protocol.MethodPreferenceList:           protocol.PreferenceListParams{},
	protocol.MethodPreferenceUpdate:         protocol.PreferenceUpdateParams{},
	protocol.MethodPresenceHeartbeat:        protocol.PresenceHeartbeatParams{},
	protocol.MethodPresenceRoster:           protocol.PresenceRosterParams{},
	protocol.MethodPresenceTyping:           protocol.PresenceTypingParams{},
	protocol.MethodProfileRollback:          protocol.ProfileRollbackParams{},
	protocol.MethodProfileStatus:            protocol.ProfileStatusParams{},
	protocol.MethodPushActive:               sweepIDs{},
	protocol.MethodPushStatus:               protocol.PushStatusParams{},
	protocol.MethodPushUnsubscribe:          sweepIDs{},
	protocol.MethodQuestionAnswer:           protocol.QuestionAnswerParams{},
	protocol.MethodQuestionDismiss:          protocol.QuestionDismissParams{},
	protocol.MethodQuestionHistory:          protocol.QuestionHistoryParams{},
	protocol.MethodQuestionPicturesRequest:  protocol.QuestionPicturesRequestParams{},
	protocol.MethodRunACPCancel:             protocol.RunACPCancelParams{},
	protocol.MethodRunACPHistory:            protocol.RunACPHistoryParams{},
	protocol.MethodRunACPItem:               protocol.RunACPItemParams{Seq: 1},
	protocol.MethodRunACPSetOption:          protocol.RunACPSetOptionParams{},
	protocol.MethodRunArchive:               protocol.RunArchiveParams{},
	protocol.MethodRunAutoAllowSet:          protocol.RunAutoAllowSetParams{},
	protocol.MethodRunChildren:              protocol.RunChildrenParams{},
	protocol.MethodRunChildrenAllow:         protocol.RunChildrenAllowParams{},
	protocol.MethodRunClose:                 protocol.RunCloseParams{},
	protocol.MethodRunCloseCheck:            protocol.RunCloseCheckParams{},
	protocol.MethodRunEvidenceGet:           protocol.RunEvidenceGetParams{},
	protocol.MethodRunEvidenceList:          protocol.RunEvidenceListParams{},
	protocol.MethodRunEvidencePatch:         protocol.RunEvidencePatchParams{},
	protocol.MethodRunEvidenceTranscript:    protocol.RunEvidenceTranscriptParams{},
	protocol.MethodRunGet:                   sweepIDs{},
	protocol.MethodRunGitCommit:             sweepIDs{},
	protocol.MethodRunGitDiff:               sweepIDs{},
	protocol.MethodRunGitLog:                sweepIDs{},
	protocol.MethodRunGitStatus:             sweepIDs{},
	protocol.MethodRunHeld:                  sweepIDs{},
	protocol.MethodRunInject:                protocol.RunInjectParams{},
	protocol.MethodRunInputAnswer:           protocol.RunInputAnswerParams{},
	protocol.MethodRunInputRespond:          protocol.RunInputRespondParams{},
	protocol.MethodRunInterrupt:             protocol.RunIDParams{},
	protocol.MethodRunKill:                  sweepIDs{},
	protocol.MethodRunLaunch:                sweepIDs{},
	protocol.MethodRunList:                  protocol.RunListParams{},
	protocol.MethodRunModeSwitch:            protocol.RunModeSwitchParams{},
	protocol.MethodRunOptionSet:             protocol.RunOptionSetParams{},
	protocol.MethodRunOverlaps:              protocol.RunOverlapsParams{},
	protocol.MethodRunPRFeedback:            sweepIDs{},
	protocol.MethodRunPRStatus:              sweepIDs{},
	protocol.MethodRunPatch:                 protocol.RunPatchParams{},
	protocol.MethodRunPause:                 sweepIDs{},
	protocol.MethodRunProtect:               protocol.RunProtectParams{},
	protocol.MethodRunPull:                  protocol.RunPullParams{},
	protocol.MethodRunRelaunch:              sweepIDs{},
	protocol.MethodRunRelease:               sweepIDs{},
	protocol.MethodRunReportGet:             protocol.RunReportGetParams{},
	protocol.MethodRunRepublish:             sweepIDs{},
	protocol.MethodRunResume:                sweepIDs{},
	protocol.MethodRunReview:                protocol.RunReviewParams{},
	protocol.MethodRunRoomDecide:            protocol.RunRoomDecideParams{},
	protocol.MethodRunRoomList:              protocol.RunRoomListParams{},
	protocol.MethodRunRoomPost:              protocol.RunRoomPostParams{},
	protocol.MethodRunRoomResolve:           protocol.RunRoomResolveParams{},
	protocol.MethodRunRoomStatus:            protocol.RunRoomStatusParams{},
	protocol.MethodRunRoomTakeBack:          protocol.RunRoomTakeBackParams{},
	protocol.MethodRunSeen:                  protocol.RunSeenParams{},
	protocol.MethodRunSideAsk:               protocol.RunSideAskParams{},
	protocol.MethodRunSideList:              protocol.RunIDParams{},
	protocol.MethodRunSubscriptionList:      protocol.RunIDParams{},
	protocol.MethodRunSubscriptionSwitch:    protocol.RunSubscriptionSwitchParams{},
	protocol.MethodRunWaitCancel:            protocol.RunWaitCancelParams{},
	protocol.MethodRunWake:                  sweepIDs{},
	protocol.MethodScheduleDelete:           protocol.ScheduleDeleteParams{},
	protocol.MethodScheduleList:             protocol.ScheduleListParams{},
	protocol.MethodScheduleSave:             protocol.ScheduleSaveParams{},
	protocol.MethodServerCapacity:           sweepIDs{},
	protocol.MethodServerDisk:               sweepIDs{},
	protocol.MethodServerEdge:               sweepIDs{},
	protocol.MethodServerEdgeClaimCode:      sweepIDs{},
	protocol.MethodServerInfo:               sweepIDs{},
	protocol.MethodServerLiveSessionLimit:   protocol.ServerLiveSessionLimitParams{},
	protocol.MethodServerLogTail:            protocol.ServerLogTailParams{},
	protocol.MethodServerRunLimits:          protocol.ServerRunLimitsParams{},
	protocol.MethodServerSysboxStatus:       sweepIDs{},
	protocol.MethodServerUpdateStatus:       protocol.ServerUpdateStatusParams{},
	protocol.MethodSlackStatus:              sweepIDs{},
	protocol.MethodSlackUnlink:              sweepIDs{},
	protocol.MethodSyncConflict:             protocol.SyncConflictParams{},
	protocol.MethodSystemStats:              protocol.SystemStatsParams{},
	protocol.MethodTemplateDelete:           protocol.TemplateDeleteParams{},
	protocol.MethodTemplateLaunch:           sweepIDs{},
	protocol.MethodTemplateList:             protocol.TemplateListParams{},
	protocol.MethodTemplateSave:             protocol.TemplateSaveParams{},
	protocol.MethodTerminalFile:             protocol.TerminalFileParams{},
	protocol.MethodTerminalHistory:          protocol.RunIDParams{},
	protocol.MethodTerminalImage:            protocol.TerminalImageParams{},
	protocol.MethodTerminalStatus:           sweepIDs{},
	protocol.MethodTerminalStop:             sweepIDs{},
	protocol.MethodWatchCreate:              protocol.WatchCreateParams{},
	protocol.MethodWatchDelete:              protocol.WatchIDParams{},
	protocol.MethodWatchGet:                 protocol.WatchIDParams{},
	protocol.MethodWatchList:                protocol.WatchListParams{},
	protocol.MethodWatchUpdate:              protocol.WatchUpdateParams{},
	protocol.MethodWorkspaceAccessGrant:     protocol.WorkspaceAccessGrantParams{},
	protocol.MethodWorkspaceAccessList:      protocol.WorkspaceAccessParams{},
	protocol.MethodWorkspaceChildLimits:     protocol.WorkspaceChildLimitsParams{},
	protocol.MethodWorkspaceEnvironmentGet:  protocol.WorkspaceEnvironmentGetParams{},
	protocol.MethodWorkspaceEnvironmentSet:  protocol.WorkspaceEnvironmentSetParams{},
	protocol.MethodWorkspaceGet:             protocol.WorkspaceGetParams{},
	protocol.MethodWorkspaceList:            sweepIDs{},
	protocol.MethodWorkspaceMirrorDisable:   protocol.WorkspaceMirrorParams{},
	protocol.MethodWorkspaceMirrorStatus:    protocol.WorkspaceMirrorParams{},
	protocol.MethodWorkspaceOrigin:          protocol.WorkspaceOriginParams{},
	protocol.MethodWorkspaceOwnerSet:        protocol.WorkspaceOwnerSetParams{},
	protocol.MethodWorkspaceSettings:        protocol.WorkspaceSettingsParams{},
	protocol.MethodWorkspaceTimeline:        protocol.WorkspaceTimelineParams{},
}

// sweepSkips are the methods the sweep does not call, each with why.
var sweepSkips = map[string]string{}

func init() {
	for reason, methods := range map[string][]string{
		"starts a new conversation on the session and returns no transcript text": {protocol.MethodRunConversation},
		"deletes or moves what the sweep reads": {
			protocol.MethodRunDelete, protocol.MethodRunDiscard, protocol.MethodWorkspaceDelete, protocol.MethodMemberRemove,
			protocol.MethodMemberMergeStart, protocol.MethodMemberMergeAccept, protocol.MethodMemberMergePropose,
			protocol.MethodServerOwnerTransfer, protocol.MethodRunHandoff, protocol.MethodRunAdopt,
		},
		"changes the server itself": {
			protocol.MethodServerUpdate, protocol.MethodServerSysboxInstall, protocol.MethodServerAutoUpdateSet,
			protocol.MethodServerReleaseChannelSet, protocol.MethodConfigWrite, protocol.MethodConfigImport,
		},
		"reaches a service outside the test machine": {
			protocol.MethodAgentInstall, protocol.MethodGitHubConnect, protocol.MethodGitHubOAuthStart, protocol.MethodGitHubProbe,
			protocol.MethodGitHubRepositoriesList, protocol.MethodLinearConnect, protocol.MethodLinearIssues, protocol.MethodLinearIssue,
			protocol.MethodLinearTeams, protocol.MethodSlackLink, protocol.MethodPushSubscribe, protocol.MethodPushTest,
			protocol.MethodWorkspaceMirrorRefresh, protocol.MethodWorkspaceMirrorWarm, protocol.MethodWorkspaceMirrorAdopt,
			protocol.MethodWorkspaceMirrorConfigure, protocol.MethodWorkspaceImport, protocol.MethodWorkspaceAdd, protocol.MethodProfilePush,
			protocol.MethodRunGitPush, protocol.MethodRunPRCreate, protocol.MethodRunPRMerge,
			protocol.MethodConnectionSignInStart, protocol.MethodConnectionSignInFinish, protocol.MethodConnectionSignInToken,
			protocol.MethodConnectionSignInCancel, protocol.MethodConnectionSignOut,
		},
		"ends the caller's own access, and with it the rest of its sweep": {
			protocol.MethodWorkspaceAccessRevoke, protocol.MethodGrantRevoke, protocol.MethodMemberDeviceRevoke,
			protocol.MethodAccountRevoke, protocol.MethodConnectorRevoke, protocol.MethodMemberIdentityRemove,
		},
		"changes the push routing the sweep's push row reads": {protocol.MethodNotifyPrefsSet},
		"names no session: runs in the caller's own terminal (Runs.ExecTerminal takes the caller); sshd TestCarriedSandboxReachesNoOutsider": {
			protocol.MethodTerminalExec,
		},
		"needs Steer and the use of the session's login (sshd developmentAuthority: checkSteer, then fallback.ResolveRunLogin), " +
			"which the tree's owner shares with no outsider; sshd TestCarriedSandboxReachesNoOutsider": {
			protocol.MethodDevArtifactDelete, protocol.MethodDevArtifactGet, protocol.MethodDevArtifactList, protocol.MethodDevArtifactRetain,
			protocol.MethodDevBrowserAction, protocol.MethodDevBrowserClose, protocol.MethodDevBrowserConsole, protocol.MethodDevBrowserInspect,
			protocol.MethodDevBrowserNavigate, protocol.MethodDevBrowserNetwork, protocol.MethodDevBrowserOpen, protocol.MethodDevBrowserPages,
			protocol.MethodDevBrowserReset, protocol.MethodDevBrowserScreenshot, protocol.MethodDevBrowserSnapshot, protocol.MethodDevBrowserStatus,
			protocol.MethodDevBrowserViewport, protocol.MethodDevBrowserWait, protocol.MethodDevControlAcquire, protocol.MethodDevControlRelease,
			protocol.MethodDevControlStatus, protocol.MethodDevPortList, protocol.MethodDevTerminalInput, protocol.MethodDevTerminalList,
			protocol.MethodDevTerminalOutput, protocol.MethodDevTerminalResize, protocol.MethodDevTerminalScreen,
			protocol.MethodDevTerminalScreenshot, protocol.MethodDevTerminalStart, protocol.MethodDevTerminalStop, protocol.MethodDevTerminalWait,
		},
	} {
		for _, m := range methods {
			sweepSkips[m] = reason
			if m == protocol.MethodTerminalExec || strings.HasPrefix(m, "dev.") {
				sweepSkipUnits[m] = "TestCarriedSandboxReachesNoOutsider"
			}
		}
	}
}

// sweepTranscripts are the methods that read a session's transcripts: while
// carry.TranscriptsGated is false a carried session's transcripts read as
// they are, so the sweep does not call them.
var sweepTranscripts = []string{protocol.MethodTerminalHistory, protocol.MethodRunACPHistory, protocol.MethodRunACPItem,
	protocol.MethodRunEvidenceTranscript}

// sweepSkipResults are the result types of the methods in sweepSkips that
// the sshd tests in sweepSkipUnits do not call as an outsider.
var sweepSkipResults = map[string]any{
	protocol.MethodRunConversation:          protocol.RunConversationResult{},
	protocol.MethodRunDelete:                struct{}{},
	protocol.MethodRunDiscard:               struct{}{},
	protocol.MethodWorkspaceDelete:          protocol.WorkspaceDeleteResult{},
	protocol.MethodMemberRemove:             struct{}{},
	protocol.MethodMemberMergeStart:         protocol.MemberMergeStartResult{},
	protocol.MethodMemberMergeAccept:        protocol.MemberMergeAcceptResult{},
	protocol.MethodMemberMergePropose:       protocol.MemberMergeProposal{},
	protocol.MethodServerOwnerTransfer:      protocol.ServerOwnerTransferResult{},
	protocol.MethodRunHandoff:               struct{}{},
	protocol.MethodRunAdopt:                 struct{}{},
	protocol.MethodServerUpdate:             protocol.ServerUpdateResult{},
	protocol.MethodServerSysboxInstall:      protocol.SysboxStatus{},
	protocol.MethodServerAutoUpdateSet:      protocol.ServerAutoUpdateSetResult{},
	protocol.MethodServerReleaseChannelSet:  protocol.ServerReleaseChannelSetResult{},
	protocol.MethodConfigWrite:              protocol.ConfigFileReadResult{},
	protocol.MethodConfigImport:             protocol.ConfigImportResult{},
	protocol.MethodAgentInstall:             protocol.AgentInstallResult{},
	protocol.MethodGitHubConnect:            protocol.GitHubConnectResult{},
	protocol.MethodGitHubOAuthStart:         protocol.GitHubOAuthResult{},
	protocol.MethodGitHubProbe:              protocol.GitHubProbeResult{},
	protocol.MethodGitHubRepositoriesList:   protocol.GitHubRepositoryListResult{},
	protocol.MethodLinearConnect:            protocol.LinearStatusResult{},
	protocol.MethodLinearIssues:             protocol.LinearIssuesResult{},
	protocol.MethodLinearIssue:              protocol.LinearIssue{},
	protocol.MethodLinearTeams:              protocol.LinearTeamsResult{},
	protocol.MethodSlackLink:                protocol.SlackLinkResult{},
	protocol.MethodPushSubscribe:            struct{}{},
	protocol.MethodPushTest:                 struct{}{},
	protocol.MethodWorkspaceMirrorRefresh:   protocol.WorkspaceMirrorResult{},
	protocol.MethodWorkspaceMirrorWarm:      struct{}{},
	protocol.MethodWorkspaceMirrorAdopt:     protocol.WorkspaceMirrorResult{},
	protocol.MethodWorkspaceMirrorConfigure: protocol.WorkspaceMirrorResult{},
	protocol.MethodWorkspaceImport:          protocol.WorkspaceImportResult{},
	protocol.MethodWorkspaceAdd:             protocol.WorkspaceAddResult{},
	protocol.MethodProfilePush:              protocol.ProfilePushResult{},
	protocol.MethodConnectionSignInStart:    protocol.ConnectionSignInResult{},
	protocol.MethodConnectionSignInFinish:   protocol.ConnectionSignInResult{},
	protocol.MethodConnectionSignInToken:    protocol.ConnectionSignInResult{},
	protocol.MethodConnectionSignInCancel:   protocol.ConnectionSignInResult{},
	protocol.MethodConnectionSignOut:        protocol.ConnectionSignInResult{},
	protocol.MethodWorkspaceAccessRevoke:    protocol.WorkspaceAccessResult{},
	protocol.MethodGrantRevoke:              protocol.GrantResult{},
	protocol.MethodMemberDeviceRevoke:       protocol.MemberDeviceResult{},
	protocol.MethodAccountRevoke:            struct{}{},
	protocol.MethodConnectorRevoke:          protocol.ConnectorRevokeResult{},
	protocol.MethodMemberIdentityRemove:     protocol.MemberIdentityRemoveResult{},
	protocol.MethodNotifyPrefsSet:           protocol.NotifyPrefs{},
}

// sweepSkipUnits name the sshd test that calls each other method in
// sweepSkips as every outsider.
var sweepSkipUnits = map[string]string{
	protocol.MethodRunGitPush:  "TestCarriedRepoResultsReachNoOutsider",
	protocol.MethodRunPRCreate: "TestCarriedRepoResultsReachNoOutsider",
	protocol.MethodRunPRMerge:  "TestCarriedRepoResultsReachNoOutsider",
}

// sessionTypes are the types that carry what a session wrote; Reads
// gates each where a method answers with it.
var sessionTypes = []reflect.Type{
	reflect.TypeFor[protocol.Run](), reflect.TypeFor[protocol.Child](), reflect.TypeFor[protocol.ChildReport](),
	reflect.TypeFor[protocol.StoredReport](), reflect.TypeFor[protocol.RunMessage](), reflect.TypeFor[protocol.EvidencePacket](),
	reflect.TypeFor[protocol.AttentionItem](), reflect.TypeFor[protocol.AttentionQuestion](), reflect.TypeFor[protocol.AttentionRequest](),
	reflect.TypeFor[protocol.QuestionHistoryItem](), reflect.TypeFor[protocol.RunReportGetResult](), reflect.TypeFor[protocol.Change](),
	reflect.TypeFor[protocol.CoordStatusResult](), reflect.TypeFor[protocol.InsightsRecentRun](), reflect.TypeFor[protocol.LiveSession](),
	reflect.TypeFor[protocol.RunPullRequest](), reflect.TypeFor[protocol.RecordedPullRequest](), reflect.TypeFor[protocol.DevBrowserPage](),
	reflect.TypeFor[events.Event](), reflect.TypeFor[domain.Run](), reflect.TypeFor[domain.RunInputRequest](),
}

// sessionTypeIn is the first of sessionTypes that t holds, through its
// fields, elements and pointers, "" when it holds none.
func sessionTypeIn(t reflect.Type, seen map[reflect.Type]bool) string {
	if seen[t] {
		return ""
	}
	seen[t] = true
	if slices.Contains(sessionTypes, t) {
		return t.String()
	}
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return sessionTypeIn(t.Elem(), seen)
	case reflect.Map:
		return cmp.Or(sessionTypeIn(t.Key(), seen), sessionTypeIn(t.Elem(), seen))
	case reflect.Struct:
		for i := range t.NumField() {
			if found := sessionTypeIn(t.Field(i).Type, seen); found != "" {
				return found
			}
		}
	}
	return ""
}

// TestSweepSkipsAnswerWithNoSessionText: every method the carried sweep
// does not call answers with a type that holds nothing a session wrote, or
// an sshd test calls it as each outsider.
func TestSweepSkipsAnswerWithNoSessionText(t *testing.T) {
	for m := range sweepSkips {
		result, typed := sweepSkipResults[m]
		_, unit := sweepSkipUnits[m]
		switch {
		case typed == unit:
			t.Errorf("%s needs exactly one row: in sweepSkipResults or in sweepSkipUnits", m)
		case typed:
			if found := sessionTypeIn(reflect.TypeOf(result), map[reflect.Type]bool{}); found != "" {
				t.Errorf("%s answers with %T, which holds %s: call it in the sweep", m, result, found)
			}
		}
	}
	for m := range sweepSkipResults {
		if _, ok := sweepSkips[m]; !ok {
			t.Errorf("sweepSkipResults names %s, which sweepSkips does not", m)
		}
	}
	for m := range sweepSkipUnits {
		if _, ok := sweepSkips[m]; !ok {
			t.Errorf("sweepSkipUnits names %s, which sweepSkips does not", m)
		}
	}
}

// fillSweepParams is proto with each field whose JSON name values holds
// set to it, through embedded structs, and whether it names a session.
func fillSweepParams(proto any, values map[string]any) (any, bool) {
	v := reflect.New(reflect.TypeOf(proto)).Elem()
	v.Set(reflect.ValueOf(proto))
	named := fillSweepStruct(v, values)
	return v.Interface(), named
}

func fillSweepStruct(v reflect.Value, values map[string]any) bool {
	if v.Kind() != reflect.Struct {
		return false
	}
	run := false
	for i := range v.NumField() {
		f, field := v.Type().Field(i), v.Field(i)
		if !f.IsExported() {
			continue
		}
		if f.Anonymous {
			run = fillSweepStruct(field, values) || run
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		val, ok := values[name]
		if !ok {
			continue
		}
		rv := reflect.ValueOf(val)
		switch {
		case rv.Type().AssignableTo(field.Type()):
			field.Set(rv)
		case rv.Kind() == field.Kind() && rv.Type().ConvertibleTo(field.Type()):
			field.Set(rv.Convert(field.Type()))
		default:
			continue
		}
		run = run || name == "run_id"
	}
	return run
}

// TestCarriedSessionTextReachesNoOutsiderThroughAnyMethod plants one canary
// word in everything a carried session writes, and every copy of it: its
// agent's title, the task and purpose it gives a subsession, that
// subsession's report and its evidence packet, a question to its owner with
// its options' labels, a question that took its default, a subsession's
// notice and provisional report, and its request to start; and, while
// carry.TranscriptsGated, in its transcripts: its agent's activity detail,
// its ACP history, its terminal output and the evidence transcript that
// copies it. It
// then calls every method of the control channel's registry as a member
// who is not the tree's owner, a workspace admin who is not, and a member
// who controls the session, reads the event stream with its history as each,
// and reads the push the controller is sent: the canary is nowhere, while
// carried and after the owner takes the tree over. The owner and a session
// of the tree still read it. It runs with carry.TranscriptsGated set each
// way; while false, the sweep does not call sweepTranscripts.
func TestCarriedSessionTextReachesNoOutsiderThroughAnyMethod(t *testing.T) {
	for _, gated := range []bool{true, false} {
		t.Run(fmt.Sprintf("transcripts gated %v", gated), func(t *testing.T) {
			was := carry.TranscriptsGated
			carry.TranscriptsGated = gated
			t.Cleanup(func() { carry.TranscriptsGated = was })
			sweepCarriedSession(t)
		})
	}
}

func sweepCarriedSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	t.Setenv("AETHER_FAKE_AGENT", "fake-agent {task}")
	e, srv := newCoordEnv(ctx, t, false)
	release := make(chan struct{})
	defer close(release)

	const (
		rootTask    = "carried root task typed by a person"
		otherTask   = "an ordinary session outside the tree"
		branchWord  = "walrusbranch"
		childTask   = branchWord + " words fill the branch name first, then quokkatask"
		child2Task  = "second subsession waits on its owner now, then quokkatask2"
		purpose     = "quokkapurpose review"
		agentTitle  = "quokkatitle the agent set"
		summary     = "quokkareport summary"
		body        = "quokkabody findings"
		notice      = "quokkanotice which branch?"
		provisional = "quokkaprovisional last words"
		question    = "quokkaquestion: which way?"
	)
	// Every outsider reads a carried session's transcripts unless they are
	// gated, so the canary starts them only then.
	transcript := "wombat"
	if carry.TranscriptsGated {
		transcript = sweepCanary
	}
	for _, task := range []string{rootTask, otherTask, child2Task} {
		e.e2e(t).script(task, func(*e2eContainer) { <-release })
	}
	e.e2e(t).script(childTask, func(c *e2eContainer) {
		c.output(transcript + "terminal output\r\n")
		<-release
	})

	member := func(name string, role domain.Role) *domain.Member {
		t.Helper()
		_, key := writeClientKey(t)
		m := &domain.Member{DisplayName: name, Color: "#4363d8", Role: role}
		if err := storetest.GitHubMember(ctx, srv.srv.db, m, key.PublicKey()); err != nil {
			t.Fatalf("seed member %s: %v", name, err)
		}
		if err := srv.srv.db.GrantWorkspace(ctx, e.ws.ID, m.ID, e.ada.id); err != nil {
			t.Fatalf("grant %s the workspace: %v", name, err)
		}
		return m
	}
	cy, di := member("Cy", domain.RoleCollaborator), member("Di", domain.RoleCollaborator)
	if err := srv.srv.db.SetWorkspaceQuestions(ctx, e.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	// The controller's pushes wait in their digest, due a day from now,
	// where the sweep reads them.
	if err := srv.srv.db.PutNotifyPrefs(ctx, di.ID, store.NotifyPrefs{Push: true, Level: protocol.NotifyBlockers,
		DigestAt: time.Now().UTC().Add(-time.Minute).Format("15:04"), DigestTZ: "UTC"}); err != nil {
		t.Fatal(err)
	}
	ada, _ := srv.control(t, e.ada.key)
	enabled := true
	if err := ada.Call(protocol.MethodChildSettings, protocol.ChildSettingsParams{Enabled: &enabled}, &protocol.ChildSettings{}); err != nil {
		t.Fatalf("child.settings: %v", err)
	}

	root := e.launch(t, ada, rootTask, "fake")
	other := e.launch(t, ada, otherTask, "fake")
	rootSocket := waitCoordSocket(t, e.coordDir(root.ID))
	otherSocket := waitCoordSocket(t, e.coordDir(other.ID))
	if _, err := srv.srv.db.AdoptCarriedTrees(ctx, e.ada.id, []domain.RunID{domain.RunID(root.ID)}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the root's tree: %v", err)
	}
	if err := srv.srv.db.SetRunTitle(ctx, domain.RunID(root.ID), agentTitle); err != nil {
		t.Fatalf("title the root: %v", err)
	}
	if _, _, err := srv.srv.control.Acquire(root.ID, string(di.ID), "di-tab", false); err != nil {
		t.Fatalf("Di takes control of the root: %v", err)
	}
	call := func(socket, method string, params, out any) {
		t.Helper()
		if err := coordtransport.Call(ctx, socket, method, params, out); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}

	var child, child2 protocol.ChildReceipt
	call(rootSocket, protocol.MethodChildStart, protocol.ChildStartParams{Harness: "fake", Purpose: purpose, Task: childTask, IdempotencyKey: "sweep-child"}, &child)
	call(rootSocket, protocol.MethodChildStart, protocol.ChildStartParams{Harness: "fake", Purpose: purpose, Task: child2Task, IdempotencyKey: "sweep-child2"}, &child2)
	for _, id := range []string{child.RunID, child2.RunID} {
		waitRun(t, ada, id, func(r protocol.Run) bool { return r.Status == string(domain.RunRunning) })
	}
	childSocket := waitCoordSocket(t, e.coordDir(child.RunID))
	child2Socket := waitCoordSocket(t, e.coordDir(child2.RunID))
	// The report's evidence packet copies the terminal output it finds.
	for deadline := time.Now().Add(time.Minute); ; {
		var page protocol.TerminalHistoryResult
		err := ada.Call(protocol.MethodTerminalHistory, protocol.TerminalHistoryParams{RunID: child.RunID}, &page)
		if err == nil && slices.ContainsFunc(page.Lines, func(l protocol.TerminalHistoryLine) bool { return strings.Contains(l.Text, transcript+"terminal") }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the subsession's terminal output never reached its history: %v %+v", err, page)
		}
		time.Sleep(200 * time.Millisecond)
	}
	var reported protocol.CoordReportResult
	call(childSocket, protocol.MethodCoordReport, protocol.CoordReportParams{Outcome: protocol.CoordOutcomeSuccess, Summary: summary, Body: body,
		IdempotencyKey: "sweep-success"}, &reported)
	var coordSvc *coord.Service
	for _, n := range srv.srv.services {
		if c, ok := n.svc.(*coord.Service); ok {
			coordSvc = c
		}
	}
	if coordSvc == nil {
		t.Fatal("the server runs no coordination service")
	}
	if err := coordSvc.ProvisionalReport(ctx, domain.RunID(child2.RunID), time.Now().Add(-time.Minute), provisional); err != nil {
		t.Fatalf("provisional report: %v", err)
	}
	call(child2Socket, protocol.MethodCoordReport, protocol.CoordReportParams{Outcome: protocol.CoordOutcomeNeedsInput, Summary: notice,
		IdempotencyKey: "sweep-needs-input"}, &protocol.CoordReportResult{})
	var asked protocol.CoordAskResult
	call(rootSocket, protocol.MethodCoordAsk, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: question, IdempotencyKey: "sweep-ask",
		CoordQuestionChoice: protocol.CoordQuestionChoice{
			Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "quokkawait"}, {ID: "go", Label: "quokkago"}},
			Default: "wait", DeadlineMinutes: protocol.CoordMaxQuestionDeadline, Urgency: protocol.QuestionUrgencyFYI,
		}}, &asked)
	// A question that took its default: its controller reads that it went
	// ahead on its default, its owner the default's label.
	var defaulted protocol.CoordAskResult
	call(rootSocket, protocol.MethodCoordAsk, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: "which release?", IdempotencyKey: "sweep-defaulted",
		CoordQuestionChoice: protocol.CoordQuestionChoice{
			Options: []protocol.CoordQuestionOption{{ID: "later", Label: "quokkalater"}, {ID: "now", Label: "quokkanow"}},
			Default: "later", DeadlineMinutes: protocol.CoordMaxQuestionDeadline, Urgency: protocol.QuestionUrgencyFYI,
		}}, &defaulted)
	if _, _, err := srv.srv.db.CloseQuestion(ctx, store.QuestionClose{ID: defaulted.QuestionID, To: protocol.QuestionDefaulted, Answer: "later",
		Kind: protocol.AnswerKindDefault, OptionID: "later", At: time.Now()}); err != nil {
		t.Fatalf("take the question's default: %v", err)
	}
	rootRun, err := srv.srv.db.GetRun(ctx, domain.RunID(root.ID))
	if err != nil {
		t.Fatal(err)
	}
	request, err := srv.srv.carry.RequestStart(ctx, *rootRun, reason.Machine)
	if err != nil {
		t.Fatalf("raise a request to start: %v", err)
	}
	if _, err = srv.srv.Bus().Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: domain.RunID(root.ID),
		Payload: events.AgentEventPayload{Kind: events.AgentToolCall, Tool: "Bash", ToolUseID: "sweep-tool", Detail: transcript + "detail ls"}}); err != nil {
		t.Fatalf("publish the root's agent activity: %v", err)
	}
	items, err := acphost.OpenLog(srv.srv.pty.ItemLogPath(domain.RunID(root.ID)))
	if err != nil {
		t.Fatal(err)
	}
	if err = items.Append(&acphost.Item{Kind: acphost.KindMessage, Message: &acphost.Message{Role: "agent", MessageID: "sweep-message",
		Text: transcript + "acp reply", Complete: true}}); err != nil {
		t.Fatalf("record the root's ACP history: %v", err)
	}
	if err = items.Close(); err != nil {
		t.Fatal(err)
	}

	// A method every call of which is refused for its params was never
	// reached: its row in sweepParams needs fixing.
	badParams, handled := map[string]string{}, map[string]bool{}
	local := func(m domain.MemberID, method string, params any) string {
		t.Helper()
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		callCtx, callCancel := context.WithTimeout(ctx, 2*time.Second)
		defer callCancel()
		res, perr := srv.srv.ssh.Local(m).Call(callCtx, method, raw)
		out := string(res)
		// An evidence transcript comes base64-encoded; the sweep reads it.
		var transcribed protocol.RunEvidenceTranscriptResult
		if json.Unmarshal(res, &transcribed) == nil && transcribed.DataBase64 != "" {
			data, derr := base64.StdEncoding.DecodeString(transcribed.DataBase64)
			if derr != nil {
				t.Fatalf("%s: %v", method, derr)
			}
			out += "\n" + string(data)
		}
		if perr != nil {
			out += "\n" + perr.Message + "\n" + string(perr.Data)
		}
		if perr == nil || perr.Code != protocol.CodeInvalidParams {
			handled[method] = true
		} else if !handled[method] {
			badParams[method] = perr.Message
		}
		return out
	}
	drain := func(m domain.MemberID) string {
		t.Helper()
		drainCtx, drainCancel := context.WithTimeout(ctx, 5*time.Second)
		defer drainCancel()
		stream, err := srv.srv.ssh.Local(m).Events(drainCtx, protocol.SubscribeRequest{WorkspaceID: string(e.ws.ID), Replay: true})
		if err != nil {
			t.Fatalf("events of %s: %v", m, err)
		}
		var buf bytes.Buffer
		done := make(chan struct{})
		go func() {
			_, _ = io.Copy(&buf, stream)
			close(done)
		}()
		<-drainCtx.Done()
		_ = stream.Close()
		<-done
		return buf.String()
	}

	// The owner and the tree's sessions read every copy.
	owner := map[string]string{
		"run.get of the root":     local(e.ada.id, protocol.MethodRunGet, protocol.RunIDParams{RunID: root.ID}),
		"run.get of a subsession": local(e.ada.id, protocol.MethodRunGet, protocol.RunIDParams{RunID: child.RunID}),
		"run.children":            local(e.ada.id, protocol.MethodRunChildren, protocol.RunChildrenParams{RunID: root.ID}),
		"coord.messages.list":     local(e.ada.id, protocol.MethodCoordMessagesList, protocol.CoordMessagesListParams{WorkspaceID: string(e.ws.ID), RunID: root.ID}),
		"run.evidence.list":       local(e.ada.id, protocol.MethodRunEvidenceList, protocol.RunEvidenceListParams{WorkspaceID: string(e.ws.ID), RunID: child.RunID}),
		"attention.list":          local(e.ada.id, protocol.MethodAttentionList, protocol.AttentionListParams{}),
		"the event stream":        drain(e.ada.id),
	}
	for where, word := range map[string]string{
		"run.get of the root": "quokkatitle", "run.get of a subsession": "quokkatask", "run.children": "quokkareport",
		"coord.messages.list": "quokkaprovisional", "run.evidence.list": "quokkatask", "attention.list": "quokkatitle",
		"the event stream": "quokkareport",
	} {
		if !strings.Contains(owner[where], word) {
			t.Errorf("the owner does not read %q in %s: %s", word, where, owner[where])
		}
	}
	if !strings.Contains(owner["run.children"], "quokkapurpose") || !strings.Contains(owner["coord.messages.list"], "quokkanotice") {
		t.Errorf("the owner does not read the purpose in run.children or the notice in coord.messages.list")
	}
	if history := local(e.ada.id, protocol.MethodQuestionHistory, protocol.QuestionHistoryParams{WorkspaceID: string(e.ws.ID)}); !strings.Contains(history, "quokkalater") {
		t.Errorf("the owner does not read the default's label in question.history: %s", history)
	}
	var controlled protocol.AttentionListResult
	if err := json.Unmarshal([]byte(local(di.ID, protocol.MethodAttentionList, protocol.AttentionListParams{})), &controlled); err != nil {
		t.Fatalf("the controller's attention.list: %v", err)
	}
	if !slices.ContainsFunc(controlled.Defaulted, func(it protocol.AttentionItem) bool {
		return it.Question != nil && it.Question.ID == defaulted.QuestionID && strings.HasPrefix(it.Reason, "Went ahead on its default: ")
	}) {
		t.Errorf("the controller does not read that the question went ahead on its default: %+v", controlled.Defaulted)
	}
	if !slices.ContainsFunc(controlled.Items, func(it protocol.AttentionItem) bool { return it.Question != nil && it.Question.ID == asked.QuestionID }) {
		t.Errorf("the controller does not list the question the sweep reads its labels in: %+v", controlled.Items)
	}
	for where, read := range map[string][2]string{
		"the event stream": {owner["the event stream"], "detail"},
		"terminal.history": {local(e.ada.id, protocol.MethodTerminalHistory, protocol.RunIDParams{RunID: child.RunID}), "terminal"},
		"run.acp.history":  {local(e.ada.id, protocol.MethodRunACPHistory, protocol.RunACPHistoryParams{RunID: root.ID}), "acp"},
		"run.acp.item":     {local(e.ada.id, protocol.MethodRunACPItem, protocol.RunACPItemParams{RunID: root.ID, Seq: 1}), "acp"},
	} {
		if !strings.Contains(read[0], transcript+read[1]) {
			t.Errorf("the owner does not read %q in %s: %s", transcript+read[1], where, read[0])
		}
	}
	for q, run := range map[string]string{branchWord: child.RunID, "quokkatask": child.RunID, "quokkatitle": root.ID} {
		var found protocol.RunListResult
		if err := ada.Call(protocol.MethodRunList, protocol.RunListParams{WorkspaceID: string(e.ws.ID), Query: q, Any: true}, &found); err != nil {
			t.Fatalf("the owner's run.list by %q: %v", q, err)
		}
		if !slices.ContainsFunc(found.Runs, func(r protocol.Run) bool { return r.ID == run }) {
			t.Errorf("the owner's run.list by %q does not find %s", q, run)
		}
	}
	var status protocol.CoordStatusResult
	call(rootSocket, protocol.MethodCoordStatus, nil, &status)
	if text, _ := json.Marshal(status); !strings.Contains(string(text), "quokkatask") {
		t.Errorf("the carried root does not read its subsession's task in coord.status: %s", text)
	}
	call(otherSocket, protocol.MethodCoordStatus, nil, &status)
	if text, _ := json.Marshal(status); strings.Contains(strings.ToLower(string(text)), sweepCanary) {
		t.Errorf("a session outside the tree reads a carried session's text in coord.status: %s", text)
	}

	// The question goes to the controller, whose push waits in their digest.
	var pushed []*store.DigestItem
	for deadline := time.Now().Add(time.Minute); ; {
		if pushed, err = srv.srv.db.ListDigestItems(ctx, di.ID); err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(pushed, func(it *store.DigestItem) bool { return it.RunID == domain.RunID(root.ID) }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no push of the root's question reached its controller: %+v", pushed)
		}
		time.Sleep(200 * time.Millisecond)
	}
	for _, it := range pushed {
		if strings.Contains(strings.ToLower(it.Title+"\n"+it.Body), sweepCanary) {
			t.Errorf("the controller's push reads a carried session's text: title %q body %q", it.Title, it.Body)
		}
	}

	var packet string
	var packets protocol.EvidencePacketListResult
	if json.Unmarshal([]byte(owner["run.evidence.list"]), &packets) == nil && len(packets.Packets) > 0 {
		packet = packets.Packets[0].ID
	}
	if read := local(e.ada.id, protocol.MethodRunEvidenceTranscript, protocol.RunEvidenceTranscriptParams{WorkspaceID: string(e.ws.ID),
		PacketID: packet}); !strings.Contains(read, transcript+"terminal") {
		t.Errorf("the owner does not read the transcript in run.evidence.transcript: %s", read)
	}
	outsiders := []struct {
		name string
		id   domain.MemberID
	}{{"another member", cy.ID}, {"a member who controls the session", di.ID}, {"a workspace admin who is not the owner", e.bo.id}}
	registry := sshd.Methods()
	for m := range sweepParams {
		if !slices.Contains(registry, m) {
			t.Errorf("sweepParams names %s, which the registry does not serve", m)
		}
	}
	for m := range sweepSkips {
		if !slices.Contains(registry, m) {
			t.Errorf("sweepSkips names %s, which the registry does not serve", m)
		}
	}
	var leaks []string
	leaked := func(pass, who, where, text string) {
		if strings.Contains(strings.ToLower(text), sweepCanary) {
			leaks = append(leaks, fmt.Sprintf("%s: %s reads it in %s: %.300s", pass, who, where, text))
		}
	}
	sweep := func(pass string) {
		for _, o := range outsiders {
			leaked(pass, o.name, "the event stream", drain(o.id))
			for _, method := range registry {
				if _, skip := sweepSkips[method]; skip || !carry.TranscriptsGated && slices.Contains(sweepTranscripts, method) {
					continue
				}
				proto, ok := sweepParams[method]
				if !ok {
					t.Errorf("method %s has no row in sweepParams or sweepSkips", method)
					continue
				}
				for _, run := range []string{root.ID, child.RunID, child2.RunID} {
					params, named := fillSweepParams(proto, map[string]any{
						"workspace_id": string(e.ws.ID), "run_id": run, "member_id": string(o.id), "query": "zebu",
						"words": "zebu", "packet_id": packet, "report_id": reported.ReportID, "question_id": asked.QuestionID,
						"request_id": request, "answer_id": request, "any": true, "all": true, "limit": 50,
						"idempotency_key": "sweep-" + method,
					})
					leaked(pass, o.name, method+" on "+run, local(o.id, method, params))
					if !named {
						break
					}
				}
			}
			// Search: the params above search by a word no session holds, so
			// no reply echoes a canary; these search by the canary.
			for q, run := range map[string]string{branchWord: child.RunID, "quokkatask": child.RunID, "quokkatitle": root.ID} {
				var found protocol.RunListResult
				text := local(o.id, protocol.MethodRunList, protocol.RunListParams{WorkspaceID: string(e.ws.ID), Query: q, Any: true})
				if err := json.Unmarshal([]byte(text), &found); err != nil {
					t.Fatalf("%s: run.list by %q: %s", o.name, q, text)
				}
				if slices.ContainsFunc(found.Runs, func(r protocol.Run) bool { return r.ID == run }) {
					leaks = append(leaks, fmt.Sprintf("%s: %s finds %s by %q in run.list", pass, o.name, run, q))
				}
			}
		}
	}
	sweep("carried")

	if _, err = srv.srv.db.SetCarriedTree(ctx, store.CarryWrite{Member: e.ada.id, Run: domain.RunID(root.ID), To: store.CarriedTakenOver,
		Source: store.CarrySourcePerson, Device: "dev-test", Version: 1, At: time.Now()}); err != nil {
		t.Fatalf("take the tree over: %v", err)
	}
	sweep("taken over")
	for method, why := range badParams {
		if !handled[method] {
			t.Errorf("%s refused every sweep call for its params (%s): fix its row in sweepParams", method, why)
		}
	}
	for _, l := range leaks {
		t.Error(l)
	}
}
