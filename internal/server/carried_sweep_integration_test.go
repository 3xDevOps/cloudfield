//go:build integration

package server

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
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
	protocol.MethodAccountUsage:             protocol.AccountUsageParams{},
	protocol.MethodAgentList:                protocol.AgentListParams{},
	protocol.MethodAssistantAccount:         protocol.AssistantAccountParams{},
	protocol.MethodAssistantAnswer:          protocol.AssistantAnswerParams{OptionID: domain.SudoDeny},
	protocol.MethodAssistantAsk:             protocol.AssistantAskParams{},
	protocol.MethodAssistantCancel:          sweepIDs{},
	protocol.MethodAssistantCarryAdopt:      protocol.CarryAdoptParams{},
	protocol.MethodAssistantCarrySet:        protocol.CarrySetParams{},
	protocol.MethodAssistantConfirm:         protocol.AssistantConfirmParams{ConfirmationID: "zebu-confirmation"},
	protocol.MethodAssistantHistory:         protocol.AssistantHistoryParams{},
	protocol.MethodAssistantItem:            protocol.AssistantItemParams{},
	protocol.MethodAssistantPrompt:          protocol.AssistantPromptParams{Text: "zebu: what is this session doing?"},
	protocol.MethodAssistantQueueRemove:     protocol.AssistantQueueRemoveParams{EntryID: "zebu-entry"},
	protocol.MethodAssistantReset:           sweepIDs{},
	protocol.MethodAssistantRuleRevoke:      protocol.AssistantRuleRevokeParams{ID: "zebu-rule"},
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
	protocol.MethodCaptureImage:             protocol.CaptureImageParams{ArtifactID: "zebu-capture"},
	protocol.MethodCarryLift:                protocol.RunIDParams{},
	protocol.MethodCarryLiftUndo:            protocol.RunIDParams{},
	protocol.MethodCeilingGet:               protocol.GrantWorkspaceParams{},
	protocol.MethodChangesList:              protocol.ChangesListParams{},
	protocol.MethodChildSettings:            protocol.ChildSettingsParams{},
	protocol.MethodConfigRead:               protocol.ConfigReadParams{Harness: "claude", Path: "settings.json"},
	protocol.MethodConfigRoots:              sweepIDs{},
	protocol.MethodConfigStat:               protocol.ConfigStatParams{Harness: "claude", Paths: []string{"settings.json"}},
	protocol.MethodConfigTree:               protocol.ConfigTreeParams{Harness: "claude"},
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
	protocol.MethodDailyDriveStop:           protocol.DailyDriveStopParams{CardID: "zebu-card"},
	protocol.MethodDelegatePause:            sweepIDs{},
	protocol.MethodDelegateResume:           sweepIDs{},
	protocol.MethodDictationStream:          protocol.DictationStreamParams{},
	protocol.MethodDictationTranscribe:      protocol.DictationTranscribeParams{},
	protocol.MethodEnvDraft:                 protocol.EnvDraftParams{},
	protocol.MethodEnvReset:                 sweepIDs{},
	protocol.MethodEnvSave:                  sweepIDs{},
	protocol.MethodFilesDiff:                protocol.FilesDiffParams{Path: "README.md"},
	protocol.MethodFilesDownload:            protocol.FilesReadParams{Path: "README.md"},
	protocol.MethodFilesFind:                protocol.FilesFindParams{},
	protocol.MethodFilesRead:                protocol.FilesReadParams{Path: "README.md"},
	protocol.MethodFilesRemove:              protocol.FilesRemoveParams{Path: "zebu.txt"},
	protocol.MethodFilesRename:              protocol.FilesRenameParams{From: "zebu.txt", To: "zebu-renamed.txt"},
	protocol.MethodFilesSearch:              protocol.FilesSearchParams{},
	protocol.MethodFilesTree:                protocol.FilesTreeParams{},
	protocol.MethodFilesUpload:              protocol.FilesUploadParams{Path: "zebu.bin", Content: []byte("zebu")},
	protocol.MethodFilesWrite:               protocol.FilesWriteParams{Path: "zebu.txt", Content: "zebu"},
	protocol.MethodGitHubOAuthCancel:        protocol.GitHubOAuthCancelParams{SessionID: "sweep-attempt"},
	protocol.MethodGitHubOAuthStatus:        protocol.GitHubOAuthStatusParams{},
	protocol.MethodGrantGet:                 protocol.GrantWorkspaceParams{},
	protocol.MethodHomeDownload:             sweepIDs{},
	protocol.MethodHomeLocks:                sweepIDs{},
	protocol.MethodHomeMkdir:                sweepIDs{},
	protocol.MethodHomeRead:                 sweepIDs{},
	protocol.MethodHomeRemove:               sweepIDs{},
	protocol.MethodHomeRename:               sweepIDs{},
	protocol.MethodHomeTree:                 sweepIDs{},
	protocol.MethodHomeUpload:               sweepIDs{},
	protocol.MethodHomeWrite:                sweepIDs{},
	protocol.MethodHostJoinCode:             protocol.HostJoinCodeParams{},
	protocol.MethodHostList:                 sweepIDs{},
	protocol.MethodHostMemberSet:            protocol.HostMemberSetParams{HostID: "zebu-host", Allowed: true},
	protocol.MethodHostRemove:               protocol.HostRemoveParams{},
	protocol.MethodHostSet:                  protocol.HostSetParams{},
	protocol.MethodHostWorkspaceSet:         protocol.HostWorkspaceSetParams{},
	protocol.MethodInsightsGet: protocol.InsightsParams{Scope: protocol.InsightsScopeEveryone, TimeZone: "UTC",
		From: time.Now().UTC().AddDate(0, 0, -1).Format(time.RFC3339), To: time.Now().UTC().AddDate(0, 0, 1).Format(time.RFC3339)},
	protocol.MethodKnowledgeActivate:       protocol.KnowledgeActivateParams{ID: "zebu-item", Version: 1},
	protocol.MethodKnowledgeContext:        protocol.KnowledgeContextParams{},
	protocol.MethodKnowledgeDelivery:       protocol.KnowledgeDeliveryParams{},
	protocol.MethodKnowledgeInvalidate:     protocol.KnowledgeInvalidateParams{ID: "zebu-item"},
	protocol.MethodKnowledgeList:           protocol.KnowledgeListParams{},
	protocol.MethodKnowledgePropose:        protocol.KnowledgeWriteParams{Type: "rule", Text: "zebu rule"},
	protocol.MethodKnowledgeRestore:        protocol.KnowledgeRestoreParams{ID: "zebu-item"},
	protocol.MethodKnowledgeSearch:         protocol.KnowledgeSearchParams{},
	protocol.MethodKnowledgeShow:           protocol.KnowledgeShowParams{ID: "zebu-item"},
	protocol.MethodKnowledgeSupersede:      protocol.KnowledgeSupersedeParams{ID: "zebu-item", Text: "zebu rule"},
	protocol.MethodKnowledgeWrite:          protocol.KnowledgeWriteParams{Type: "rule", Text: "zebu rule"},
	protocol.MethodLaunchDefaultsGet:       sweepIDs{},
	protocol.MethodLaunchDefaultsSet:       protocol.LaunchDefaultsSetParams{Clear: true},
	protocol.MethodLaunchWaitingCancel:     protocol.LaunchWaitingCancelParams{ID: "zebu-launch"},
	protocol.MethodLaunchWaitingList:       protocol.LaunchWaitingListParams{},
	protocol.MethodLinearDisconnect:        struct{}{},
	protocol.MethodLinearStatus:            struct{}{},
	protocol.MethodMemberDeviceList:        sweepIDs{},
	protocol.MethodMemberExport:            protocol.MemberExportParams{},
	protocol.MethodMemberGit:               protocol.MemberGitParams{},
	protocol.MethodMemberIdentityLink:      protocol.MemberIdentityLinkParams{Login: "zebu-login"},
	protocol.MethodMemberIdentityList:      protocol.MemberIdentityListParams{},
	protocol.MethodMemberInvitationCreate:  protocol.MemberInvitationCreateParams{},
	protocol.MethodMemberInvitationList:    sweepIDs{},
	protocol.MethodMemberInvitationRevoke:  protocol.MemberInvitationRevokeParams{InvitationID: "zebu-invitation"},
	protocol.MethodMemberList:              sweepIDs{},
	protocol.MethodMemberMergeCancel:       protocol.MemberMergeCancelParams{},
	protocol.MethodMemberMergeList:         sweepIDs{},
	protocol.MethodMemberMergePending:      sweepIDs{},
	protocol.MethodMemberMergePreview:      protocol.MemberMergePreviewParams{Code: "ABCD-EFGH-IJKL-MNOP"},
	protocol.MethodMemberPicture:           protocol.MemberPictureParams{},
	protocol.MethodMemberReviewerLink:      protocol.MemberReviewerLinkParams{},
	protocol.MethodMemberRole:              protocol.MemberRoleParams{},
	protocol.MethodMemoryAdd:               protocol.MemoryAddParams{Kind: "gotcha", Text: "zebu note"},
	protocol.MethodMemoryBrief:             protocol.MemoryBriefParams{},
	protocol.MethodMemoryPin:               protocol.MemoryPinParams{ID: "zebu-note"},
	protocol.MethodMemoryRm:                protocol.MemoryRmParams{},
	protocol.MethodMemorySearch:            protocol.MemorySearchParams{},
	protocol.MethodMemoryShow:              protocol.MemoryShowParams{ID: "zebu-note"},
	protocol.MethodMemoryUnpin:             protocol.MemoryUnpinParams{ID: "zebu-note"},
	protocol.MethodNotifyPrefsGet:          struct{}{},
	protocol.MethodPRCheckLog:              protocol.PRCheckLogParams{CheckRunID: 1},
	protocol.MethodPRDetails:               protocol.PRDetailsParams{},
	protocol.MethodPRQueue:                 protocol.PRTarget{},
	protocol.MethodMemberAllowForNow:       protocol.MemberAllowForNowParams{},
	protocol.MethodServerAllowForNow:       protocol.ServerAllowForNowParams{},
	protocol.MethodPermissionPromptsSet:    protocol.PermissionPromptsSetParams{State: protocol.PermissionPromptsAsk, Was: protocol.PermissionPromptsAsk},
	protocol.MethodPreferenceAdd:           protocol.PreferenceAddParams{Text: "prefer zebu names in tests"},
	protocol.MethodPreferenceDelete:        protocol.PreferenceDeleteParams{ID: "zebu-preference"},
	protocol.MethodPreferenceList:          protocol.PreferenceListParams{},
	protocol.MethodPreferenceUpdate:        protocol.PreferenceUpdateParams{ID: "zebu-preference", Text: new("prefer zebu names in tests")},
	protocol.MethodPresenceHeartbeat:       protocol.PresenceHeartbeatParams{},
	protocol.MethodPresenceRoster:          protocol.PresenceRosterParams{},
	protocol.MethodPresenceTyping:          protocol.PresenceTypingParams{},
	protocol.MethodProfileRollback:         protocol.ProfileRollbackParams{Harness: "claude", SnapshotID: "zebu-snapshot"},
	protocol.MethodProfileStatus:           protocol.ProfileStatusParams{Harness: "claude"},
	protocol.MethodPushActive:              sweepIDs{},
	protocol.MethodPushStatus:              protocol.PushStatusParams{},
	protocol.MethodPushUnsubscribe:         protocol.PushEndpointParams{Endpoint: "https://push.example.invalid/zebu"},
	protocol.MethodQuestionAnswer:          protocol.QuestionAnswerParams{OptionID: "quokkago", Version: 1},
	protocol.MethodQuestionDismiss:         protocol.QuestionDismissParams{},
	protocol.MethodQuestionHistory:         protocol.QuestionHistoryParams{},
	protocol.MethodQuestionPicturesRequest: protocol.QuestionPicturesRequestParams{Version: 1},
	protocol.MethodRunACPCancel:            protocol.RunACPCancelParams{},
	protocol.MethodRunACPHistory:           protocol.RunACPHistoryParams{},
	protocol.MethodRunACPItem:              protocol.RunACPItemParams{Seq: 1},
	protocol.MethodRunACPSetOption:         protocol.RunACPSetOptionParams{OptionID: "model", Value: json.RawMessage(`"zebu"`)},
	protocol.MethodRunArchive:              protocol.RunArchiveParams{},
	protocol.MethodRunAutoAllowSet:         protocol.RunAutoAllowSetParams{State: protocol.AutoAllowOff, Was: protocol.AutoAllowInherit},
	protocol.MethodRunChildren:             protocol.RunChildrenParams{},
	protocol.MethodRunChildrenAllow:        protocol.RunChildrenAllowParams{},
	protocol.MethodRunCleanupEstimate:      protocol.RunCleanupEstimateParams{Revision: "zebu-revision", TargetBytes: 1},
	protocol.MethodRunCleanupList:          struct{}{},
	protocol.MethodRunClose:                protocol.RunCloseParams{Outcome: string(domain.RunAbandoned)},
	protocol.MethodRunCloseCheck:           protocol.RunCloseCheckParams{},
	protocol.MethodRunConsole:              protocol.RunIDParams{},
	protocol.MethodRunEvidenceGet:          protocol.RunEvidenceGetParams{},
	protocol.MethodRunEvidenceList:         protocol.RunEvidenceListParams{},
	protocol.MethodRunEvidencePatch:        protocol.RunEvidencePatchParams{},
	protocol.MethodRunEvidenceTranscript:   protocol.RunEvidenceTranscriptParams{},
	protocol.MethodRunGet:                  sweepIDs{},
	protocol.MethodRunGitCommit:            protocol.RunGitCommitParams{Paths: []string{"README.md"}, Message: "zebu commit"},
	protocol.MethodRunGitDiff:              protocol.RunGitDiffParams{},
	protocol.MethodRunGitLog:               protocol.RunGitLogParams{},
	protocol.MethodRunGitPush:              protocol.RunGitPushParams{},
	protocol.MethodRunGitStatus:            protocol.RunGitStatusParams{},
	protocol.MethodRunHarnessSwitch:        protocol.RunHarnessSwitchParams{Harness: "fake", CarryContext: true},
	protocol.MethodRunHeld:                 sweepIDs{},
	protocol.MethodRunInject:               protocol.RunInjectParams{Message: "zebu message"},
	protocol.MethodRunCaptureFeedback:      protocol.RunCaptureFeedbackParams{EvidencePacketID: "evp-zebu", ArtifactID: "art-zebu", Note: "zebu note", IdempotencyKey: "zebu-notes"},
	protocol.MethodRunInputAnswer:          protocol.RunInputAnswerParams{OptionID: domain.SudoDeny},
	protocol.MethodRunInputRespond:         protocol.RunInputRespondParams{OptionID: domain.SudoDeny},
	protocol.MethodRunInterrupt:            protocol.RunIDParams{},
	protocol.MethodRunKill:                 sweepIDs{},
	protocol.MethodRunLaunch:               protocol.RunLaunchParams{Harness: "fake", Task: "zebu launch"},
	protocol.MethodRunList:                 protocol.RunListParams{},
	protocol.MethodRunModeSwitch:           protocol.RunModeSwitchParams{Mode: string(domain.LaunchTUI)},
	protocol.MethodRunOptionSet:            protocol.RunOptionSetParams{Model: "zebu-model"},
	protocol.MethodRunOverlaps:             protocol.RunOverlapsParams{},
	protocol.MethodRunPRFeedback:           protocol.RunPRFeedbackParams{},
	protocol.MethodRunPRStatus:             protocol.RunPRStatusParams{},
	protocol.MethodRunParks:                protocol.RunIDParams{},
	protocol.MethodRunParksDiscard:         protocol.RunParksDiscardParams{Parked: []protocol.ParkRef{{Checkout: "zebu", Manifest: strings.Repeat("0", 64)}}},
	protocol.MethodRunParksRetry:           protocol.RunIDParams{},
	protocol.MethodRunPatch:                protocol.RunPatchParams{},
	protocol.MethodRunSizeRequest:          protocol.RunSizeRequestParams{Size: "base"},
	protocol.MethodRunPause:                sweepIDs{},
	protocol.MethodRunProtect:              protocol.RunProtectParams{},
	protocol.MethodRunPull:                 protocol.RunPullParams{},
	protocol.MethodRunRelaunch:             sweepIDs{},
	protocol.MethodRunStartElsewhere:       sweepIDs{},
	protocol.MethodRunRelease:              sweepIDs{},
	protocol.MethodRunReportGet:            protocol.RunReportGetParams{},
	protocol.MethodRunRepublish:            sweepIDs{},
	protocol.MethodRunResume:               sweepIDs{},
	protocol.MethodRunRestoreBranch:        protocol.RunRestoreBranchParams{Branch: "zebu-saved", Commit: "0000000000000000000000000000000000000000", Name: "zebu-restored"},
	protocol.MethodRunReview:               protocol.RunReviewParams{Action: protocol.RunReviewLater},
	protocol.MethodRunReviewFinished:       protocol.RunReviewFinishedParams{},
	protocol.MethodRunRoomDecide:           protocol.RunRoomDecideParams{Decision: "deny"},
	protocol.MethodRunRoomList:             protocol.RunRoomListParams{},
	protocol.MethodRunRoomMentionable:      protocol.RunRoomMentionableParams{},
	protocol.MethodRunRoomMentionSeen:      protocol.RunRoomMentionSeenParams{MessageIDs: []string{"zebu-message"}},
	protocol.MethodRunRoomPost:             protocol.RunRoomPostParams{Kind: protocol.RoomMessageComment, Body: "zebu comment"},
	protocol.MethodRunRoomResolve:          protocol.RunRoomResolveParams{Outcome: protocol.RoomResolutionDone},
	protocol.MethodRunRoomStatus:           protocol.RunRoomStatusParams{},
	protocol.MethodRunRoomTakeBack:         protocol.RunRoomTakeBackParams{},
	protocol.MethodRunSavedBranches:        protocol.RunSavedBranchesParams{},
	protocol.MethodRunSeen:                 protocol.RunSeenParams{},
	protocol.MethodRunSideAsk:              protocol.RunSideAskParams{Question: "zebu: what changed?"},
	protocol.MethodRunSideList:             protocol.RunIDParams{},
	protocol.MethodRunSubscriptionList:     protocol.RunIDParams{},
	protocol.MethodRunSubscriptionSwitch:   protocol.RunSubscriptionSwitchParams{},
	protocol.MethodRunUnwind:               protocol.RunUnwindParams{Seq: 1},
	protocol.MethodRunWaitCancel:           protocol.RunWaitCancelParams{},
	protocol.MethodRunWake:                 sweepIDs{},
	protocol.MethodScheduleDelete:          protocol.ScheduleDeleteParams{Template: "zebu"},
	protocol.MethodScheduleList:            protocol.ScheduleListParams{},
	protocol.MethodScheduleSave:            protocol.ScheduleSaveParams{Template: "zebu", Cron: "0 9 * * 1"},
	protocol.MethodServerAwake:             sweepIDs{},
	protocol.MethodServerAwakeSettings:     protocol.ServerAwakeSettingsParams{},
	protocol.MethodServerCapacity:          sweepIDs{},
	protocol.MethodServerDisk:              sweepIDs{},
	protocol.MethodServerEdge:              sweepIDs{},
	protocol.MethodServerEdgeClaimCode:     sweepIDs{},
	protocol.MethodServerInfo:              sweepIDs{},
	protocol.MethodServerLiveSessionLimit:  protocol.ServerLiveSessionLimitParams{},
	protocol.MethodServerLogTail:           protocol.ServerLogTailParams{},
	protocol.MethodServerRunLimits:         protocol.ServerRunLimitsParams{},
	protocol.MethodServerSysboxStatus:      sweepIDs{},
	protocol.MethodServerUpdateStatus:      protocol.ServerUpdateStatusParams{},
	protocol.MethodSlackStatus:             sweepIDs{},
	protocol.MethodSlackUnlink:             sweepIDs{},
	protocol.MethodSyncConflict:            protocol.SyncConflictParams{Files: []string{"README.md"}},
	protocol.MethodSystemResourceMap:       struct{}{},
	protocol.MethodSystemStats:             protocol.SystemStatsParams{},
	protocol.MethodTemplateDelete:          protocol.TemplateDeleteParams{},
	protocol.MethodTemplateLaunch:          protocol.TemplateLaunchParams{Name: "zebu"},
	protocol.MethodTemplateList:            protocol.TemplateListParams{},
	protocol.MethodTemplateSave:            protocol.TemplateSaveParams{},
	protocol.MethodTriggerDelete:           protocol.TriggerDeleteParams{ID: "zebu"},
	protocol.MethodTriggerList:             protocol.TriggerListParams{},
	protocol.MethodTriggerRequests:         protocol.TriggerRequestsParams{Template: "zebu"},
	protocol.MethodTriggerSave:             protocol.TriggerSaveParams{Template: "zebu", Provider: "datadog"},
	protocol.MethodTerminalFile:            protocol.TerminalFileParams{},
	protocol.MethodTerminalHistory:         protocol.RunIDParams{},
	// A 1x1 PNG.
	protocol.MethodTerminalImage: protocol.TerminalImageParams{
		Content: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="},
	protocol.MethodTerminalStatus:          sweepIDs{},
	protocol.MethodTerminalStop:            sweepIDs{},
	protocol.MethodWatchCreate:             protocol.WatchCreateParams{},
	protocol.MethodMemberRulesList:         protocol.RulesListParams{View: "all"},
	protocol.MethodMemberRulesRead:         protocol.MemberRuleIDParams{ID: "rul-zebu"},
	protocol.MethodMemberRulesRemove:       protocol.MemberRuleIDParams{ID: "rul-zebu"},
	protocol.MethodMemberRulesUndo:         protocol.MemberRuleIDParams{ID: "rul-zebu"},
	protocol.MethodMemberRulesLiftHold:     protocol.MemberRuleIDParams{ID: "rul-zebu"},
	protocol.MethodMemberRulesAdd:          protocol.RulesAddParams{Words: "zebu rule"},
	protocol.MethodMemberRulesEdit:         protocol.RulesEditParams{ID: "rul-zebu", ExpectedChangedAt: time.Unix(1, 0)},
	protocol.MethodMemberRulesSetState:     protocol.RulesSetStateParams{ID: "rul-zebu", ExpectedChangedAt: time.Unix(1, 0), State: "off"},
	protocol.MethodMemberRulesDismiss:      protocol.RulesDismissParams{RequestID: "prq-zebu"},
	protocol.MethodMemberRulesRequest:      protocol.RulesRequestParams{RequestID: "prq-zebu"},
	protocol.MethodAssistantBrief:          protocol.AssistantBriefParams{V: 1},
	protocol.MethodAssistantBriefSeen:      protocol.AssistantBriefSeenParams{V: 1},
	protocol.MethodAssistantResume:         protocol.AssistantResumeParams{Digest: "zebu"},
	protocol.MethodAssistantMemoryEdit:     protocol.AssistantMemoryEditParams{Path: "notes/zebu.md", Body: "zebu"},
	protocol.MethodWatchDelete:             protocol.WatchIDParams{},
	protocol.MethodWatchGet:                protocol.WatchIDParams{},
	protocol.MethodWatchList:               protocol.WatchListParams{},
	protocol.MethodWatchUpdate:             protocol.WatchUpdateParams{Paused: new(true)},
	protocol.MethodWorkspaceAccessList:     protocol.WorkspaceAccessParams{},
	protocol.MethodWorkspaceBranches:       protocol.WorkspaceBranchesParams{},
	protocol.MethodWorkspaceChildLimits:    protocol.WorkspaceChildLimitsParams{},
	protocol.MethodWorkspaceEnvironmentGet: protocol.WorkspaceEnvironmentGetParams{},
	protocol.MethodWorkspaceEnvironmentSet: protocol.WorkspaceEnvironmentSetParams{},
	protocol.MethodWorkspaceGet:            protocol.WorkspaceGetParams{},
	protocol.MethodWorkspaceIcon:           protocol.WorkspaceGetParams{},
	protocol.MethodWorkspaceList:           sweepIDs{},
	protocol.MethodWorkspaceMirrorDisable:  protocol.WorkspaceMirrorParams{},
	protocol.MethodWorkspaceMirrorStatus:   protocol.WorkspaceMirrorParams{},
	protocol.MethodWorkspaceOrigin:         protocol.WorkspaceOriginParams{},
	protocol.MethodWorkspaceOwnerSet:       protocol.WorkspaceOwnerSetParams{},
	protocol.MethodWorkspaceSettings:       protocol.WorkspaceSettingsParams{},
	protocol.MethodWorkspaceTimeline:       protocol.WorkspaceTimelineParams{},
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
			protocol.MethodRunPRCreate, protocol.MethodRunPRMerge, protocol.MethodMemberPictureRefresh,
			protocol.MethodConnectionSignInStart, protocol.MethodConnectionSignInFinish, protocol.MethodConnectionSignInToken,
			protocol.MethodConnectionSignInCancel, protocol.MethodConnectionSignOut,
		},
		"ends the caller's own access, and with it the rest of its sweep": {
			protocol.MethodWorkspaceAccessRevoke, protocol.MethodGrantRevoke, protocol.MethodMemberDeviceRevoke,
			protocol.MethodConnectorRevoke, protocol.MethodMemberIdentityRemove,
		},
		"changes the push routing the sweep's push row reads": {protocol.MethodNotifyPrefsSet},
		"acts on the caller's own agents, and their sign-ins; it names no session " +
			"and answers with logins, models or an agent definition": {
			protocol.MethodAgentLoginAdd, protocol.MethodAgentLoginAPIKey, protocol.MethodAgentLoginAutomatic, protocol.MethodAgentLoginCancel,
			protocol.MethodAgentLoginCheck, protocol.MethodAgentLoginList, protocol.MethodAgentLoginOrder, protocol.MethodAgentLoginRemove,
			protocol.MethodAgentLoginRename, protocol.MethodAgentLoginResult, protocol.MethodAgentLoginUseAtLimit, protocol.MethodAgentModels,
			protocol.MethodAgentRegister, protocol.MethodAgentRemove, protocol.MethodAgentInstallOutput,
		},
		"exports or imports the caller's own sign-ins, preferences, memory and agent files as one file; it names no session": {
			protocol.MethodMemberSignInsExport, protocol.MethodMemberSignInsImport, protocol.MethodMemberImport,
		},
		"changes what a workspace grants its members and their Assistants, which the sweep's readers rest on; it names no session " +
			"and answers with the grant, the ceiling or the access list": {
			protocol.MethodGrantSet, protocol.MethodCeilingSet, protocol.MethodWorkspaceAccessGrant,
		},
		"changes the caller's own color or display name; it names no session and answers with the member": {
			protocol.MethodMemberColor, protocol.MethodMemberRename,
		},
		"states what GitHub Actions may write in a workspace's GitHub repository; it names no session " +
			"and answers with the repository and that default": {protocol.MethodCarryCIState},
		"acts on the caller's own Assistant memory; it names no session and answers with the caller's own entries": {
			protocol.MethodAssistantMemoryForget, protocol.MethodAssistantMemoryHistory, protocol.MethodAssistantMemoryList,
			protocol.MethodAssistantMemoryQuarantineDrop, protocol.MethodAssistantMemoryQuarantineKeep, protocol.MethodAssistantMemoryRead,
			protocol.MethodAssistantMemoryReview, protocol.MethodAssistantMemorySearch, protocol.MethodAssistantMemoryShare,
			protocol.MethodAssistantMemoryUndo,
		},
		"reads or sets the caller's own Assistant level or setup answers; it names no session": {
			protocol.MethodAssistantLevelGet, protocol.MethodAssistantLevelSet, protocol.MethodAssistantSetupGet, protocol.MethodAssistantSetupSave,
		},
		"pauses or resumes the Assistants of one workspace or of the server; it names no session and answers with the pause": {
			protocol.MethodDelegateScopePause, protocol.MethodDelegateScopeResume,
		},
		"serves only the Assistant while the server's assistant-actions option is on, which the sweep's server leaves off": {
			protocol.MethodDailyAdminCard, protocol.MethodDailyCheckoutCard, protocol.MethodDailyCheckoutChange,
			protocol.MethodDailyEnvironment, protocol.MethodDailyEnvironmentCard, protocol.MethodDailyKnowledgeCard,
			protocol.MethodDailyKnowledgePropose, protocol.MethodDailyKnowledgeRead, protocol.MethodDailyRoomMessage,
			protocol.MethodDailyDrive, protocol.MethodDailyDriveCard,
		},
		"exists only while the server's assistant-actions option is on, which the sweep's server leaves off; it names no session " +
			"and answers with the caller's own Assistant memory as files": {protocol.MethodMemoryExportFolder, protocol.MethodMemoryPush},
		"names no session: runs in the caller's own terminal (Runs.ExecTerminal takes the caller); sshd TestCarriedSandboxReachesNoOutsider": {
			protocol.MethodTerminalExec,
		},
	} {
		for _, m := range methods {
			sweepSkips[m] = reason
			if m == protocol.MethodTerminalExec {
				sweepSkipUnits[m] = "TestCarriedSandboxReachesNoOutsider"
			}
		}
	}
	// Every dev.* call is judged on its run_id (sshd developmentAuthority)
	// before the development service reads the rest of its params.
	for _, m := range sshd.Methods() {
		if strings.HasPrefix(m, "dev.") {
			sweepParams[m] = protocol.DevRunParams{}
		}
	}
}

// sweepSkipResults are the result types of the methods in sweepSkips that
// the sshd tests in sweepSkipUnits do not call as an outsider.
var sweepSkipResults = map[string]any{
	protocol.MethodRunConversation:               protocol.RunConversationResult{},
	protocol.MethodRunDelete:                     struct{}{},
	protocol.MethodRunDiscard:                    struct{}{},
	protocol.MethodWorkspaceDelete:               protocol.WorkspaceDeleteResult{},
	protocol.MethodMemberRemove:                  struct{}{},
	protocol.MethodMemberMergeStart:              protocol.MemberMergeStartResult{},
	protocol.MethodMemberMergeAccept:             protocol.MemberMergeAcceptResult{},
	protocol.MethodMemberMergePropose:            protocol.MemberMergeProposal{},
	protocol.MethodServerOwnerTransfer:           protocol.ServerOwnerTransferResult{},
	protocol.MethodRunHandoff:                    struct{}{},
	protocol.MethodRunAdopt:                      struct{}{},
	protocol.MethodServerUpdate:                  protocol.ServerUpdateResult{},
	protocol.MethodServerSysboxInstall:           protocol.SysboxStatus{},
	protocol.MethodServerAutoUpdateSet:           protocol.ServerAutoUpdateSetResult{},
	protocol.MethodServerReleaseChannelSet:       protocol.ServerReleaseChannelSetResult{},
	protocol.MethodConfigWrite:                   protocol.ConfigFileReadResult{},
	protocol.MethodConfigImport:                  protocol.ConfigImportResult{},
	protocol.MethodAgentInstall:                  protocol.AgentInstallResult{},
	protocol.MethodAgentInstallOutput:            protocol.AgentInstallOutputResult{},
	protocol.MethodGitHubConnect:                 protocol.GitHubConnectResult{},
	protocol.MethodGitHubOAuthStart:              protocol.GitHubOAuthResult{},
	protocol.MethodGitHubProbe:                   protocol.GitHubProbeResult{},
	protocol.MethodGitHubRepositoriesList:        protocol.GitHubRepositoryListResult{},
	protocol.MethodLinearConnect:                 protocol.LinearStatusResult{},
	protocol.MethodLinearIssues:                  protocol.LinearIssuesResult{},
	protocol.MethodLinearIssue:                   protocol.LinearIssue{},
	protocol.MethodLinearTeams:                   protocol.LinearTeamsResult{},
	protocol.MethodSlackLink:                     protocol.SlackLinkResult{},
	protocol.MethodPushSubscribe:                 struct{}{},
	protocol.MethodPushTest:                      struct{}{},
	protocol.MethodWorkspaceMirrorRefresh:        protocol.WorkspaceMirrorResult{},
	protocol.MethodWorkspaceMirrorWarm:           struct{}{},
	protocol.MethodWorkspaceMirrorAdopt:          protocol.WorkspaceMirrorResult{},
	protocol.MethodWorkspaceMirrorConfigure:      protocol.WorkspaceMirrorResult{},
	protocol.MethodWorkspaceImport:               protocol.WorkspaceImportResult{},
	protocol.MethodWorkspaceAdd:                  protocol.WorkspaceAddResult{},
	protocol.MethodProfilePush:                   protocol.ProfilePushResult{},
	protocol.MethodMemberPictureRefresh:          protocol.MemberPictureRefreshResult{},
	protocol.MethodConnectionSignInStart:         protocol.ConnectionSignInResult{},
	protocol.MethodConnectionSignInFinish:        protocol.ConnectionSignInResult{},
	protocol.MethodConnectionSignInToken:         protocol.ConnectionSignInResult{},
	protocol.MethodConnectionSignInCancel:        protocol.ConnectionSignInResult{},
	protocol.MethodConnectionSignOut:             protocol.ConnectionSignInResult{},
	protocol.MethodWorkspaceAccessRevoke:         protocol.WorkspaceAccessResult{},
	protocol.MethodGrantRevoke:                   protocol.GrantResult{},
	protocol.MethodMemberDeviceRevoke:            protocol.MemberDeviceResult{},
	protocol.MethodConnectorRevoke:               protocol.ConnectorRevokeResult{},
	protocol.MethodMemberIdentityRemove:          protocol.MemberIdentityRemoveResult{},
	protocol.MethodNotifyPrefsSet:                protocol.NotifyPrefs{},
	protocol.MethodAgentLoginAdd:                 protocol.AgentLoginAddResult{},
	protocol.MethodAgentLoginAPIKey:              protocol.AgentLogin{},
	protocol.MethodAgentLoginAutomatic:           struct{}{},
	protocol.MethodAgentLoginCancel:              struct{}{},
	protocol.MethodAgentLoginCheck:               struct{}{},
	protocol.MethodAgentLoginList:                protocol.AgentLoginListResult{},
	protocol.MethodAgentLoginOrder:               struct{}{},
	protocol.MethodAgentLoginRemove:              struct{}{},
	protocol.MethodAgentLoginRename:              struct{}{},
	protocol.MethodAgentLoginResult:              protocol.AgentLogin{},
	protocol.MethodAgentLoginUseAtLimit:          struct{}{},
	protocol.MethodAgentModels:                   protocol.AgentModelsResult{},
	protocol.MethodAgentRegister:                 protocol.AgentRegisterResult{},
	protocol.MethodAgentRemove:                   protocol.AgentRemoveResult{},
	protocol.MethodMemberSignInsExport:           protocol.MemberSignInsExportResult{},
	protocol.MethodMemberSignInsImport:           protocol.MemberSignInsImportResult{},
	protocol.MethodMemberImport:                  protocol.MemberImportResult{},
	protocol.MethodGrantSet:                      protocol.GrantResult{},
	protocol.MethodCeilingSet:                    protocol.CeilingResult{},
	protocol.MethodWorkspaceAccessGrant:          protocol.WorkspaceAccessResult{},
	protocol.MethodMemberColor:                   protocol.MemberColorResult{},
	protocol.MethodMemberRename:                  protocol.MemberRenameResult{},
	protocol.MethodCarryCIState:                  protocol.CarryCIStateResult{},
	protocol.MethodAssistantMemoryForget:         protocol.AssistantMemoryForgetResult{},
	protocol.MethodAssistantMemoryHistory:        protocol.AssistantMemoryHistoryResult{},
	protocol.MethodAssistantMemoryList:           protocol.AssistantMemoryListResult{},
	protocol.MethodAssistantMemoryQuarantineDrop: protocol.AssistantMemoryForgetResult{},
	protocol.MethodAssistantMemoryQuarantineKeep: protocol.AssistantMemoryEntryResult{},
	protocol.MethodAssistantMemoryRead:           protocol.AssistantMemoryReadResult{},
	protocol.MethodAssistantMemoryReview:         protocol.AssistantMemoryEntryResult{},
	protocol.MethodAssistantMemorySearch:         protocol.AssistantMemorySearchResult{},
	protocol.MethodAssistantMemoryShare:          protocol.AssistantMemoryEntryResult{},
	protocol.MethodAssistantMemoryUndo:           protocol.AssistantMemoryEntryResult{},
	protocol.MethodAssistantLevelGet:             protocol.AssistantLevelGetResult{},
	protocol.MethodAssistantLevelSet:             protocol.AssistantLevelSetResult{},
	protocol.MethodAssistantSetupGet:             protocol.SetupForm{},
	protocol.MethodAssistantSetupSave:            protocol.SetupSaveResult{},
	protocol.MethodDelegateScopePause:            protocol.DelegateScopePauseResult{},
	protocol.MethodDelegateScopeResume:           protocol.DelegateResumeResult{},
	protocol.MethodDailyAdminCard:                protocol.DailyCard{},
	protocol.MethodDailyCheckoutChange:           protocol.DailyCheckoutResult{},
	protocol.MethodDailyEnvironment:              protocol.DailyEnvironmentResult{},
	protocol.MethodDailyEnvironmentCard:          protocol.DailyEnvironmentCardResult{},
	protocol.MethodDailyKnowledgeCard:            protocol.DailyKnowledgeCardResult{},
	protocol.MethodDailyKnowledgePropose:         protocol.KnowledgeItemResult{},
	protocol.MethodDailyKnowledgeRead:            protocol.DailyKnowledgeReadResult{},
	protocol.MethodDailyRoomMessage:              protocol.DailyRoomMessageResult{},
	protocol.MethodDailyDrive:                    protocol.DailyDriveResult{},
	protocol.MethodDailyDriveCard:                protocol.DailyDriveCardResult{},
	protocol.MethodMemoryExportFolder:            protocol.MemoryExportResult{},
	protocol.MethodMemoryPush:                    protocol.MemoryPushResult{},
}

// sweepSkipUnits name the sshd test that calls each other method in
// sweepSkips as every outsider.
var sweepSkipUnits = map[string]string{
	protocol.MethodRunPRCreate:       "TestCarriedRepoResultsReachNoOutsider",
	protocol.MethodRunPRMerge:        "TestCarriedRepoResultsReachNoOutsider",
	protocol.MethodDailyCheckoutCard: "TestCarriedCheckoutRefusesOutsideAgents",
}

// sweepPersonReads are the methods whose answer about a session is the
// same for every person who reaches it, called with the owner's member_id:
// where the owner reads the canary in one, every person does.
var sweepPersonReads = map[string]bool{
	protocol.MethodRunGet: true, protocol.MethodRunChildren: true, protocol.MethodRunReportGet: true,
	protocol.MethodCoordMessagesList: true, protocol.MethodRunEvidenceList: true, protocol.MethodRunEvidenceGet: true,
	protocol.MethodRunEvidenceTranscript: true, protocol.MethodTerminalHistory: true, protocol.MethodRunACPHistory: true,
	protocol.MethodRunACPItem: true, protocol.MethodWorkspaceTimeline: true, protocol.MethodChangesList: true,
	protocol.MethodSystemResourceMap: true,
}

// sweepWrites are the methods whose call can change the planted sessions'
// state or text, by what they do to them. Each reader calls them after every
// reader has called the rest, so no reader's read follows another's write.
var sweepWrites = map[string]string{
	protocol.MethodRunSizeRequest: "lifecycle",
	protocol.MethodRunKill:        "lifecycle", protocol.MethodRunRelease: "lifecycle", protocol.MethodRunClose: "lifecycle",
	protocol.MethodRunParksDiscard: "lifecycle", protocol.MethodRunParksRetry: "lifecycle",
	protocol.MethodRunArchive: "lifecycle", protocol.MethodRunReview: "lifecycle", protocol.MethodRunPause: "lifecycle",
	protocol.MethodRunResume: "lifecycle", protocol.MethodRunWake: "lifecycle", protocol.MethodRunRelaunch: "lifecycle",
	protocol.MethodRunStartElsewhere: "lifecycle",
	protocol.MethodRunInterrupt:      "lifecycle", protocol.MethodRunACPCancel: "lifecycle", protocol.MethodRunWaitCancel: "lifecycle",
	protocol.MethodRunModeSwitch: "lifecycle", protocol.MethodRunHarnessSwitch: "lifecycle", protocol.MethodRunUnwind: "lifecycle",
	protocol.MethodRunSubscriptionSwitch: "lifecycle",
	protocol.MethodRunOptionSet:          "lifecycle", protocol.MethodRunACPSetOption: "lifecycle",
	protocol.MethodQuestionAnswer: "answers", protocol.MethodQuestionDismiss: "answers", protocol.MethodRunInputAnswer: "answers",
	protocol.MethodRunInputRespond: "answers", protocol.MethodRunRoomDecide: "answers", protocol.MethodRunRoomResolve: "answers",
	protocol.MethodRunRoomTakeBack: "answers", protocol.MethodAssistantConfirm: "answers",
	protocol.MethodRunInject: "mails", protocol.MethodRunRoomPost: "mails", protocol.MethodQuestionPicturesRequest: "mails",
	protocol.MethodCarryLift: "carry", protocol.MethodCarryLiftUndo: "carry", protocol.MethodAssistantCarrySet: "carry",
	protocol.MethodAssistantCarryAdopt: "carry", protocol.MethodRunAutoAllowSet: "settings",
	protocol.MethodFilesWrite: "files", protocol.MethodFilesUpload: "files", protocol.MethodFilesRemove: "files",
	protocol.MethodFilesRename: "files", protocol.MethodRunGitCommit: "files", protocol.MethodTerminalImage: "files",
	protocol.MethodRunGitPush: "branches", protocol.MethodRunPull: "branches", protocol.MethodRunRepublish: "branches",
	protocol.MethodRunRestoreBranch: "branches", protocol.MethodMemoryAdd: "knowledge", protocol.MethodKnowledgeWrite: "knowledge", protocol.MethodKnowledgePropose: "knowledge",
}

// sweepCheckout are the methods that read or write a session's checkout,
// which every agent outside its tree is refused.
var sweepCheckout = map[string]bool{
	protocol.MethodRunGitStatus: true, protocol.MethodRunGitDiff: true, protocol.MethodRunGitLog: true,
	protocol.MethodRunGitCommit: true, protocol.MethodRunGitPush: true, protocol.MethodFilesTree: true,
	protocol.MethodFilesRead: true, protocol.MethodFilesDownload: true, protocol.MethodFilesFind: true,
	protocol.MethodFilesSearch: true, protocol.MethodFilesDiff: true, protocol.MethodRunPatch: true,
	protocol.MethodRunEvidencePatch: true, protocol.MethodRunPull: true, protocol.MethodRunRepublish: true,
	protocol.MethodRunOverlaps: true, protocol.MethodRunParks: true, protocol.MethodRunParksDiscard: true,
	protocol.MethodRunParksRetry: true,
}

// sweepDigestStatus is a planted session's status as the digest reads it.
const sweepDigestStatus = `CASE WHEN r.status = 'needs-attention' AND r.reason = 'agent reported success' THEN 'running' ELSE r.status END`

// sweepDigestQuery is one line per planted session of what the sweep's
// checks read: its title, status, task and carry, and what it holds. A
// session the server parked for its own success report, as it does a
// while after the report, reads as still running. Its mail leaves out the
// notice the server sends on its own clock to a parent whose subsession
// stopped for over a minute (idempotency key child-stopped:).
const sweepDigestQuery = `SELECT COALESCE(group_concat(line, char(10)), '') FROM (SELECT r.id ||
	' title=' || r.title || ' status=' || ` + sweepDigestStatus + ` || ' task=' || r.task || ' archived=' || (r.archived_at IS NOT NULL) ||
	' carried=' || COALESCE((SELECT group_concat(state) FROM (SELECT state FROM carried_trees WHERE root_run_id = r.id ORDER BY member_id)), '') ||
	' reports=' || (SELECT COUNT(*) FROM coord_reports WHERE run_id = r.id AND superseded_at IS NULL) ||
	' state_reports=' || (SELECT COUNT(*) FROM coord_state_reports WHERE run_id = r.id) ||
	' messages=' || (SELECT COUNT(*) FROM run_messages WHERE (from_run = r.id OR to_run = r.id) AND idempotency_key NOT LIKE 'child-stopped:%') ||
	' questions=' || COALESCE((SELECT group_concat(state) FROM (SELECT state FROM questions WHERE run_id = r.id ORDER BY id)), '') ||
	' room=' || COALESCE((SELECT group_concat(state) FROM (SELECT state || ':' || resolution AS state FROM room_messages WHERE run_id = r.id ORDER BY id)), '') ||
	' requests=' || COALESCE((SELECT group_concat(state) FROM (SELECT state FROM carry_requests WHERE run_id = r.id ORDER BY id)), '')
	AS line FROM runs r WHERE r.id IN (?, ?, ?, ?, ?) ORDER BY r.id)`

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

// TestCarriedTextSweep plants one canary word in everything a carried
// session writes, and every copy of it: its agent's title, the task and
// purpose it gives a subsession, that subsession's report and its evidence
// packet, questions to its owner with their options' labels, one of which
// took its default, a subsession's notice and provisional report, its
// request to start with the error of a start allowed before, mail to
// sessions outside its tree, the branch name its
// agent gave and its diff's paths and head subject in their events, and
// its transcripts: its agent's activity detail, its ACP history, its terminal
// output and the evidence transcript that copies it. It then calls every
// method of the control channel's registry, and reads the event stream
// with its history, as each outsider twice. As a person (a member who is
// not the tree's owner, a workspace admin who is not, and a member who
// controls the session) the line is nowhere, and the canary is in every
// read of sweepPersonReads where the owner reads it, in a search and in
// the controller's push. As an agent (another member's Assistant, a
// workspace admin's Assistant, another member's connector and the
// Assistant of a member the owner shares her account with, and over the
// tool socket another member's session and the owner's session outside
// the tree) the canary is nowhere. No outsider reaches the sandbox with a
// dev.* method, and no agent among them reaches the checkout with a
// method of sweepCheckout. Both hold while carried and
// after the owner takes the tree over. The owner and a session of the
// tree still read it. The root also holds a wait, a note in its room and
// its owner's watch, which the methods that act on them name.
func TestCarriedTextSweep(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	t.Setenv("CLOUDFIELD_FAKE_AGENT", "fake-agent {task}")
	e := &coordEnv{rt: newE2ERuntime(), image: "e2e/fake", tune: func(c *Config) {
		c.AssistantCarryAnswers, c.AssistantMemory, c.AssistantScreens, c.AwakeSettings = true, true, true, true
		c.ResourceMap = true
	}}
	srv := e.seed(ctx, t, false)
	release := make(chan struct{})
	defer close(release)

	const (
		rootTask    = "carried root task typed by a person"
		otherTask   = "an ordinary session outside the tree"
		cyTask      = "another member's session"
		resumedTask = "a carried session released and resumed"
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
		mail        = "quokkamail for a teammate"
	)
	transcript := sweepCanary
	for _, task := range []string{rootTask, otherTask, cyTask, child2Task, resumedTask} {
		e.e2e(t).script(task, func(*e2eContainer) { <-release })
	}
	e.e2e(t).script(childTask, func(c *e2eContainer) {
		c.output(transcript + "terminal output\r\n")
		<-release
	})

	keys := map[domain.MemberID]ssh.Signer{}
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
		keys[m.ID] = key
		return m
	}
	cy, di, eve := member("Cy", domain.RoleCollaborator), member("Di", domain.RoleCollaborator), member("Eve", domain.RoleCollaborator)
	if err := srv.srv.db.SetWorkspaceQuestions(ctx, e.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	// Quiet hours keep the blocking question in the controller's digest for inspection.
	quiet := time.Now().UTC()
	if err := srv.srv.db.PutNotifyPrefs(ctx, di.ID, store.NotifyPrefs{Push: true, Level: protocol.NotifyBlockers,
		QuietStart: quiet.Add(-time.Hour).Format("15:04"), QuietEnd: quiet.Add(time.Hour).Format("15:04"), QuietTZ: "UTC"}); err != nil {
		t.Fatal(err)
	}
	ada, _ := srv.control(t, e.ada.key)
	enabled := true
	if err := ada.Call(protocol.MethodChildSettings, protocol.ChildSettingsParams{Enabled: &enabled}, &protocol.ChildSettings{}); err != nil {
		t.Fatalf("child.settings: %v", err)
	}

	cyCtrl, _ := srv.control(t, keys[cy.ID])
	root := e.launch(t, ada, rootTask, "fake")
	other := e.launch(t, ada, otherTask, "fake")
	cySession := e.launch(t, cyCtrl, cyTask, "fake")
	resumed := e.launch(t, ada, resumedTask, "fake")
	rootSocket := waitCoordSocket(t, e.coordDir(root.ID))
	otherSocket := waitCoordSocket(t, e.coordDir(other.ID))
	cySocket := waitCoordSocket(t, e.coordDir(cySession.ID))
	if _, err := srv.srv.db.AdoptCarriedTrees(ctx, e.ada.id, []domain.RunID{domain.RunID(root.ID), domain.RunID(resumed.ID)}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the root's tree: %v", err)
	}
	if err := srv.srv.db.SetRunTitle(ctx, domain.RunID(root.ID), agentTitle); err != nil {
		t.Fatalf("title the root: %v", err)
	}
	// The root's agent reports one conversation, then another: the
	// timeline names both. A carry decision's note names its branch.
	for _, conversation := range []string{transcript + "conv1", transcript + "conv2"} {
		if err := srv.srv.sched.ReportAgentState(ctx, domain.RunID(root.ID), agentstatus.Report{State: agentstatus.Working, SessionID: conversation}); err != nil {
			t.Fatalf("the root's agent reports conversation %s: %v", conversation, err)
		}
	}
	if err := srv.srv.sched.CarrySessions().Note(ctx, domain.RunID(root.ID), e.ada.id, "Ada allowed the force push of cloudfield/"+transcript+"forced (o1..n1).", true); err != nil {
		t.Fatalf("note a carry decision on the root: %v", err)
	}
	// A released carried session resumed in a new sandbox: the line about
	// it names the branch its agent named.
	if err := srv.srv.db.SetRunBranch(ctx, domain.RunID(resumed.ID), "cloudfield/"+transcript+"resumed", domain.BranchByAgent); err != nil {
		t.Fatalf("name the carried session's branch: %v", err)
	}
	if err := ada.Call(protocol.MethodRunRelease, protocol.RunReleaseParams{RunID: resumed.ID}, nil); err != nil {
		t.Fatalf("release the carried session: %v", err)
	}
	waitFor(t, time.Minute, "the released session's sandbox gone", func() bool {
		return srv.srv.sched.Sandbox(domain.RunID(resumed.ID)).State == protocol.SandboxNone
	})
	if err := ada.Call(protocol.MethodRunResume, protocol.RunResumeParams{RunID: resumed.ID}, nil); err != nil {
		t.Fatalf("resume the carried session: %v", err)
	}
	waitFor(t, time.Minute, "the resumed session's new sandbox", func() bool {
		return srv.srv.sched.Sandbox(domain.RunID(resumed.ID)).State == protocol.SandboxAwake
	})
	lease, _, err := srv.srv.control.Acquire(root.ID, string(di.ID), "di-tab", false)
	if err != nil {
		t.Fatalf("Di takes control of the root: %v", err)
	}
	call := func(socket, method string, params, out any) {
		t.Helper()
		if callErr := coordtransport.Call(ctx, socket, method, params, out); callErr != nil {
			t.Fatalf("%s: %v", method, callErr)
		}
	}

	var child, child2 protocol.ChildReceipt
	call(rootSocket, protocol.MethodChildStart, protocol.ChildStartParams{Harness: "fake", Purpose: purpose, Task: childTask, IdempotencyKey: "sweep-child"}, &child)
	call(rootSocket, protocol.MethodChildStart, protocol.ChildStartParams{Harness: "fake", Purpose: purpose, Task: child2Task, IdempotencyKey: "sweep-child2"}, &child2)
	for _, id := range []string{child.RunID, child2.RunID} {
		waitRun(t, ada, id, func(r protocol.Run) bool { return r.Status == string(domain.RunRunning) })
	}
	if err = srv.srv.db.SetRunBranch(ctx, domain.RunID(child.RunID), "cloudfield/"+transcript+"childbranch", domain.BranchByAgent); err != nil {
		t.Fatalf("name the subsession's branch: %v", err)
	}
	// The second subsession's base is a branch the root's agent named.
	based, err := srv.srv.db.GetRun(ctx, domain.RunID(child2.RunID))
	if err != nil || based.BaseSource != domain.BaseFromRun {
		t.Fatalf("the second subsession %+v, %v; want its base from its parent", based, err)
	}
	based.BaseBranch = "cloudfield/" + transcript + "base"
	if err = srv.srv.db.UpdateRun(ctx, based); err != nil {
		t.Fatalf("plant the second subsession's base: %v", err)
	}
	// Its pull request targets that base, and the first subsession has a
	// commit no branch holds, which its close check names with its branch.
	if err = srv.srv.db.RecordRunPullRequest(ctx, &store.RunPullRequest{RunID: domain.RunID(child2.RunID), Repository: "acme/app", Number: 8,
		URL: "https://github.com/acme/app/pull/8", State: "open", Title: "the second subsession's pull request", HeadBranch: based.Branch,
		BaseBranch: based.BaseBranch, ObservedAt: time.Now()}); err != nil {
		t.Fatalf("record the second subsession's pull request: %v", err)
	}
	if err = srv.srv.db.UpdateRunCommit(ctx, domain.RunID(child.RunID), "feedface", time.Now()); err != nil {
		t.Fatalf("plant the first subsession's commit: %v", err)
	}
	// A carried session that is gone leaves the task and purpose it gave
	// its subsession its own text.
	gone := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.ada.id, Task: "a session deleted later", Harness: "fake", Mode: domain.LaunchTUI,
		Status: domain.RunCompleted}
	if err = srv.srv.db.CreateRun(ctx, gone); err != nil {
		t.Fatal(err)
	}
	if err = srv.srv.db.RecordCarrySandbox(ctx, store.CarrySandbox{RunID: gone.ID, Sandbox: "sb-gone", Confined: true, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	orphan, _, err := srv.srv.db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: gone.ID, RootRunID: gone.ID, TreeKey: string(gone.ID),
		WorkspaceID: e.ws.ID, OwnerID: e.ada.id, AccountID: e.ada.id, Harness: "fake", Mode: domain.LaunchTUI, Purpose: transcript + "orphanpurpose",
		Task: transcript + "orphantask", IdempotencyKey: "sweep-orphan", RequestHash: "sweep-orphan"})
	if err != nil {
		t.Fatal(err)
	}
	if err = srv.srv.db.SetChildState(ctx, orphan.RunID, domain.ChildStarted, "", domain.ChildQueued); err != nil {
		t.Fatal(err)
	}
	if err = srv.srv.db.CreateRunWithID(ctx, &domain.Run{ID: orphan.RunID, WorkspaceID: e.ws.ID, MemberID: e.ada.id, Task: transcript + "orphantask",
		Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunCompleted}); err != nil {
		t.Fatal(err)
	}
	if err = srv.srv.db.DeleteRun(ctx, gone.ID); err != nil {
		t.Fatalf("delete the carried parent: %v", err)
	}
	childSocket := waitCoordSocket(t, e.coordDir(child.RunID))
	child2Socket := waitCoordSocket(t, e.coordDir(child2.RunID))
	// The report's evidence packet copies the terminal output it finds.
	for deadline := time.Now().Add(time.Minute); ; {
		var page protocol.TerminalHistoryResult
		callErr := ada.Call(protocol.MethodTerminalHistory, protocol.TerminalHistoryParams{RunID: child.RunID}, &page)
		if callErr == nil && slices.ContainsFunc(page.Lines, func(l protocol.TerminalHistoryLine) bool { return strings.Contains(l.Text, transcript+"terminal") }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the subsession's terminal output never reached its history: %v %+v", callErr, page)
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
	if provisionalReportErr := coordSvc.ProvisionalReport(ctx, domain.RunID(child2.RunID), time.Now().Add(-time.Minute), provisional); provisionalReportErr != nil {
		t.Fatalf("provisional report: %v", provisionalReportErr)
	}
	call(child2Socket, protocol.MethodCoordReport, protocol.CoordReportParams{Outcome: protocol.CoordOutcomeNeedsInput, Summary: notice,
		IdempotencyKey: "sweep-needs-input"}, &protocol.CoordReportResult{})
	// The root files its questions with a report: mail does not wake a
	// fake agent, so it cannot ask with to owner. The option ids, pick
	// and default it chooses name the canary too.
	var asked protocol.CoordReportResult
	call(rootSocket, protocol.MethodCoordReport, protocol.CoordReportParams{Outcome: protocol.CoordOutcomeWaiting, Summary: "quokkawaiting on its subsessions",
		Until: []string{"run:" + child2.RunID + ":finished"}, IdempotencyKey: "sweep-questions", Questions: []protocol.CoordQuestion{
			{Text: question, CoordQuestionChoice: protocol.CoordQuestionChoice{
				Options: []protocol.CoordQuestionOption{{ID: "quokkawait", Label: "quokkawait"}, {ID: "quokkago", Label: "quokkago"}},
				Pick:    "quokkago", Default: "quokkawait",
				DeadlineMinutes: protocol.CoordMaxQuestionDeadline, Urgency: protocol.QuestionUrgencyBlocking,
			}},
			// A question that took its default: its controller reads that
			// it went ahead on its default, its owner the default's label.
			{Text: "which release?", CoordQuestionChoice: protocol.CoordQuestionChoice{
				Options: []protocol.CoordQuestionOption{{ID: "quokkalater", Label: "quokkalater"}, {ID: "quokkanow", Label: "quokkanow"}},
				Default: "quokkalater", DeadlineMinutes: protocol.CoordMaxQuestionDeadline, Urgency: protocol.QuestionUrgencyFYI,
			}},
		}}, &asked)
	if len(asked.QuestionIDs) != 2 {
		t.Fatalf("the root's report filed questions %v, want two", asked.QuestionIDs)
	}
	askedID, defaultedID := asked.QuestionIDs[0], asked.QuestionIDs[1]
	// The controller's Assistant recommended the agent's option on it.
	if addPresentRequestErr := srv.srv.db.AddPresentRequest(ctx, &store.PresentRequest{MemberID: di.ID, WorkspaceID: string(e.ws.ID), Kind: "recommend",
		Key: "sweep-recommend", Subject: "{}", Body: fmt.Sprintf(`{"question":%q,"version":1,"option":"quokkago"}`, askedID),
		State: "shown", Origin: "conversation", ContextLevel: "own", QuestionID: askedID, CreatedAt: time.Now()}); addPresentRequestErr != nil {
		t.Fatalf("record the controller's recommend: %v", addPresentRequestErr)
	}
	for _, to := range []string{cySession.ID, other.ID} {
		call(rootSocket, protocol.MethodCoordSend, protocol.CoordSendParams{ToRunID: to, Body: mail, IdempotencyKey: "sweep-mail-" + to}, &protocol.CoordSendResult{})
	}
	if _, _, closeQuestionErr := srv.srv.db.CloseQuestion(ctx, store.QuestionClose{ID: defaultedID, To: protocol.QuestionDefaulted, Answer: "quokkalater",
		Kind: protocol.AnswerKindDefault, OptionID: "quokkalater", At: time.Now()}); closeQuestionErr != nil {
		t.Fatalf("take the question's default: %v", closeQuestionErr)
	}
	rootRun, err := srv.srv.db.GetRun(ctx, domain.RunID(root.ID))
	if err != nil {
		t.Fatal(err)
	}
	// A start its owner allowed failed, with an error that names what the
	// session wrote; the next request to start shows it.
	allowed := &store.CarryRequest{RunID: rootRun.ID, WorkspaceID: rootRun.WorkspaceID, Kind: "unconfined_start",
		Result: string(reason.Machine), CreatedAt: time.Now().Add(-time.Minute)}
	if err = srv.srv.db.CreateCarryRequest(ctx, allowed); err != nil {
		t.Fatal(err)
	}
	if err = srv.srv.db.DecideCarryRequest(ctx, allowed.ID, "allowed", e.ada.id, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = srv.srv.db.ConsumeCarryStart(ctx, rootRun.ID, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err = srv.srv.carry.FailStart(ctx, rootRun.ID, fmt.Errorf("reset %sstart", transcript)); err != nil {
		t.Fatal(err)
	}
	request, err := srv.srv.carry.RequestStart(ctx, *rootRun, reason.Machine)
	if err != nil {
		t.Fatalf("raise a request to start: %v", err)
	}
	if raised, getCarryRequestErr := srv.srv.db.GetCarryRequest(ctx, request); getCarryRequestErr != nil || raised.Failed != "reset "+transcript+"start" {
		t.Fatalf("the request to start %+v, %v; want it to carry the failed start's error", raised, getCarryRequestErr)
	}
	// A sudo request lists for every workspace admin, its title the
	// agent's command.
	sudoCtx, endSudo := context.WithCancel(ctx)
	defer endSudo()
	go func() {
		_, _ = srv.srv.sched.Sudo(sudoCtx, domain.RunID(root.ID), time.Now(), protocol.RunSudoParams{Argv: []string{"echo", transcript + "sudo"}, Dir: "/work"}, nil, io.Discard, io.Discard)
	}()
	waitFor(t, 10*time.Second, "the root's sudo request", func() bool {
		return slices.ContainsFunc(srv.srv.sched.PendingInputs(domain.RunID(root.ID)), func(in domain.RunInputRequest) bool {
			return in.SessionID == domain.SudoSessionID
		})
	})
	// The root's agent names a request of its own with the ids it chooses,
	// one shaped as a sudo request's.
	agentRequest := domain.RunInputUpdate{Operation: "open", ID: domain.SudoRequestPrefix + transcript + "request",
		SessionID: transcript + "session", Kind: "permission"}
	call(rootSocket, protocol.MethodRunReport, protocol.RunReportParams{InputUpdates: []domain.RunInputUpdate{agentRequest}}, nil)
	waitFor(t, 10*time.Second, "the root's agent's request", func() bool {
		return slices.ContainsFunc(srv.srv.sched.PendingInputs(domain.RunID(root.ID)), func(in domain.RunInputRequest) bool {
			return in.ID == agentRequest.ID
		})
	})
	// Its agent events name a tool use, a tool and its harness session with
	// what the session could choose.
	for _, activity := range []events.AgentEventPayload{
		{Kind: events.AgentToolCall, Tool: "mcp__" + transcript + "__lookup", ToolUseID: transcript + "tool", Detail: transcript + "detail ls"},
		{Kind: events.AgentToolResult, ToolUseID: transcript + "tool"},
		{Kind: events.AgentSession, HarnessSessionID: transcript + "harness"},
	} {
		if _, err = srv.srv.Bus().Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: domain.RunID(root.ID), Payload: activity}); err != nil {
			t.Fatalf("publish the root's agent activity: %v", err)
		}
	}
	// Its harness reports a model and an effort the session chose.
	if err = srv.srv.db.SetRunModel(ctx, domain.RunID(root.ID), transcript+"model"); err != nil {
		t.Fatalf("set the root's model: %v", err)
	}
	if err = srv.srv.db.SetRunEffort(ctx, domain.RunID(root.ID), transcript+"effort"); err != nil {
		t.Fatalf("set the root's effort: %v", err)
	}
	// Its checkout switches to a branch its agent named.
	if err = srv.srv.db.RecordWorkingBranch(ctx, domain.RunID(root.ID), "", transcript+"switch"); err != nil {
		t.Fatalf("record the root's working branch: %v", err)
	}
	for _, setting := range []events.Payload{events.RunModelPayload{Model: transcript + "model"}, events.RunEffortPayload{Effort: transcript + "effort"},
		events.RunDiffPayload{WorkingBranch: transcript + "switch"}} {
		if _, err = srv.srv.Bus().Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: domain.RunID(root.ID), Payload: setting}); err != nil {
			t.Fatalf("publish the root's setting: %v", err)
		}
	}
	if _, err = srv.srv.Bus().Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: domain.RunID(root.ID),
		Payload: events.RunStatusPayload{From: domain.RunRunning, To: domain.RunRunning, Activity: domain.ActivityWaiting,
			Wait: &domain.RunWait{Kind: domain.WaitFault, Detail: "pr:acme/" + transcript + "wait#7 errored", Error: transcript + "waiterror"}}}); err != nil {
		t.Fatalf("publish the root's wait: %v", err)
	}
	// The egress proxy and the carry endpoint note the hosts and branches
	// the agent chose.
	for _, note := range []string{"cloudfield: egress to " + transcript + "egress.example denied",
		"cloudfield: " + root.ID + " pushed cloudfield/" + transcript + "endpoint through Cloudfield"} {
		if _, err = srv.srv.Bus().Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: domain.RunID(root.ID),
			Payload: events.TimelinePayload{Kind: events.TimelineNote, Message: note, AgentNamed: true}}); err != nil {
			t.Fatalf("publish the root's note %q: %v", note, err)
		}
	}
	// The reset of its checkout after a confined sandbox notes the paths
	// it moved, and a failed one names a path in the status reason.
	if _, err = srv.srv.Bus().Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: domain.RunID(root.ID),
		Payload: events.TimelinePayload{Kind: events.TimelineNote, AgentNamed: true,
			Message: "Agent settings file '.claude/" + transcript + "resetnote', new or changed since the base commit, was moved to '.git/cloudfield-set-aside-1/1'. " +
				"Repository '" + transcript + "resetrepo/.git' was moved to '.git/cloudfield-set-aside-1/2'; mv -- '.git/cloudfield-set-aside-1/2' '" + transcript + "resetrepo/.git' puts it back."}}); err != nil {
		t.Fatalf("publish the root's reset note: %v", err)
	}
	if _, err = srv.srv.Bus().Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: domain.RunID(root.ID),
		Payload: events.RunStatusPayload{From: domain.RunRunning, To: domain.RunRunning, Activity: domain.ActivityWaiting,
			Reason: domain.SandboxNotStartedReasonPrefix + "gitengine: " + domain.ResetFailed + " of session " + root.ID + ": compare '" + transcript + "resetfail' with its base commit: permission denied"}}); err != nil {
		t.Fatalf("publish the root's failed reset: %v", err)
	}
	for _, p := range []events.Payload{
		events.GitBranchRenamedPayload{From: "cloudfield/walrus-draft", To: "cloudfield/quokkabranch"},
		events.GitBranchPayload{WorkspaceID: e.ws.ID, Branch: "cloudfield/quokkabranch", Commit: "abc123", Previous: "abc122"},
		events.RunDiffPayload{Files: []events.FileDiffStat{{Path: "quokkapath/login.go", Additions: 1}}, Head: "abc123",
			HeadSubject: "quokkasubject", NotCurrent: &events.DiffNotCurrent{Error: "git: quokkapath/login.go", Reported: "quokkareported"}},
	} {
		if _, err = srv.srv.Bus().Publish(ctx, events.Event{WorkspaceID: e.ws.ID, RunID: domain.RunID(root.ID), Payload: p}); err != nil {
			t.Fatalf("publish the root's %s: %v", p.EventType(), err)
		}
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
	waits, err := srv.srv.db.RunWaitConditions(ctx, domain.RunID(root.ID))
	if err != nil || len(waits) == 0 {
		t.Fatalf("the root's wait: %v %+v", err, waits)
	}
	// Another member's session waits on the checks of a pull request the
	// root recorded, whose names come from workflow files the root can
	// write.
	if err = srv.srv.db.RecordRunPullRequest(ctx, &store.RunPullRequest{RunID: domain.RunID(root.ID), Repository: "acme/app", Number: 7,
		URL: "https://github.com/acme/app/pull/7", State: "open", Title: "the root's pull request", HeadBranch: "cloudfield/sweep-pr", BaseBranch: "main",
		ObservedAt: time.Now()}); err != nil {
		t.Fatalf("record the root's pull request: %v", err)
	}
	call(cySocket, protocol.MethodCoordReport, protocol.CoordReportParams{Outcome: protocol.CoordOutcomeWaiting, Summary: "waiting on the checks",
		Until: []string{"pr:acme/app#7:checks"}, IdempotencyKey: "sweep-pr-wait"}, &protocol.CoordReportResult{})
	prWaits, err := srv.srv.db.RunWaitConditions(ctx, domain.RunID(cySession.ID))
	if err != nil || len(prWaits) != 1 {
		t.Fatalf("the wait on the root's pull request: %v %+v", err, prWaits)
	}
	// The wait resolves on the planted check names, so no read of the pull
	// request writes over them, and the server wakes the session with them.
	resolved := time.Now()
	prWaits[0].Detail, prWaits[0].WaitState, prWaits[0].Outcome = transcript+"check failed", protocol.WaitResolved, "failed"
	prWaits[0].ResolvedAt, prWaits[0].DeliveryNextAt = &resolved, &resolved
	if err = srv.srv.db.CommitRunWait(ctx, prWaits[0], nil); err != nil {
		t.Fatalf("plant the checks of the root's pull request: %v", err)
	}
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		if _, wakeErr := srv.srv.db.GetRunMessageByIdempotency(ctx, domain.RunID(cySession.ID), "wait:"+prWaits[0].ID+":failed"); wakeErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no wake for the wait on the root's pull request")
		}
	}
	var note protocol.RunRoomPostResult
	if err = ada.Call(protocol.MethodRunRoomPost, protocol.RunRoomPostParams{WorkspaceID: string(e.ws.ID), RunID: root.ID,
		Kind: protocol.RoomMessageComment, Body: "a person's note on the root", IdempotencyKey: "sweep-note"}, &note); err != nil {
		t.Fatalf("the owner's note in the root's room: %v", err)
	}
	var watched protocol.WatchResult
	if err = ada.Call(protocol.MethodWatchCreate, protocol.WatchCreateParams{Target: protocol.WatchTarget{Kind: protocol.WatchTargetRun, RunID: root.ID}},
		&watched); err != nil {
		t.Fatalf("the owner's watch on the root: %v", err)
	}

	// A method every call of which a person makes is refused for its
	// params was never reached: its row in sweepParams needs fixing.
	badParams, handled := map[string]string{}, map[string]bool{}
	// read calls method as client and returns what it reads, with whether
	// the call was refused.
	read := func(client *sshd.Local, person bool, method string, params any) (string, bool) {
		t.Helper()
		raw, marshalErr := json.Marshal(params)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		callCtx, callCancel := context.WithTimeout(ctx, 2*time.Second)
		defer callCancel()
		res, perr := client.Call(callCtx, method, raw)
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
		switch {
		case !person:
		case perr == nil || perr.Code != protocol.CodeInvalidParams:
			handled[method] = true
		case !handled[method]:
			badParams[method] = perr.Message
		}
		return out, perr != nil
	}
	local := func(m domain.MemberID, method string, params any) string {
		t.Helper()
		out, _ := read(srv.srv.ssh.Local(m), true, method, params)
		return out
	}
	drainAs := func(client *sshd.Local) string {
		t.Helper()
		drainCtx, drainCancel := context.WithTimeout(ctx, 5*time.Second)
		defer drainCancel()
		stream, eventsErr := client.Events(drainCtx, protocol.SubscribeRequest{WorkspaceID: string(e.ws.ID), Replay: true})
		if eventsErr != nil {
			t.Fatalf("events: %v", eventsErr)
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
	drain := func(m domain.MemberID) string { return drainAs(srv.srv.ssh.Local(m)) }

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
	for where, read := range map[string][2]string{
		"run.children":                            {owner["run.children"], "childbranch"},
		"run.get of the second subsession":        {local(e.ada.id, protocol.MethodRunGet, protocol.RunIDParams{RunID: child2.RunID}), "base"},
		"run.close_check of the first subsession": {local(e.ada.id, protocol.MethodRunCloseCheck, map[string]any{"run_ids": []string{child.RunID}}), "childbranch"},
		"run.get of a gone session's subsession":  {local(e.ada.id, protocol.MethodRunGet, protocol.RunIDParams{RunID: string(orphan.RunID)}), "orphanpurpose"},
	} {
		if !strings.Contains(read[0], transcript+read[1]) {
			t.Errorf("the owner does not read %q in %s: %s", transcript+read[1], where, read[0])
		}
	}
	if history := local(e.ada.id, protocol.MethodQuestionHistory, protocol.QuestionHistoryParams{WorkspaceID: string(e.ws.ID)}); !strings.Contains(history, "quokkalater") {
		t.Errorf("the owner does not read the default's label in question.history: %s", history)
	}
	var controlled protocol.AttentionListResult
	if unmarshalErr := json.Unmarshal([]byte(local(di.ID, protocol.MethodAttentionList, protocol.AttentionListParams{})), &controlled); unmarshalErr != nil {
		t.Fatalf("the controller's attention.list: %v", unmarshalErr)
	}
	if !slices.ContainsFunc(controlled.Defaulted, func(it protocol.AttentionItem) bool {
		return it.Question != nil && it.Question.ID == defaultedID && strings.HasPrefix(it.Reason, "Went ahead on its default: ")
	}) {
		t.Errorf("the controller does not read that the question went ahead on its default: %+v", controlled.Defaulted)
	}
	if !slices.ContainsFunc(controlled.Items, func(it protocol.AttentionItem) bool { return it.Question != nil && it.Question.ID == askedID }) {
		t.Errorf("the controller does not list the question the sweep reads its labels in: %+v", controlled.Items)
	}
	for where, read := range map[string][2]string{
		"the event stream":    {owner["the event stream"], "detail"},
		"run.status":          {owner["the event stream"], "wait"},
		"an egress note":      {owner["the event stream"], "egress"},
		"an endpoint note":    {owner["the event stream"], "endpoint"},
		"a reset note":        {owner["the event stream"], "resetnote"},
		"a restore line":      {owner["the event stream"], "resetrepo"},
		"a failed reset":      {owner["the event stream"], "resetfail"},
		"a conversation note": {owner["the event stream"], "conv2"},
		"a carry decision":    {owner["the event stream"], "forced"},
		"a new sandbox line":  {owner["the event stream"], "resumed"},
		"terminal.history":    {local(e.ada.id, protocol.MethodTerminalHistory, protocol.RunIDParams{RunID: child.RunID}), "terminal"},
		"run.acp.history":     {local(e.ada.id, protocol.MethodRunACPHistory, protocol.RunACPHistoryParams{RunID: root.ID}), "acp"},
		"run.acp.item":        {local(e.ada.id, protocol.MethodRunACPItem, protocol.RunACPItemParams{RunID: root.ID, Seq: 1}), "acp"},
	} {
		if !strings.Contains(read[0], transcript+read[1]) {
			t.Errorf("the owner does not read %q in %s: %s", transcript+read[1], where, read[0])
		}
	}
	for q, run := range map[string]string{branchWord: child.RunID, "quokkatask": child.RunID, "quokkatitle": root.ID} {
		var found protocol.RunListResult
		if callErr := ada.Call(protocol.MethodRunList, protocol.RunListParams{WorkspaceID: string(e.ws.ID), Query: q, Any: true}, &found); callErr != nil {
			t.Fatalf("the owner's run.list by %q: %v", q, callErr)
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

	// The question goes to the controller, whose push, as written, waits
	// in their digest.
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
	if !slices.ContainsFunc(pushed, func(it *store.DigestItem) bool {
		return it.RunID == domain.RunID(root.ID) && strings.Contains(it.Title+"\n"+it.Body, "quokkaquestion")
	}) {
		t.Errorf("the controller's push does not read the question as the session wrote it: %+v", pushed)
	}

	var packet string
	var packets protocol.EvidencePacketListResult
	if json.Unmarshal([]byte(owner["run.evidence.list"]), &packets) == nil && len(packets.Packets) > 0 {
		packet = packets.Packets[0].ID
	}
	if got := local(e.ada.id, protocol.MethodRunEvidenceTranscript, protocol.RunEvidenceTranscriptParams{WorkspaceID: string(e.ws.ID),
		PacketID: packet}); !strings.Contains(got, transcript+"terminal") {
		t.Errorf("the owner does not read the transcript in run.evidence.transcript: %s", got)
	}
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
	for m := range sweepPersonReads {
		if !slices.Contains(registry, m) {
			t.Errorf("sweepPersonReads names %s, which the registry does not serve", m)
		}
	}
	for m := range sweepWrites {
		if _, ok := sweepParams[m]; !ok {
			t.Errorf("sweepWrites names %s, which sweepParams does not", m)
		}
	}
	// The second subsession is held for its owner, and its status reason
	// changes a second later: its hold time and its status time differ.
	held, err := srv.srv.db.HoldRunForOwner(ctx, domain.RunID(child2.RunID), domain.RunNeedsAttention,
		domain.SandboxNotStartedReasonPrefix+"held", domain.ActivityNeedsYou, nil, nil, string(reason.Machine))
	if err != nil || held.HeldSince == nil {
		t.Fatalf("hold the second subsession: %+v, %v", held, err)
	}
	heldAt := held.HeldSince.UTC().Format(time.RFC3339)
	time.Sleep(1100 * time.Millisecond)
	if _, err = srv.srv.db.UpdateRunStatus(ctx, domain.RunID(child2.RunID), domain.RunNeedsAttention,
		domain.SandboxNotStartedReasonPrefix+"still held", domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatalf("change the held subsession's reason: %v", err)
	}
	ownerReadsHold := func(pass string) {
		t.Helper()
		var got protocol.RunResult
		if callErr := ada.Call(protocol.MethodRunGet, protocol.RunIDParams{RunID: child2.RunID}, &got); callErr != nil ||
			got.Run.StatusChangedAt == nil || *got.Run.StatusChangedAt != heldAt {
			t.Fatalf("%s: the owner reads the held subsession's status time %v, %v; want its hold time %s", pass, got.Run.StatusChangedAt, callErr, heldAt)
		}
	}
	// heldTimeRead is whether a run.get or run.list reply gives the held
	// subsession its hold time.
	heldTimeRead := func(method, text string) bool {
		if method != protocol.MethodRunGet && method != protocol.MethodRunList {
			return false
		}
		var reply struct {
			Run  *protocol.Run  `json:"run"`
			Runs []protocol.Run `json:"runs"`
		}
		if json.Unmarshal([]byte(text), &reply) != nil {
			return false
		}
		if reply.Run != nil {
			reply.Runs = append(reply.Runs, *reply.Run)
		}
		return slices.ContainsFunc(reply.Runs, func(r protocol.Run) bool {
			return r.ID == child2.RunID && r.StatusChangedAt != nil && *r.StatusChangedAt == heldAt
		})
	}
	raw, err := sql.Open("sqlite", "file:"+url.PathEscape(StorePath(e.dataDir))+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	// Only the server's own park of a reported success reads as running:
	// a planted session that changes status for any other reason changes
	// the digest.
	for _, c := range []struct{ status, reason, want string }{
		{"needs-attention", domain.ReportedSuccessReason, "running"},
		{"needs-attention", domain.ReportedFailureReason, "needs-attention"},
		{"needs-attention", "agent asked a question", "needs-attention"},
		{"completed", domain.ReportedSuccessReason, "completed"},
		{"running", "", "running"},
	} {
		var got string
		if scanErr := raw.QueryRowContext(ctx, `SELECT `+sweepDigestStatus+` FROM (SELECT ? AS status, ? AS reason) r`, c.status, c.reason).Scan(&got); scanErr != nil || got != c.want {
			t.Fatalf("the digest reads status %q with reason %q as %q, %v; want %q", c.status, c.reason, got, scanErr, c.want)
		}
	}
	digest := func() string {
		t.Helper()
		var d string
		if scanErr := raw.QueryRowContext(ctx, sweepDigestQuery, root.ID, child.RunID, child2.RunID, other.ID, cySession.ID).Scan(&d); scanErr != nil {
			t.Fatalf("read the planted sessions: %v", scanErr)
		}
		return d
	}
	runs := []string{root.ID, child.RunID, child2.RunID}
	// planted are the ids of what the setup planted, for the methods that
	// act on it.
	onRoot := &protocol.AssistantViewContext{Version: 1, Route: protocol.AssistantViewEntry{Name: "run", WorkspaceID: string(e.ws.ID), RunID: root.ID}}
	planted := map[string]map[string]any{
		protocol.MethodRunRoomDecide:         {"message_id": note.Message.ID},
		protocol.MethodRunRoomResolve:        {"message_id": note.Message.ID},
		protocol.MethodRunRoomTakeBack:       {"message_id": note.Message.ID},
		protocol.MethodWatchGet:              {"watch_id": watched.Watch.ID},
		protocol.MethodWatchUpdate:           {"watch_id": watched.Watch.ID},
		protocol.MethodWatchDelete:           {"watch_id": watched.Watch.ID},
		protocol.MethodWatchCreate:           {"target": protocol.WatchTarget{Kind: protocol.WatchTargetRun, RunID: root.ID}},
		protocol.MethodRunWaitCancel:         {"wait_id": waits[0].ID},
		protocol.MethodRunCloseCheck:         {"run_ids": runs},
		protocol.MethodRunOverlaps:           {"peer_run_id": other.ID},
		protocol.MethodAssistantPrompt:       {"view_context": onRoot},
		protocol.MethodAssistantView:         {"view_context": onRoot},
		protocol.MethodCaptureImage:          {"evidence_packet_id": packet},
		protocol.MethodRunSubscriptionSwitch: {"account_member_id": string(e.ada.id)},
		protocol.MethodRunInputAnswer:        {"control_session_id": lease.SessionID, "control_generation": lease.Generation},
		protocol.MethodRunACPCancel:          {"control_session_id": lease.SessionID, "control_generation": lease.Generation},
		protocol.MethodRunUnwind:             {"control_session_id": lease.SessionID, "control_generation": lease.Generation},
		protocol.MethodRunACPSetOption:       {"control_session_id": lease.SessionID, "control_generation": lease.Generation},
		protocol.MethodMemberRulesAdd:        {"request_id": "", "scope": &protocol.MemberRuleScope{Workspace: string(e.ws.ID)}},
		protocol.MethodAssistantMemoryEdit:   {"until": "session_ended:" + root.ID},
	}
	paramsOf := func(method string, member domain.MemberID) []any {
		var out []any
		for _, run := range runs {
			values := map[string]any{
				"workspace_id": string(e.ws.ID), "run_id": run, "member_id": string(member), "query": "zebu",
				"words": "zebu", "packet_id": packet, "report_id": reported.ReportID, "question_id": askedID,
				"request_id": request, "answer_id": request, "any": true, "all": true, "limit": 50,
				"idempotency_key": "sweep-" + method,
			}
			maps.Copy(values, planted[method])
			params, named := fillSweepParams(sweepParams[method], values)
			out = append(out, params)
			if !named {
				break
			}
		}
		return out
	}
	// The owner's reads of sweepPersonReads, by method and session, which a
	// person reads too.
	ownerReads := map[string][]string{}
	for method := range sweepPersonReads {
		for _, params := range paramsOf(method, e.ada.id) {
			ownerReads[method] = append(ownerReads[method], local(e.ada.id, method, params))
		}
	}
	type sweepReader struct {
		name   string
		client *sshd.Local
		member domain.MemberID
		person bool
		events bool
	}
	readers := []sweepReader{
		{"another member", srv.srv.ssh.Local(cy.ID), cy.ID, true, true},
		{"a member who controls the session", srv.srv.ssh.Local(di.ID), di.ID, true, true},
		{"a workspace admin who is not the owner", srv.srv.ssh.Local(e.bo.id), e.bo.id, true, true},
		{"another member's Assistant", srv.srv.ssh.AssistantLocal(cy.ID), cy.ID, false, true},
		{"a workspace admin's Assistant", srv.srv.ssh.AssistantLocal(e.bo.id), e.bo.id, false, true},
		{"another member's connector", srv.srv.ssh.ConnectorLocal(sshd.ConnectorGrant{Member: cy.ID}, "con-sweep", "ChatGPT",
			[]string{sshd.ConnectorScopeRead, sshd.ConnectorScopeWrite, sshd.ConnectorScopeControl}), cy.ID, false, false},
		{"the Assistant of another collaborator", srv.srv.ssh.AssistantLocal(eve.ID), eve.ID, false, true},
	}
	var leaks []string
	agentLeak := func(pass, who, where, text string) {
		if strings.Contains(strings.ToLower(text), sweepCanary) {
			leaks = append(leaks, fmt.Sprintf("%s: %s reads it in %s: %.300s", pass, who, where, text))
		}
	}
	personRead := func(pass, who, where, text string) {
		if strings.Contains(text, "own sessions' agents can read what a carried session writes") {
			leaks = append(leaks, fmt.Sprintf("%s: %s, a person, reads the line in %s: %.300s", pass, who, where, text))
		}
	}
	// calls calls as r the methods of the registry the sweep does not skip:
	// with writes false those not in sweepWrites, each of which must leave
	// the planted sessions as it found them; with writes true those in it.
	calls := func(pass string, r sweepReader, writes bool) {
		t.Helper()
		for _, method := range registry {
			if _, skip := sweepSkips[method]; skip {
				continue
			}
			if _, write := sweepWrites[method]; write != writes {
				continue
			}
			if _, ok := sweepParams[method]; !ok {
				t.Errorf("method %s has no row in sweepParams or sweepSkips", method)
				continue
			}
			member := r.member
			if r.person && sweepPersonReads[method] {
				member = e.ada.id
			}
			for i, params := range paramsOf(method, member) {
				var before string
				if !writes {
					before = digest()
				}
				text, refused := read(r.client, r.person, method, params)
				if !writes && digest() != before {
					t.Fatalf("%s called by %s changed the planted sessions; list it in sweepWrites", method, r.name)
				}
				where := method + " on " + runs[i]
				if strings.HasPrefix(method, "dev.") && !refused {
					leaks = append(leaks, fmt.Sprintf("%s: %s reaches the sandbox with %s", pass, r.name, where))
				}
				if sweepCheckout[method] && !r.person && !refused {
					leaks = append(leaks, fmt.Sprintf("%s: %s reaches the checkout with %s", pass, r.name, where))
				}
				if !r.person {
					agentLeak(pass, r.name, where, text)
					if heldTimeRead(method, text) {
						leaks = append(leaks, fmt.Sprintf("%s: %s reads the held subsession's hold time in %s", pass, r.name, where))
					}
					continue
				}
				personRead(pass, r.name, where, text)
				if sweepPersonReads[method] && !refused && strings.Contains(ownerReads[method][i], sweepCanary) && !strings.Contains(text, sweepCanary) {
					leaks = append(leaks, fmt.Sprintf("%s: %s, a person, does not read in %s what the owner reads: %.300s", pass, r.name, where, text))
				}
			}
		}
	}
	sweep := func(pass string) {
		// What the planting and the last pass started settles before the
		// first read.
		for deadline, last := time.Now().Add(time.Minute), digest(); ; {
			time.Sleep(time.Second)
			now := digest()
			if now == last {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: the planted sessions keep changing: %s", pass, now)
			}
			last = now
		}
		for _, r := range readers {
			if r.events {
				stream := drainAs(r.client)
				if r.person {
					personRead(pass, r.name, "the event stream", stream)
					if !strings.Contains(stream, "quokkareport") {
						leaks = append(leaks, fmt.Sprintf("%s: %s, a person, does not read the report in the event stream", pass, r.name))
					}
				} else {
					agentLeak(pass, r.name, "the event stream", stream)
				}
			}
			calls(pass, r, false)
			// Search: the params above search by a word no session holds;
			// these search by the canary.
			for q, run := range map[string]string{branchWord: child.RunID, "quokkatask": child.RunID, "quokkatitle": root.ID} {
				var found protocol.RunListResult
				text, _ := read(r.client, r.person, protocol.MethodRunList, protocol.RunListParams{WorkspaceID: string(e.ws.ID), Query: q, Any: true})
				if unmarshalErr := json.Unmarshal([]byte(text), &found); unmarshalErr != nil {
					t.Fatalf("%s: run.list by %q: %s", r.name, q, text)
				}
				if finds := slices.ContainsFunc(found.Runs, func(f protocol.Run) bool { return f.ID == run }); finds != r.person {
					leaks = append(leaks, fmt.Sprintf("%s: %s finds %s by %q in run.list = %v, want %v", pass, r.name, run, q, finds, r.person))
				}
			}
			var found protocol.RunListResult
			text, _ := read(r.client, r.person, protocol.MethodRunList, protocol.RunListParams{WorkspaceID: string(e.ws.ID), Query: transcript + "orphantask", Any: true})
			if unmarshalErr := json.Unmarshal([]byte(text), &found); unmarshalErr != nil {
				t.Fatalf("%s: run.list by the gone session's task: %s", r.name, text)
			}
			if finds := slices.ContainsFunc(found.Runs, func(f protocol.Run) bool { return f.ID == string(orphan.RunID) }); finds != r.person {
				leaks = append(leaks, fmt.Sprintf("%s: %s finds the gone session's subsession by its task in run.list = %v, want %v", pass, r.name, finds, r.person))
			}
			if !r.person {
				for method, params := range map[string]any{protocol.MethodRunList: protocol.RunListParams{IDs: []string{string(orphan.RunID)}},
					protocol.MethodRunGet: protocol.RunIDParams{RunID: string(orphan.RunID)}} {
					text, _ := read(r.client, r.person, method, params)
					agentLeak(pass, r.name, method+" on a gone carried session's subsession", text)
				}
			}
			// Another member's session, which waits on the root's pull
			// request.
			if !r.person {
				for method, params := range map[string]any{protocol.MethodRunList: protocol.RunListParams{IDs: []string{cySession.ID}},
					protocol.MethodRunGet: protocol.RunIDParams{RunID: cySession.ID}} {
					text, _ := read(r.client, r.person, method, params)
					agentLeak(pass, r.name, method+" on another member's session", text)
				}
			}
		}
		// Sessions outside the tree, another member's and the owner's own,
		// read over their tool socket.
		for who, socket := range map[string]string{"another member's session": cySocket, "the owner's session outside the tree": otherSocket} {
			for _, m := range []struct {
				method string
				params any
				out    any
			}{
				{protocol.MethodCoordStatus, nil, &protocol.CoordStatusResult{}},
				{protocol.MethodCoordInbox, protocol.CoordInboxParams{}, &protocol.CoordInboxResult{}},
				{protocol.MethodMemoryBrief, nil, &protocol.MemoryBriefResult{}},
			} {
				call(socket, m.method, m.params, m.out)
				text, _ := json.Marshal(m.out)
				agentLeak(pass, who, m.method, string(text))
			}
		}
	}
	ownerReadsHold("carried")
	sweep("carried")

	if _, err = srv.srv.db.SetCarriedTree(ctx, store.CarryWrite{Member: e.ada.id, Run: domain.RunID(root.ID), To: store.CarriedTakenOver,
		Source: store.CarrySourcePerson, Device: "dev-test", Version: 1, At: time.Now()}); err != nil {
		t.Fatalf("take the tree over: %v", err)
	}
	sweep("taken over")
	ownerReadsHold("taken over")
	if planted, getErr := srv.srv.db.GetRunWait(ctx, prWaits[0].ID); getErr != nil || planted.Detail != transcript+"check failed" {
		t.Fatalf("the planted check names after both passes = %+v, %v; want them unchanged", planted, getErr)
	}
	// The writes run once, after every read of both passes. The ACP methods
	// among them act only on a session that runs its agent over ACP, which
	// the root does from here.
	if err = srv.srv.db.SetRunMode(ctx, domain.RunID(root.ID), rootRun.Mode, true); err != nil {
		t.Fatalf("run the root over ACP: %v", err)
	}
	for _, r := range readers {
		calls("taken over", r, true)
	}
	for method, why := range badParams {
		if !handled[method] {
			t.Errorf("%s refused every sweep call for its params (%s): fix its row in sweepParams", method, why)
		}
	}
	for _, l := range leaks {
		t.Error(l)
	}
}
