# Keep the three steps

The invitation should tell a developer whether they can start work on their team's project from this device. Keep the familiar tools, the team board and the direct path into a session. A new tour would put another decision in front of a person who already knows what they want to work on.

[Observed paths](README.md) · [Ranked evidence](findings.md) · [Wording for approval](wording.md)

## Proposed flow

Solid arrows are the working path. Dotted arrows are optional actions. A member who never opens the Assistant skips the entire side path automatically.

```mermaid
flowchart TD
    O[Owner starts server] --> D[Sign in and confirm device]
    I[Invitation on desktop or phone] --> D
    D --> J[Claim or join]
    J --> R[Repository — select or add code]
    R -->|No access| G[Ask owner for a grant]
    G -->|Recheck| R
    R -->|Base ready| A[Agent — set up or use existing]
    A --> F[First session — task and launch]
    C[AI app] --> M[Sign in and choose server]
    M -->|Join first| I
    M -->|Member| W[Consent and return to AI app]
    W -->|Write access and ready project and agent| T
    F --> T[Agent working on your code]
    T --> H[Board and Needs you]
    F -->|Go to board| H
    R -. Open Assistant .-> Q
    H -. Open Assistant .-> Q
    Q[Optional Assistant panel] --> L[Choose and sign in if needed]
    L -->|First use| X[Questionnaire in panel]
    L -->|Already configured| Y[Assistant conversation]
    X -->|Answer or skip| Y
    Q -. Close anytime .-> Z[Return to same screen and draft]
    classDef optional fill:#272341,stroke:#b6a0f2,color:#f6f4ff
    class Q,L,X,Y,Z optional
```

A hosted teammate should follow the invitation path once a server is available. Server purchase and provisioning remain outside this proposal. After joining, restart the connector flow. A connector can read within its consent even when it cannot launch. A teammate waiting for a grant can still prepare an agent. First session checks access and the base again before launch.

## Assistant placement

Use the existing [first-use approval card](screens/approval-phone.png) in the [panel](../../web/src/components/assistant/panel.tsx#L212) after successful Assistant sign-in. The person has chosen a helper and knows which account is involved. Keep the offer available from the guide, the board and the session. Never open it automatically after Join or Launch.

- Opening the panel shows [the existing agent rows](../../web/src/components/assistant/states.tsx) before starting any sign-in. Close returns focus to the invoking control. Keep the workspace, agent selection and any task draft. The disabled setting continues to hide the offer.
- Place the separate questionnaire team's component here once available. Fold the existing approval question into that one interaction. Keep **Ask before acting** as the fallback and the current warning for any broader choice. Preserve direct access to the composer and pending requests. No questions during connector consent, coding-agent login, device confirmation or a failed status.
- **Skip for now** dismisses the questions for this panel visit and keeps current settings. Closing also changes nothing. A person who skipped can revisit on a later deliberate open. Never infer permission to merge from a general approval answer, a connector scope or a dismissal.
- Respect an existing [approval choice](../../web/src/components/assistant/approval-choice.tsx). The flag `approval_chosen` answers only that question. Avoid asking it twice. New durable preferences, including any per-action permissions, need their own explicit semantics and storage from the questionnaire work. No new preference store in these changes.

## Two independently shippable pull requests

Estimates count changed lines including tests and guide edits. Both keep the existing data model, APIs and native shell. The questionnaire's contents and persistence are independently owned.

### 1. Get from an invitation to a usable project

**About 250–400 lines.** Findings 1, 3, 5, 7, 8 and 9. Cover the invitation and empty picker in the [edge templates](../../internal/edge/service/templates), start and code instructions in [onboarding](../../web/src/routes/onboarding), the [workspace picker](../../web/src/routes/members/invitations.tsx), missing-access states and [connector settings](../../web/src/routes/settings/connectors.tsx).

- Preserve account checks, trust verification, role choices and grants. Warn a super admin only when sending a collaborator invite without workspaces. Keep existing defaults for other roles. Reuse the Repository list refresh after a grant. Only show grant advice for a collaborator whose workspace list is confirmed empty. A failed request keeps its error and retry. A member who has projects but has yet to select one still sees the chooser.
- On the [board](../../web/src/routes/board/empty-board.tsx), recheck via Repository and keep agent setup available while waiting. Keep the admin's creation path, viewer experience and the working zero-session state. Route connector users to the next step for their actual state.
- Verify a handoff, a missed handoff, a pasted claim, copying without a second tab, and the grant loop with two members. Test empty, invited and unavailable picker states separately. On a server with no edge, check that instructions and code requests wait for an edge. Preserve existing connector management. Check the installation links and the cold-link workaround on Android hardware.

### 2. Get from a project to a working session

**About 300–500 lines.** Findings 2, 4, 6 and 10. Keep project selection ahead of Git identity. In [Repository](../../web/src/components/workspace-repository.tsx), reuse the [launch checks](../../web/src/routes/onboarding/first-run-step.tsx#L18) and distinguish a confirmed missing base from a failed or unsupported check. Refresh after a push or manual retry. Keep the launch-time check too.

- For supported Claude Code installs reuse [Agents sign-in](../../web/src/routes/agents/index.tsx#L457) and the existing [setup dialog pattern](../../web/src/components/agents/agent-setup.tsx). Preserve the manual path, mode and billing choices. Refresh the agent list on close. Verify the result before showing Run. Leave Codex device and key paths and custom tools intact.
- Remove the first-open automatic Assistant login. The existing approval card stays until the questionnaire is ready. Replace that card at the agreed handoff when available. The surrounding app can ship independently.
- Test a seeded branch, an unpushed branch, a manual push, an unaccepted revision and a fetch error. Exercise success, cancellation and failure with the sign-in stand-in. With the Assistant off, launch on a real test checkout, see output, find the session and answer a request. With it on, verify no login before selection, draft preservation on close and no repeated approval question for a returning member.

## How to judge the result

Repeat the [same paths](README.md#counts-and-times) in dark mode at both widths. A ready teammate should still reach Launch in four actions after Join and the owner in seven after claim. Neither path should gain a field or Assistant decision. Guided Claude sign-in should remove the shell command entry and manual status check. It may add a button press. Count the whole route again before claiming a speedup.

In a first-use check, give a developer just the invitation and a small task in a repository they recognize. At one minute ask which account and machine they need and what is blocking them. At ten minutes check for agent activity on the intended branch, then ask them to find a pending question with the Assistant off. Time from link opening to actual output, recording installation, provider and admin waits separately. Repeat with a fresh self-host and a configured team. Report stalls alongside completions.
