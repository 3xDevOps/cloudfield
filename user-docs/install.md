# Install on another device

Already use Cloudfield? Install a client on the new device. Your
repositories, agents and sessions stay on the server. These steps use
GitHub sign-in through Cloudfield’s relay.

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

1. Choose **Cloudfield relay** → **Sign in with GitHub**. Use the same
   account you used on your first computer.
2. Click **Link** beside your server. Compare the server ID with the one
   your admin gives you. If they match, click **Link and pin**.
3. If the server requires device approval, ask your admin to approve
   this computer. Look for **Connected** and click **Continue**.

Open a new terminal and run `cloudfield version` to check the client.
[Check the installation](../docs/install.md#desktop-app) if the app won’t start.

## Android

Download `aether-android.apk` from the
[Cloudfield release](https://github.com/3xDevOps/cloudfield/releases/tag/v0.10.0)
on your phone. Open the file and follow Android’s installation prompts.

Choose **Cloudfield Edge**. Sign in with GitHub and select the same server.
Check the server ID with your admin before you tap **Link and pin**.
The phone is a separate device and may need approval too.

[Other connection options](../docs/install.md#android-app)
