# Second review of the pull request

Reviewer: openai-codex/gpt-6.2-astra. Verdict: request changes. The
findings below are its words, one per item; only the layout changed. Line
numbers are at commit cb21c0bec.

H = research/2026-12-03-edge-at-scale/handoff-hosted-edge.md;
P = docs/plans/2026-12-03-edge-at-scale.md;
M = research/2026-12-03-edge-at-scale/measure/.

1. **H642-650, 668-680, 259-265:** install -d accepts existing scratch;
   rm -r deletes previous contents. Choosing the Compose project as
   scratch makes /drill/data live; a restore lock failure does not
   prevent cleanup. Use fresh private mktemp dirs, outside the deployment
   for restore, fail closed, measure size before cleanup.
2. **H896-911:** fresh DB drops blocks and owed account deletions;
   blocked identities can return and offline servers miss revocations.
   Preserve/reapply blocks before reopening, reconcile deletions and
   review unknown devices/access retained on servers. Regional relays
   still trust the leaked key and fail the new edge probe: isolate,
   replace AETHER_EDGE_PUBLIC_KEY, restart and check relays list.
3. **H890:** a leaked key cannot authenticate its own successor; reserve
   signed succession for planned rotation, keep independent re-trust on
   compromise.
4. **H69-71, 172, 195, 368, 643-649, 672, 728, 827, 898-905:** sudo/new
   timer do not inherit the running systemd EnvironmentFile; later
   key/mount paths ignore discovered overrides. A stale default DB can be
   backed up hourly instead of the live one or the compromised key left
   in service. Use effective --data/--metrics-listen and verified host
   mount throughout or stop on mismatch.
5. **H81-97, 179, 575, 659:** desired files can differ from running
   env/args/image (env_file, interpolation, unapplied edits); grep omits
   origin names. Inspect allowlisted runtime values, flags, Compose
   labels and actual image.
6. **H198, 669, 740:** backup - stages a full DB in live data/backups
   (data.go:121,162-180); low space fails despite external space.
   Disclose/check live headroom or mount external backup destination.
7. **H368-372:** list opens live DB RW despite H187/926; awk can turn
   failure into zero devices. Count on verified A4 copy before deletion.
8. **H635-637, 643, 669:** separate-machine instructions reference
   nonexistent `<backup>` placeholder; backup redirection can truncate
   the fetched file before failing. Give restore-only commands, compare
   with trusted fingerprint and counts at backup time.
9. **H852:** systemd puts plaintext .db.key into the directory already
   being copied off-host; stage key outside backup/rotation input.
10. **P45-47, 285; H405-411:** all three 2k agent-message runs were
    SIGKILL, only one on disk; updater drains and starts 120s AFTER
    health/public checks. A 180s cutoff cannot prove no longer wait
    helps. Label rollback inferred or measure actual update.
11. **H309-326, 435:** rollback also logs checks passed (minimum 0);
    success uses S-ceil(tolerance), not necessarily 90%; S=0 divides by
    zero. Match successful target/version and actual threshold; handle
    missing/zero baseline.
12. **H291-305:** RestartCount resets on recreation; separate
    current-container count from historical restart events.
13. **H454-479:** AETHER edit loses to existing CLOUDFIELD override; set
    the effective variable/file. --check pulls images/writes manifests,
    not a no-write check.
14. **P99:** policy-only reconnect is not unchanged (servers.go:81-83);
    compare access policy and recorded fields too. On directory timeout
    pending was already cleared; retaining control without retry leaves
    directory/revocation stale; retain latest and retry.
15. **P100:** ownership is per pin (agent/state.go:53-56); migrate owner
    on authenticated succession or servers report ownerless.
16. **P126:** retry and jitter clamp separately; sum can approach 120s,
    not 60.
17. **P203:** step 1 measures aggregate use, not per-account; defer that
    pricing input to step 5.
18. **H915/P382:** existing regional streams remain unpaced; distinguish
    them.
19. **M/run-all.sh:8-17** skips the decisive verify storms, whose
    scripts expect an unbuilt /tmp/edgescale-verify binary. Use built
    binary, include those runs and propagate failure.
20. **P107, 132-135:** a quick restart need not extend the 90s revocation
    bound; revalidate by the existing deadline or close.

Checks passed: model (40), public audit, offline go build/vet ./...; go
list ./research/... matched no packages.
