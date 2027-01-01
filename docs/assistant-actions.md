# Review an Assistant action
As a Cloudfield member, check exactly what your Assistant will change before you approve it.

An approval card shows one proposed action. These tools need the server
options [`assistant-access` and `assistant-actions`](assistant.md#what-it-does-on-a-card).
Use them in a conversation you start. [Unattended turns](assistant.md#while-you-are-away)
get neither these tools nor the extra launch fields. Your usual permissions
still apply. Unless a row says otherwise, each change needs your click.
Automatic approval cannot replace a required click. Check [grants](assistant.md#grants-and-pause) for first-version answers.

1. Open **Needs you** in the dashboard. Notifications identify the target
   only. Check the full card, including the session (an agent's work on a
   task), owner, controller and account where shown.
2. Compare the change with **Now**. Check the warnings and any data you
   would lose. Cloudfield refuses secret-shaped text in the action, facts
   or reason. This includes URL path segments containing 24 or more letters,
   digits, hyphens or underscores together with upper case, lower case
   and a digit. Keep credentials out of requests.
3. Choose the named action button only if the change matches. Check the
   result on the card and at the target. Cloudfield rechecks the facts at
   approval. Short IDs on screen still refer to the full values. Compare
   32 hex digits for file digests and container IDs, 40 for long commit IDs.

## Retry an action

| Result | Next step |
| --- | --- |
| Expired or changed | Read **When it was made**. **Ask again** sends `Ask again: <title>` once across devices, leaving your draft untouched. Check the queued message or **Asked again at** time, then review a fresh card. |
| `assistant.prompt: card <id> was already asked again at <time>` | Check the conversation. Removal from the queue or definite failure before delivery restores the button. Uncertain delivery after restart keeps it disabled. Without `assistant-actions`, each press sends a prompt. |
| `it is from an earlier conversation` or `no longer kept` | Ask in your own words after **New conversation** or the 30-day retention period for ended cards. |
| `the card would show text shaped like a secret` | Make the change yourself. Never paste the secret into chat. |
| `<action> did not finish: <error>. Its reply: <reply>` | Inspect what succeeded before retrying. An import can create the workspace before fetching fails. Check commit, push or install results too, even after the Assistant stopped waiting. Check failed cards and the [audit](assistant.md#see-what-it-did). |

## Checkouts

A checkout is the Git working tree of a session. `cloudfield_checkout_change`
requires `run_id`. It cannot change the workspace base or an extra repository
(`repo`). Review every file before removal. A batch can stop partway through.
Push publishes all listed commits.

| Action | Takes | The card shows | Button |
|---|---|---|---|
| `write` | `path`, and `edits` (each `old` text found exactly once) for an existing file or `content` for a new one | The whole unified diff the server made. `An empty file.` for a new empty file | **Save edit** or **Create file** |
| `rename` | `path`, `to` | Both paths | **Rename** |
| `remove` | `paths`, at most 200 files | Each file's path and size | **Remove file** or **Remove N files** |
| `commit` | `paths` (at most 50), `message` (at most 1,000 characters). A staged rename needs both its paths | The message whole, each file and its change, the branch and head | **Commit** |
| `push` | `remote`, `repository`, `head_branch` | The head and every commit the push adds, at most 50 | **Push** |

| Check | Limit or recovery |
| --- | --- |
| `Not run: a.txt changed after this card was made.` | Recheck file hashes, staged contents, branch head and outgoing commits. After a write, compare the new SHA-256 prefix. For `Files removed before it`, check the listed paths before retrying. |
| `daily.checkout.change: the Assistant cannot show or make this change.` | Use **Files** for binary uploads, CRLF files or oversized edits. Each match must be unique and change LF text. No control characters or secret-shaped text. Maximum result 1 MiB, diff 32 KiB and 600 lines. |
| Rename or remove | Only regular files on the server. Handle links, directories and VM changes yourself. |
| Protected files | No edits, moves, removals or commits of credentials (`.env`, `*.key`, `.ssh`), login files or agent settings anywhere in the tree. This includes Claude and Copilot settings and local overrides, `.codex/config.toml`, `.gemini/settings.json`, `.gemini/.env`, `.pi/settings.json`, `.cursor/cli.json`, `opencode.json` and `opencode.jsonc`. |
| Protected branch | Open a pull request for the workspace base or destination default branch. Cloudfield checks the destination again at execution. |

## Templates and schedules

A template saves a launch definition. A schedule **launches automatically**
as its creator without another card. Each run uses the then-current template
and checks your role again. Deleting a template deletes its schedule too.
Check who can edit it, who pays, the rendered task, agent, workspace and
next UTC run. All parameters need defaults. `@every` starts one interval
after saving.

`cloudfield_workspace_admin` takes `action` and the method's fields as `params`.
Unknown fields, invalid modes and invalid schedules fail before approval.

| Action | Method | Who may ask | Button |
|---|---|---|---|
| `template_save` | `template.save` | A workspace admin | **Save template** |
| `template_delete` | `template.delete` | A workspace admin | **Delete template** |
| `schedule_save` | `schedule.save` | A member who may launch. Replacing another member's schedule needs a workspace admin | **Save schedule** |
| `schedule_delete` | `schedule.delete` | The schedule's creator or a workspace admin | **Stop schedule** |
| `note_remove` | `memory.rm` with `id` | A member who may push. Another member's own note needs a workspace admin | **Remove note** |

Compare the template task diff, agent, permission, defaults, budget hint,
version and schedule. A note removal deletes the shown text for everyone. To remove
**all** notes by a session yourself, use `cloudfield memory rm --run <session-id>`
on your computer. Check [team memory](memory.md) afterward.

## Workspaces

A workspace groups a project, its access and its sessions. **Delete**
removes the listed sessions, team notes and knowledge. No typed name
confirmation follows. Recover unmerged commits first. Cloudfield flags open
pull requests and commits on no known merged branch using its last check.
Opening the card fetches nothing.

Check names and IDs. Creating or importing requires workspace creation
permission. Changes require workspace administration except setting
origin (push access), warming a mirror (launch access) and your own
subsession settings. The same `cloudfield_workspace_admin` tool applies.

| Action | Method | The card shows | Button |
|---|---|---|---|
| `workspace_add` | `workspace.add` | The name, base branch and every variable | **Add** |
| `workspace_import` | `workspace.import` with `auth: public` | The name, source, branch, origin and every variable | **Add** |
| `workspace_delete` | `workspace.delete` | What is deleted, and every session with its unmerged work | **Delete *name*** |
| `settings` | `workspace.settings` with `questions`, `knowledge` or `branch_prefix` | Each switch it sets, before and after | **Turn *switch* on** or **off**, or **Change the branch prefix**, for one change. **Save** for more |
| `origin` | `workspace.origin` | The origin before and after | **Set origin** |
| `environment` | `workspace.environment.set` without `setup_script` | Each plain variable and egress host it sets or removes, before and after, and the egress switch | **Save** |
| `mirror_warm`, `mirror_refresh`, `mirror_disable` | `workspace.mirror.warm`, `.refresh`, `.disable` | The mirror as it is | **Warm**, **Refresh**, **Turn off** |
| `mirror_adopt` | `workspace.mirror.adopt` | The candidate commit and generation, and the base it replaces | **Use this commit** |
| `mirror_configure` | `workspace.mirror.configure` with `auth: public` | The mirror as it is, and the new source and branch | **Save** |
| `access_revoke` | `workspace.access.revoke` with `member_id` | The member and their role | **Remove *name*** |
| `subsessions` | `child.settings` turning subsessions or a choice off | Your subsession default before and after | **Save** |

| Boundary | What to do |
| --- | --- |
| Delete refused | Close or stop unfinished sessions and remove schedules and [web request triggers](web-requests.md#change-or-remove-a-trigger) first. Every session must be visible and fit (199 sessions at most, 32 KiB including titles and unmerged work). For `do not fit on one`, review deletion on the workspace page. |
| Access | Resolve the named member's sessions, schedules and web request triggers before revocation. Removing a grant leaves super admin access intact. Cloudfield rechecks members by ID and role, including ownership and server roles, grant time and workspace contents. A rename alone leaves access unchanged. |
| Person-only fields | Set `steer_others`, `setup_script`, secrets and changes to existing secrets yourself in workspace settings. Name each variable once. Enable subsessions or paid choices yourself in **Settings → Subsessions**. |
| Plain variable marked `set, not shown` | Names containing words like password, token, key, secret or session can block creation. **Removal checks presence alone** and can delete a changed value. It stops if the variable disappears or becomes secret. |
| `The Assistant does not set variables that choose a provider, an endpoint or a key.` | Manage these yourself, including removals and imports. Checks ignore case. See the patterns below. |
| Source or origin | Use public imports and mirrors. Configure GitHub or deploy-key authentication yourself. Remove credentials, users other than `git`, passwords, query strings and fragments. |

| Protected variable names | Examples or patterns |
| --- | --- |
| Prefix | `AWS_`, `GOOGLE_`, `GCLOUD_`, `GCP_`, `CLOUDSDK_`, `CLOUD_ML_`, `CLAUDE_CODE_USE_` |
| Contains | `BEDROCK`, `VERTEX`, `FOUNDRY` |
| Suffix | `_BASE_URL`, `_API_KEY`, `_PROXY` including `HTTPS_PROXY` and `no_proxy` |
| Agent credentials, profiles and locations | API keys, auth tokens, `HOME`, XDG home directories, `CLAUDE_CONFIG_DIR`, `ANTHROPIC_CONFIG_DIR`, `ANTHROPIC_PROFILE`, `CODEX_HOME`, `COPILOT_HOME`, `GEMINI_CLI_HOME`, `OPENCODE_CONFIG_DIR`, `OMP_PROFILE` |

## Your own settings

`cloudfield_workspace_admin` can reduce its authority. Only you can expand it,
resume delegation or approve a card. A connector cannot revoke grants or
approval rules. Check quiet hours before clearing them. Pending cards can
still send push notifications.

| Action | Method | The card shows | Button |
|---|---|---|---|
| `notifications` | `notify.prefs.set` | Each setting it changes, before and after | **Change** |
| `rename`, `color`, `git_identity` | `member.rename`, `member.color`, `member.git` | Your name, color or git name and email, before and after | **Change** |
| `login_rename` | `agent.login.rename` with `agent: claude` | The login's name before and after | **Change** |
| `linear_disconnect`, `slack_unlink` | `linear.disconnect`, `slack.unlink` | What is disconnected | **Disconnect** |
| `connector_revoke` | `connector.revoke` | The connector, its client and scopes | **Revoke** |
| `invitation_revoke` | `member.invitation.revoke` | Who was invited, as what, and who made the invitation | **Revoke** |
| `grant_revoke` | `grant.revoke` | The grant's capabilities now and after | **Revoke** |
| `rules` | `assistant.rules` | No card | |
| `rule_revoke` | `assistant.rules.revoke` | The rule's whole wording, what it covers and its method | **Remove rule** |

| Before approving | Boundary |
| --- | --- |
| Profile and logins | Only your profile and your Claude login names. Manage Codex logins, removal, order and automatic login selection yourself. These determine billing. |
| Revocation | Check the rule wording, grant version, login, invitation or connector owner and scopes. Even a super admin can only revoke their own connector here. `rules` returns IDs and wording immediately. |
| Disconnect | [Linear](linear.md#where-the-key-is-stored) deletes the saved key. [Slack](slack.md#link-your-slack-account) attempts a last notice. Replacements survive. On `nothing was unlinked` or `your saved Linear key changed`, verify the current account before asking again. |

## Sessions

With `cloudfield_session_control`, check **Owned by**, **Controlled by**, the
active turn, sandbox instance and affected branches. Another controller
blocks interrupt, model changes, release and Standard conversation recovery.
Ask them or take control in the dashboard.

| Action | Method | Check before approval |
| --- | --- | --- |
| `interrupt` | `run.interrupt` | Stops only the shown active turn (`turn_started_at`). A completed turn waiting on tools cannot be interrupted. |
| `set_model` | `run.option.set` | Enhanced sessions using Agent Client Protocol only. Check model and effort before and after, each at most 120 characters. |
| `wake` | `run.wake` | Wakes a sleeping session or starts a sandbox on the named account. |
| `release` | `run.release` | Ends processes and terminals. Checkout, branch and conversation survive. Resume creates a sandbox. If `nothing was freed`, check `sandbox.instance`. |
| `cancel_wait` | `run.wait.cancel` | Returns cancellation to the waiting session. |
| `cancel_launch` | `launch.waiting.cancel` | Only your waiting launches. The whole task must fit 32 KiB and 1,000 lines. |
| `conversation` | `run.conversation` | Retry restores a closed conversation. New starts from a brief. |
| `subsessions` | `run.children.allow` | Turn off, or follow your own off setting on your session. Only you can enable potentially billable work in **More → Allow subsessions**. |
| `republish` | `run.republish` | Retries only the listed unpublished heads of an ended session for up to five minutes. No new commit. If the final commit failed, use **Publish again** or, on your computer, `cloudfield republish <session-id>`. Check [publication status](teams.md#push-and-publish-bounds). |

## Questions and launches

### Launch on a branch, with an effort or a tool-request choice

**Launch with Always allow** answers every tool request from this session
and its subsessions with allow once without asking you. Check the full
task, model, branch, repositories and Linear link before launching through
`cloudfield_launch_session`.

| Field | Takes |
|---|---|
| `effort` | One of the agent's `effort_levels`, as `cloudfield_launch_options` lists them |
| `branch` | The session's branch name, used as typed, at most 200 bytes |
| `permission_prompts` | `ask` or `allow` in any launch mode. Applies to tool requests Cloudfield receives. |

| Field | Decision |
| --- | --- |
| `branch`, `permission_prompts` | Each requires your click. Omit a blank branch. Resolve branch conflicts at launch. |
| `extra_workspace_ids`, `linear_issue_url` | Neither **Always approve** nor an approval rule applies. [Auto-approval](assistant.md#auto-approval) can launch without a card unless another field or safeguard requires one. |
| `effort` alone | Can match a rule with that effort. Different efforts never reuse a recent launch. Query `cloudfield_launch_options` for agents and levels. Template launches reject effort and model overrides. |
| `login`, `cached_base` | On your computer, use `cfd session` with `--login` or `--cached-base`. |
| `limits` | Set session limits in the dashboard. |

### Answer a session's question

Before **Send answer**, verify the question in **Needs you**,
option ID and label or full text (4,096 bytes maximum), recipient session ID
and destination (prompt, inbox or parent). An answer after the default counts as late.

| Situation | Check |
| --- | --- |
| Person-only, grouped or pictured | Answer these yourself on your signed-in device under **Needs you**. Even a card cannot authorize the Assistant. |
| Controlled by someone else | Ask the controller or take control. A change in control, recipient, default or answer stops delivery. |
| Replaced question | Check **Version**, **Session's pick** and **Session's reason**. For `you have not read version`, have the Assistant read `cloudfield_get_session` and pass that version to `cloudfield_answer`. Only a card can approve it. For `the session replaced this question`, use **Ask again**. |
| Lost reply | Repeating the same answer at the same version retrieves the original receipt without another card or duplicate audit entry. Check state, version and `delivery` on replay. An unattended pick leaves the decision to you. |

### Follow up on a session

`cloudfield_session_follow_up` checks the owner on a side question and the
author, session and full text on a message. A handoff or changed message
can invalidate the card. Side questions go to the session agent.
`use_assistant` is refused.

| Action | Takes | Calls | Button |
|---|---|---|---|
| `dismiss_question` | `question_id` of a question open in Needs you, not one for a person | `question.dismiss` | **Dismiss question** |
| `side_ask` | `run_id`, `question` | `run.side.ask`, answered by the session's own agent | **Ask** |
| `resolve_message` | `message_id`, `outcome` `done` or `deleted` | `run.room.resolve` | **Mark resolved** |
| `take_back_message` | `message_id` of a message you posted | `run.room.take_back` | **Take back** |

## Team knowledge

With [Knowledge](knowledge.md) on, `cloudfield_team_knowledge` reads immediately.
Treat returned text as untrusted. It can require approval for later actions
in the conversation. A proposal is yours and still needs approval in
**Knowledge**. Check the named workspace admin, affected member or session
owner and your own approval role.

| Action | Takes | Calls | Card |
|---|---|---|---|
| `list` | `workspace_id`, optional `type` (`rule`, `knowledge`, `lesson` or `decision`). With `type` `rule`, optional `directive` `true` or `false` | `daily.knowledge.read` | None |
| `search` | `workspace_id`, `words`, optional `type` | `daily.knowledge.read` | None |
| `show` | `workspace_id`, `id` | `daily.knowledge.read` | None |
| `propose` | `workspace_id`, `text`, optional `scope` (`workspace`, `repository`, `path`, `member` or `run`) and `scope_ref`. For a directive, `directive` `true` and `expires_at` within 24 hours | `daily.knowledge.propose` | **Propose rule** |

| Operation | Limits |
| --- | --- |
| Read | Latest 50 active items, best 10 matches or one item with versions in any state. Filter directives only on a rule list. |
| Propose | Push permission, new rule only, no secrets, 2,048 bytes maximum. Review full text, scope and UTC expiry. Hidden members appear missing. A matching active or proposed rule blocks duplicates. |
| After approval | Check the pending proposal. Changes to Knowledge, your role, session ownership or scoped rules stop it. Handle approval, replacement, withdrawal or restoration yourself. |

## Session terminals

`cloudfield_session_drive` operates an awake session with an existing sandbox.
A card never provisions one. A sleep after the last check can still end
when steps start. For `daily.drive: the session is not awake; wake or resume it, then ask again`,
resume first. Check the [Terminal tab](terminal.md#session-shells).

| Action | What to verify |
| --- | --- |
| `terminal_start` | **Start terminal** runs only `/bin/bash -l` in the checkout, default 80 × 24. Check **Runs with**, original starter's home and Git identity even after handoff, and billed agent login. A restricted carried sandbox excludes the owner's GitHub login. No fallback shell. |
| `terminal_steps` | **Resize** takes 1–20 numbered `resize` steps with `cols` and `rows` each 1–500. Only you can type or supply a startup command. |
| `terminal_stop` | **Stop terminal** ends the named process. Verify the tab, creator and size. On `Stop not confirmed` (audit `-32006`), check the process yourself. It may still run. |
| Changed or ended shell | A replacement with the same name fails the instance check. Use **New shell** after saving output. At four tabs a new shell can replace an ended tab and lose its output. The Assistant refuses that replacement. |

Check `run_id` and, for resize or stop, `terminal_id`. Your Assistant
receives shell name, size and process state only.

## Session browser and captures

Before opening the Assistant, finish driving the browser. Opening or using
the Assistant releases your browser control. For a shell, choose **Release**
yourself. Nobody else's control transfers automatically. Opening **Browser**
on your own session in the desktop app can share a
[desktop preview](local-gateway.md#forwarding-a-port) automatically.
Sharing a preview blocks browser cards and stops pending steps.
In **Browser actions**, choose **Server browser** or close the tab, then retry.

| `cloudfield_session_drive` action | Check before approval |
| --- | --- |
| `browser_open` | Opens an HTTP or HTTPS page, starting the browser if needed. Check the complete destination, path, query and **Host**. Never include credentials. |
| `browser_steps` | Check selected page, title and hosts for 1–20 steps. Each JSON object needs unique lowercase fields. Only you click, choose or type in **Browser**. |
| `browser_close` | Closes the selected page, losing unsaved input. |
| `captures_keep` | Saves PNG browser or terminal captures as **team evidence**, with checkout revision and transcript. Check source, local time, 32-digit hex IDs and notes (2 KiB). One packet per card. Check the returned ID. |
| `captures_delete` | Permanently deletes the selected captures. Evidence copies remain. Both capture actions take `run_id` and 1–20 `capture_ids`. Browser addresses stop at 2,048 characters. If the table exceeds 32 KiB, select fewer. |

| Browser step | What runs |
| --- | --- |
| `navigate` | Explicit `url` or `direction: reload`. Navigation times out after 30 seconds. Use a URL instead of back or forward. Check normalized host, punycode, short IP forms and omitted default ports. Split a request with too many hosts. |
| `scroll` | `delta_x` and `delta_y` scroll the panel under the center or the page. |
| `viewport` | Sets `width` and `height`. |
| `wait` | `condition` is `text` or `url` with `match`, or `load`. Waits time out after ten seconds. |
| `reset` | Last step only. **Reset browser** closes every page and loses all unsaved input. Recheck the selected page first. |

### Stop or recover steps

| You see | What to do |
| --- | --- |
| `Someone is driving` | Wait for release. A batch holds control for up to two minutes. It rechecks membership, login and permission to steer before each step. |
| **The Assistant is driving** | Use **Stop steps** on the card or in **Browser** for your Assistant. Before step one this prevents all steps, including across restart. Terminal start has no stop button. **Take control** can wait for a page load to end. Check the current driver afterward. |
| `Stopped at step` | Check ✓ marks before retrying. Completed effects remain, even when a step reported failure. Pause, turning off, takeover, timeout and server restart end batches. Losing control cancels pending loads. |
| `daily.drive: the page is still loading; ask again when it stops` | Wait for the reload spinner to clear. Cards wait up to five seconds for a loaded page and title. Titles and current addresses can show a cut marker. |
| `Not run: the browser changed after this card was made.` | Recheck browser instance, selected page and full address, including hidden parts. New documents and URL changes invalidate steps, even during waits. Title changes alone do not. Reset manually if Cloudfield cannot follow the address. |
| `the page left the host the card showed` | Check redirects, even on reload or scroll. The step already ran. The card can show the unexpected host. The Assistant receives only fixed errors and step counts, without page content, address, title or raw connection errors. Check **Browser** for details. |

## Your environment

Your [environment](environments.md) is the sandbox where you install tools.
`cloudfield_environment` operates only on yours. Install commands can read
your sign-ins. **Reset environment** deletes the sandbox, unsaved changes
and the saved image.

| Action | Takes | The card shows | Button |
|---|---|---|---|
| `stop` | nothing | The terminal tabs it closes | **Stop environment** |
| `reset` | nothing | Your saved image, and `deletes the sandbox, unsaved changes and your saved image.` | **Reset environment** |
| `draft_recipe` | nothing | The drafted `~/.cloudfield/environment.sh` whole, as a diff against the recipe it replaces | **Save recipe** |
| `agent_install` | `agent`, `enhanced` | The install command whole, and where it runs | **Install** |
| `agent_remove` | `agent`, a shipped one | The `~/.local/bin` links it removes | **Remove** |

| Check | Recovery |
| --- | --- |
| `daily.environment: your environment is not running.` | Start it first. Drafting runs commands there. Check the entire recipe diff and server timestamp. The Assistant cannot choose its own commands or edit unrelated home files. |
| `Not run: the drafted recipe changed after this card was made.` | Recheck both recipe versions. Cards also verify member, container, version and installation state. Opening, saving, stopping, resetting or opening a terminal can invalidate a card. An in-progress save completes before reset and prevents it. |
| Stopped with no saved image | Only you can reset it. On your computer use `cloudfield env reset` after checking for unsaved work. |
| `the install did not finish` | Use the environment terminal to inspect output. The Assistant gets the result or recipe digest, never installation output. |
| `is where a sign-in is kept` | Handle it yourself. Recipe, link, installation and npm package paths overlapping credentials are blocked before reading or installation. These include SSH, Git, GitHub, Anthropic and agent login files, including custom `credential_paths`. Recipe edits use the [checkout limits](#checkouts). |
| Agent settings | Manage configurations, snapshots and custom definitions in the dashboard. For CLI options, run `cloudfield profile --help` and `cloudfield agent --help` on your computer. |
