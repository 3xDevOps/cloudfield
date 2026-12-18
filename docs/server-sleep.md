# Stop an idle server and start it again on a connection

A Cloudfield server normally runs all the time. With the two options on this
page it can stop while nobody uses it and be started again by the first person
who connects. Both are off by default, and neither does anything without a
program of your own beside it:

- `lifecycle-socket` on the server opens a local socket. A supervisor on the
  same machine asks it whether the server may stop, and the server stops
  itself only when it answers yes.
- `--wake-socket` on a self-hosted [edge](edge.md) calls a program on the
  edge's machine when a member connects to a server that is not running
  ([Starting a server for a connection](edge.md#starting-a-server-for-a-connection)).

Cloudfield ships neither the supervisor nor the program that starts servers.

## Turn the socket on

```sh
sudo cfd-server config set lifecycle-socket /run/cloudfield/lifecycle.sock
sudo cfd-server config set controller-sleep-after 30m
sudo systemctl restart cloudfield-server
```

The directory must exist and the server's user must be able to write to it.
The socket is created with mode `0600` and removed when the server stops; file
permission is its only access control, so keep the directory private. A path
that exists and is not a socket stops the start with
`server: lifecycle socket: <path> is not a socket`.

With the socket on, the server joins its edge only after it has recovered the
sessions from before the start, so a connection the edge held for the start is
never sent to a server that cannot serve it yet.

The unit `cfd-server install` writes has `Restart=on-failure`, so a server
that stops itself stays stopped until something starts it.

## Ask whether the server is ready

```sh
sudo curl --unix-socket /run/cloudfield/lifecycle.sock http://localhost/v1/ready
```

`200 {"ready":true}` once the sessions from before the start are recovered,
`503 {"ready":false}` before.

## Ask whether anything uses it

```sh
sudo curl --unix-socket /run/cloudfield/lifecycle.sock http://localhost/v1/idle
```

```json
{"ready":true,"server_id":"k7on7spfdny6am3hw27tzz4zzq","idle":false,"sleepable":false,
 "busy":["1 session is awake"],"quiet_seconds":0,"sleep_after_seconds":1800,
 "active_since_start":true,"next_wake_at":null,"durable_mark":"18f254337360996f-214000-0"}
```

| Field | Meaning |
| --- | --- |
| `idle` | Nothing holds the server now |
| `busy` | What holds it, one line each; empty when idle |
| `quiet_seconds` | How long it has been idle without a break |
| `sleepable` | Idle, and `quiet_seconds` has reached `sleep_after_seconds` |
| `active_since_start` | Something used the server since this process started |
| `next_wake_at` | Always `null`: a server with work that falls due later does not stop |
| `durable_mark` | Changes whenever the database is written |

The request changes nothing and is never counted as use.

### What holds a server awake

Anything in this list keeps `idle` false. Anything the server cannot read
counts as a hold and is reported as `state unknown: <error>`.

- A session that is awake, starting, waking, or paused in memory; a spare
  session; a running member environment; an attached terminal. A session whose
  sandbox is stopped, saved to disk or gone holds nothing. Spare sessions are
  kept for up to 8 hours after the last launch of their kind.
- An open client connection or dashboard or connector call. Links from
  [other machines](machines.md) are not clients.
- A launch or subsession waiting to start, a session end that has not
  finished, or a call to another machine without an answer.
- Any [schedule](teams.md#task-templates-and-schedules), any watch that is still checked, and any open
  question with a deadline.
- Any [connector](connectors.md), [Slack](slack.md) once set up, and
  `assistant-wake`.
- A server update about to apply, or a reboot being prepared.

The quiet period restarts when a hold ends, and when a member's connection or
call begins or ends.

## Stop the server

```sh
sudo curl -X POST --unix-socket /run/cloudfield/lifecycle.sock http://localhost/v1/sleep
```

The server first refuses new starts, connections and calls, then checks the
list above again, so nothing begins between the check and the stop.

- `200 {"sleeping":true,"next_wake_at":null,"durable_mark":"..."}`: the
  database's write-ahead log has been written into the database, and the
  server now stops as it does on `systemctl stop`, with exit status 0. The
  answer is consent to stop, not proof that it has: wait for the process to
  exit before you detach its disk.
- `409 {"sleeping":false,"busy":[...]}`: something holds it, or the quiet
  period is not over (`quiet for 12m0s of 30m0s`). The server serves as
  before.
- `503`: not ready yet.

The checks of one request take at most 4 seconds; past that the answer is a
`409` with a `state unknown` line. So is a request whose `durable_mark` the
server cannot read from the database's files.

A client that connects while the request is being answered is refused and
retries; a call in that window fails with `the server is stopping because
nothing was using it; try again in a few seconds`.

## Start it again

Start the service. A stop by `POST /v1/sleep` stores when the quiet period
began in `sleep-clock` in the data directory, and the next start continues
that clock: if nothing uses the server after such a start, for example one
made only to take a backup, `POST /v1/sleep` succeeds as soon as the server
is ready. A start after any other stop counts from its own beginning.

## Check the result

After a `200`, `systemctl status cloudfield-server` shows the service
inactive with status 0, and the journal's last lines include
`server: stopping because nothing used it`.

## Recover

To keep a server running, unset the option and restart:

```sh
sudo cfd-server config set lifecycle-socket ""
sudo systemctl restart cloudfield-server
```
