# CLO-177 decision proof

**The person can answer in both places.** With Assistant off, a fresh phone profile opened Needs you and confirmed a picture. Only assistant.status appeared in the browser’s Assistant traffic. With the panel enabled, the person could confirm while sign-in was unavailable. The same plain question worked on both builds.

**The warning has limits.** Confirm sent an answer after a commit inside the five-second observation cache. Once a changed list was available it stopped, on both widths. A dirty checkout caused a stale reply without a visible warning. The five-minute default appeared on the next sweep, 46 seconds after its deadline. Nobody was credited.

| Part | Evidence |
|---|---|
| [A. Focus](A/README.md) | 10 of 17 reference states reached in the app. Seven linked preview and Browser states have reference images only. Eight additional views cover requests, changed Confirm, history and the other surface. |
| [B. Board](B/README.md) | 14 dark before and after pairs. All accessibility snapshots agree apart from times. |
| [C. Transcript](C/README.md) | 14 numbered scenarios and a capture-record check. The person, version, checkout, request, race, mail and access tests used private servers. The Assistant actor and connector tool used separate tests. |
| [D. Frequency](D.md) | Conditional estimate and limits of the mock sample. |
| [E. Skill](E.md) | Commands and coverage needed to repeat the work. |

The proof contains 148 real dashboard screenshots and 34 supplied references. App captures use 1440 × 900 or 390 × 844, except for one additional 1280 × 720 tab in the race. The supplied references are 1280 × 860 and 780 × 1688 on disk. They are unchanged. The server supplied the charts' revision metadata. The pictured charts themselves came from static test images.

## Revisions and isolation

```console
$ git fetch origin cloudfield/clo-177-proof
$ git switch --detach 14e3aa296
$ git rev-parse HEAD
14e3aa29606235b811d16c3c4513d06f5c9d83f4
$ git fetch origin cloudfield/needs-you-designs
$ git rev-parse FETCH_HEAD
4799fca8ef5048dda02be61fd14ddb0673cea498
$ git fetch origin main
$ git merge-base HEAD origin/main
d4f45203d0ab41a53b645e893f50bb6c519c8bbe
```

The initial local main was behind. I fetched main before selecting the comparison base. I built each revision with make build after removing session variables. The helper used a dedicated Docker daemon, busybox:1.36, two seeded members and mock. I ran the proof, then a fresh proof board, then a fresh base board. [Run checks](instances.log) show the three versions and cleanup. No product source or skill edits. No live service or real agent login was used for these checks.

The helper's doctor detected Bob's intentionally missing workspace during the access experiment. I restored the grant and it passed again. The two-tab setup timed out on the first attempt. I accidentally overlapped that waiting browser with the first checkout timing check for about 22 seconds. Subsequent drives ran serially. The proof records the failed attempt and the accepted answer during that overlap.
