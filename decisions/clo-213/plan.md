# CLO-213 · A first reviewed change in ten minutes

**For Varsh’s approval · 15 December 2026 · Plan only**

Give a developer two ways in. **Set up my server** opens one worked example. **Join my team** skips server setup. Both end with the developer reading a real diff and deciding whether to keep it.

Write 14 short pages in `guides/`. Keep the detailed manuals in the product. Replace the 4,912-word web Quickstart with the example below. Generate diagrams when the website refreshes its guides. **Ten minutes is the target. We haven’t timed it yet.**

[Read the sample](#quickstart) · [Make the decisions](#decisions-for-varsh) · [See the page audit](#what-readers-see-today) · [Check the diagram evidence](#why-the-diagrams-show-code)

---

## Quickstart

Run Cloudfield on Linux. Ask Codex to add a link to your README for a new teammate. Review the edit in your browser.

**Invited by a teammate?** Start with **Join your team**.

### Before you start

- A fresh Linux server (x64 or arm64) with sudo, systemd, Docker Engine running, Git and `ssh-keygen`. Allow at least 2.5 GiB of available memory and 6 GiB of free disk, plus room for Docker images.
- A Mac or Linux computer with a browser. Both machines need `curl` and either `sha256sum` or `shasum`.
- A GitHub test project with a `README.md` and some code.
- Codex access with device code login enabled in ChatGPT.

These steps cover v0.10.0. The first download can take a few minutes.

### 1. Start Cloudfield on the server

In a server terminal, run the installer.

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --role server
```

Accept the SSH address and data directory. Answer **no** to Tailscale if asked. Both machines connect out to Cloudfield’s relay.

Choose **2** to require device approval. Claiming the server approves your computer. Press Enter at **Write it**. Answer **no** to Docker inside sessions.

**Keep the claim link private.** Whoever uses it first owns the server.

Start the service. Its name is still `aether-server`.

```sh
sudo systemctl daemon-reload && sudo systemctl enable --now aether-server
sudo cloudfield-server edge status
```

Look for `connected since` on the `connection` line. If it says `disconnected since`, check the reason there and retry the status command.

### 2. Connect from your computer

Open a new terminal **on your computer**. The second command opens the dashboard in your browser. Leave the terminal running.

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --client --role none --bin-dir "$HOME/.local/bin"
"$HOME/.local/bin/cloudfield" gui
```

1. Choose **Cloudfield relay** → **Sign in with GitHub**. Confirm the code in your browser.
2. Paste the whole claim link into **Claim or invite link**. Click **Claim and link**.
3. When you see **Connected**, click **Continue**.

Link expired after 30 minutes? Run `sudo cloudfield-server edge claim-code` on the server.

### 3. Pick a repository

Click **Add GitHub repository** → **Connect GitHub** → **Copy code and open GitHub**. Enter the code and authorize GitHub CLI. Your first sign-in identified you. This one lets your agents access repositories through your GitHub account.

Choose your test project. Check the branch and **Publish changes to**. Importing doesn’t push changes.

Click **Review repository**. If **Revision** matches the commit you want on GitHub, click **Use repository**.

Your **workspace** groups this repository, its starting branch and your tasks.

### 4. Sign in to Codex

Beside **Codex**, click **Set up**. Choose **Enhanced** so you can chat with Codex in the dashboard. Click **Install Codex**.

Click **Copy login command**. Paste `codex login --device-auth` into the terminal **inside the dashboard** and press Enter. Open the address it prints and enter the code.

Click **Check again**. Look for **Installed**, **Enhanced installed** and **Login found**. Click **Done**, then **Continue**.

### 5. Ask for one edit

A **session** gives Codex its own branch on the server. In **First session**, choose **Codex** and **Enhanced**. Paste this into **Task** and click **Launch**.

> Add one bullet at the end of README.md. Link to a source file a new teammate should read first. In one sentence, explain what they’ll learn there. Use a relative link. Change nothing else. Don’t commit or push.

### 6. Review the change

If **Mark complete?** appears, choose **Review later**. Open **Changes**. Is `README.md` the only file that changed? In **Files**, open the file the link points to. Does the file do what Codex says?

Want more detail? In **Changes**, hover over the added line and click **+**. Write “Name one function I should look at and say why.” Click **Comment**, then **Send to agent**. Check the revised line in **Changes**.

Keep the session open. To share your reviewed edit, follow **Review and publish**.

---

## Decisions for Varsh

| Decision | My pick | One alternative |
| --- | --- | --- |
| Where does the first visit end? | Review a one-file change. Let the reader decide when to publish. | Require a GitHub pull request and write access. |
| Which path do we teach first? | Linux server, browser on Mac or Linux, GitHub and Codex. An invitation skips setup. | Start with the desktop app and allow time for the extra download. |
| Where do we write? | `guides/` alongside the embedded manuals. | `docs/guides/` with a revised index check. |
| Who signs off? | A human docs maintainer approves every guide change. Agents can propose edits. | Allow the human feature reviewer to approve the copy too. |
| How do diagrams ship? | Build static images on the site. | Load Mermaid in the browser on diagram pages and keep a text fallback. |

## From the home page to a reviewed change

**Proposed opening copy**

> Cloudfield is a multiplayer development environment for fast-moving teams of engineers and their coding agents. You and your teammates can watch work in progress, steer an agent and review its changes. Agents can message each other when their work overlaps.

Put **Set up my server** and **Join my team** beside that copy on `/docs`. Point the home page’s **Quickstart** straight to the example. Keep **Troubleshooting** beside both paths. Put the full index below them.

- **New server** → Quickstart → see **Connected** → verify the Git revision → sign in to Codex → launch → compare the README link with the actual file.
- **Invited** → Join your team → confirm workspace access → Quickstart step 4 with the shared project. A missing workspace points to the exact access request to send the admin.
- **After review** → publish deliberately, ask for another edit or stop. Keep a link to the relevant reference beside each decision.

Borrow the small, inspectable repository edit from [GitHub’s Hello World](https://docs.github.com/en/get-started/using-github/hello-world). Borrow the ability to start at any task from [Docker’s learning path](https://docs.docker.com/learn/paths/get-started-with-docker-containers/). A teammate with an invitation should never have to read about systemd.

### The complete reading order

Each row is a proposed file under `guides/`. The number is a ceiling, including commands. The whole set fits in **6,480 words**. The first visit needs only the example, plus Join for an invited teammate.

| # | Page | File | Reader leaves able to… | Words |
| --- | --- | --- | --- | ---: |
| 1 | What is Cloudfield? | `README.md` | See where code runs and pick setup or an invitation. | 180 |
| 2 | Quickstart | `quickstart.md` | Run the server and judge a real edit in ten minutes. | 650 |
| 3 | Join your team | `join.md` | Use a private invitation and find the right project. | 300 |
| 4 | Install on another device | `install.md` | Install the desktop app or phone client and check the version. | 600 |
| 5 | Add a project | `projects.md` | Choose a source, verify the starting commit and set where changes go. | 450 |
| 6 | Connect a coding agent | `harnesses.md` | Pick an agent, sign in and tell who pays for usage. | 500 |
| 7 | Run and steer a task | `sessions.md` | Give a clear brief, answer questions and inspect the running app. | 400 |
| 8 | Review and publish | `review.md` | Comment on a line, choose a destination, open a pull request or discard the edit. | 450 |
| 9 | Invite a teammate | `teams.md` | Grant access to one project and check it together. | 450 |
| 10 | Work in parallel | `coordination.md` | Split a task, spot overlapping edits and share a decision with the next agent. | 550 |
| 11 | Prepare your tools | `environments.md` | Install a dependency and see what survives the next session. | 450 |
| 12 | Get notified | `watches.md` | Hear when a task needs an answer and reply from Slack. | 350 |
| 13 | Who can see my work? | `security.md` | Check what a member, agent and relay can access before sharing. | 500 |
| 14 | Troubleshooting | `failure-handling.md` | Match a connection, login or launch error to one check and a next step. | 650 |

Use **Reference** for specific commands and uncommon setups. Link to the exact heading in the matching release where available. Keep the full privacy policy and license notices accessible from the footer and their existing URLs. They are authoritative documents outside this set. Shortening them to fit a tutorial budget risks losing required text.

## What readers see today

The [live docs index](https://cloudfield.ai/docs) has **34 destinations**. Only 26 of the 31 Markdown guides map to files still in `docs/`. Four moved to `engineering/`. One lives at the repository root. Overview, FAQ and Compare come from the website.

**Live** counts whitespace-separated words in the served article body, including code. It excludes the page header, navigation and code toolbar. For the three site pages it counts the main content after the header and before the pager, including inline labels. **Saved** counts raw Markdown in the website’s committed `src/data/docs.json`. **Repo** counts raw Markdown at the current Cloudfield path. Compare the two Markdown columns to see version differences. The refresh script can retain an older copy per guide.

Paths below are relative to Cloudfield unless marked **site**. Each guide URL is `/docs/` plus its filename without `.md`, lowercased. For the four moved files, the site still requests the old `docs/` path. Their saved copies explain why readers can still see them.

| Page | Source file | Live | Saved | Repo | Reader | Verdict and destination |
| --- | --- | ---: | ---: | ---: | --- | --- |
| Overview | site `src/app/(docs)/docs/page.tsx` | 1,033 | — | — | First visitor | Keep and cut → two starting choices |
| Quickstart | `docs/quickstart.md` | 4,912 | 5,151 | 4,987 | First operator | Keep and cut → first review |
| Install | `docs/install.md` | 10,756 | 11,345 | 23,522 | Device owner | Keep and cut → device setup, link upgrades |
| Coding agents | `docs/agents.md` | 2,004 | 2,079 | 10,708 | Setup agent | Move to reference → installed agent instructions |
| Networking | `docs/networking.md` | 3,840 | 4,051 | 5,084 | Network admin | Move to reference → connection choices |
| Edge remote access | `docs/edge.md` | 12,083 | 12,637 | 28,430 | Relay operator | Move to reference → relay configuration |
| Teams | `docs/teams.md` | 7,526 | 7,815 | 14,174 | Admin and invitee | Keep and cut → Invite and Join |
| Coordination | `docs/coordination.md` | 14,621 | 14,918 | 21,978 | Team lead | Keep and cut → Work in parallel |
| Team memory | `docs/memory.md` | 1,815 | 1,953 | 2,433 | Teammate | Merge → Work in parallel |
| Environments | `docs/environments.md` | 5,836 | 6,016 | 9,170 | Project maintainer | Keep and cut → Prepare your tools |
| Environment home | `docs/environment-home.md` | 2,133 | 2,236 | 3,253 | Agent user | Merge → Prepare your tools |
| Terminals | `docs/terminal.md` | 4,270 | 4,472 | 7,271 | Developer | Merge → Run and steer |
| Enhanced sessions | `docs/enhanced-sessions.md` | 5,280 | 5,489 | 13,826 | Agent user | Merge → Run and steer |
| Agents | `docs/harnesses.md` | 7,802 | 8,333 | 13,378 | Agent user | Keep and cut → Connect a coding agent |
| Integrating an unsupported agent | `docs/harness-integration.md` | 1,265 | 1,364 | 1,390 | Integrator | Move to reference → custom agents |
| MCP bridge | `docs/mcp-bridge.md` | 2,757 | 2,866 | 3,236 | Tool author | Move to reference → bridge API |
| Watches | `docs/watches.md` | 5,657 | 5,938 | 6,898 | Session owner | Keep and cut → Get notified |
| Slack | `docs/slack.md` | 1,206 | 1,284 | 1,509 | Teammate | Merge → Get notified, link admin setup |
| Connectors | `docs/connectors.md` | 8,592 | 8,918 | 13,770 | Integration admin | Move to reference → external chat clients |
| Assistant | `docs/assistant.md` | 6,476 | 6,725 | 9,070 | Developer | Move to reference → Assistant tasks |
| Dictation | `docs/dictation.md` | 1,564 | 1,686 | 2,567 | Voice user | Merge → Run and steer |
| Insights | `docs/insights.md` | 1,251 | 1,324 | 1,433 | Budget owner | Move to reference → usage and limits |
| Local gateway | `docs/local-gateway.md` | 29,385 | 30,510 | 45,317 | Client author | Move to reference → dashboard API |
| Security | `docs/security.md` | 13,461 | 13,854 | 20,901 | Team evaluating access | Keep and cut → Who can see my work? |
| Troubleshooting | `docs/failure-handling.md` | 13,342 | 13,998 | 43,106 | Blocked developer | Keep and cut → common errors |
| Privacy policy | `docs/privacy.md` | 6,162 | 6,280 | 15,554 | Data owner | Move to reference → full policy |
| FAQ | site `src/app/(docs)/faq/page.tsx` + `src/lib/faq.ts` | 2,754 | — | — | Evaluator | Keep and cut → short answers at `/faq` (800 words, outside the guide sequence) |
| Compare | site `src/app/(docs)/compare/page.tsx` + `src/lib/compare.ts` | 708 | — | — | Evaluator | Move to reference → keep `/compare` off the learning path |
| Contributing | `CONTRIBUTING.md` | 5,791 | 6,038 | 6,895 | Contributor | Drop from the site → GitHub |
| Testing | `engineering/testing.md` | 8,078 | 8,621 | 20,680 | Contributor | Drop from the site → engineering index |
| Adapters | `engineering/adapters.md` | 1,814 | 1,928 | 1,935 | Adapter author | Drop from the site → engineering index |
| Dashboard SPA | `engineering/dashboard-frontend.md` | 90,193 | 91,311 | 132,278 | Dashboard contributor | Drop from the site → engineering index |
| Styles | `engineering/styles.md` | 8,673 | 9,187 | 11,427 | Designer | Drop from the site → engineering index |
| Open source notices | `docs/notices.md` | 1,457 | 1,579 | 2,229 | License reviewer | Move to reference → full notices |

The other five files in `docs/` have no guide route in this catalog. They are `README.md`, `edge-retire.md`, `knowledge.md`, `linear.md` and `machines.md`. Keep them in the product index. A repository file appearing there should never automatically add a site page.

## Where to write

| Folder | Links | Site fetch | Product help | What agents have to learn |
| --- | --- | --- | --- | --- |
| **`guides/`** | Preserve GitHub paths and site URLs. Add cross-links. | Map slugs to files in two roots. | Current manuals stay embedded. New guides are online. | Write here only when the reader’s steps change. |
| `docs/guides/` | Same site URLs. Relative links gain a level. | Resolve nested paths. | Top-level embed skips the new files. The recursive index audit needs updating. | Easy to mistake a guide for another reference page. |
| `handbook/` | Same cost as `guides/`. | Same mapping. | Same online boundary. | Name suggests team policy and invites internal notes. |
| `docs/` with manuals moved to `reference/` | Breaks existing GitHub paths and installer links unless migrated. | Most short slugs still resolve. Remap manuals. | Rework embedding, topic lookup and CLI help together. | Reverse the current rule in every contributor entry point. |

**Pick `guides/`.** It tells an author what to write and leaves the existing contracts intact. Put a short **Start here** link in `docs/README.md` and `docs/quickstart.md` when the set is available. The installer already points at the latter.

- `docs/` keeps detailed product instructions, the policy, notices and agent setup. `docs/embed.go:6` embeds `*.md`. `cmd/aether/main.go:141` reads `agents.md` for `cloudfield help agents`. `internal/assistant/tools/tools.go:1215,1244` reads and lists those topics. Keep that offline access.
- `engineering/` keeps design records, contributor procedures and implementation notes. Send contributors to its index. Keep a command matrix or an error catalog in one manual and link to it from the task.

## How the guides stay short

**Ownership.** Anyone can propose a change. A human docs maintainer checks the task on the default release and approves the words and budget. The feature author owns accuracy. Have a developer new to Cloudfield follow changed setup steps without coaching. Write down the first place they hesitate and fix that step.

**One proposed rule for both `AGENTS.md` and `CLAUDE.md`**

> Update the matching manual in `docs/` with the feature. Edit `guides/` only when a person’s task on the default release changes. Show one way through, the expected result and a way back if it fails. Replace stale steps within budget. Link to details. Put implementation notes in `engineering/`. Leave nightly instructions out of guides. Get a human docs maintainer’s review.

**CI enforcement.** Extend `scripts/public-audit.sh`, already called by `make public-audit` and the CI audit job. Keep the existing reader index check. Add a small, checked-in guide catalog with file, slug, order, word cap and tested release. Use it for the site too.

1. Reject missing or unlisted pages, duplicate slugs, broken local links, and a guide over its limit. Count all whitespace-separated tokens in the Markdown, including headings, tables and code. Report path, count, limit and excess. Cap increases need an explanation in review.
2. Reject file-and-line citations such as `main.go:42`, `path.tsx:8:3` and `#L12-L19`. Fail on internal terms such as `harness`, `adapter`, `tool snapshot`, `wake delivery`, `cloudfield-internal` and ticket IDs. Check visible text including inline code. Ignore link destinations for vocabulary so a link to `harnesses.md` passes. Print the offending line.
3. At each default release, recheck commands and button labels against the tag. Run the first-use walkthrough before updating the catalog version. Keep nightly notes with developer reference material for people iterating quickly.

For security reports, tell readers to email **both** [hugo@cloudfield.ai](mailto:hugo@cloudfield.ai) and [team@cloudfield.ai](mailto:team@cloudfield.ai) privately. Hosted pricing is unpublished. Don’t quote a price.

## Why the diagrams show code

**Fix the website renderer.** Keep the Markdown fences. I compared the [Networking page](https://cloudfield.ai/docs/networking) with [the matching source, lines 12–20](https://github.com/3xDevOps/cloudfield/blob/v0.10.0/docs/networking.md#L12-L20). The diagram starts with `flowchart LR`. Its decoded text in live HTML matches the fence exactly. The entire Markdown file matches the site’s saved Networking entry. Today’s `docs/networking.md:8–16` has revised labels and the same fence.

Reproduce with a text search in the page source for `language-mermaid`. The result is `<pre …><code class="language-mermaid">flowchart LR`. Follow that string through the website at `9e2e6956`.

| Step | File and lines | What happens |
| --- | --- | --- |
| Snapshot | `scripts/fetch-docs.ts:137–154`, `src/data/docs.json:16` | Saves Markdown and images. Keeps the fence intact. |
| Render | `src/lib/docs.ts:129–136` | The code renderer uses the language only for a CSS class. Every fence gets escaped text inside the same CODE box. |
| Display | `src/app/(docs)/docs/[slug]/page.tsx:63–70`, `src/www/docs/code-copies.tsx:56–75` | The page inserts that HTML. The client adds copy buttons. No step draws the graph. |

**Website owner’s fix.** During snapshot generation, collect Mermaid code tokens with the existing Marked lexer. Render each unique graph with a pinned [Mermaid CLI](https://github.com/mermaid-js/mermaid-cli) to a local, content-hashed SVG. Store its path with the guide. Handle `mermaid` before the generic code return. Emit a responsive image with useful alt text and an adjacent plain-language explanation. Keep ordinary code and Copy unchanged. Reuse the last complete snapshot on a failed refresh and report the slug and parser error. Block publication of a new set with missing diagrams.

Use all eight saved examples as fixtures, including pages leaving navigation. They occur in Install, Networking, Edge, Environments, Terminals, Connectors, Security and Contributing. Use the Networking graph in the new access guide to explain who can see a connection. Check that guide in dark mode at phone and desktop widths with JavaScript off. Expect a readable graph, no raw flowchart or Copy bar, no page overflow and working copy controls on ordinary commands with JavaScript on.

## Three pull requests after approval

| PR and owner | Estimated size | What ships and how to check it |
| --- | --- | --- |
| 1 · Cloudfield docs maintainer | 5 guides, up to 2,230 words, plus catalog, instructions and audit | Overview, Quickstart, Join, Review and Troubleshooting. Link only shipped pages. Exercise the budget and language failures. Time the two routes below. |
| 2 · Cloudfield guide authors | 9 guides, up to 4,250 words, plus index links | Complete the set. Verify each task on the default install. Check the reference links and confirm that CLI agent help and Assistant topics still open. Give the site owner the approved source commit. |
| 3 · Website owner | 14 guide entries, 31 old guide routes to check, 8 diagram fixtures, one snapshot refresh | Switch the landing page, navigation, links and renderer together. Check search, redirects, HTML and mobile layout before publishing. Revert this site change with its snapshot to roll back. |

**Acceptance for the ten-minute claim.** Start a new developer at the landing page with the listed prerequisites and no Cloudfield installation. Stop when they can show the one changed file and explain whether the link is right. Include sign-ins and cold downloads. Record waiting time separately. Repeat with an invitation and an existing workspace. If the fresh-server route exceeds ten minutes, shorten it and retest. Keep the time off the site until demonstrated.

**Website handoff**

- Refresh explicitly with `bun scripts/fetch-docs.ts`. At the inspected revision, `package.json:6–7` builds from the saved snapshot. The refresh is a separate command (`README.md:85–87`). Pin one approved Cloudfield commit for guides, links and media. Record it with the default release. Refuse a mixed or stale launch snapshot.
- Replace the filename assumption in `src/lib/doc-catalog.ts:279–291` and `src/lib/docs.ts:43–58` with catalog paths. Render `guides/README.md` at `/docs`. Update the hard-coded starts in `src/app/(docs)/docs/page.tsx:22–26` and the Help insertion that depends on Contributing in `src/www/docs/nav.ts:31–37`. Rebuild the pager, search index, sitemap and machine-readable lists from the new order.
- Retain matching URLs. Redirect merged pages to the named guide in the audit. Link reference entries to the full manuals on GitHub. Redirect dropped pages to their current repository files. Preserve old heading IDs or map fragments in the browser before redirecting. Verify bookmarks such as `/docs/quickstart#6-launch-a-session`. Keep the policy and notices at their current addresses. Leave FAQ and Compare in site navigation outside the guide sequence.

## Evidence and limits

I fetched and counted all 34 live page bodies, the 31 saved Markdown entries and their current sources. Cloudfield was at [4ab700362](https://github.com/3xDevOps/cloudfield/tree/4ab700362c226ca033085e8f48b85c740b33a6d4). The mounted website checkout was older (`021feccb`), so I read website HEAD `9e2e6956` through GitHub without changing that checkout. The production deployment commit is unconfirmed.

I checked the [installer](https://github.com/3xDevOps/cloudfield/blob/4ab700362c226ca033085e8f48b85c740b33a6d4/scripts/install.sh), the [default release and assets](https://github.com/3xDevOps/cloudfield/releases/tag/v0.10.0) and the tagged source at `42a011b632`. Checks covered server setup and status, the systemd unit, browser launch, onboarding, Codex login and line review. The sample is 645 words by the proposed count.

I did not install software, run a build or test suite, sign in, time a developer, render SVGs or verify a browser layout. Those checks belong to the proposed build. This report changes no guides or site code.
