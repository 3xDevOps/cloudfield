# Launch a template from a web request

As a member who can launch sessions, let Sentry, Datadog, PagerDuty,
Grafana or any other tool start an agent when it reports a problem.

A [template](teams.md#task-templates-and-schedules) is a saved task. A
**trigger** gives one tool an address that launches it. The tool sends a web
request (a webhook) to that address. The agent gets your task, then the
request.

**The task decides how far the agent goes.** Write "report the cause and
change nothing", or "fix it, merge once checks pass, then deploy". Sessions
run as you, with your GitHub access and the template's
[permission](teams.md#task-templates-and-schedules).

## Before you start

- Your server needs an [edge](edge.md#turning-it-on). Without one no tool can
  reach it, and `trigger set` says so.
- The template must launch without you: give every `{{name}}` a default.
- Anyone who can cause an error in your app can put words in its message.
  Cloudfield marks the request as outside data and tells the agent to follow
  nothing in it. That lowers the risk. For a template that merges or deploys,
  rely on GitHub branch protection and on which secrets the workspace holds.

## Connect a tool

In the dashboard:

1. Open **Automations**. If no template does what you want, save one with
   **New template**.
2. Choose the tool under **Trigger on web request**, pick the template and
   choose **Connect**.
3. Follow the steps shown. **Copy** takes the whole value. Copy the key before
   you close the dialog. It is not shown again.
4. Send a test from the tool. The dialog says **Connected** when it arrives.

Or use the CLI. On your computer, save the template, then set a trigger.
Replace `web` and `AGENT` with your workspace and agent.

```sh
cloudfield template save fix-errors --workspace web --agent AGENT \
  --task "Find the cause of this problem and open a pull request that fixes it."
cloudfield trigger set fix-errors datadog --workspace web
```

Check for `address` and, except for Sentry and PagerDuty, the
`Authorization` header. Save the key. It is not shown again. Follow the steps
for your tool, then [check it](#check-it).

### Sentry

1. Run `cloudfield trigger set fix-errors sentry --workspace web`. Copy the address.
2. In Sentry, open **Organization Settings → Integrations → Custom
   Integrations** and create an internal integration. Use the address as its
   webhook URL and turn on its alert rule action.
3. Copy the integration's client secret. Run the following and paste it at
   the hidden prompt.

   ```sh
   cloudfield trigger set fix-errors sentry --workspace web --secret
   ```

4. In each alert rule that should start an agent, send a notification to the
   integration.

Subscribing the integration to issues as well tells the agent when an issue is
resolved. It also launches a session for **every** new issue.

### Datadog

1. Open the [Webhooks integration](https://app.datadoghq.com/integrations/webhooks).
   Add a webhook with the address. Name it after the workspace and template,
   such as `cloudfield-web-fix-errors`: a monitor picks a webhook by its name,
   so each template needs its own.
2. Set its payload. `group` keeps repeats together.

   ```json
   {"title":"$EVENT_TITLE","group":"$AGGREG_KEY","status":"$ALERT_TRANSITION","link":"$LINK","text":"$TEXT_ONLY_MSG"}
   ```

3. Set its custom headers, with your key.

   ```json
   {"Authorization":"Bearer YOUR_KEY"}
   ```

4. Add `@webhook-cloudfield-web-fix-errors` to the message of each monitor that
   should start an agent. **Test Notifications** on the monitor sends a request.

### PagerDuty

1. Run `cloudfield trigger set fix-errors pagerduty --workspace web`. Copy the address.
2. In PagerDuty, open **Settings → Generic Webhooks (v3)** (**Integrations**
   on older accounts) and choose **New Webhook**. Enter the address, select
   the incident events `incident.triggered`, `incident.reopened` and
   `incident.resolved`, and choose **Add Webhook**.
3. Copy the secret PagerDuty shows. Run the following and paste it.

   ```sh
   cloudfield trigger set fix-errors pagerduty --workspace web --secret
   ```

**Send Test Event** checks the address and secret. It starts no session.

### Grafana

1. Open **Alerting → Notification configuration → Contact points** and add a
   contact point with the **Webhook** integration. Enter the address as **URL**.
2. Set **Authentication Header Scheme** to `Bearer` and **Authentication
   Header Credentials** to your key. Save it.
3. Route the alerts that should start an agent to this contact point. Grafana
   sends one request for a whole notification group, and a second alert in a
   group whose session is working counts as a repeat. Group by the labels
   that tell problems apart, such as `alertname` and `instance`.

### Any other tool

Run `cloudfield trigger set fix-errors other --workspace web`. Have the tool
send `POST` with any body of up to 1 MiB to the address, and your key as
`Authorization: Bearer YOUR_KEY`. A tool that takes only an address can use
`https://cloudfield:YOUR_KEY@` in front of the host.

The agent gets the body as sent. These JSON fields are optional.

| Field | Effect |
| --- | --- |
| `title` | Names the request in lists |
| `group` | Requests with the same value are one problem. Without it each request starts a session |
| `status` | `resolved`, `recovered`, `ok` or `closed` says the problem is gone. Any other value reports it |
| `link` or `url` | Opens the problem in the tool |

## Check it

Send a test from the tool. Open the template on **Automations**: **Launches
when** shows the last request and **Recent requests** what each one became,
with its session. `cloudfield trigger list --workspace web` shows the last
request too.

## What a request does

| Request | Result |
| --- | --- |
| A new problem | Launches the template as you. Waits while [no awake session is free](environments.md#awake-sessions), or while memory, disk or a server update holds starts back. Your access is checked again each time and the [budget](teams.md#budgets) applies. |
| The same problem while its session works on it | Counts as a repeat. Starts nothing. |
| The same problem after the session ended or its agent reported success or failure | Launches a new session. |
| The problem is resolved | Leaves the session a note. A session still waiting to start is withdrawn. |
| The problem comes back after that, with its session still open | Sends the agent a message that wakes it, at most once in 15 minutes. A return within them only counts as a repeat; the next report after them wakes it. |
| Over the limit | Listed, starts nothing. The workspace's **Activity** says so once an hour. The limit is 5 sessions an hour for each trigger. Set 1 to 60 with `--limit`. A session that failed to start counts too. |

The agent gets at most 32 KiB of a request. Cloudfield keeps a
trigger's last 100 requests and its last 100 over the limit: title, link,
time and session.

## Change or remove a trigger

In the dashboard, open the template on **Automations** and choose the tool
under **Launches when**: set the hourly limit, make a **New key…**, save a new
secret or **Disconnect…**. With the CLI:

| To | Run |
| --- | --- |
| Replace a key that leaked | `cloudfield trigger set fix-errors datadog --new-key`. The old key stops at once. For Sentry and PagerDuty, replace the secret in the tool, then use `--secret`. |
| Stop a tool | `cloudfield trigger list`, then `cloudfield trigger delete TRIGGER_ID`. Deleting the template deletes its triggers too. |

Only the trigger's creator or a workspace admin may change or delete it. It
stops launching when its creator loses access.

To change another member's trigger, even its limit, an admin takes it over,
with **Make it mine** in the dashboard or `trigger set --take-over`:
sessions run as the admin from then on, and the old key or secret stops. Put
the new key in the tool, or save a new secret with `--secret`.

## When nothing starts

The tool's delivery log shows what Cloudfield answered.

| Answer | What to do |
| --- | --- |
| `202` with `"outcome":"launching"` | Open the session from **Home**. If it is missing, **Activity** says why it could not start. |
| `202` with `joined`, `limited`, `resolved` or `ignored` | See [what a request does](#what-a-request-does). `ignored` reports no problem, such as a PagerDuty test. |
| `401 Cloudfield has no key for ...` | Save the secret of Sentry or PagerDuty with `--secret`. For another tool use `--new-key`. |
| `401 the signature does not match` | Save the tool's current secret again. |
| `401 send this address's key` | Check the header: `Authorization: Bearer YOUR_KEY`. |
| `404 no template listens at this address` | The trigger was deleted. Set it again and use the new address. |
| `503` | Wait. The server is restarting or could not store the request. Most tools send it again. |

A server that is [asleep](server-sleep.md) cannot take requests, so a trigger
keeps it awake.
