## test-norace-3: 14 failing entries
- cmd/aether
- cmd/aether TestUpdateWithNothingToInstallLinks
- internal/codexapp
- internal/codexapp TestLaunchAttachesTheTerminalToItsAppServer
- internal/coordcli
- internal/coordcli TestCLISkillForAnAgentNamedApartFromItsCommand
- internal/coordcli TestCLISkillForAntigravityReportsNoPackagedHooks
- internal/coordcli TestCLISkillForCursorReportsCursorHooks
- internal/coordcli TestSubagentStartFollowsCapabilities
- internal/devexec
- internal/devexec TestSupervisorReapsEscapedDescendants
- internal/runtime/vm
- internal/runtime/vm TestCreateRecordsWhatAContainerWouldReport
- internal/runtime/vm TestStartBootsTheVMInItsUnit

## test-norace-p4-1: 14 failing entries
- cmd/aether
- cmd/aether TestUpdateWithNothingToInstallLinks
- internal/codexapp
- internal/codexapp TestLaunchAttachesTheTerminalToItsAppServer
- internal/coordcli
- internal/coordcli TestCLISkillForAnAgentNamedApartFromItsCommand
- internal/coordcli TestCLISkillForAntigravityReportsNoPackagedHooks
- internal/coordcli TestCLISkillForCursorReportsCursorHooks
- internal/coordcli TestSubagentStartFollowsCapabilities
- internal/devexec
- internal/devexec TestSupervisorReapsEscapedDescendants
- internal/runtime/vm
- internal/runtime/vm TestCreateRecordsWhatAContainerWouldReport
- internal/runtime/vm TestStartBootsTheVMInItsUnit

## test-norace-p4-2: 14 failing entries
- cmd/aether
- cmd/aether TestUpdateWithNothingToInstallLinks
- internal/codexapp
- internal/codexapp TestLaunchAttachesTheTerminalToItsAppServer
- internal/coordcli
- internal/coordcli TestCLISkillForAnAgentNamedApartFromItsCommand
- internal/coordcli TestCLISkillForAntigravityReportsNoPackagedHooks
- internal/coordcli TestCLISkillForCursorReportsCursorHooks
- internal/coordcli TestSubagentStartFollowsCapabilities
- internal/devexec
- internal/devexec TestSupervisorReapsEscapedDescendants
- internal/runtime/vm
- internal/runtime/vm TestCreateRecordsWhatAContainerWouldReport
- internal/runtime/vm TestStartBootsTheVMInItsUnit

## test-norace-p8-1: 14 failing entries
- cmd/aether
- cmd/aether TestUpdateWithNothingToInstallLinks
- internal/codexapp
- internal/codexapp TestLaunchAttachesTheTerminalToItsAppServer
- internal/coordcli
- internal/coordcli TestCLISkillForAnAgentNamedApartFromItsCommand
- internal/coordcli TestCLISkillForAntigravityReportsNoPackagedHooks
- internal/coordcli TestCLISkillForCursorReportsCursorHooks
- internal/coordcli TestSubagentStartFollowsCapabilities
- internal/devexec
- internal/devexec TestSupervisorReapsEscapedDescendants
- internal/runtime/vm
- internal/runtime/vm TestCreateRecordsWhatAContainerWouldReport
- internal/runtime/vm TestStartBootsTheVMInItsUnit

## test-race-2: 16 failing entries
- cmd/aether
- cmd/aether TestUpdateWithNothingToInstallLinks
- internal/codexapp
- internal/codexapp TestLaunchAttachesTheTerminalToItsAppServer
- internal/coordcli
- internal/coordcli TestCLISkillForAnAgentNamedApartFromItsCommand
- internal/coordcli TestCLISkillForAntigravityReportsNoPackagedHooks
- internal/coordcli TestCLISkillForCursorReportsCursorHooks
- internal/coordcli TestSubagentStartFollowsCapabilities
- internal/devexec
- internal/devexec TestSupervisorReapsEscapedDescendants
- internal/runtime/vm
- internal/runtime/vm TestCreateRecordsWhatAContainerWouldReport
- internal/runtime/vm TestStartBootsTheVMInItsUnit
- internal/scheduler
- internal/scheduler TestSeenClearsEachFlagForWhoOpens

## test-race-p4-1: 18 failing entries
- cmd/aether
- cmd/aether TestUpdateWithNothingToInstallLinks
- internal/children
- internal/children TestSubsessionWithNoRoomWaitsAndStartsLater
- internal/codexapp
- internal/codexapp TestLaunchAttachesTheTerminalToItsAppServer
- internal/coordcli
- internal/coordcli TestCLISkillForAnAgentNamedApartFromItsCommand
- internal/coordcli TestCLISkillForAntigravityReportsNoPackagedHooks
- internal/coordcli TestCLISkillForCursorReportsCursorHooks
- internal/coordcli TestSubagentStartFollowsCapabilities
- internal/devexec
- internal/devexec TestSupervisorReapsEscapedDescendants
- internal/push
- internal/push TestNotifyFlushEndsTheQuietWaitButKeepsTheRecheck
- internal/runtime/vm
- internal/runtime/vm TestCreateRecordsWhatAContainerWouldReport
- internal/runtime/vm TestStartBootsTheVMInItsUnit

test-norace-p4-1: same failures as test-norace-3
test-norace-p4-2: same failures as test-norace-3
test-norace-p8-1: same failures as test-norace-3
test-race-2: differs from test-norace-3: only here ['internal/scheduler', 'internal/scheduler TestSeenClearsEachFlagForWhoOpens']; missing here []
test-race-p4-1: differs from test-norace-3: only here ['internal/children', 'internal/children TestSubsessionWithNoRoomWaitsAndStartsLater', 'internal/push', 'internal/push TestNotifyFlushEndsTheQuietWaitButKeepsTheRecheck']; missing here []
