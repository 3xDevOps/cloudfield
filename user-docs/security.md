# Who can see my work?

Start with the workspace, the project you share with teammates. Check
who has access before you open a session with private code or sign in
to another service.

## Your team

A viewer can read work in the workspaces they can access. A collaborator
can also start tasks. By default, collaborators can steer one another’s
sessions. That includes sending instructions and responding to requests.

A session can use the launcher’s agent login and GitHub credentials. A teammate
steering the session can ask the agent to take actions that use those
credentials or incur charges. Check who can steer before you start.

Closing a session leaves its history on the server. People who can view
it can still read recordings, messages and retained screenshots. Anyone
with access to the server’s data directory can also read stored credentials.

[Compare roles](../docs/teams.md#roles) before you
[invite a teammate](teams.md).

## Your agent

Each session runs in its own virtual machine on your server, on its own
branch. The agent can read the code you give it and use tools and logins
available in its environment.
Your agent provider receives the prompts and context its tool sends.
Check your provider’s data policy before working on sensitive material.

## Your connection

```mermaid
flowchart TD
    accTitle: How your computer reaches Cloudfield
    accDescr: Your computer signs in with GitHub through Cloudfield's relay. It then reaches your server through the relay or over a private network. The server connects out to the relay.
    C[Your computer] -->|Private network| S[Your Linux server]
    C -->|GitHub sign-in| R[Cloudfield relay]
    S -->|Outbound connection| R
```

Everyone signs in with a GitHub account through Cloudfield’s relay. After
that, a private network can carry the connection straight to the server.
With Cloudfield’s relay, both computers connect out. SSH encrypts the
dashboard traffic between them. The relay sees IP addresses, who signs
in and which server they reach. An invitation can send your GitHub login
or email and role to the relay before you sign in.

[Remote MCP connectors](../docs/connectors.md)
work differently: the relay can read tool requests, results and tokens. The
client receives the results and may pass them on to other services. Even
read-only access can disclose code.

[Choose a connection](../docs/networking.md#which-path-to-use) or
[see what is stored and sent](../docs/privacy.md).

## Remove access or data

[Deleting your edge account](../docs/privacy.md#deleting-your-data) does
not delete your server membership or your work. Ask the server administrator
about removing your membership, session history and backups. Providers and
connected apps may keep their own copies.

## Report a security issue

Email [team@cloudfield.ai](mailto:team@cloudfield.ai) privately.
Keep details out of public issues.
