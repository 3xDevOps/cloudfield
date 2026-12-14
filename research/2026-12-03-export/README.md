# Evidence for the export design

Research behind [`engineering/plans/2026-12-03-export.md`](../../engineering/plans/2026-12-03-export.md),
gathered on 2026-12-03 against `main` at `6f177c29b`. Each report was written
by a research agent with a fresh context. Every claim carries a file and
line of this repository, a command that was run, or the URL that was read;
what could not be checked is marked "not verified".

| File | Question |
| --- | --- |
| [`E1-stores.md`](E1-stores.md) | Every place Cloudfield remembers something for one member: what it holds, who reads it, what an export and an import could reuse |
| [`E2-environment.md`](E2-environment.md) | How a saved environment could become compact, measured on one member's image and home |
| [`E3-prior-art.md`](E3-prior-art.md) | How assistants export memory and how development-environment tools make an environment portable |
| [`E4-security-privacy.md`](E4-security-privacy.md) | Authorization, secret exclusion, the import threat model, audit |
| [`E5-logins.md`](E5-logins.md) | Where a member's sign-ins live, how they are told apart, what reads and writes them, what the docs promise (for step 4) |
| [`E6-encryption.md`](E6-encryption.md) | Passphrase encryption formats and libraries, read at the source (for step 4) |
| [`E7-console-notices-origin.md`](E7-console-notices-origin.md) | The Console sign-in's fields, what can tell a member about an export, and whether the server can tell a call from its own sandboxes (for step 4) |
| [`scripts/E2/`](scripts/E2/) | The measurement scripts that name no private path |
| [`mock/`](mock/) | Source of the dark-mode mocks of the proposed page and dialogs |
| [`reviews/`](reviews/) | The three reviews of the first draft: security and privacy, the developer who uses it, every claim against its source |

Limits of the measurements: one member's home and one saved image, read by
that member's own session, sizes and counts only. No other member's home,
image or notes were read, no credential file was opened, and nothing was
copied off the server.
