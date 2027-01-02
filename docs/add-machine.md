# Add a machine from the dashboard

As a super admin, note **Settings → Remote access → Server id** on the
intended dashboard. If **Edge URL** shows **Off**, leave it off. The ID
is still available. With Edge on, compare it with `server id` from
`sudo cloudfield-server edge status` on the main machine.

If you also use the CLI, check `link` in `cloudfield status`. Compare the
server ID with the dashboard. For an address-only link, verify the host
and port against the known main machine address. Stop on any mismatch
or if unsure.

Open **Settings → Machines → Add machine…**. Join only a Linux machine
you control. Its administrator can read the logins of the sessions it runs.

For help with setup, use the [agent guide](onboarding/add-machine.md).
If you see **Copy machine prompt**, paste that prompt into your coding agent’s
chat. Keep the join code and fingerprint out of chat.

1. On the **main machine**, [back up the stopped server](server-recovery.md#back-up-a-stopped-server)
   and [check the server settings](machines.md#before-you-start).
2. On the **new machine**, [check Linux, KVM, storage and network access](machines.md#before-you-start).
   If storage lacks XFS with reflink, set aside an empty, permanent spare
   disk. If you need one and have none, choose a different machine.
3. In the **dashboard**, compare the server ID with the one you noted
   if the dialog shows it. Stop if they differ.
   Enter the main machine’s SSH address and port if the new machine needs
   a different address. Select **Make a join code**.
   A new code replaces the previous one.
4. In a private terminal on the **new machine**, run the command shown.
   Its `--server --role none` flags install the program for the join.
   Keep both. `--server` alone or `--vm-server` sets up a separate server.
   If the storage check fails, the command prints steps for an empty disk before using your code. Formatting erases
   the whole disk.
   Verify it is unused and explicitly confirm its name and capacity before
   following those steps yourself. Stop if unsure. Retry the join after
   checking the storage. Enter the code when asked and choose a name.
   At `join? [y/N]`, check the printed address and compare the full server
   ID with the dashboard ID. Answer no if either differs or you are unsure.
   Keep the printed fingerprint in view.
5. In the **dashboard**, select **Done**. Compare the machine’s **Fingerprint**
   with the one in the terminal. If they match exactly, set **New sessions**
   to **On** and confirm. If they differ, leave the machine off and investigate.

Lost the join terminal? Leave the machine off. If it was never turned on
and has zero sessions, [remove it](machines.md#remove-a-machine) and
repeat steps 3 to 5 with a new code. Stop on any warning about data loss.

Look for **On** and **Connected** in **Machines**.
If the join stalled or the machine takes no sessions,
[check the connection and server settings](machines.md#join-and-launch-reference).
