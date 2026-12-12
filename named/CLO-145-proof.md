# Named Codex login in Cloudfield

This private test used an invented login and a local Codex stand-in.
The excerpts omit session and login IDs. The key prompt hides input.
The stand-in accepted the fixture locally. No request went to a provider.

## Named API key

```console
$ cloudfield agent login codex --as work --with-api-key
This named Codex login is billed per use.
OpenAI API key (input hidden) >
Saved Codex API key for work. Access is unverified. Start a session with cloudfield session --agent codex --login work

$ cloudfield session "inspect the output" --agent codex --login work --mode background
session <id> running
started on your login work; billed per use

$ cloudfield agent logins remove work --agent codex --yes
cloudfield: rpc error -32003: login "work" is in use by your sessions <id> (end them, or free the sandbox of one that has ended)
```

## Named ChatGPT login

A local stand-in completed the device flow. The subscription usage endpoint
in this verification build pointed to a loopback server. Each command below
shows the relevant line of output.

```console
$ cloudfield agent login codex --as work
Saved Codex login work: subscription. Start a session with cloudfield session --agent codex --login work
```

```console
$ cloudfield session "Check the project build" --agent codex --login work --mode enhanced
session <id> running
```

The failed Enhanced session still held the login.

```console
$ cloudfield session "Check the project build" --agent codex --login work --mode standard
cloudfield: rpc error -32003: store: conflict: named ChatGPT login <id> is in use. Concurrent sessions could refresh it twice. Use a different login for a separate session
```

After ending that session and freeing its sandbox, the example command from the dashboard worked.

```console
$ cloudfield session "review the tests" --agent codex --mode standard --login work --no-fallback
session <id> running
```

The server reported the same named login with fallback disabled. The local stand-in confirmed the selected home.
