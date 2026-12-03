# Lead's decisions on the step 3 design

1. Enrollment time (design PR 3): approved as designed. Batched, at most
   hourly per server; a change of origin or build is written at once.
2. Client-connect writes (`UseDevice` twice, `RecordReach` taking the
   write lock for an existing pair): out of scope for step 3. It is plan
   step 14. Do not change them. The measurement records those cells as
   they are.
3. Refusing after the server's hello is early enough.
4. The busy refusal (design PR 4) applies to enrollments only. Client
   connects, sign-in pages and every other write keep today's behaviour.
5. Indexes by server and by device are approved. Account deletion and the
   unclaimed-server check may stay full scans.
6. The hosted edge's CPU count, disk and whether it records origins are
   not known. Every pull request must be correct with origins recorded
   and without.

The owner's approved wording for step 3: "One writer connection and a
separate read pool; no write when a reconnecting server's name, owner and
directory are unchanged, compared outside the write lock, and the
enrollment-time write made rarer; refuse early and fast when the queue is
long; do not close a control connection because its directory could not
be stored within 10 s; connections indexed by server."

Regional relays belong to another session. Do not change
`internal/edge/regional`, `internal/edge/agent/relay.go`,
`internal/edge/agent/home.go` or the hand-off and `carried` logic in
`internal/edge/relay` beyond what your section needs, and say in your
return message exactly which relay-side lines you touched.
