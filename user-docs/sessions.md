# Run and steer a task
If [your coding agent](harnesses.md) supports Enhanced mode, give it one task and test the result in the dashboard.

A **workspace** holds your repository and its starting branch. A **session**
gives one agent a copy of the project in its own virtual machine.
Use a project you trust. Setup scripts can run at launch, and your agent can
change files and run commands without asking.

## Launch a session

1. On your computer, open **Home** → **New session**. Select your workspace,
   your agent and **Enhanced**. Check the starting branch and keep **New**
   to work on a separate branch.
2. In **Task**, describe the change, its limits and how to check it.
   For a web app with a sign-in form, try this.

   > Show a message when someone submits the form without an email.
   > Keep the layout. Test an empty field and a valid address.
   > Start the app and give me its address. Leave the edit uncommitted.

3. Check the task, then choose **Launch**. Look for your words as the
   first message in **Chat**.

## Steer the work

Read the agent’s reply and check the files it touches. If it starts to
redesign the page, send “Keep the layout and change only the validation
message.” Check the next edit in **Changes**.

If the session appears in **Needs you**, open it. Read the question and
check what any command will do before approving it. Check **Chat** for
the agent’s next reply.

## Try the result

Open **Browser** in the session. Enter the address your agent gave you.
Here, `localhost` reaches the app in the session. Submit the form twice.
The new message should appear only for the empty field.

If the page won’t load, ask your agent to check the process and port.
If the test fails, send the input and what happened. Try both inputs
again before you [review the diff](review.md).

If **Launch** fails, read the error below **Task** and
[troubleshoot the launch](failure-handling.md) before trying again.

[Get notified when a task needs you](watches.md)
