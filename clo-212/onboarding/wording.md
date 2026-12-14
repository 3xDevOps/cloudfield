# Wording for approval

Each row is a replacement or addition. A dash means no current text in that spot. Braces stand for a value already available on the screen. The numbers refer to [ranked findings](findings.md). Existing error messages, commands and provider instructions stay intact.

## 1 · Invitation and access

| Where | Today | Proposed |
|---|---|---|
| 3 · [Invitation](../../internal/edge/service/templates/join.html), opening | You are invited to a Cloudfield server. Open the invitation in the Cloudfield app to join it. | Your coding sessions run on your team's server. Open Cloudfield and sign in with the GitHub account your teammate invited. |
| 3 · Valid invitation, footer | No Cloudfield app yet? Download the desktop app. | Install the [desktop app](../../docs/quickstart.md#1-install) or the [Android app](../../docs/install.md#android-app). On Android, choose Cloudfield Edge, then open this invitation again. |
| 7 · [Device code](../../web/src/routes/onboarding/edge-link.tsx#L267), split into two buttons | Copy code and open sign-in page | **Copy code** · **Open sign-in page** |
| 5 · [Set up your own server](../../web/src/routes/onboarding/servers.tsx#L347), first sentence | Setup ends by printing a claim link: paste it above. | Run the command under “Start the server here” in the setup output. Then paste the claim link above. |
| 1 · [Super admin inviting a collaborator](../../web/src/routes/members/invitations.tsx#L445), choices available but none picked | They reach only the workspaces you pick. Leave all unchecked to choose later. | No workspaces selected. They can join, but they need access to a workspace to start a session. You can grant access later. |
| 1 · [Repository](../../web/src/routes/onboarding/repository-step.tsx#L147), collaborator without access | Ask an admin to add a workspace | Ask for workspace access |
| 1 · Same callout | Only an admin can add a repository to this server. You can set up an agent in the meantime. | Ask the workspace owner or a super admin to give you access. If the project is new, ask an admin to add it. You can set up an agent while you wait. |
| 1 · Repository, beside Continue to Agent | — | Check again |
| 1 · [First session](../../web/src/routes/onboarding/first-run-step.tsx#L102), same empty list, second sentence | It starts from a workspace's base branch, so choose a workspace first. | Ask the workspace owner or a super admin for access before you start a session. |
| 1 · Same state, primary action | Choose a repository | Check workspace access |
| 1 · [Board](../../web/src/routes/board/empty-board.tsx#L74), same state | No workspace yet | Ask for workspace access |
| 1 · Same state, body | A workspace is a repository and the base branch every session starts from. | A workspace is a repository and the branch your sessions start from. Ask the workspace owner or a super admin for access. |
| 1 · Same state, primary action | Add your repository | Check workspace access |
| 1 · Same state, secondary action when no agent is installed | — | Set up an agent |
| 8 · [Connector picker](../../internal/edge/service/templates/choose.html#L16), both lists empty | None of your servers can take this connection. | No servers are listed for this GitHub account. Check your account or ask a teammate for an invitation. If you have an invitation, join in Cloudfield, then start the connection again. |
| 9 · [First session](../../web/src/routes/onboarding/first-run-step.tsx#L197), optional link only | Finish setup and connect ChatGPT or Claude | Open connector settings for ChatGPT or Claude |

The no-edge [Settings](../../web/src/routes/settings/connectors.tsx#L523) explanation and Edge guide move above the setup steps, which appear only when applicable. The existing text stays. The invitation fallback, claim ownership warning and code expiry stay in place. For the desktop installation link use the client instructions, including the Windows option.

## 2 · Project, coding agent and Assistant

| Where | Today | Proposed |
|---|---|---|
| 4 · [Local clone](../../web/src/components/workspace-repository.tsx#L60), local source | Link a clone on this computer and Cloudfield pushes {branch} for you. Linking adds an `aether` remote; your history and origin stay as they are. | Linking adds an `aether` remote to your clone. Your history and origin stay as they are. To send {branch} to the server, choose **Push now** or run the Git command. |
| 4 · Selected project with verified server base, desktop clone optional | — | {branch} is ready on the server. You can continue without linking a local clone. |
| 4 · Confirmed missing local base after linking | — | Push {branch} before you start a session. You can set up an agent first. |
| 4 · Same state, [secondary action](../../web/src/routes/onboarding/repo-step.tsx) | Continue | Continue without pushing |
| 4 · After a manual push, reuse the existing retry label | — | Check again |
| 2 · [Installed Claude Code row](../../web/src/components/agents/agent-list.tsx#L103), guided sign-in available | Log in | Sign in |
| 2 · Accessible name on that row | Log in Claude Code | Sign in to Claude Code |
| 2 · [Setup](../../web/src/components/agents/agent-setup.tsx), new primary action after installation | — | Sign in to Claude Code |
| 2 · Same state, manual path disclosure | — | Use the terminal instead |
| 6 · [Guide offer](../../web/src/routes/onboarding/layout.tsx#L36) | Stuck? Ask Cloudfield | Ask the Assistant (optional) |
| 6 · [Unconfigured panel](../../web/src/components/assistant/states.tsx), before agent selection | The assistant runs Claude Code or Codex in a sandbox of its own, with a sign-in of its own. Sign in to one to start. | The Assistant can help you manage sessions and answer questions. It uses a separate sign-in. Choose an agent below, or close this panel to keep working without the Assistant. |
| 6 · Questionnaire dismissal inside the panel | — | Skip for now |

The guided dialog keeps its billing choices, prompts and result labels. The manual path keeps **Copy login command** and **Check** or **Check again**. Moving Git identity below the project choices (10) changes no strings. The existing approval question, warnings and defaults stay until the separate questionnaire is approved. No new questionnaire questions are proposed here.

## Guide edits to ship alongside the UI

| Where | Today | Proposed |
|---|---|---|
| 1 · [Teams](../../docs/teams.md#check-your-workspace), add after the grant instructions | — | **Developer nightly.** After the owner grants access, choose **Check workspace access** on the board or **Check again** in Repository. |
| 3 · [Android app](../../docs/install.md#android-app), add after the mode choice | — | If you opened an invitation before choosing Cloudfield Edge, open the invitation again now. |
| 9 · [Connectors](../../docs/connectors.md#get-the-url), after app selection | The section shows the URL at once. | The section shows the URL when the server has an edge. On a developer nightly, if you see the Edge guide instead, ask an admin to enable the edge. |
| 4 · [Quickstart](../../docs/quickstart.md#other-sources), additional note | — | **Developer nightly.** Linking a local clone adds the remote. Choose **Push now** or run the displayed Git command to put the branch on the server. |
| 2 · [Quickstart](../../docs/quickstart.md#5-set-up-your-agent), steps 3–4 | Click **Install Codex**. Once installed, click **Copy login command**. Paste `codex login --device-auth` at the environment's shell prompt, review it and press Enter. Open the printed URL in your browser and enter the one-time code. Click **Check**. Look for **Installed** and **Login found**, then **Done**. | Click **Install Codex**. **Developer nightly** — Choose **ChatGPT device code → Start device sign-in** for your ChatGPT plan. Follow the browser prompt and choose **Done** in the dialog. **v0.10.0** — Click **Copy login command**. Paste `codex login --device-auth` at the environment's shell prompt, review it and press Enter. Open the printed URL in your browser and enter the one-time code. Click **Check**. **Both versions** — Look for **Installed** and **Login found**, then **Done**. |
| 2 · [Agents](../../docs/harnesses.md), nightly sign-in paragraph, addition | — | In **Onboarding → Agent**, choose **Sign in** beside an installed Claude Code, or **Sign in to Claude Code** after installation. **Use the terminal instead** shows the manual steps. |
| 6 · [Assistant](../../docs/assistant.md#first-use), first-open paragraph, prefix the existing automatic behavior with the stable version | The first time you open the panel, while no agent has ever been signed in for the assistant, the panel starts the sign-in of the first agent the server lists, Claude Code before Codex. | **Developer nightly.** Open the Assistant and choose **Sign in** beside Claude Code or Codex. Close the panel to continue without the Assistant. **On v0.10.0**, the first time you open the panel, while no agent has ever been signed in for the assistant, the panel starts the sign-in of the first agent the server lists, Claude Code before Codex. |
| 6 · [Assistant](../../docs/assistant.md), disabled-state description, nightly button reference | Stuck? Ask Cloudfield | Ask the Assistant (optional) |
| 6 · [Assistant](../../docs/assistant.md#first-use), when the questionnaire ships | — | **Skip for now** closes the questions without changing your settings. You can still use the Assistant. |
