# 6 · Notice frequency

**All three answers at the end of the wait showed the warning.** Earlier openings often looked current. I saw the warning in 12 of 33 openings (36%). These are three questions sampled repeatedly on a fixed timetable. They cannot estimate how often real people see this warning.

| Seconds between commits | Commits | Openings with notice | First visible sample (zero-based) | Warning at Confirm | Stored mark |
|---:|---:|---:|---:|---|---|
| 4 | 5 | 5/11 | 6 | Yes | Yes |
| 9 | 2 | 5/11 | 6 | Yes | Yes |
| 15 | 1 | 2/11 | 9 | Yes | Yes |

I returned to the clean capture commit for each question and waited 5.4 seconds after asking it. The mock's message ran the following script in /workspace using the same Git setup as the [walk](../method.md). The first commit came after N seconds. With the decision still waiting, I reopened it on desktop and selected B on a two-second schedule, starting when the message command returned. I checked the visible notice after selection, then pressed Confirm on the last opening. Times are actual sample times, so they include navigation and rendering. The list response time is when Chromium received data, not the start of the server's checkout read.

```sh
$H drive "$R" /tmp/p2/freq.ts
# Each interval used cloudfield message "$session" "run sh /tmp/tick $N"
date -u +%T >/tmp/commits
for i in $(seq 1 $((20 / $1))); do
  sleep "$1"
  echo more >> insights.txt
  git add insights.txt
  git commit -qm change
  echo "$(date -u +%T) $(git rev-parse HEAD)" >>/tmp/commits
done
```

At four seconds, a commit was logged at 10:19:05. The screen still showed the original revision at 10:19:14.202. The first visible change at 10:19:16.496 was already the third commit. The server can reuse a read for five seconds and retain an older one when another fails. The trace cannot identify the reason for each reuse. The last press in this trial carried the fourth commit although the mock had already made five. At nine and fifteen seconds the last answer recorded the final commit.

## Every 4 seconds

[n4-sample0](n4-sample0.png) [n4-sample10](n4-sample10.png) [n4-sample6](n4-sample6.png)

| Sample | Screen UTC | List response UTC | Revision | Dirty | Notice |
|---:|---|---|---|---|---|
| 0 | 10:19:04.842 | 10:19:04.342 | dcecb95 | False | None |
| 1 | 10:19:06.513 | 10:19:06.118 | dcecb95 | False | None |
| 2 | 10:19:08.487 | 10:19:07.832 | dcecb95 | False | None |
| 3 | 10:19:10.577 | 10:19:10.197 | dcecb95 | False | None |
| 4 | 10:19:12.119 | 10:19:11.807 | dcecb95 | False | None |
| 5 | 10:19:14.202 | 10:19:13.827 | dcecb95 | False | None |
| 6 | 10:19:16.496 | 10:19:16.238 | 1b0be11 | False | Pictures out of date. The code moved from dcecb95 to 1b0be11. These pictures were taken before the code moved. |
| 7 | 10:19:18.480 | 10:19:17.804 | 1b0be11 | False | Pictures out of date. The code moved from dcecb95 to 1b0be11. These pictures were taken before the code moved. |
| 8 | 10:19:20.470 | 10:19:19.797 | 1b0be11 | False | Pictures out of date. The code moved from dcecb95 to 1b0be11. These pictures were taken before the code moved. |
| 9 | 10:19:22.503 | 10:19:22.116 | 9963568 | False | Pictures out of date. The code moved from dcecb95 to 9963568. These pictures were taken before the code moved. |
| 10 | 10:19:24.116 | 10:19:23.799 | 9963568 | False | Pictures out of date. The code moved from dcecb95 to 9963568. These pictures were taken before the code moved. |

The mock logged its start, then commit times and revisions. The final bare revision is git rev-parse HEAD.

```text
10:19:01
10:19:05 263122b21f7b116aa48a85308cb9ddcf7cdcd2e3
10:19:09 e5d0678c26ee13b22b64089e3b58d60320f12ba6
10:19:13 1b0be11b19a2f57fac1c03fcadc53ca2688760f3
10:19:17 9963568c13fdde36e07c6a2a18e7d6f8d9d2a29d
10:19:21 ca404d547ffcf2322a8c3f60ef623f9d305fce29
ca404d547ffcf2322a8c3f60ef623f9d305fce29
```

The message, final history and session mail follow.

```text
{
  "base": "dcecb95914745b6298e0ddec9c2acf784ce50afb",
  "ask": "{'question_id': 'q-7y21rbwktp', 'version': 1}",
  "start": "2026-12-14T10:19:01.595Z",
  "msg": {
    "code": 0,
    "stdout": "message room-7wvwt5w5yv delivered to session run-16gmrxwabr\n",
    "stderr": ""
  },
  "record": {
    "id": "q-7y21rbwktp",
    "state": "answered",
    "asked_at": "2026-12-14T10:18:56.164828968Z",
    "closed_at": "2026-12-14T10:19:24.447124444Z",
    "answer_option": "b",
    "answer_kind": "option",
    "answer_version": 1,
    "answer_checkout": "9963568c13fdde36e07c6a2a18e7d6f8d9d2a29d",
    "answer_checkout_observed_at": "2026-12-14T10:19:21.547923619Z",
    "pictures_out_of_date": true
  }
}
```

```text
Your question q-7y21rbwktp ("How should Insights show session activity?"), version 1, was answered: admin chose option b: "Hourly map"
The pictures were out of date: taken at dcecb95914745b6298e0ddec9c2acf784ce50afb, your checkout was at 9963568c13fdde36e07c6a2a18e7d6f8d9d2a29d when the server read it, 2 s before the answer.
Option b picture 1: desktop, packet evid-nzs26axb4m, artifact 6e188419f9dabd071e9d42ab85e4465b, digest sha256:b4a9459905ba15fde1d36957ec6aee21298b5ad1e92585b4294fe67b1c73d65c, revision dcecb95914745b6298e0ddec9c2acf784ce50afb.
Option b picture 2: phone, packet evid-vdeg3d3hqy, artifact ab7b5934a32b326dc11319294cac1dad, digest sha256:f573c5f2b4ccb73d444b48a67b3ab499faf0162edbcb1ab357d997dbac39b7a6, revision dcecb95914745b6298e0ddec9c2acf784ce50afb.
```

## Every 9 seconds

[n9-sample0](n9-sample0.png) [n9-sample10](n9-sample10.png) [n9-sample6](n9-sample6.png)

| Sample | Screen UTC | List response UTC | Revision | Dirty | Notice |
|---:|---|---|---|---|---|
| 0 | 10:19:33.730 | 10:19:33.402 | dcecb95 | False | None |
| 1 | 10:19:36.084 | 10:19:35.415 | dcecb95 | False | None |
| 2 | 10:19:37.661 | 10:19:37.404 | dcecb95 | False | None |
| 3 | 10:19:40.118 | 10:19:39.423 | dcecb95 | False | None |
| 4 | 10:19:42.148 | 10:19:41.496 | dcecb95 | False | None |
| 5 | 10:19:43.679 | 10:19:43.379 | dcecb95 | False | None |
| 6 | 10:19:46.084 | 10:19:45.385 | 18d240d | False | Pictures out of date. The code moved from dcecb95 to 18d240d. These pictures were taken before the code moved. |
| 7 | 10:19:48.082 | 10:19:47.426 | 18d240d | False | Pictures out of date. The code moved from dcecb95 to 18d240d. These pictures were taken before the code moved. |
| 8 | 10:19:49.761 | 10:19:49.686 | 18d240d | False | Pictures out of date. The code moved from dcecb95 to 18d240d. These pictures were taken before the code moved. |
| 9 | 10:19:52.083 | 10:19:51.723 | 069c521 | False | Pictures out of date. The code moved from dcecb95 to 069c521. These pictures were taken before the code moved. |
| 10 | 10:19:53.620 | 10:19:53.442 | 069c521 | False | Pictures out of date. The code moved from dcecb95 to 069c521. These pictures were taken before the code moved. |

The mock logged its start, then commit times and revisions. The final bare revision is git rev-parse HEAD.

```text
10:19:31
10:19:40 18d240d2d4dbcd73a4b223621ceb8e9167204208
10:19:49 069c5214ec6d2f5b48d9360522fd97c9ad1b1025
069c5214ec6d2f5b48d9360522fd97c9ad1b1025
```

The message, final history and session mail follow.

```text
{
  "base": "dcecb95914745b6298e0ddec9c2acf784ce50afb",
  "ask": "{'question_id': 'q-ectqph69k4', 'version': 1}",
  "start": "2026-12-14T10:19:31.163Z",
  "msg": {
    "code": 0,
    "stdout": "message room-17p7079vt0 delivered to session run-16gmrxwabr\n",
    "stderr": ""
  },
  "record": {
    "id": "q-ectqph69k4",
    "state": "answered",
    "asked_at": "2026-12-14T10:19:25.726850429Z",
    "closed_at": "2026-12-14T10:19:53.967842145Z",
    "answer_option": "b",
    "answer_kind": "option",
    "answer_version": 1,
    "answer_checkout": "069c5214ec6d2f5b48d9360522fd97c9ad1b1025",
    "answer_checkout_observed_at": "2026-12-14T10:19:51.119030662Z",
    "pictures_out_of_date": true
  }
}
```

```text
Your question q-ectqph69k4 ("How should Insights show session activity?"), version 1, was answered: admin chose option b: "Hourly map"
The pictures were out of date: taken at dcecb95914745b6298e0ddec9c2acf784ce50afb, your checkout was at 069c5214ec6d2f5b48d9360522fd97c9ad1b1025 when the server read it, 2 s before the answer.
Option b picture 1: desktop, packet evid-nzs26axb4m, artifact 6e188419f9dabd071e9d42ab85e4465b, digest sha256:b4a9459905ba15fde1d36957ec6aee21298b5ad1e92585b4294fe67b1c73d65c, revision dcecb95914745b6298e0ddec9c2acf784ce50afb.
Option b picture 2: phone, packet evid-vdeg3d3hqy, artifact ab7b5934a32b326dc11319294cac1dad, digest sha256:f573c5f2b4ccb73d444b48a67b3ab499faf0162edbcb1ab357d997dbac39b7a6, revision dcecb95914745b6298e0ddec9c2acf784ce50afb.
```

## Every 15 seconds

[n15-sample0](n15-sample0.png) [n15-sample10](n15-sample10.png) [n15-sample9](n15-sample9.png)

| Sample | Screen UTC | List response UTC | Revision | Dirty | Notice |
|---:|---|---|---|---|---|
| 0 | 10:20:03.234 | 10:20:02.896 | dcecb95 | False | None |
| 1 | 10:20:05.586 | 10:20:04.910 | dcecb95 | False | None |
| 2 | 10:20:07.192 | 10:20:06.925 | dcecb95 | False | None |
| 3 | 10:20:09.616 | 10:20:08.963 | dcecb95 | False | None |
| 4 | 10:20:11.163 | 10:20:10.894 | dcecb95 | False | None |
| 5 | 10:20:13.581 | 10:20:12.900 | dcecb95 | False | None |
| 6 | 10:20:15.714 | 10:20:14.988 | dcecb95 | False | None |
| 7 | 10:20:17.634 | 10:20:16.980 | dcecb95 | False | None |
| 8 | 10:20:19.324 | 10:20:18.932 | dcecb95 | False | None |
| 9 | 10:20:21.575 | 10:20:21.210 | 8db5ae5 | False | Pictures out of date. The code moved from dcecb95 to 8db5ae5. These pictures were taken before the code moved. |
| 10 | 10:20:23.162 | 10:20:22.975 | 8db5ae5 | False | Pictures out of date. The code moved from dcecb95 to 8db5ae5. These pictures were taken before the code moved. |

The mock logged its start, then commit times and revisions. The final bare revision is git rev-parse HEAD.

```text
10:20:00
10:20:15 8db5ae5ac43a287726c79fd56ea20806f7541ae2
8db5ae5ac43a287726c79fd56ea20806f7541ae2
```

The message, final history and session mail follow.

```text
{
  "base": "dcecb95914745b6298e0ddec9c2acf784ce50afb",
  "ask": "{'question_id': 'q-7r9vbyb70n', 'version': 1}",
  "start": "2026-12-14T10:20:00.669Z",
  "msg": {
    "code": 0,
    "stdout": "message room-q6fq51n0px delivered to session run-16gmrxwabr\n",
    "stderr": ""
  },
  "record": {
    "id": "q-7r9vbyb70n",
    "state": "answered",
    "asked_at": "2026-12-14T10:19:55.246029682Z",
    "closed_at": "2026-12-14T10:20:23.553398994Z",
    "answer_option": "b",
    "answer_kind": "option",
    "answer_version": 1,
    "answer_checkout": "8db5ae5ac43a287726c79fd56ea20806f7541ae2",
    "answer_checkout_observed_at": "2026-12-14T10:20:20.633494382Z",
    "pictures_out_of_date": true
  }
}
```

```text
Your question q-7r9vbyb70n ("How should Insights show session activity?"), version 1, was answered: admin chose option b: "Hourly map"
The pictures were out of date: taken at dcecb95914745b6298e0ddec9c2acf784ce50afb, your checkout was at 8db5ae5ac43a287726c79fd56ea20806f7541ae2 when the server read it, 2 s before the answer.
Option b picture 1: desktop, packet evid-nzs26axb4m, artifact 6e188419f9dabd071e9d42ab85e4465b, digest sha256:b4a9459905ba15fde1d36957ec6aee21298b5ad1e92585b4294fe67b1c73d65c, revision dcecb95914745b6298e0ddec9c2acf784ce50afb.
Option b picture 2: phone, packet evid-vdeg3d3hqy, artifact ab7b5934a32b326dc11319294cac1dad, digest sha256:f573c5f2b4ccb73d444b48a67b3ab499faf0162edbcb1ab357d997dbac39b7a6, revision dcecb95914745b6298e0ddec9c2acf784ce50afb.
```
