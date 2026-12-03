# Regional relay tests: #1527 and #1568

Checked at origin/main 9e719b088. Line numbers are main's.

---------------------------------------------------------------------
## #1527 "ssh: unable to authenticate" right after the invitation was accepted
---------------------------------------------------------------------

### Still real today

Yes. `git log -15 -- internal/edge/edgetest internal/sshd/edge.go` shows
no change to the join path since the issue (b851ba658). #1550
(792087891, merged today) only moved the hand-off baseline and added the
failed-attach count; it does not touch the join, and the failure is now at
carry_test.go:281 (was 278). No open or merged PR names #1527.

### Cause (steps with file:line)

Bob's join runs `h.join` (harness_test.go:1264) -> `cli.Link` -> `DialJoin`
(cli/edge.go:189): one edge dial, one SSH handshake with user
`join:<invitation>:<secret>...`, key = Bob's device key.

On the server:

1. `edgeConfig.VerifiedPublicKeyCallback` (sshd/edge.go:154-160) starts
   `authCtx` with `authTimeout` = 10 s (sshd/server.go:63) and calls
   `admitEdge`.
2. `admitEdge` (sshd/edge.go:250): `GetMemberByIdentity` -> not found ->
   `edgeInvitee` (edge.go:396) -> `joinedInvitation` -> `acceptInvitation`
   (edge.go:523) commits the invitation (store/identity.go:420) and logs
   `sshd: edge invitation accepted` (edge.go:537). This is the last line
   the issue shows.
3. Back in `admitEdge`, more store work with the same `authCtx`:
   `edgeDevice` (edge.go:263 -> 562: `GetDeviceByCredential`,
   `RegisterDevice` = `BEGIN IMMEDIATE` + insert, store/device.go:107),
   `deviceRefusal` (edge.go:267), `TouchDevice` (edge.go:270,
   store/device.go:401).
4. Any error in step 3 is a plain error: `fmt.Errorf("sshd: edge device:
   %w", err)` (edge.go ~580) or `"sshd: edge auth: %w"` (edge.go:271).
   Only `*ssh.BannerError` values carry a refusal to the client
   (`refusal`, edge.go:211); a plain error makes x/crypto/ssh send a bare
   USERAUTH_FAILURE. The client's `pinnedHandshake` (cli/edge.go:275-307)
   has no banner, so it prints exactly
   `ssh: unable to authenticate, attempted methods [none publickey], no
   supported methods remain`.
5. The server logs nothing: `serveConn` drops the handshake error
   (sshd/server.go:675-678 `if err != nil { return }`).

The errors step 3 can return after a successful accept are store errors
only (the device is new and `Registered` under account policy, so
`deviceRefusal` admits it; `RegisterDevice`'s ErrNotFound cannot happen
because the identity was just bound in the same DB): `context deadline
exceeded` once `authCtx`'s 10 s have passed since step 1, or
`SQLITE_BUSY` after `busy_timeout(5000)` (store/sqlite.go:59) if another
writer holds the lock for 5 s. In the issue's runs the same process also
showed `no handshake within 10s` on a data-socket dial (AttachDeadline
10 s, edge/proto/limits.go:31), i.e. 10 s stalls of the process under
`-race`, GOMAXPROCS=1, one shared CPU at load 20-60: the 10 s `authTimeout`
expiring between step 2 and step 3 is the matching stall. Which of the two
errors it was in the issue's run cannot be read back, because of step 5.

A person can hit it: any server whose SQLite write lock is held for over
5 s, or whose process stalls past 10 s, between accepting and registering
the device. They see a failed join with no reason, the invitation is
already used, and the server log is silent. Running the same join link
again succeeds (step 2 then finds the member by identity), so the harm is
the hidden error, not a lost membership.

The 504 failure in the same issue ("server did not attach (HTTP 504)"
after `attach data socket ... no handshake within 10s`) is the server's
data-socket dial not finishing its WebSocket handshake within
`AttachDeadline` (10 s, agent/relay.go:97, session.go:179) on that
machine; the edge reports it as 504 with the real reason. I did not
reproduce it and found no fault in it beyond the stall.

### Evidence

Ran (scratch worktree of origin/main, now removed; diff kept at
/tmp/lead/scratch/relay/scratch.diff, script stall.sh):

Scratch change in `admitEdge`, after the `edgeInvitee` result check and
before `edgeDevice` (sshd/edge.go:262):

```go
if invitation != "" && os.Getenv("SCRATCH_STALL") != "" {
	<-ctx.Done() // stands in for a store stall past authTimeout
}
```

`go test -c` (no -race), then
`edgetest.test -test.run '^TestRegionalRelayThatRefusesConnections$' -test.count 2`:

- without SCRATCH_STALL: 2 of 2 pass.
- with SCRATCH_STALL=1: 2 of 2 fail, each with the issue's exact pair:

```
INFO sshd: edge invitation accepted invitation=inv-9zd6bp2nmw member=mem-... role=collaborator provider=github subject=1002
carry_test.go:281: bob joins jm6w...: ssh handshake with jm6w....edge.aether.invalid: ssh: handshake failed: ssh: unable to authenticate, attempted methods [none publickey], no supported methods remain
```

and no server log line about the refusal in between. This proves the
path (accept, then a store error from the expired auth context, gives
exactly this message and nothing in the log); it does not prove which
stall happened in the issue's run (step 5 hides it). Read only: the store
code, x/crypto banner behaviour as used by `refusal`/`pinnedHandshake`.

### Test fault or product fault

Product fault (the failure mode). The test found a join that can fail
after it consumed the invitation, with the real error hidden from the
person and from the server log, against CLAUDE.md's "Show the real
error". The trigger (a 10 s stall) is load; the test cannot avoid it and
should not.

### Proposed fix

`fix(sshd)`, owner: the edge/sshd sessions.

1. internal/sshd/edge.go, `edgeConfig.VerifiedPublicKeyCallback`: turn a
   non-banner error from `admitEdge` into a refusal banner carrying the
   error text, as `claimRefusal` (edge.go:216-226) already does for claims
   with `RefusedClaimFailed` + `Detail`; add a kind such as
   `RefusedAdmitFailed` in internal/edge/proto/refused.go with its
   message, and log the error at Warn with member/device ids. The client
   then shows e.g. "the server could not admit this device: sshd: edge
   device: ... context deadline exceeded".
2. Optional, for the half-done state: register the device in the same
   transaction as `AcceptInvitation` (or accept only after the device is
   recorded), so a failed join leaves the invitation open. Not needed for
   the test, since a retry already works.

Neither change makes the test pass under a >10 s stall; it makes the
failure say why. No test change and no longer timeout is proposed.

### How to prove it

- Scratch (fails every time on old code, must show the banner with the
  fix): the `<-ctx.Done()` insertion above; with the fix the test still
  fails but the error names `context deadline exceeded` via the refusal,
  and the server logs a Warn line. Better, a unit test in internal/sshd:
  an IdentityStore whose `RegisterDevice` returns an error after
  `AcceptInvitation` succeeds; assert the client error is an
  `*edgeproto.Refused` with the store error in Detail.
- Volume (quiet machine, slow VM test so 30 runs):
  `go test -race -c -o /tmp/edgetest.test ./internal/edge/edgetest && GOMAXPROCS=1 taskset -c 0 /tmp/edgetest.test -test.run '^TestRegionalRelayThatRefusesConnections$' -test.count 30`
  expect 0 failures on a quiet machine before and after (the flake needs
  a 10 s stall).

### Not known

- Which store error the issue's run hit (deadline or SQLITE_BUSY), and
  what stalled the process for 10 s; the server does not log it.
- Whether older clients render an unknown `Refused` kind usefully
  (`ParseRefusedBanner` accepts any non-empty kind, refused.go:261; the
  rendering of an unknown kind I did not read).

---------------------------------------------------------------------
## #1568 300 ms measurement margin; server re-enrolling mid-test
---------------------------------------------------------------------

### Still real today

Yes, both parts, at 9e719b088. No commit since #1550 touches
regional_test.go, proxy_test.go, carry_test.go or agent/home.go; no open
or merged PR names #1568.

### Cause (steps with file:line)

Part 1, setup picks the edge (27 tests share it; 20 call sites of
`listRegionals`/`carrying`):

1. `listRegionals` sets `h.proxy.infoDelay = 300ms` (regional_test.go:152);
   the proxy sleeps that long before every `/v1/edge` answer
   (proxy_test.go:93-95). The relay fixture answers its info at once
   (regional_test.go:47-48, delay 0).
2. On each new control session the agent starts `chooseRegional`
   (agent/session.go:389), which measures once (home.go:66) and then
   waits `homeInterval` = `RegionalMeasureInterval` = 10 min
   (proto/limits.go:64, home.go:84).
3. `measure` (home.go:93-127) times the edge and the relay concurrently;
   `secondAnswer` (home.go:136-178) takes wall-clock time for the second
   GET. The edge wins when relay.Took >= edge.Took (home.go:120).
4. Any stall of >= ~300 ms in the relay's second request (goroutine not
   scheduled, GC under -race, loaded CPU) makes the edge win; the next
   measurement is 10 min away, so `serverAt` -> `chosen` -> `waitRegional`
   (carry_test.go:34-51, regional_test.go:86) fails after `eventually`'s
   20 s at carry_test.go:260.

Part 2, re-enroll returns to the refusing relay:

1. After the server left the relay (carry_test.go:267-273), anything that
   ends the control session (a 10 s write timeout, agent.go:75; 60 s
   without traffic, ControlIdleTimeout proto/limits.go:55; an edge
   restart) makes the agent connect again; the new session runs a new
   `chooseRegional` (session.go:389) with an empty `excluded` (it is per
   session, and cleared at home.go:61-64 anyway).
2. The fixture still answers `/v1/regional` info while `refusing` is set
   (regional_test.go:47-53 only refuses other paths), so the relay wins
   again and the server sends `Home{RegionalRelay: relay}`; the edge counts
   it there again.
3. Bob's join or dial is legally handed to the relay (hand-off counted),
   the relay refuses, the server's attach fails (failed-attach count 2),
   and the test fails at carry_test.go:284 or :287. This is the product's
   documented behaviour ("left out until the next measurement, which
   measures it again", home.go:46-48, relay.go:94-96).

### Evidence

Ran (same scratch worktree and script s1568.sh, binary without -race):

- Baseline, `-test.count 2`: 2/2 pass.
- Part 1 scratch: in the relay fixture's info branch
  (regional_test.go:48) add `time.Sleep(350*time.Millisecond)` when
  `SCRATCH_SLOW_RELAY` is set. 1/1 fails:
  `carry_test.go:260: server ... choosing http://127.0.0.1:44259: still chose "", times [{...46389 Took:301.836716ms} {...44259 Took:350.788328ms}] after 20s`
  (the issue saw the same shape: edge 302 ms, relay 311 ms).
- Part 2 scratch: right after `handoffs := ...` (carry_test.go:279) call
  `h.proxy.closeLinks()` and wait until `h.regional(g.origin).Servers == 1`
  when `SCRATCH_REENROLL` is set. 2/2 fail at the hand-off check
  (`carry_test.go:293: 1 hand-offs to a relay the server left`, line 284
  on main), after the log shows `regional relay chosen ... regional_relay=http://127.0.0.1:45051` a second time.

Read only: the trigger frequencies of a real re-enroll in CI (the issue
reports 0 of 749 failed-job logs).

### Test fault or product fault

Test fault, both parts. Part 1: the fixture makes the relay the choice by
a 300 ms wall-clock margin measured once per 10 min. Part 2: the product
re-measures on every new session by design; the fixture keeps the
refusing relay measurable, so a legal re-enroll breaks the test's
counts.

### Proposed fix

`test(edge)`, internal/edge/edgetest only.

Part 1 (regional_test.go, proxy_test.go): make the edge lose the
measurement by an event, not a margin. While a new `edgeUnmeasured` flag
on the proxy is set (by `carrying`, not by
`TestServersChooseTheFastestRegionalRelay`, which tests the timings
themselves), the proxy answers 503 to the second `/v1/edge` GET on one
connection. Only `secondAnswer` sends two on one connection; the trust
fetch (agent/trust.go:23) and the client (edgeclient.go:341) send one, so
they are unaffected. `measure` then takes the relay as the only origin
that answered (home.go:119-121). Count requests per connection with the
proxy server's `ConnContext`. If the owners prefer the issue's direction
(hold the edge's answer until the relay's was read), note that it still
compares wall clocks: holding the edge's second answer until the relay's
measurement connection closes (fixture `ConnState` StateClosed) is
ordered only if the edge's second request started no later than the
relay's, which nothing guarantees.

Part 2 (regional_test.go, carry_test.go): once the test has seen the
server leave (carry_test.go:267-273), set a fixture flag that refuses
server measurements: answer 503 to the second `/v1/regional` GET on one
connection. The edge's probe (relay/regionals.go:132-138, one GET per
connection) still finds the relay up, so the test still checks that the
edge carries the connection because the server reported no relay, not
because the relay is down. A re-enroll then measures the relay as failed
and stays off it.

### How to prove it

- Scratch changes above (in /tmp/lead/scratch/relay/scratch.diff): with
  the fix, SCRATCH_SLOW_RELAY and SCRATCH_REENROLL runs pass; on main they
  fail every time (1/1 and 2/2 here).
- Volume on a quiet machine (slow VM-free test but ~13-30 s each, so 30):
  `go test -race -c -o /tmp/edgetest.test ./internal/edge/edgetest && GOMAXPROCS=1 taskset -c 0 /tmp/edgetest.test -test.run '^TestRegionalRelay' -test.count 30`
  and the whole package once under -race with `-cpu 1` to cover the 27
  shared-setup tests.

### Not known

- Whether a real re-enroll ever happened in CI during this test; the
  issue reports none in 749 failed-job logs.
- Whether other tests sharing `carrying` rely on the edge's measured
  time being a success (I read only TestServersChooseTheFastestRegionalRelay,
  which checks `Times[0].Took >= 300ms` and would keep the old fixture).
