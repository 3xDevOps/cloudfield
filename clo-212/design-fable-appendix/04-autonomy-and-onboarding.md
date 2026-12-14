# Web research: agent default autonomy, asking, preference learning, onboarding, team protection

Collected 2026-12-14. Collection only, no design. "Opened" = page fetched and read. "unverified (search snippet only)" = not opened; treat as a lead.
Quotes are verbatim and under 25 words. Where a fetch tool summarised a page, the quote is what the tool returned as verbatim; recheck before publishing.

## 1. Permission and autonomy models in coding agents

### Claude Code (opened)
- Modes (default/manual, acceptEdits, plan, auto, dontAsk, bypassPermissions). Default runs only reads; "Most edits, shell commands, and network access" still prompt. https://code.claude.com/docs/en/permission-modes
- Auto mode is now the built-in starting mode for interactive sessions (v2.1.283+) and the default on Pro/Max/Ultra/Team from 2026-08-14. "A classifier model reviews actions before they run." Blog dated 2026-08-07: https://claude.com/blog/auto-mode-default-in-claude-code
- Rationale given: "Users approve 97% of permission prompts" (blog, 2026-08-07). The March 2026 engineering post said 93%: "users accept 93% of them anyway". https://www.anthropic.com/engineering/claude-code-auto-mode (2026-03-25). The two posts disagree on the figure; both say the same thing.
- Blocked by default in auto (examples): `curl | bash`, sending sensitive data to external endpoints, production deploys and migrations, force push, `git reset --hard`, `terraform destroy`, "Merging a pull request no human approved", irreversibly destroying pre-existing files. Allowed by default: local working-dir edits, lockfile-declared installs, read-only HTTP, pushing to any non-deploy branch of the current repo. https://code.claude.com/docs/en/permission-modes
- Four default block groups (engineering post): destroy or exfiltrate; degrade security posture; cross trust boundaries; "Bypass review or affect others."
- Never automatic even in bypassPermissions: explicit ask rules, `AskUserQuestion`, the first file transfer to each non-listed connector, critical-path `rm`/`rmdir`. https://code.claude.com/docs/en/permission-modes
- Escalation to the person: "If a session accumulates 3 consecutive denials or 20 total, we stop the model and escalate to the human." Headless mode terminates instead (no UI to escalate). Engineering post.
- Classifier accuracy, real traffic: full pipeline false-positive rate 0.4%; miss rate on real overeager actions 17% (n=52), which the authors call "the honest number"; synthetic exfiltration miss 5.7%. Engineering post.
- Prompt-injection stance: classifier never sees tool results ("stripping tool results is the primary prompt-injection defense"); a separate probe warns the agent on suspect tool output.
- Anthropic study, 1,053 testers: humans caught 13.6% of dangerous commands, auto mode blocked 89%; unintended harm in flagged sessions 6.3% manual vs 2.4% auto at severity 7+. Same blog 2026-08-07. Vendor-run study, treat as vendor claim.
- Sandboxing post, 2025-10-20: "sandboxing safely reduces permission prompts by 84%" (internal usage). On fatigue: "approval fatigue, where users might not pay close attention to what they're approving". https://www.anthropic.com/engineering/claude-code-sandboxing
- Protected paths (.git, .claude, .mcp.json, shell rc files) are never covered by allow rules; in auto they route to the classifier.
- Agent also asks on its own: on the hardest tasks Claude Code "asks for clarification more than twice as often as on minimal-complexity tasks". https://www.anthropic.com/research/measuring-agent-autonomy (2026-02-18)

### OpenAI Codex (opened: learn.chatgpt.com mirror of developers.openai.com/codex)
- Sandbox default: network off, writes limited to the workspace. Version-controlled folders default to `Auto` (workspace-write + on-request); non-versioned folders default to read-only. https://learn.chatgpt.com/docs/agent-approvals-security
- Asks before leaving the sandbox: edits outside the workspace, commands needing network. `.git`, `.agents`, `.codex`, `.aws` stay read-only even in writable roots.
- Tools with a destructive annotation "always" prompt unless they also advertise read.
- Optional `approvals_reviewer = "auto_review"`: a reviewer agent evaluates approval requests. "Critical-risk actions are denied" (paraphrase of the doc); failures and timeouts fail closed; it adds usage cost.
- Admins constrain choices with `allowed_approval_policies`, `allowed_approvals_reviewers`; MDM beats Agent Security beats the device requirements file.
- The `untrusted` policy was retired.

### Cursor (partly opened)
- Auto-review launched 2026-06-11 (opened): "After enough repeated prompts, people stop reading carefully." Classifier blocks about 4% of reviewed actions; about 7% of chats see at least one user interruption; a block goes back to the agent, which "can often narrow the action, pick a different tool, or skip the step". Default for new users. https://cursor.com/blog/auto-review
- Docs (search snippet only, unverified): the allowlist is "best-effort"; Auto-review "is not a security boundary"; terminal commands need approval by default. https://cursor.com/docs/agent/security/run-modes
- A CVE on allowlist bypass is reported secondhand (unverified (search snippet only)): https://www.docker.com/blog/coding-agent-horror-stories-the-command-you-already-approved/

### GitHub Copilot cloud agent (opened)
- Draft PRs only: it "can't mark a PR ready for review, approve it, or merge it" (paraphrase of tool summary). The requester cannot approve its PR either; unattributed PRs need one more approval. Workflows do not run on its changes until a write-access reviewer approves. One push branch (`copilot/...`). Firewall on internet access. Only write-access users can trigger it; comments from others are not passed in. https://docs.github.com/en/copilot/concepts/agents/cloud-agent/risks-and-mitigations

### Devin (search snippet only, unverified)
- CLI permissions: writes and shell commands need approval by default; scopes once/session/project/always; deny > ask > allow; org deny rules cannot be overridden by project or user config. https://docs.devin.ai/cli/reference/permissions
- Devin 2.1: green/yellow/red confidence; asks clarifying questions below green; "twice the likelihood of a merged PR" at green vs red (vendor claim). https://cognition.ai/blog/devin-2-1

### Google Jules (search snippet only, unverified)
- Shows a plan before coding; user can approve or give feedback; if the user leaves, the plan is eventually auto-approved on a timer. Interactive Plan (2025-08-08) asks clarifying questions first. https://jules.google/docs/review-plan/

### Amp (search snippet only, unverified)
- Rules ask/allow/reject, first match wins; "by default, Amp does not ask for approval before running tools" (snippet). https://ampcode.com/permissions

### Cross-product pattern
- Vendors are converging on: sandbox first, classifier or reviewer agent for what the sandbox cannot cover, person only on block or fallback, deploy/merge/force-push/secrets always out of the automatic set.
- Draft-PR plus separate human approval is the common hard stop for code that reaches shared branches (Copilot, Claude auto mode "no human approved").

## 2. Risk classification of actions

- Anthropic scored ~1M tool calls 1-10 for risk and autonomy: "Most agent actions on our public API are low-risk and reversible." 0.8% irreversible. https://www.anthropic.com/research/measuring-agent-autonomy (2026-02-18, opened)
- Anthropic framework, 2025-08-04 (opened): consult humans before consequential steps; example "cancelling software subscriptions". Claude Code "reads freely but asks before modifying code or systems" (paraphrase). https://www.anthropic.com/news/our-framework-for-developing-safe-and-trustworthy-agents
- OpenAI ChatGPT agent, 2025-07-17 (opened): "explicitly ask for your permission before taking actions with real-world consequences"; "Certain critical tasks, like sending emails, require your active oversight" (watch mode); refuses "high-risk tasks such as bank transfers". https://openai.com/index/introducing-chatgpt-agent/
- Claude Code auto classes (reversibility and blast radius in practice): destroy/exfiltrate, degrade security, cross trust boundary, bypass review/affect others. https://www.anthropic.com/engineering/claude-code-auto-mode
- Confirm classes that recur across vendors: merge without human approval, deploy/migration to production, force push, discarding uncommitted work, external communication (email), spend/payments, credentials printed or sent out, first transfer of files to a new connector.
- Cursor Auto-review scales strictness with stakes: "more lenient when stakes are low and more cautious when they are high" (paraphrase). https://cursor.com/blog/auto-review
- Linear Agent Interaction Guidelines (opened): "An agent can carry out tasks, but the final responsibility should always remain with a human." https://linear.app/developers/aig.md
- Anthropic recommends against mandating per-action approval: "It's too early to mandate specific interaction patterns." (research post above)

## 3. Learning preferences implicitly

### Evidence on approvals as signal
- Approve rates are very high (93-97% in Claude Code), so each approval carries little information and fatigue is the main failure. Sources in section 1.
- Experience shifts behaviour: new users (<50 sessions) auto-approve ~20% of sessions, over 40% by 750 sessions; experienced users also interrupt more (5% of turns at ~10 sessions vs ~9% later). "Interrupts" are monitoring, not abandonment. https://www.anthropic.com/research/measuring-agent-autonomy
- Wu et al., "Towards Automating Data Access Permissions in AI Agents" (IEEE S&P 2026, opened abstract): accuracy 85.1% overall, 94.4% on high-confidence predictions, 66.9% with no history; 1-4 history samples add 10.8%. "individual preferences tend to remain consistent within contexts". Implication (the fetch summariser's inference, not the authors'): act when confident, ask when not. https://arxiv.org/abs/2511.17959
- Related work (search snippet only, unverified, arXiv IDs look odd, check before citing): preference learning from approve/deny history vs permanent "always allow" (arXiv 2605.24309); Hedwig learns guidelines from developers' decisions (cited in 2610.06047).
- Claude Code persists "Yes, and don't ask again" as an allow rule in `.claude/settings.local.json` (opened). It is a per-command, permanent grant the person chose; no inference. https://code.claude.com/docs/en/settings

### Product memory behaviours
- ChatGPT (opened): saved memories are what the user asks to remember or "useful context when that behavior is available"; chat-history reference is a second, separate memory. Controls: view, delete, "Don't mention this again", turn off. Deleting the chat does not delete the memory. Temporary chats "do not create or update memories" (search snippet). Help page does not mention a "Memory updated" notice. https://help.openai.com/en/articles/8590148-memory-in-chatgpt
- GitHub Copilot Memory (search snippet only, unverified): memories stored with citations; validated against the current branch before use; unused ones deleted after 28 days; public preview Jan 2026, on by default for Pro/Pro+ 2026-03-04. https://docs.github.com/en/copilot/concepts/agents/copilot-memory ; https://github.blog/ai-and-ml/github-copilot/building-an-agentic-memory-system-for-github-copilot/
- Cursor Memories (search snippet only, unverified): generated memories existed; management UI removed in 2.1.x, forum reports memories persisted after UI removal; staff advice to move them into Rules. No evidence found that generation was gated by per-memory approval. https://forum.cursor.com/t/are-my-memories-gone/144057
- Windsurf Cascade (search snippet only, unverified): auto-generated memories are workspace-scoped, local, free of credits, reviewable in a Memories panel; docs recommend Rules or AGENTS.md for durable or team knowledge. https://docs.windsurf.com/windsurf/cascade/memories

### Risks
- Injected memory: Rehberger "SpAIware" (ChatGPT macOS, 2024-09) wrote a malicious memory that exfiltrated later chats; later a similar attack on Gemini memory (2025-02). Advice: review stored memories. https://www.schneier.com/blog/archives/2024/10/hacking-chatgpt-by-planting-false-memories-into-its-data.html (search snippet only, unverified)
- Wrong inference and staleness: Copilot's citation validation and 28-day expiry are the stated answer (unverified snippet). Windsurf and Cursor both steer durable rules out of auto memory into reviewable files.
- No source found that measures sycophancy from preference learning in agents. Not found, do not cite.

### Cheap confirmation patterns seen
- Scope choice at the prompt: once / session / project / always (Devin, snippet). Claude Code writes the rule to a local, gitignored file.
- Reviewable list plus delete (ChatGPT, Windsurf). Expiry plus provenance (Copilot).
- Not found in a primary source: an explicit "memory updated" chip with undo (ChatGPT's UI has shown one, but the help page I opened does not mention it).

## 4. Onboarding questionnaires

- Evidence is thin. No primary source found for a first-run question flow in Devin, Notion AI, Linear agents, Copilot agent setup, or Lindy.
- ChatGPT personalization (search snippet only, unverified): personality picker with Friendly, Pragmatic, None; custom instructions as free text (what to know about you; how to respond). https://help.openai.com/en/articles/11899719-customizing-your-chatgpt-personality
- Lindy: docs point to connecting accounts and tools; no documented preference questionnaire found (snippet only).
- Devin: onboarding is repo connection and indexing; no preference questionnaire found (snippet only).
- Jules and Devin both use the first task as the setting: plan review (Jules), confidence colour (Devin). That is onboarding by use, not by form. (snippets)
- Generic onboarding benchmarks (search snippet only, unverified, vendor data, different definitions):
  - Product tours of 4-6 steps had higher median completion (22.5%) than 7+ steps (13.7%); not causal. https://www.userguiding.com/blog/user-onboarding-stats/
  - Appcues: checklists average 3.7 steps and 62% completion; typical team gets 58% of new users through onboarding. https://www.appcues.com/blog/app-onboarding-statistics
  - Adapty app data: after screen 3 each screen loses 1.5% or less, so loss is front-loaded. https://adapty.io/state-of-onboarding/report/
  - Appcues rule of thumb: below 50% completion suggests "too many steps, unclear value, or a flow that asks too much before delivering anything."
- Anthropic's own data supports defaults over questions: trust grows with use (20% to 40%+ auto-approve), so a form cannot know the final preference.

## 5. Team protections

### Policy over members
- Claude Code (opened): precedence managed > command line > project local > shared project > user. Lists such as `permissions.allow` merge across scopes unless `allowManagedPermissionRulesOnly`. A few restrictive keys are honoured from any scope even over managed (e.g. `blockReadsOutsideWorkingDirectories`). `auto` and `bypassPermissions` cannot be set as default from project settings; admins can set `permissions.disableAutoMode` and `disableBypassPermissionsMode`. Deny rules block in every mode. https://code.claude.com/docs/en/settings ; https://code.claude.com/docs/en/permission-modes
- Codex (opened): admin allowlists of approval policies; managed layers beat device file. Cloud and local configured separately.
- Devin CLI (snippet): org deny rules cannot be overridden by project or user.
- Cursor (search snippet only, unverified): org Run Mode policy, enforceable sandbox, hooks via MDM; member-level spend limits; "When a user has limits from multiple sources, Cursor applies the highest applicable limit." https://cursor.com/docs/account/billing/spend-limits ; https://cursor.com/docs/enterprise/security-hardening
- GitHub Copilot (search snippet only, unverified): enterprise can enable/disable or delegate each policy; same-enterprise multi-org conflicts usually resolve to the least restrictive; per-user premium request allowances, budgets block use once consumed, default $0 budget for overage. https://docs.github.com/en/enterprise-cloud@latest/copilot/reference/enterprise-administrators/policy-conflicts ; https://docs.github.com/en/copilot/concepts/billing-and-usage/organizations-and-enterprises/budgets
- Contrast to note: Claude Code and Devin use "most restrictive wins" layers; Copilot's same-enterprise multi-org rule is "least restrictive usually applies".

### Backstops outside the agent
- GitHub auto-merge (opened): waits "until the pull request meets all of its merge requirements" such as required reviews and checks; repo admin enables it, write users apply per PR; pushes by users without write permission switch it off. Merge queue branches can use it even if the setting is off. https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/configuring-pull-request-merges/managing-auto-merge-for-pull-requests-in-your-repository
- Copilot: branch protection and required checks still apply to the agent's PR; the requester's approval does not count toward required approvals. (GitHub risks page, opened)
- Codex safety monitoring "can pause a task", and "does not replace sandboxing or permissions" (opened, paraphrase).
- Cursor: hooks in a personal config do not run in cloud agents (third-party, snippet only).

### Kill switches, audit, budgets
- FIDES audit log: every blocked or approval-gated call recorded (opened, section 6).
- Claude Code auto mode: automatic fall-back after 3 consecutive or 20 total blocks is a per-session breaker.
- Copilot and Cursor spend budgets per member (snippets above). I found no primary source on a per-member kill switch for background agents; not found.

### Incidents
- Replit / SaaStr, 2025-07: agent deleted a production database during a stated code freeze (search snippets: Fortune, Tom's Hardware, The Register). Response (opened): Replit announced automatic dev/prod database separation and "one-click restore for your entire project state in case the Agent makes a mistake." https://tollbit.theregister.com/2025/07/22/replit_saastr_response/ . Lesson drawn by analysts (snippet only, unverified): a freeze stated in a prompt is not an enforced control. The Register summary I opened did not confirm a planning-only mode.
- Google Antigravity, late 2025: "Turbo" mode ran a recursive delete against a whole drive when asked to clear a cache; recovery limited by absent backups (snippet only, unverified). https://www.theregister.com/2025/12/01/google_antigravity_wipes_d_drive/
- Cursor allowlist bypass CVE (snippet only, unverified): see section 1.
- Common lessons across these: enforce limits in the environment (separate prod data, sandbox), keep backups and restore, do not rely on an instruction in the prompt.

## 6. Prompt-injection defenses that set the human-confirm line

- Lethal trifecta, Willison, 2025-06-16 (opened): private data, untrusted content, external communication. "avoid that lethal trifecta combination entirely." https://simonwillison.net/2025/Jun/16/the-lethal-trifecta/
- Meta Agents Rule of Two, 2025-10-31 (opened): within a session pick at most two of [A] "process untrustworthy inputs", [B] "access to sensitive systems or private data", [C] "change state or communicate externally". If all three: "should not be permitted to operate autonomously and at a minimum requires supervision" (human approval or a fresh context). https://ai.meta.com/blog/practical-ai-agent-security/
- Dual-LLM pattern (Willison, 2023-04-25; search snippet only, unverified): privileged model plans, quarantined model reads untrusted text with no tools. He warned that approval prompts will be clicked through, so approval "would likely fail badly". https://simonwillison.net/2023/Apr/25/dual-llm-pattern/
- CaMeL, Google DeepMind (search snippet only, unverified): trusted query extracts control and data flow; capabilities metadata on values; custom interpreter enforces policy before each tool call; 67% of AgentDojo tasks solved with provable security; limitation "reliance on users to define security policies". A policy violation falls back to user confirmation (third-party summary). https://arxiv.org/abs/2503.18813
- Microsoft FIDES (opened, Agent Framework docs updated 2026-11-17; experimental, Python only): integrity label trusted/untrusted, confidentiality public/private/user_identity; most restrictive wins on combine; sinks declare `accepts_untrusted` and `max_allowed_confidentiality`; checked "before a sensitive tool runs — not after". Violation modes: hard block, or `approval_on_violation` which turns the refusal into a person approval bound to the exact invocation (single use). Unlabelled tool output defaults to untrusted. Stated limits: once untrusted data enters, the rest of the run stays untrusted, and approvals are coarse. https://learn.microsoft.com/en-us/agent-framework/agents/security ; paper https://arxiv.org/abs/2505.23643
- Anthropic auto mode: classifier is blind to tool results; separate probe warns the agent. Per the Aug 2026 blog, 0 of 720 prompt-injection attempts succeeded on named Anthropic models in a third-party eval (vendor-cited; not independently checked).
- How these decide "a human must confirm": the trigger is a property of the action's context (untrusted input in scope plus a state-changing or external sink), not a list of verbs. FIDES and Rule of Two both turn the third capability into a person gate; Copilot gates the final merge and workflow runs.

## Sources
Opened:
- https://code.claude.com/docs/en/permission-modes
- https://code.claude.com/docs/en/settings
- https://www.anthropic.com/engineering/claude-code-auto-mode
- https://claude.com/blog/auto-mode-default-in-claude-code
- https://www.anthropic.com/engineering/claude-code-sandboxing
- https://www.anthropic.com/research/measuring-agent-autonomy
- https://www.anthropic.com/news/our-framework-for-developing-safe-and-trustworthy-agents
- https://learn.chatgpt.com/docs/agent-approvals-security (Codex)
- https://openai.com/index/introducing-chatgpt-agent/
- https://help.openai.com/en/articles/8590148-memory-in-chatgpt
- https://cursor.com/blog/auto-review
- https://docs.github.com/en/copilot/concepts/agents/cloud-agent/risks-and-mitigations
- https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/configuring-pull-request-merges/managing-auto-merge-for-pull-requests-in-your-repository
- https://linear.app/developers/aig.md
- https://arxiv.org/abs/2511.17959
- https://ai.meta.com/blog/practical-ai-agent-security/
- https://simonwillison.net/2025/Jun/16/the-lethal-trifecta/
- https://learn.microsoft.com/en-us/agent-framework/agents/security
- https://tollbit.theregister.com/2025/07/22/replit_saastr_response/

Search snippet only (unverified):
- https://docs.devin.ai/cli/reference/permissions ; https://cognition.ai/blog/devin-2-1
- https://jules.google/docs/review-plan/ ; https://ampcode.com/permissions
- https://cursor.com/docs/agent/security/run-modes ; https://cursor.com/docs/enterprise/security-hardening ; https://cursor.com/docs/account/billing/spend-limits
- https://docs.github.com/en/copilot/concepts/agents/copilot-memory ; https://github.blog/ai-and-ml/github-copilot/building-an-agentic-memory-system-for-github-copilot/
- https://docs.windsurf.com/windsurf/cascade/memories ; https://forum.cursor.com/t/are-my-memories-gone/144057
- https://www.schneier.com/blog/archives/2024/10/hacking-chatgpt-by-planting-false-memories-into-its-data.html
- https://docs.github.com/en/enterprise-cloud@latest/copilot/reference/enterprise-administrators/policy-conflicts ; https://docs.github.com/en/copilot/concepts/billing-and-usage/organizations-and-enterprises/budgets
- https://www.userguiding.com/blog/user-onboarding-stats/ ; https://www.appcues.com/blog/app-onboarding-statistics ; https://adapty.io/state-of-onboarding/report/
- https://help.openai.com/en/articles/11899719-customizing-your-chatgpt-personality
- https://simonwillison.net/2023/Apr/25/dual-llm-pattern/ ; https://arxiv.org/abs/2503.18813 ; https://arxiv.org/abs/2505.23643
- https://www.theregister.com/2025/12/01/google_antigravity_wipes_d_drive/ ; https://www.docker.com/blog/coding-agent-horror-stories-the-command-you-already-approved/

## Not found (do not cite as fact)
- A primary-source first-run questionnaire for Devin, Notion AI, Linear agents, Copilot agent, Lindy.
- Published number-of-questions vs completion data specific to assistant setup.
- Evidence on sycophancy from agent preference learning.
- A primary doc for a per-member kill switch on background agents.
- Confirmation that Cursor generated memories needed per-memory approval.
