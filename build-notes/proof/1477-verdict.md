PASS

Build: `feat/host-join` 4a3bba78c merged with `origin/main` a3e8036d5 on the
machine (local branch `verify-1477`, merge bc204dc41, clean, never pushed),
`go build` of server and client. Baseline: `origin/main` a3e8036d5 rebuilt.

Shown (transcript.md, raw/):
- A. One machine: on main, W working, S asleep, C1/C2 closed, a launch,
  sleep, wake and close; after the update, the migration ran once (126 ->
  127, one `schema_migrations` row, four empty host tables), W kept ticking,
  S woke, C1 reopened, a new session launched, slept (325 s), woke and
  closed; no new warning or error line against main's journal.
- B1-B3. `host join-code` prints `<server id>-<secret>`, 30 min, 5 attempts;
  the one row holds sha256 of the code (checked), expiry now+1800 s, never
  the code (0 hits in the database files). `--address <server>:65536` exits
  1 with `--address "<server>:65536": want the host:port a host dials, such
  as server.example:2222`; the row is byte-identical after. A second code
  replaces the first (one row, new hash).
- B4. Unknown key as `host`: `this machine is not a host of this server`.
  Wrong codes count down 4,3,2,1; the fifth wrong try and then the right
  code both answer `this join code has no attempts left: ...` (attempts 0,
  hash forgotten). A fresh code with a fresh key joins (no text, connection
  stays up): `hosts` row mode `joined`, empty name, fingerprint equal to
  `ssh-keygen -lf` of the key; the code row is deleted. As `host` it is
  accepted; shell, `-T` session, exec, `-W`, `-L`, sftp each get `open
  failed: unknown channel type: unsupported channel type`; `-R` gets `remote
  port forwarding failed`. Member key as `host`: refused (not a host). Host
  key as member user `aether`: `this key is a host's: it signs in no member`.
- B5. Row removed (removed_at set with the server stopped: the branch has no
  host.list/host.remove handler); same key as `host`: refused with `this
  machine is not a host of this server`.
- B6. With a `host` connection open: `cloudfield sessions` answered, a mock
  Enhanced session launched, answered `pong`, closed.
- Journal: one `sshd: a host joined` line; secret part of each of the three
  codes found in 0 journal lines.

Restart timings (client_answers / recovery_done; recovery took):
- main restarts: 0.18/0.14 (24ms), 0.17/0.11 (17ms), 0.16/0.11 (23ms)
- branch first start 0.15/0.09 (21ms); restarts 0.17/0.12 (21ms),
  0.16/0.10 (20ms), 0.16/0.11 (20ms)
- restore start on main: 0.16/0.12 (34ms)

Not shown / differences from the brief:
- The server was on a schema-127 database before this proof (#1472's
  build) and main refuses 127. No schema-126 copy existed, so v127 was
  undone on it (drop the four host tables and two indexes, delete the 127
  row; integrity_check ok). The pre-proof 127 database and #1472 binaries
  are kept at /var/lib/aether/verify/before-1477/. The restore put back the
  126 copy taken right before the update.
- host.list through a gateway: the branch has no control-method handler;
  the database row is the view.
- The fifth wrong code already says "no attempts left", not "wrong join
  code"; this follows the store (the last attempt forgets the hash) and
  matches "5 attempts".
- A `host` connection that opens no channel is closed by the server at
  30.09 s (handshake/idle limit); B6 fitted inside one such connection.
- `last_seen_at`/`last_addr` stay empty: written only for a host that sent
  `Hello`, which plain ssh cannot. Hello, heartbeat, report, the second-copy
  and per-key limits, and the tailnet rule were not driven (they need the
  host side, the next pull request, or a tailnet).
