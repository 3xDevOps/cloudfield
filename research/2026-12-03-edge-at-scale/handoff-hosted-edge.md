# Handoff: readings and practice on the hosted edge

Written 2026-12-03 for the owner's local agent, which has a shell on the
hosted edge's host. It carries out steps 1 and 2 of
[`engineering/plans/2026-12-03-edge-at-scale.md`](../../engineering/plans/2026-12-03-edge-at-scale.md)
(section 2, the table; section 7, the readings). Follow it top to bottom.

Every command, path, flag, variable, unit and metric below comes from this
repository; the file and line are beside it, so you can check them before
you run anything. Plain system tools used only to read or count (`wc`,
`awk`, `sort`, `uniq`, `df`, `du`, `tail`, `tr`, `date`, `time`, `ls`,
`grep`), and `mktemp -d` with `rmdir` for scratch directories, are not
cited.
Where the repository does not say how, the text says "the operator's
choice" and gives the requirement instead of a command.

## 1. Before you start

- **What this is.** Cloudfield's edge (`aether-edge`) is the one process
  that signs people in with GitHub and relays SSH between their clients
  and their servers ([docs/edge.md](../../docs/edge.md), "How it works").
  The hosted edge is the one the project runs. This handoff measures it
  (part A) and makes its operation safer without new code (part B).
- **Part A only reads, with three exceptions.** A6 writes 800 KiB to a
  scratch file and removes it. A4 takes a backup copy of `edge.db`, which
  the edge allows while it runs (`docs/edge.md:2001-2003`); in the
  Compose form `backup -` first writes a full copy into
  `<data dir>/backups` and removes it after
  (`cmd/aether-edge/data.go:117-120`, `:160-185`). A13's operator
  commands open the live `edge.db` for writing, as every operator
  command does, and only list (`cmd/aether-edge/admin.go:19-23`,
  `:120-157`).
- **Part B changes configuration on the edge's host.** Each step says
  whether it restarts anything. None restarts the edge. An edge restart
  drops every relayed connection and every server's control connection
  (plan section 1, item 2), so a step that would need one is not in this
  handoff.
- **Nothing here needs a new release**, a promotion or a channel change.
- **Nothing leaves the host but numbers.** Send the liaison counts,
  sizes and times only: no account names, logins, emails, host names,
  addresses, server ids, fingerprints of anything but the edge key, keys
  or tokens.
- If the updater runs while you work (04:00 UTC plus up to an hour,
  `packaging/systemd/aether-edge-update.timer:8-10`), wait for it to end.
  Never stop `aether-edge-update.service`: a stopped run rolls its switch
  back (`packaging/systemd/aether-edge-update.service:19-21`,
  `docs/edge-retire.md:1093-1094`).

### 1.1 Which form the edge runs in

The repository documents two forms and does not say which the hosted edge
uses. These checks only read.

```sh
systemctl is-active aether-edge.service
sudo docker ps --filter name='^aether-edge$' --format '{{.ID}} {{.Image}} {{.Status}}'
```

(`docs/plans/2026-11-27-retire-onaether-runbook.md:165-166`.)

- **Compose form**: `inactive`, then one line with
  `ghcr.io/3xdevops/aether-edge@sha256:<digest>`. The edge runs from
  `/opt/aether-edge/compose.yaml` (`docs/edge.md:2082-2091`). Confirm the
  data directory:

  ```sh
  sudo docker inspect aether-edge --format '{{range .Mounts}}{{.Type}} {{.Source}} {{.Destination}}{{println}}{{end}}'
  ```

  (`docs/plans/2026-11-27-retire-onaether-runbook.md:263`.) The line
  ending in `/var/lib/aether-edge` names `<data dir>` on the host:
  `/opt/aether-edge/data` with the shipped file
  (`packaging/edge/compose.yaml:44`). Use the path it prints everywhere
  below.
- **systemd form**: `active` and no container line. The unit is
  `aether-edge.service`, its settings come from
  `/etc/aether-edge/aether-edge.env`
  (`packaging/systemd/aether-edge.service:12`).

Anything else: stop and tell the liaison; the steps below do not apply as
written.

**What the running edge was started with.** Read it from the running
process, not from the files, which may hold edits not yet applied. The
`grep -o` lines print setting names only, never values (an ACME setting
holds an email address, and one setting can hold the GitHub secret
inline, `docs/plans/2026-11-27-retire-onaether-runbook.md:234-235`); the
other lines print only the data directory and the metrics listener:

```sh
# systemd form
systemctl show aether-edge.service -p MainPID -p ExecStart -p EnvironmentFiles
sudo tr '\0' '\n' < /proc/<pid>/environ | grep -oE '^(AETHER|CLOUDFIELD)_EDGE_[A-Z_]+='
sudo tr '\0' '\n' < /proc/<pid>/environ | grep -E '^(AETHER|CLOUDFIELD)_EDGE_(DATA|METRICS_LISTEN)='
systemctl is-active nginx
ls -l /etc/nginx/conf.d/aether-edge.conf
# Compose form
sudo docker inspect aether-edge --format '{{.Config.Image}} {{.Path}} {{json .Args}} traefik.enable={{index .Config.Labels "traefik.enable"}}'
sudo docker inspect aether-edge --format '{{range .Config.Env}}{{println .}}{{end}}' | grep -oE '^(AETHER|CLOUDFIELD)_EDGE_[A-Z_]+='
sudo docker inspect aether-edge --format '{{range .Config.Env}}{{println .}}{{end}}' | grep -E '^(AETHER|CLOUDFIELD)_EDGE_(DATA|METRICS_LISTEN)='
```

(`<pid>` is the `MainPID` the first line prints; `docker inspect ...
.Path ... .Args` as in `docs/plans/2026-11-27-retire-onaether-runbook.md:230`.)
The edge uses `CLOUDFIELD_EDGE_<NAME>` when it is not empty, else
`AETHER_EDGE_<NAME>` (`docs/plans/2026-11-27-retire-onaether-runbook.md:238-240`).
Stop and tell the liaison, because a flag or another directory would
override what the steps below assume, when:

- systemd: `ExecStart`'s `argv[]` is anything but
  `/usr/local/bin/aether-edge serve` (the unit passes no flags,
  `packaging/systemd/aether-edge.service:9-11`), or `EnvironmentFiles`
  does not name `/etc/aether-edge/aether-edge.env`;
- Compose: the arguments are anything but `["serve"]`
  (`docs/plans/2026-11-27-retire-onaether-runbook.md:242-243`), or a `DATA`
  setting is printed (the data directory must be the mount above).

Then fix two values for the rest of this handoff:

- `<data dir>`: Compose, the mount above. systemd, the `DATA` value in
  effect, else `/var/lib/aether-edge` (`docs/edge.md:1159`); check that
  the running process has that database open, or stop:
  `sudo ls -l /proc/<pid>/fd | grep -c '<data dir>/edge.db$'` prints 1 or
  more.
- `<metrics>`: the `METRICS_LISTEN` value in effect, else
  `127.0.0.1:9464` (`docs/edge.md:1160`).

`sudo -u aether-edge` does not read the unit's environment file, so in the
systemd form every `aether-edge` command below names `--data <data dir>`
or `--metrics-listen <metrics>` itself (`cmd/aether-edge/options.go:459-463`,
`:489-494`). In the Compose form `docker exec` runs with the container's
environment.

Which proxy is in front, from the names printed:

- `PROXY_LISTEN` set: a reverse proxy is in front (`docs/edge.md:964-967`).
  Under systemd that is nginx when `/etc/nginx/conf.d/aether-edge.conf`
  exists (`docs/edge.md:1833-1843`); in Compose it is Traefik when the
  label prints `traefik.enable=true`
  (`packaging/edge/compose.yaml:45-53`, `docs/edge.md:2085-2091`).
- `PROXY_LISTEN` absent and `ACME_EMAIL` set: no proxy, the edge holds its
  own certificates (`docs/edge.md:996-1000`).

Whether the updater is installed (Compose form only: it updates an edge
that runs in Docker Compose, `docs/edge.md:2063-2066`):

```sh
systemctl is-enabled aether-edge-update.timer aether-edge-update-recover.service
```

(`docs/plans/2026-11-27-retire-onaether-runbook.md:193`.) Two `enabled`
lines: it is. Write down: form, proxy, updater yes or no.

## 2. Part A: readings (plan section 7)

All read-only except A6, the backup copy of A4 and the operator commands
of A13 (section 1). Run at a quiet hour; A6 and A4 touch the data disk.
`<data dir>` and `<metrics>` are the values fixed in 1.1.

### A1. Host size and provider

```sh
nproc
free -m
```

(plan section 7, row "Provider".) From the provider's console, which only
the owner can open: provider, plan, monthly transfer allowance, last
bill's total and its transfer line. Write down: CPUs, total memory MiB,
provider, allowance, bill.

### A2. Metrics: servers, connections, bytes, budget state

systemd form (`docs/plans/2026-11-15-cloudfield-rename.md:1045-1047`):

```sh
curl -s http://<metrics>/metrics | grep -E '^aether_edge_(servers\{|splices |carried_connections|egress_month_bytes|throttled |relayed_bytes_total)'
```

Compose form: the image has no shell or `curl`, so run the host's `curl`
in the container's network namespace
(`docs/plans/2026-11-27-retire-onaether-runbook.md:570-576`):

```sh
sudo nsenter -t "$(sudo docker inspect -f '{{.State.Pid}}' aether-edge)" -n \
  curl -q -sS --noproxy '*' --max-time 10 http://<metrics>/metrics |
  grep -E '^aether_edge_(servers\{|splices |carried_connections|egress_month_bytes|throttled |relayed_bytes_total)'
```

The metric names are in `cmd/aether-edge/metrics.go:295-322` and
`:369-373`. `aether_edge_carried_connections{relay="..."}` exists only
while regional relays are listed; its label is a host name, so report
the sum across lines, not the lines.

Write down, at the time you read them (UTC):

| Metric | Means |
| --- | --- |
| `aether_edge_servers{state="claimed"}`, `{state="unclaimed"}` | Servers holding a control connection now |
| `aether_edge_splices` | Relayed connections the edge itself carries now |
| sum of `aether_edge_carried_connections` | Connections regional relays carry now (`docs/edge.md:1743-1748`) |
| `aether_edge_egress_month_bytes` | Bytes relayed this UTC month, relays included (`docs/edge.md:1964-1976`) |
| `aether_edge_throttled` | 1 when the egress budget is spent |
| `aether_edge_relayed_bytes_total` | Bytes since the edge last started; note how long ago that was (A9) |

Take A2 three times: a weekday working hour, a weekday night, a weekend
afternoon. Peaks matter more than one sample.

A quicker cross-check that needs no `curl`
(`cmd/aether-edge/metrics.go:162-166`, `scripts/edge-update.sh:329-332`):

```sh
sudo docker exec aether-edge aether-edge healthcheck --ready --json | jq '.servers'   # Compose
sudo -u aether-edge aether-edge healthcheck --metrics-listen <metrics> --ready --json | jq '.servers'   # systemd
```

### A3. Egress budget setting

From the running process, as in 1.1:

```sh
sudo tr '\0' '\n' < /proc/<pid>/environ | grep -E '^(AETHER|CLOUDFIELD)_EDGE_EGRESS_BUDGET='                                                  # systemd
sudo docker inspect aether-edge --format '{{range .Config.Env}}{{println .}}{{end}}' | grep -E '^(AETHER|CLOUDFIELD)_EDGE_EGRESS_BUDGET='   # Compose
```

(`docs/edge.md:1163`, `packaging/edge/compose.yaml:23`.) Write down the
number in effect (the `CLOUDFIELD_` one when both are set and it is not
empty); `0` or absent means no budget. Change nothing (section 4).

### A4. A backup copy, then the counts that need one

Never query the live `edge.db` with `sqlite3`. Make a copy with `aether-edge backup`,
which copies a consistent snapshot and checks it before it publishes it
(`docs/edge.md:2001-2003`; `internal/edge/store/backup.go:156-168`,
`:266-305`, `:309-335`):

**Room on the data volume first (Compose form).** `backup -` writes a
full copy into `<data dir>/backups` before it streams it, and deletes it
after (`cmd/aether-edge/data.go:160-185`). A full data volume stops the
running edge's own writes and the next upgrade (`docs/edge.md:2011`).
Compare the database's size with the free space:

```sh
sudo du -cb <data dir>/edge.db* | tail -n 1
df -B1 --output=avail <data dir> | tail -n 1
```

If the free bytes are not more than twice the database's (this
handoff's margin, so a copy never takes more than half of what is free),
stop and tell the liaison. The systemd form writes its copy into the
target directory instead (`cmd/aether-edge/data.go:121-145`).

```sh
# systemd form (docs/edge.md:2006-2007)
sudo install -d -o aether-edge -m 0700 /var/backups/aether-edge
sudo -u aether-edge aether-edge backup --data <data dir> /var/backups/aether-edge/
# Compose form (docs/edge.md:2008, docs/edge.md:1039 for the umask)
sudo install -d -m 0700 /var/backups/aether-edge
sudo sh -c 'umask 077 && docker exec aether-edge aether-edge backup - > /var/backups/aether-edge/edge-readings.db'
```

The systemd form prints `backed up ... to <copy>`
(`cmd/aether-edge/data.go:146-151`); in the Compose form `<copy>` is
`/var/backups/aether-edge/edge-readings.db`, and a failed run (an error
on the terminal) leaves a short file there: delete it and stop. Keep the
copy outside `<data dir>`: the updater's own backups live in
`<data dir>/backups`.

Query the copy read-only with `sqlite3`, SQLite's shell from the package of
that name (`docs/failure-handling.md:641-648` uses it the same way). If it
is not installed, installing it is a change to the host: the owner's call.
The tables are in `internal/edge/store/edgestore.go:204-234`.

```sh
sudo sqlite3 -readonly <copy> 'SELECT access_policy, count(*) FROM servers GROUP BY 1;'
sudo sqlite3 -readonly <copy> 'SELECT month, bytes FROM egress ORDER BY month;'
sudo sqlite3 -readonly <copy> "SELECT count(*), count(DISTINCT server_id) FROM directory_entries WHERE kind = 'member';"
```

(The first is plan section 7, row "Access policies"; `kind = 'member'`
is from `internal/edge/store/servers.go:294`.) Write down: servers per
access policy (`account`, `approved-devices`); bytes per month for every
month listed; member rows and the servers they belong to.

The copy holds every account, device and owner
([docs/privacy.md](../../docs/privacy.md), lines 329-331). Delete it when
the three numbers are written down:

```sh
sudo rm <copy>
```

### A5. Process size

```sh
sudo docker stats --no-stream aether-edge                    # Compose (plan section 7)
systemctl show -p MainPID --value aether-edge                # systemd: prints <pid>
grep VmRSS /proc/<pid>/status
```

(`systemctl show -p ... --value` as in `docs/failure-handling.md:706`.)
Write down the memory figure with the time and the A2 counts of that
moment.

### A6. Disk `fsync` (the one reading that writes)

Plan section 7, row "Disk". Use a scratch directory on the same
filesystem as `<data dir>`, never a file inside the database's own names
(`edge.db`, `edge_key`, `edge.lock`, `edge.db.lock`, `backups`;
`cmd/aether-edge/owner_unix.go:55`):

```sh
df -P <data dir> <parent of data dir>
```

If both lines name the same filesystem, `<base>` is
`<parent of data dir>`; otherwise it is `<data dir>`. Make a new, empty
directory there; `mktemp` prints its path, `<scratch>`, and never reuses
an existing one:

```sh
sudo mktemp -d <base>/cloudfield-fsync-probe.XXXXXX
sudo dd if=/dev/zero of=<scratch>/probe bs=4k count=200 oflag=dsync
sudo rm <scratch>/probe
sudo dd if=/dev/zero of=<scratch>/probe bs=4k count=200 oflag=dsync
sudo rm <scratch>/probe
sudo dd if=/dev/zero of=<scratch>/probe bs=4k count=200 oflag=dsync
sudo rm <scratch>/probe
sudo rmdir <scratch>
```

`rmdir` removes only an empty directory: if it fails, look at what is
left and remove only the `probe` file.

`dd` ends with `819200 bytes ... copied, <s> s, ...`. Each run is 200
synchronous writes, so the time per write is `<s>` / 200. Write down the
three values in ms and `nproc`. The plan's disk rows assume 10 ms or
1 ms (plan section 7).

### A7. nginx (only when nginx is in front)

```sh
sudo nginx -T | grep worker_connections
```

(plan section 7, row "Proxy".) Write down the number. `nginx -T` prints
the whole configuration, host names included; keep only the grep's line.

### A8. Restarts, updates, rollbacks

Compose form (plan section 7, row "Restarts and updates"; the message
texts are in `scripts/edge-update.sh:366`, `:369`, `:486`, `:497-504`,
`:521`, `:587`, `:635`, `:661`):

```sh
sudo journalctl -u aether-edge-update | head -n 1
sudo journalctl -u aether-edge-update | grep -E 'edge-update: (updating|checks passed|rolling back|rolled back|held|now running|up to date)'
sudo docker inspect -f '{{.RestartCount}}' aether-edge
```

systemd form: there is no updater; each start of the unit is one line of
systemd's own in the journal:

```sh
sudo journalctl -u aether-edge | head -n 1
sudo journalctl -u aether-edge | grep -c Started
```

The first line of each shows how far back the journal goes, which its
retention setting bounds (`docs/edge.md:1957`). `RestartCount` counts
only Docker's restarts of the current container, and every update
creates a new one (`scripts/edge-update.sh:448`), so it covers the time
since the last switch; write it down as that, apart from the journal's
counts. Write down: the period covered, number of updates (`updating`
lines), of rollbacks (`rolling back` lines), of holds, and the restart
count with the date the current container was created
(`sudo docker inspect -f '{{.Created}}' aether-edge`).

### A9. Time for servers to return after the last update

Compose form only. From A8's output, take the last update that
succeeded: three lines in a row, with the same `<new>` in each and no
`rolling back` line between them,

```
edge-update: updating <old> (<digest>) to <new> (<digest>)
edge-update: checks passed: <new> ready, fingerprint <fp>, <n> claimed servers (before: <S>)
edge-update: now running <new> (<digest>)
```

(`scripts/edge-update.sh:661`, `:366`, `:521`.) A rollback logs
`checks passed` too, for the release it returns to (`:484-494`, which
asks for no servers), so a `checks passed` line naming `<old>` is not
this reading. Write down `<S>`, `<n>` and `T` = the second line's time
minus the first's, in seconds. If `<S>` is `0`, or no such three lines
exist, write "none" for A9: there is nothing to scale from.

What `T` covers (`scripts/edge-update.sh:436-453`, `:338-376`): the
switch with `docker compose up -d --wait --wait-timeout 180`, the
fingerprint check, then a poll every 5 s until the claimed servers reach
the threshold. The threshold is `S` minus the tolerance; a percentage
rounds the servers allowed away up, so with `10%` it is
`S - ceil(S x 10 / 100)`, which is below 90% of `S` when `S` is not a
multiple of 10 (`scripts/edge-update.sh:524-532`). So `T` is an upper
bound, at 5 s resolution, on the time that many servers took to return.
A `rolling back` line with `claimed servers reconnected within <W>s,
expected at least <m>` (`scripts/edge-update.sh:369`) means servers did
not return within the wait: write that down as well, with its `<n>` and
`<m>`.

systemd form: there is no updater log of this. The next time the edge is
restarted by hand, read A2's `aether_edge_servers{state="claimed"}` every
5 s from the restart until it is back near its old value, and write down
how long that took.

### A10. Whether origins are recorded

From the names printed in 1.1: `RETIRING_PAIRS` or `RETIRED_PAIRS` set
means the edge records origins, two or three writes per reconnect (plan
section 7; `docs/edge.md:1899-1909`). Write down: set or not set.

### A11. Backups that exist

```sh
sudo ls -l <data dir>/backups
sudo ls -l /var/backups/aether-edge
systemctl list-timers
df -h <data dir>
```

(plan section 7, row "Backups"; `docs/edge.md:2006`, `:2011`.) Write
down: newest backup's age, how many, total size, the data volume's use
in percent, and any timer that runs a backup. Do not paste file names
off the host.

### A12. Offline copy of the edge key

Done in part B, step g. Write down: a copy exists, yes or no; it matches,
yes or no.

### A13. Accounts, devices, servers

Operator commands run as the edge's user, with the running edge's binary
or image, and are safe while it runs (`docs/edge.md:2296-2306`,
`cmd/aether-edge/admin.go:19-23`). These two only list, but they open
the live `edge.db` for writing, as every operator command does
(`cmd/aether-edge/admin.go:120-157`, `internal/edge/store/edgestore.go:68-72`),
and hold its lock while they run. Their output holds names, logins and
emails, so count it on the host and send only the counts. Columns are in
`cmd/aether-edge/admin.go:200` and `:253`. Set the two counting
programs, then run the lines of your form in the same shell (step e uses
them too):

```sh
count_accounts='NR == 1 && ($2 != "STATE" || $5 != "DEVICES") { bad = 1; exit } NR > 1 { n[$2]++; d += $5 } END { if (bad || NR == 0) { print "unexpected output"; exit 1 } for (s in n) print s, n[s]; print "devices", d + 0 }'
count_servers='NR == 1 && ($1 != "SERVER" || $3 != "STATE") { bad = 1; exit } NR > 1 { n[$2]++ } END { if (bad || NR == 0) { print "unexpected output"; exit 1 } for (s in n) print s, n[s] }'
# systemd form
sudo -u aether-edge aether-edge accounts list --data <data dir> | awk "$count_accounts"
sudo -u aether-edge aether-edge servers list --data <data dir> | awk "$count_servers"
# Compose form
sudo docker exec aether-edge aether-edge accounts list | awk "$count_accounts"
sudo docker exec aether-edge aether-edge servers list | awk "$count_servers"
```

Each data row has the state in column 2, and an account row its devices
in column 5 (ids, logins and emails hold no spaces, and print `-` when
empty). The programs print `unexpected output` in place of counts when
the header is not the one above or the command printed nothing; the
command's own error is then on the terminal. Stop and tell the liaison,
with the error. Write down: accounts `active` and `blocked`; devices; servers
`claimed`, `ownerless` and `blocked`.

### A14. Where the results go

Send them to the liaison as the filled-in block of section 5: numbers,
times and yes or no. Nothing else from the host.

## 3. Part B: configuration and practice (plan step 2)

### a. The updater's wait for servers, and its tolerance

Compose form with the updater only. Restarts nothing: the updater reads
its settings file at every run (`packaging/edge/aether-edge-update.env.example:1-3`,
`scripts/edge-update.sh:75-78`).

**Why.** After it switches the edge to a new release, the updater waits up
to `SERVER_WAIT` seconds for the claimed servers to return, less the
tolerance, and rolls the release back otherwise
(`scripts/edge-update.sh:359-375`, `:524-537`). A rollback is a second
restart. When only the server count failed, the release is not skipped,
so the next day's run tries it again: two restarts a day until it passes
(`scripts/edge-update.sh:478-504`). The plan's measurement, on 2 CPUs
with servers that send what the real agent sends
(`evidence/03-growth-model.md:1067-1072`). Each run killed the edge and
started it again, timed from its start, and stopped after 3 minutes; no
update was run. The updater's wait starts later, once the new edge is
healthy and serves its key (`scripts/edge-update.sh:448`, `:352-360`), so the
last column is an inference:

| Servers redialling | Disk | 90% back in | All back in | With the default 120 s (inferred) |
| --- | --- | --- | --- | --- |
| 1,000 | `fsync` about 10 ms | 60.7 s, 61.8 s | 100 s, 106 s | passes |
| 2,000 | tmpfs | 160 s, 177 s | not within 3 min | fails |
| 2,000 | `fsync` about 10 ms | not reached | 709 back after 3 min | fails |

So a longer wait keeps a good release where recovery is slow but
finishes, as in the 2,000-on-tmpfs runs. Whether any wait is long enough
for the 2,000-on-disk case is not known: its one run was stopped at
3 minutes. Recovery that does not come needs plan step 3.

**The settings** (`scripts/edge-update.sh:89-91`; defaults in
`packaging/edge/aether-edge-update.env.example:19-21`):

| Setting | Default | Meaning |
| --- | --- | --- |
| `AETHER_EDGE_UPDATE_SERVER_WAIT` | `120` | Seconds to wait for servers after the fingerprint check |
| `AETHER_EDGE_UPDATE_SERVER_TOLERANCE` | `10%` | Servers that may stay away: a count, or a percentage that rounds up (`scripts/edge-update.sh:524-532`) |
| `AETHER_EDGE_UPDATE_PUBLIC_WAIT` | `300` | Seconds to wait for `GET <relay>/v1/edge` to answer (`scripts/edge-update.sh:319-327`) |

Each is read from `/etc/aether-edge-update.env`, or the file
`CLOUDFIELD_EDGE_UPDATE_CONFIG` or `AETHER_EDGE_UPDATE_CONFIG` names
(`scripts/edge-update.sh:75-78`). The file is a shell file the updater
sources, and its values override the environment. The
`CLOUDFIELD_EDGE_UPDATE_<NAME>` form wins over the `AETHER_` one when it
is not empty. All three must be whole numbers, the tolerance optionally
with `%`, or every run stops with an error naming them
(`scripts/edge-update.sh:93-97`).

**Choosing the wait.** This handoff gives no number; the hosted edge's own
reading does. From A9, `T` seconds for `S` servers at the last update.
`S'` is the claimed servers you expect at the next updates (A2 trend).

- Floor: `W >= T x S' / S`. Linear scaling is an inference, and the
  measurement shows recovery growing faster than the server count
  between 1,000 and 2,000 (table above), so the floor is optimistic. The
  margin above it is the owner's choice. With A9 `none` there is no
  floor: leave the wait as it is and tell the liaison.
- Ceiling: the unit stops a run after 1 hour, and a run holds a pull, a
  backup, then for the update and for a rollback each a 180 s health wait
  plus up to `PUBLIC_WAIT` + `SERVER_WAIT`
  (`packaging/systemd/aether-edge-update.service:13-18`). So
  `2 x (180 + PUBLIC_WAIT + W) + pull + backup < 3600`; with
  `PUBLIC_WAIT` at 300, `W < 1320 - (pull + backup) / 2`. A run stopped
  by the timeout is rolled back (`packaging/systemd/aether-edge-update.service:19-21`).
- Cost: a release that really loses servers is rolled back up to `W`
  seconds later, so a bad release's outage lasts that much longer
  (inference from `scripts/edge-update.sh:359-375`).
- Tolerance: the plan names it but no reading here argues for changing
  it. Raising it lowers the bar for every release, including one that
  loses servers for real. Leave it at `10%` unless the owner decides
  otherwise.

**The change.** Run the check below once first. If it prints
`SERVER_WAIT = ... (from CLOUDFIELD_EDGE_UPDATE_SERVER_WAIT)`, that name
wins and is the one to edit; otherwise edit the `AETHER_` one. As root,
edit `/etc/aether-edge-update.env` and set that name, uncommented:

```sh
AETHER_EDGE_UPDATE_SERVER_WAIT=<seconds>
```

**Check it took effect.** Neither unit should set the variables itself
(the count must be `0`), and the file must yield the value
(`docs/plans/2026-11-27-retire-onaether-runbook.md:195-201`). The line
`SERVER_WAIT = <seconds>` must show the number you set; if it does not,
put the file back and stop:

```sh
systemctl show aether-edge-update.service aether-edge-update-recover.service -p Environment -p EnvironmentFiles --value | grep -c .
sudo env -i PATH="$PATH" sh -c '
  . /etc/aether-edge-update.env
  for n in SERVER_WAIT SERVER_TOLERANCE PUBLIC_WAIT; do
    eval "new=\${CLOUDFIELD_EDGE_UPDATE_$n:-} old=\${AETHER_EDGE_UPDATE_$n:-}"
    echo "$n = ${new:-${old:-(default)}}${new:+  (from CLOUDFIELD_EDGE_UPDATE_$n)}"
  done'
sudo aether-edge-update --check
```

`--check` verifies the running release and switches nothing
(`docs/edge.md:2108`, `scripts/edge-update.sh:642-645`); it does write on
the host: it pulls the channel's image and keeps the signed release
manifests in its state directory (`scripts/edge-update.sh:582`, `:266-283`, `:747-750`).
A bad value stops it with the error of `scripts/edge-update.sh:95`. The next update's journal shows the wait in
use: `checks passed: ...` or `... reconnected within <W>s, ...`
(`scripts/edge-update.sh:366`, `:369`).

**Undo.** Delete the line, or put back the old value. Restarts nothing.

### b. An alert when the updater fails

Compose form with the updater only. Restarts nothing.

**Why.** The updater runs at 04:00 UTC and tells nobody when it fails
(plan section 6.2, "On call").

**What the repository says.** "To be told about failures, add
`OnFailure=` to the service" (`docs/edge.md:2132-2133`), and the unit:
"add `OnFailure=<your-notify-unit>.service` in a drop-in. It runs on every
failure, a hold (exit 3) and a rollback included"
(`packaging/systemd/aether-edge-update.service:6-7`). A hold needs a
person (`docs/edge.md:2194-2198`), so it is right that it alerts.

**The notifier is the operator's choice.** Requirement: a systemd unit,
`<notify unit>.service`, that reaches a person off the host (mail, chat,
pager) and sends no secret. Its text can say "read `journalctl -u
aether-edge-update`".

**The change.** A drop-in, written the way `docs/edge.md:2161-2163`
writes the timer's:

```sh
sudo mkdir -p /etc/systemd/system/aether-edge-update.service.d
printf '[Unit]\nOnFailure=<notify unit>.service\n' | sudo tee /etc/systemd/system/aether-edge-update.service.d/on-failure.conf
sudo systemctl daemon-reload
```

`daemon-reload` restarts no service.

**Check.** `systemctl cat aether-edge-update.service` (as in
`docs/edge.md:97`) ends with the drop-in. Test the notifier by starting
it directly, `sudo systemctl start <notify unit>.service`; never make the
updater fail on purpose.

**Undo.** Remove `/etc/systemd/system/aether-edge-update.service.d/on-failure.conf`,
then `sudo systemctl daemon-reload`.

### c. nginx `worker_connections` (only when nginx is in front)

Reloads nginx; does not restart the edge.

**Why and the docs' value.** "When the edge will serve more than a few
hundred connections, raise `worker_connections` in the `events` block of
`/etc/nginx/nginx.conf` above the 768 Debian and Ubuntu ship with, then run
`sudo nginx -t` and `sudo systemctl reload nginx` again"
(`docs/edge.md:1845-1848`). The repository gives no number beyond
"above 768". Size it from A2's peaks: every server holds one control
connection and every relayed connection has a client side and a server
side (`packaging/systemd/aether-edge.service:59-60`). How nginx counts
each proxied connection against `worker_connections` is nginx's
documentation, not this repository's; read it before you pick the value.

**The change.** Read the current value (A7). As root, edit the `events`
block of `/etc/nginx/nginx.conf`, then:

```sh
sudo nginx -t
sudo systemctl reload nginx
```

`nginx -t` must print `syntax is ok` and `test is successful` before the
reload (`docs/edge.md:1834`). The same reload runs after every
certificate renewal (`docs/edge.md:1814-1819`).

**Check.** `sudo nginx -T | grep worker_connections` prints the new value.

**Undo.** Put the old value back, `sudo nginx -t`, `sudo systemctl reload
nginx`.

### d. Outside probes of `/healthz` and of certificate expiry

Changes nothing on the edge's host.

**Why.** No uptime figure exists because nothing records one (plan section
8). A failed renewal of the edge's own certificate "is reported nowhere"
(`docs/edge.md:1010-1011`). The probes' history is what an uptime figure
and a status page (plan step 7) will later be built from.

**What the docs say.** "From outside the edge's network, probe `/healthz`
on every host name and each one's certificate expiry (`openssl x509
-noout -checkend 1814400`)" (`docs/edge.md:1947-1949`). Per host:

```sh
curl -fsS https://<host>/healthz
```

prints `ok` (`docs/edge.md:1861-1862`). Every host name means the sign-in
host and the relay host of every address pair the edge serves, retiring
and retired ones too: a retired host still answers `GET /healthz`
(`docs/edge-retire.md:1023-1024`). The host names are the values of the
`SIGNIN_ORIGIN`, `RELAY_ORIGIN`, `ORIGIN_PAIRS`, `RETIRING_PAIRS` and
`RETIRED_PAIRS` settings; read them as 1.1 reads `DATA`, with those names
in the `grep -E` pattern, and keep them out of any report.

The expiry check reads a certificate; the repository does not show how to
fetch the one a host serves. One way, from OpenSSL's own `s_client`
(OpenSSL's manual, not this repository; check it there):

```sh
openssl s_client -connect <host>:443 -servername <host> </dev/null 2>/dev/null | openssl x509 -noout -checkend 1814400
```

It exits 0 while the certificate is valid for 21 more days.

**The probe service and interval are the operator's choice.**
Requirements:

- It runs outside the edge's provider network.
- It probes every host name above, `/healthz` and certificate expiry.
- It keeps every result with its time (UTC), host, outcome and latency, for
  at least as long as any uptime figure will cover.
- It alerts a person when a probe fails, and before a certificate expires.
- It needs no credential for the edge.

Regional relays: the repository documents no public `/healthz` for them
(`docs/edge.md:1664-1666` names `/readyz` and `/metrics`); the edge's
own probe covers them (`aether-edge relays list`, `docs/edge.md:1719-1724`).

**Check.** The service shows a first day of results for every host.
**Undo.** Stop the probes. Restarts nothing.

### e. A restore drill

Never on the live data directory. Never start `serve` on the copy. Restarts
nothing.

**Why.** "A lost host forgets every account" until a restore with a known
time replaces it (plan section 2, "Cheap now"). The drill measures that
time and proves a backup restores.

**What `restore` checks** (`cmd/aether-edge/data.go:187-283`,
`internal/edge/store/backup.go:198-211`, `:266-335`): the target
directory is writable by the edge's user and not open to others; no other
`aether-edge` holds its lock; the copy is an edge database (it has
`schema_migrations`), its compat floor is one this binary supports, and a
fresh copy of it passes `PRAGMA integrity_check`; with `--key`, the key is
an Ed25519 private key. It refuses a database without a key beside it:
`restore it too with --key <file>` (`cmd/aether-edge/data.go:226`). So a
drill needs the key.

Two ways; which is the owner's choice:

- **Same host, scratch directory.** The key does not leave the host; the
  drill restores with the live `edge_key` as `--key` into a scratch
  directory and deletes it after. It does not test the off-host copy or
  the offline key.
- **A separate scratch machine.** Fetch the off-host backup (step f) and
  decrypt the offline key copy (step g) there. This tests the real
  recovery path, and puts the key on that machine for the drill; delete
  it after.

**The scratch directory.** A new, empty directory that `mktemp` makes and
prints, `<scratch dir>`, under a base of the operator's choice with room
for two copies of the database: outside `<data dir>` and outside
`/opt/aether-edge`, so nothing the drill writes or removes is the live
edge's. Never reuse an existing directory: the last line removes it.

The commands below are the same-host form. On a separate machine: use the
same release's binary or image (`docs/edge.md:1019-1024`); skip the
`backup` line and put the fetched backup at `<scratch dir>/edge-drill.db`
(owned like the directory); give the decrypted key as the `--key` file and
to the second `ssh-keygen` line in place of the live `edge_key`; compare
that line with the fingerprint step g wrote down, and the counts with
A13's taken nearest the backup's time. Run the systemd form's commands as
the user that owns `<scratch dir>` in place of `sudo -u aether-edge`.

**systemd form:**

```sh
sudo mktemp -d <base>/edge-drill.XXXXXX
sudo chown aether-edge <scratch dir>
time sudo -u aether-edge aether-edge backup --data <data dir> <scratch dir>/edge-drill.db
time sudo -u aether-edge aether-edge restore --data <scratch dir>/data --key <data dir>/edge_key <scratch dir>/edge-drill.db
time sudo -u aether-edge aether-edge schema --data <scratch dir>/data --json
sudo -u aether-edge aether-edge accounts list --data <scratch dir>/data | awk "$count_accounts"
sudo -u aether-edge aether-edge servers list --data <scratch dir>/data | awk "$count_servers"
sudo ssh-keygen -y -f <scratch dir>/data/edge_key | ssh-keygen -lf -
sudo ssh-keygen -y -f <data dir>/edge_key | ssh-keygen -lf -
sudo ls -l <scratch dir>/edge-drill.db
sudo rm -r <scratch dir>
```

(`backup`, `restore` and their flags: `cmd/aether-edge/main.go:103-104`,
`cmd/aether-edge/data.go:98-101`, `:187-190`; `--data` before the argument:
`docs/edge.md:2299-2300`; `schema --json`: `cmd/aether-edge/data.go:66-96`;
the key check: `docs/edge-retire.md:1073-1078`.)

**Compose form.** The binary is only in the image. Use the running digest,
`AETHER_EDGE_DIGEST` in `/opt/aether-edge/.env`
(`packaging/edge/compose.yaml:5-10`, `docs/edge.md:2107`), so nothing
migrates. The image runs as uid 65532, so the scratch directory belongs to
it (`docs/edge.md:1087-1089`). `docker run --rm -v <dir>:/var/lib/aether-edge
<image> <command>` is the docs' own form (`docs/edge.md:2058`), and the
updater runs the image with `--network none` (`scripts/edge-update.sh:647`).

The `backup -` line stages a full copy in `<data dir>/backups`: check the
room first, as in A4.

```sh
sudo grep '^AETHER_EDGE_DIGEST=' /opt/aether-edge/.env
sudo mktemp -d <base>/edge-drill.XXXXXX
sudo chown 65532:65532 <scratch dir>
time sudo sh -c 'umask 077 && docker exec aether-edge aether-edge backup - > <scratch dir>/edge-drill.db'
sudo chown 65532:65532 <scratch dir>/edge-drill.db
time sudo docker run --rm --network none -v <scratch dir>:/drill \
  -v <data dir>/edge_key:/drill-key/edge_key:ro \
  ghcr.io/3xdevops/aether-edge@sha256:<digest> \
  restore --data /drill/data --key /drill-key/edge_key /drill/edge-drill.db
sudo docker run --rm --network none -v <scratch dir>:/drill ghcr.io/3xdevops/aether-edge@sha256:<digest> schema --data /drill/data --json
sudo docker run --rm --network none -v <scratch dir>:/drill ghcr.io/3xdevops/aether-edge@sha256:<digest> accounts list --data /drill/data | awk "$count_accounts"
sudo docker run --rm --network none -v <scratch dir>:/drill ghcr.io/3xdevops/aether-edge@sha256:<digest> servers list --data /drill/data | awk "$count_servers"
sudo ssh-keygen -y -f <scratch dir>/data/edge_key | ssh-keygen -lf -
sudo ssh-keygen -y -f <data dir>/edge_key | ssh-keygen -lf -
sudo ls -l <scratch dir>/edge-drill.db
sudo rm -r <scratch dir>
```

If the `backup` or `restore` line fails, the lines after it test
nothing: skip to the last two, and write down the error.

**What passes.** `restore` prints `restored <db> from <backup> (schema
<n>)` and `restored the edge key <fingerprint> ...`
(`cmd/aether-edge/data.go:279-287`). `schema` prints `supported` at or
above `compat_floor`. The account and server counts match A13 taken at
the same time, give or take sign-ins in between. The two `ssh-keygen`
lines print the same fingerprint.

**Write down,** in seconds: backup; copy off the host and fetch back
(separate-machine form, with the tool of step f); restore; checks. And
the backup's size (`ls -l`). A real recovery adds what the drill does not
time: a new host, the binary or image, `/etc/aether-edge/` or
`compose.yaml` and the secret files, the proxy and its certificates
(`docs/edge.md:2020-2021`), DNS. Write down which of those have a written
procedure.

### f. Hourly off-host backups, without the key

Adds a timer; restarts nothing.

**Why.** The docs ask for a daily backup, rotated and copied off the
machine (`docs/edge.md:2001`, `:2011`); the plan asks for hourly, with a
retention period and without the key (plan section 2, step 2). A lost
`edge.db` forgets every account, device token and owner
(`docs/edge.md:2011-2015`).

**Never `--with-key` in the scheduled job.** `--with-key` writes the
signing key beside each copy (`cmd/aether-edge/data.go:101`, `:147-157`),
and whoever holds it can act as the edge (`docs/edge.md:1993-1995`). The
key is copied once, offline (step g).

**The job.** The unit names below (`edge-hourly-backup`) are this
handoff's; any name will do. The `[Timer]` lines follow
`packaging/systemd/aether-edge-update.timer:8-15`.

systemd form, the docs' command as the edge's user (`docs/edge.md:2006-2007`):

```ini
# /etc/systemd/system/edge-hourly-backup.service
[Unit]
Description=Hourly backup of edge.db, without the signing key

[Service]
Type=oneshot
User=aether-edge
UMask=0077
ExecStart=/usr/local/bin/aether-edge backup --data <data dir> /var/backups/aether-edge/
```

Compose form, the docs' standard-output form (`docs/edge.md:2008`), into a
temporary name so a failed run leaves no file that looks whole. Each run
stages a full copy in `<data dir>/backups` first (A4), so the script
refuses to run when that would take more than half the free space. As a
script, `/usr/local/sbin/edge-hourly-backup`, mode 0755, with
`<data dir>` written in:

```sh
#!/bin/sh
set -eu
umask 077
need=$(du -cb <data dir>/edge.db* | awk 'END { print $1 }')
free=$(df -B1 --output=avail <data dir> | awk 'END { print $1 }')
[ "$free" -gt $((2 * need)) ] || { echo "edge-hourly-backup: $free bytes free on the data volume, not more than twice the database's $need; no backup" >&2; exit 1; }
f="/var/backups/aether-edge/edge-$(date -u +%Y%m%dT%H%M%SZ).db"
docker exec aether-edge aether-edge backup - > "$f.tmp"
mv "$f.tmp" "$f"
```

```ini
# /etc/systemd/system/edge-hourly-backup.service
[Unit]
Description=Hourly backup of edge.db, without the signing key

[Service]
Type=oneshot
ExecStart=/usr/local/sbin/edge-hourly-backup
```

Both forms:

```ini
# /etc/systemd/system/edge-hourly-backup.timer
[Timer]
OnCalendar=*-*-* *:00:00 UTC
Persistent=true

[Install]
WantedBy=timers.target
```

```sh
sudo install -d -o aether-edge -m 0700 /var/backups/aether-edge   # systemd form
sudo install -d -m 0700 /var/backups/aether-edge                  # Compose form
sudo systemctl daemon-reload
sudo systemctl enable --now edge-hourly-backup.timer
```

Keep these copies out of `<data dir>/backups`, where the updater keeps
the pre-update copies its rollback restores (`docs/edge.md:2075`,
`:2236-2239`) and where a full volume stops the next upgrade
(`docs/edge.md:2011`).

**Rotation.** `backup` never removes old copies (`docs/edge.md:2011`).
The repository has no rotation command. One way, with `find` (findutils,
not this repository), at the end of the Compose form's script, or in an
`ExecStartPost=` line of the systemd form's service (with `find`'s full
path):

```sh
find /var/backups/aether-edge -name 'edge-*.db*' -mmin +<retention in minutes> -delete
```

The retention period is the owner's choice. A backup holds every account,
device, owner and member directory as it was
([docs/privacy.md](../../docs/privacy.md), lines 329-331), so it is also
how long a deleted account lives on in backups (inference), and a restore
of an older copy brings back device tokens revoked since
(`docs/edge.md:2016-2018`). State the period in the privacy notice, as the
docs ask for the journal (`docs/edge.md:1957-1959`).

**The copy off the machine is the operator's choice** of tool and place.
Requirements: encrypted at rest; readable only by the owner and the
recovery path; on another provider account or at least another host;
the same retention; never the key; a failed copy alerts a person (add
the step b drop-in to this unit too). The restore drill (step e) fetches
one back to prove it.

**Check.** `systemctl list-timers edge-hourly-backup.timer` shows the next
run; after it, `sudo ls -l /var/backups/aether-edge` shows a new file,
`journalctl -u edge-hourly-backup` shows `backed up ...`
(`cmd/aether-edge/data.go:146`, `:183`), and no `.key` file exists:
`sudo ls /var/backups/aether-edge | grep -c '\.key$'` prints `0`. Time one
run (`time`, as in step e): each copies the whole database and checks it
while the edge runs (`internal/edge/store/backup.go:266-305`).

**Undo.** `sudo systemctl disable --now edge-hourly-backup.timer`, remove
the unit files (and the script), `sudo systemctl daemon-reload`. The
copies stay until you delete them.

### g. The signing key's offline copy

Reads only. Never print the key.

**Why.** Without `edge_key` the edge does not start on a database that
holds accounts or servers; only the private key restores an edge
(`docs/edge.md:1993-1999`, `docs/edge-retire.md:1069-1074`).

**The check** (`docs/edge-retire.md:1073-1082`). On the edge's host, the
fingerprint of the live key:

```sh
sudo ssh-keygen -y -f <data dir>/edge_key | ssh-keygen -lf -
```

(`edge_key` in the data directory: `docs/plans/2026-11-27-retire-onaether-runbook.md:356`.)
Where the offline copy is kept, decrypt it to a file only you read (the
encryption tool is the operator's choice; `edge_key` itself is an OpenSSH
private key without a passphrase,
`docs/plans/2026-11-27-retire-onaether-runbook.md:364-366`), then:

```sh
ssh-keygen -y -f <copy> | ssh-keygen -lf -
```

Both print `256 SHA256:<fingerprint> ...`, the same one. Compare the
fingerprint strings, which are public; the key stays where it is. Delete
the decrypted file. `ssh-keygen -lf <copy>` is not the check: it prints
the same fingerprint for a copy of the public key alone, which restores
nothing (`docs/edge-retire.md:1080-1082`).

**No copy, or one that does not match:** make one
(`docs/plans/2026-11-27-retire-onaether-runbook.md:370-374`,
`docs/edge.md:2003`):

```sh
sudo -u aether-edge aether-edge backup --data <data dir> --with-key <data dir>/backups/      # systemd form
sudo docker exec aether-edge aether-edge backup --with-key /var/lib/aether-edge/backups/   # Compose form
```

It writes `<backup>.key` beside the copy, in `<data dir>/backups/` in
either form, which the hourly job of step f does not copy off the host.
Encrypt it, move it offline, check it as above, then delete
`<backup>.key` from the host. Write down: a copy exists, it matches,
and where it is kept (the place stays with the owner, not in the report).

### h. A written procedure for a leaked signing key

Write it now; carry it out only on a leak. It restarts the edge.

**What a leak means.** Whoever holds the key can act as the edge
(`docs/edge.md:1993-1995`) to every server that pins it.

**What the repository offers today.** One path: start over with a new
data directory, which makes a new key (`docs/edge.md:1997-1999`,
`:1089-1091`). Then:

- every server refuses the new key with `edge key changed: pinned
  SHA256:<old>, edge presents SHA256:<new>; ...` until its administrator
  compares the new fingerprint with the one the operator publishes and
  runs `sudo cloudfield-server edge trust` (`docs/edge.md:391-395`,
  `:72-81`);
- the server has no owner under the new key and must be claimed again,
  by a super admin's **Connect my GitHub account** or `edge claim-code
  --admin <member id>` (`docs/edge.md:396-398`);
- every client runs `cloudfield login` again, since the new `edge.db`
  holds no accounts or device tokens (`docs/edge.md:2012-2015`); members,
  roles and devices on the servers survive (`docs/edge.md:2015-2016`).

Until a server's administrator runs `edge trust`, that server still pins
the leaked key (inference from `docs/edge.md:72-74`).

Whether the old `edge.db` can be kept with a new key is not documented;
this procedure does not do it. The new `edge.db` also starts without the
old one's blocked accounts and servers and without the account deletions
still owed to servers (`internal/edge/store/edgestore.go:236-253`), and
every regional relay still holds the leaked key as the edge's public key
(`docs/edge.md:1618-1619`, `:1643`). Steps 4 to 6 below carry those over.

**Not a remedy for a leak:** the successor key of plan section 2, step 4,
not built yet. A leaked key can sign its own successor, so that path is
for planned rotation; after a leak, servers need trust that does not rest
on the old key, as below.

**The procedure to write down,** with the owner's names for the channels:

1. Confirm the leak and who decides. Write down the time.
2. Turn the updater off for the change, as `docs/edge-retire.md:1084-1095`
   shows, and on again after.
3. Stop the edge, set the old data directory aside (rename it, do not
   delete it), and start on a new, empty one: systemd, `sudo systemctl
   stop aether-edge`, rename `<data dir>`, `sudo systemctl start
   aether-edge` (`docs/edge.md:2030-2032`;
   `packaging/systemd/aether-edge.service:32-33` recreates
   `/var/lib/aether-edge` owned by `aether-edge`, mode 0700; create any
   other `<data dir>` the same way first); Compose, `sudo docker compose stop
   aether-edge` in `/opt/aether-edge`, rename `<data dir>`, create a new
   one owned by uid 65532 with mode 0700 (`docs/edge.md:1087-1089`), `sudo
   docker compose up -d --wait aether-edge` (`docs/edge.md:2183-2186`).
4. At once, block again what the old edge blocked, or a blocked account
   can sign in and a blocked server enroll. List them from a copy of the
   set-aside `edge.db`, read-only as in A4:
   `SELECT provider || ':' || subject FROM blocked_accounts;` and
   `SELECT id FROM blocked_servers;`. Block each on the new edge with
   `aether-edge accounts block <account>` and `aether-edge servers block
   <server id>`, as the edge's user (`docs/edge.md:2296-2310`; a block
   needs no existing account or server, `internal/edge/store/admin.go:105-114`).
5. From the same copy, `SELECT server_id, provider || ':' || subject FROM
   pending_account_deletions;` lists deleted accounts whose devices a
   server has not removed yet; the new edge cannot deliver them
   (`docs/edge.md:613`). Hand the list to the owner: each such server's
   administrator removes that account's devices by hand
   (`sudo cloudfield-server device review`, `docs/edge.md:568-575`).
6. On every regional relay host the edge lists (`REGIONAL_RELAYS`), set
   `AETHER_EDGE_PUBLIC_KEY` to the new key's `key` field and start the
   relay again (`docs/edge.md:1618-1628`); until then it trusts whoever
   holds the leaked key. Then `aether-edge relays list` on the edge shows
   each one `up` (`docs/edge.md:1719-1731`).
7. Read the new fingerprint (`docs/edge.md:1863-1867`) and publish it
   where server operators compare it, over a channel other than the edge.
8. Tell every server administrator, through that channel, to compare and
   run `sudo cloudfield-server edge trust`, claim the server again, and
   review its devices (`sudo cloudfield-server device review`): whoever
   held the key could sign anyone in as the edge, so revoke any device
   approved or waiting since the leak that nobody recognises.
9. Tell every person to run `cloudfield login` again.
10. Make the new key's offline copy (step g) and take a backup (step f).

## 4. What not to do

- **No `--egress-budget` change** without reading "Egress budget"
  (`docs/edge.md:1962-1983`): once the count reaches it, all relayed
  connections together are paced to 256 KiB/s until the month ends, for
  everyone, except connections already at a regional relay, which stay
  unpaced until they end (`docs/edge.md:1976-1978`). Changing it also
  restarts the edge.
- **No edge restart in working hours without notice.** A restart drops
  every connection. Nothing in this handoff needs one; step h is written,
  not run.
- **No promotion, channel change or `aether-edge-update --rollback`** as
  part of this (`docs/edge.md:2120-2127`, `:2236-2246`).
- **No stop of `aether-edge-update.service`**: it rolls back the switch it
  interrupts (`docs/edge-retire.md:1093-1094`).
- **No `sqlite3` query or restore on the live `edge.db`**, and no `serve` on a
  scratch copy.
- **No operator command with another binary** than the running edge's
  (`docs/edge.md:2300-2302`).
- **No `--with-key` in any scheduled job.**
- **No credentials, keys, tokens, names, logins, emails, host names,
  addresses or server ids in any report.**

## 5. Checklist to send back

Fill in and send to the liaison. Numbers, times and yes or no only.

```
form: compose | systemd        proxy: traefik | nginx | none       updater: yes | no
A1  CPUs:        memory MiB:        provider/plan:        transfer allowance:        last bill:
A2  (time UTC) claimed / unclaimed / splices / carried (sum) / egress month bytes / throttled
    working hour:
    night:
    weekend:
A3  egress budget:
A4  servers by policy: account=     approved-devices=
    egress by month:
    member rows:          servers with members:
A5  memory (with time):
A6  fsync ms per write: run1=     run2=     run3=        nproc:
A7  worker_connections:
A8  journal covers:      updates:      rollbacks:      holds:      container restarts (since its creation date):
A9  last update (or none): S (before)=     n (at pass)=     T s=        any server-count rollback:
A10 origins recorded: yes | no
A11 newest backup age:      count:      size:      data volume use %:      backup timer: yes | no
A13 accounts active=   blocked=   devices=   servers claimed=   ownerless=   blocked=
B.a SERVER_WAIT now:        reasoning (T, S, S'):
B.b OnFailure drop-in: yes | no        notifier tested: yes | no
B.c worker_connections now: (or n/a)
B.d probes running from outside: yes | no      hosts covered (count):      history kept since:
B.e drill: form (same host | separate machine)   backup s=   copy off+fetch s=   restore s=   checks s=   size=
       counts matched: yes | no      key fingerprint matched: yes | no
B.f hourly timer: yes | no   retention:   off-host copy: yes | no   no .key files: yes | no
B.g offline key copy exists: yes | no      matches: yes | no
B.h leak procedure written and kept by the owner: yes | no
```
