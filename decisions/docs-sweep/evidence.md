# How to reproduce the sweep

[Findings and page inventory](README.md) - checked 13 December 2026.

## What ships where

- The [product source reviewed](https://github.com/3xDevOps/cloudfield/tree/0e73617542304499bd7497324441f9a67df1f171) also shipped as [v0.11.0-nightly.126](https://github.com/3xDevOps/cloudfield/releases/tag/v0.11.0-nightly.126). The [installer](../../scripts/install.sh#L805) normally resolves GitHub's latest release, [v0.10.0](https://github.com/3xDevOps/cloudfield/releases/tag/v0.10.0) at the time of review. An unqualified change to match the nightly could break instructions for the default install.
- [The embedded filesystem](../../docs/embed.go) contains 39 top-level Markdown files. [Assistant topics](../../internal/assistant/tools/tools.go#L1184) enumerate them all, including design records. [The CLI](../../cmd/aether/main.go#L139) prints the bundled agent setup guide with `cloudfield help agents`. [Dashboard error links](../../web/src/components/ui/server-text.tsx) and [Android setup](../../android/app/src/main/res/values/strings.xml#L17) send readers to GitHub main. Installed help and linked help can therefore differ.
- Beta has its own directory. Its catalog selects 30 files from `docs/` and the root contributing guide. The site's committed Markdown matches [the November 26 tree](https://github.com/3xDevOps/cloudfield/tree/de6db88cd4a9bb75019ae10f8ded530ef4d52c77) for all 31 files. Eight of those files match v0.10.0 byte for byte. None match the reviewed nightly byte for byte. A difference in bytes alone is not a defect.
- The beta source reviewed was `aether-web` on branch `beta`, revision `f6aedf4ffc258bec9eb42aec77482e4ca3bf7de5`. See `src/lib/doc-catalog.ts`, `src/lib/docs.ts`, `src/app/docs/docs.tsx`, `scripts/fetch-docs.ts` and `package.json`. The normal build renders the saved snapshot. The separate refresh reads Cloudfield main and can retain the previous version of any guide on error.

## Missing contacts and next steps

[Security](https://beta.cloudfield.ai/docs/security#report-a-vulnerability) points to [Contributing](https://beta.cloudfield.ai/docs/contributing#security). Both currently end at the instruction to omit credentials. [PR #2675](https://github.com/3xDevOps/cloudfield/pull/2675/files) leaves every existing word and adds one sentence at each stop.

> Email hugo@cloudfield.ai and team@cloudfield.ai instead.

[Before and after previews](https://github.com/3xDevOps/cloudfield/tree/e5aeb8ba11d9ea795659638106e95d145f00e723/decisions/docs-sweep/pr) include both widths. The after images preview just the changed paragraph locally. Both addresses produce individual email links.

**Site owner handoff after merge.** The usual refresh is `bun scripts/fetch-docs.ts` in the site checkout. It updates every guide and media. To stay within the approval, carry only the two added lines into the existing `security` and `contributing` entries of `src/data/docs.json`. Review the diff for unrelated changes and check for retained old text. Use the normal beta build and publication process. Open both links above and verify both email destinations on each page. No site files were edited or published in this sweep.

Neither `src/app/security/page.tsx` nor `src/lib/faq.ts` contains the public-report warning. Both would benefit from a direct link to the reporting section. The footer's general team address does not identify the reporting route. Keep the [privacy request route](https://beta.cloudfield.ai/docs/privacy#who-publishes-it) distinct.

## Wrong or stale facts

| Reader test | Evidence and expected result |
| --- | --- |
| Copy Dictation > Install | The live clipboard contained CPU install, GPU install, status and remove. [The parser](../../cmd/aether-server/dictation.go#L45) performs removal. [Edge setup](../../docs/edge.md#turning-it-on) also sets an address and then clears it. [The config command](../../cmd/aether-server/config.go#L122) writes the last value. |
| Launch from a clean CLI setup | [Quickstart](../../docs/quickstart.md#from-the-cli) steps 4-6 use the same workspace name for two alternatives. [GitHub import](../../cmd/aether/workspace_import.go#L156) expects a connection. [Launch](../../cmd/aether/run.go#L179) uses the named agent. [Publish](../../cmd/aether/publish.go#L114) pushes commits only. These issues also occur on v0.10.0. |
| Install on an older Linux host | [Current prerequisites](../../docs/install.md#server-prerequisites) and [the kernel check](../../internal/gitengine/view.go#L43) require Linux 5.14 or later for the default staging view. A reader should see this before installing the current build. [Standard image](../../images/standard/Dockerfile#L35) clears package lists. Run `sudo apt-get update` before installing packages in a fresh environment. |
| Join a new team's server | [v0.10.0 setup](https://github.com/3xDevOps/cloudfield/blob/v0.10.0/cmd/aether-server/setup.go) includes the old Tailscale prompt. [New setup](../../cmd/aether-server/setup.go#L192) skips it on a fresh server. [The CLI](../../internal/cli/link.go#L239) refuses a first link by address. [Retired options](../../internal/serversetup/config.go#L112) include `edge-access`. Beta Teams still shows `invite --ttl`. [Current invite syntax](../../cmd/aether/invite.go) uses an account or email. |
| Invite someone as an admin | [The walkthrough](../../docs/agents.md#add-a-teammate) omits the grant. [The server](../../internal/sshd/admin.go#L394) requires a workspace the admin owns. [Teams](../../docs/teams.md#join-the-server) already gives a valid example. After joining, confirm the workspace in the switcher. |
| Close after review | [v0.10.0 Quickstart](https://github.com/3xDevOps/cloudfield/blob/v0.10.0/docs/quickstart.md#8-review-and-publish-the-result) explains retention. [Current end handling](../../internal/scheduler/end_job.go#L312) saves work then removes the sandbox. [Resume](../../docs/quickstart.md#8-review-and-publish-the-result) normally opens a fresh sandbox from the branch. Explain the kept-checkout exception. |
| Evaluate data use | Put the existing [edge inventory](../../docs/privacy.md#what-an-edge-stores) above the blanket opening claim. [Pending invitations](../../internal/sshd/edge.go#L915) can precede sign-in. [Agent instructions](../../internal/scheduler/coauthors.go#L70) can include memory and [connectors](../../docs/connectors.md#what-it-can-do) can return notes. Give the scope of local processing. |
| Interpret a spending limit | [Budget evaluation](../../internal/cost/budget.go#L35) uses metered cost and gates new launches. Running sessions continue. [Budget commands](../../cmd/aether/budget.go#L28) need an explicit workspace when several exist. [Notifications](../../internal/push/budget.go#L65) go to super admins and the workspace owner. |
| Look up commands | [Timeline](../../cmd/aether/timeline.go#L54) treats a positional argument as a session ID. [Member commands](../../cmd/aether/member.go#L31) distinguish listing and unlinking. [Host controls](../../web/src/routes/settings/hosts.tsx) already exist. [Android builds](../../Makefile#L499) bundle the CLI with [embedded web assets](../../web/embed.go). |

## Jargon, missing pages and navigation

- A **workspace** is the repository and its sessions. A **session** is one agent task in its own sandbox. An **environment** is where a member installs and signs in to agents. Use these words before introducing a harness, adapter, edge, grant or gateway.
- A possible first line is “Cloudfield is a multiplayer development environment where engineering teams and their coding agents work together. Engineers can watch and steer the work, and agents can message each other about shared tasks.”
- Give new engineers “Set up a server” and “Join my team”. Give leads “Access, privacy and cost”. Give returning users “Find a command or error”. Keep real service names, paths, links, output and aliases intact. The directory still advertises the old commands in Install and Local gateway. Use `cloudfield gui` and `cloudfield-server` in these summaries.
- Publish short guides for getting help, costs and limits, and everyday dashboard tasks. The help page should name the supported release, ask for platform, command and redacted error, and distinguish ordinary support, privacy requests and private reporting. Troubleshooting already exists. Link users directly to the matching symptom.
- On a phone, Browse guides opened 38 links on Quickstart and tapping Install landed on `#1-install`. There was no docs search control. The four linked-only guides lack a current-page outline and previous/next controls. Keep the working navigation and add a route back to the task.
- Tables scrolled inside their containers on 30 of 31 guides at phone width. The page itself stayed within the viewport. Troubleshooting's first table was 600 pixels wide in a 349-pixel area, hiding “what you do” until a sideways scroll. Put the action first. Eight guides show Mermaid diagram source as copyable code. Give the route in words or render the diagram with a text alternative.

## Broken links and checks

- Opened the directory, all 31 guides and nine related routes in dark Chromium at 1440 and 390 CSS pixels. All 41 returned HTTP 200. Compared beta links with the destination pages' actual IDs. All 589 distinct same-site URLs with fragments had targets. Checked the 410 rendered guide code blocks against the saved Markdown. All matched.
- [Notices](https://beta.cloudfield.ai/docs/notices) links to `web/public/fonts/LICENSE-vt323.txt` on GitHub main. It returned HTTP 404. [The snapshot-era file](https://github.com/3xDevOps/cloudfield/blob/de6db88cd4a9bb75019ae10f8ded530ef4d52c77/web/public/fonts/LICENSE-vt323.txt) exists. Link to the exact source revision for the documented assets.
- Checked relative files and guide headings in the repository, plus 31 distinct literal guide anchors in product source. No missing destination was found there. External checks excluded account settings and sign-in flows. Rate limits, access refusals and timeouts for the privacy history, Microsoft submission and Ubuntu package pages are inconclusive.
- Checked Cloudfield commands and flags against source, with focused checks on the paths above. No test used a real login, billed a provider, installed Cloudfield or operated a live server. The sweep does not certify every platform or third-party sign-in.

## Dark-mode screenshots

| What to look for | Desktop | Phone |
| --- | --- | --- |
| Directory and command summaries | [1440](screenshots/docs-1440.png) | [390](screenshots/docs-390.png) |
| Quickstart setup questions | [1440](screenshots/quickstart-action-1440.png) | [390](screenshots/quickstart-action-390.png) and [open guide list](screenshots/quickstart-nav.png) |
| Dictation's Copy block | [1440](screenshots/dictation-action-1440.png) | [390](screenshots/dictation-action-390.png) |
| Troubleshooting action column | [1440](screenshots/failure-handling-1440.png) | [390](screenshots/failure-handling-390.png) |
| Networking flowchart source | [1440](screenshots/networking-1440.png) | [390](screenshots/networking-390.png) |
