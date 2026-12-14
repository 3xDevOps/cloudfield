# 1 · What Confirm meant

**All four ordinary dashboard conditions agreed, including both kinds of edit.** Each row links the before and after pictures at both widths, the list reading, the request, the receipt, history and delivered mail. Times below are the server's observation start on December 14, UTC. The picture revision was dcecb95 throughout.

| Test | Warning | Sent and recorded | Observed | Receipt and mail mark | Agreement |
|---|---|---|---|---|---|
| [Clean](clean.md) | None | dcecb95 clean | 10:10:57.669 | Neither | Yes |
| [Moved](moved.md) | Code moved | 47704fb clean | 10:11:06.939 | Both | Yes |
| [Uncommitted](dirty.md) | Uncommitted changes | dcecb95 dirty | 10:11:16.140 | Both | Yes |
| [Tracked file edit](tracked.md) | Uncommitted changes | dcecb95 dirty | 10:20:54.300 | Both | Yes |
| [Both](both.md) | Moved and uncommitted | 1932463 dirty | 10:11:25.116 | Both | Yes |
| [No reading sent](cli.md) | Code moved in the open tab | None via CLI | None | No CLI mark or mail line | CLI, history and mail agree. Dashboard Confirm and its receipt do not apply. |

The CLI test left an actual server read available. The CLI still recorded no checkout. A version 1 answer to version 2 exited 1, listed the current choices and ended with this hint.

```text
this question has 6 pictures, which a terminal cannot show; view them in Needs you in the Cloudfield dashboard (cloudfield gui)
```

The version 2 answer succeeded. The open tab said “This decision is no longer waiting for an answer.”

## Limits

[Within five seconds](fast.md), I committed e88a30a after the list read began at 10:11:43.051 and before forwarding Confirm's list request at 10:11:44.750. The old clean reading survived. All five views agreed with it, even though the actual checkout had moved. One answer went through without a warning.

[Over 60 seconds](old.md), the last successful list response was at 10:12:10.896. Chromium aborted the pre-Confirm read at 10:13:14.231. The dashboard sent 5aebcda at 10:13:14.244, 63.348 seconds after that last response. **The five views diverged.** I saw the warning and the request carried the moved revision. HTTP 200 returned answered. The screen said “Answer sent to the session” and “Could not read what needs you” with “Failed to fetch”. The old question still appeared. History showed B with no checkout, observation or mark. Mail named the picture revisions with no stale line. This is the documented expiry limit.

## 2 · Retry

[Retry](retry.md) preserved the original attempt. Chromium blocked the first send. After a commit, the refreshed screen warned about b323877 and still offered Retry. Retry sent the original dcecb95 without dirty, with the same key. One reply arrived. The receipt, stored dcecb95 and mail matched the first screen. None carried the warning visible at Retry.
