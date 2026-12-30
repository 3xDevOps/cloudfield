# Who can see my work?
If you share a project, check who can direct your agent before you give it private code or credentials.

## Your team

A workspace is a project you share on the server. A session is one
agent task. A viewer can read work in accessible workspaces. A
collaborator can also launch tasks. By default, collaborators can steer
each other's sessions, including sending instructions and answering requests.

Anyone steering your session can spend money or act through the agent
login and GitHub credentials it can use. Protection still lets viewers
read the session. If they must never see the work, stop here and ask
your administrator to check [workspace access](../docs/teams.md#workspace-access).

On **your computer**, sign in to the Cloudfield client. Run `bash` in a
terminal first. Paste one block at a time and enter the requested name or ID.

1. Check the policy before you start a session.

   ```sh
   read -r -p 'Workspace name or ID: ' workspace &&
     "$HOME/.local/bin/cloudfield" workspace settings --workspace "$workspace"
   ```

   Check the workspace name. Under `message others`, `admins-only`
   limits control to the session owner and admins. With `everyone`,
   other collaborators can also control or stop your session.

2. To restrict an existing session you own, run this before sharing
   anything sensitive. Other collaborators lose control.

   ```sh
   read -r -p 'Session ID: ' session &&
     "$HOME/.local/bin/cloudfield" protect "$session"
   ```

   Look for `protected` followed by that ID. If you cannot protect it,
   ask a workspace admin. Protection cannot undo earlier actions.

Closing leaves messages, recordings and retained screenshots available
to people who can view the session. Anyone with access to the server's
data directory can also read stored credentials.

## Your agent

Your agent works on its own branch in a container or virtual machine.
It can use the code, tools and logins available there. Check your
provider's data policy for the prompts and context its tool sends.

## Your connection

GitHub sign-in goes through Cloudfield's relay. An invitation can send
your GitHub login or email and role there before you join. You can then
connect directly over a private network. For relayed connections, both
ends connect out. SSH encrypts dashboard traffic. The relay sees IP
addresses, who signs in and which server they reach.

The relay can read [remote connector](../docs/connectors.md) requests,
results and tokens. Even read-only tools can disclose code. Clients
can share results with other services.

[Hosted dictation](../docs/privacy.md#dictation) sends microphone audio
through your server and a dictation relay to Deepgram in the US. Choose
local dictation if offered, or type instead, to keep audio off that service.

## Remove access or data

[Edge account deletion](../docs/privacy.md#deleting-your-data) leaves
server membership and work intact. Ask the administrator about removing
membership, history and backups. Providers and connected apps can keep copies.

## Report a security issue

Email [team@cloudfield.ai](mailto:team@cloudfield.ai) privately. Keep details out of public issues.

[Compare roles](../docs/teams.md#roles) · [Invite teammates](teams.md) · [Choose a connection](../docs/networking.md#which-path-to-use)
