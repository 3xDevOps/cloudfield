# How often will pictures go out of date?

I would expect few warnings when a person answers immediately after the last clean capture, and frequent warnings when the agent keeps committing while the question waits. I cannot give a defensible percentage across real sessions. The mock makes no commits in a normal pong turn. These tests deliberately changed the same checkout, so they do not sample ordinary developer behavior.

| Observed condition | What a person saw | What the session received |
|---|---|---|
| Clean capture, unchanged checkout | No warning | C2 and C3 recorded the original checkout. Neither was marked stale. |
| First commit during Confirm, inside the five-second reuse window | No warning | C12 accepted the old reading once. |
| Different clean HEAD observed before answer | Warning, Confirm still available | C6 and the C8 winner were both marked out of date. |
| Same HEAD with an uncommitted mock edit | No warning | C6 recorded a dirty checkout and marked it out of date. |

A rough conditional estimate for this setup is close to zero warnings if nothing moves, close to one warning per review if a different clean HEAD is visible on the next fresh list read. Both observed dirty flags and missing observations complicate any estimate based on visible warnings alone. The server can reuse a reading for five seconds and accepts an observation up to 60 seconds old for the record. Only verified, unexpired pictures count. The result depends on when the person opens or refreshes the decision, how long the question waits, and whether the checkout is clean. The capture cannot establish what revision a separate preview server actually rendered.
