# 3 · What stayed visible

[All pictures beside the design links and measurements](measurements.md) · [Focus and scroll transcript](focus.md) · [Up, Down and Tab follow-up](keys.md)

I opened the same question from Needs you and the Assistant, with B selected. The desktop viewport was 1440 × 900. The touch view used 390 × 844, plus 360 × 844 and 320 × 844 in Compare. I used the system theme preference and emulated each color scheme. Browser chrome, the software keyboard and a physical phone were outside the test.

| State | What I saw |
|---|---|
| Open | Confirm B was visible at the start. With current pictures the other action was Answer in words. |
| Stale | A commit produced one warning and added Ask for new pictures. On the phone Confirm filled its own line. |
| Stopped | After waiting 5.35 seconds I made another commit during Confirm's list request. The send stopped with “This decision changed. Review it again.” above the picture controls. Both notices fit and Confirm stayed available. |
| Words | The text box, Cancel and Send answer replaced the option actions. No Confirm while writing. |
| Compare | The columns measured 3:1 on desktop and 2:1 on all three phone widths. At 320 the columns measured 172 and 86 pixels. The phone image is cropped at the bottom inside Compare. Zoom shows the whole image. |
| Two phone captures | C has a second real capture of the same static chart. The pager wraps under the phone picture. |
| Download failure | I aborted the phone artifact download for B in Chromium. “Could not load this picture”, “Failed to fetch” and Retry fit even at 320. The desktop picture still loaded. |
| Zoom | The modal covers the decision controls. Fit showed 76% for the desktop capture and 81% for the phone capture on desktop. On the phone it showed 27% and 66%. Switching either way gave the same values as opening directly. |
| Assistant | The panel and phone sheet both had the same B decision above the setup error. Confirm stayed visible in the decision area while the picture scrolled. The sheet covers the phone navigation. |

[Design source](../../proof/A/README.md). The design stills are dark. The light pictures are observations of the app. The references have different shell dimensions. In particular the stale reference has no available Confirm. The app allows it.

## How to read the checks

The start pictures show the top of the scroller. Each row names the action visible without scrolling. End gap is the distance in CSS pixels between the bottom of the content before the pinned row and the top of the row at full scroll. A positive gap means the last line cleared the row. No action row covered the phone tabs. The desktop navY in the transcript belongs to the header. Only the phone has bottom tabs. In Zoom the selected Fit button is disabled and does not respond to pointer hit tests. Its percentage is visible in the picture.

The scroll column gives scrollTop after a 124-pixel wheel input, 225 ms later and after a large downward wheel input. I used Playwright mouse wheel over the decision area, including for touch-sized pages. There was no observed snap back or outer page jump. A zero in all three positions means the content fit. There was no manual finger swipe.

For the focus check I used the keyboard from the selected option or Zoom area and tested the center, top and bottom of each focused control against the element at that point. A result outside the scroller ends the check. The first pass used Left and Right on several option rows. These kept focus on the same choice even when the options looked horizontal. Up and Down moved between options. Tab moved through the actions. In Zoom, Right left the whole fitted picture in view and Tab cycled through controls in the dialog.

## First desktop stale attempt

[Failure screen](stale-attempt.png). After Up then Down with Playwright's default zero key hold and 85 ms between steps, the light-theme focus trace read “A, Daily bars”, “B, Hourly map”, then “Zoom Daily bars”, “Answer in words”, “Ask for new pictures”, “Confirm A · Daily bars”. Focus had moved to B while A was selected. I had assumed B would be selected. The drive stopped before the intended change during Confirm.

```text
$ MODE=stale $H drive "$R" /tmp/p2/layout.ts --viewport desktop --label stale
drive failed: click: Timeout 8000ms exceeded.
Call log:
  - waiting for getByRole('button', { name: /^Confirm B/ }).first()
```

I repeated the drive, waiting 240 ms after each key and explicitly clicking B before testing Confirm. Both notices appeared on both widths.

## Second phone picture

I pressed Next picture for C in the light-theme keyboard follow-up. The caption and pager changed to the second capture of the same chart. [1440](second-1440.png) · [390](second-390.png) · [360](second-360.png) · [320](second-320.png)

## Key timing

I repeated the light desktop test on a [tracked edit](../walk/tracked.md). I clicked B, pressed Up then Down, and sampled focus, checked radio and Confirm 90 ms after each key release. I ran six pairs at each hold time. With a zero-millisecond Playwright hold, all six Up presses moved focus to A while B stayed selected. [Example](rapid-0-0ArrowUp.png). Down returned focus to B. With 35 and 90 ms holds, all 24 key presses kept selection and focus together. The zero-hold case shows a browser automation limit or timing sensitivity. I did not establish a mismatch with a physical keyboard. No answer was sent in the timing test.

```sh
$H drive "$R" /tmp/p2/rapid.ts
```

Each entry gives hold in milliseconds, trial, key, focus, selected radio and action label.

```text
[0, 0, "ArrowUp", "A, Daily bars", "B, Hourly map", "Confirm B · Hourly map"]
[0, 0, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[0, 1, "ArrowUp", "A, Daily bars", "B, Hourly map", "Confirm B · Hourly map"]
[0, 1, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[0, 2, "ArrowUp", "A, Daily bars", "B, Hourly map", "Confirm B · Hourly map"]
[0, 2, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[0, 3, "ArrowUp", "A, Daily bars", "B, Hourly map", "Confirm B · Hourly map"]
[0, 3, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[0, 4, "ArrowUp", "A, Daily bars", "B, Hourly map", "Confirm B · Hourly map"]
[0, 4, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[0, 5, "ArrowUp", "A, Daily bars", "B, Hourly map", "Confirm B · Hourly map"]
[0, 5, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[35, 0, "ArrowUp", "A, Daily bars", "A, Daily bars", "Confirm A · Daily bars"]
[35, 0, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[35, 1, "ArrowUp", "A, Daily bars", "A, Daily bars", "Confirm A · Daily bars"]
[35, 1, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[35, 2, "ArrowUp", "A, Daily bars", "A, Daily bars", "Confirm A · Daily bars"]
[35, 2, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[35, 3, "ArrowUp", "A, Daily bars", "A, Daily bars", "Confirm A · Daily bars"]
[35, 3, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[35, 4, "ArrowUp", "A, Daily bars", "A, Daily bars", "Confirm A · Daily bars"]
[35, 4, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[35, 5, "ArrowUp", "A, Daily bars", "A, Daily bars", "Confirm A · Daily bars"]
[35, 5, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[90, 0, "ArrowUp", "A, Daily bars", "A, Daily bars", "Confirm A · Daily bars"]
[90, 0, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[90, 1, "ArrowUp", "A, Daily bars", "A, Daily bars", "Confirm A · Daily bars"]
[90, 1, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[90, 2, "ArrowUp", "A, Daily bars", "A, Daily bars", "Confirm A · Daily bars"]
[90, 2, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[90, 3, "ArrowUp", "A, Daily bars", "A, Daily bars", "Confirm A · Daily bars"]
[90, 3, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[90, 4, "ArrowUp", "A, Daily bars", "A, Daily bars", "Confirm A · Daily bars"]
[90, 4, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
[90, 5, "ArrowUp", "A, Daily bars", "A, Daily bars", "Confirm A · Daily bars"]
[90, 5, "ArrowDown", "B, Hourly map", "B, Hourly map", "Confirm B · Hourly map"]
```
