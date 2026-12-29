# Connect another device

Already have a Cloudfield server? Install the app on your new device
to open the same projects and sessions.

## Mac or Linux

Run this command in a terminal.

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --role client
```

Follow the installer’s instructions to add `~/.local/bin` to your PATH.
Open Cloudfield from your applications if it doesn’t start.

## Windows

In PowerShell, download the installer.

```powershell
Invoke-WebRequest -UseBasicParsing -Uri https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.ps1 -OutFile "$env:TEMP\cloudfield-install.ps1"
```

Review the file, then run it.

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File "$env:TEMP\cloudfield-install.ps1"
```

Open Cloudfield from the Start menu if it doesn’t start.

## Android

Download `cloudfield-android.apk` from the
[latest release](https://github.com/cloudfield-ai/cloudfield/releases/latest).
Open the file, follow the installation prompts and choose **Cloudfield Edge**.

## Connect to your server

1. Choose **Sign in with GitHub**. Use the account you used on your first device.
2. Under **Your servers**, select **Open** beside your server.
3. Compare the server ID with the one your admin gave you.
   Choose **Trust and open** only if they match.

Check that you can see your projects. If the app won’t start, see [Troubleshooting](failure-handling.md).

[Dictation](../docs/dictation.md) needs no device setup. If you use
hosted dictation, the same account’s monthly allowance applies on every
device. Review the microphone prompt on this device before recording.

## Add another server

1. [Install the server](../docs/quickstart.md#1-install-the-server) on the new machine.
2. On your computer, open **Settings → This computer → Link another server**.
3. [Claim the new server](../docs/quickstart.md#3-connect-to-the-server). Keep the link private.
4. In **Settings → This computer**, check **Linked server**.

[Join by invitation](join.md)
