# Board and plain questions

I built each revision in turn and launched an empty two-member instance for each. Base is the fetched main merge base d4f45203d. Proof is 14e3aa296. Each side used the same four tasks, the same launch order, mock in Enhanced mode and Assistant off. IDs and clocks are independent. Desktop board views include the sidebar. The phone uses Sessions in its place.

| Mock task | Setup | Expected group |
|---|---|---|
| Build weekly insights | ask --owner with a plain question | Needs you |
| Test workspace filters | report --outcome success --summary Filters-tested | Finished, awaiting review |
| Polish the search field | cloudfield message with the mock prompt go quiet | Working |
| Add keyboard shortcuts | cloudfield close with --outcome merged | Finished |

Both desktop boards counted 1 Needs you, 1 Working, 2 Finished. The sidebar and phone broke those two results into one awaiting review and one merged. Selecting bob hid the other groups and kept the current member's Needs you item. The screen comparisons below include each corresponding .aria.txt file in this directory.

I compared RGB pixels after resampling phone captures to CSS dimensions. Ten pairs matched exactly, including both initial boards, sidebar, phone list, filter menus, filtered states and the phone after answering. All 14 accessibility snapshots matched after replacing clock times and elapsed seconds. The other four pairs differed in a phone card's vertical position after navigation, a small part of the desktop timeline, and the two plain question views with different clocks. No change to controls or counts surfaced in these checks.

| State | Main | Proof | Unequal pixels |
|---|---|---|---:|
| board-action-desktop | [before](board-action-desktop-base.png) | [after](board-action-desktop-proof.png) | 0 |
| board-action-phone | [before](board-action-phone-base.png) | [after](board-action-phone-proof.png) | 38396 |
| board-desktop | [before](board-desktop-base.png) | [after](board-desktop-proof.png) | 0 |
| board-phone | [before](board-phone-base.png) | [after](board-phone-proof.png) | 0 |
| bob-desktop | [before](bob-desktop-base.png) | [after](bob-desktop-proof.png) | 0 |
| bob-phone | [before](bob-phone-base.png) | [after](bob-phone-proof.png) | 0 |
| filters-desktop | [before](filters-desktop-base.png) | [after](filters-desktop-proof.png) | 0 |
| filters-phone | [before](filters-phone-base.png) | [after](filters-phone-proof.png) | 0 |
| lanes-desktop | [before](lanes-desktop-base.png) | [after](lanes-desktop-proof.png) | 458 |
| lanes-phone | [before](lanes-phone-base.png) | [after](lanes-phone-proof.png) | 0 |
| plain-answered-phone | [before](plain-answered-phone-base.png) | [after](plain-answered-phone-proof.png) | 0 |
| plain-desktop | [before](plain-desktop-base.png) | [after](plain-desktop-proof.png) | 1405 |
| plain-phone | [before](plain-phone-base.png) | [after](plain-phone-proof.png) | 1210 |
| sessions-phone | [before](sessions-phone-base.png) | [after](sessions-phone-proof.png) | 0 |

## Plain question

```sh
cloudfield-internal ask --owner --body 'Which chart should we use?' --option a=Bars --option b=Lines --default a --idempotency-key test-plain
```

On both builds I opened Home, hovered the desktop card or used the visible phone Answer button, and reviewed the plain question in Needs you. The phone sent “Answer: Bars”. Each browser sent question.answer with the test question ID and option_id a, without a version or a preliminary list read. The proof response added version 1. The session received one reply choosing Bars on each build.

[Base network](filter177-phone-base.json) · [proof network](filter177-phone-proof.json) · [base mail](mail-base.log) · [proof mail](mail-proof.log)
