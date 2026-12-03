# Owed from #1441 and #1415 (liaison, 2026-12-03), in the order to do them

Evidence: issues #1441 and #1415, read against origin/main on 2026-12-03.

Not owed: #1441 item 1 (a relay restart leaves servers off the relay) is
fixed on main by 63a45d58a (#1463): servers measure the relay again every
10 minutes (RegionalMeasureInterval). Not taken into step 3. Re-attaching
sooner would need a new edge-to-server control message; nobody asked for it.

1. #1415 item 2: the egress meter gives back more than it counted at
   saturation (internal/edge/relay/splice.go ~143-157, http.go:545-554).
   About 15 lines, 2 files, a test. Do it BEFORE step 5 pull request 1,
   which ties per-server and per-account counts to the same give-backs.
2. #1441 item 3: `cloudfield terminal` exits 0 with nothing printed when
   its connection ends (cmd/aether/terminal.go:77,156-165,
   attach.go:215-264). No fix proposed in the issue: design it (show the
   real reason, non-zero exit). Step 5's block makes this common.
3. #1441 item 2: docs say about 90 s, measured 106 s (docs/edge.md:615-621,
   :637, :1567; limits.go:54,55,69; agent/session.go:187-195,636). Docs
   wording (about 3 lines) unless the timer is changed.
4. #1415 item 3: two docs corrections (docs/edge.md:1550-1558, :1967-1989,
   :2240-2243), about 8 lines; open question whether the relay's
   post-update check (scripts/edge-update.sh:345) should query /v1/relay.
5. #1415 item 1: TestMeasureRefusesARelaySwitchingProtocols does not check
   the switched connection is closed (agent/home_test.go:173). Test only,
   about 10 lines.

Also found 2026-12-03 by the real-process proof (same on main, no issue opened): `aether edge-ssh` exits 0 when its connection is refused or cut (git still reports the failure). Same family as item 2; fix them together.

Real-process proof recipe: `real-edge-proof/run-proof.sh <ref> <transcript.md> [--backup-restore] [--device-limit] [--regional-two-keys]`; see `real-edge-proof/README.md`.
