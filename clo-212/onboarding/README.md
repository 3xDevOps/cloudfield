# The first ten minutes in Cloudfield

**Keep Repository → Agent → First session.** With a ready agent and project, an invited developer needed four actions after Join. **Use → Continue → Run → Launch**, with a task entered before Launch. The biggest obstacle came one step earlier. An invitation can work perfectly and still leave the person with no project to use.

[Ranked findings with screenshots](findings.md) · [Counts and times](#counts-and-times) · [First owner](#first-owner) · [Invited teammate](#invited-teammate) · [Phone](#phone) · [Connector](#connector) · [Evidence limits](#evidence-limits)

[Proposed flow and two pull requests](proposal.md) · [All wording changes for approval](wording.md)

A **workspace** is a repository and the base branch sessions start from. A **session** gives a coding agent a separate checkout and branch in a sandbox on the server. **Needs you** collects requests for a person to answer. The **Assistant** is a separate optional helper. A **connector** lets another AI app act as the signed-in member within the permissions they grant.

## Counts and times

One step here means a button or link activation. Fields count values supplied, including pasted codes or commands. Typing, Enter in the shell, scrolling, switching apps and the automatic handoff add no button steps. A decision means a distinct choice or verification, including keeping the offered mode. Counts are for the paths below, with no optional identity, model or configuration edits. A task counts even when a mode allows an empty launch, because an idle agent has no work yet.

| Path from a signed-out app to a first task | Steps | Fields | Decisions | Observed time to first mock reply |
|---|---:|---:|---:|---|
| First owner, pasted claim, local clone, agent ready | 13 | 5 | 9 | Desktop 6.816 + 9.448 = **16.264 s** |
| Teammate, link handed to app, ready project and agent | 9 | 2 | 7 | Desktop 6.620 + 6.620 = **13.240 s** |
| Teammate, invitation found by account | 10 | 2 | 7 | Desktop 6.709 + 6.620 = **13.329 s**, plus comparing the ID |
| Phone, link handed to packaged gateway, ready project and agent | 9 | 2 | 7 | 390 wide 8.964 + 6.531 = **15.495 s** |
| Phone, invitation found by account | 10 | 2 | 7 | 390 wide 7.633 + 6.531 = **14.164 s**, plus comparing the ID |

These are sums of two separate local replays. The first clock ran from app sign-in to a successful link response. The second ran from opening Repository through visible output in Chat, with screenshots off. Launch to first reply alone took 6.47 s for the owner, 4.77 s for the teammate and 4.59 s on the packaged phone gateway. Including the invitation page and simulated handoff, the link segment took 7.35 s desktop and 9.70 s phone. The dashboard mock responds to the task without interpreting the repository. We verified the workspace and mode on the server. The connector test separately checked actual repository output and has its own clocks [below](#connector).

**Do not treat these as customer times.** One automated observation per case, local network, small test repo, cached container image, instant fake provider and scripted agent. Real installation, reading, copying, provider approval, remote fetches, image pulls, model latency and waiting for access are unmeasured. A missing grant has no finite completion time for the invitee working alone.

| How to reproduce the count | Steps | Fields | Decisions |
|---|---|---|---|
| Shared device sign-in | 4 · Sign in twice, Continue, Confirm sign-in | 1 · code | 2 · account, device |
| Then claim or join | 2 · Use link, Claim, or 1 · Join from an app handoff, or 2 · Join, Trust and join from the list | 1 for a pasted link, otherwise 0 | 1 · destination and role |
| Owner after claim | 7 · Create from local clone, Create workspace, Add remote, Push now, Continue, Run, Launch | 3 · workspace name, path, task | 6 · source route, project, base, agent, mode, task |
| Teammate after join | 4 · Use, Continue, Run, Launch | 1 · task | 4 · project, agent, mode, task |
| Add for a fresh Claude Code setup, subscription route | 4 · Set up, Install, Check again, Done before Run | 2 terminal entries · command and returned code | 1 · billing route |

### Fresh agent setup

The last row combines [setup source](../../web/src/components/agents/agent-setup.tsx#L166) with the stand-in login. The command is typed directly. After a fresh install Cloudfield checks once automatically, so the manual button says **Check again**. Our already-installed stand-in showed **Check**. **Copy login command** adds one activation. The first Android mode choice adds one tap and one decision.

| Fresh Claude Code setup before provider-specific actions | Steps | Fields | Decisions |
|---|---:|---:|---:|
| First owner with a pasted claim and local clone | 17 | 7 | 10 |
| Invited teammate with app handoff | 13 | 4 | 8 |
| Same teammate on first Android open, including mode choice | 14 | 4 | 9 |

A manual **Open in Cloudfield** adds one tap. A claim link opened directly in the app saves one step and one field. For an owner using GitHub, the five in-app actions before Agent are Add GitHub repository, Connect GitHub, select the repo, Review repository and Use repository. Copying the device code and opening GitHub together adds a sixth, plus one code field at the provider.

For the nightly Codex device path, [setup](../../web/src/components/agents/agent-setup.tsx#L61) and the [dialog](../../web/src/components/agents/sign-in-default.tsx#L295) add six activations to a ready-agent path. Choose Set up, Install Codex, ChatGPT device code, Start device sign-in, Done in the dialog and Done in setup. That gives **15 steps, 2 in-app entries and 8 decisions** for the teammate with an app handoff with the offered mode. Add one code entry in the provider browser. This is a source count, excluding optional copy and open buttons. The ChatGPT account or workspace must allow device login.

## First owner

### Before opening the app

For self-hosting on Linux, follow [Install](../../docs/install.md) and the **Developer nightly** notes in [Quickstart](../../docs/quickstart.md). The two machines have different jobs. The server runs agents. The client on the developer's computer opens the dashboard. On a managed machine the operator would own the server steps. No hosted team creation or payment screens were present in this path.

| Step | Evidence |
|---|---|
| Run the installer interactively on each machine. Select server here and client on the computer. The client installer builds the desktop app on Linux and macOS. The app’s own server command preselects the server role. | [Desktop](screens/s-role-desktop.png) · [390](screens/s-role-phone.png) |
| Server setup asks for the Cloudfield SSH listen address. Keep the default here. | [Desktop](screens/s-listen-desktop.png) · [390](screens/s-listen-phone.png) |
| Choose a data directory. This test used temporary storage. | [Desktop](screens/s-data-desktop.png) · [390](screens/s-data-phone.png) |
| Read the relay disclosure and configuration. Confirm **Write it**. | [Desktop](screens/s-write-desktop.png) · [390](screens/s-write-phone.png) |
| Choose whether agents need Docker inside sessions. The test declined Sysbox. | [Desktop](screens/s-sysbox-desktop.png) · [390](screens/s-sysbox-phone.png) |
| Read **Next**. Start the service with the printed systemctl commands and check `sudo cloudfield-server edge status`. Keep the claim link private. The first claimant owns the server. | [Desktop](screens/s-next-desktop.png) · [390](screens/s-next-phone.png) |

That adds two installer role answers and four setup responses on the tested path, separate from app counts. Setup prints a 30-minute claim window with five attempts. If needed before claiming, run `sudo cloudfield-server edge claim-code` on the server. Wait for the edge status to show **connected since**. The app route below replaces the terminal login and link commands. Running both would duplicate work.

### Sign in and confirm the device

Cloudfield uses GitHub to identify a member. The edge is the relay between the app and the team's server. The same device sequence applies to a teammate.

| Step | Evidence |
|---|---|
| Open the app without a link, or open a claim link. The latter explains who becomes admin. Select **Sign in with GitHub**. | [Plain](screens/sign-in-desktop.png) · [390](screens/sign-in-phone.png) · [Claim](screens/claim-sign-in-desktop.png) · [390](screens/claim-sign-in-phone.png) |
| The app displays a code and opens a browser. It polls while waiting. Copying the code also opens the page. | [Desktop](screens/device-code-desktop.png) · [390](screens/device-code-phone.png) |
| A fresh browser asks for **Sign in with GitHub** again. The fake provider accepted the selected account. | [Desktop](screens/browser-sign-in-desktop.png) · [390](screens/browser-sign-in-phone.png) |
| Find the code in the app, enter it in the browser and choose **Continue**. | [Desktop](screens/device-enter-desktop.png) · [390](screens/device-enter-phone.png) |
| Check the request and device, then **Confirm sign-in**. Return to the app. | [Check](screens/device-confirm-desktop.png) · [390](screens/device-confirm-phone.png) · [Return](screens/device-done-desktop.png) · [390](screens/device-done-phone.png) |
| With no server listed, expand the setup instructions if needed. Paste the claim link under **Have a link to a server?** and choose **Use link**. | [Empty](screens/no-servers-desktop.png) · [390](screens/no-servers-phone.png) · [Paste](screens/paste-claim-desktop.png) · [390](screens/paste-claim-phone.png) |
| Check the account and choose **Claim**. A claim opened in the app goes directly to this choice after sign-in. | [Desktop](screens/claim-desktop.png) · [390](screens/claim-phone.png) |

### Repository

| Step | Evidence |
|---|---|
| The linked app opens Repository. Optional Git identity controls commit attribution. A local gateway can prefill it. Leaving it unsaved does not block progress. Pick a source below. | [Desktop](screens/repo-desktop.png) · [390](screens/repo-phone.png) · [390 scrolled](screens/sources-phone.png) |
| **Local clone**, tested end to end. Choose **Create from local clone**, enter the name, keep an existing base branch and choose **Create workspace**. | [Desktop](screens/create-desktop.png) · [390](screens/create-phone.png) |
| Enter the absolute path on the gateway's computer and choose **Add remote**. The desktop shell can also offer a folder picker. | [Desktop](screens/path-desktop.png) · [390](screens/path-phone.png) |
| This adds an `aether` remote. Choose **Push now** or run the displayed Git command. Check the actual push result, then **Continue**. | [Linked](screens/linked-desktop.png) · [390](screens/linked-phone.png) · [Pushed](screens/pushed-desktop.png) · [390](screens/pushed-phone.png) |
| Negative test. Continue before the push, then skip Agent. **The base branch is not ready** and **No agent is installed yet** appear together. **Review repository** recovered the saved link. We pushed from there. | [Desktop](screens/double-desktop.png) · [390](screens/double-phone.png) |
| **GitHub**, simulated provider and import responses. The highlighted path asks for a separate repository connection. Choose **Connect GitHub**, then authorize the device at GitHub. | [Permission](screens/permission-desktop.png) · [390](screens/permission-phone.png) · [Code](screens/code-desktop.png) · [390](screens/code-phone.png) |
| Select a repository. Inspect branch and publishing destination. Read-only access can supply code. Publishing needs a writable destination and credentials. | [List](screens/repos-desktop.png) · [390](screens/repos-phone.png) · [Selection](screens/read-desktop.png) · [390](screens/read-phone.png) |
| **Review repository** creates the workspace. Verify the fetched revision and choose **Use repository** to accept it and enter Agent. A missing revision requires a successful fetch before acceptance. | [Review](screens/revision-desktop.png) · [390](screens/revision-phone.png) · [Accepted](screens/accepted-desktop.png) · [390](screens/accepted-phone.png) |
| **Git URL**, alternative form only. Supply name, URL, branch and source authentication. Private sources can use a read-only deploy key. Review and adopt a fetched candidate separately. | [Desktop](screens/import-desktop.png) · [390](screens/import-phone.png) |

### Agent and first session

The agent runs in the member's server environment, the personal sandbox shared across their workspaces. Signing in on a laptop, connecting a repository and signing in a coding agent are separate jobs.

| Step | Evidence |
|---|---|
| Pick **Set up** on the preferred agent. An empty agent list offers **Skip for now**. | [Desktop](screens/none-desktop.png) · [390](screens/none-phone.png) |
| Compare Standard (terminal) and Enhanced (Chat and controls), choose a mode, then install and check. The installation buttons were inspected. The test put a stand-in in the environment instead of downloading a real CLI. | [Modes](screens/install-desktop.png) · [390](screens/install-phone.png) · [Install](screens/check-desktop.png) · [390](screens/check-phone.png) |
| Codex has its own install and device-code or API-key choice. The latter screen uses a simulated installation result. No key entered. | [Install](screens/codex-desktop.png) · [390](screens/codex-phone.png) · [Methods](screens/codex-method-desktop.png) · [390](screens/codex-method-phone.png) |
| For installed but signed-out Claude Code, choose **Log in**, select subscription or Console and run the login command in the embedded environment terminal. | [Row](screens/login-desktop.png) · [390](screens/login-phone.png) · [Command](screens/terminal-desktop.png) · [390](screens/terminal-phone.png) |
| Follow the provider prompt, enter the returned code, click **Check**, verify **Login found** and choose **Done**. The skill's stand-in accepted a test code. **Run** now appears. | [Prompt](screens/challenge-desktop.png) · [390](screens/challenge-phone.png) · [Check](screens/done-desktop.png) · [390](screens/done-phone.png) · [Ready](screens/return-desktop.png) · [390](screens/return-phone.png) |
| Comparison on the existing Agents page. **Sign in** already has billing selection, a guided code field and completion. We also completed this with the stand-in. | [Choose](screens/choice-desktop.png) · [390](screens/choice-phone.png) · [Enter](screens/paste-desktop.png) · [390](screens/paste-phone.png) · [Result](screens/signed-desktop.png) · [390](screens/signed-phone.png) |
| Skipping with nothing installed leads to **Set up an agent** or **Go to board**. The latter shows **No agent installed** and a setup action. | [Skip](screens/skip-desktop.png) · [390](screens/skip-phone.png) · [Board](screens/noagent-desktop.png) · [390](screens/noagent-phone.png) |
| **Run** on a ready row opens First session. Set a real task, review agent, mode and model, then **Launch**. Interactive modes can start blank. Background needs a task. | [Blank](screens/untasked-desktop.png) · [390](screens/untasked-phone.png) · [Filled](screens/launch-desktop.png) · [390](screens/launch-phone.png) |
| Launch goes to the session. The Enhanced mock replied to a README task and the board listed it. The stand-in CLI was never launched as a coding agent. | [Chat](screens/reply-desktop.png) · [390](screens/reply-phone.png) · [Board](screens/board-desktop.png) · [390](screens/board-phone.png) |

### Invite a teammate

| Step | Evidence |
|---|---|
| Open **Members → Invite member**. Enter a GitHub username or switch to email. Choose the role. | [Members](screens/members-desktop.png) · [390](screens/members-phone.png) · [Form](screens/invite-form-desktop.png) · [390](screens/invite-form-phone.png) |
| Keep Collaborator, check the project and choose **Create invite**. A super admin may leave all unchecked. | [Desktop](screens/invite-workspace-desktop.png) · [390](screens/invite-workspace-phone.png) |
| Copy the link for the teammate or tell them to sign in with the invited account. The private test sent nothing externally. | [Desktop](screens/invite-created-desktop.png) · [390](screens/invite-created-phone.png) |

## Invited teammate

| Step | Evidence |
|---|---|
| Open the invitation. The page tries to launch the app automatically. **Open in Cloudfield** retries. **Copy** is the fallback for pasting into the app. No server install is needed. | [Desktop](screens/invite-page-desktop.png) · [390](screens/invite-page-phone.png) |
| With the handoff, the app prompts for the invited GitHub account. Complete the [device sequence](#sign-in-and-confirm-the-device). Check the account and role, then **Join**. | [Start](screens/invite-sign-in-desktop.png) · [390](screens/invite-sign-in-phone.png) · [Join](screens/join-desktop.png) · [390](screens/join-phone.png) |
| Without the handoff, sign in normally. For a listed invitation choose **Join**, compare the server ID independently with the admin, then **Trust and join**. Nightly has no further device approval. Some invitations require the original link. Paste it as for a claim and select **Use link**. | [List](screens/invited-desktop.png) · [390](screens/invited-phone.png) · [Check](screens/trust-desktop.png) · [390](screens/trust-phone.png) |
| In Repository, **Use** the shared project. Check the base branch. Desktop offers a local clone. We left it alone and chose **Continue**. | [List](screens/bob-list-desktop.png) · [390](screens/bob-list-phone.png) · [Selected](screens/bob-chosen-desktop.png) · [390](screens/bob-chosen-phone.png) |
| Set up and sign in an agent in your own environment using the [same steps](#agent-and-first-session), or choose **Run** on a ready row. Enter a task in First session and **Launch**. | [Ready](screens/bob-ready-desktop.png) · [390](screens/bob-ready-phone.png) · [Task](screens/bob-launch-desktop.png) · [390](screens/bob-launch-phone.png) |
| Chat shows the turn. The board shows the team's sessions. **Needs you** starts empty. | [Turn](screens/bob-reply-desktop.png) · [390](screens/bob-reply-phone.png) · [Board](screens/bob-board-desktop.png) · [390](screens/bob-board-phone.png) · [Inbox](screens/bob-needs-desktop.png) · [390](screens/bob-needs-phone.png) |
| We triggered a permission request in a separate mock turn. The request appeared in Needs you, the board and Sessions with the Assistant off. Review the session or answer directly. | [Request](screens/bob-attention-desktop.png) · [390](screens/bob-attention-phone.png) · [Board](screens/bob-working-desktop.png) · [390](screens/bob-working-phone.png) · [Sessions](screens/sessions-desktop.png) · [390](screens/sessions-phone.png) |

The [nightly join guide](../../docs/teams.md#developer-nightly-sign-in) gives two more recovery paths. Sign in again if the edge reports the GitHub sign-in is over 24 hours old. Ask the admin for a fresh invitation if the seven-day invitation expired.

### What if nothing is ready?

| Condition | Result |
|---|---|
| No workspace granted | Join succeeds. Repository suggests adding a workspace, even on a server with a project. **Continue to Agent → Skip for now** reaches First session with **Choose a repository**. **Go to board → Add your repository** returns this collaborator to the same advice. [Join result](screens/no-workspace-desktop.png) · [390](screens/no-workspace-phone.png) · [Repository](screens/bob-unassigned-desktop.png) · [390](screens/bob-unassigned-phone.png) · [First session](screens/bob-choose-desktop.png) · [390](screens/bob-choose-phone.png) · [Board](screens/bob-nowork-desktop.png) · [390](screens/bob-nowork-phone.png) |
| After a grant | The [workspace owner or a super admin](../../docs/teams.md) can grant access. The owner can use `cloudfield member list` then `cloudfield workspace grant <workspace> <member-id>`. We issued the grant through the private server and reopened Repository. The project was selectable. [Desktop](screens/bob-list-desktop.png) · [390](screens/bob-list-phone.png) |
| Workspace and agent ready, zero sessions | **No sessions yet → New session** gives a task form with project, branch and agent. This is a useful fallback. The optional Docker offer above it can wait. [Board](screens/empty-desktop.png) · [390](screens/empty-phone.png) · [Form](screens/dialog-desktop.png) · [390](screens/dialog-phone.png) |
| Leave the guide | **Go to board** or a successful launch finishes onboarding. Leaving at the last step for connector settings also counts as completion. Return through **Settings → General → Setup guide → Open guide**. [Exit](screens/skip-desktop.png) · [390](screens/skip-phone.png) · [Settings](screens/reverse-desktop.png) · [390](screens/reverse-phone.png) |

### What happens if someone asks for help?

With the Assistant enabled and unconfigured, **Stuck? Ask Cloudfield** opened a separate Claude Code sign-in immediately. The panel explains the isolation and offers **Choose another agent**. We intercepted the login request before it reached the terminal. With a simulated signed-in status, the panel asks **How should your assistant act?** with **Ask before acting** recommended. The regular launch and permission checks above used no Assistant.

[Entry](screens/offer-desktop.png) · [390](screens/offer-phone.png) · [First open](screens/autologin-desktop.png) · [390](screens/autologin-phone.png) · [After sign-in](screens/approval-desktop.png) · [390](screens/approval-phone.png)

## Phone

The 390 links throughout are the actual narrow views. The Android path has three important differences.

1. From the [invitation](screens/invite-page-phone.png), a new Android user must find the [APK installation instructions](../../docs/install.md#android-app), install `cloudfield-android.apk` (or `aether-android.apk` on an older release) and choose **Cloudfield Edge** on **Connect to Cloudfield**. Tailscale is for people with that network already set up. [Source exhibit](screens/android-source-desktop.png) · [390](screens/android-source-phone.png) shows the two native options from resources. No emulator or physical phone was available.
2. [MainActivity](../../android/app/src/main/kotlin/io/aether/android/MainActivity.kt#L177) drops a cold link before connection mode exists. [SetupActivity](../../android/app/src/main/kotlin/io/aether/android/SetupActivity.kt#L71) starts the app again without that link. Reopen the invitation or use the account list. Switch between [app code](screens/device-code-phone.png) and [browser](screens/device-enter-phone.png), [confirm](screens/device-confirm-phone.png), then [Join](screens/join-phone.png). OS handoff and keyboard behavior remain unmeasured.
3. [Use the project](screens/bob-list-phone.png) and [continue](screens/bob-chosen-phone.png). The [packaged gateway](../../internal/localgw/local.go) omits local Git identity lookup, clone linking and pushing. Use an existing workspace or, as an admin, a remote source. A desktop gateway at the same width still has local operations. [Run](screens/bob-ready-phone.png), [launch](screens/bob-launch-phone.png) and [read the turn](screens/bob-reply-phone.png). **Sessions** in the bottom bar shows the [list](screens/sessions-phone.png). **Needs you** opens the [question](screens/bob-attention-phone.png) directly.

## Connector

An existing member can work entirely from a supported AI app. Follow [Connectors](../../docs/connectors.md) to add the universal `<edge-url>/mcp` as a custom connector and start the connection. A local MCP client played the AI app. No Cloudfield phone install is required for someone already connected through that app. The browser screens below are Cloudfield's.

| Step | Evidence |
|---|---|
| In a signed-out browser, **Sign in with GitHub**. This path has no Cloudfield device code. | [Desktop](screens/c1-signin-desktop.png) · [390](screens/c1-signin-phone.png) |
| No server listed stops here. A pending invitation can be listed but unavailable. Join in Cloudfield first, obtain workspace access, then restart the connection. | [Empty](screens/c2-empty-desktop.png) · [390](screens/c2-empty-phone.png) · [Invited](screens/c2-invited-desktop.png) · [390](screens/c2-invited-phone.png) |
| As a member check the client, account, server and role. Select **Continue** even with one server. | [Desktop](screens/c3-choose-desktop.png) · [390](screens/c3-choose-phone.png) |
| Review read access, which is always included. **Launch and message** starts checked. **Stop and approve** starts unchecked. Keep or change each, then **Allow** to return to the app. Launch requires write access. | [Scopes](screens/c4-allow-desktop.png) · [390](screens/c4-allow-phone.png) · [Action](screens/c4-allow-bottom-desktop.png) · [390](screens/c4-allow-bottom-phone.png) |
| Alternate server-specific pairing can require a one-time code from **Settings → Connections → ChatGPT and Claude** or `cloudfield mcp`. We inspected this form separately. | [Code](screens/c5-code-desktop.png) · [390](screens/c5-code-phone.png) · [Action](screens/c5-code-bottom-desktop.png) · [390](screens/c5-code-bottom-phone.png) |
| Give the AI app a task, workspace and agent or usable default. Agent sign-in happens outside the connector. The test client listed workspaces, launched and checked status. The universal test launcher only queues. | [Tool results](screens/c6-receipts-desktop.png) · [390](screens/c6-receipts-phone.png) |
| A separate code-based integration run pushed a test repository, launched a real container and checked session history for the output of `check.sh`. | [Tool results](screens/c7-working-desktop.png) · [390](screens/c7-working-phone.png) |

**Three activations, zero typed fields, three decisions** to authorize the universal connection, counting the server and two scope choices. Add the client URL when configuring manually and a task prompt with the project and agent decisions. With a manually added URL and a single prompt specifying task, workspace and agent, that is **two supplied values and six decisions** including the task, workspace and agent. Client buttons vary. An unjoined person also needs the teammate path. No Assistant setup applies.

One local sample from Sign in through callback took **5.704 s desktop, 0.580 s at 390**, including screenshot pauses under different loads. The three queued-path calls took 73 and 24 ms after authorization. In the separate working run, from launch request, the server returned running at **5.087 s**, reported working at **5.188 s** and returned the expected repository output at **7.231 s** including an intentional four-second wait. These clocks cannot be added or used to compare devices.

## Evidence limits

- Reviewed nightly source at `9d08a81a1417e41d68fa33aea02f9774d2a7bd6c`. The CLO-17 history covers install output and sign-in (#2508, #2511, #2512, #2514, #2518, #2522, #2523), invites (#2525, #2528), access and copy (#2533, #2547). Later changes cover agent setup (#2607, #2616, #2636, #2696) and first-session and teammate guides (#2679, #2680). Follow the nightly sections where stable differs.
- Dark Chromium at 1440 × 900 and 390 × 844 CSS pixels. All accounts, teams, repositories and tasks are fixtures. Opaque masks cover identifiers, links, addresses, codes and transcript content. Example placeholders were suppressed. Terminal images render captured output. Connector receipts show tool excerpts at both widths. Neither is a third-party screenshot.
- Ran the installer role prompt only, then [server setup](../../cmd/aether-server/install.go) with temporary configuration and unit paths. No system service installation, public relay, provider account, production CLI login or hosted provisioning. The [private edge tests](../../internal/edge/edgetest) used a real local relay, SSH server, gateway and store, fake GitHub and simulated app link delivery. Device and server labels use test values.
- After linking, [sign-in](../../web/src/routes/onboarding/sign-in.tsx) opens the guide. An already linked launch can bypass it. Separate private `verify-cloudfield` runs opened the same [guide](../../web/src/routes/onboarding) directly, using a stock fixture and temporary variants with no initial workspace or registered mock, plus a packaged gateway. The Android capabilities apply to the phone join and teammate sequence. Other 390 captures show responsive layouts, including desktop-only clone controls.
- Real Git push, Docker, mock agent, Chat, session list and attention checks. The stand-in login, simulated GitHub import, Codex methods and Assistant status show UI behavior only. The [universal connector](../../internal/edge/service/universal.go) and [integration launch](../../internal/server/connector_integration_test.go) used separate local test clients. No single uninterrupted install-to-reply stopwatch, live vendor screens or user study.
