# Board setup and attempts

I used two fresh two-member instances. Assistant was off. Each session ran mock in Enhanced mode. The launch order and setup matched the [first board proof](../../proof/B/README.md).

| Session | Action |
|---|---|
| Build weekly insights | cloudfield-internal ask --owner --body 'Which chart should we use?' --option a=Bars --option b=Lines --default a --idempotency-key test-plain |
| Test workspace filters | cloudfield-internal report --outcome success --summary Filters-tested |
| Polish the search field | cloudfield message "$session" 'go quiet' |
| Add keyboard shortcuts | cloudfield close "$session" --outcome merged |

The first two commands ran inside their respective mock containers. The last two used the helper's cli. The browser opened Home, the session owner filter, bob, Everyone, the session list on phone, Lanes, the board's Answer action and a plain card. The phone answered Bars. I opened Past questions for the result. The desktop used a separate visit after the phone answered.

```sh
BOARD=1 $H drive "$R" /tmp/p2/launch.ts --label four
TAG=proof $H drive "$R" /tmp/p2/board.ts --label proof --viewport desktop
TAG=proof $H drive "$R" /tmp/p2/board.ts --label proof --viewport phone
TAG=proof $H drive "$R" /tmp/p2/plainpast.ts
```

For the base I used the same sequence with base in place of proof.

## Setup failures

The first attempt to start the next development terminal before the last drive exited hit the four-shell capacity limit. I waited for the previous drive to finish and started the next job. I did not stop another session.

```text
dev.terminal.start: scheduler: shell limit reached: the agent has 4 shells running in this session; stop one to start another [cloudfield error -32003]
```

On proof the test wrapper tried to parse combined stdout and stderr from the report command as a single JSON result. It stopped with this error.

```text
json.decoder.JSONDecodeError: Expecting value: line 1 column 1 (char 0)
```

I checked cloudfield sessions before continuing. Test workspace filters was already Finished: review. I left the report intact and ran the last two setup commands. On base I specified --idempotency-key proof-filters for the mock report.

On the first phone drive the Finished group was collapsed. [The failed wait](board-attempt.png) shows why the merged task was absent from the visible list. The second drive waited for the Working task instead. I used the same revised wait for the base.

```text
drive failed: waitFor: Timeout 8000ms exceeded.
Call log:
  - waiting for getByRole('main').getByText('Add keyboard shortcuts', { exact: true }).first() to be visible
```
