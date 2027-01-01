# Stop an idle server and start it again on a connection
If you operate a Cloudfield server, let your supervisor stop it safely and restart it when a member connects.

You supply both programs. Your supervisor calls a private socket on the
server host. On your self-hosted edge (the sign-in service and SSH relay),
[`--wake-socket`](edge.md#starting-a-server-for-a-connection) calls your
starter. Both sockets default off. Test the starter before allowing a stop.
The installed service uses `Restart=on-failure` and stays down after a clean exit.

## Turn the socket on

On the **server host**, use the unit from `cloudfield-server install`. File permissions
alone protect the socket. Have systemd recreate a private writable directory
on each start. This replaces any existing `lifecycle.conf` at this path.

```sh
sudo mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '[Service]\nRuntimeDirectory=cloudfield\nRuntimeDirectoryMode=0700\n' |
  sudo tee /etc/systemd/system/cloudfield-server.service.d/lifecycle.conf
sudo systemctl daemon-reload
systemctl cat cloudfield-server
```

Check for both `RuntimeDirectory` lines. Then set the quiet period and restart.

```sh
sudo cloudfield-server config set lifecycle-socket /run/cloudfield/lifecycle.sock
sudo cloudfield-server config set controller-sleep-after 30m
sudo systemctl restart cloudfield-server
sudo stat -c '%a %F' /run/cloudfield/lifecycle.sock
```

Expect `600 socket`. If the socket is missing, wait a few seconds and
repeat `stat`. If it stays missing, check `sudo journalctl -u cloudfield-server -n 30`.
Run the remaining commands on this host.

## Ask whether the server is ready

```sh
sudo curl -i --unix-socket /run/cloudfield/lifecycle.sock http://localhost/v1/ready
```

Wait for HTTP 200 and `{"ready":true}`. During session recovery you get
503 and `{"ready":false}`. With the socket enabled, the server waits for
recovery before joining the edge.

## Ask whether anything uses it

```sh
sudo curl -i --unix-socket /run/cloudfield/lifecycle.sock http://localhost/v1/idle
```

Look for `"sleepable":true`, even on HTTP 200. Polling doesn't count as use.
Read [busy reasons](#what-holds-a-server-awake) if the answer stays false.

## Stop the server

Arrange to restart by the returned `next_wake_at` even without a connection.
Only a running server releases unused session sandboxes after `run-release-after`.
The server blocks new work and checks again before accepting the stop.

```sh
sudo curl -i -X POST --unix-socket /run/cloudfield/lifecycle.sock http://localhost/v1/sleep
```

Expect HTTP 200 and `"sleeping":true`. Record the deadline. **Wait for exit
before detaching storage.** The response precedes final writes.

## Check the result

```sh
systemctl status cloudfield-server
sudo journalctl -u cloudfield-server -n 30
```

Look for inactive status, exit code 0 and
`server: stopping because nothing used it`. The socket disappears.

## Start it again

Have your starter run this by the deadline or on the first connection,
whichever comes first. Repeat the [readiness check](#ask-whether-the-server-is-ready).

```sh
sudo systemctl start cloudfield-server
sudo curl -i --unix-socket /run/cloudfield/lifecycle.sock http://localhost/v1/ready
```

If curl cannot connect, wait a few seconds and repeat the readiness check.
Check [startup errors](#recover) if the socket stays unavailable.

A successful sleep saves the quiet start time in `sleep-clock` in the data
directory. An unused restart, even for backup, can sleep immediately after
recovery. Other stops reset the clock.

## Response fields

| Field | How to use it |
| --- | --- |
| `ready`, `server_id` | Check recovery and server identity. |
| `idle`, `busy` | Nothing holds the server when idle. Otherwise read each reason. |
| `quiet_seconds`, `sleep_after_seconds` | Compare continuous idle time with the threshold (default 1800 seconds). Holds, member connections or calls starting or ending, and connector authorization restart the clock. |
| `sleepable` | Idle long enough to request sleep. |
| `active_since_start` | Something used this process since startup. |
| `next_wake_at` | Next sandbox release. `null` means no deadline. Use the sleep reply for scheduling. |
| `durable_mark` | Database modification time, database size and write-ahead log size. Sleep checkpoints the log before reading it. Writes within existing space may leave it unchanged. Shutdown can change it again. |

### What holds a server awake

| Check | What keeps `idle` false |
| --- | --- |
| Sessions | Awake, starting, waking, paused in memory, changing state, awaiting automatic wake after memory pressure, or still ending. Spares can stay eight hours after the last matching launch. |
| Sandboxes | A running member environment, attached terminal or unused sandbox due for release within two minutes. Stopped, absent or idle disk-saved sessions otherwise allow sleep. |
| Connections | Open clients, dashboard or connector calls, pending connector authorization or unexpired access. [Machine links](machines.md) alone allow sleep. |
| Pending work | Queued launches or subsessions, unanswered machine calls, questions with deadlines or unread mail awaiting a turn. |
| Automation | Any [schedule](teams.md#task-templates-and-schedules) or [web request trigger](web-requests.md), active watch, undelivered watch result or notice, pending digest, configured [Slack](slack.md) or `assistant-wake`. |
| Maintenance | Imminent update, reboot preparation or unreadable state. |

## Recover

| Result | Next action |
| --- | --- |
| Missing socket or connection refused | Run `sudo journalctl -u cloudfield-server -n 30`. Check startup errors and whether the server went back to sleep. |
| Startup fails with `server: lifecycle socket: <path> is not a socket` | Choose an unused path. Check that its parent exists and the service can write there. |
| Sleep returns 503 | Wait for recovery. |
| Sleep returns 409 with `quiet for 12m0s of 30m0s` or a hold | Leave the service running. Check idle again later. |
| `state unknown: <error>` | Resolve the reported read or checkpoint error. Idle and sleep checks run one at a time with a four-second check budget. Idle reports a hold, sleep refuses with 409. |
| `a client connected while the server prepared to stop` | Sleep returns 409 and waiting connections proceed. Retry calls that got `the server is stopping because nothing was using it; try again in a few seconds` or connector HTTP 503. A connection closed just after HTTP 200 can retry through the edge. |

To disable sleep on the server host, clear the socket and restart.

```sh
sudo cloudfield-server config set lifecycle-socket ""
sudo systemctl restart cloudfield-server
sleep 10
systemctl is-active cloudfield-server
sudo journalctl -u cloudfield-server -n 30 --no-pager
```

Check for `active` and read the latest logs for startup errors. On a
linked computer, run `cloudfield status` to check the server connection.
