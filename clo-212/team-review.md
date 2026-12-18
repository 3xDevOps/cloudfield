# Team decisions and wording for review

## Open ASKs

No open implementation decisions.

## Wording awaiting review

Each number identifies one decision. Braces mark values supplied by the server.

| No. | Question | Recommended wording | Review flags |
| --- | --- | --- | --- |
| Copy 01 | Which feature and view names should we use? | **Between Assistants** · **Team lookups** · **Preview as teammate** · **Assistant settings by member** | Name |
| Copy 02 | How should we explain the scope of a lookup? | Your Assistant can ask about work you can see and notes a teammate shared in this workspace. You can both open the exchange here. | Data, promise |
| Copy 03 | How should we describe retention? | Cloudfield keeps exchanges for 30 days. The audit keeps a record without the text. | Data, limit, promise |
| Copy 04 | What should we call the participation controls? | **Automatic** · **Ask me each time** · **Off** · **Mute** · **Unmute** · **Allow lookups in this workspace** | Data |
| Copy 05 | How should we distinguish the two off settings? | Switching off lookups stops new requests. If you only turn off your Assistant, teammates can still ask you directly. | Data, promise |
| Copy 06 | How should we attribute an exchange? | Asked by {member}’s Assistant · Answered by {actor} · Sources · Reads · Checked at {time} · Matching sessions include {sessions}. | Data |
| Copy 07 | How should we explain authority? | This answer grants no permission. | Promise |
| Copy 08 | How should we describe request limits? | Up to 3 requests per turn, 30 in 24 hours and 10 to the same teammate. Up to 5 of those can go to the person. Wait 30 minutes before asking about the same topic again. | Limit, promise |
| Copy 09 | What should the sender see while waiting? | Unavailable · Expires {time} · You can keep working. | Limit, promise |
| Copy 10 | What should the owner see in a preview? | Quote for {workspace} / This note isn’t available to teammates’ Assistants. | Data |
| Copy 11 | How should a quote be attributed? | From {member}’s shared notes · {date} · {source}. This note grants no permission. | Data, promise |
| Copy 12 | How should we describe the size and sharing rules? | A whole note must fit in a 4 KiB answer. Changing its text or workspace makes it yours alone until you share it again. | Limit, data, promise |
| Copy 13 | How should we describe withdrawal? | Unsharing or forgetting removes saved answers that used this note. It can’t take back words already delivered. | Data, promise |
| Copy 14 | How should we offer a future share? | A teammate’s Assistant asked about {topic}. Share this note with teammates’ Assistants in {workspace} for future requests? **Share it** · **Not this one** | Data |
| Copy 15 | What should a hold display? | Held for {member}’s Assistant until {time}. **Lift** | Limit, promise |
| Copy 16 | How should we explain a hold? | You can still merge or steer this session yourself. A hold lasts up to 24 hours. Another hold from that teammate on the same work within 7 days needs your approval. | Promise, limit |
| Copy 17 | What should the push say? | **Cloudfield** · A teammate’s Assistant has a question for you. | Data, push |
| Copy 18 | What should the recipient see? | {member}’s Assistant asks about {subject} in {workspace}. Your reply goes to {member} and their Assistant. This request expires {date and time}. | Data, limit, promise |
| Copy 19 | Which reply controls should we show? | **Reply** · **Send** · **Decline** · **Mute** · Mute declines this request and stops further requests from {member}. | Data |
| Copy 20 | What does an acknowledgement send? | **I’ve seen this** sends “I’ve seen this.” This reply takes no action on your work. | Promise |
| Copy 21 | How should we show a delivery error? | Push delivery failed. {actual error} | Error |
| Copy 22 | How should updates appear in a brief? | {count} updates from teammates’ Assistants · **Open** | Data |
| Copy 23 | How should the responder setting describe spending? | **Use my Assistant to answer teammates** · Uses your model account to answer from notes you shared here and work the asker can see. Teammates can still get shared notes when this is off. | Name, price, data, promise |
| Copy 24 | How should we explain responder limits? | Up to 20 runs in 24 hours. Each can run for 2 minutes. A request waiting 10 minutes expires. | Limit, promise |
| Copy 25 | How should a synthesized answer be attributed? | {member}’s Assistant summarized these sources. Only {member} can agree to a request. | Data, promise |
| Copy 26 | How should we display cost? | Reported cost {amount} / Cost unavailable | Price |
| Copy 27 | What should workspace admins see? | Member · Level · Merge · Workspace limits · Lookups · Responder · Workspace admins can see your work settings here and activity counts. On a small team, counts may suggest who asked. They can’t open exchanges through this page. | Data |
| Copy 28 | Which server option should describe lookups? | `-assistant-team` · let Assistants ask about work the asker can see and notes teammates shared in the workspace (off by default, requires -assistant-memory and active Assistant context checks) | Name, data, promise |
| Copy 29 | Which option should describe model use? | `-assistant-team-responder` · let members use their model account to answer teammates' lookups (off by default, requires -assistant-team and the Assistant sandbox) | Name, price, promise |
| Copy 30 | What should startup say about prerequisites? | `server: -assistant-team requires -assistant-memory` · `server: -assistant-team requires active Assistant context checks` · `server: -assistant-team-responder requires -assistant-team` · `server: -assistant-team-responder requires the Assistant sandbox` | Limit |
| Copy 31 | What should the Memory page say when Team is on? | **Assistant memory** · Teammates’ Assistants can receive notes you share. Server operators can read the server database. | Data |
| Copy 32 | What should the owner see while checking a preview? | Checking for up to 5 seconds… · Unavailable | Limit |
| Copy 33 | Which source details belong below the quote in Copy 11? | Written by {member, the Assistant or the server} · Cited as {id}@{version} | Data |
| Copy 34 | How should the server describe a rule’s scope? | rules stay personal | Data, promise |
| Copy 35 | What should the server request for a preview? | expected workspace_id, id and a positive expected_version | Error |
| Copy 36 | How should an owner open the list for Copy 14? | **Review share suggestions** · No share suggestions. | Name, data |
| Copy 37 | What should the owner see under a proposed note? | {date} · {source_kind} · {written_by} · {id}@{version} | Data |
| Copy 38 | What should appear after a choice? | Saving for up to 5 seconds… · Shared · Dismissed · Unavailable · {actual error} | Limit, data |
| Copy 39 | How should the server describe the inputs for a suggestion? | expected workspace_id · expected workspace_id, id, a positive expected_version and action share or dismiss | Error |
| Copy 40 | What does the server keep for a suggestion? | An open suggestion links the entry ID and version to the request. If you choose **Not this one**, the server keeps only the entry ID and version for that choice until the entry changes or you forget it. Sharing applies to future requests. | Data, promise |
| Copy 41 | How should the Memory guide describe sharing and device access? | With Team lookups off, the header reads **Assistant memory · only you can read it.** With lookups on, the header reads **Assistant memory** and explains which notes teammates’ Assistants can receive. · With lookups on, share a specific version from a signed-in device. Editing or restoring the entry returns it to **Mine**. Share the new version separately. | Data, promise |
| Copy 42 | Who can take part in a lookup? | Both members must have used their own Assistant and chosen to participate in Team lookups in that workspace. | Data, limit |
| Copy 43 | What does the brief reveal about teammate updates? | With Team lookups and the Assistant brief on, only your signed-in device gets the count of unread updates. The brief leaves out names and text. Each update is available for up to 24 hours. It sends no push and never pauses your work. | Data, limit, promise |
| Copy 44 | Who can see Team updates in the audit history? | You see your own entries. A super admin can see entries across members. Only you can list your Assistant memory, rule request and Team update entries. | Data, promise |
| Copy 45 | How should the Memory guide explain a folder edit to a shared entry? | With Team lookups on, pushing an edit returns a **Shareable** entry to **Mine**. The preview shows this change. Share the new version separately. | Data, promise |
| Copy 46 | What should an owner with an open draft see after pushing an edit? | The folder push changed this entry. Copy any draft you want to keep, then choose Cancel and Show the new version. · If the entry is open, choose **Show the new version** before editing it. If you have an unsaved draft, copy it before choosing **Cancel**. | Data, limit |
| Copy 47 | Which sharing choices carry over when Team starts? | When Team lookups start, entries without a record that you selected the current version return to **Mine**. To stop sharing a decision, choose **Mine** beside its **Shareable** badge. | Data, promise |
| Copy 48 | How should the operator log describe the periodic cleanup? | `server: expire Team requests and remove old exchanges; the next sweep retries` | Data, promise |
