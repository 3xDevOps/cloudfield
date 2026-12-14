# Tracked edit at the capture commit

I also edited README.md inside the test checkout with `echo edit >> README.md` and made no new commit. I opened the question for a keyboard check, then selected and confirmed B on a new page.

```text
dcecb95914745b6298e0ddec9c2acf784ce50afb
 M README.md
{'question_id': 'q-bncm4436fy', 'version': 1}
```
[before 1440](tracked-before-1440.png) [before 390](tracked-before-390.png)

[after 1440](tracked-after-1440.png) [after 390](tracked-after-390.png)


**2026-12-14T10:20:54.553Z** list

```text
{
  "current_revision": "dcecb95914745b6298e0ddec9c2acf784ce50afb",
  "current_dirty": true
}
```

**2026-12-14T10:20:54.599Z** list

```text
{
  "current_revision": "dcecb95914745b6298e0ddec9c2acf784ce50afb",
  "current_dirty": true
}
```

**2026-12-14T10:20:54.847Z** list

```text
{
  "current_revision": "dcecb95914745b6298e0ddec9c2acf784ce50afb",
  "current_dirty": true
}
```

**2026-12-14T10:20:55.664Z** notice

```text
[
  "Pictures out of date. The session has uncommitted changes since dcecb95. These pictures were taken before them."
]
```

**2026-12-14T10:20:55.664Z** Confirm

**2026-12-14T10:20:55.743Z** answer

```text
{
  "question_id": "q-bncm4436fy",
  "option_id": "b",
  "shown_checkout": {
    "revision": "dcecb95914745b6298e0ddec9c2acf784ce50afb",
    "dirty": true
  },
  "version": 1
}
```

**2026-12-14T10:20:55.744Z** list

```text
{
  "current_revision": "dcecb95914745b6298e0ddec9c2acf784ce50afb",
  "current_dirty": true
}
```

**2026-12-14T10:20:55.776Z** result

```text
[
  200,
  {
    "state": "answered",
    "version": 1
  }
]
```

**2026-12-14T10:20:56.770Z** receipt

```text
Answer sent to the session
Confirmed B · Hourly map
Pictures were out of date · dcecb95
Desktop and phone · dcecb95
```

**2026-12-14T10:20:56.774Z** history

```text
{
  "id": "q-bncm4436fy",
  "state": "answered",
  "asked_at": "2026-12-14T10:20:37.530259905Z",
  "closed_at": "2026-12-14T10:20:55.752300747Z",
  "answer_option": "b",
  "answer_kind": "option",
  "answer_version": 1,
  "answer_checkout": "dcecb95914745b6298e0ddec9c2acf784ce50afb",
  "answer_checkout_dirty": true,
  "answer_checkout_observed_at": "2026-12-14T10:20:54.300687213Z",
  "pictures_out_of_date": true
}
```

**2026-12-14T10:20:56.993Z** mail

```text
Your question q-bncm4436fy ("How should Insights show session activity?"), version 1, was answered: admin chose option b: "Hourly map"
The pictures were out of date: taken at dcecb95914745b6298e0ddec9c2acf784ce50afb, your checkout was at dcecb95914745b6298e0ddec9c2acf784ce50afb with uncommitted changes when the server read it, 1 s before the answer.
Option b picture 1: desktop, packet evid-nzs26axb4m, artifact 6e188419f9dabd071e9d42ab85e4465b, digest sha256:b4a9459905ba15fde1d36957ec6aee21298b5ad1e92585b4294fe67b1c73d65c, revision dcecb95914745b6298e0ddec9c2acf784ce50afb.
Option b picture 2: phone, packet evid-vdeg3d3hqy, artifact ab7b5934a32b326dc11319294cac1dad, digest sha256:f573c5f2b4ccb73d444b48a67b3ab499faf0162edbcb1ab357d997dbac39b7a6, revision dcecb95914745b6298e0ddec9c2acf784ce50afb.
```
