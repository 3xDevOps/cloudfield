# Running Cloudfield with a team

Invite a teammate to a **workspace** (one repository and its settings) and
follow the same **session** (one coding agent working on a task). Each person
is a server **member**. Their role controls what they can do. A workspace
grant gives them access to a particular repository.

## Join the server

These steps use v0.10.0 with GitHub sign-in through the **edge**, a relay
that both computers and the server connect to. Already invited? Skip to
[Join with your invitation](#join-with-your-invitation). Using Tailscale or
a one-time code? [Choose your connection](networking.md#which-path-to-use).

### Invite a teammate

1. As the admin, start with a [running server and a workspace](quickstart.md).
   Run `cloudfield workspace list` to find the workspace name.
2. Open **Members** > **Invite…** and use **Account**. Enter the teammate's
   **GitHub login** or their verified primary **Email** on GitHub. Choose
   **Collaborator** to work together or **Viewer** for read-only access.
   Select the workspace and click **Invite**.
3. Use **Copy link** and send the link privately to your teammate.
   Cloudfield shows it once. It expires after 7 days.

For the CLI, substitute the GitHub login and workspace name in
`cloudfield invite --github <login> --role collaborator --workspace <workspace>`.
Send the printed invite link. Use `--email <address>` in place of
`--github <login>` for email, and repeat `--workspace` to grant more than one.
To cancel an unused invitation, find its ID with `cloudfield invite list`
and run `cloudfield invite revoke <invitation-id>`.

An admin can invite a collaborator or viewer into one or more workspaces
they own. A super admin can invite any role, including `admin` and
`super_admin`, and can choose any workspaces or none.

### Join with your invitation

1. [Install the client](quickstart.md#1-install) on your computer.
2. If your team runs [another edge](#another-edge), use its sign-in steps
   below. Otherwise open the link and sign in with the invited GitHub account
   and select **Join** in the desktop app. In a terminal, run
   `cloudfield login`, then `cloudfield link '<invite link>'`. Replace
   `<invite link>` with the whole URL and keep the quotes. A server ID
   alone cannot redeem your invitation. On Windows, run
   `aether.exe link '<invite link>'` in PowerShell so the link reaches
   the CLI without passing through a command wrapper.
3. If you see `waiting for an admin`, leave the command running while your
   admin [approves this device](#devices). The command retries automatically.
4. Once linked, [check your workspace](#check-your-workspace).

If the link expired or was revoked, ask your admin for a new one. If you see
`open this edge in a browser to confirm them`, sign in to the edge again.
The server checks the login or email against a GitHub sign-in from the last
24 hours.

### Another edge

For a self-hosted relay on v0.10.0, confirm its address with your admin.
Replace `https://edge.example.com` with that address in these commands.

- Run `cloudfield login --edge https://edge.example.com`. To redeem an
  invitation, use the complete link as in step 2. The link already names
  the edge, so omit `--edge` from that command.
- For an existing member on another laptop, use
  `cloudfield servers --edge https://edge.example.com`, confirm the ID and
  run `cloudfield link <server-id> --edge https://edge.example.com`.

### Devices

Each client installation has its own key.

**v0.10.0.** The server's `edge-access`
setting determines what happens when a new member joins. With `account`,
the invited account can use the device immediately. With `approved-devices`,
each new device needs approval.

**Inviting admin or super admin.** Check the account, role, device label and
key fingerprint with the teammate. Choose **Approve** on the device's
**Needs you** card. Or run `cloudfield device list` from an approved
computer, then `cloudfield device approve <device-id>`. Check the details
and answer `y` at `approve it? [y/N]` only if they match.

**Another laptop.** For [another edge](#another-edge), use its address
as shown above. Otherwise run `cloudfield login` with the same account, then
`cloudfield servers`. Confirm the server ID with your admin and run
`cloudfield link <server-id>`. If approval is required, approve from your
existing device or ask your admin, then retry the link command. If the
only super admin has no approved device and sees an approval code, they
can run `sudo cloudfield-server device approve <code>` on the server.

From another linked device, run `cloudfield device revoke <device-id>`.
If you revoke the device you are using, the connection can end before
you see the result. Check `cloudfield device list` on another device.
To remove a person, see [Remove access](#remove-access).

**Developer nightly.** Devices sign in without approval. Use **Sign out**
in **Profile → Sign-ins** or on a member's row in **Members**. On your
computer, `cloudfield device list` shows your devices. Admins also see the non-admin members
they manage. Super admins see everyone's devices. Use `cloudfield device revoke <device-id>` to block a
key and close its connections. On the server, `sudo cloudfield-server device review`
lists devices and lets you revoke them.

### Check your workspace

Run `cloudfield workspace list` on both computers. Look for the shared
workspace under `NAME` and your access under `ROLE`. If it is missing
or you see `no workspaces`, ask the workspace owner or a super admin to
grant access.

The owner runs `cloudfield member list` to find the teammate's ID,
`cloudfield workspace grant <workspace> <member-id>` to grant access and
`cloudfield workspace access <workspace>` to verify it. If the teammate is
missing or is an admin, ask a super admin. Check the teammate's workspace
list again, then [work together](#work-together).

**Developer nightly.** After the owner grants access, choose **Check
workspace access** on the board or **Check again** in Repository.

### Developer nightly sign-in

Nightly builds track `main` for fast iteration. After GitHub sign-in, choose
**Join** under **Your servers**, verify the server ID with the admin and
select **Trust and join**. No separate device approval is needed. The
following sign-in reference and `cfd` examples cover nightly builds.

While an open link to an existing member (`cfd member link`, or `sudo
cfd-server member link`) names the same login or email, signing in joins
nobody and the teammate needs the invite link. Any member can link a login or
email to their own member, so such a link can delay another person's join by
signing in; it gives nobody access, and the invite link still works.

An invitation expires after 7 days, and an invited login or email matches only
within 24 hours of the teammate's last GitHub sign-in at the edge. A teammate
whose last sign-in is older does not see the server yet: the app says
`You have an invitation to a server. Your GitHub sign-in is over 24 hours old,
so sign in again to see it.` with **Sign in again**, and `cfd servers` says to
sign in again with `cfd login`. If you see
`open this edge in a browser to confirm them`, open any edge page to sign in
again. List and revoke invitations with `cfd invite list`
and `cfd invite revoke <invitation-id>`. When two open invitations name the
same account, joining takes the newest and leaves the other open. Removing the
member, unlinking the account from it or deleting the account at the edge
deletes the open invitations that add a new member and name a login or email
the server recorded for the account. After that the account joins again only
through an invitation's link, whatever login or email the invitation names;
joining by a link clears this. An invitation that links the account to an
existing member stays open: it takes its link's secret. When a member
identity or device on the server still records the invited login or email under
another GitHub account, joining needs the link: a GitHub login can be renamed
and taken by someone else ([edge.md](edge.md#what-an-attacker-can-do)).
Removing that member, or deleting their account at the edge, forgets the
record, so check the login before you invite again.

| Error | Meaning |
| --- | --- |
| `<account> is invited to this server; open the invitation link the admin sent, or run: aether link <link>` | Joining needs the link: the server is older than this release, the invitation links an account to an existing member ([Link or merge sign-ins](#link-or-merge-sign-ins)), an open link to an existing member also names the account's login or email, the server let the account go (its member removed, the account unlinked, or deleted at the edge), or a member identity or device on the server still records the login or email under another account. For a removed member, or an account deleted at the edge, the app still shows **Join** |
| `the invitation link is not valid for this server: wrong, revoked or expired; ask the admin for a new one` | The link was used, revoked or expired |
| `the server failed while admitting this device. Connect again; if it fails again, an admin finds the reason in the server log: sudo journalctl -u aether-server \| grep 'sshd: edge admission failed'` | A server error, such as a busy database, while the server checked the device. It can come after the join was accepted: the member then exists, and running `cfd link '<invite link>'` again admits the device. The server logs the error at `WARN` as `sshd: edge admission failed` |

### Link or merge sign-ins

One person can reach the server through a tailnet login and GitHub accounts.
They join one member only through an explicit step, never by matching emails
or names. Add a GitHub account to your own member with **Profile → Sign-ins →
Link a GitHub account** or `cfd member link --github dana`. Open the link it
prints while signed in with that account: the account is bound to your member
and the device joins as you. A link binds the account that opens it to the
member it names, with no confirmation: open only a link you made yourself, and
never send your own link to someone else as an invitation.

A member who signed in only with an SSH key before GitHub sign-in can no
longer sign in at all. A member who joined by a tailnet login, which a release
before this one allowed, still signs in with it while `tailnet-sign-in` is on,
and a later release will require a GitHub account. The server lists both
when it starts, and `sudo cfd-server edge status` lists them too, under
`cannot sign in` and `sign in by a tailnet login alone`. A super admin sees
the first at the top of **Members**, each marked **Can't sign in**. Link each
a GitHub account to keep their member, its sessions and workspaces; a tailnet
member can run `cfd member link --github <login>` themselves. A super admin
does it from any sign-in, and **Attach** on the member's row gives the command:

```sh
cfd member link --github dana --member <member-id>
```

A server from before GitHub-only sign-in would link the account to you
instead, so the CLI stops first with `--member: server <version> links an
account only to your own member; update the server with cfd server update`.

Or on the server itself, which also works for an admin who can no longer sign
in:

```sh
sudo cfd-server member link <member-id> --github dana
```

Both print the same kind of join link, valid for 7 days, and replace the
member's open link; send it to the member. From a sign-in, only a super admin
links another member, and the audit history records who made the link and the
member it names, not the GitHub login. The console command needs root on the
machine, not a role, and leaves no audit entry. A link from the console
reaches the edge when the running server next reads the database, within about
a minute; until then the edge refuses it with `not a member of this server`.
Open it while signed in as `dana`: that sign-in binds the account to the
member, and admits a member still pending from a release that let a tailnet
login join. **Members** lists such a member under **Needs an admin**, where
a super admin finds **Attach GitHub account** and **Decline**, which removes
the member. Nothing is bound before the link is
opened: the server keeps an account by its GitHub user id, which the login
does not give, and a login can be renamed and taken by someone else. Both need
the edge on, and the console command refuses while the edge has not recorded
the server; claim it first with `sudo cfd-server edge claim-code --admin
<member-id>`.

Someone who already became two members can merge them. Run `cfd member merge
start` on one sign-in, which prints a code valid for 10 minutes. On the other,
run `cfd member merge <code>` (options `--keep <member id>`, `--keep-admin`,
`--yes`), then `cfd member merge accept` back on the first. Both show what is
discarded before you confirm. The survivor takes the other member's sessions,
schedules, devices and accounts, and the lower of the two roles. The absorbed
member's home moves to `<data-dir>/merged/<merge id>/home` and their private
signing key to `signing-key` beside it. Their agents' conversation files are
first copied into the survivor's home, replacing nothing there
([privacy.md](privacy.md#agents-conversation-files)). Their added Claude Code logins
([agents.md](agents.md#several-logins)) move to the survivor after the
survivor's own, off for shares and with their Automatic switch as it was, so the survivor's sessions can move onto them;
check `cfd agent logins` afterwards. A login signed in again on a
server that runs sessions as VMs is listed for the survivor but its files
stay with the absorbed member, so launches on it fail until it is removed
and added again ([#1945](https://github.com/3xDevOps/cloudfield/issues/1945)). A name the survivor already uses
gets the first free suffix, `-2`, `-3` and so on, the name cut to fit 32
characters. Both hold credentials, so remove the
directory with `sudo rm -r` once nothing in it is needed. A merge is
refused, with the reason, when either member is pending or has a terminal,
or an open session that holds a sandbox or is starting one. The refusal
names the sessions and `cloudfield free <session-id>`, which keeps a
session open without its sandbox
([Free a sandbox now](failure-handling.md#free-a-sandbox-now)); an open
session with no sandbox moves to the survivor and builds its next sandbox
as the survivor's. It is also refused when the merged role would be below
admin and either member owns workspaces: reassign them with `cfd workspace
owner <workspace> <member-id>`, or keep the admin role with `--keep-admin`.
Nothing undoes a merge.

### Remove access

A member's access is their GitHub accounts, the devices signed in with them,
and, for one who joined by tailnet login before GitHub sign-in, that login,
so take access away on the server, which checks it on every connection:

- `cfd member remove <id>` deletes a member, their environment, their added
  Claude Code logins, their private signing key and the open invitations
  that name their GitHub accounts and add a new member, and closes their
  connections.
- `cfd member unlink <member-id> github:<user id>` unbinds one GitHub account,
  revokes the devices that signed in with it and deletes the connectors its
  sign-in authorized and the open invitations that name it and add a new
  member. The member stays.
- `cfd member unlink <member-id> tailnet:<login>` removes the member's tailnet
  login and closes the connections it signed in, the server-hosted dashboard's
  open streams included. A member cannot remove their own only sign-in; a
  super admin can ([networking.md](networking.md#who-is-let-in)).
- `cfd device revoke <id>`, or `sudo cfd-server device review` on the machine,
  refuses one device key everywhere. The account can sign in again on another
  device.
- `cfd invite revoke <id>` ends an invitation nobody used yet: signing in no
  longer joins, and its link stops working.
- Signing out at the edge (`cfd logout`, or the edge's Devices page) closes
  the device's relayed connections. Its key still reaches the server's direct
  and tailnet addresses until its lease runs out, 24 hours after its last
  connection through the edge ([edge.md](edge.md#device-lease)), or until it
  is revoked on the server.

`cfd member remove` fails with `in use` while sessions or schedules still belong
to the member. Delete those first. It is also refused while the member owns
workspaces, with an error that names them and the command to reassign them
(`cfd workspace owner`, [below](#workspace-access)). Only super admins remove
members. Only a super admin runs `cfd member transfer <member id>`; it makes
another admin or super admin the server's owner at its edge.

### Single sign-on

People sign in with GitHub, and Cloudfield has no identity provider settings
of its own, so an identity provider protects the server only as far as it
protects the GitHub accounts you invite. With GitHub Enterprise Managed
Users, your provider, such as Okta or Microsoft Entra ID, creates those
accounts and suspends them; an ordinary GitHub account answers to GitHub
alone. Cloudfield never asks your provider: it admits the accounts
invited, and the members bound to them.

Where your provider controls the accounts, suspending someone there stops
their new GitHub sign-ins, not what is already signed in. Their devices
(which also work on the direct SSH port and over the tailnet), a tailnet login
their member joined by before GitHub sign-in, and ChatGPT or Claude
connectors stay open. Remove the member to close them all:

```sh
cfd member list                 # their member id
cfd member remove <member-id>   # deletes their devices, GitHub sign-ins and connectors
```

It fails with `in use` until their sessions and schedules are gone
([Remove access](#remove-access)).

## Roles

A member has one server role. Where that role applies depends on the workspace:
a role is never wider than the workspaces the member owns or was granted
([Workspace access](#workspace-access)).

| Role | Where | In those workspaces |
| --- | --- | --- |
| super_admin | Every workspace | Everything an admin does, in all of them. Also members, roles, `cfd server update` and the release channel, run limits, the edge and audit history of everyone |
| admin | Workspaces they own | Everything: settings, budgets, templates, schedules, mirrors, delete, and granting members |
| admin | Workspaces they were granted | Acts as a collaborator |
| collaborator (default) | Workspaces they were granted | Launch sessions, push, use templates, set schedules, add memory notes; view, message, steer and stop others' sessions |
| viewer | Workspaces they were granted | Read the feed; view sessions; cannot launch |

Steering a session means typing into its terminal, messaging its agent, answering
its permission prompts and pausing or resuming it. Pushing means writing to the
workspace's git repository. Everyone who joins is a collaborator unless invited
otherwise, so teammates can message and stop each other's agents in a shared
workspace with no setup. Every such act is recorded in the workspace timeline
with who did it.

Only a super admin changes a role or removes a member, with the role select
and the trash button on the member's row in **Members**, and only a super
admin admits a member a tailnet login left pending, by linking it a GitHub
account. An admin may revoke a
device of a member below admin, and may list the sign-ins of a member below
admin. Renaming, recoloring or setting the git identity of another member,
revoking their device that claimed the server (or that a person approved
under an older release), unlinking their sign-in or revoking their connector
is for that member and super admins only. An admin revokes
only invitations they created. Another member's connector fails as an
unknown connector id.

```sh
cfd member role <id> super_admin|admin|collaborator|viewer
sudo cfd-server member role <id> super_admin   # on the server
```

`cfd-server member role <member-id> <role>` writes the role straight to the
server's database, like `cfd-server device review`. Use it from a script or
to restore a locked-out server. The role applies to connections that are
already open: a demoted member's live attach drops with `detached: you can no
longer control this session`. A removal, role or owner change, grant,
revocation or session limit change that was already running re-reads
its caller's role as it writes, so a demotion landing first refuses it with
`cloudfield: rpc error -32003: store: conflict: member <id> is no longer a super
admin` (or `... no longer an admin`, `... no longer administers workspace
<id>`). Member removals and role changes,
account shares and connector writes are kept in the audit history; `cfd
audit` shows yours, or everyone's to a super admin
([connectors.md](connectors.md#audit-history)).

The last super admin cannot be removed or demoted. A member who owns workspaces
cannot be removed or demoted below admin until a super admin reassigns the
workspaces. Commands your role may not run in a workspace fail the way an
unknown workspace does ([below](#what-an-unreachable-workspace-looks-like)); a
command no workspace can allow fails with `cloudfield: rpc error -32001: <method>
requires the admin role`.

### After an upgrade

A server that predates workspace access migrates once, when it first starts the
new version:

- The earliest approved admin becomes the super admin and owns every existing
  workspace.
- Every approved member, other admins included, keeps every workspace as a
  grant, so nobody loses access. Members still pending get no grants.
- Other admins keep the admin role but administer no existing workspace: in
  one they don't own they act as a collaborator, with no settings, budget,
  grants or delete. The super admin hands each workspace to its admin with
  `cfd workspace owner <workspace> <member-id>`, and trims access with
  `cfd workspace revoke`.
- Invitations created before the upgrade carry no workspaces: whoever joins
  with one gets no grants until an owner or super admin grants them.

A server with no approved admin before the upgrade gets no super admin. Every
member keeps their access, but nobody can administer the server until you
promote an approved member on the server itself. Find their member id with
`cfd member list` from that member's own sign-in, then run:

```sh
sudo cfd-server member role <member-id> super_admin
```

To limit who can control sessions:

```sh
cfd protect <session>                                    # owner and admins only
cfd workspace settings --message-others admins-only  # every member's sessions
cfd workspace settings --message-others everyone     # the default
```

A refused member sees `workspace restricts steer of others' sessions to their owner
and admins`. `cfd unprotect <session>` lifts a protection. A lock marks a
protected session in the sidebar, on the board and in the lanes, and closing
one lists the protection among its close warnings.

A workspace admin decides whether sessions may ask their owner a question and
keep working, with a default taken at a deadline
([coordination.md](coordination.md#ask-the-owner-and-keep-working)):

```sh
cfd workspace settings --questions off   # on is the default
```

## Workspaces

A workspace is a repository plus its settings. Sessions, the activity feed,
templates, schedules, costs and the budget all belong to one. A
session and its shells use the launching member's saved image, or the server's
standard image ([environments.md](environments.md)).

An admin or super admin creates a workspace, and owns it. In the dashboard, open **Manage workspaces** from
the workspace selector, select **Add workspace**, choose **GitHub**, pick a
repository you can read and accept its first revision. From the CLI:

```sh
cfd workspace import ~/code/myproject
cfd workspace import https://github.com/acme/myproject
cfd workspace add myproject [--base <branch>]
```

`import` and `add` refuse a name already in use and print its id.
`cfd workspace list` prints each workspace you reach with its `OWNER` and
your `ROLE` there.

Each member links their own clone, which adds an `aether` git remote.
`cfd workspace import <path>` links a clone whose `origin` matches the
workspace's publish destination; otherwise run
`cfd link <server id> --repo ~/code/myproject --workspace myproject`. The
client keeps one linked clone per workspace: linking another clone of it
replaces the first, and `cfd status` lists them.

Session branches belong to the server and cannot be force-pushed or deleted:
`<prefix><name>` for new sessions, under the workspace's
[branch prefix](coordination.md#name-the-session-branch), `cloudfield/` by
default, whose agent names the branch; the exact name a
person gave at launch;
`cloudfield/run-*` for sessions from before that; and `aether/run-*` for
sessions created before the rename and in a workspace whose repository has a
branch named `cloudfield`. The server recognizes a session branch by a hidden
marker it writes beside the branch, `refs/aether/owned/heads/<branch>`, in the
same ref transaction that creates, renames or claims the branch and again
whenever a publish moves it; branches made before the marker existed are
recognized by the two `run-*` name patterns. A session's rename moves only
its own branch, to a name no ref holds. Pushes cannot write `refs/aether/` and fetches do not see it. Every
other branch behaves like a normal git remote, except that git refuses a
branch named `cloudfield` or `aether` once session branches under that name
exist, in the server's repository or in the publish destination.
`cfd pull <session>` brings a session's branches into the linked clones.

Switching branches with `git switch` inside a session changes the local
branch, not the name on the server. Cloudfield publishes the current `HEAD`
to the same workspace branch. After a squash merge, the previous local
branch may still point to the original commits. [Checkout cleanup](failure-handling.md#a-kept-checkout)
checks those commits separately.

| Setting | Default | What it does |
| --- | --- | --- |
| Base branch | `main` | Default starting point for new sessions. Set with `--base` at creation |
| Publish destination (**Publish changes to**) | The `origin` of the first clone linked | The default `origin` for session checkouts. A PR checkout only takes it if it matches the PR's head repository |
| Source mirror | Off (local-only) | Follows an upstream repository read-only |
| Message-others policy | `everyone` | Whether collaborators can message and stop each other's sessions |
| Session branch prefix | `cloudfield/` | Starts the branch names of new sessions. Set with `--branch-prefix` ([rules](coordination.md#name-the-session-branch)) |

A session can also check out other workspaces beside its own; see [Working across
repos](quickstart.md#working-across-repos). The launcher must reach every one of them.

A later clone that points elsewhere does not overwrite the publish destination.
Check the destination for a workspace named `myproject` on your computer.

```sh
cloudfield workspace origin --workspace myproject
```

Changes apply to new sessions. Replace the example workspace and repository
with yours before running either command.

| Action | Command |
| --- | --- |
| Set the destination | `cloudfield workspace origin --workspace myproject https://github.com/acme/myproject.git` |
| Clear it | `cloudfield workspace origin --workspace myproject --clear` |

A `git@github.com:` address is stored as its HTTPS form, because sessions can
authenticate over HTTPS only.

### Push and publish bounds

Each workspace's repository on the server is
`<data-dir>/repos/<workspace-id>.git`. Branches in it are never deleted, so
two bounds cap the compressed pack one write sends it. Both are set with
git's `receive.maxInputSize` and limit the bytes one write sends, not how
much the repository grows, which can be more, as when git completes a thin
pack with objects the repository already holds.

| Write | Default bound |
| --- | --- |
| A member's `git push` over SSH | 2 GiB |
| A session publishing its branch, which happens each time its HEAD moves and when it ends | 512 MiB |
| The server's final commit of a VM session's changes (`session-runtime vm`) | 512 MiB |

Over its bound, a push prints git's refusal, then the pack's size, the bound
and the command that raises it. git's own lines name no size for a push of
fewer than `receive.unpackLimit` objects (100 by default), as below, which it
unpacks; a larger push, which it indexes, can show one there. The server
reads the rest of the refused pack to count it, for at most 30 seconds; a
count cut short reads `at least <size> bytes`:

```
remote: fatal: pack exceeds maximum allowed size
error: remote unpack failed: unpack-objects abnormal exit
To <remote>
 ! [remote rejected] HEAD -> main (unpacker error)
error: failed to push some refs to '<remote>'
cloudfield: this push's pack is <size> bytes, over 2147483648 bytes (2 GiB), the bound on what one push sends to this workspace. To raise it, an operator runs on the server:
  sudo git -C /var/lib/aether/repos/<workspace-id>.git config receive.maxInputSize <bytes>
```

A refused publish or commit leaves the branch where it was and the commits
in the session. The agent gets the refusal in its inbox, and the session's
page shows it in Chat and under Details' **Agent messages**, once per
published tip and bound, and once more after a server restart if the size
changed. The size is counted as for a push, except that a pack a VM sends
is counted for at most 2 minutes, and counted again only for a new HEAD or
bound:

```
Cloudfield did not publish branch cloudfield/run-<task>-<id>: its new commits are <size> bytes, over 536870912 bytes (512 MiB), this workspace's bound. The commits stay in the session; the next publish after the bound is raised carries them. To raise it, an operator runs on the server:
sudo git -C /var/lib/aether/repos/<workspace-id>.git config receive.maxInputSize <bytes>
```

With `--conflict-coordination=false` the server writes to no session's
inbox: the agent cannot be told, and while the session runs the refusal is
only in the server log. While the session runs, its next check after the
bound is raised publishes the branch.

A publish's pack carries only objects the workspace repository lacks, so
moving a file the branch already holds costs only the move. A publish whose
pack stops arriving for 2 minutes fails and is tried again. Once the whole
pack has arrived, indexing it has 10 minutes; past that the publish fails
too, and an ended session's cleanup keeps its checkout and tries again on a
later pass. Neither limit has a setting. When the
workspace repository has `fetch.fsckObjects` (or `transfer.fsckObjects`)
on, a publish checks the session's objects as a fetch would, with the
repository's `fetch.fsck.<msg-id>` severities. These severities also
apply over the server's own when it checks a container checkout's objects
([failure-handling.md](failure-handling.md)). During an ordinary publish,
a refusal for one repository does not stop the others.

When releasing a sleeping VM from a saved Git tree, the server stops at
the first pack that exceeds the limit or fails the workspace's object
checks and [parks every checkout](failure-handling.md#a-parked-checkout).
Branches already published stay at their new commits. The refused
branch stays at its previous commit. Use **Resume** to recover the files
and correct the rejected changes. For a size refusal, reduce the changes
or ask an operator to raise the limit.

After a session ends, its refused commits stay with its checkout, in a VM
or on the server's disk. When the publish a session makes as it ends is
refused, its page shows one **Branch not published** row under the header
(**N unpublished branches** if several failed). Expand it to see each repository,
copy the command and check for any other work kept in a checkout. The
session's status and reason stay what its end set. Its timeline reads:

```
Cloudfield did not publish branch cloudfield/run-<task>-<id>: its new commits are 584 MiB (612368384 bytes), over this workspace's 512 MiB bound. To publish them, an operator raises the bound on the server, setting it to at least 612368384 bytes:
sudo git -C /var/lib/aether/repos/<workspace-id>.git config receive.maxInputSize 612368384
The commits are kept; the server publishes them within the hour after that, or when it next starts.
```

When the size was cut short, it reads `at least <size>`, the box asks for a
bound above it, and the command ends in `<bytes>` for you to fill in.

The server tries each such publish again when it starts and then every
hour. A try moves the branch to the session's
HEAD from a tip the session published, or the fork point it was made at,
even to a HEAD that does not descend from that tip, such as an amended
commit, and from any other tip only when the HEAD descends from it;
otherwise the try treats the branch as moved. Tries run one at a time.
A try with the HEAD, the bound and the branch tip unchanged since the
refusal packs nothing, after a server restart too; each change of the
bound packs once, even to a bound still below the size. A
try has no deadline of its own: like any publish, it fails once its pack
stops arriving for 2 minutes, or once indexing the arrived pack takes 10
minutes. Once the branch holds the HEAD, the box goes and
the session's timeline notes the publish. When the session's checkout or
its workspace repository is gone, the box goes and the timeline says
`Cloudfield no longer tries to publish branch <branch>: the session's
checkout or its workspace repository is gone.` When a member deleted the
branch, or moved it to a commit that does not hold the HEAD, the try writes
nothing and the box says so instead:

```
Cloudfield did not publish branch cloudfield/run-<task>-<id>: a member moved it to a commit that does not hold the session's HEAD <commit>. The commits stay with the session's checkout until a ref of the workspace holds that HEAD or the session is deleted.
```

A session's final commit, as it ends, is killed or closed, during
recovery after a restart, or when a kill stops its launch, has 1 minute,
and the publish after it has 1 minute of its own; neither ends when the
request that started them does, and their outcome is kept even when
that request has gone. A kill or close answers once both have ended.
When the commit, or the
publish for a reason other than the bound, fails, the server keeps git's
error, cut to 2 KiB, with the session, for each repository of the session
that failed, under that repository's branch; the commit to publish is the
checkout's HEAD, also when the agent committed everything itself. The
session's timeline gets the same words:

```
Cloudfield could not publish commit <commit> to branch cloudfield/run-<task>-<id>:
<git's error>
The commit stays with the session's checkout; the server publishes it again within the hour, or when it next starts.
```

The hourly try, and the one at start, publish exactly that commit, never
a later HEAD of the checkout, under the same bound and the same rules for
a branch a member moved or deleted. A failed commit is tried again, commit
then publish, only while the session's checkout is a directory on the
server; a VM's is committed when **Resume** starts a VM on its disk. Once a
server checkout is gone, its failed commit is no longer tried, and the
timeline says so. A failed
commit's error stays until a commit succeeds or the checkout is gone; then the publish after it
decides what the session keeps: nothing once the branch is published, or
the publish's own refusal or error. A failed publish's error goes with
the next publish that succeeds.

The session's page shows each failed commit or publish in the same
expandable row, with git's error as it was and **Copy error** beside it, and
`cloudfield sessions <session-id>` lists each unpublished branch on an
`unpublished` line, git's error below the table, and in
`publish_refusals` with `--json`. **Publish again** on the row, or
`cloudfield republish <session-id>`, runs the hourly try now for every
unpublished branch of the session that try covers and shows what is still
not published; the command exits non-zero while any is. Whoever may close the
session may ask, from the dashboard or the CLI, or approve the Assistant's
card ([assistant-actions.md](assistant-actions.md#sessions)); a connector may
not. The try runs for at most 5 minutes. A VM's failed
commit, and a checkout the server keeps because it holds work its branch
lacks ([A kept checkout](failure-handling.md#a-kept-checkout)), are not in that try:
the details say why, as does the CLI. **Publish again** only appears if
there is a branch to retry.

When an ended subsession keeps a checkout, the parent's
`aether-internal subsession fetch` tries to publish it immediately and
reports any publish error. If Cloudfield [released the subsession from a
saved tree](failure-handling.md#a-kept-checkout), fetch uses the commit
recorded at release. If the branch moved or was deleted, fetch looks in
the subsession's private archive. It fails if the commit is unavailable.

A session's end, and the hourly pass after it, remove a checkout only once
the session's branch holds its HEAD, among the other checks of [A kept
checkout](failure-handling.md#a-kept-checkout). When the
branch is behind the HEAD, or still at the last tip the session's own
publish moved it to, as after the session amended a published commit,
cleanup publishes it once. If that publish fails
for any reason, the bound or another, or the branch cannot be read, cleanup
keeps the checkout and tries again on a later pass. When a member pushed to
the branch commits that do not hold the HEAD, cleanup writes nothing and
keeps the checkout until the branch holds it or the session is deleted.
When a member deleted the branch, cleanup does not bring it back and keeps
the checkout until some ref of the workspace repository holds the HEAD. An ended session
is made live again with **Resume** or `cfd resume <session-id>`, which uses
a checkout the server kept and otherwise checks the branch out at its
tip ([Resuming an ended session](failure-handling.md#resuming-an-ended-session));
while it runs, it publishes as above.

Every publish of a session's branch, while the session runs and at
cleanup, moves the branch only from the tip the server made it at or the
session last published, or forward to a HEAD that contains the branch's
tip. A session older than the record of its published tip counts the tip
the workspace repository's reflog shows a publish of it moved the branch
to. When the branch is at any other tip, the publish writes nothing and
the session's inbox gets, once per tip and HEAD:

```
Cloudfield did not publish branch cloudfield/run-<task>-<id>: it is at <tip>, which this session did not publish, and the session's HEAD <head> does not contain it. The commits stay in the session. To replace the branch with the session's HEAD, an operator runs on the server the command below; the commits at <tip> that <head> lacks then leave the branch, and stay in its reflog. If git reports a missing object, the session's next publish copies the commits again:
sudo git -C /var/lib/aether/repos/<workspace-id>.git update-ref refs/heads/cloudfield/run-<task>-<id> <head> <tip>
```

The tip may hold commits someone else pushed. Before running the command,
look at what it drops with `git log <head>..<tip>` in the workspace
repository. They stay reachable from the branch's reflog until `git gc`
expires the entry, 30 days by default (`gc.reflogExpireUnreachable`).

A running session's diff watch then leaves the branch where it is. It
publishes the session's next HEAD only when that HEAD fast-forwards the
branch; otherwise that publish is refused too, and the session is told
again, for the new HEAD.

The refused publish has copied the HEAD's commits into the workspace
repository, but no ref holds them there, so the evidence prune may delete
them before the command runs; git then reports a missing object. While the
session runs, nothing copies them again for the same HEAD, as the watch
does not publish it again. The session's next HEAD move, the publish as it
ends, and each cleanup pass after that copy them again; run the command
after one of them.

These commands name the repository as one shell
argument, quoted when the data directory's path needs it, and use `sudo`
because the default install runs the server as root and keeps the data
directory private to it; on an install that runs the server as another
user, run them as that user. A VM session's commits
are kept by copying them into the server's store for that session, which
works while the VM is stopped; for cleanup, a VM session's HEAD is the
last one copied there, and a VM that copied none goes. Cleanup also keeps
the VM's disk while the HEAD the VM last reported never reached that
store, unless that HEAD is over what one copy may bring, and while the
server's commit of the VM's changes was refused at the bound: those
changes are on the VM's disk alone until a commit of them succeeds, as
when the session is resumed after the bound is raised. The server's final commit of a VM's changes is charged for every
object its staged files add to the VM's HEAD, the HEAD last copied to
the server, its last snapshot and the fork point, even one another branch of the workspace holds, such as a
file the session restored from that branch. A VM's git service
that starts again reports its HEAD, so a HEAD refused before it started is
published once the bound is raised. Every copy of a VM's commits, into that
store, on into the workspace repository, or for the final commit, brings at
most 4 GiB whatever the bound, `0` included, and must leave 128 MiB of the
data disk free. A copy into the store over that fails with its own error in
the server log, and cleanup keeps the checkout disk for that HEAD. A publish from the
store over it fails with its own error and the commits stay in the store. To set the bound for every write to one workspace, run that
command on the server with a byte count (git's `k`, `m` and `g` suffixes
work; `0` removes the bound):

```sh
sudo git -C /var/lib/aether/repos/<workspace-id>.git config receive.maxInputSize 1g
```

Only the workspace repository's own config, with the files it includes,
counts: the server's git reads no
system or global config, and nothing in a session's checkout changes the
bound.

Do not put a credential in the address (`https://user:token@host/...`);
git credentials belong in your environment home
([environment-home.md](environment-home.md)). The
address is stored as given and every member who can read the workspace sees
it: `workspace.list` returns it, the dashboard shows it, and it is the
default `origin` remote in session checkouts, where agents can read it.
`cfd link` copies your clone's `origin` when the workspace has none, so
check `git remote get-url origin` first. The timeline note for a change says
"workspace origin set" without the address when the address holds an `@`,
`?` or `#`; notes written before that change keep what they hold. If a token
was ever set this way, rotate it: it reached every member who could read the
workspace, the agents that ran in it, and anything that read its timeline.

### Working on branches

A workspace's base is a default, not a merge requirement. In **New session**,
select the starting point beside **New** and **Continue** to search branches and
open GitHub pull requests. For a
mirrored repository, **Workspace** identifies a branch stored on Cloudfield,
not a branch fetched from the source. Two branches can have the same name.

| Goal | Choose | CLI flags for `cloudfield session` |
| --- | --- | --- |
| Propose changes to a release | **New** from `release/2.4` | `--from release/2.4` |
| Keep your team's branch name | Type it in place of **auto-named** | `--branch fix/tax` |
| Finish work on a shared branch | **Continue** on `orders` | `--continue-branch orders` |
| Address PR feedback | Search for `#42` and select the PR | `--pr 42` |
| Start from a Cloudfield backup instead of the source | Select the **Workspace** entry | `--from cloudfield/orders --from-workspace` |

Each session gets a separate checkout, even when two people continue the same
branch. The starting commit stays fixed while a launch waits for room. A PR
start uses the open PR's head on an adopted GitHub source, including a fork,
and keeps its review target. Choose only code you trust: workspace setup
scripts run in the checkout. A [carried session](security.md) restricted to
its own push branch needs a new branch.

Click the current branch under the message box in **Chat**, or open
**Details**, to see its starting commit,
review base, pull requests and **Cloudfield backup** if the names differ.
`git switch` changes the working branch. Cloudfield saves the checkout's
current commit to the session's backup in the workspace, never to a shared
branch just because you selected it. `cloudfield pull <session-id>` fetches
that backup. [Resume](failure-handling.md#resuming-an-ended-session) restores
the saved work, not a fresh copy of the remote branch.

**Changes** shows work since the session started, not the entire PR. It
excludes newer changes from the base when Git can separate them. Open the
PR on GitHub to review changes made before launch.

In **Changes → Publish…**, check the push URL and branch. **Push branch**
updates the remote without creating a PR. Use **Open a pull request** to
choose a base instead. A new branch targets its starting branch; a continued
branch defaults to a push only. A PR update needs a remote for the PR's head
repository. If the workspace destination doesn't match that repository,
Cloudfield leaves `origin` unset on a new PR checkout. Check the PR's head
on GitHub and add that remote in the session terminal, for example
`git remote add origin git@github.com:alice/shop.git`. If a teammate pushed
first, fetch and integrate their changes, then review and push again.
Cloudfield does not force the push.

### Source mirror

A local-only workspace lets collaborators push the base branch directly. A
mirror makes Cloudfield fetch that branch from a remote repository instead.

To connect an existing workspace, open **Workspace settings → Repository**
as a workspace admin:

1. Click **Choose from GitHub**. Connect your account if asked, select a
   repository and check **Source branch**. This branch starts new sessions;
   the workspace file browser still shows the original base branch if it
   differs. Or click **Use Git URL** for
   public HTTPS or a read-only deploy key. Only a super admin can install a key.
2. Click **Connect and fetch**. For a deploy key, click **Generate deploy key**,
   install it without write access at the Git host, then click **Fetch branch**.
3. If prompted, check the commit against the upstream branch and click
   **Use this commit**. **Ready for sessions** means the branch is available.
   If you closed the dialog, **Review commit** returns to this step.

**Manage source** lets you fetch updates, change the source or disconnect it.
Changing the source resets approval and replaces any deploy key. Revoke the old
key at the Git host. **Publish destination** is separate: connecting a source
never changes where new sessions push. Click **Set destination**, enter the
HTTPS clone URL of a repository you can push to and click **Save destination**.
To publish to the same HTTPS repository, click **Use source URL** instead of
typing it. Use **Change destination** to edit or remove it later.

From the CLI:

```sh
cfd workspace mirror configure --workspace myproject \
  --source https://github.com/acme/myproject.git --branch main --auth github
cfd workspace mirror refresh --workspace myproject
```

`--auth` is `public`, `github` (your own GitHub login on the server, read access
is enough) or `deploy-key` (Cloudfield prints a public key to add as a read-only
deploy key). A new mirror starts pending: verify it and adopt its first revision
before the first session. While it is pending, `refresh`, `status` and every
refused launch print the exact `cloudfield workspace mirror adopt` command for the
observed revision. Fast-forward updates apply on their own. If upstream
rewrote history, the base stays put until an admin reviews the candidate and runs
`cfd workspace mirror adopt --workspace myproject --generation <n> --commit
<reviewed-sha> --yes`. `cfd workspace mirror status` shows where it stands.

Pushing a mirrored base branch is rejected. Update the upstream and refresh:

```
cloudfield: rejected write to protected ref refs/heads/<base>: this mirrored base is owned by the upstream; use the configured upstream to update it
```

A scheduled session refreshes the mirror first and creates no session if that fails. See
[security.md](security.md#workspace-source-mirrors).

### Workspace access

A workspace has one **owner**, the admin or super admin who created it. A
**grant** lets one member into one workspace, with the role they already have:
a granted collaborator acts as a collaborator in it, a granted viewer as a
viewer. A grant carries no role of its own, and a member who is neither owner nor
granted cannot reach the workspace.

| Role | Reaches |
| --- | --- |
| super_admin | Every workspace, as admin |
| admin | Workspaces they own as admin; workspaces they were granted as collaborator |
| collaborator, viewer | Workspaces they were granted |

| Action | Command |
| --- | --- |
| See the owner and grants | `cloudfield workspace access <workspace>` |
| Grant access | `cloudfield workspace grant <workspace> <member-id>` |
| Revoke access | `cloudfield workspace revoke <workspace> <member-id>` |
| Transfer ownership | `cloudfield workspace owner <workspace> <member-id>` |

`<workspace>` is a name or an id. `access` lists who reaches the workspace; a super
admin reaches every workspace without a grant, so none is listed. An admin grants
and revokes collaborators and viewers in workspaces they own. A super admin
grants any member into any workspace and changes its owner, which must be an
admin or super admin. Revoking is refused while the member has a live session or
a schedule in the workspace, counting a session handed off from them that still
runs on their home or agent account. A live session whose home member loses the
workspace another way, such as a role change, is stopped; one on a shared account
whose owner loses it moves off that account. A `git fetch` or `git push` over
SSH in progress stops when its member loses the workspace, with `cloudfield: git
receive-pack: stopped: access ended: ...` on stderr.

Invitations carry `--workspace` grants
([Join the server](#join-the-server)). The dashboard's **Manage workspaces**,
in the sidebar above **Members**, shows each workspace's owner, and each row's
**Access** button opens a searchable list of members to tick or untick; a super
admin changes the owner there too. On **Members**, a member's workspaces button
lists the workspaces you administer to check or uncheck for that member. For a
super admin it reads how many workspaces the member reaches; for an admin, who
cannot read every workspace's access, it reads **Workspaces**.

Members see each other through workspaces. A super admin sees every member.
Anyone else sees themselves, the super admins, and every member who owns, was
granted or has a session in a workspace they reach, or whose account or home
such a session uses; an admin also sees pending members. A member you do not see is absent from `cfd member
list`, device lists and attention. Naming them in `cfd workspace grant`,
`cfd account share`, `cfd member identities` or `cfd member unlink`
fails as for an id that never existed. An admin therefore grants only members
they see: to bring in someone new, invite them with `--workspace` or ask a super
admin to grant them.

#### What an unreachable workspace looks like

A workspace you cannot reach does not exist for you. It is absent from your
workspace list, sessions, attention, insights, changes, search, memory, counts and
the event feed. A command that names it, by id, fails exactly as for an id that
never existed:

```
cloudfield: rpc error -32000: store: not found
```

The same holds for `git fetch` and `git push` to its remote. This is on purpose:
the error never says whether the workspace is real.

A session with an extra repository in a workspace you cannot reach does not
exist for you either: it is absent from `cfd sessions`, attention, the recent
sessions in insights, the overlap column, watches and your event feed, `cfd
timeline` and `cfd changes`, and a command that names it fails as above.
Insights and cost totals still count it. A session's wait on a pull request
whose repository no workspace has any more, because the origin it named was
changed or cleared, and the wait's wake message, reach only super admins and
the member whose session waits. Once a session is deleted, its
remaining events reach only super admins, apart from its deletion notice, which
reaches everyone who reached the session. Events about a member you do not see,
such as a rename, a device change or a merge, are left out the same way.

### Delete a workspace

The owner or a super admin runs `cfd workspace delete myproject --yes`, which removes the workspace with its sessions,
checkouts, transcripts, templates, budget and costs. Member accounts,
local clones and the upstream repository stay. It never stops work: stop active
sessions and remove schedules first. The error names what blocks it. A session
in another workspace that mounted this one as an extra repository stays, and
from then on only super admins see it.

## Work together

On v0.10.0, have one collaborator [launch a session](quickstart.md#6-launch-a-session)
in the shared workspace. Both teammates run `cloudfield sessions` and find
the same session ID. Use `cloudfield timeline <session-id>` to follow its
history or `cloudfield timeline --workspace <workspace>` for the workspace.

Ask your agent for an update with `cloudfield message <session-id> "What changed?"`.
Collaborators can also message a teammate's unprotected agent if the workspace
allows it. To [read what agents sent each other](coordination.md#seeing-agent-messages),
run `cloudfield messages <session-id>` or open **Activity** > **Filter**
and set **Show** to **Agent messages**.

**Developer nightly reference.** The following `cfd` examples cover `main`.

Commands that depend on a workspace take `--workspace <name-or-id>` and default
to the only workspace. With several, they insist: `--workspace is required when
more than one workspace exists`. `cfd sessions` lists sessions from every workspace.

| Command | What it does |
| --- | --- |
| `cfd sessions` | Every open session you can see, every finished one that awaits its owner's review or whose sandbox is still being removed, and the 100 newest other finished ones, colored by owner, with its `SANDBOX` (`awake`, `asleep`, `none`, `starting`, `ending` or `releasing`, and the sandbox's size once measured, such as `awake 12.5 GB`; from an older server `asleep` or empty), its `MODE`, the `PARENT` of a subsession, the count of agent `MAIL` it has not acknowledged, and an `OVERLAP` column. `TITLE` and `TASK` are cut to 60 and 80 characters. `--all` lists every finished session, `--archived` the archived ones, `--needs-you` only sessions that need a member. A script reads `--json`, which carries `sandbox` too, not the table, whose columns can move |
| `cfd who` | Who is online and which sessions they watch |
| `cfd attach [--read-only] <session>` | Attach to a session's terminal. Several people can attach at once |
| `cfd message [--steer] [--attach <path>]... <session> "..."` | Message a session's agent. It shows as a banner in your color. `--attach` sends a file with it, `--steer` adds it to an Enhanced agent's running turn |
| `cfd pause`, `resume`, `kill <session>` | Freeze a session, which keeps its memory, thaw it, or kill it. `cfd resume` also reopens an ended session in a new sandbox on its branch, an ended Background session as a Standard one; `--login <name>` or `--account <member-id>` moves it to another login, and `--on-its-own` resumes a subsession whose parent has ended ([Resuming an ended session](failure-handling.md#resuming-an-ended-session)). A kill ends a session, a live one normally as abandoned, and `cfd close` ends one as completed, merged or abandoned: either commits its work to its branch and removes its sandbox, and the transcript survives ([what stays](failure-handling.md#what-stays-after-a-session-ends)) |
| `cfd free <session>` | Commit an open session's work to its branch and remove its sandbox now, as 48 hours without use would; the session stays open, and a message or `cfd resume` starts a new sandbox ([Idle release](failure-handling.md#idle-release)) |
| `cfd discard <session> [--yes]` | Delete the checkout the server keeps for a session because it holds work the session's branches lack, and that work, after listing what is lost ([A kept checkout](failure-handling.md#a-kept-checkout)) |
| `cfd interrupt <session>` | Stop the agent's current turn and keep the session open: an Enhanced session, or a Standard Codex one. Any other Standard agent stops on its own key after `cfd attach` |
| `cfd sessions --needs-you` | Sessions waiting on a member, then on stderr what each needs from you with the command that answers it, or that it waits on another member. `cfd sessions <session-id>` prints that for one session on stdout, with its agent, mode, parent, unacknowledged mail, controller, wait conditions and sandbox |
| `cfd timeline` | The workspace history. `cfd timeline <session-id>` shows one session's. Filter with `--member`, `--type`, `--limit`. `--jsonl` exports |
| `cfd messages` | The messages agents sent each other, with bodies. `cfd messages <session-id>` shows one session's, `--thread <id>` one question and its replies ([coordination.md](coordination.md#seeing-agent-messages)) |
| `cfd changes` | Session changes since a cursor: status, reports, mail, pull requests and lifecycle. `--follow` keeps polling ([coordination.md](coordination.md#follow-changes-from-a-cursor)) |
| `cfd cost --runs` | Token spend per member and run |

The dashboard shows each session as **Needs you**, **Finished: review the
result**, **Working**, **Paused**, **Done** or **Failed**. **Needs you** means
something blocks the session that you can resolve, such as a permission or
question or a stalled session of yours. Questions that can use a default
without blocking work are under **Optional** and do not count. A session whose agent reported success
is **Finished: review**: it blocks nothing, so check its work before
you close it. Everyone else sees that session as **Working** with
"Waiting for Alice" ([failure-handling.md](failure-handling.md#needs-you)).

To point a teammate at something in a session, mention them in one of its
notes ([Notes for people](terminal.md#notes-for-people)) or, in an Enhanced
session, in a message to the agent
([The composer](enhanced-sessions.md#the-composer)): it waits in their
**Needs you** until they have seen it.

Answer an agent's plan or permission prompt in the session's Chat view
(Enhanced) or its terminal (Standard).

### Hand off and finish sessions

`cfd handoff <session> <member>` changes the session's owner and notifications at
once, with no acceptance step. The agent account, cost attribution and the
container's home stay the launcher's. A session whose limits are above the
server's [session limits](environments.md#resource-limits-and-launch-admission) goes only to a super admin.

A grant you give your Assistant does not reach a session handed to you, a
session handed back to you included, until you adopt it with
`cfd adopt <session-id>`. Only the session's owner can adopt
it; the Assistant and connectors are refused, and every call is audited.
A subsession the session starts before you adopt waits with it, and
adopting the session adopts the subsessions it started for you; a
subsession handed to you on its own needs its own adopt.

When a session is handed off or finishes, Cloudfield saves an **evidence packet**: the
objective, base and final git revisions, changed files and a transcript copy. It
records what Cloudfield observed and does not prove a command succeeded or that
anyone reviewed the result. Packets expire after 30 days. A packet may add at
most 64 MiB of file content the workspace repository does not already hold;
content already there, such as the base branch or anything pushed to the
workspace, counts nothing; in a VM session every file counts. A session over
that limit gets no packet, and the
refusal names the bytes, the limit and the largest new files (see
[failure handling](failure-handling.md#what-stays-after-a-session-ends)). If saving
fails, Cloudfield keeps the checkout and transcript instead of deleting them.

Choose one action and replace `<session>` with the session ID.

| Action | Command |
| --- | --- |
| Close after merging | `cloudfield close <session> --outcome merged` |
| Finish without a merge | `cloudfield close <session> --outcome completed` |
| Finish every session of yours in Finished: review ([Mark all complete](failure-handling.md#mark-all-complete)) | `cloudfield close --all-finished` |
| Abandon the task | `cloudfield close <session> --outcome abandoned` |
| Hide a finished session | `cloudfield archive <session>` |
| Stop and delete a session and its records | `cloudfield delete <session>` |

**Developer nightly builds for rapid iteration** also support
`cloudfield free <session>` to save work and remove an open session's sandbox,
and `cloudfield discard <session>` to delete a kept checkout, including any
work only it holds.

These need the same permission as stopping a session. A published session branch stays in
the workspace repository after `delete`.

### Task templates and schedules

A template is a saved launch: agent, task, mode, model, effort and parameters. An admin
saves and deletes templates. Any collaborator launches them and sets schedules.

For a workspace named `web` with Claude Code set up, save a template.

```sh
cloudfield template save daily-triage --workspace web --agent claude --task "triage new issues"
```

To run it once, use `cloudfield session --workspace web --template daily-triage`.
To schedule it daily at 06:00 UTC, use
`cloudfield schedule set daily-triage "0 6 * * *" --workspace web`.

`--mode` defaults to `background`, and `--budget` is an advisory per-session cost
hint in USD. Use `{{name}}` in the task for a parameter. The dashboard's
Templates page shows each template as a card with its schedule, narrows the
list to **Scheduled** or **By hand**, fills parameters inline before
**Launch** and edits their defaults; any session's composer can insert a
filled-in template as a draft.

A schedule is a cron rule: five fields or an `@descriptor`, evaluated in UTC
unless it starts with `CRON_TZ=<IANA zone> `, as in `cfd schedule set
standup "CRON_TZ=Europe/Berlin 30 9 * * 1-5"`. A zoned rule keeps its wall-clock
time across daylight saving changes: a time the clocks skip does not fire
that day, and a time they repeat fires once. On the Templates page, **Schedule** picks daily, weekly or monthly at
a time in a zone, your browser's by default, and shows the rule it saves;
**Cron** takes any rule. A schedule that was due while the server was
down waits for its next occurrence. `cfd template list|delete` and `cfd
schedule list|delete` manage the rest. A `--model` the agent has no flag for
fails with `scheduler: agent "<agent>" has no model flag; launch it without a
model`, and an `--effort` it does not take fails with the error in
[harnesses.md](harnesses.md#choose-an-effort).

### Attribution

Each member has a color, shown on session rows, message banners and timeline
dots. The server draws it when the member joins, in two shades kept apart from
every other member's: one with at least 3:1 contrast on both themes'
backgrounds, used in the light theme, in the terminal and by any client that
knows only one color, and a brighter one for the dark theme, with at least 3:1
on its background. In a team of more than about a dozen, two colors can come
close. `cfd member list` shows both (`COLOR` the one for both themes, `DARK`
the dark theme's) and, under `PICK`, whether the color is `auto` or `chosen`.

A member who signs in with GitHub gets their GitHub profile picture as their
avatar, and their drawn colors come from it: the server reads the picture's
main hues and draws each color as close to them as the other members' colors
allow. A grey picture, or none, keeps the color drawn from the account. A
workspace whose origin, or else whose mirror's source, is a `github.com`
repository gets its owner's picture as its icon. The server asks GitHub for
a picture after you sign in on a new device, for an icon when the workspace's
repository is set, and for each again once a day; GitHub is never asked from
your browser. What the server sends and keeps is in
[privacy.md](privacy.md#member-pictures-and-workspace-icons).

`cfd member color <#rrggbb>`, or **Profile → Colour → Choose your own** in the
dashboard, chooses your color for both themes. Any member whose drawn color is
too close to it gets a new one; a chosen color never moves. `cfd member color
auto`, or **Automatic, from your picture** there, hands the choice back to the
server. **Profile → Picture** has **Refresh from GitHub**, which asks GitHub
for your picture now and shows GitHub's error if it fails. On a server updated
from a release without drawn colors, a color outside the eight that release
handed out (`#e6194b`, `#3cb44b`, `#ffe119`, `#4363d8`, `#f58231`, `#911eb4`,
`#46f0f0`, `#f032e6`) counts as chosen; one of the eight is drawn again. Change
your display name under **Profile → Display name**. Every privileged act
(message, stop, approve, hand off, change settings) is recorded in the timeline
with who did it.

Set your git identity under **Profile → Git identity**, or `cfd member git
--name "Dana Lee" --email dana@example.com`. The agent in a session commits as
the member who launched it, fixed when the container starts. Cloudfield's own
commits (when a session finishes, is stopped or is recovered) have the session's
current owner as author and `Cloudfield <cloudfield@localhost>` as committer.
Commits from earlier releases carry `aether@localhost`; a
`.mailmap`, ruleset or bot that matches the committer address needs both. With no identity set, commits use your display name and
`<member-id>@aether.local`, which matches no GitHub account. Signed commits show
**Verified** on GitHub only if the commit email is verified there
([security.md](security.md#github-credentials-and-signing-keys)).

Anyone who messages a session is added to its co-authors. Cloudfield's commits end with a
`Co-authored-by:` line for each, and the session's agent finds the list in
`/run/aether/co-authors` ([coordination.md](coordination.md)).

### Conflict radar

When two sessions change the same file, `cfd sessions` shows it in the `OVERLAP`
column, as `internal/billing/export.go +11 with Ada; +2 sessions`: the path
of the first shared file, cut from the left to 48 characters, how many more
the two share, and how many other sessions overlap. The dashboard
shows **overlaps** on a session card and in **Changes**. Open it to see the
other sessions, their working branches and bases, and the shared paths.
Select a path to see the other session's changes. Two edits to the same file
can merge cleanly. An overlap never blocks work. A failed diff drops stale
overlaps until the next successful snapshot. Changes merged from the base
and edits in extra `--repo` repositories do not count.

The agent sees [overlap alerts](coordination.md#overlap-alerts) for competing
edits or a Git conflict, not every shared file. Different lines and unknown
comparisons remain visible in `cloudfield-internal status`.

Home's **Overlaps** view lists every file that more than one live session of
the workspace changes: one row per file, one column per session grouped by
owner, and each session's `+a -d` for that file. Open it from Home's view
switch, **Show overlaps** in the command palette, or **Open in Overlaps** in an
overlap popover. Select a file to see its sessions side by side: a title opens
its session, **Open in Changes** opens the file's diff and, where you may steer
the session, **Message the agent** opens the message dialog. When the sessions start from the same base commit, the view names
the base lines they both change; on different bases it says their lines do not
line up. With nothing shared it shows **No overlaps** and the last overlap that
ended. The owner filter keeps the files your chosen member's sessions share.

The Git card separately checks for conflicts between committed work and the
last fetched base. It cannot predict an uncommitted edit in another checkout.
On a continued branch without a PR, **conflicts if merged** is informational.
You don’t need to merge the workspace default to push a release branch.

Agents in one workspace can also message each other. `cloudfield-internal status`
inside a session shows current overlaps, its parent and subsessions. Use
[`status --file <path>` or `status --search "<words>"`](coordination.md#inspect-the-assignment-and-peers)
to find other sessions it can message. Every message appears in **Activity** as an
**Agent message** ([coordination.md](coordination.md#seeing-agent-messages)).

For one goal, start one session and let it split the work across subagents or
[subsessions](#subsessions). Separate sessions on the same goal each see only
their own task and must coordinate by message.

### Budgets

A workspace budget applies to the total spend its agents have reported.
The [Insights chart](insights.md#understand-usage) covers a shorter period.
Unmetered sessions can cost money too.

On your computer, replace `web` with the workspace name to see its budget.

```sh
cloudfield budget --workspace web
```

At the cap, you cannot start a session or reopen a retained one unless
an admin has enabled the override. Existing sessions keep working.
Deleting a session does not subtract its recorded spend.

A workspace admin can change the budget with
`cloudfield budget set --workspace web` followed by the desired options.
Use your own amounts in US dollars. Omitted options keep their values.

| Option | Effect |
| --- | --- |
| `--limit <amount>` | Set the cap. Zero clears the budget. |
| `--warn <amount>` | Set a warning threshold. Zero disables the warning. |
| `--override` | Allow new sessions past the cap. |
| `--override=false` | Enforce the cap again. |

Check the budget again after a change. The workspace owner and super
admins can receive [notifications](networking.md#notifications)
when spend reaches the warning or the cap.

### Team memory

Sessions and members keep shared notes, and every new session is given the pinned ones.
See [memory.md](memory.md).

## Agent accounts

Each member signs in to each agent once, in their own environment (**Agents** >
**Sign in** in the dashboard for an agent with a login command, or `cfd agent add <name>`, then `cfd terminal`). That home is mounted into every session they
launch. A member's **agent account** is that vendor login, their **default login**,
and the subscription behind it, plus, for Claude Code, the logins they added
outside their home ([Shares and several logins](#shares-and-several-logins)).
One member can let a collaborator launch sessions on theirs.

The owner turns on the recipient's switch under **Uses my logins** in **Members**
(**Can use my agent logins** in a narrow window). The
recipient picks the owner under **New session → Account**, the avatar after
the agent logos.
Each row there is marked **You** or **Shared** and says what a launch of the
chosen agent on that account meets:

| Status | Meaning |
| --- | --- |
| `<n>% used` | Launches; the fullest usage window, `· stale` when the last read failed |
| **Ready** | Launches; no usage is measured for it |
| **Sign in after launch** | Your own account has no login for the agent; it launches and the agent asks you to sign in |
| **Needs `<owner>`'s login** | The owner has no login for the agent; the launch is refused |
| **Not installed**, **Your account only**, **Unavailable** | The launch is refused; hover **Unavailable** for the reason |
| **Not checked** | The dashboard could not read the account's agents; hover for the error |

Only your own account and accounts shared with you are listed, and the
server refuses any other with `permission denied: member <id> has not
shared their account with you`. From the CLI:

| Who | Action | Command |
| --- | --- | --- |
| Owner | Share with a member | `cloudfield account share <member-id>` |
| Either member | List accounts | `cloudfield account list` |
| Recipient | Launch with the shared account | `cloudfield session "triage the failures" --workspace web --agent codex --account <owner-member-id>` |
| Owner | Stop sharing | `cloudfield account revoke <member-id>` |

A session on a shared account belongs to whoever launched it and uses their image,
home, git identity and GitHub login. The shared account supplies the agent login,
the vendor quota and the cost attribution. The recipient needs neither the agent
nor a login of their own, but must connect their own GitHub first, because the
session pushes and opens pull requests as them. [security.md](security.md#account-sharing)
lists exactly what is shared.

> [!WARNING]
> `omp` shares the owner's whole `~/.omp/agent` directory. A recipient's session can
> plant code that runs in the owner's own omp sessions with the owner's home, gh
> token and signing key. Share an `omp` account only with someone you would give
> your home to.

- Sharing is one-way. Admins get no implicit access to anyone's account.
- Sharing after saving a default [Codex API key](harnesses.md#codex) can let the
  recipient read it and bill requests to it. Cloudfield refuses to save
  a new default Codex API key while the account is shared.
- Revoking blocks new launches and moves the recipient's running sessions on the
  account to another account they may use, as [usage fallback](#usage-fallback)
  picks one. A session that cannot move fails with `account share revoked:
  <owner> revoked access to their account; no other account can run <agent>`, or
  another reason [security.md](security.md#account-sharing) lists.
  Revoking does not sign the login out: a session on the share could read it,
  and a copy taken then may keep working until the agent's vendor ends that
  sign-in.
- An agent you defined with `cfd agent add` runs only on your own account. A
  shared account shows it disabled as **Your account only**.
- An owner with no login shows **Needs `<owner>`'s login**. A CLI launch fails with `Grace
  is not logged in to claude: no login at ~/.claude/.credentials.json in their
  home; Grace logs in to claude in their own environment terminal`.
- A Claude Code sign-in through the Anthropic Console in the owner's home is
  never shared ([harnesses.md](harnesses.md#claude-code)): it holds an API key
  or a token for the API, which stays in its owner's sessions. An added
  Console login can be ([Shares and several
  logins](#shares-and-several-logins)). An owner with only that sign-in shows
  **Needs `<owner>`'s login**, and a CLI launch fails with `Grace is not
  logged in to claude with a login Cloudfield shares: ~/.claude.json
  holds an Anthropic Console sign-in, which stays in Grace's own sessions;
  sharing needs a subscription login at ~/.claude/.credentials.json`.
  The file can still hold sign-ins for MCP servers after the subscription
  is gone. Those do not sign Claude Code in. If another login is on for
  shares and automatic, Cloudfield can use it instead.
- Every member's containers mount their own Claude Code and Gemini login files
  in place, so a token refresh rewrites the file instead of replacing it. A
  server on Docker Engine older than 26.0 mounts none, and cannot share either.
  Recipients see the owner's refreshed login, and a session on a shared account
  keeps the owner's login mounted. A container started before v0.7.7-beta.1
  can still replace its member's login file, which detaches the owner's login
  from that member's sessions on shared accounts: those sessions then sign in as the
  member. Restart such environments with **Stop environment** in **Profile**,
  or `cfd terminal stop`, and close and resume such sessions.
- Before the agent starts, the server checks that the container sees the
  owner's login file itself, not the recipient's own. Otherwise the launch, or
  the move to the account, fails with `runtime: /root/.claude/.credentials.json
  in the container is inode <n>, not .claude/.credentials.json in <owner's
  home> (inode <m>); Docker lists the mount, so container runtime "<name>" did
  not apply it`, or `...; Docker did not mount it (container runtime
  "<name>")`.
- Shared accounts need Docker Engine 26.0 or newer on the server, or the launch
  fails with `runtime: docker engine API "1.44" cannot mount a path beneath a
  member home; that needs API 1.45 (Docker Engine 26.0) or newer`.

### Shares and several logins

Sharing a Codex account reaches only its default login.
[Named Codex logins](agents.md#named-codex-logins) stay private.

An owner can keep several Claude Code logins
([agents.md](agents.md#several-logins)). A share reaches every one of them the
owner left on for shares and automatic, until the owner turns one off. The
owner chooses Use for shares as they add a login, on until they first turn
it off, and Cloudfield keeps their last choice for their next add
([agents.md](agents.md#add-a-login)). A login billed per use is added off
for shares whatever they chose, so a share reaches it only once its owner
turns it on; one added by a server without the `logins-per-use-unshared`
feature keeps the setting it has, on unless its owner turned it off:

```sh
cfd agent logins share work off   # owner: teammates' sessions leave work; only the owner's run on it
cfd agent logins auto work off    # owner: no new session starts on work unless the owner names it
```

A login the owner set to [spend usage
credits](agents.md#spend-usage-credits-at-the-plan-limit) serves you past its
plan limit, on the owner's credits. One with a [usage
limit](agents.md#use-only-part-of-a-plan) stops being chosen for your sessions
once its usage reads that percent; a session of yours already on it keeps
going.

The owner's order decides which login serves you: a launch on their account
starts on the first login in their order that is on for both and can serve
the session, and moves on in that order when one runs out. When you launch
on your own account, your own logins come before any teammate's. When you
launch on a teammate's account, their other logins come first, then yours if
you added logins and your account is among the fallback accounts (it is
unless `--fallback` leaves it out), then the other accounts.

You cannot name a teammate's login: `--login` on their account fails with
`run.launch: only a login's owner names it; a launch on a teammate's account is
served in their order`. Cloudfield shows you a login's name wherever its
session shows the account, `, login work` in `cfd sessions`, but not
its email or organisation; a session on the login can still learn whose it is
([security.md](security.md#several-logins)). An account none of whose logins
is open to you fails with `run.launch: permission denied: none of this
account's logins is available to you, so it is not shared with you`; one
whose open logins cannot serve the session fails with `run.launch: permission
denied: none of this account's logins can serve you: <login>: <why>`, with
`; <login>: <why>` for each further open login. Launch on another account, or
ask the owner to fix what `<why>` names.

- Turning a login off for shares moves teammates' running sessions off it to
  another login or account they may use, as revoking the share does, and
  stops those that cannot move with a reason that starts `login share revoked:
  <owner> turned use for shares off for login <name>; ` and says why it could
  not move. The owner's own sessions stay.
  Turning a login automatic off moves nothing: sessions already on it stay
  ([agents.md](agents.md#manage-logins)).
- A session on a login that is off for shares is handed off only to that
  login's owner: `cannot hand off to <name>: the session is on a login its
  owner keeps out of shares`.
- Cloudfield starts a Claude Code subsession on the owner's first login that
  can serve its model, then tries shared accounts. A login billed per use
  comes last. An agent does not choose or name a login.

### Usage fallback

When a `claude` or `codex` launch's account has used 95% or more of its
subscription quota, or its Claude Code login the lower [usage
limit](agents.md#use-only-part-of-a-plan) its owner set, Cloudfield starts the
session on another account with usage left.
Other agents always launch as requested, and so does an account whose usage
cannot be read (an API-key login, signed out, or a vendor read over 3 seconds),
unless an automatic Claude launch chose a login billed per use, which yields
to a subscription even when its usage cannot be read ([agents.md](agents.md#when-a-login-runs-out)). A launch
that asks for a model the plan reports a figure for goes by that figure too,
and is refused when it leaves no login to serve the model
([agents.md](agents.md#when-a-plan-limits-one-model)). A Claude
Code login set to [spend usage
credits](agents.md#spend-usage-credits-at-the-plan-limit) counts as having usage
left. On your own account, your own login on credits is used before any
teammate's account, whatever the `--fallback` order; on a teammate's account,
their other logins come first, then yours ([shares and several
logins](#shares-and-several-logins)). Only the other accounts are ranked by usage, and only
without `--fallback`: among them a login on credits comes after every account
with a login that has plan usage left. With `--fallback` it keeps its account's place.

Candidates are your own account and every account shared with you whose owner is
logged in to the agent. The one with the most usage left wins. Where members keep
several Claude Code logins ([shares and several
logins](#shares-and-several-logins)), each account is scored by its first
automatic login with usage left, after the requested account's own logins and,
when your account is among the fallback accounts, your own. `--fallback` lists
the other accounts; the requested account's own logins stay candidates. In
**New session**, **Account → Fallback → Fall back to another account** (with several logins
of your own, the **Move to another login or account when one runs out** box)
turns it off and lists
**Fallback accounts**, which you untick or reorder; an account a launch could
not run on reads **Skipped:** and the reason. Your own account with no login
file for the agent reads **No saved login**: a launch may still fall back to
it, last, and the agent asks you to sign in, but a running session moves
there only if an API key (`ANTHROPIC_API_KEY`, or `CODEX_API_KEY` in
Background) qualifies it. The installed Codex adapter may still need a
[saved login](harnesses.md#codex). A Claude Code sign-in through the Anthropic
Console is a login on your own account, so a session can fall back to it, and
the API then bills that session. From the CLI:

```sh
# If Grace's account is exhausted, try Lin's, then your own
cfd session "triage the failures" --agent claude --account <grace-member-id> \
  --fallback <lin-member-id>,<your-member-id>

# Launch on the requested account even when it is exhausted
cfd session "triage the failures" --agent claude --no-fallback
```

Passing both flags fails with `--fallback and --no-fallback cannot be used
together`. With no qualifying account
the session launches on the requested one, unless [a model's own
limit](agents.md#when-a-plan-limits-one-model) refuses it. A session that fell back stays owned by its
launcher. Its header reads **On `<name>`'s account (fallback)**, and `cfd
sessions` appends ` (fallback)` to the `ACCOUNT` column.

A session also moves to another account mid-session when its agent reports the
usage limit. Cloudfield starts a new container on the next account and resumes
the agent's session there. The session keeps its ID, checkout and branch, but
processes in the old container, terminals included, end. This works for Enhanced
and Background sessions of `claude` and `codex` and Standard `claude` sessions
([harnesses.md](harnesses.md#usage-limit-signals)). Cost stays with the account
that spent it. The move skips the current login and checks the
[requested Claude model](agents.md#when-a-plan-limits-one-model) on each
candidate. It picks an account with usage left as a launch does. When none
has usage left, it tries one whose usage cannot be read, in the same
order, since the session would stop anyway. Your own account qualifies there only
with a login or an API key Cloudfield counts for that mode:
`ANTHROPIC_API_KEY` for Claude, `CODEX_API_KEY` for a Background Codex session
([per-agent setup](harnesses.md#per-agent-setup)). An account the session already used is
never tried again: your own, or a shared one whose login the server confirmed
in the session's sandbox. A shared account whose login never reached the
container spent none of its quota, so it stays a candidate. A session that cannot
move parks or fails with a reason that says why
([Usage limit mid-session](failure-handling.md#usage-limit-mid-session)).

### Switch subscriptions mid-session

A [named Codex login](agents.md#named-codex-logins) can only be selected
at launch. A session using one cannot switch or move on resume.

For other sessions, open **More → Switch subscription** in a running Claude Code or Codex session,
choose a login and confirm. The session owner can switch in Enhanced or Standard
mode once the agent has a conversation to resume. The picker includes eligible
subscriptions on your account and accounts shared with you. Cloudfield replaces
the sandbox, so running processes and terminals stop. The session keeps its
checkout, branch and conversation. If the agent was working or waiting on a
permission or question it asked mid-turn, Cloudfield asks it to continue; an
agent that ended its turn waits for your next message. Logins you cannot switch
to stay in the list, greyed out, with the reason. A manual switch works with
fallback off. On an open session with no sandbox, as after a start that
failed, the switch only records the login, which the next sandbox mounts. An
ended session takes another login when you resume it:
`cfd resume <session-id> --login <name>`
([Resuming an ended session](failure-handling.md#resuming-an-ended-session)).

### Saved launch choices

The server keeps one set of saved launch choices per member, so every device
and the built-in assistant can start from the same ones. They hold the agent
to preselect, each agent's mode and model (at most 32 agents, names up to 64
bytes with no control characters), the account to launch on, the
fallback policy: `automatic` (every account you may launch on), `ordered` (at
most 8 member IDs, your own allowed), or `off`, and the
[permission tier](security.md#permission-tiers) the launch form preselects. They hold no credentials and
grant nothing. `run.launch` does not read them: a client fills a launch from
them, and the launch is authorized as if nothing were saved. The built-in
assistant's and the connectors' launch tools fill each field a launch leaves
out from them ([Launch options](connectors.md#launch-options)).

The dashboard's **New session** page opens on them, the right half of **New
session** launches the last agent, mode, model and permission tier at once, and
the page saves the agent, mode and model after a launch or when leaving it
discards a blank task. It saves the permission tier as soon as you change it.
It saves the account and fallback only when you select
**Save as default** under **Account**. **Settings → Launch** shows them,
with each invalid choice and its reason, and changes or clears them.

`launch.defaults.get` returns your choices with a `revision`, which is 0 when
none are saved. It also checks each choice now. `invalid` lists the choices a
launch could not use, with the reason: an agent not installed on the account,
an Enhanced mode that is not installed, or an account or fallback member who
stopped sharing with you. `unknown` lists what it could not check:

- a model with no current model list for that agent and account;
- a model not in that list: it may be a full model ID for a listed alias,
  which launches accept;
- a model for your own agent definition, which a launch passes only if the
  definition sets model arguments;
- an agent with no login, which still launches if an API key in the
  environment signs it in;
- every saved agent, when the account's agents could not be listed.

Choices that fail a check stay saved until you replace them.

`launch.defaults.set` replaces all your choices (`defaults`) or deletes them
(`clear: true`). It takes the `revision` you last read. If someone saved since
then, it fails with code `-32003`, and the error's data holds the current
choices. Saving an account or fallback member who has not shared with you
fails with `account_member_id: permission denied: member <id> has not shared
their account with you`. Both methods act only on the caller, admins included.
A save records whether the built-in assistant or the member made it
(`source`). The built-in assistant saves only after you approve a card that
spells out every choice, naming the account and each fallback member.

A [member merge](#link-or-merge-sign-ins) keeps the survivor's saved choices.
Any account or fallback member that names the absorbed member, in anyone's
choices, is moved to the survivor, and those choices get a new `revision`.

## Subsessions

An agent can start a **subsession**: a session with a completely fresh context
on any agent and model you have installed, such as Codex reviewing what Claude
wrote. A subsession can orchestrate its own subagents. Agents keep most tasks
in one session, split across their own subagents or workflows, and start a
subsession only for a large, independent stream of work that needs its own
branch or pull request, would run for hours, or needs another agent, model, or
harness, and whenever you ask for subsessions.
Cloudfield starts a Claude Code subsession on the owner's first login that can
serve its model, then tries shared accounts. A login billed per use comes
last. An agent does not choose or name a login. A session handed to you refuses
subsessions, because it still runs the previous owner's agent on their home;
launch a session of your own to use them. The
agent can pick your account or any account shared with you whose owner reaches
the session's workspaces instead. The subsession appears under its parent in the
dashboard, with its purpose, agent, model, account and state, and
`cfd sessions` names its parent in the `PARENT` column. You open,
message, take over or stop it like any session. Its result reaches the parent's
inbox, as does a notice when it has sat idle or waiting for over an hour, or
stopped on an error such as a signed-out login for a minute, so the parent can
wake or stop it. A subsession whose agent is not running is not woken by mail:
its parent is told once that only its owner, or another member who may steer
it, can start the agent again, and no longer waits on it. So is one whose
sandbox did not start: Cloudfield does not start it on its own again, and its
parent is told once that its owner, or another member who may steer it, can
resume it. So is one whose VM Cloudfield stopped because it could not start
a program: its parent is told once that a message to it, or its owner or
another member who may steer it with Resume, starts it again from its disk,
and no longer waits on it until it starts again. These notices name the
owner by display name, or by member id when the server has no name for
them. If a stopped subsession then stops in one of these three ways before
it works again, its parent is told once more for each kind, with what starts
it now. Each of these stops is recognised by the subsession's state, never by
words in its reason, so a summary its agent reports never reads as one.
A parent's success report is refused while any of its subsessions is open,
even one that already reported: it collects each and ends it with
`subsession cancel`, or reports another outcome
([coordination.md](coordination.md#subsessions)). One started or resumed
after that success report keeps the parent in **Waiting for 1 subsession**,
not Finished: review, until it ends. A subsession that reported success stays open until its
parent or a person ends it; after 48 hours without use its sandbox is
released like any session's, and its parent's mail starts a new one
([Idle release](failure-handling.md#idle-release)). A
resumed subsession reports to its parent again while the parent is open; one
whose parent has ended is resumed with its parent or on its own, and on its
own it reports to no parent from then on.
Its success or failure is for the parent
alone: it never shows as Needs you or Finished: review and never notifies
you, though its requests of a person still do
([failure-handling.md](failure-handling.md#needs-you)). The agent commands are in
[coordination.md](coordination.md#subsessions).

Subsessions go one level deep: a subsession cannot start subsessions. A parent must be
a Standard or Enhanced session that wakes when mail arrives, and a
Background session cannot start subsessions. Antigravity has no idle wake and
no Enhanced mode, so it cannot be a parent: `subsession start` from a
Standard Antigravity session is refused with `antigravity in Standard
mode has no idle wake, and it has no Enhanced mode; as a subsession it runs
only in Background, and a session that waits for mail needs another agent`. A
subsession must wake on mail too: `--mode standard` for an Antigravity
subsession is refused with the same message, and it runs Background. A
Standard Copilot, Gemini or Cursor session is woken by a line typed into its
terminal. A member in control of a session that is not a subsession is shown
the line for 45 seconds first; mail to a subsession they control waits until
they let go ([harnesses.md](harnesses.md#typed-wake)).

### Turn subsessions off

Subsessions are on for every Standard or Enhanced session you own. **Settings →
Subsessions** or:

```sh
cfd subsessions off                         # every session you own
cfd subsessions on
cfd session "fix the login bug" --agent claude --children off   # this session only
```

### Choose the agents subsessions use

Subsessions may use every agent you have installed, on your own account and on
each account shared with you. To keep them off an agent you do not want, or an
account whose subscription no longer works, use **Subsession agents** in
**Settings → Subsessions**, or the logos of the enabled agents after the
checked **Subsessions** box in **New session**; a narrower window shows their
count there, and a narrower one still only Settings. Switch off an agent to
block it on every account, including future shares. For agents with several accounts,
use the switches below the agent to block individual accounts. A single row
for your own account controls the whole agent. A single row for a teammate
controls only their account. Each change saves immediately and applies to
every session you own, however it was launched. From the CLI:

```sh
cfd subsessions                                        # what is on and off
cfd subsessions off --agent codex                      # on every account
cfd subsessions off --agent claude --account <member-id>
cfd subsessions on --agent codex
```

An agent's `subsession start` on a choice you turned off fails with `-32001
claude on <name>'s account is off for subsessions in the owner's settings
...`, `subsession options` lists it as `off`, and a subsession queued before
you turned its choice off is refused when its turn comes. Resuming an ended
subsession whose parent is open onto such a choice, with `cfd resume <id>
--account` or `--login`, fails the same way with `permission denied: session
<id> stays a subsession of <parent>, which is open, and claude on <name>'s
account is off for subsessions ...`; a resume on the login it records is not
refused. A subsession's usage
fallback, at launch or while it runs, never moves it onto an account you turned
its agent off on, even one turned off after it started.

A subsession uses its parent's launch fallback
policy: when its Claude or Codex account has used 95% of its quota, or its
Claude Code login the lower [usage limit](agents.md#use-only-part-of-a-plan)
its owner set, the subsession moves to the account with the most usage left among yours and those
shared with you, as [usage fallback](#usage-fallback) does for every launch,
unless the parent was launched with `--no-fallback`. The agent and model never
change.

**Allow subsessions** in a session's **More** menu, or the **Subsessions**
box in **New session**, allows or stops them for that one session without changing your
setting. Only the session's owner allows it, and a handoff to another member voids
it. An admin can turn it off. Handing a session to another member detaches it from
its parent and from its subsessions, so no lineage spans two owners;
`cfd sessions` then shows the subsession's `PARENT` with `(detached)`.

The quick-launch button beside **New session** launches your last agent again
with no task, and always allows subsessions for that session.

When a parent is closed (merged, abandoned, or completed and accepted), its
subsessions are closed with it: finished ones are relabeled the same way and
working ones are stopped first. A subsession its parent cancels ends `completed`
with the reason `stopped by parent session <id>`.

### Limits and usage

A workspace admin sets how many subsessions each parent may have busy at once:

```sh
cfd workspace settings --child-max-live 8
```

`--child-max-live` (default 8, at most 64) counts a parent's busy subsessions;
more wait in a queue and start as slots free, oldest first. A subsession that
reported or waits on a human holds no slot. A queued subsession is cancelled with
its parent. Every subsession is also admitted against the workspace
[budget](#budgets) when it is queued and when it starts.

Each subsession's spend counts once, on the account that paid. `cfd subsessions
<session-id>` and the parent's **Subsessions** section add up the parent and its
subsessions, split by account. A session that reports no cost (Codex, Gemini, pi) is
counted as unmetered, so totals read "at least".

- A budget admits sessions; it does not stop running ones. A parent can pass the
  cap by what its live subsessions spend.
- A parked parent woken by other mail can work beside its busy subsessions, so
  it can briefly exceed `--child-max-live`.
- A subsession gets the workspace's environment and secrets like any session of yours,
  but not its parent's transcript. It works in the parent's repositories,
  extra `--repo` ones included, from the parent's last commit, and inherits
  the parent's permission tier.
- Deleting a subsession takes its spend out of the parent's total; the
  workspace totals and `cfd cost` keep it.
- Turning subsessions off stops queued subsessions from starting; running ones
  continue. Kill them from the parent's **Subsessions** section or with
  `cfd kill <session-id>`.

## Limits

- Roles are viewer, collaborator, admin and super admin. There are no custom roles, and a grant has no role of its own.
- The permissive default lets any collaborator stop any session. Use `cfd protect`
  or `--message-others admins-only` to narrow it.
- A session's extra repos (`cfd session --repo`) share its primary workspace's
  environment, account and budget. Templates take one workspace.
- Evidence packets expire after 30 days.
- A merge of two members cannot be undone.
