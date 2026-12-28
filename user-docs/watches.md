# Get notified
If you follow a coding task, get a notice when the agent needs you or finishes.

A **session** is an agent working on a task. A **watch** tells Cloudfield
which changes to report to you. The server keeps checking after you close
the dashboard.

## Follow a session

1. Open a running session. In **More**, choose **Watch…**.
   Check that **Needs you** and **Finished** are selected.
2. Click **Watch**. Read the confirmation to see where notices will go.
   Select **View watch** and check the session and both conditions.
3. Open a notice to return to the task. Check the question or review the
   result. You still decide whether to approve an action or
   [publish a change](review.md).

## If a notice is missing

Open **Settings → Watches**. Check the watch's state and last notice.
Choose **All** to include ended watches. Clear **Finished** when setting
up a watch if you only want questions, permission requests and blockers.
For device alerts, [enable push notifications](../docs/networking.md#notifications).

## Answer from Slack

Slack direct messages work independently of watches. Your admin must
[set up Slack](../docs/slack.md#set-it-up) first.

1. Open **Settings → Notifications → Slack**. Click **Link Slack**.
   Check the bot name and the one-time code.
2. Within ten minutes, send the code privately to that bot. Click
   **Check again**. Look for `Linked to Slack user` and your user ID.
   If the code expires, click **New code** and send the replacement.
3. Use the bot's answer buttons. If there are none, follow its instructions
   to answer in the dashboard or session terminal. A thread reply sends
   a separate message. Use it only when the bot offers that option.

[Watch a pull request](../docs/watches.md#pull-requests-and-ci)
