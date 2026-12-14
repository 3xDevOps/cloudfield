# 4 · Board comparisons

| Surface | Main d4f45203d | Proof 67e9cf3ef | Unequal pixels | Bounding box |
|---|---|---|---:|---|
| board-action-desktop | [before](board-action-desktop-base.png) | [after](board-action-desktop-proof.png) | 0 | — |
| board-action-phone | [before](board-action-phone-base.png) | [after](board-action-phone-proof.png) | 0 | — |
| board-desktop | [before](board-desktop-base.png) | [after](board-desktop-proof.png) | 0 | — |
| board-phone | [before](board-phone-base.png) | [after](board-phone-proof.png) | 0 | — |
| bob-desktop | [before](bob-desktop-base.png) | [after](bob-desktop-proof.png) | 0 | — |
| bob-phone | [before](bob-phone-base.png) | [after](bob-phone-proof.png) | 0 | — |
| filters-desktop | [before](filters-desktop-base.png) | [after](filters-desktop-proof.png) | 0 | — |
| filters-phone | [before](filters-phone-base.png) | [after](filters-phone-proof.png) | 0 | — |
| lanes-desktop | [before](lanes-desktop-base.png) | [after](lanes-desktop-proof.png) | 451 | (1404, 300, 1412, 508) |
| lanes-phone | [before](lanes-phone-base.png) | [after](lanes-phone-proof.png) | 291 | (358, 231, 362, 515) |
| past-desktop | [before](past-desktop-base.png) | [after](past-desktop-proof.png) | 193 | (8, 95, 274, 880) |
| past-phone | [before](past-phone-base.png) | [after](past-phone-proof.png) | 11 | (13, 64, 24, 207) |
| plain-answered-phone | [before](plain-answered-phone-base.png) | [after](plain-answered-phone-proof.png) | 99200 | (12, 249, 378, 805) |
| plain-desktop | [before](plain-desktop-base.png) | [after](plain-desktop-proof.png) | 1584 | (483, 361, 683, 374) |
| plain-phone | [before](plain-phone-base.png) | [after](plain-phone-proof.png) | 860 | (223, 376, 327, 388) |
| sessions-phone | [before](sessions-phone-base.png) | [after](sessions-phone-proof.png) | 0 | — |

Nine of 16 pairs match exactly. I compared unmasked RGB pixels at 1440 × 900 and 390 × 844 CSS resolution. Bounding boxes give left, top, right and bottom, excluding the final coordinates. The board pictures include the sidebar or phone tab bar. The plain pictures show the Needs you list.

* Both Lanes pairs differ in the narrow strip of timeline marks beside the current time. The four sessions started and ran for different lengths of time.
* Both plain cards show the real default deadline, 12:23 PM on main and 12:21 PM on proof. The pixel differences are confined to that line.
* In desktop Past questions, the review session in the sidebar says “now” on main and “1m” on proof. Other changed pixels above and below it differ by at most one RGB level per channel. Phone Past questions differs by 11 pixels along painted edges, at most seven levels per channel. The history text and controls agree. I could not isolate the reason for those small rendering variations.
* Immediately after the answer, main still had an Answered card and a count of one. Proof already said “Nothing needs you”. I sampled about 735 ms after the option button disappeared. [Reopening main](settled.png) gave the same empty state as [proof](plain-answered-phone-proof.png), with four different pixels at x=370. This is consistent with different refresh timing. Both histories said “You answered: Bars” and both sessions received the answer. I did not measure the time to clear continuously.

## Assistant off

I used the phone's Answer button, chose Answer: Bars in Needs you and never opened Assistant. The first request observed at the press was question.answer on both builds, with only question_id and option_id a. No version, checkout or preliminary list read. The only Assistant method observed in the page was assistant.status. The settings calls used to check the switch ran separately through the helper.

[Main requests and mail](base.md) · [Proof requests and mail](proof.md) · [Setup and failed attempts](attempts.md) · [Zoom from Past questions](zoom.md)
