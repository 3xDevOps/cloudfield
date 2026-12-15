# Requirements from the authority review (b)

| Req | Part | Rule | Test (package) | Lines |
|---|---|---|---|---|
| R-07a-1 | D-07a | The schedule card says that each run uses the template as it is saved at that run, and names the members who may change the template. | `TestScheduleCardSaysEachRunUsesTheTemplateAsSaved` (`internal/assistant/tools`) | 25 |
| R-07a-2 | D-07a | The template save and delete cards list every schedule on the template with the member it runs as; the delete card says those schedules are deleted with the template. | `TestTemplateCardsListTheSchedulesOnTheTemplate` (`internal/assistant/tools`) | 40 |
| R-07b-1 | D-07b | The `settings` action from the Assistant sets at least one of `questions`, `knowledge` and `branch_prefix`, and the handler applies it through `workspaceSwitches` alone. | `TestAssistantSettingsChangeOnlyTheNamedSwitches` (`internal/sshd`, `internal/assistant/tools`) | 30 |
| R-07b-2 | D-07b | The `environment` action from the Assistant changes plain variables and the egress list; the setup script is changed by a person in the workspace's environment settings. | `TestSetupScriptChangedOnlyByAPerson` (`internal/sshd`, `internal/assistant/tools`) | 25 |
| R-07b-3 | D-07b | `workspace.import` and `workspace.mirror.configure` from the Assistant take `auth: public`; GitHub and deploy-key sources are set up by a person. | `TestImportAndMirrorFromAssistantArePublicOnly` (`internal/sshd`) | 25 |
| R-07b-4 | D-07b | The workspace delete card counts a session with an open pull request as unmerged work and names the pull request. | `TestDeleteCardCountsOpenPullRequestsAsUnmerged` (`internal/assistant/tools`) | 20 |
| R-07b-5 | D-07b | `tools.Prepare` accepts `member_id` for `workspace.access.revoke`, whose card names that member. | `TestPrepareAcceptsMemberIDOnlyForCardsNamingTheMember` (`internal/assistant/tools`) | 15 |
| R-07c-1 | D-07c | `tools.Prepare` accepts `member_id` for `account.revoke`, whose card names that member. | `TestPrepareAcceptsMemberIDOnlyForCardsNamingTheMember` (`internal/assistant/tools`) | 10 |
| R-08a-1 | D-08a | The define-agent card lists every approval rule that names the agent and says those rules launch the new definition. | `TestDefineAgentCardListsTheRulesThatLaunchIt` (`internal/sshd`) | 35 |
| R-08a-2 | D-08a | The recipe card drafts only in an environment that is already running, and otherwise answers that the member starts it first. | `TestRecipeCardDraftsOnlyInARunningEnvironment` (`internal/sshd`) | 20 |
| R-08a-3 | D-08a | The profile push card shows each file's diff against the file in the live config folder and pins its hash; at run a changed live file refuses the push. | `TestProfilePushCardDiffsAndPinsTheLiveFile` (`internal/sshd`) | 40 |
| R-08b-1 | D-08b | The development terminal card starts, resizes and stops a terminal; text, paste and key steps are sent by a person, as for `terminal.exec`. | `TestTerminalStepsStayWithThePerson` (`internal/sshd`, `internal/assistant/tools`) | -300 |
| R-08b-2 | D-08b | The terminal card pins the terminal's incarnation and command; at run a different incarnation refuses the batch. | `TestTerminalCardPinsTheIncarnation` (`internal/sshd`) | 15 |
| R-12-1 | D-12 | The team knowledge `list` action takes type `rule` with an optional `directive` mark and returns the rules whose mark matches. | `TestTeamKnowledgeListFiltersDirectivesAmongRules` (`internal/sshd`) | 20 |
