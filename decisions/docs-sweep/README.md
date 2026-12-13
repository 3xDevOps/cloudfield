# Cloudfield docs sweep - 13 December 2026

## Top 10, in order of impact

| Rank | Page and problem | What happens to the reader | Proposed fix |
| --- | --- | --- | --- |
| 1 | Security and Contributing tell people to avoid public reports. Neither gives a destination. | Someone following the cross-link still has nowhere to send a report. | [PR #2675](https://github.com/3xDevOps/cloudfield/pull/2675) adds “Email hugo@cloudfield.ai and team@cloudfield.ai instead.” to both. The site owner still needs to refresh both copies. |
| 2 | Dictation and Edge put setup and undo in the same Copy block. | Copying Install includes both installers and removal. The relay example clears the address it just set. | Give each choice its own block. End setup with a status check. Move removal and reset under separate headings. |
| 3 | Quickstart installs Codex and launches Claude. The CLI path mixes two imports. | A reader with one agent can fail before the first task. GitHub import needs a connection made later. | Use one repository and Codex through review. Connect GitHub before URL import. Show local import separately. Have the agent commit before CLI publish. |
| 4 | Beta Quickstart, Networking and Teams describe different sign-in steps from current source. | A new team on the newest builds can wait for a prompt that never appears or try a hostname that cannot admit them. | Label the release. Split “I have an invitation” from “I run the server”. On current builds, use GitHub first. Explain when Tailscale carries the connection. |
| 5 | FAQ, How it works and Quickstart give retention periods that changed after v0.10.0. | Someone who closes a session expecting to recover its installed tools or ignored files can lose work. | Put a release-specific keep/save list before Close. Separate disconnecting, finishing review, closing and resuming. |
| 6 | Coding agents gives an invitation with no workspace, the repository and sessions a teammate needs. | An admin gets an error. A super admin can invite someone who then sees nothing. | Ask which repository to share. Include `--workspace web` for a sample workspace named web. Verify it appears for the teammate. |
| 7 | Privacy and Team memory make broader promises in the opening than the rest of the guide supports. | A lead can miss what is shared when inviting someone or using notes in an agent or connector. | Explain who receives what and when, from invitation through deletion. Distinguish local storage and search from content used in a conversation. |
| 8 | Troubleshooting starts with a wide table. There is no guide for getting help. | A phone reader has to scroll sideways to find what to do. A stuck user has no clear handoff. | Start with symptoms and exact errors. For each, give a member step, an admin step, a success check and a support route. |
| 9 | Insights, Teams and FAQ split the cost rules across pages. | A buyer can mistake a seven-day chart or a workspace limit for a guaranteed invoice ceiling. | Put server costs, provider billing, quotas, measured spend and new-launch limits on one page. State what is unknown. |
| 10 | The docs index puts Dashboard SPA beside daily tasks. It lacks search and a local glossary. | Looking up Browser leads to frontend implementation notes. Looking up a term takes readers to a different revision on GitHub. | Group by task, link a short dashboard guide, publish the glossary and separate contributor reference. Add search across titles, commands and errors. |

## Page inventory

“Hide as internal” means remove from the default reader path and keep in the appropriate contributor, design or review collection. Preserve working deep links. Each row covers both versions where the same guide exists in both places.

### Beta guides and their product sources

The [beta directory](https://beta.cloudfield.ai/docs) lists 27 guides. The last four below open by link only. Source filenames are under `docs/` except for `CONTRIBUTING.md` at the root.

| Page | Verdict | Reader's next step or fix |
| --- | --- | --- |
| [Directory](https://beta.cloudfield.ai/docs) | rewrite | Offer start, join, operate, troubleshoot and evaluate. Rename “Coding agents” and “Agents” by task. Remove old command names from summaries. |
| [Quickstart](https://beta.cloudfield.ai/docs/quickstart) | rewrite | Keep the success checks. Give one copyable path through a reviewed branch, plus a shortcut for invited users. |
| [Coding agents](https://beta.cloudfield.ai/docs/agents) | fix | Label it “Have an agent set up Cloudfield”. Include the workspace grant and who must finish sign-in. |
| [Install](https://beta.cloudfield.ai/docs/install) | rewrite | Put host checks before commands. Split Linux and macOS manual downloads. Move service history below the working path. |
| [Networking](https://beta.cloudfield.ai/docs/networking) | fix | Separate joining from routing. Say who can use the server-hosted dashboard before showing its port settings. |
| [Teams guide](https://beta.cloudfield.ai/docs/teams) | rewrite | Split inviter and joiner. Show one role per command. Use the same workspace for grants, templates and budgets. |
| [Environments](https://beta.cloudfield.ai/docs/environments) | fix | Update package lists before installing. Show where to save the environment. Separate setting a setup script from clearing it. |
| [Terminals](https://beta.cloudfield.ai/docs/terminal) | fix | Split opening, detaching and stopping all tabs. Put the editor connection next to the session terminal. |
| [Environment home](https://beta.cloudfield.ai/docs/environment-home) | fix | Show what persists in ordinary and Isolated sessions before the cache details. |
| [Agents](https://beta.cloudfield.ai/docs/harnesses) | fix | Call this “Choose and sign in to an agent”. The product can install one on request. Keep the capability table. |
| [Enhanced sessions](https://beta.cloudfield.ai/docs/enhanced-sessions) | rewrite | Lead with a mode choice and sample conversation. Explain when Enhanced is selected. Move VM capacity calculations to operations. |
| [Connectors](https://beta.cloudfield.ai/docs/connectors) | rewrite | Put the ChatGPT and Claude paths before address migration. Finish with a read-only test question. Separate listing identities from unlinking. |
| [Team memory](https://beta.cloudfield.ai/docs/memory) | fix | Give a sample shared note, who sees it and how it reaches an agent. Point to private preferences. |
| [Watches](https://beta.cloudfield.ai/docs/watches) | rewrite | Start with the command palette, Watch or Watch PR, conditions and View watch. Put API fields later. |
| [Slack](https://beta.cloudfield.ai/docs/slack) | fix | Keep the setup and errors. Name the workspace owner and super admins as budget alert recipients. |
| [Dictation](https://beta.cloudfield.ai/docs/dictation) | fix | Separate CPU, GPU, status and uninstall. Explain when audio is sent for this release. |
| [Adapters](https://beta.cloudfield.ai/docs/adapters) | hide as internal | Go registries and fixtures are contributor work. Send users to custom agent registration. |
| [Security guide](https://beta.cloudfield.ai/docs/security) | fix | Keep both contacts visible. Consolidate the two Hosts descriptions and link the supported actions. |
| [Local gateway](https://beta.cloudfield.ai/docs/local-gateway) | rewrite | Start with opening the dashboard using `cloudfield gui`. Put the HTTP and WebSocket contract in developer reference. |
| [Dashboard SPA](https://beta.cloudfield.ai/docs/dashboard-frontend) | hide as internal | Extract Browser, Changes, Files and keyboard shortcuts first. Redirect the FAQ's Browser link to that guide. |
| [Assistant](https://beta.cloudfield.ai/docs/assistant) | fix | Lead with separate sign-in, account charges and the assistant's own sandbox. Direct tool installs to Environment. |
| [Insights](https://beta.cloudfield.ai/docs/insights) | fix | Explain the chart window, missing measurements and the difference between usage and a bill. |
| [Coordination](https://beta.cloudfield.ai/docs/coordination) | rewrite | Lead with overlap warnings and Activity > Filter > Show > Agent messages. Use `cloudfield timeline --workspace web`. Move socket details out. |
| [Troubleshooting](https://beta.cloudfield.ai/docs/failure-handling) | rewrite | Start with errors people can match. Keep the recovery matrix and tuning reference below the answers. |
| [MCP bridge](https://beta.cloudfield.ai/docs/mcp-bridge) | fix | For integrators, describe how agents access tools. Use the capability table instead of competing tool counts. |
| [Testing](https://beta.cloudfield.ai/docs/testing) | hide as internal | Keep in contributor reference. Run the web checks in a subshell so the next make command runs at the root. |
| [Privacy](https://beta.cloudfield.ai/docs/privacy) | rewrite | Cover invitations before sign-in, agent use and deletion first. Preserve the separate private request address. |
| [Contributing](https://beta.cloudfield.ai/docs/contributing) | fix | Add the contacts. Separate local and remote deployment examples. Keep release administration in contributor reference. |
| [Edge](https://beta.cloudfield.ai/docs/edge) | fix | Give members an outline. Split enable from disable and sign-in from logout. Separate operators running a relay. |
| [Unsupported agents](https://beta.cloudfield.ai/docs/harness-integration) | fix | Keep the three levels. Explain how to simulate an interrupted read. A normal second read acknowledges the last batch. |
| [Notices](https://beta.cloudfield.ai/docs/notices) | fix | Pin licenses to the build. Correct the Android bundle description and the old font link. |
| [Styles](https://beta.cloudfield.ai/docs/styles) | hide as internal | Component tokens and lint rules belong with frontend contribution instructions. |

### Additional product and repository pages

The first nine complete the product's 39 embedded topics. The last five are linked repository pages. Dated plans and research are engineering records. Keep them out of user navigation.

| Page | Verdict | Reader's next step or fix |
| --- | --- | --- |
| [Docs README and Concepts](../../docs/README.md) | fix | Bring the task list above the glossary. Explain that the assistant runs separately. Keep the glossary on the site. |
| [Linear](../../docs/linear.md) | fix | Put linking an issue before the optional key for browsing assignments. Add the guide to beta. |
| [Machines](../../docs/machines.md) | fix | Show `sudo cfd-server host list` and Settings > Machines. Distinguish adding a host from running a session on one. |
| [Moving off a retiring edge](../../docs/edge-retire.md) | fix | Start with who moves the server, devices and connectors. Include the 24-hour renewal window for signed-in devices using direct access. |
| [Knowledge](../../docs/knowledge.md) | hide as internal | The feature is off by default. Give enabled workspaces a short guide and keep rollout planning separate. |
| [VM guest](../../docs/vm-guest.md) | hide as internal | Boot internals and image generation belong in engineering reference. Link operators to VM installation. |
| [Agent execution separation](../../docs/agent-execution-separation.md) | hide as internal | A design record can be mistaken for a supported way to run agents. |
| [ChatGPT plugin listing](../../docs/chatgpt-plugin.md) | hide as internal | Directory submission and reviewer instructions belong with maintainers. Route members to Connectors. |
| [Claude connector listing](../../docs/claude-connector.md) | hide as internal | Listing instructions conflict with the current Claude Code path. Keep one user setup guide. |
| [Repository README](../../README.md) | fix | Explain team collaboration once. Put the installed client, Linux host and first shared task before legacy detail. |
| [AI contributions policy](../../AI_POLICY.md) | good | Keep linked from Contributing, where the author needs the disclosure rule. |
| [Demo recording](../../docs/media/README.md) | hide as internal | Recording instructions are for maintainers. Link users to the demo itself. |
| [Connector privacy draft](../../docs/legal/privacy-connectors.md) | hide as internal | Unapproved text and open decisions cannot answer a buyer's policy question. |
| [Connector terms draft](../../docs/legal/terms-connectors.md) | hide as internal | Keep placeholders out of the user journey. Link approved terms when available. |

### Other beta entry points

These are content recommendations for the site owner. No site changes were made.

| Page | Verdict | Reader's next step or fix |
| --- | --- | --- |
| [Home](https://beta.cloudfield.ai/) | fix | Lead with engineers and agents working together. Match Start's availability language before inviting anyone to choose hosted compute. |
| [Start](https://beta.cloudfield.ai/start) | fix | Keep the self-hosted route. Add “I have an invitation” and cost responsibilities. |
| [How it works](https://beta.cloudfield.ai/how-it-works) | fix | Tie close and resume behavior to a release. Link to a checklist of what survives. |
| [Teams overview](https://beta.cloudfield.ai/teams) | good | Keep the explanation that a budget limits new work and that some spend goes unmeasured. Link it from Insights. |
| [Security overview](https://beta.cloudfield.ai/security) | fix | Add a direct “Report a vulnerability” link to the guide section with both addresses. Update the release reference beside Notices. |
| [FAQ](https://beta.cloudfield.ai/faq) | fix | Update retention, add “How do I get help?” and link private reports to the same section. Send browser users to a task guide. |
| [Compare](https://beta.cloudfield.ai/compare) | good | Keep the division of responsibilities. Link the proposed cost and limits guide from the comparison. |
| [Demos](https://beta.cloudfield.ai/demos) | fix | Keep the task links. Replace the Board link to the frontend engineering guide with a user guide. |
| [Demo gallery](https://beta.cloudfield.ai/demos/gallery) | fix | Explain “harness” as the agent CLI. Link the exchange to instructions for reading agent messages. |

## Follow-up PRs, after approval

1. **Make setup examples safe to copy.** Separate alternative installs, resets, clearing a publish destination, logout and removal. Check each block by copying it and reading the entire clipboard. No live changes are needed.
2. **Get one engineer to a reviewed branch.** Align Quickstart, Install and the two agent pages. Use one agent and repository. Include host checks, a successful login check, a failed-import recovery and a commit before publishing.
3. **Get the next teammate into that repository.** Add a short invitation path for each side. Link Teams, Networking and Coordination. End with the teammate seeing the repository and finding an agent message.
4. **Explain what survives and what gets shared.** Add a before-close checklist for the documented release. Align Privacy, Memory, Assistant and the environment guides. Obtain policy review for changes to privacy language.
5. **Give users a help and costs path.** Create a short help page with the agreed channel and a separate cost and limits reference. Link from Troubleshooting, Insights and Teams. Keep each recovery readable on a phone.
6. **Publish a reader-first directory.** Group by task, surface the glossary and Linear, extract dashboard tasks and move contributor material behind a contributor index. The site owner can then mirror those links, show the source revision and add search. Keep renderer work with that owner.

Each can ship independently. The approved contact refresh is separate and need not wait for these proposals.

## Decisions for Varsh

- Where should a user ask for ordinary help or send private diagnostics? What response, if any, can the team promise?
- Should beta default to the installer release, the newest nightly, or offer a version choice? Which older releases merit separate instructions?
- What hosted availability, billable units and limits can be stated publicly today? Until approved, describe only who pays which costs.
- Which connector terms and privacy text are approved for users, and who signs off on updates?

[Evidence, screenshots, verification limits and the site refresh handoff](evidence.md)
