# Daily actions: open asks and wording that wait on a decision

State: ranges 1 and 2 merged (#2750, `assistant-actions` off by default).
Range 3 (D-08b, D-08c and two small items) and a third pull request (D-03,
D-13) are being built. The full wording of the merged cards is
[d-wording.md](d-wording.md).

## Open asks

| # | Ask | My pick, taken unless told otherwise |
| --- | --- | --- |
| 1 | D-08b, start a terminal in a session: the design lets the card name a command to start it with. Typed steps stay with the person by an earlier ruling. | The card starts the account shell only; a start with a command is refused and stays with the person |
| 2 | D-08c, the session's preview browser: the design has the card fill text and press keys in it. The earlier ruling on typed steps named terminals. | No fill and no key steps in the browser for now; navigate, click, select an option, scroll, viewport, wait and reset only. Fill and key can be added later |
| 3 | A card raised while its person is on a dashboard is pushed only once they have left every dashboard, as a session's need is. A card raised in quiet hours goes to the digest, and a card expires in 10 minutes. | Leave both as the card-push rules have them; listed below for Varsh |

| 4 | D-08b: the design had each step row tick while a batch runs. | Rows and the outcome line are marked when the batch ends; Stop is on the card while it runs |
| 5 | D-08b, start a shell in a session whose sandbox was freed. | Refused; the person resumes the session first. The card never rebuilds a sandbox |
| 6 | D-08b, start a shell when the person already has the most tabs and one of them has ended. | Refused, and the card says why; the Assistant never closes a person's tab to make room |
| 7 | D-08b, a session launched on a login another member shares: whose name the start card shows. | The card says whose session and home the shell runs in, and names the agent login separately |
| 8 | D-03: a card whose question the session replaced shows "Can no longer run" with "Ask again"; the design had an "Open question" button. | Keep "Ask again" |
| 9 | D-08b, a terminal stop whose end is not seen in time: where the words "stop not confirmed" are kept. The server's audit row holds a code, the approval kind and the card, and has no text field. | No new column: the call fails with "Stop not confirmed: terminal <id>'s process was not seen to end; it may still be running.", which is the card's ended line and the Assistant's record of the card; the audit row holds the failure code, approval by card and the card id |
| 10 | D-08c, how a browser step names what it acts on. The Assistant reads no page text. | A step names its target by role and name as the card shows it ("click: button Sign in"); the server finds exactly one such element when it makes the card and refuses none or several; a page that changed before the run refuses the steps |
| 11 | D-08b, a session handed to another member: whose home the start card names. | "Runs as" names the member whose home and git identity the shell uses, the session's owner is shown apart, and "Agent sign-in" names the login's owner |
| 12 | D-13, where a person starts a note on a kept capture. | "Annotate" beside the kept capture in Captures, in its own picture area with Zoom's steps; not inside Zoom |

## Settled since the last round

- Asks 2, 5, 6 and 7 are accepted as told-and-reversible; the sentence a person reads when refused is under Wording in #2806.

- The launch card's row and button use one name: "Always allow". The button reads "Launch with Always allow" (range 3).
- "Ask again" stays off after the page is opened anew, once its prompt was sent (range 3, with a test).
- "Ask again" is recorded on the card by the server, so it is off on every device and the card says when it was asked again (range 3, two-client test).
- D-11 is free to build: M-02 is in M1 (#2748).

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
- A card is pushed once its person has left every dashboard; in quiet hours it goes to the digest (ask 3).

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
- Buttons: "Ask again", "Open card", "Resume" on a sleeping session's card, "Stop environment", "Reset environment", "Turn Knowledge on/off", "Turn Questions on/off", "Launch with Always allow"

Range 3 wording (from the design; exact text follows with the draft)
- *(limit, promise)* "Takes the terminal only if nobody is driving it, for at most 2 minutes."
- *(data)* "This session's agent sign-in is in this sandbox."
- *(data)* "Deletes these captures. They cannot be brought back."
- *(limit)* "Notes on kept captures are at most 2 KiB."
- New label: "The Assistant is driving" (terminal and browser toolbar)
