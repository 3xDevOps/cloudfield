# Web research: assistant-to-assistant (Topic A) and app-rendered requests (Topic B)

Collected 2026-12-14. "Opened" = page fetched and read. "Unverified (search snippet only)" = not opened.
Quotes are under 25 words. Nothing here is design advice beyond the "Relevance" notes.

---------------------------------------------------------------------------
# TOPIC A - assistants talking to each other in the background
---------------------------------------------------------------------------

## A1. Protocols and products

### Google A2A (opened)
- URL: https://a2a-protocol.org/latest/topics/life-of-a-task/ (no publication date; 2026 copyright)
- Task states: interrupted `input-required` and `auth-required`; terminal `completed`, `canceled`, `rejected`, `failed`. Page calls its list examples ("such as").
- Quote: "Once a task reaches a terminal state (completed, canceled, rejected, or failed), it cannot restart."
  A follow-up is a new task in the same `contextId`.
- Relevance: a responder that cannot answer maps to `input-required` / `rejected`, not an invented answer.
- URL: https://a2a-protocol.org/latest/topics/enterprise-ready/ (opened)
  - Identity is at the HTTP layer, not in message payloads. Server checks credentials on every request (401 / 403).
  - Authorization can be scoped per skill; least privilege.
  - Agent card `security` field lists supported schemes.
  - Audit: log task IDs, session IDs, correlation IDs, trace context; log task creation, critical state changes, actions on sensitive data.
- Agent card details (extended card for authenticated callers, JWS-signed cards): unverified (search snippet only), https://docs.cloud.google.com/gemini/enterprise/docs/reference/rpc/a2a.v1

### Microsoft Copilot Studio (search snippet only)
- A2A support announced 2025-05-07 for Azure AI Foundry and Copilot Studio: https://www.microsoft.com/en-us/microsoft-cloud/blog/2025/05/07/empowering-multi-agent-apps-with-the-open-agent2agent-a2a-protocol/ - unverified (search snippet only).
- Docs: https://learn.microsoft.com/en-us/microsoft-copilot-studio/add-agent-agent-to-agent - unverified (search snippet only). These are agent-to-agent calls by one owner's agents, not "ask a colleague's agent".

### MCP sampling (opened)
- URL: https://modelcontextprotocol.io/specification/2025-11-25/client/sampling
- Quote: "there SHOULD always be a human in the loop with the ability to deny sampling requests."
- Security list: both sides SHOULD "implement iteration limits for tool loops"; clients SHOULD rate-limit. The spec text says the server may cap loop iterations and pass `toolChoice: none` on the last one.

### MCP elicitation (opened; draft spec, URL mode added in 2025-11-25)
- URL: https://modelcontextprotocol.io/specification/draft/client/elicitation
- Server-initiated structured question to the user. Response actions: `accept`, `decline`, `cancel`. Server must handle all three.
- Servers MUST bind elicitation requests to client and user identity; must not trust client-provided user identity.
- Relevance for Topic A: an asker's question to a teammate is not elicitation (elicitation targets the connected user); it is closer to an A2A task.

### Digital-twin / delegate products
- Viven (opened, company claims via press): https://techcrunch.com/2025/10/15/eightfold-co-founders-raise-35m-for-viven-an-ai-digital-twin-startup-for-querying-unavailable-coworkers (2025-10-15)
  - Colleagues query an AI twin of an unavailable employee. Privacy approach called "pairwise context and privacy": models decide what can be shared, and with whom.
  - Owner can view the query history of their own twin; article presents this as a deterrent to inappropriate questions.
  - Models are said to recognise personal context and keep it private. No independent verification reported.
  - What it discloses to the asker (provenance, refusal wording) is not stated in the article.
- Viven technical meaning of "pairwise context": unverified (search snippet only). Secondary coverage: https://diginomica.com/could-employee-digital-twins-streamline-collaboration-viven-co-founder-ashutosh-garg-thinks-so
- Delphi, Read AI, Glean, Google "ask a teammate's agent": not found / not researched. Unverified. Do not cite.
- IBM ACP / AGNTCY: not opened. Unverified.

## A2. Failure modes

### Multi-agent failure taxonomy (opened)
- https://arxiv.org/abs/2503.13657 (MAST, submitted 2025-03-17, v3 2025-10-26)
- Quote: "identifies 14 unique modes, clustered into 3 categories": system design issues, inter-agent misalignment, task verification. 1,600+ annotated traces, 7 frameworks.

### Loops and cost
- https://arxiv.org/abs/2607.01641 (opened; submitted 2026-07-02) "When Agents Do Not Stop": infinite agentic loops arise when a feedback path (model calls, tool calls, handoffs) has no effective bound. Harms: cost exhaustion, model DoS, context growth, repeated external side effects. 6,549 repos scanned; 68 confirmed loops in 47 projects.
- https://www.anthropic.com/engineering/multi-agent-research-system (opened; 2025-06-13)
  - Quote: "multi-agent systems use about 15× more tokens than chats."
  - Early versions spawned excessive subagents for simple queries; agents sent so many status updates they distracted one another; vague delegation caused duplicate work.
- "Thank-you loop" and a "$47,000 two-agent loop" story: unverified (search snippet only), secondary blogs, no primary post-mortem found. https://dev.to/gabrielanhaia/the-agent-that-spent-47k-on-itself-an-autonomous-loop-postmortem-3313

### Contagion between agents
- Prompt Infection (opened): https://arxiv.org/abs/2410.07283 (2024-10-09). Quote: "malicious prompts self-replicate across interconnected agents, behaving much like a computer virus." Proposed defence: LLM Tagging, combined with other safeguards.
- Morris II AI worm (opened): https://arxiv.org/abs/2403.02817 (2024-03-05). Self-replicating prompt through RAG-based GenAI email assistants; zero-click; extracted confidential data; proposed guardrail "Virtual Donkey".
- Agents of Chaos (abstract opened): https://arxiv.org/abs/2602.20021 (2026-02-23). 20 researchers, two weeks, agents with memory, email, Discord, shell. Reported: "unauthorized compliance with non-owners", identity spoofing, disclosure of sensitive information, cross-agent propagation of unsafe practices, and agents reporting completion while system state contradicted it. Case details not read.

### Cross-user leakage through a shared assistant
- Slack AI (search snippets only; PromptArmor page returned 403): https://promptarmor.substack.com/p/data-exfiltration-from-slack-ai-via ; coverage https://simonwillison.net/2024/Aug/20/data-exfiltration-from-slack-ai/ (2024-08-20) - unverified (search snippet only).
  Snippet summary: injected text in a public channel made Slack AI render a Markdown link carrying private-channel data in the query string; disclosed 2024-08-14; Slack first called it intended behaviour, then patched.
- EchoLeak, Microsoft 365 Copilot (opened): https://arxiv.org/abs/2509.10540 (2025-09-06), CVE-2025-32711. Quote: "EchoLeak achieved full privilege escalation across LLM trust boundaries without user interaction." One crafted email, zero-click. Paper's mitigations: prompt partitioning, input/output filtering, provenance-based access control, strict content security policy, least privilege.
- GitHub MCP "toxic agent flow" (opened): https://invariantlabs.ai/blog/mcp-github-vulnerability (2025-05-26). Malicious public issue made the owner's agent copy private-repo data into a public PR. Quote: "Importantly, this is not a flaw in the GitHub MCP server code itself". Proposed: least-privilege, one repository per session policy, runtime monitoring. Users who choose "Always Allow" reduce oversight.
- Notion agent finding: not researched.

## A3. Mitigations

- Hop / iteration limits: MCP sampling spec (above) says both parties SHOULD implement iteration limits. A2A terminal states (`rejected`, `failed`, `canceled`) give a protocol-level stop.
- Budgets enforced at runtime, not alerts: only secondary-blog support (unverified, search snippet only): https://dev.to/waxell/the-47000-agent-loop-why-token-budget-alerts-arent-budget-enforcement-389i
- Effort-scaling rules and detailed delegation briefs: Anthropic multi-agent post (above).
- Typed, bounded input instead of free text: MCP elicitation restricts form schemas to flat objects of string, number, boolean, enum; quote "Servers MUST NOT use form mode elicitation to request sensitive information". Servers must validate against the schema. Same idea applies to a question envelope between assistants (design inference, not a source claim).
- Capability-limited responder, provenance, partitioning: EchoLeak paper mitigations (above); AirGapAgent below.
- Separate decider from talker: AirGapAgent (search snippet only, abstract numbers): https://arxiv.org/abs/2405.05175 . A first model decides what data may be revealed for the task; a second conversational model talks to the third party using only that minimised data. Reported on a Gemini Ultra agent: single-query context-hijacking attack reduces protection from 94% to 45%; AirGapAgent keeps 97%. Unverified (search snippet only; I opened the wrong arXiv id first and did not reopen the right one).
- Contextual integrity for assistants (search snippet only): https://arxiv.org/abs/2408.02373 "Operationalizing Contextual Integrity in Privacy-Conscious Assistants" (2024-08-05, Google DeepMind / Research). Form-filling testbed; reports contextual-integrity reasoning beating alternatives. Unverified (search snippet only).
- Claude Code auto mode classifier (opened): https://www.anthropic.com/engineering/claude-code-auto-mode (2026-03-25). Classifier "sees only user messages and the agent's tool calls" (assistant prose and tool outputs stripped), i.e. untrusted text is kept out of the judge.
- Quote untrusted text: Prompt Infection LLM Tagging (above) is the nearest primary source; Invariant and EchoLeak show that without it the data read is treated as instructions.

## A4. Disclosure models (answering on someone's behalf)

- A2A: authorization per skill at the server, identity from HTTP credentials, not from message text (opened, above). Audit log of task creation and state changes.
- Viven: owner reads query history of their twin; sharing decided per asker-owner pair; personal context withheld (company claims, above).
- Read-only delegate: GitHub deployment review is the nearest checked pattern for "someone else decides" - reviewers approve or reject with optional comment; self-approval can be blocked: "you will not be able to approve a deployment from a workflow run you initiated" (https://docs.github.com/en/actions/managing-workflow-runs-and-deployments/managing-deployments/reviewing-deployments , opened). Not a disclosure model; shows separation of asker and approver.
- Purpose limitation / need to know: AirGapAgent and contextual-integrity papers (search snippet only) frame disclosure as task-scoped data minimisation.
- Provenance-based access control (EchoLeak paper): answer data carries its source and the asker's rights are checked per source, not per assistant.
- Gap: no primary source found that specifies what a refusal should say to the asker or what the owner's audit view must contain beyond Viven's query-history claim.

---------------------------------------------------------------------------
# TOPIC B - the app renders, the assistant requests
---------------------------------------------------------------------------

## B1. Protocols and products

### MCP elicitation (opened)
- https://modelcontextprotocol.io/specification/draft/client/elicitation
- Form mode: `requestedSchema` limited to flat objects; string (formats email, uri, date, date-time), number, boolean, single and multi-select enum with titles via `oneOf` / `anyOf`; defaults pre-populate. Quote: "complex nested structures, arrays other than multi-select enums, and other advanced JSON Schema features are intentionally not supported".
- URL mode (2025-11-25): out-of-band page for sensitive input; client must show the full URL and get consent, must not pre-fetch.
- Client MUSTs: show which server asks, offer decline and cancel, let user review and modify form answers before sending.
- Three outcomes `accept` / `decline` / `cancel` distinguish "said no" from "dismissed".

### MCP Apps / MCP-UI, SEP-1865 (opened)
- https://blog.modelcontextprotocol.io/posts/2025-11-21-mcp-apps/ (2025-11-21)
- `ui://` resources, MIME `text/html+mcp`, tool links template via `_meta`. Sandboxed iframe; UI-to-host messages are JSON-RPC over `postMessage`, loggable. Hosts can review templates before rendering and can require approval for UI-initiated tool calls. Servers should supply text-only fallback. Co-authored by Anthropic and OpenAI maintainers with MCP-UI authors.

### OpenAI Apps SDK (opened)
- https://developers.openai.com/apps-sdk/build/chatgpt-ui
- Widget in iframe, MCP Apps bridge. Display modes inline card, inline carousel, fullscreen, picture-in-picture. Quote: "Start with inline UI and request more space only when the workflow needs it." Server holds authoritative business data; UI state is widget-scoped.

### Google A2UI (opened)
- https://a2ui.org/ and https://a2ui.org/concepts/overview/ (v1.0 label, no date)
- Declarative JSON, never code. Quote: "Agents place only components you registered." Catalog (`catalog.json`) lets the SDK "validate that the model only emits components and properties the client knows how to draw". Messages `createSurface`, `updateComponents`, `updateDataModel`; only explicit user actions flow back. Page has no explicit security section; "safe like data" is the site's framing, not a threat model.

### AG-UI (CopilotKit) (opened)
- https://docs.ag-ui.com/introduction
- Quote: "an open, lightweight, event-based protocol that standardizes how AI agents connect to user-facing applications." Layers: AG-UI agent-to-user, MCP tools, A2A agent-to-agent. Interrupts let a user pause, approve, edit, retry, escalate. Generative UI: static typed components, or declarative trees the app validates before mounting.

### Vercel AI SDK generative UI (opened)
- https://ai-sdk.dev/docs/ai-sdk-ui/generative-user-interfaces
- Quote: "Generative UI is the process of connecting the results of a tool call to a React component." Switch on tool part state: `input-available`, `output-available`, `output-error`. This is the typed-request-to-coded-screen pattern with no model-written markup.

### Claude Code / Agent SDK AskUserQuestion (opened)
- https://code.claude.com/docs/en/agent-sdk/user-input
- Limits stated: "each AskUserQuestion call supports 1-4 questions with 2-4 options each"; `header` max 12 characters; `multiSelect`; each option has `label` and `description`; optional `preview` (TypeScript) as `markdown` or `html` fragment (SDK rejects script, style, doctype). Answers map question text to label (arrays for multi-select); free text via an "Other" the app adds; optional `response` for a general reply instead of answers.
- The callback "can stay pending indefinitely"; for slow humans a `PreToolUse` hook returns `defer` so the process can exit and resume from the persisted session.
- Tool approvals offer approve, approve with changes, approve and remember, reject, suggest alternative, redirect. `AskUserQuestion` is not available in subagents.
- Plan-approval UI, Devin / Cursor / Copilot review screens: not opened. Unverified.

### Slack Block Kit (opened, thin)
- https://docs.slack.dev/block-kit/ : JSON blocks in a `blocks` array; "Up to 50 blocks per message", 100 in modals / Home tabs. Interaction payload handling and 3-second acknowledgement were not on the page; unverified.

### Microsoft Adaptive Cards
- https://adaptivecards.microsoft.com/ fetch returned only a title. Unverified (search snippet only) beyond "declarative JSON, host renders natively".

### Push actions
- Android (opened): https://developer.android.com/develop/ui/views/notifications/build-notification . Quote: "A notification can offer up to three action buttons". Buttons must not duplicate the tap action. `PendingIntent.FLAG_IMMUTABLE`; direct reply via `RemoteInput`; `VISIBILITY_PRIVATE` hides content on lock screen; `setTimeoutAfter()` expires a notification; reused `PendingIntent` can send a reply to the wrong conversation (docs caution).
- iOS (page text not retrieved; from model memory, unverified): categories with `UNNotificationAction`, options `.authenticationRequired`, `.destructive`, `.foreground`. https://developer.apple.com/documentation/usernotifications/declaring-your-actionable-notification-types - unverified (search snippet only).
- Linear / GitHub mobile approval flows: not researched. Unverified.

## B2. Design evidence

- Declarative catalog vs model HTML:
  - A2UI: catalog constrains what the model can emit; validation at the SDK.
  - MCP Apps: HTML allowed, but in sandboxed iframe with predeclared, reviewable templates and auditable JSON-RPC.
  - Claude SDK HTML previews: allowed only as a style-less fragment; scripts rejected.
  - No source found that measures consistency or security outcomes of the two approaches; the comparison rests on the specs' stated designs.
- Option limits: Claude AskUserQuestion 1-4 questions x 2-4 options plus app-added "Other"; MCP form fields are flat; Android allows three notification actions. These are product limits, not studies.
- Batching and approval fatigue:
  - Anthropic reports "users accept 93% of them anyway" for manual permission prompts (https://www.anthropic.com/engineering/claude-code-auto-mode , opened, 2026-03-25). Its response was a classifier, not bigger batches.
  - Practitioner sources (unverified, search snippet only): https://www.fullstack.com/blog/gate-fatigue-when-human-approval-stops-meaning-anything ; https://workos.com/blog/approval-fatigue-agent-governance . Warning signs: approval rate near 100%, review time shrinking, bulk approvals. Advice: route by risk and reversibility. A threat-detection rule treats a risky item hidden in a benign batch as an attack. No controlled study of batch accuracy found.
  - Invariant: users choosing "Always Allow" removed oversight in the GitHub flow.
- Evidence next to the decision: AskUserQuestion `preview` field exists precisely for visual comparison of options; MCP-UI and Apps SDK carry rich cards. No measured study of proof-beside-decision found.
- Mobile: Android guidance caps buttons at three and says notification buttons must not repeat the tap action; lock-screen visibility has a private mode. "One decision per screen" has no primary source found.
- Expiry, defaults, idempotency:
  - Claude SDK: callback may pend indefinitely; `defer` for persistence. No default-at-deadline behaviour in the SDK.
  - MCP elicitation: `cancel` (dismissed) is distinct from `decline`; servers "SHOULD NOT assume that elicitation requests will always succeed".
  - A2A: terminal states cannot restart; a new task reuses `contextId`. That is natural idempotency: an answer to a finished task cannot reopen it.
  - Android notifications: `setTimeoutAfter()` for expiry (opened).
  - GitHub deployment review: rejecting fails the workflow; timeout not confirmed on the page (unverified).
- Identity of the answerer: MCP says servers must not trust client-provided user identity; take it from authorization.

## B3. Annotation

- Agentation (opened): https://github.com/benjitaylor/agentation . React dev toolbar; click elements, select text, multi-select, area select, pause animations. Each annotation records class names, CSS selectors, position; output copied as Markdown, or sent to a running agent through a companion MCP server (`npx -y agentation-mcp server`). Quote: "an agent-agnostic visual feedback tool". Desktop browser only, React 18+.
- stagewise (opened, thin): https://github.com/stagewise-io/stagewise . Page says its coding agent "has full access to your tab's console and debugger". Element-selection and comment mechanics not on the page; unverified.
- Vercel toolbar comments: docs URL returned 404 (https://vercel.com/docs/vercel-toolbar/comments). Unverified.
- Figma pin comments, Cursor browser tools, Replit visual editor: not researched.
- Pattern from Agentation: pin = selector + text + position + free comment, rendered to Markdown/structured payload. The structured input is element-grounded, not pixel-grounded; for a screenshot-only or remote live view there is no DOM, so coordinates plus image crop would be needed (design inference, not sourced).

---------------------------------------------------------------------------
# Sources (all URLs cited)
---------------------------------------------------------------------------
Opened:
- https://a2a-protocol.org/latest/topics/life-of-a-task/
- https://a2a-protocol.org/latest/topics/enterprise-ready/
- https://modelcontextprotocol.io/specification/draft/client/elicitation
- https://modelcontextprotocol.io/specification/2025-11-25/client/sampling
- https://blog.modelcontextprotocol.io/posts/2025-11-21-mcp-apps/
- https://arxiv.org/abs/2503.13657
- https://arxiv.org/abs/2410.07283
- https://arxiv.org/abs/2403.02817
- https://arxiv.org/abs/2509.10540
- https://arxiv.org/abs/2602.20021
- https://arxiv.org/abs/2607.01641
- https://invariantlabs.ai/blog/mcp-github-vulnerability
- https://techcrunch.com/2025/10/15/eightfold-co-founders-raise-35m-for-viven-an-ai-digital-twin-startup-for-querying-unavailable-coworkers
- https://www.anthropic.com/engineering/multi-agent-research-system
- https://www.anthropic.com/engineering/claude-code-auto-mode
- https://code.claude.com/docs/en/agent-sdk/user-input
- https://a2ui.org/ and https://a2ui.org/concepts/overview/
- https://docs.ag-ui.com/introduction
- https://ai-sdk.dev/docs/ai-sdk-ui/generative-user-interfaces
- https://developers.openai.com/apps-sdk/build/chatgpt-ui
- https://docs.slack.dev/block-kit/
- https://developer.android.com/develop/ui/views/notifications/build-notification
- https://docs.github.com/en/actions/managing-workflow-runs-and-deployments/managing-deployments/reviewing-deployments
- https://github.com/benjitaylor/agentation
- https://github.com/stagewise-io/stagewise

Unverified (search snippet only or fetch failed):
- https://promptarmor.substack.com/p/data-exfiltration-from-slack-ai-via (403)
- https://simonwillison.net/2024/Aug/20/data-exfiltration-from-slack-ai/
- https://arxiv.org/abs/2405.05175 (AirGapAgent)
- https://arxiv.org/abs/2408.02373 (contextual integrity assistants)
- https://diginomica.com/could-employee-digital-twins-streamline-collaboration-viven-co-founder-ashutosh-garg-thinks-so
- https://learn.microsoft.com/en-us/microsoft-copilot-studio/add-agent-agent-to-agent
- https://www.microsoft.com/en-us/microsoft-cloud/blog/2025/05/07/empowering-multi-agent-apps-with-the-open-agent2agent-a2a-protocol/
- https://docs.cloud.google.com/gemini/enterprise/docs/reference/rpc/a2a.v1
- https://dev.to/gabrielanhaia/the-agent-that-spent-47k-on-itself-an-autonomous-loop-postmortem-3313
- https://dev.to/waxell/the-47000-agent-loop-why-token-budget-alerts-arent-budget-enforcement-389i
- https://www.fullstack.com/blog/gate-fatigue-when-human-approval-stops-meaning-anything
- https://workos.com/blog/approval-fatigue-agent-governance
- https://adaptivecards.microsoft.com/ (title only)
- https://developer.apple.com/documentation/usernotifications/declaring-your-actionable-notification-types (title only)
- https://vercel.com/docs/vercel-toolbar/comments (404)

Not researched: IBM ACP / AGNTCY, Delphi, Read AI, Glean, Notion agent leak, Figma comments, Cursor/Devin/Copilot review screens, Linear/GitHub mobile approvals, Replit visual editor.
