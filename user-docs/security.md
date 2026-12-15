# Who can see my work?

Start with the workspace, the project you share with teammates. Check
who has access before you open a session with private code or sign in
to another service.

## Your team

A viewer can read work in the workspaces they can access. A collaborator
can also start tasks. By default, collaborators can steer one another’s
sessions. That includes sending instructions and responding to requests.

The session uses the GitHub account of the person who launched it.
If they choose a [shared agent account](../docs/security.md#account-sharing),
the agent uses that account’s login and quota. Check both accounts
before you let someone steer your work.

[Compare roles](../docs/teams.md#roles) before you
[invite a teammate](teams.md).

## Your agent

The agent works on its own branch on your server. It can read the code
you give it and use tools and logins available in its environment.
Your agent provider receives the prompts and context its tool sends.
Check your provider’s data policy before working on sensitive material.

## Your connection

```mermaid
flowchart TD
    accTitle: How your computer reaches Cloudfield
    accDescr: Your computer connects directly to your server over a private network or uses Cloudfield's relay. The server connects out to the relay.
    C[Your computer] -->|Private network| S[Your Linux server]
    C -->|GitHub sign-in| R[Cloudfield relay]
    S -->|Outbound connection| R
```

On a private network, your computer can reach the server directly.
With Cloudfield’s relay, both computers connect out. SSH encrypts the
traffic between them. The relay sees connection details, including IP
addresses and who signs in.

[Choose a connection](../docs/networking.md#which-path-to-use) or
[read the privacy policy](../docs/privacy.md).

## Report a security issue

Email both [hugo@cloudfield.ai](mailto:hugo@cloudfield.ai) and
[team@cloudfield.ai](mailto:team@cloudfield.ai) privately. Keep details
out of public issues.
