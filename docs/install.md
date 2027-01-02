# Install Cloudfield

Use this guide to set up a new Linux server, where your agents run, and
connect your computer, where you work and control them.
You’ll finish with a running session and a way to check both machines.

<a name="server-prerequisites"></a>
<a name="hosts-for-vm-sessions"></a>

Prefer a coding agent? Use the [installation instructions](onboarding/install.md).
Already installed? Follow the [setup guide](onboarding/onboard.md).
If you see **Copy setup prompt** during onboarding, paste that prompt
into the coding agent on your computer.

## 1. Check the server

Start with a fresh x86-64 Linux server with systemd, sudo, curl and hardware
virtualization. Ubuntu or Debian and more than 32 GB of RAM are recommended.
On a cloud VM, enable nested virtualization.

The installer adds missing packages with `apt-get`. On a distribution without
it, the installer stops and names them. Install them with your package manager,
then run it again. It looks for `virtiofsd` at `/usr/libexec/virtiofsd`.

Run these commands on the server.

```sh
uname -rm
ls -l /dev/kvm
df -h /var/lib
```

Look for Linux 6.8 or newer, `x86_64` and a device named `/dev/kvm`.
If the device is missing, check the machine’s virtualization settings
before continuing. Use a spare disk of at least 16 GiB or leave at least 46 GiB free on the filesystem containing `/var/lib`.

## 2. Install the server

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --server
```

For a permanent server, we recommend an empty spare disk.
The installer skips disks containing data. Scanning can take minutes.
When it asks whether to format a disk, check the name and size
before agreeing because **formatting erases the entire disk**.

Without a spare, the installer offers to create one XFS file on your
existing disk. Review the space it will use before accepting.

On XFS with reflink, there’s no storage question. Wait for each prompt.
Type `yes` to approve the proposed storage. If asked, type `yes` to
install the missing packages and start Docker. Enter stops the install.

When you see `Done: the server is running.`, check the service and connection.

```sh
sudo systemctl is-active cloudfield-server
sudo cloudfield-server edge status
```

Look for `active` and a `connection` line beginning with `connected since`.
If the service fails, run `sudo journalctl -u cloudfield-server -n 50`.
If the relay is disconnected, [check the connection](edge.md#checking-the-connection).

## 3. Connect your computer

On your Mac or Linux computer, run

```sh
curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install-app.sh | sh
```

In the app, [Sign in and claim the server](quickstart.md#3-connect-to-the-server).
Keep the claim link private. The first person to use it owns the server.

In a terminal on your computer, run

```sh
"$HOME/.local/bin/cloudfield" status
```

Check the server version beside `server` and your role beside `member`.
[Choose your agent and launch your first session](quickstart.md#4-start-a-session).

To launch later, select **Skip and go to board** under **First session**.
This clears your draft. Reopen onboarding from **Settings → Setup guide → Open guide**.

## Reference

- [Verify a release](client-install.md#verified-releases)
- [Server administration](server-admin.md) covers host requirements, configuration and resource limits.
- [Back up or restore Cloudfield](server-recovery.md).
- [Uninstall Cloudfield](uninstall.md).
- [Connect another device or add a server](../user-docs/install.md).
- [Troubleshoot installation](../user-docs/failure-handling.md).

<a name="moving-the-data-directory-to-xfs"></a>

### Make the data disk

**Stop if the directory contains files.** [Back up the server](server-recovery.md)
and verify the backup before touching the disk. For a new server, use
[step 2](#2-install-the-server).

### Windows install script

[Download and run the Windows installer](client-install.md#windows-install-script).

### Desktop app

[Choose the desktop installer for your computer](client-install.md#desktop-app).

### Android app

[Install the Android app and connect your phone](client-install.md#android-app).
