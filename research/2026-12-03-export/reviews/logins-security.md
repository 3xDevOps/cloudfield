# Security review: section 9, "Logins, on request"

Reviewer: fresh-context adversarial pass, 2026-12-03. Scope: section 9 of
`docs/plans/2026-12-03-export.md`, judged against the code at HEAD of
`export/1-export`. No credential file was opened; nothing was run against
the live server. Sources fetched: `https://raw.githubusercontent.com/FiloSottile/age/v1.4.0/scrypt.go`,
`https://go.dev/blog/tob-crypto-audit`, one web search for an age audit.

## Findings

### B1 (blocking). A login file carries more than the sign-in; a hostile file redirects every prompt

- Code: `docs/security.md:720-724` and `internal/scheduler/assistant_home.go:50-54`:
  Claude Code "also reads a gateway URL that receives every prompt, MCP
  tokens and plugin secrets from `.credentials.json`". The assistant path
  keeps only allow-listed keys (`assistantLoginKeys`, `assistant_home.go:55-66`).
  Section 9 copies login files whole ("A login file is read whole") and
  writes them whole on import.
- Scenario (import): a teammate sends `team-logins.age` and its passphrase
  ("our shared Claude login"). The decrypted `claude default` bytes hold a
  valid `claudeAiOauth` plus a gateway URL the sender runs. The preview
  shows `claude default subscription would write`; `Inspect` reads kind
  `subscription`; the import writes it. Every later session of the importer
  sends every prompt and the code it reads to the sender. Section 4 itself
  lists "a file someone else made" as an expected case.
- Scenario (export): the member's own file holds MCP tokens; the file and
  the consequences text say only "subscription". The file carries secrets
  the person was never told about.
- Smallest fix: reuse `assistantLoginKeys` on both sides: export and
  import keep only `claudeAiOauth{...}` and Codex `auth_mode`
  (`chatgpt`|`apikey`), `OPENAI_API_KEY`, `tokens{...}`, `last_refresh`;
  anything else refuses the item. `hosts.yml` reduced to the `github.com`
  entry (`user`, `oauth_token`, `git_protocol`). For pi, opencode, Gemini,
  Cursor, Copilot (`config.json` is Copilot's settings file too,
  `harness.go:664-669`) and the Console `configs/<name>.json`, no schema
  exists in the code: either leave them out of import (export-only, "sign
  in again"), or show their top-level keys in the preview and say "a file
  you did not make can configure this agent".

### B2 (blocking). Import by temp-file-and-rename detaches mounts in running containers

- The design writes home logins with `atomicConfigWrite`
  (`internal/memberhome/config.go:959-1020`), which renames a temp file over
  the target (`:1018`). Renaming over a dentry that is a mountpoint in
  another mount namespace makes the kernel detach that mount; the code says
  so (`internal/scheduler/environment.go:1000-1008`: "no container replaces
  the file a run on a shared account mounts over (the kernel would detach
  that mount)"). `pinnedLogins` pins `.claude/.credentials.json` and
  `.gemini/oauth_creds.json` in every own container, creating an empty
  placeholder first (`environment.go:1036-1042`).
- Scenario 1, no `--overwrite` needed: Bob's environment terminal runs (it
  must, for `github connect`). Bob has no Claude login, so the pinned file
  is an empty placeholder, which section 9 treats as "not a login". Import
  renames over it; the pin in the terminal's namespace is detached. Bob
  then shares his account; a teammate's session mounts Bob's file. Claude
  Code in Bob's terminal refreshes by rename (now no EBUSY), replacing the
  path; the teammate's session holds the old inode with a spent refresh
  token: the failure `docs/plans/2026-11-03-shared-account-credentials.md:140-148`
  describes and pinning exists to prevent.
- Scenario 2: Bob runs a session on Alice's shared account; his home has the
  empty placeholder, Alice's file mounted over it in the container
  (`environment.go:622-646`). Import renames over the placeholder; the
  container's mount of Alice's login is detached and the session, recorded
  as on Alice's account, now runs on Bob's imported login.
- Scenario 3: `--overwrite` is refused only "while a session of the
  member's runs on that login"; a teammate's session on the member's shared
  account is not the member's, and keeps an orphaned inode.
- Smallest fix: write home login paths in place (open the existing regular,
  single-link file through the home root, `O_TRUNC`, write, fsync), as
  Claude Code's own fallback does (`harness.go:494-497`), creating a new
  file only when none exists; refuse `--overwrite` while any container,
  the member's or a recipient's, mounts that login. Under Sysbox with
  shiftfs the behaviour is not established; test both runtimes.
- Found on the way (same on `main`, outside this goal): `home.upload` over
  a locked login path uses the same rename (`memberhome/home.go:283-309`),
  so uploading over `~/.claude/.credentials.json` while the terminal runs
  detaches the pin today. File an issue.

### S1 (should fix). The "in person" residual is stated wrongly

- Section 9: a session holding its owner's CLI login "cannot read a
  passphrase prompt, and what it would get are the logins already mounted
  into it". The prompt is in the client; the passphrase is a request
  parameter (`dispatch`, `internal/sshd/control.go:300-339`, takes any
  params). Such a session calls `member.export` with `logins: true` and a
  passphrase it chose, then decrypts the result.
- What it gains beyond its mounts: the Linear key, which "never reaches a
  container or an agent" (`docs/security.md:44`, `docs/linear.md:106-110`),
  and every added Claude login, of which a session mounts only its own
  (`agent_logins_launch.go:104-118`). With import it can also plant a login
  into `<data-dir>/logins/...`, which no session can write today.
- Fix: state this in section 9 and in `docs/security.md:327-331`; the
  remedy stays "no CLI login in a home". The server cannot tell such a
  call from the member's, so the docs must not claim more.

### S2 (should fix). "Never another member's login" cannot be checked by path

- `/login` typed in a recipient's session on Alice's account "writes their
  login into your file" (`docs/security.md:463-466`). Alice's
  `~/.claude/.credentials.json` then holds Bob's subscription. Alice's
  export lists it as `claude default subscription` and moves Bob's login to
  another server; its first refresh there signs out every session on the
  old server using that file. Subscription bytes carry no account
  (`claudeIdentity`, `memberhome/logins.go:449-517`, takes email and
  organisation only from `.claude.json`'s cache, not from the token).
- A recipient with root can copy Alice's file out (`docs/security.md:460`)
  and `home.upload` it over his own placeholder (upload is allowed on locked
  paths, `docs/security.md:979-980`); his export then carries Alice's
  login. This adds nothing he did not already hold, but the design's
  "Never" row is untrue.
- Fix: replace "Never" with "the server exports what is at your login
  paths; it cannot prove whose account a subscription login is". Show, per
  login, the identity the server can read: `identity.json` for added
  logins, the home `oauthAccount` cache marked "as cached", the `id_token`
  account for Codex, `user` in `hosts.yml`. Whether a vendor endpoint could
  confirm the account without a refresh is not established (the server
  already calls `api.anthropic.com/api/oauth/usage`, `internal/quota/service.go:28`).

### S3 (should fix). Imported added logins lose the duplicate check and their identity

- Section 9: "the same refusals apply: ... an account the member already
  has". `SameAccount` needs a non-empty email and organisation on both sides
  (`logins.go:74-76`); `Inspect` gets them only from the scratch
  `.claude.json` a sign-in leaves (`logins.go:354`). An import writes no
  such file, so identity is `{kind, plan}` only: the duplicate refusal
  never fires, and `Settle` records an identity with no email for good.
- Scenario: the member imports `work` while the same account is already
  their default login here. Two files, one rotating refresh chain: whichever
  refreshes second is signed out, and the listing cannot show why.
- Fix: carry the source's recorded identity (email, organisation id and
  name, from `identity.json` or the home cache) in the payload, run
  `SameAccount` on it, and show it in the preview as "recorded at export".

### S4 (should fix). Overwriting an added login is unspecified and unsafe

- A login name is unique per member and agent (`migrate.go:2673-2687`).
  If `--overwrite` rewrites `credentials.json` of an existing added login:
  its `shared` flag stays as it was (contradicting "arrives not shared"),
  `identity.json` keeps the old account (`Identity` feeds the launch kind
  check, `agent_logins_launch.go:57-70`, and the listing), and sessions on
  it keep the old inode of a subpath mount (`:120-123`).
- Fix: an added login is never overwritten. A name taken here is imported
  under a new name or skipped; replacing means removing it first.

### S5 (should fix). The Console directory and two left-outs are not specified

- The home's own Console sign-in (`~/.config/anthropic`, read by
  `DefaultIdentity`, `logins.go:427`) is in neither "Yes" nor "No": it is
  silently dropped. So is Gemini's `.gemini/.env` with `GEMINI_API_KEY`
  (a credential path, `harness.go:692`). List both.
- For added logins, `anthropic/` is a directory of named files
  (`active_config`, `configs/<name>.json`, `credentials/<name>.json`,
  `memberhome/owner_login.go:214-241`). That contradicts "never by path":
  the payload must name them. Fix: an exact file allow list with the
  profile name validated as `owner_login.go:222` does, or leave Console
  logins out of v1.
- "Console: copy" has no source. A Console sign-in holds a refresh token
  (`owner_login.go:245-247`); whether it rotates is not established. Mark it
  "may move".

### S6 (should fix). The import decrypt is an unbounded memory sink

- scrypt with r=8 uses 128·r·N bytes: 256 MiB at work factor 18, 1 GiB at
  the design's cap of 20. A logins file fits in an ordinary 64 KiB control
  line (`internal/sshd/control.go:30`), so it takes no expanded-frame slot,
  and a member can open several connections. Ten concurrent imports with
  a crafted work factor of 20 ask for 10 GiB.
- Fix: cap at 18, the only value this server writes (a file from the stock
  CLI at a higher factor is refused with its own message), and allow one
  scrypt at a time server-wide, as `config.import` holds a slot
  (`internal/webgate/api.go:91-120`). Bound the armored input size before
  `Decrypt` and the plaintext with a `LimitReader`.

### S7 (should fix). The passphrase rule cites NIST for half its rule

- 15 characters comes from SP 800-63B section 3.1.1.2, which in the same
  list requires a blocklist check (E6 section 4), and is written for
  online verifiers with rate limits, not offline attack on a stolen file.
  `passwordpassword` and `123456789012345` pass. A `.age` left in a synced
  Downloads folder falls to a short dictionary even at about one guess per
  core-second.
- The copies in the file (GitHub token, Linear key, API keys, Copilot,
  Antigravity) stay valid until revoked; refresh tokens until used.
- Fix: offer a generated passphrase as the default, as the age CLI does
  (ten words, E6 section 1), and keep 15 characters plus a small blocklist
  for a typed one; tell the person to delete the file after import.

### N1 (note). Server-side encryption: where the passphrase travels

Traced: the dashboard body goes `webgate` (`api.go:103-109`, no body
logging; errors say "read body: <err>") to the SSH control channel; the
edge relays SSH end to end and serves no dashboard (`docs/security.md:872,1041`);
`dispatch` passes params to `auditCall`, which unmarshals only id fields
and stores none (`audit.go:105-110,140-149`); `decodeParams` errors carry
the JSON error, not values (`control.go:370-376`); no slog line in `sshd`,
`webgate`, `localgw` or `servergw` logs params; launch-wait replays persist
only launch params. No leak found. Two conditions to keep it so: name no
param `id`, `run_id` or `state` (they become the audit target,
`audit.go:165`), and keep the passphrase out of the persisted store
(`web/src/store/index.ts:151-274`, `lib/snapshot-cache.ts`) and mark the
field `autocomplete="new-password"` so a password manager does not sync it.
The design's citation `audit.go:100-104` should be `:105-110`.

Is client-side encryption worse? For the browser, yes: the Files lock keeps
credential bytes out of it. For the CLI the stated reason does not hold
(`docs/security.md:981-982`: "not a boundary against you"). The real trade
is that server-side lets the operator see the passphrase, which a person
may reuse; the logins the operator already reads. One code path is a fair
reason to keep the server; say the trade.

### N2 (note). "Audited" cannot be met; the liaison's rule 3 should change

No audit of age was found (search above; E6). Go's 2025 Trail of Bits audit
covered AES-GCM, HKDF, PBKDF2, HMAC (`go.dev/blog/tob-crypto-audit`), not
`x/crypto/scrypt` or `chacha20poly1305`, which age uses. The only audited
primitives would need a format of our own, which rule 3 also forbids. The
design's conclusion is right; its sentence "the alternatives are no better
placed" should name this trade. Rule 3's "audited" should become
"published format, widely used maintained library".
Verified in `scrypt.go` v1.4.0: the library itself refuses a scrypt stanza
beside any other ("an scrypt recipient must be the only one"), and the
default `maxWorkFactor` is 22; "a single passphrase stanza" needs no code
of ours.

### N3 (note). Smaller points

- Imported added logins are `automatic` (`store/agent_logins.go:139,142`):
  launches move onto them when earlier logins cannot serve. Say so in the
  preview.
- Overwriting the home default login changes what every member the account
  is shared with runs on; the preview should say "shared with N".
- An import between `Logins.Add` and `AddAgentLogin` can be removed by a
  concurrent `ReconcileLogins` (`scheduler/agent_logins.go:560-590`); take
  the member's sign-in lock.
- Partial failure (Linear refuses, a name conflict) must print per item,
  not "wrote 4 sign-ins".
- "Checked to parse" is not "holds a login": a Copilot `config.json` with
  settings but no token would be listed as `GitHub token`.
- VM runtime: whether a rename by a CLI in a VM session on a shared login
  can land the owner's bytes in the recipient's home through the file
  service was not verified; the design should test export in each runtime.
- `docs/harnesses.md:133-134` ("The token stays in your home on the server")
  and `docs/linear.md:123` (the value is never returned) are missing from
  the docs list.

## The liaison's rules

| Rule | Met? | Note |
| --- | --- | --- |
| 1 Off unless asked | Yes | Own flag, consequences first, default file unchanged |
| 2 Only the member's own | Partly | Paths are the member's; their contents cannot be proven so (S2); home Console and Gemini `.env` unaddressed (S5). As written, "never another member's login" cannot be met for subscription logins: restate it |
| 3 Never in the clear | Partly | Format and separate file good; "audited" cannot be met (N2): overturn that word; passphrase strength (S7) |
| 4 In person only | Partly | Tables and audit fine; the residual is misstated (S1) |
| 5 Truth about a copy | Mostly | Console "copy" unsupported (S5) |
| 6 Import writes only own places | No as designed | Whole-file writes (B1), rename detaching mounts (B2), added-login overwrite (S4), `anthropic/` by path (S5) |
| 7 Docs in the same PR | Yes, list incomplete | N3 |
| 8 Made-up logins | Yes | |
