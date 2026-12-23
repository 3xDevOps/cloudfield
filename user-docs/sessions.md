# Run and steer a task

A session gives one coding agent a task and its own virtual machine, with
a separate copy of your project and a Git branch. Choose a workspace, the
project and starting branch you want to work from.

## Give the agent a clear finish line

On the **Board**, choose **New session**. Select your agent and
**Enhanced**. In **Task**, describe what should change and how to check it.
For example, in a web app with a sign-in form, try this.

> Show a clear message when someone submits the form without an email.
> Keep the rest of the form unchanged. Test the empty field and a valid
> address. Start the app and tell me the address so I can try it.

Click **Launch**. The first session may take longer while the server
downloads the files it needs.

## Check progress

Open **Chat** to read the agent’s plan. If it’s about to change too much,
send a narrower instruction, such as “Keep the current layout and only
change the validation message.”

If the session appears in **Needs you**, open it and read the question
before answering. Check what an action will change before approving it.

## Try the result

Open **Browser** and enter the address the agent gave you. Here,
`localhost` reaches the app inside the session. If the page won’t load,
ask the agent to check that the app is still running and confirm its port.

Try both inputs yourself. Tell the agent exactly what you saw if one
behaved differently than expected. Then [review the diff](review.md).

[Get notified when a task needs you](watches.md)
