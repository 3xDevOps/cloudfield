# Dashboard with an older server

The private instance ran the client and server from [#2627 at 22aa76913](https://github.com/3xDevOps/cloudfield/commit/22aa76913bcd45d8190f6c5bc1a754aecfafa8df), before the rebase. This server supports `auto-allow` and does not yet advertise `permission-prompt-defaults`. The verify-cloudfield driver used two made-up members and a scripted adapter in dark mode.

| Check | Result | Desktop 1280 × 720 | Phone 412 × 839 |
| --- | --- | --- | --- |
| Settings → Launch | Always allow in all my sessions was off. | [Settings](settings-desktop.png) | [Settings](settings-phone.png) |
| New session → Enhanced | Ask me was selected. Auto-allow was absent. | [Enhanced](launch-desktop.png) | [Enhanced](launch-phone.png) |
| New session → Standard | No tool approval setting. | [Standard](standard-desktop.png) | [Standard](standard-phone.png) |
| New session → Background | No tool approval setting. | [Background](background-desktop.png) | [Background](background-phone.png) |

All four checks passed at both widths. The driver closed the browser and the private stack was removed.
