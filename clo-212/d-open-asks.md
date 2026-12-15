# Daily actions: open asks and wording that wait on a decision

State after ranges 1 and 2 merged (#2750, `assistant-actions` off by default).
The full wording of every card is [d-wording.md](d-wording.md).

## Open asks

| # | Ask | My pick |
| --- | --- | --- |
| 1 | The launch card's row reads "Always allow: Cloudfield answers this session's tool requests, and its subsessions', with allow once, without asking you" and its button reads "Launch without asking". One name for both. The dashboard and the guides call the setting "Always allow". | "Always allow" on both; the button becomes "Launch with always allow" again |
| 2 | A card raised while its person is on a dashboard is pushed only once they have left every dashboard, as a session's need is. A card raised in quiet hours goes to the digest, and a card expires in 10 minutes. | Leave both as the card-push rules have them; list them on the page for Varsh |
| 3 | Subsessions used for the proof and for building are idle. | Close both when range 3's builders start |

## Wording for one page before switch-on

Price
- "$%.2f a run" (a template's budget hint, on the schedule card)
- "only you change which login your sessions use and bill, on the Agents page; the Assistant does not"

Promises
- "no rule, grant or auto-approval passes it" (a launch with a branch, an effort or a tool-request choice)
- "This session will run tools without asking you." (launch card warning)
- "This schedule starts a session on its own at each time below. You will not be asked again."
- "Nothing is cut." (a long card body)
- "Cards waiting for you still push." (notification settings card)
- "Nothing ran." / "Nothing was run: ... changed after the card was made."
- "The Assistant does not set variables that choose a provider, an endpoint or a key. Set NAME yourself in the workspace's environment settings."

Limits
- A card expires: "No answer in 10 minutes."
- Removal: at most 200 files on one card. Push: at most 50 commits on one card.
- An answer: at most 4096 bytes. A commit message: at most 1000 characters.
- An edit: the file within 1 MiB; the card within 32 KiB or 600 lines.
- Publish again: "for at most 5 minutes"; "the server tries again within the hour".
- A proposed rule: at most 2048 bytes; a directive expires within 24 hours.
- A workspace delete card lists at most 199 sessions.

Data
- "Your agents' sign-ins live here; this command can read them." (agent install card)
- "set, not shown" (a variable named like a secret)
- "Cloudfield deletes the Linear key you saved."
- "deletes the sandbox, unsaved changes and your saved image." (environment reset)
- "this deletes the workspace, its N sessions, the work Cloudfield kept for them, its files, history and server repository. Members, their environments and the external repository stay."

New names
- "What the Assistant does on a card" (guide title), `assistant-actions` (server option)
- Buttons: "Ask again", "Open card", "Resume" on a sleeping session's card, "Stop environment", "Reset environment", "Turn Knowledge on/off", "Turn Questions on/off"
