# Running Cloudfield with a team
As an admin, invite a teammate and check that you can both follow the same task.

A **member** is a person on your server. A **workspace** groups a repository,
its settings and its **sessions** (agents working on tasks). Your server
role and workspace access together determine what you can do.

## Join the server

Use a [running server](quickstart.md) with GitHub sign-in enabled. The
**edge** relays connections between your devices and the server.
Run CLI commands on your own computer unless a step names the server.
Replace example names and IDs with yours.

### Invite a teammate

Check the login first. The invited account may join by signing in alone.
**Collaborator** lets someone push and, by default, control teammates'
sessions. Use **Viewer** for read access.

1. Open **Members → Invite member**. Enter the **GitHub username**.
2. Choose a role and check the workspace list. Admins can invite viewers
   or collaborators to one or more workspaces they own. Super admins can
   choose any role and any workspaces, including none. Click **Create invite**
   and verify the username, role and workspaces in the confirmation.
3. Click **Copy link**. When you see **Copied**, send the link privately.
   Check **Members → Invited** for the pending invitation. It lasts seven days.

### Join with your invitation

1. [Install the client](../user-docs/join.md#open-the-dashboard). If you used
   that install path, run `export PATH="$HOME/.local/bin:$PATH"`.
   Check `command -v cloudfield`. Run `cloudfield login`
   and confirm the code on GitHub. Check the account and edge after
   `Signed in`. For a private relay, use [Another edge](#another-edge).
2. Use only the link you received from your admin. Run
   `cloudfield link '<invite link>'` with the complete URL inside the
   quotes. Check the server, name and role after `Connected`.
3. [Check your workspace](#check-your-workspace) before starting work.

On Windows, use `cloudfield.exe link '<invite link>'` in PowerShell to avoid
the command wrapper. In the desktop app, sign in, open the link and click
**Join**. Without a link, try **Your servers → Join**. Verify the server
ID with your admin before **Trust and join**.

### Another edge

Confirm the relay address with your admin. Replace the example address in
`cloudfield login --edge https://edge.example.com`. Check the host after
`Signed in`. An invitation link already names its edge. Omit `--edge`
when redeeming it. For an existing membership, add
`--edge https://edge.example.com` to both `servers` and `link <server-id>`.

### Devices

Each client installation has its own key. Signing in adds a device without
an approval step.

| Task | Action and check |
| --- | --- |
| Add a laptop | Run `cloudfield login` with the same account, then `cloudfield servers`. Confirm the ID with your admin before `cloudfield link <server-id>`. Check `cloudfield device list`. |
| Block a key everywhere | Revocation closes connections immediately. From a different device, run `cloudfield device revoke <device-id>` and check `cloudfield device list`. Your own connection can close before you see the result. The account can still sign in on another device. |
| Review sign-ins | Use **Profile → Sign-ins** or **Members → Sign out**. On the server, `sudo cloudfield-server device review` lists devices and lets you revoke them. See [Roles](#roles) for restrictions. |

### Check your workspace

Both members run `cloudfield workspace list`. Compare `NAME`, `OWNER` and
`ROLE`. If you see `no workspaces` or the project is missing, the workspace
owner can grant a visible collaborator or viewer access.

1. Run `cloudfield member list`. Match the login to the member ID. For a
   missing member or an admin, ask a super admin.
2. Run `cloudfield workspace grant <workspace> <member-id>`. Check for
   `granted` and the correct IDs, then confirm with
   `cloudfield workspace access <workspace>`.
3. Have your teammate check the list again or choose **Home → Check workspace access**.
   When the project appears, [work together](#work-together).

### Invitation details

| Task or message | What to do |
| --- | --- |
| Invite from the CLI | `cloudfield invite --github dana --role collaborator --workspace web` prints the invitation, expiry and link. Repeat `--workspace` for more. Use `--email` with the verified primary GitHub address instead of `--github` for email. |
| Cancel unused access | Get the ID from `cloudfield invite list`. `cloudfield invite revoke <invitation-id>` disables both the link and sign-in through that invitation. Check for `revoked invitation`. Admins manage only their own invitations. |
| `your login and email were last confirmed over 24 hours ago; open this edge in a browser to confirm them, then retry` | Sign in again at the edge. Login and email matches require GitHub confirmation within 24 hours. Choose **Sign in again** if the server is missing. |
| `is invited to this server; open the invitation link the admin sent, or run: cloudfield link <link>` | Use the link. Account links, previously removed accounts and reused identities can require it even when **Join** appears. |
| `the invitation link is not valid for this server: wrong, revoked or expired; ask the admin for a new one` | Check the server. Replace a used, revoked or expired link. |
| `the server failed while admitting this device` | Retry the same link. Membership may already exist. If it fails again, an operator checks `sudo journalctl -u cloudfield-server \| grep 'sshd: edge admission failed'` on the server. |

Sign-in uses the newest eligible invitation and leaves older ones open.
A matching link to an existing member blocks joining by sign-in alone,
even if another member created it. It grants nothing without its secret.
A login or email still recorded for a different GitHub account on a
member or device also requires the link. GitHub logins can change hands.
Recheck the account before inviting again, especially after removal or
edge deletion clears those records.

Removing a member, unlinking an account or deleting it at the edge clears
open new-member invitations matching its recorded login or email. Links
to existing members still need their secret. The removed account needs
a link to rejoin, even under a different login. Joining by link clears
that restriction. Cloudfield checks the issuer's authority again at join.

### Link or merge sign-ins

**Only open an account link you made yourself or one a super admin sent
to restore your access.** Opening it binds your GitHub account ID to the
named member without another confirmation. Your device joins as that
member. Never send your own account link as an invitation.

#### Add your GitHub account

1. Choose **Profile → Sign-ins → Link a GitHub account** or run
   `cloudfield member link --github dana`. Replace `dana` with your login.
2. Open the link while signed in to that GitHub account. Check
   `cloudfield member identities <member-id>`. Matching names or email
   addresses alone never link accounts.

A new link replaces the member's open link and expires in seven days.

#### Restore a teammate's access

Only a super admin can link an account for someone else from the client.

1. Confirm your teammate's GitHub username with them. On your linked
   computer, run `cloudfield member list` to find their member ID.
2. Replace `dana` with their username and `<member-id>` with their ID.
   Check both before running
   `cloudfield member link --github dana --member <member-id>`.
3. Send the link privately to that person. They join when they open it
   signed in as that GitHub user. The audit records both members.

To prepare the command in **Members**, choose **Attach** if the row
says **Can't sign in**. For a pending member, choose **Attach GitHub account**
under **Needs an admin**. Enter their GitHub username.
**Decline** removes the pending member.

A member with only an SSH key cannot sign in. Existing tailnet logins
work while `tailnet-sign-in` is on. Link GitHub before turning it off.

#### Recover access from the server

Root can create a link without a server role. **Cloudfield does not log this action in its audit history.**

1. Run `sudo cloudfield-server edge status` on the server. If the edge
   is off, [turn it on](edge.md#turning-it-on) first.
2. If the server is unclaimed, use an existing admin's ID with
   `sudo cloudfield-server edge claim-code --admin <admin-id>`.
   Have that admin [claim the server](edge.md#console-recovery).
   Check the owner again. If this restored your access, stop here.
3. For a claimed server, verify the member ID and GitHub login. Run
   `sudo cloudfield-server member link <member-id> --github dana` on the server.
   Keep the link private. Open it as the intended account on your computer.
4. For `not a member of this server`, wait about a minute for the edge to
   receive the link and try again. Check `cloudfield member identities <member-id>`.

#### Merge your own sign-ins

**Merging two members is permanent.** The survivor takes the sessions,
schedules, devices and accounts. The lower role wins unless an admin side
requests its own role with `--keep-admin`. You must keep a super admin and
an admin role for any workspace owner. Transfer workspaces first if necessary.

Before merging, check both sign-ins.

- Have the person in control approve or deny queued steering requests in
  each session. If a handoff is still publishing, retry in a minute.
- Save your work. Run `cloudfield terminal stop` on each sign-in with
  an Environment terminal.
- Check `cloudfield sessions` for running or starting sandboxes. Once
  started, use `cloudfield free <session-id>` to save work and remove the
  sandbox. Open sessions without one rebuild under the survivor.

1. Run `cloudfield member merge start` on the first sign-in. Keep the code private.
2. Within ten minutes run `cloudfield member merge <code>` on the second.
   Use `--keep <member-id>` to choose whose settings survive. Check what
   you'll lose before confirming. `--yes` skips confirmation.
3. On the first sign-in, review and confirm with `cloudfield member merge accept`.
   Check `cloudfield member merges` and `cloudfield agent logins`.

Cloudfield copies [conversation files](privacy.md#agents-conversation-files)
without overwriting existing ones. Added logins follow the survivor's own,
keeping automatic switching. Name collisions get `-2`, `-3` and so on within
32 characters. If a [VM login's files stay behind](https://github.com/cloudfield-ai/cloudfield/issues/1945),
remove and add the login again. On the server protect
`<data-dir>/merged/<merge id>/home` and the adjacent `signing-key`.
Both can hold credentials. Remove the archive only after checking recovery.

### Remove access

Check `cloudfield member list` and `cloudfield member identities <member-id>` first.
Choose the narrowest action and check those lists again.

| Consequence | Command on your computer |
| --- | --- |
| Disconnect one GitHub identity, revoke its devices, remove its connectors and cancel matching new-member invites | `cloudfield member unlink <member-id> github:<user-id>` |
| Remove a tailnet login and disconnect its sessions and dashboard streams | `cloudfield member unlink <member-id> tailnet:<login>`. You cannot remove your only sign-in. A super admin can remove another person's. |
| Close connections and delete the member, sign-ins, connectors, environment, added logins, private signing key and associated invitations | Super admin only. Transfer owned workspaces first. For `in use`, review and remove remaining sessions, schedules and [web request triggers](web-requests.md#change-or-remove-a-trigger) before `cloudfield member remove <member-id>`. |
| Change the edge owner to an admin or super admin with a linked GitHub account | Super admin only. Run `cloudfield member transfer <member-id>`. |

`cloudfield logout` closes relayed connections. Direct and tailnet access can
last until the [device lease](edge.md#device-lease) expires 24 hours after
the last edge connection. [Revoke the key](#devices) to block it now.

### Single sign-on

Cloudfield checks GitHub accounts and server membership. An identity
provider can control new sign-ins through managed GitHub accounts.
Suspending an account there leaves existing devices, tailnet logins
and connectors active. [Remove access on the server](#remove-access).

## Roles

| Server role | Where it applies | What you can do |
| --- | --- | --- |
| `super_admin` | Everywhere | Administer every workspace, members, roles, session limits, edge and audit history. Update the server and change its release channel. |
| `admin` | Workspaces you own | Manage settings, access, mirrors, templates, schedules and budgets. Delete the workspace. You can also create workspaces. |
| `admin` | Workspaces granted to you | Act as a collaborator. |
| `collaborator` (default invitation) | Granted workspaces | Launch, push, use templates, schedule tasks and add notes. By default you can view, message, steer and stop other members' sessions. |
| `viewer` | Granted workspaces | Read activity, fetch code and view sessions. You cannot launch, push or steer. |

Steering includes terminal input, messages, answering permission prompts
and pausing or resuming work. Only the session owner or a workspace admin
can change protection, hand off or approve root commands. Protection
restricts other members' control and stops idle mail wakes. Check the
lock on the session after `cloudfield protect <session>`. `cloudfield unprotect <session>`
restores workspace policy. Cancelled messages stay cancelled.

| Workspace admin setting | Effect |
| --- | --- |
| `cloudfield workspace settings --workspace web --message-others admins-only` | Restrict messaging, steering and stopping to owners and workspace admins. `everyone` restores collaborator access. See [agent routes](coordination.md#send-a-message) for parent and overlap exceptions. |
| `cloudfield workspace settings --workspace web --questions off` | Disable [owner questions](coordination.md#ask-the-owner-and-keep-working) and deadline defaults. Use `on` to restore them. |

Check `cloudfield workspace settings --workspace web`. For `workspace restricts steer of others' sessions to their owner and admins`, contact the owner.

Admins can list visible non-admins' sign-ins and revoke ordinary devices.
Only you and super admins can change your name, color or Git identity,
unlink sign-ins or revoke your connectors. Only you and super admins can
revoke your device if it claimed the server or a person approved it.
Other members' connectors look unknown.

Only super admins can change roles in **Members** or with
`cloudfield member role <id> <role>`. Check `cloudfield member list`. The last super
admin cannot be removed or demoted. Transfer workspaces before demoting
their owner below admin. Changes apply to live connections. A demotion
can cause `detached: you can no longer control this session`.
Concurrent privileged writes recheck authority. For `-32003` and
`no longer a super admin`, verify the caller's current role. A server
permission failure can read `cloudfield: rpc error -32001: <method> requires the admin role`.
Use `cloudfield audit` for your history. Super admins can see everyone's.

For emergency recovery, a server operator can set the role directly in
the database. Verify the approved member’s ID with `cloudfield member list` before
running `sudo cloudfield-server member role <member-id> super_admin` on the server.
Confirm the new role with `cloudfield member list`.

## Workspaces

An admin or super admin owns each workspace they create. Everyone who can
read it, including agents, can see its publish destination (`origin`).
**Keep credentials out of the URL.** Check `git remote get-url origin`
before linking a clone. Linking can copy the address when the workspace
has none. Rotate any exposed token. Check past timeline entries for exposed
credentials even if the current address is hidden.

1. In the dashboard, open **Manage workspaces → Add workspace → GitHub**.
   Choose a repository you trust. Setup scripts run in session checkouts.
2. Check the branch and publishing destination. Click **Review repository**.
   Compare **Revision** with the commit on GitHub before **Use repository**.
3. Run `cloudfield workspace list` and confirm the owner and role. Check
   the separate push destination with `cloudfield workspace origin --workspace web`.

| Alternative on your computer | What to check |
| --- | --- |
| `cloudfield workspace import ~/code/myproject` | Can push the base to Cloudfield. A matching origin can link an existing workspace. For a name collision use the reported ID or `--name`. |
| `cloudfield workspace import https://github.com/acme/myproject` | Verify the fetched revision before running the printed adoption command. |
| `cloudfield workspace add web --base main` | Creates a local workspace. The base defaults to `main`. Collaborators can push to it until you configure a mirror. |
| `cloudfield link <server-id> --repo ~/code/myproject --workspace web` | Adds the Git remote. A second clone replaces your previous link for this workspace. Check `cloudfield status`. |
| `cloudfield workspace origin --workspace web https://github.com/acme/myproject.git` | Sets the default for new sessions. A later clone cannot replace it. GitHub SSH addresses starting with `git@github.com:` become HTTPS. Use `--clear` instead of the URL to clear it. |

Joined machines use the same destination. A query, fragment or user
information other than SSH user `git` keeps new sessions on the main server.
After such a change a session already elsewhere can resume. A restored
checkout keeps its remote. A fresh one there starts without `origin`.

### Working on branches

Trust the code before launching. Select the starting point in **New session**.
Each session gets a separate checkout. The starting commit stays fixed
while launch waits. Check the branch under Chat or in **Details** for
the starting commit, review base, pull requests and **Cloudfield backup**.

| Goal | Option on `cloudfield session` |
| --- | --- |
| Start from another branch | `--from release/2.4` |
| Name a new branch exactly | `--branch fix/tax` instead of **auto-named** |
| Continue a shared branch on the main machine | `--continue-branch orders` |
| Use an open pull request's head and review target on the main machine | `--pr 42` on an adopted GitHub source. Check the fork. |
| Use a stored backup with the same name as a mirrored branch | Select **Workspace** or use `--from cloudfield/orders --from-workspace`. |

A [carried session](security.md#carried-sessions) restricted to its own
push branch needs a new branch. New automatic names use
[`cloudfield/` by default](coordination.md#name-the-session-branch).
Server-owned branches reject force pushes and deletion. Hidden `refs/cloudfield/`
cannot be pushed or fetched. Git refuses a branch that blocks nested names.

`git switch` changes the local branch. Cloudfield still saves the current
`HEAD` to the session backup. `cloudfield pull <session-id>` fetches it
into linked clones. **Resume** restores saved work. After a squash merge,
check older local branches for [kept work](failure-handling.md#a-kept-checkout).

**Changes** covers work since launch and excludes separable incoming
base changes. Review earlier PR work on GitHub. In **Changes → Publish…**,
verify the URL and branch. **Push branch** updates the remote. **Open a
pull request** lets you choose the base. New branches target their starting
branch. Continued branches default to push only. If `origin` doesn't match
a PR's head repository, a fresh PR checkout omits it. Verify the head on
GitHub before adding that remote in the session. Fetch and integrate a
teammate's intervening push before retrying. Cloudfield never forces it.

### Source mirror

A mirror fetches a read-only upstream branch. Changing source resets
approval and replaces any deploy key. Revoke the old key at the host.
Connecting a source leaves the publish destination alone.

1. As workspace admin open **Workspace settings → Repository → Choose from GitHub**.
   Choose the repository. Check **Source branch**. This starts new sessions.
   The file browser can still show a different original base.
2. Click **Connect and fetch**. Compare the commit with upstream before
   **Use this commit**. **Review commit** returns to a pending decision.
3. Check **Ready for sessions**. Use **Manage source** to refresh,
   change or disconnect. Check **Publish destination** separately.

| CLI reference | Effect |
| --- | --- |
| `cloudfield workspace mirror configure --workspace web --source https://github.com/acme/myproject.git --branch main --auth github` | Uses your server GitHub login with read access. **Use Git URL** also supports `public` HTTPS or `deploy-key`. Only super admins install keys. Add the generated public key read-only before fetching. |
| `cloudfield workspace mirror refresh --workspace web` | Fast-forwards apply automatically after adoption. Scheduled launches refresh first and stop if that fails. |
| `cloudfield workspace mirror status --workspace web` | For a first fetch or rewritten history, verify the candidate before running the printed `cloudfield workspace mirror adopt` with its generation, commit and `--yes`. |
| `this mirrored base is owned by the upstream; use the configured upstream to update it` | Push upstream and refresh. See [mirror security](security.md#workspace-source-mirrors). |

### Workspace access

A **grant** gives one member access without changing their server role.
Open **Manage workspaces → Access** to check the owner and grants.
Super admins reach all workspaces without grants. **Members → Workspaces**
lets you change access for one person in the workspaces you administer.

| Who and consequence | Command |
| --- | --- |
| Check owner and explicit grants by workspace name or ID | `cloudfield workspace access <workspace>` |
| Owners can grant visible collaborators and viewers. Super admins can grant any member. | `cloudfield workspace grant <workspace> <member-id>` |
| Same authority. Access loss stops active SSH Git transfers. | `cloudfield workspace revoke <workspace> <member-id>` |
| Only super admins can transfer to an approved admin or super admin. The previous owner gets a grant. | `cloudfield workspace owner <workspace> <member-id>` |

Check `access` again. A live session or schedule blocks revocation.
Include handed-off sessions still using that member's home or account.
If a role change removes the home member's access, their live session
stops. Look for `stopped: access ended:` on interrupted Git transfers.

Super admins see everyone. You otherwise see yourself, super admins and
members who own, have access to or have sessions in your workspaces,
including the accounts and homes those sessions use. Admins also see
pending members. Hidden members disappear from lists and attention.
Requests naming them fail like unknown IDs. Invite new people or ask a
super admin for a grant.

#### What an unreachable workspace looks like

`cloudfield: rpc error -32000: store: not found` can mean missing access.
Check with the owner. Lists, searches, events, counts, watches, memory
and Git access hide unreachable workspaces. A session requires access to
**every** repository's workspace. A hidden session may still contribute
to totals for a visible workspace.

A PR wait whose repository no workspace names anymore and its wake reach
only the waiting session's owner and super admins. After deletion, remaining
session events reach super admins only, except the deletion notice for
previous readers. Events about hidden members stay hidden.

### Delete a workspace

**This removes sessions, checkouts, transcripts, templates, budgets and
costs.** Accounts, local clones and upstream remain. Other sessions using
this as an extra repository remain visible only to super admins. Stop
active work and remove schedules first. The owner or a super admin runs
`cloudfield workspace delete web --yes`. Check that `web` disappears from
`cloudfield workspace list`. A refusal names the blockers.

### Push and publish bounds

A **publish** here saves a session's commits in the workspace repository
on Cloudfield. Each bound limits one compressed Git pack. Repository
growth can exceed that size. A publish sends missing objects. VM final
commits count staged objects new to the checkout's HEAD, last copied
HEAD, snapshot and fork point, even if another workspace branch has them.

| Write | Default |
| --- | --- |
| Member push over SSH | 2 GiB |
| Session publish on HEAD change or end | 512 MiB |
| Final commit of a VM's changes | 512 MiB |
| Each VM history copy, even with an unlimited workspace | 4 GiB. Leave 128 MiB free on the data disk. |

**Keep the checkout until you verify the branch.** A refused publish leaves
the tip in place. Closing a session preserves its outcome even if saving fails.

1. Expand **Branch not published** or **N unpublished branches**. Check
   each repository and **Copy error**. On your computer,
   `cloudfield sessions <session-id>` shows `unpublished` and Git's error
   (up to 2 KiB per repository). Scripts read `publish_refusals` with `--json`.
2. Fix the cause below. A running session retries after a bound change.
   Without a sandbox, **Publish again** retries eligible branches for up to
   five minutes. Anyone who can close the session can request this or
   approve an [Assistant card](assistant-actions.md#sessions). Connectors cannot.
3. Check the timeline for the published commit. The warning disappears
   when resolved or when the checkout or repository disappears. Verify
   which happened. `cloudfield republish <session-id>` runs the same retry
   and exits nonzero while any branch remains unpublished.

| Error or state | Recovery |
| --- | --- |
| `remote: fatal: pack exceeds maximum allowed size` | Read Cloudfield's size and bound below Git's error. Reduce the pack or ask the operator to raise the bound. `at least` means counting stopped after 30 seconds or up to two minutes for a VM. Choose a value **above** the reported minimum. |
| `Cloudfield did not publish branch` with a size | Check Chat or **Details → Agent messages**. The inbox warning normally appears once per HEAD and bound. With `--conflict-coordination=false`, check the server log while running. A new bound or HEAD triggers another count. |
| `Cloudfield could not publish commit` | Fix Git's error. At startup and hourly the server retries that exact commit, one retry at a time. Unchanged size refusals avoid repacking while HEAD, bound and branch tip stay fixed. |
| `Cloudfield could not commit the session's changes` | A server checkout retries before publishing. A missing checkout ends retries. |
| Failed VM commit | **Resume** on the VM disk. It may hold the only copy. **Publish again** cannot recover a failed commit. |
| Interrupted save on a joined machine | The main server retries the commit and publish before removing the sandbox. |
| [Kept checkout](failure-handling.md#a-kept-checkout) | **Publish again** skips retained work outside the retry. Resume before discarding anything. |
| `a member moved it` or `a member deleted it` | Reconcile both histories. Keep the checkout until a workspace reference holds HEAD. |

A publish failure normally affects one repository. Releasing a sleeping
VM from a saved tree stops at the first rejected pack or object check and
[parks all checkouts](failure-handling.md#a-parked-checkout). Earlier
publishes stand. Resume to correct the files.

Cloudfield can replace its initial or last published branch tip, even
after an amend, or fast-forward another tip. Cleanup preserves divergent
work and never recreates a deleted branch.

**Operator reference.** Use the server account on the server. The default
installation runs as root. Check the repository path printed in the error.

| Change | Consequence and check |
| --- | --- |
| Set `receive.maxInputSize` | One value replaces **both** defaults for this workspace. Only repository config and its includes count. Use bytes or Git's `k`, `m`, `g` suffixes. `0` removes this bound. Example for a 1 GiB limit after checking the ID, `sudo git -C /var/lib/cloudfield/repos/<workspace-id>.git config receive.maxInputSize 1g`. Read it back with the same command without `1g`. |
| Replace a divergent tip | The proposed `git update-ref` drops other commits from the branch. Inspect `git log <head>..<tip>` in the workspace repository first. Prefer integrating both sides. If replacement is intended, use the printed command with both IDs. Reflog recovery lasts only until expiry. For missing objects, wait for a HEAD change, end publish or cleanup to copy them again. |
| Check a stalled publish | The transfer times out after two minutes without progress. Indexing gets ten minutes. Final commit and publish each get one minute and survive caller disconnect. Check the timeline before retrying. |
| Object rejection | Check `fetch.fsckObjects`, `transfer.fsckObjects` and repository `fetch.fsck.<msg-id>` settings. Correct rejected objects before retrying. |

## Work together

1. Have a collaborator [launch a session](../user-docs/sessions.md).
   Both teammates run `cloudfield sessions`. Find the same ID and owner.
2. Run `cloudfield message <session-id> "What changed?"` if you can steer.
   Check the message banner and `cloudfield timeline <session-id>`.
3. Check **Needs you** for blockers. Answer native plan or permission
   requests in Chat for Enhanced sessions or the terminal for Standard
   sessions. Review a reported success in **Finished** before closing.
   **Turn ended** groups quiet open sessions, above **Finished: review** in
   the sidebar and inside **Finished** on the board. Optional questions
   don't block work. Other people may see **Working** while the owner reviews.

Use `--workspace <name-or-id>` where required if you have several workspaces.
`cloudfield sessions` spans all visible workspaces. A [mention](terminal.md#notes-for-people)
in a note or Enhanced agent message stays in the recipient's **Needs you**
until seen.

| On your computer | What to check |
| --- | --- |
| `cloudfield sessions` | Open sessions, results awaiting review, cleanup and the latest 100 other finished sessions. Check `SANDBOX`, size, `MODE`, `PARENT`, unacknowledged `MAIL` and `OVERLAP`. Use `--all`, `--archived` or `--needs-you` for other lists. Use `--json` for scripts. |
| `cloudfield sessions <session-id>` | Controller, needs, answer commands, held waits and sandbox state. |
| `cloudfield who` and `cloudfield attach --read-only <session>` | See who's online and observe a terminal. Several people can attach. Omit `--read-only` to [take control](terminal.md#session-control) if nobody holds it. |
| `cloudfield message` | Put flags before the session ID. `--attach <path>` adds a file. `--steer` adds input to a supported running Enhanced turn. |
| `cloudfield pause <session>` and `cloudfield resume <session>` | Freeze with memory or thaw. Resume also [reopens ended sessions](failure-handling.md#resuming-an-ended-session), Background as Standard. |
| `cloudfield interrupt <session>` | Stop the turn only in Enhanced or Standard Codex. For other Standard agents use their key in the attached terminal. |
| `cloudfield timeline --workspace web` | History with `--member`, `--type`, `--limit` or `--jsonl`. For agent bodies use [messages](coordination.md#seeing-agent-messages). For polling use [changes](coordination.md#follow-changes-from-a-cursor). |

### Hand off and finish sessions

**Handoff changes ownership and notifications immediately.** The original
home, provider login and charges stay in place. It detaches related
subsessions and [cancels waits](watches.md#session-waits). The recipient
needs access to every workspace. Above server session limits only a super
admin can receive the session.

1. Check the member with `cloudfield member list`. Run `cloudfield handoff <session> <member>`.
   Confirm the new owner in `cloudfield sessions`.
2. Review inherited work before extending Assistant grants. Even after
   handoff back, only the owner can run `cloudfield adopt <session-id>`. This
   includes subsessions it started for you. Adopt separately handed-off
   subsessions individually. Cloudfield audits attempts and refuses
   Assistant and connector calls.

At handoff or finish Cloudfield saves an **evidence packet** with the
objective, revisions, changed files and transcript. It records observations
without proving tests passed. Packets expire after 30 days. New file
content has a 64 MiB limit. Existing workspace objects are free unless
the session runs in a VM, where every file counts. Check the refusal
for large files. A capture failure keeps the checkout and transcript.

| Consequence | Command with stop permission |
| --- | --- |
| Save to the workspace and remove the sandbox. The transcript stays. | `cloudfield close <session> --outcome merged`. Use `completed` without a merge or `abandoned` to abandon it. `cloudfield kill <session>` normally abandons live work. |
| Finish all your results awaiting review | `cloudfield close --all-finished` |
| Save and release the sandbox while keeping the session open, as after 48 hours idle | `cloudfield free <session>`. A message or **Resume** can start a new sandbox. |
| Hide a finished session | `cloudfield archive <session>` |
| Permanently lose work held only in a kept checkout | `cloudfield discard <session>`. Review the loss list before confirming. |
| Stop and delete the session and records. Published branches stay. | `cloudfield delete <session>` |

Check `cloudfield sessions --all` and review [publish failures](#push-and-publish-bounds)
before removing saved work.

If your server offers **Clean up sessions**, open it from **Sessions**.
Choose **Count** or **GB**, enter a target and choose **Select oldest**.
The preview covers your sessions across workspaces. It skips excluded rows
and counts shared data only once its last reference is selected. Adjust the
checkboxes and choose **Review selection** to see the rows and estimate.
Closing a preview removes nothing. Space is freed only after collection.

### Task templates and schedules

A template saves launch choices for one workspace. Workspace admins
manage templates. Collaborators can launch and schedule them. A schedule
starts billable work under its creator's access, with the template as it is
then. An admin who changes the task or the permission changes what the
schedule runs as you.

1. Run `cloudfield agent list`. Replace `AGENT` with a name from the
   `AGENT` column and `web` with your workspace in both steps.
   Check for `template daily-triage` after saving.

   ```sh
   cloudfield template save daily-triage --workspace web --agent AGENT --task "triage new issues"
   ```

2. Schedule it for 06:00 UTC daily. Check `next fire` and the rule in
   `cloudfield schedule list --workspace web`.

   ```sh
   cloudfield schedule set daily-triage "0 6 * * *" --workspace web
   ```

| Option | Behavior |
| --- | --- |
| `--mode`, `--model`, `--effort`, `--budget` | Mode defaults to `background`. Use [supported options](harnesses.md#choose-an-effort). The USD budget here is advisory. |
| `--permission` | `root`, `default` or `isolated`, the [permission tier](security.md#permission-tiers) of every launch from the template. With `default`, a `sudo` command waits up to 10 minutes for you, then fails. For work that needs `sudo` while nobody watches, choose `root`. Saving a template without it keeps its tier. |
| `{{name}}` | Supply defaults with `--param name=value` for unattended tasks. Use **Automations** to fill parameters and launch, or **Insert a template** in a session's message box to insert a draft. |
| Cron | Five fields or an `@descriptor`. Prefix with `CRON_TZ=Europe/Berlin ` for local time. Skipped times and downtime miss a run. Repeated times fire once. The dashboard defaults to your browser zone. |
| Manage | Run once with `cloudfield session --workspace web --template daily-triage`. Use `template list`, `template delete`, `schedule list` and `schedule delete`. Only the creator or workspace admin can replace or delete a schedule. |

To launch a template when a tool such as Sentry or Datadog reports a
problem, see [Launch a template from a web request](web-requests.md).

### Attribution

| What you want to check | Where to look |
| --- | --- |
| Who acted | Check names in the timeline. Colors can be close. `cloudfield member list` shows `COLOR`, `DARK` and `PICK`. **Profile** controls display name, picture and color. Selecting a color can move nearby automatic colors. `cloudfield member color auto` restores automatic choice. See [GitHub image privacy](privacy.md#member-pictures-and-workspace-icons). |
| Commit author | Set **Profile → Git identity** before launch. Agent commits use the launcher's identity. Cloudfield's own commits use the current owner and committer `Cloudfield <cloudfield@localhost>`. The fallback `<member-id>@cloudfield.local` won't verify on GitHub. Use a [verified address](security.md#github-credentials-and-signing-keys). |
| Who steered | Messages can add co-authors. Check `/run/cloudfield/co-authors` inside the session before every commit. Cloudfield adds the trailers to its commits. |

### Conflict radar

Open **Home → Overlaps**. Each row shows a shared file and each session's
additions and removals. Select it to compare edits and bases. **Open in
Changes** opens a diff. **Message the agent** requires steering access.
When bases match, check which base lines both changed. Otherwise compare
manually. The owner filter narrows the files. `cloudfield sessions` shows the first
path and additional file and session counts under `OVERLAP`.

An overlap never blocks work. Failed snapshots hide stale results. Incoming
base changes and extra repositories don't count. **No overlaps** can't
prove compatibility. The Git card checks committed changes against the last
fetched base. A continued branch can push without merging the default.

Agents receive [alerts](coordination.md#overlap-alerts) for competing edits
or conflicts. Check **Activity → Filter → Show → Agent messages** to see
their discussion. Separate tasks need an explicit agreement on shared edits.

### Budgets

A workspace budget checks cumulative reported spend at launch and when
reopening ended sessions. It never stops running work. Unmetered work can
cost money. Deletion leaves recorded spend in the budget.

1. Run `cloudfield budget --workspace web`. Check `cap`, `spent` and
   metering or `no budget set`. Compare `cloudfield cost --workspace web --runs`
   with [Insights](insights.md#understand-usage), which covers a shorter period.
2. As workspace admin choose a USD cap and warning. This example refuses
   new starts at $50 even if an override was previously on.

   ```sh
   cloudfield budget set --workspace web --limit 50 --warn 40 --override=false
   ```

3. Check `cap` and `warning threshold` in the result. The workspace owner
   and super admins can receive [notifications](networking.md#notifications).

| Option | Effect |
| --- | --- |
| `--limit` | Required for a new budget. Zero clears it. |
| `--warn` | Zero disables warnings. |
| `--override` | Allow new starts past the cap until `--override=false`. Check for `override ON`. |

Omitted values stay unchanged on edits.

### Team memory

Review [shared notes and pins](memory.md) before saving project decisions.

## Agent accounts

Use **Agents → Sign in** with your own provider account. Check
`cloudfield account usage` for limits and reset times. Choose a [named login](agents.md#several-logins)
at launch for Claude Code or Codex with `--login work`. Handoff gives
nobody permission to launch new sessions on your account.

### Switch subscriptions mid-session

**Switching replaces the sandbox and stops processes and terminals.**
The checkout, branch and conversation stay. Only the owner can switch
eligible personal Claude Code or Codex sessions in Standard or Enhanced
mode. A named Codex login is launch-only. You cannot switch it or move
it on resume. A handed-off session still using someone else's home is
ineligible.

Open **More → Switch subscription** once a conversation can resume.
Check the login and any disabled choice's reason before confirming.
Check that work continues if a turn or request was pending. Otherwise
send the next message. Without a sandbox the next start uses the saved
choice. For an eligible ended session use `cloudfield resume <session-id> --login <name>`.

### Saved launch choices

Check **Settings → Launch** before quick launch. Devices share your
saved agent, per-agent mode and model, and permission tier. **New session**
saves the tier immediately and agent choices on launch or leaving a blank
task. Quick launch uses the saved choices with no task and allows
subsessions for that session. Saved values grant no authority.

Picking [Permission prompts](enhanced-sessions.md#always-allow) in
**New session** saves a separate choice when the session starts. This
applies to new sessions, including quick launches and scheduled templates.
Clearing agent defaults leaves that choice in place.

Replace stale choices yourself. A member merge keeps the survivor's
settings. The Assistant and connectors can fill in missing launch options.
The Assistant needs approval to save changes. See the
[gateway reference](local-gateway.md#saved-launch-choices) for API calls.

## Subsessions

A **subsession** is a task an agent starts in a fresh context with a
separate branch and checkout. Use one for an independent review or a task
that needs another agent. The **parent** session receives the result.
Check **Subsessions** or `cloudfield sessions` under `PARENT`.

The subsession inherits your account, environment, secrets, permission
tier and repositories, including extra ones. It starts from the parent's
last commit without its transcript or uncommitted edits. The agent can't
choose a login. A handed-off parent still running on the launcher's home
cannot start one. Subsessions can use subagents but cannot start subsessions.

Use a Standard or Enhanced parent that wakes on mail. Background and
Standard Antigravity cannot start subsessions. Antigravity children run
in Background.

| Event | What to check |
| --- | --- |
| Mail for Standard Copilot, Gemini or Cursor | A controller gets 45 seconds before a [typed wake](harnesses.md#typed-wake). Controlled subsessions wait for release. |
| Result | Success or failure goes only to the parent. Questions for people still reach them. |
| No progress | The parent hears about quiet work after an hour or errors after a minute. Check [recovery by state](coordination.md#subsessions). |
| Completion | A result leaves the child open. The parent must collect and end all open children before reporting success. Opening another delays review until it ends. |
| 48 hours idle | Cloudfield can release the sandbox. Parent mail can restart it. |
| Handoff | Parent and child detach. Check for `(detached)`. |
| Parent closes | Attached children stop and close. Cancelling a child from its parent ends it as `completed`. |
| Resume | Resume with a live parent to report again. After the parent ends, use `--on-its-own` to detach permanently. |

### Turn subsessions off

Subsessions default to on. Turning them off blocks queued starts.
Running subsessions continue. Use **Settings → Subsessions** or
`cloudfield subsessions off`. Check `cloudfield subsessions`. Restore with
`cloudfield subsessions on`. To stop running work, use the parent's
**Subsessions** section or `cloudfield kill <session-id>`.

### Choose the agents subsessions use

| Scope | Action and check |
| --- | --- |
| All your sessions | **Settings → Subsessions → Subsession agents** or `cloudfield subsessions off --agent <name>`. Changes apply immediately, including queued choices. Check `cloudfield subsessions`. Replace `off` with `on` to restore. |
| One session | Use **More → Allow subsessions**, the launch checkbox or `--children off` at launch. Only the owner can enable it. An admin can disable it. Handoff voids the override. |
| Resume | A disabled choice blocks switching to it with `--login` while the parent is open. The recorded login can still resume. Check `subsession options` inside the parent for `off`. |

### Limits and usage

As workspace admin, use `cloudfield workspace settings --workspace web --child-max-live 8`.
Check `subsessions` in the result. The default is 8 busy subsessions per
parent, range 1–64. Extras queue oldest first. Reported or human-waiting
children free slots. A parent woken by other mail can work alongside them.
The [budget](#budgets) applies at queue and start. Running work can exceed it.

Check `cloudfield subsessions <session-id>` for combined spend by paying account.
Each session counts once. Unmetered sessions make totals lower bounds.
Deleting a subsession reduces the parent total only. Workspace totals
and `cloudfield cost` keep the spend.

## Limits

Extra [repositories](agents.md#work-across-repos) share the primary
workspace's environment, account and budget. Grants have no custom roles.
Check [access](#workspace-access) to each before launch.
