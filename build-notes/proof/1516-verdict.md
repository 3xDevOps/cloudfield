PASS

Pull request #1516, branch `feat/egress-pushed` at 791332f4e, merged with
`origin/main` 276d2a449 (schema v127) on the machine in the local branch
`verify-1516` (merge 8bf1fa02d, clean, never pushed), `go build` of server
and client. Baseline: `origin/main` 276d2a449 rebuilt and installed (the
server's schema-126 database migrated to 127 then; the 126 copy is kept at
/var/lib/aether/verify/before-1516/).

Shown (transcript.md, raw/out/):
- One machine as before: W kept working across the update (ticks
  continuing), S asleep then woke, C1 closed then reopened, a new session
  launched, slept (340 s; 335 s on main), woke and closed. Schema stays 127
  with one row; `runs` and host-table schemas identical to main's; host
  tables empty; no run with a machine or vm_generation set. Server status
  and session list read as before. No new warning or error line against
  main's journal (`comm -13` empty).
- Egress, same commands and same outcome on both builds:
  `cloudfield workspace env egress on`, a fake Standard session E;
  `curl -sI https://github.com` gives `HTTP/1.1 200 Connection
  established` then `HTTP/2 200`; `curl -sI https://example.org` gives
  `HTTP/1.1 403 aether: egress to example.org denied; allow it with aether
  workspace env egress allow --workspace ws-pk7q5e1tss example.org`, curl
  exit 56; `cloudfield timeline` has that note once before and once after
  the restart. After a server restart with E running: the same results.
  `getent hosts github.com` fails in E (exit 2: an egress-controlled VM has
  no DNS servers, docs/environments.md) and resolves in W through the DNS
  relay, on both builds.
- nftables: `nft list tables` identical (seven tables, no `aether_vm_link`);
  `inet aether_vm` has exactly three reject rules, identical on both
  builds. The only other differences are the DNS relay's two ports (picked
  at each start) and packet counters.

Restart timings (client_answers / recovery_done; recovery took):
- main restarts: 0.18/0.13 (29ms), 0.17/0.12 (23ms), 0.18/0.13 (23ms);
  restart with E running 0.19/0.14 (39ms)
- branch first start 0.15/0.11 (33ms); restarts 0.16/0.12 (28ms),
  0.16/0.11 (24ms), 0.17/0.12 (30ms); with E running 0.20/0.16 (40ms)
- restore start on main: 0.17/0.11 (30ms)

Restore: server back on main 276d2a449 with the database copy taken right
before the update (schema 127), egress control off, W and S closed.

Not shown / differences:
- The new code paths themselves (pushed lists, the primary reject rule, the
  link-down table, the proxy block list): nothing on a server calls them;
  shown only that they stay unused.
- The github.com curl's exit code was cut off by the output limit; its
  `HTTP/2 200` is shown.
- On main, C2's reopen in the baseline failed with `mount home 0 at /root:
  interrupted system call`, the known main boot flake on this machine; on
  the branch C1's reopen worked.
- One warning in every journal, main's too: `build the browser's disk
  image=aether/browser:test ... No such image`.
