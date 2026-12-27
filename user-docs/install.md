# Install on another device

Already use Cloudfield? Install a client on the new device. Your
repositories, agents and sessions stay on the server. Sign in with the
**GitHub account** you already use for Cloudfield.

Setting up the server too? Follow the [Quickstart](quickstart.md).
If you have an invitation, [join your team](join.md) first.

## Mac or Linux

For the desktop app, run this in a terminal on the new computer.

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --role client
```

The installer downloads the desktop app’s components. Follow any
instructions it prints to add `~/.local/bin` to your PATH. If the app
doesn’t open, start Cloudfield from your applications.

## Windows

Open PowerShell. Download the installer and review the file before
running it.

```powershell
Invoke-WebRequest -UseBasicParsing -Uri https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.ps1 -OutFile "$env:TEMP\cloudfield-install.ps1"
```

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File "$env:TEMP\cloudfield-install.ps1"
```

Open Cloudfield from the Start menu if it doesn’t open automatically.

## Connect the desktop app

1. Click **Sign in with GitHub**. Use the same account you used on your
   first computer.
2. Under **Your servers**, click **Open** beside your server. Compare the
   server ID with the one your admin gives you. If they match, click
   **Trust and open**.

Open a new terminal and run `cloudfield version` to check the client.
[Check the installation](../docs/install.md#desktop-app) if the app won’t start.

## Android

Download `cloudfield-android.apk` from the
[latest release](https://github.com/3xDevOps/cloudfield/releases/latest)
on your phone. Open the file and follow Android’s installation prompts.

Choose **Cloudfield Edge** and sign in with GitHub. Tap **Open** beside the
same server. Check its ID with your admin before you tap **Trust and open**.

[Other connection options](../docs/install.md#android-app)
