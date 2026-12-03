# Refutation check: relay.md (#1527, #1568)

Checked at origin/main a3f4e8f70 (the report used 9e719b088; the cited
lines still match).

## Verdict

Cause holds but fix is wrong: right for #1527, incomplete for #1568
part 1. The cause holds for #1527 and for both parts of #1568. The #1527
fix is acceptable as far as it goes. The #1568 part 1 fix misses tests
that have the same 300 ms margin. Its "one /v1/edge GET per connection"
premise is also fragile under keep-alive.

## What I checked and how

Read, whole or around the cited lines:
- internal/sshd/edge.go (`edgeConfig`, `claimRefusal`, `admitEdge`,
  `edgeInvitee`, `acceptInvitation`, `edgeDevice`, `deviceRefusal`)
- internal/sshd/server.go:55-70, 660-690
- internal/edge/agent/relay.go:60-160 (attach -> ServeEdgeConn ctx)
- internal/cli/edge.go:184-300 (DialJoin, pinnedHandshake)
- x/crypto v0.57.0 ssh/server.go:800-898
- internal/store/sqlite.go:59, internal/store/device.go:107-125
- internal/edge/agent/home.go:41-215, internal/edge/agent/trust.go
- internal/edge/client/edgeclient.go:85-185
- internal/edge/relay/regionals.go:126-165
- internal/edge/edgetest/{proxy,regional,carry,carry_malicious,connector,universal,harness}_test.go
  at the cited lines

Ran the report's decisive #1527 experiment once again. I used its own
scratch binary (/tmp/lead/scratch/relay/edgetest.test, copied to
/tmp/lead/scratch/relay-refute/) with SCRATCH_STALL=1 and -test.count 1.
It failed with the issue's exact pair: `sshd: edge invitation accepted`,
then `carry_test.go:290: bob joins ...: ssh: handshake failed: ssh:
unable to authenticate, attempted methods [none publickey], no supported
methods remain`. The server logged nothing between them. Line 290
instead of 281 comes from the scratch lines added to the test.

## #1527: the cause holds

- x/crypto server.go:892-896 calls VerifiedPublicKeyCallback only after
  the signature verifies, and turns its error into a USERAUTH_FAILURE.
  A banner goes out only for *ssh.BannerError. A plain error therefore
  gives the client exactly "unable to authenticate ... [none publickey]".
- After the "invitation accepted" log (edge.go:537), the only code left
  is `edgeDevice`, `deviceRefusal` and `TouchDevice` (edge.go:263-272).
  For a new account-policy device, `deviceRefusal` admits it
  (Registered + AwaitsApproval, domain/edge.go:35; edge.go:286-288), and
  `errKeyOfAnotherAccount` is a banner. That leaves a plain store error
  under `authCtx`, which edge.go:157 starts before the member lookup and
  the accept, so a slow accept also eats the budget of the later writes.
- serveConn drops the handshake error (server.go:675-678), so the log
  stays silent. That matches the issue.
- Second causes I looked for:
  - The agent's `ctx` being cancelled (relay.go:71-77). In this test it
    is `a.runCtx` for an edge-carried open. A cancel would also close nc
    through `context.AfterFunc` (edge.go:107), so the client would more
    likely see EOF, not this message.
  - Server or client handshake deadlines also give EOF or a timeout.
  - None of these produces this exact message, so the store-error class
    is the only path I found.
- The report admits it has not proven which store error (deadline or
  SQLITE_BUSY) hit in the issue's run. That stands. The class of cause
  is proven; the instance is not.

### Fix for #1527

The refusal banner plus a Warn log fits `claimRefusal` (edge.go:216-226)
and "Show the real error". Holes:

1. The fix leaves the test failure possible under a >10 s stall. The
   report says so. It must not be presented as closing #1527 as a flake
   fix. Say that the failure stays, now with the real reason.
2. The deadline variant fails after the invitation has been committed,
   only because the pre-commit work used up the shared 10 s budget
   (edge.go:157, 255-271). The report calls the atomic accept+register
   "optional". Retrying the link does recover (the second attempt finds
   the member by identity, edge.go:256), so I agree it is not required.
   Still, the owners should decide it, not have it dropped silently.
3. Wording: "pinnedHandshake has no banner" (report, step 4) is wrong
   as written. It has a BannerCallback (cli/edge.go:283-290). No banner
   was received.

## #1568: the cause holds

- Part 1: `measure` takes the edge on a tie and needs a strictly
  smaller relay time (home.go:117-121). The proxy delays every
  /v1/edge answer by 300 ms (proxy_test.go:93-95, regional_test.go:152).
  There is no re-measure for 10 min (home.go:84). A ≥300 ms stall in
  the relay's second GET picks the edge. That is confirmed in reading.
  I did not re-run SCRATCH_SLOW_RELAY.
- Part 2: `excluded` is cleared at every measurement (home.go:61-64),
  and the fixture answers PathRegionalInfo while refusing
  (regional_test.go:47-53). A new control session therefore picks the
  refusing relay again. Calling this a test fault is fair: the product
  documents this re-measure (home.go:46-48), and a client hand-off that
  fails falls back.

### Fix for #1568: holes

1. Part 1 misses tests with the same margin. The flag is "set by
   `carrying`", but `listRegionals` is also called directly by these
   tests:
   - `evil()` (carry_malicious_test.go:150) and :363. The `evil` tests
     wait on `serverAt(e.origin, ...)`, which is the evil relay against
     the edge's 300 ms.
   - TestRegionalRelayWithOriginPairs (carry_malicious_test.go:363-366),
     which waits on `serverAt(g.origin, ...)`.
   - connector_test.go:243 and universal_test.go:186.

   All keep the 300 ms margin under the proposed fix. Set the flag in
   `listRegionals` and opt out only TestServersChooseTheFastestRegionalRelay.
2. TestServersChooseTheFastestRegionalRelay (regional_test.go:164-209)
   is left with the very failure #1568 describes, three times:
   - a: near (0) against the edge (300 ms);
   - b: far (0) against the edge (300 ms);
   - after `near.stop()`: far against the edge again.

   The report exempts it and says nothing about it. Either say this
   test keeps a timing margin on purpose, or give it a measured reason
   for a wider margin.
3. The premise "only `secondAnswer` sends two /v1/edge GETs on one
   connection" holds per call, not per connection:
   - `FetchEdgeInfo` uses `noRedirect` (agent/session.go:135), which is
     http.DefaultTransport with keep-alive.
   - Each edge client keeps one keep-alive transport for its life
     (edgeclient.go:100-101, 167-180). It reads /v1/edge in StartLogin
     (login.go:50) and in RetiringNotice (retiring.go:36).

   No test that shares the setup does that twice on one client today
   (I grepped edgetest), so nothing fails now. But a later test would get
   an unexplained 503 "read edge metadata". Mark the server's
   measurement request itself rather than counting per connection, or
   note the constraint where the fixture flag is defined.
4. Part 2 is sound as proposed. The edge's probe closes idle
   connections after each probe (regionals.go:136), so the probe really
   sends one GET per connection and still sees the relay up. A
   re-enroll that lands between the observed departure and setting the
   flag is still possible. The window is small, and it should be named
   in the PR, not hidden.

## What the fix must do differently

- #1527: ship the banner and Warn log as proposed. State that the test
  can still fail under a 10 s stall, now with the reason shown. Raise
  the atomic accept+device decision with the owners explicitly.
- #1568 part 1: apply the flag in `listRegionals`, not only in
  `carrying`. Handle or explicitly justify
  TestServersChooseTheFastestRegionalRelay. Make the 503 rule
  independent of HTTP keep-alive reuse, or document that limit.
- #1568 part 2: as proposed.
