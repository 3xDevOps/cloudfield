# C1b: status, open questions and wording awaiting a ruling

Kept by the C1b lead. Release pull request: #2790 (draft), branch
`cloudfield/c1b-answers`. Questions marked "in chat" are answered in chat only.

## Status

Hours are the lead's estimates for a part to be reviewed and on the release
branch. They are not hours to #2790 being ready, which also waits on W1, W2
and CLO-177, the whole-release pass, the security pass and the proof.

| Part | Head | Findings open | Round | Hours |
|---|---|---|---|---|
| Class leaf | landed, in `2fc3f7960` | 0 | 2 done | 0 |
| Carry scaffolding | landed, in `2fc3f7960` | 0 | 2 done | 0 |
| Grant store | landed, in `2fc3f7960` | 0 | 2 done | 0 |
| Setup | landed, in `2fc3f7960` | 0 | 2 and design done | 0 |
| Main merge (M1) | landed, `2fc3f7960` | 0 | none: a merge | 0 |
| Setup rules, store side | landed, in `2fc3f7960` | 1 low, fixed with the setup follow-ups | 2 done | 0 |
| Widening writer, store side | landed, in `2fc3f7960` | 0 | 2 done | 0 |
| Setup: production wiring and rules half | `284ee7aa8` | 12 from round 1 (4 overlap), triage owed | round 1 done by two readers | 5-8 |
| Home view | `ed772b160` | 3 from the security pass | rounds done; security pass done, its fixes next | 3-5 |
| Carried sets and owner request | `548949165` | 17 from round 2 being fixed; 4 fixed | round 2 done; fixes, then the security pass | 8-12 |

Migrations on the release branch, by position: main v173 to v176, grant store v177,
setup v178. `[!]` Reset note, submodule: "Submodule '<path>' was moved to '<to>' with any uncommitted work in it; git submodule update --init '<path>' checks it out again." (<to> is .git/cloudfield-set-aside-<16 hex>/<k>)
79. `[!]` Reset note, repository: "'<path>' was moved to '<to>'; mv '<to>' '<path>' puts it back."
79a. `[!]` Reset note, submodule commits: "The commits of this checkout's submodules in .git/modules were moved to '<to>'; mv '<to>' .git/modules puts them back."
79b. Reset note, a name that cannot go in a command: "<quoted name> was moved to '<to>'; its name cannot go in a command line here, so move it back by hand."
79c. `[!]` Reset note, once after them: "What was set aside keeps the git settings and hooks the carried session wrote; read them before you use it."
80. Reset note: "An earlier record in .git/cloudfield-reset-plan could not be read and was dropped."
81. `[!]` Guide: "A failed reset fails the start with its error; the next start runs the reset again, and its note also names what the failed attempt removed and set aside."
81a. `[!]` Error: "the work tree holds more than 1048576 files and directories, the most a reset after a carried sandbox reads; the session stays stopped. Start a new session from its branch; work that was not pushed stays in this session's checkout"
81b. `[!]` Guide: "A work tree of more than 1,048,576 files and directories fails the reset and the start with an error saying so, and the session stays stopped: start a new session from its branch. Work that was not pushed stays in the stopped session's checkout."
82. `[!]` Guide, Codex in a carried session: "They reach Codex only in its launch's `developer_instructions` setting; each start removes the session's own `~/.codex/config.toml`, so what Codex saves there lasts until the next start."
83. Guide, instructions table, Codex row: "In a carried session this setting alone carries them, after the same screen as an instruction file; the session's own `~/.codex/config.toml` holds none."

### Setup, added since

75. `[!]` Refusal: "assistant.setup.save: this server does not check Ask me first rules, so none can be saved"
76. `[!]` Guide, end of the setup sentence: "and, where it checks your rules, what it always asks you first"
77. Buttons: "All rules", "Cancel"
85. Setup chip for a kept restriction: "Restriction kept · Review or lift in Rules" (the last five words are the link)
86. Guide: "A topic whose rule you forgot but kept as a restriction stays ticked, with `Restriction kept · Review or lift in Rules`; lift it there."
87. `[!]` Setup conflict: "Your rules changed in Settings > Rules since this opened. Check the answers and save again."
88. Setup chip for a topic whose rule was edited: "Edited in Rules · Open Rules"
89. `[!]` Note under the question while memory is off: "The Assistant's memory is off on this server, so these answers stay as they are."
90. `[!]` Refusal: "assistant.setup.save: the Assistant's memory is not switched on on this server"

### Held push

69. `[!]` Held-push reasons: "this request is not one your Assistant answers" and "your Assistant cannot answer here yet"
70. `[!]` A push for a question the Assistant may answer is held for 5 minutes, 15 at most.
