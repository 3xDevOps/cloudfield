[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$OldCli,
    [Parameter(Mandatory = $true)][string]$NewCli,
    [Parameter(Mandatory = $true)][string]$FakeRelease,
    # The desktop app built for $OldVersion; the new release publishes it plus a marker file.
    [Parameter(Mandatory = $true)][string]$DesktopZip,
    [Parameter(Mandatory = $true)][string]$OldVersion,
    [Parameter(Mandatory = $true)][string]$NewVersion,
    [Parameter(Mandatory = $true)][string]$Playwright,
    [ValidateSet('amd64', 'arm64')][string]$Arch = 'amd64'
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$PSNativeCommandUseErrorActionPreference = $false
if ($env:OS -ne 'Windows_NT') { throw 'This scenario requires Windows.' }
if ($env:GITHUB_ACTIONS -ne 'true' -or $env:RUNNER_ENVIRONMENT -ne 'github-hosted') {
    throw 'This scenario changes machine certificates, the user PATH and the Start Menu, and requires a disposable GitHub-hosted runner.'
}
$initialPreferences = Get-MpPreference
if ((Get-MpComputerStatus).RealTimeProtectionEnabled -ne $true) {
    throw 'Enable Defender realtime protection before running this scenario.'
}
$scanningFlags = @('DisableRealtimeMonitoring', 'DisableIOAVProtection', 'DisableBehaviorMonitoring',
    'DisableScriptScanning', 'DisableArchiveScanning', 'DisableBlockAtFirstSeen')
foreach ($flag in $scanningFlags) {
    if ($initialPreferences.$flag) { throw "Defender $flag is enabled; scanning would be incomplete." }
}
# The two exclusions scripts/windows-defender.ps1 -Mode Prepare -FakeRelease leaves: GitHub's
# hosted runner agent and the fake release server, a test fixture that nothing ships.
$exclusions = @("$env:SystemDrive\Users\*\AppData\Local\Temp\provjobd.exe*", [IO.Path]::GetFullPath($FakeRelease)) | Sort-Object
if ((($initialPreferences.ExclusionPath | Sort-Object) -join "`0") -ne ($exclusions -join "`0") -or $initialPreferences.ExclusionProcess -or $initialPreferences.ExclusionExtension) {
    throw "Run this scenario in a disposable runner whose only Defender exclusions are $($exclusions -join ' and ')."
}
$knownDetections = @(Get-MpThreatDetection | ForEach-Object { $_.DetectionID })
$node = (Get-Command node.exe -CommandType Application | Select-Object -First 1).Source
$installer = Join-Path $PSScriptRoot 'install.ps1'

$root = Join-Path ([IO.Path]::GetTempPath()) ('Cloudfield update ' + [guid]::NewGuid().ToString('N'))
$saved = @{}
foreach ($name in @('LOCALAPPDATA', 'CLOUDFIELD_CONFIG_DIR', 'HTTPS_PROXY', 'CLOUDFIELD_NO_UPDATE_CHECK', 'CLOUDFIELD_BIN',
        'CLOUDFIELD_BASE_URL', 'CLOUDFIELD_REPO', 'CLOUDFIELD_VERSION', 'CLOUDFIELD_ROLE', 'CLOUDFIELD_BIN_DIR')) {
    $saved[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}
$releases = @()
$taskName = 'cloudfield-daemon'
$exeAsset = "cloudfield-windows-$Arch.exe"
$zipAsset = "cloudfield-desktop-windows-$Arch.zip"
$programs = [Environment]::GetFolderPath([Environment+SpecialFolder]::Programs, [Environment+SpecialFolderOption]::DoNotVerify)
$shortcut = Join-Path $programs 'Cloudfield.lnk'
$proxy = $null

function Invoke-Native([string]$Exe, [string[]]$Arguments, [int]$TimeoutSec = 300) {
    $start = New-Object System.Diagnostics.ProcessStartInfo
    $start.FileName = $Exe
    $start.Arguments = $Arguments -join ' '
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $p = [Diagnostics.Process]::Start($start)
    $outTask = $p.StandardOutput.ReadToEndAsync()
    $errTask = $p.StandardError.ReadToEndAsync()
    if (-not $p.WaitForExit($TimeoutSec * 1000)) {
        & "$env:SystemRoot\System32\taskkill.exe" /PID $p.Id /T /F | Out-Null
        $exited = $p.WaitForExit(10000)
        Write-Host "> $Exe $Arguments (killed after ${TimeoutSec}s; exited: $exited)"
        # A child that survived the kill still holds the pipes, whose reads
        # end only when it does, so they get a short wait.
        foreach ($task in $outTask, $errTask) {
            if ($task.Wait(1000)) { Write-Host $task.Result }
        }
        throw "$Exe $Arguments did not finish in ${TimeoutSec}s"
    }
    $p.WaitForExit()
    $result = [pscustomobject]@{
        Code = $p.ExitCode
        Out  = $outTask.Result
        Err  = $errTask.Result
    }
    Write-Host "> $Exe $Arguments (exit $($result.Code))"
    Write-Host $result.Out
    Write-Host $result.Err
    return $result
}

function Assert([bool]$Condition, [string]$Message) {
    if (-not $Condition) { throw "ASSERT: $Message" }
    Write-Host "ok: $Message"
}

# Get-FileHash opens without FileShare.Delete, so an update renaming
# cloudfield.exe aside while it is read fails with a sharing violation.
function Get-Hash([string]$Path) {
    $stream = [IO.File]::Open($Path, 'Open', 'Read', 'ReadWrite, Delete')
    try { [BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($stream)) -replace '-' }
    finally { $stream.Dispose() }
}

Add-Type -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.Runtime.InteropServices;
using System.Text;

public static class FileHolders {
    [StructLayout(LayoutKind.Sequential)]
    struct RM_UNIQUE_PROCESS {
        public int dwProcessId;
        public System.Runtime.InteropServices.ComTypes.FILETIME ProcessStartTime;
    }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    struct RM_PROCESS_INFO {
        public RM_UNIQUE_PROCESS Process;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 256)] public string strAppName;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 64)] public string strServiceShortName;
        public int ApplicationType;
        public uint AppStatus;
        public uint TSSessionId;
        [MarshalAs(UnmanagedType.Bool)] public bool bRestartable;
    }

    [DllImport("rstrtmgr.dll", CharSet = CharSet.Unicode)]
    static extern int RmStartSession(out uint handle, int flags, StringBuilder key);
    [DllImport("rstrtmgr.dll")]
    static extern int RmEndSession(uint handle);
    [DllImport("rstrtmgr.dll", CharSet = CharSet.Unicode)]
    static extern int RmRegisterResources(uint handle, uint nFiles, string[] files, uint nApps, IntPtr apps, uint nServices, string[] services);
    [DllImport("rstrtmgr.dll")]
    static extern int RmGetList(uint handle, out uint needed, ref uint count, [In, Out] RM_PROCESS_INFO[] info, ref uint rebootReasons);

    public static string[] Of(string path) {
        uint handle;
        int rc = RmStartSession(out handle, 0, new StringBuilder(33));
        if (rc != 0) throw new System.ComponentModel.Win32Exception(rc, "RmStartSession");
        try {
            rc = RmRegisterResources(handle, 1, new[] { path }, 0, IntPtr.Zero, 0, null);
            if (rc != 0) throw new System.ComponentModel.Win32Exception(rc, "RmRegisterResources");
            RM_PROCESS_INFO[] info = new RM_PROCESS_INFO[0];
            uint needed, count = 0, reasons = 0;
            while ((rc = RmGetList(handle, out needed, ref count, info, ref reasons)) == 234) {
                info = new RM_PROCESS_INFO[needed];
                count = needed;
            }
            if (rc != 0) throw new System.ComponentModel.Win32Exception(rc, "RmGetList");
            List<string> holders = new List<string>();
            for (int i = 0; i < count; i++) {
                string service = info[i].strServiceShortName == "" ? "" : ", service " + info[i].strServiceShortName;
                holders.Add(info[i].strAppName + " (pid " + info[i].Process.dwProcessId + service + ")");
            }
            return holders.ToArray();
        } finally {
            RmEndSession(handle);
        }
    }
}
'@

# The arm64 update leg once failed this move with a sharing violation from
# a holder nobody identified. Restart Manager names the holders, the move
# waits up to 30 s for them to let go, and the log says who they were.
function Move-Released([string]$From, [string]$To, [switch]$Force) {
    try {
        Move-Item -LiteralPath $From -Destination $To -Force:$Force
        return
    } catch [IO.IOException] {
        $failure = $_
    }
    $holders = @([FileHolders]::Of($From))
    if ($holders.Count -eq 0) {
        throw "Move-Item $From failed and Restart Manager names no process holding it: $failure"
    }
    Write-Host "Move-Item $From failed while held open by: $($holders -join '; '): $failure"
    $deadline = [DateTime]::UtcNow.AddSeconds(30)
    $left = $holders
    while ($left.Count -gt 0 -and [DateTime]::UtcNow -lt $deadline) {
        Start-Sleep -Milliseconds 100
        $left = @([FileHolders]::Of($From))
    }
    try {
        Move-Item -LiteralPath $From -Destination $To -Force:$Force
    } catch [IO.IOException] {
        throw "Move-Item $From failed again after waiting for $($holders -join '; '); still held by: $($left -join '; '): $_; first failure: $failure"
    }
    if ($left.Count -gt 0) {
        Write-Host "Move-Item $From succeeded after 30 s although Restart Manager still names: $($left -join '; ')"
    }
}

function Get-FreePort {
    $listener = New-Object Net.Sockets.TcpListener([Net.IPAddress]::Loopback, 0)
    $listener.Start()
    $port = $listener.LocalEndpoint.Port
    $listener.Stop()
    return $port
}

# A sandbox is a LOCALAPPDATA and config directory of its own, with the old
# CLI at the installer's default path unless $Empty.
function New-Sandbox([string]$Name, [switch]$Empty) {
    $local = Join-Path $root "$Name\Local"
    $env:LOCALAPPDATA = $local
    $env:CLOUDFIELD_CONFIG_DIR = Join-Path $root "$Name\config"
    New-Item -ItemType Directory -Path $local, $env:CLOUDFIELD_CONFIG_DIR | Out-Null
    $dir = Join-Path $local 'Programs\Cloudfield'
    if ($Empty) { return Join-Path $dir 'cloudfield.exe' }
    New-Item -ItemType Directory -Path $dir | Out-Null
    Copy-Item -LiteralPath $OldCli -Destination (Join-Path $dir 'cloudfield.exe')
    return Join-Path $dir 'cloudfield.exe'
}

function Get-ProcessAt([string]$Name, [string]$Path) {
    @(Get-Process -Name $Name -ErrorAction SilentlyContinue | Where-Object { $_.Path -ieq $Path })
}

function Start-Holder([string]$Exe) {
    $log = Join-Path $root ([guid]::NewGuid().ToString('N') + '.url')
    $p = Start-Process -FilePath $Exe -ArgumentList 'gui', '--url' -PassThru -WindowStyle Hidden -RedirectStandardOutput $log -RedirectStandardError "$log.err"
    $deadline = [DateTime]::UtcNow.AddSeconds(30)
    do {
        $url = Get-Content -LiteralPath $log -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($url) { return [pscustomobject]@{ Process = $p; Url = $url; Started = $p.StartTime } }
        if ($p.HasExited) { throw "cloudfield gui exited: $(Get-Content -Raw -LiteralPath "$log.err")" }
        Start-Sleep -Milliseconds 100
    } while ([DateTime]::UtcNow -lt $deadline)
    throw 'cloudfield gui did not print its URL.'
}

function Test-Holder($Holder) {
    $Holder.Process.Refresh()
    if ($Holder.Process.HasExited) { return $false }
    $response = Invoke-WebRequest -Uri $Holder.Url -UseBasicParsing -TimeoutSec 10
    return $response.StatusCode -eq 200 -and $Holder.Process.StartTime -eq $Holder.Started
}

function Set-Slow([string]$Delay) {
    Invoke-WebRequest -Uri "http://$proxy/slow?d=$Delay" -UseBasicParsing | Out-Null
}

function Assert-NoNewDetections([string]$When) {
    $detections = @(Get-MpThreatDetection | Where-Object { $_.DetectionID -notin $knownDetections })
    if ($detections.Count -gt 0) {
        throw ("Defender detected threats $When, even if remediated: " + ($detections | Format-List | Out-String))
    }
    Write-Host "ok: Get-MpThreatDetection has no new detection $When"
}

# The updater pins https://github.com. A fake-release instance answers
# CONNECT github.com:443 for it (HTTPS_PROXY) with a certificate from a
# throwaway CA, which only this machine trusts, in LocalMachine\Root.
function Start-Release([string]$Name, [string]$Assets, [string]$Latest) {
    $log = Join-Path $root "$Name-release.out"
    $ca = Join-Path $root "$Name-ca.pem"
    $p = Start-Process -FilePath $FakeRelease -PassThru -WindowStyle Hidden `
        -ArgumentList '-assets', ('"' + $Assets + '"'), '-latest', $Latest, '-ca-out', ('"' + $ca + '"') `
        -RedirectStandardOutput $log -RedirectStandardError "$log.err"
    $script:releases += $p
    $deadline = [DateTime]::UtcNow.AddSeconds(30)
    do {
        if ($p.HasExited) { throw "fake-release exited: $(Get-Content -Raw -LiteralPath "$log.err")" }
        $address = Get-Content -LiteralPath $log -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($address) { break }
        if ([DateTime]::UtcNow -gt $deadline) { throw 'fake-release did not start.' }
        Start-Sleep -Milliseconds 100
    } while ($true)
    & certutil.exe -addstore -f Root $ca | Out-Host
    if ($LASTEXITCODE -ne 0) { throw 'Could not trust the fake release CA.' }
    return [pscustomobject]@{ Address = $address }
}

function Use-Release($Release) {
    $env:HTTPS_PROXY = "http://$($Release.Address)"
    $script:proxy = $Release.Address
}

function Get-DaemonState {
    $task = Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
    if ($task) { return [string]$task.State }
    return ''
}

function Wait-DaemonState([string]$State, [int]$TimeoutSec) {
    $deadline = [DateTime]::UtcNow.AddSeconds($TimeoutSec)
    do {
        if ((Get-DaemonState) -eq $State) { return $true }
        Start-Sleep -Milliseconds 500
    } while ([DateTime]::UtcNow -lt $deadline)
    return $false
}

# The Scheduled Task cloudfield daemon install registers: syncd.scheduledTask's
# settings, with a stand-in for the daemon's command.
function New-DaemonTask {
    $xml = Join-Path $root 'cloudfield-daemon.xml'
    @'
<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Cloudfield git sync daemon</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
    </LogonTrigger>
  </Triggers>
  <Settings>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>10</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>cmd.exe</Command>
      <Arguments>/c ping -n 3000 127.0.0.1 &gt; nul</Arguments>
    </Exec>
  </Actions>
</Task>
'@ | Set-Content -LiteralPath $xml -Encoding Unicode
    & schtasks.exe /Create /TN $taskName /XML $xml /F
    if ($LASTEXITCODE -ne 0) { throw 'Could not register the stand-in cloudfield-daemon task from the daemon''s task XML.' }
    & schtasks.exe /Run /TN $taskName
    if ($LASTEXITCODE -ne 0 -or -not (Wait-DaemonState 'Running' 30)) { throw 'The stand-in cloudfield-daemon task did not start.' }
}

function Start-App([string]$Target, [string]$Desktop, [string]$Profile, [int]$Port) {
    $known = @(Get-Process -Name 'cloudfield-desktop' -ErrorAction SilentlyContinue | ForEach-Object { $_.Id })
    $arguments = @("--remote-debugging-port=$Port", ('--user-data-dir="' + $Profile + '"'))
    if ($Target -like '*.lnk') {
        $null = Start-Process -FilePath $Target -ArgumentList $arguments
    } else {
        # The Start Menu shortcut starts the app in its own directory, and the
        # gateway and the update helper inherit it.
        $null = Start-Process -FilePath $Target -WorkingDirectory (Split-Path -Parent $Desktop) -ArgumentList $arguments
    }
    $deadline = [DateTime]::UtcNow.AddSeconds(90)
    do {
        $main = @(Get-ProcessAt 'cloudfield-desktop' $Desktop | Where-Object { $_.Id -notin $known -and $_.MainWindowHandle -ne [IntPtr]::Zero })
        if ($main.Count -gt 0) { return $main[0] }
        Start-Sleep -Milliseconds 250
    } while ([DateTime]::UtcNow -lt $deadline)
    throw "$Target did not open a desktop window."
}

# The sidecar is the app's child running $Cli, or $Cli renamed beside itself.
function Wait-Sidecar([Diagnostics.Process]$Process, [string]$Cli) {
    $deadline = [DateTime]::UtcNow.AddSeconds(90)
    do {
        $Process.Refresh()
        if ($Process.HasExited) { throw "The desktop exited before it had a CLI sidecar (code $($Process.ExitCode))." }
        $children = @(Get-CimInstance Win32_Process -Filter "ParentProcessId = $($Process.Id)" |
            Where-Object { $_.ExecutablePath -and $_.ExecutablePath -like "$Cli*" })
        if ($children.Count -eq 1) { return $children[0].ProcessId }
        Start-Sleep -Milliseconds 200
    } while ([DateTime]::UtcNow -lt $deadline)
    throw "The desktop (pid $($Process.Id)) has no sidecar running $Cli."
}

function Stop-App([Diagnostics.Process]$Process) {
    if ($Process.HasExited) { return }
    $null = $Process.CloseMainWindow()
    if (-not $Process.WaitForExit(20000)) {
        & "$env:SystemRoot\System32\taskkill.exe" /PID $Process.Id /T /F | Out-Null
        $null = $Process.WaitForExit(15000)
    }
}

function Wait-Relaunch([string]$Desktop, [int]$OldId, [int]$TimeoutSec = 240) {
    $deadline = [DateTime]::UtcNow.AddSeconds($TimeoutSec)
    do {
        $relaunched = @(Get-ProcessAt 'cloudfield-desktop' $Desktop | Where-Object { $_.Id -ne $OldId -and $_.MainWindowHandle -ne [IntPtr]::Zero })
        if ($relaunched.Count -gt 0) { return $relaunched[0] }
        Start-Sleep -Milliseconds 500
    } while ([DateTime]::UtcNow -lt $deadline)
    Get-ChildItem -Recurse -Force -LiteralPath $env:LOCALAPPDATA -Filter last-error.txt -ErrorAction SilentlyContinue |
        ForEach-Object { Write-Host "$($_.FullName): $(Get-Content -Raw -LiteralPath $_.FullName)" }
    Get-Process -Name 'cloudfield', 'cloudfield-desktop' -ErrorAction SilentlyContinue | Format-Table Id, Path -AutoSize | Out-String | Write-Host
    throw "The updated desktop app was not started within ${TimeoutSec}s."
}

# Get-Held opens process Id and keeps the handle, so Windows cannot hand its
# id to another process before an exit check reads it.
function Get-Held([int]$Id) {
    $process = Get-Process -Id $Id
    $null = $process.Handle
    return $process
}

function Get-LastError {
    $files = @(Get-ChildItem -Recurse -Force -LiteralPath $env:LOCALAPPDATA -Filter last-error.txt -ErrorAction SilentlyContinue)
    return ($files | ForEach-Object { Get-Content -Raw -LiteralPath $_.FullName }) -join "`n"
}

# Reads what the running desktop's dashboard shows through the CDP port:
# 'probe' proves the gateway answers, 'click' drives the footer's Update
# link and the Updates dialog's Update now button.
$appScript = Join-Path $PSScriptRoot 'update-smoke-app.cjs'
function Invoke-App([string]$Mode, [int]$Port, [int]$TimeoutSec = 180) {
    Invoke-Native $node @(('"' + $appScript + '"'), ('"' + $Playwright + '"'), $Mode, "http://127.0.0.1:$Port") $TimeoutSec
}

function Assert-ReleaseResources([string]$Path, [string]$What) {
    $info = (Get-Item -LiteralPath $Path).VersionInfo
    Assert ($info.ProductName -eq 'Cloudfield' -and $info.CompanyName -eq 'cloudfield-ai' -and $info.FileVersion -eq '0.5.1.0') "$What carries the release VERSIONINFO ($($info.CompanyName) / $($info.ProductName) / $($info.FileVersion))"
    $text = [Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes($Path))
    Assert ($text.Contains('requestedExecutionLevel') -and $text.Contains('io.cloudfield.client')) "$What carries the release application manifest"
}

# scripts/install.ps1 as a user runs it, into the default directories.
function Invoke-Installer([hashtable]$Extra) {
    $env:CLOUDFIELD_BASE_URL = "http://$proxy/releases/download"
    $env:CLOUDFIELD_NO_UPDATE_CHECK = '1'
    foreach ($name in @('CLOUDFIELD_BIN', 'CLOUDFIELD_REPO', 'CLOUDFIELD_VERSION', 'CLOUDFIELD_ROLE', 'CLOUDFIELD_BIN_DIR')) {
        [Environment]::SetEnvironmentVariable($name, $null, 'Process')
    }
    & $installer -Version $OldVersion @Extra
    if (-not $?) { throw 'scripts/install.ps1 failed.' }
    [Environment]::SetEnvironmentVariable('CLOUDFIELD_BASE_URL', $null, 'Process')
    [Environment]::SetEnvironmentVariable('CLOUDFIELD_NO_UPDATE_CHECK', $null, 'Process')
}

try {
    New-Item -ItemType Directory -Path $root | Out-Null
    foreach ($dir in @('assets', 'old-assets', 'bad-assets')) { New-Item -ItemType Directory -Path (Join-Path $root $dir) | Out-Null }
    $assets = Join-Path $root 'assets'
    $newAsset = Join-Path $assets $exeAsset
    Copy-Item -LiteralPath $NewCli -Destination $newAsset
    $newZip = Join-Path $assets $zipAsset
    Copy-Item -LiteralPath $DesktopZip -Destination $newZip
    Add-Type -AssemblyName System.IO.Compression, System.IO.Compression.FileSystem
    $archive = [IO.Compression.ZipFile]::Open($newZip, 'Update')
    try {
        $entry = $archive.CreateEntry('new-release-marker.txt')
        $writer = New-Object IO.StreamWriter($entry.Open())
        $writer.Write($NewVersion)
        $writer.Dispose()
    } finally { $archive.Dispose() }
    # The old release the real installer installs from: the old desktop, no marker.
    Copy-Item -LiteralPath $OldCli -Destination (Join-Path $root "old-assets\$exeAsset")
    Copy-Item -LiteralPath $DesktopZip -Destination (Join-Path $root "old-assets\$zipAsset")
    # A release whose CLI asset the system cannot start: signed and listed in
    # the manifest, but not a PE file.
    [IO.File]::WriteAllText((Join-Path $root "bad-assets\$exeAsset"), 'MZ this is not a portable executable')
    $oldHash = Get-Hash $OldCli
    $newHash = Get-Hash $NewCli
    Assert ($oldHash -ne $newHash) 'the old and new builds differ'
    Assert-ReleaseResources $OldCli 'the old CLI'
    Assert-ReleaseResources $NewCli 'the new CLI'

    $newRelease = Start-Release 'new' $assets $NewVersion
    $oldRelease = Start-Release 'old' (Join-Path $root 'old-assets') $OldVersion
    $badRelease = Start-Release 'bad' (Join-Path $root 'bad-assets') $NewVersion
    Use-Release $newRelease
    [Environment]::SetEnvironmentVariable('CLOUDFIELD_NO_UPDATE_CHECK', $null, 'Process')
    [Environment]::SetEnvironmentVariable('CLOUDFIELD_BIN', $null, 'Process')

    Write-Host '=== CLI update with the old process running ==='
    $installed = New-Sandbox 'cli'
    $cliDir = Split-Path -Parent $installed
    $old = "$installed.old"
    $sentinel = Join-Path $cliDir 'unrelated.txt'
    'preserve this file' | Set-Content -LiteralPath $sentinel
    $version = Invoke-Native $installed @('version')
    Assert ($version.Out -match [regex]::Escape($OldVersion)) "the installed build reports $OldVersion"
    $check = Invoke-Native $installed @('update', '--check')
    Assert ($check.Code -eq 0 -and $check.Out -match [regex]::Escape($NewVersion)) "cloudfield update --check sees $NewVersion through the fake release"

    $holder = Start-Holder $installed
    Assert (Test-Holder $holder) 'the old cloudfield.exe is running and serving its gateway'

    # An update killed while it downloads: the staged file stays, nothing
    # else changes, and the next start runs the build that was installed.
    Set-Slow '120s'
    $killed = Start-Process -FilePath $installed -ArgumentList 'update' -PassThru -WindowStyle Hidden
    $deadline = [DateTime]::UtcNow.AddSeconds(60)
    do {
        $staged = @(Get-ChildItem -LiteralPath $cliDir -Force | Where-Object { $_.Name -like '.cloudfield.exe.update-*' })
        if ($staged.Count -gt 0 -or $killed.HasExited) { break }
        Start-Sleep -Milliseconds 100
    } while ([DateTime]::UtcNow -lt $deadline)
    & "$env:SystemRoot\System32\taskkill.exe" /PID $killed.Id /T /F | Out-Null
    Set-Slow '0s'
    $null = $killed.WaitForExit(15000)
    Assert ($staged.Count -gt 0) 'the update had begun staging its download when it was killed'
    Assert ((Get-Hash $installed) -eq $oldHash) 'the update killed mid-download left cloudfield.exe the old build'
    Assert (-not (Test-Path -LiteralPath $old)) 'the update killed mid-download made no cloudfield.exe.old'
    $version = Invoke-Native $installed @('version')
    Assert ($version.Code -eq 0 -and $version.Out -match [regex]::Escape($OldVersion)) 'the next start after the killed update runs the old build'
    $leftStaged = @(Get-ChildItem -LiteralPath $cliDir -Force | Where-Object { $_.Name -like '.cloudfield.exe.update-*' })
    Write-Host "A killed download leaves its staged file beside cloudfield.exe: $($leftStaged.Count) file(s), $(($leftStaged | ForEach-Object { '{0} ({1} bytes)' -f $_.Name, $_.Length }) -join ', ')"
    $leftStaged | Remove-Item -Force
    Assert (Test-Holder $holder) 'the old process survived the killed update'

    # A staged download another process holds open makes the second rename
    # fail: the first rename (cloudfield.exe -> cloudfield.exe.old) has already
    # happened by then.
    $locker = Join-Path $root 'locker.ps1'
    @'
param($Dir, $Ready, $Release)
$deadline = [DateTime]::UtcNow.AddSeconds(120)
while ([DateTime]::UtcNow -lt $deadline) {
    $file = Get-ChildItem -LiteralPath $Dir -Filter '.cloudfield.exe.update-*' -Force -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($file) {
        try {
            $stream = [IO.File]::Open($file.FullName, 'Open', 'Read', 'ReadWrite')
            Set-Content -LiteralPath $Ready -Value $file.FullName
            while (-not (Test-Path -LiteralPath $Release)) { Start-Sleep -Milliseconds 100 }
            $stream.Dispose()
            exit 0
        } catch { }
    }
    Start-Sleep -Milliseconds 20
}
exit 1
'@ | Set-Content -LiteralPath $locker -Encoding UTF8
    $ready = Join-Path $root 'locked.txt'
    $release = Join-Path $root 'release-lock.txt'
    $lockProcess = Start-Process -FilePath "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe" -PassThru -WindowStyle Hidden `
        -ArgumentList '-NoProfile', '-File', ('"' + $locker + '"'), ('"' + $cliDir + '"'), ('"' + $ready + '"'), ('"' + $release + '"')
    Set-Slow '10s'
    $failed = Invoke-Native $installed @('update')
    Set-Slow '0s'
    Assert (Test-Path -LiteralPath $ready) 'the staged download was held open during the update'
    Assert ($failed.Code -ne 0) 'cloudfield update fails when the second rename fails'
    Assert (($failed.Err + $failed.Out) -match 'replace .*cloudfield\.exe') 'the failure names the replacement it could not make'
    Assert ((Get-Hash $installed) -eq $oldHash) 'the failed update rolled cloudfield.exe back to the old build'
    Assert (-not (Test-Path -LiteralPath $old)) 'the rollback left no cloudfield.exe.old'
    Assert (Test-Holder $holder) 'the old process survived the failed update'
    New-Item -ItemType File -Path $release | Out-Null
    $null = $lockProcess.WaitForExit(30000)
    # Discard cannot remove a file another process held open, so the held
    # download outlives the failed attempt; clear it for the next checks.
    $held = @(Get-ChildItem -LiteralPath $cliDir -Force | Where-Object { $_.Name -like '.cloudfield.exe.update-*' })
    Write-Host "Staged downloads left by the held-open attempt: $($held.Count)"
    $held | Remove-Item -Force
    Assert ((Get-Content -LiteralPath $sentinel) -eq 'preserve this file') 'an unrelated file in the install directory is untouched'

    $updated = Invoke-Native $installed @('update')
    Assert ($updated.Code -eq 0) 'cloudfield update succeeds against the fake release'
    Assert ((Get-Hash $installed) -eq $newHash) 'cloudfield.exe is the new build'
    Assert-ReleaseResources $installed 'the swapped-in cloudfield.exe'
    Assert (Test-Path -LiteralPath $old) 'the running old image was renamed to cloudfield.exe.old'
    Assert ((Get-Hash $old) -eq $oldHash) 'cloudfield.exe.old is the old build'
    Assert (Test-Holder $holder) 'the old process was undisturbed: same process, same start time, gateway still answering'
    $holderImage = (Get-CimInstance Win32_Process -Filter "ProcessId = $($holder.Process.Id)").ExecutablePath
    Write-Host "The old process now reports its image as $holderImage"
    $version = Invoke-Native $installed @('version')
    Assert ($version.Out -match [regex]::Escape($NewVersion)) "the installed build now reports $NewVersion"
    $leftovers = @(Get-ChildItem -LiteralPath $cliDir -Force | Where-Object { $_.Name -like '.cloudfield.exe.update-*' })
    Assert ($leftovers.Count -eq 0) 'no staged download is left beside cloudfield.exe'
    Assert ((Get-Content -LiteralPath $sentinel) -eq 'preserve this file') 'an unrelated file in the install directory is still untouched'

    $again = Invoke-Native $installed @('update', '--version', 'v9.9.9')
    Assert ($again.Code -eq 0) 'a second update succeeds while the first old image still runs'
    Assert (Test-Holder $holder) 'the old process survived the second update'

    $holder.Process.Kill()
    $null = $holder.Process.WaitForExit(15000)
    $null = Invoke-Native $installed @('version')
    Assert (@(Get-ChildItem -LiteralPath $cliDir -Force -Filter 'cloudfield.exe.old*').Count -eq 0) 'the next start removed every cloudfield.exe.old'
    Assert ((Get-Hash $installed) -ne $oldHash) 'cloudfield.exe is still the new build after the cleanup'

    $heldFile = Join-Path $root 'held.txt'
    $heldReady = Join-Path $root 'held-ready.txt'
    $heldRelease = Join-Path $root 'held-release.txt'
    Set-Content -LiteralPath $heldFile -Value 'held'
    $hold = "`$s = [IO.File]::Open('$heldFile', 'Open', 'Read', 'Read'); Set-Content -LiteralPath '$heldReady' -Value ok; " +
        "while (-not (Test-Path -LiteralPath '$heldRelease')) { Start-Sleep -Milliseconds 100 }; Start-Sleep -Seconds 5; `$s.Dispose()"
    $holdProcess = Start-Process -FilePath "$env:SystemRoot\System32\WindowsPowerShell\v1.0\powershell.exe" -PassThru -WindowStyle Hidden `
        -ArgumentList '-NoProfile', '-EncodedCommand', ([Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($hold)))
    $deadline = [DateTime]::UtcNow.AddSeconds(30)
    while (-not (Test-Path -LiteralPath $heldReady)) {
        if ([DateTime]::UtcNow -gt $deadline) { throw 'the process holding held.txt never opened it' }
        Start-Sleep -Milliseconds 100
    }
    Assert ((@([FileHolders]::Of($heldFile)) -join '; ') -match "\(pid $($holdProcess.Id)\)") 'Restart Manager names the process holding a file open'
    New-Item -ItemType File -Path $heldRelease | Out-Null
    Move-Released $heldFile "$heldFile.moved"
    Assert ((Test-Path -LiteralPath "$heldFile.moved") -and -not (Test-Path -LiteralPath $heldFile)) 'Move-Released moves a held file once its holder closes it'
    $null = $holdProcess.WaitForExit(30000)

    # A release whose binary Windows will not start (here: not a PE file;
    # on a user's machine Smart App Control, AppLocker or antivirus) must
    # not replace the working CLI.
    $working = Get-Hash $installed
    Use-Release $badRelease
    $blocked = Invoke-Native $installed @('update', '--version', 'v9.9.8')
    Use-Release $newRelease
    Assert ($blocked.Code -ne 0) 'cloudfield update fails when the new cloudfield.exe does not start'
    Assert (($blocked.Err + $blocked.Out) -match 'does not start, so the previous build was restored') 'the failure says the new build does not start and the previous one was restored'
    Assert ((Get-Hash $installed) -eq $working) 'the blocked update left the working cloudfield.exe in place'
    Assert (@(Get-ChildItem -LiteralPath $cliDir -Force | Where-Object { $_.Name -like 'cloudfield.exe.*' -or $_.Name -like '.cloudfield.exe.update-*' }).Count -eq 0) 'the blocked update left no cloudfield.exe.old or staged file'
    $version = Invoke-Native $installed @('version')
    Assert ($version.Code -eq 0) 'cloudfield still runs after the blocked update'

    # A process killed between swapAside's two renames leaves no cloudfield.exe
    # and the running build as cloudfield.exe.old: the state is made here, the
    # window being too short to hit.
    Move-Released $installed $old
    Assert (-not (Test-Path -LiteralPath $installed)) 'cloudfield.exe is missing after a swap killed between its renames'
    $threw = $false
    try { & $installed version } catch { $threw = $true; Write-Host "The shell's answer: $($_.Exception.Message)" }
    Assert $threw 'running cloudfield.exe fails until cloudfield.exe.old is moved back'
    Move-Released $old $installed -Force
    $version = Invoke-Native $installed @('version')
    Assert ($version.Code -eq 0) 'Move-Item of cloudfield.exe.old over cloudfield.exe restores the CLI'
    Assert-NoNewDetections 'after the CLI update'

    Write-Host '=== real installer, Update now button, daemon task and Start Menu shortcut ==='
    $installed = New-Sandbox 'real' -Empty
    $cliDir = Split-Path -Parent $installed
    $desktop = Join-Path $env:LOCALAPPDATA 'Programs\Cloudfield Desktop\cloudfield-desktop.exe'
    $appDir = Split-Path -Parent $desktop
    Use-Release $oldRelease
    Invoke-Installer @{}
    Use-Release $newRelease
    Assert ((Get-Hash $installed) -eq $oldHash) 'scripts/install.ps1 installed the old CLI at the default path'
    Assert (Test-Path -LiteralPath $desktop) 'scripts/install.ps1 installed the old desktop app at the default path'
    Assert (-not (Test-Path -LiteralPath (Join-Path $appDir 'new-release-marker.txt'))) 'the installed app is the old one'
    Assert ([Environment]::GetEnvironmentVariable('Path', 'User') -split ';' -contains $cliDir) 'the installer put the CLI directory on the user PATH'
    Assert (Test-Path -LiteralPath $shortcut -PathType Leaf) 'the installer created the Start Menu shortcut'
    $shell = New-Object -ComObject WScript.Shell
    $link = $shell.CreateShortcut($shortcut)
    Assert ($link.TargetPath -ieq $desktop -and $link.WorkingDirectory -ieq $appDir) 'the shortcut targets the installed app and starts it in its directory'

    New-DaemonTask

    $electron = Join-Path $root 'Electron'
    $port = Get-FreePort
    $app = Start-App $shortcut $desktop $electron $port
    $appId = $app.Id
    $sidecarId = Wait-Sidecar $app $installed
    $sidecar = Get-Held $sidecarId
    Write-Host "The old desktop (pid $appId) runs its sidecar (pid $sidecarId) from the old CLI."
    $probe = Invoke-App 'probe' $port
    Assert ($probe.Code -eq 0) 'the old dashboard answers through the running app'

    $clicked = Invoke-App 'click' $port 300
    Assert ($clicked.Out -match 'clicked Update now') 'the Update now button in the running app was clicked'

    $relaunched = Wait-Relaunch $desktop $appId
    Write-Host "ok: a new desktop process (pid $($relaunched.Id)) was started from the app directory"
    Assert ($app.WaitForExit(30000)) 'the old desktop process exited'
    Assert ($sidecar.WaitForExit(30000)) 'the old sidecar exited'
    Assert ((Get-Content -Raw -LiteralPath (Join-Path $appDir 'new-release-marker.txt')).Trim() -eq $NewVersion) 'the app directory holds the new release'
    Assert ((Get-Hash $installed) -eq $newHash) 'the CLI the app runs is the new build'
    Assert (-not (Get-LastError)) 'no desktop build error was recorded'
    Assert (-not (Get-ChildItem -Recurse -Force -LiteralPath $env:LOCALAPPDATA -Directory -Filter staged-app -ErrorAction SilentlyContinue)) 'the staged app was consumed'
    $newSidecar = Wait-Sidecar $relaunched $installed
    Write-Host "ok: the relaunched desktop runs a new sidecar (pid $newSidecar)"
    Assert (Wait-DaemonState 'Running' 60) 'the helper started the cloudfield-daemon task again after the swap'
    $link = $shell.CreateShortcut($shortcut)
    Assert ($link.TargetPath -ieq $desktop) 'the Start Menu shortcut still targets the app directory'

    Stop-App $relaunched
    $fromShortcut = Start-App $shortcut $desktop $electron (Get-FreePort)
    $shortcutSidecar = Wait-Sidecar $fromShortcut $installed
    Assert (Test-Path -LiteralPath (Join-Path (Split-Path -Parent $fromShortcut.Path) 'new-release-marker.txt')) 'the Start Menu shortcut launches the new app'
    Write-Host "ok: the shortcut's app (pid $($fromShortcut.Id)) runs sidecar pid $shortcutSidecar from the new CLI"
    Stop-App $fromShortcut
    & schtasks.exe /End /TN $taskName | Out-Null
    Assert-NoNewDetections 'after the desktop update'

    Write-Host '=== cloudfield update from a terminal while the desktop app runs ==='
    $installed = New-Sandbox 'terminal'
    $cliDir = Split-Path -Parent $installed
    $desktop = Join-Path $env:LOCALAPPDATA 'Programs\Cloudfield Desktop\cloudfield-desktop.exe'
    $appDir = Split-Path -Parent $desktop
    $install = Invoke-Native $installed @('gui', 'build', '--zip', ('"' + $DesktopZip + '"')) 600
    Assert ($install.Code -eq 0 -and (Test-Path -LiteralPath $desktop)) 'the old desktop app is installed'
    $port = Get-FreePort
    $app = Start-App $desktop $desktop $electron $port
    $sidecarId = Wait-Sidecar $app $installed
    $sidecar = Get-Held $sidecarId
    $terminal = Invoke-Native $installed @('update') 600
    Assert ((Get-Hash $installed) -eq $newHash) 'the terminal update replaced cloudfield.exe while the app ran from it'
    Assert (Test-Path -LiteralPath "$installed.old") 'the running sidecar image was renamed to cloudfield.exe.old'
    Assert ($terminal.Code -ne 0 -and ($terminal.Err + $terminal.Out) -match 'cloudfield is updated, but the desktop app was not rebuilt') 'the terminal update says the CLI is updated but the running app was not rebuilt'
    Write-Host "The terminal update's message about the running app: $(($terminal.Err + $terminal.Out).Trim())"
    $app.Refresh()
    Assert (-not $app.HasExited -and (Get-Process -Id $sidecarId -ErrorAction SilentlyContinue)) 'the app and its old sidecar kept running'
    Assert (-not (Test-Path -LiteralPath (Join-Path $appDir 'new-release-marker.txt'))) 'the running app directory was not touched'
    $probe = Invoke-App 'probe' $port
    Assert ($probe.Code -eq 0) 'the old sidecar still serves the dashboard from cloudfield.exe.old'
    Stop-App $app
    Assert ($sidecar.WaitForExit(30000)) 'the old sidecar exited with the app'
    $rebuild = Invoke-Native $installed @('gui', 'build', '--zip', ('"' + $newZip + '"')) 600
    Assert ($rebuild.Code -eq 0 -and (Test-Path -LiteralPath (Join-Path $appDir 'new-release-marker.txt'))) 'the rebuild the message names installs the new app once the app is closed'
    $app = Start-App $desktop $desktop $electron (Get-FreePort)
    $null = Wait-Sidecar $app $installed
    Stop-App $app
    $null = Invoke-Native $installed @('version')
    Assert (@(Get-ChildItem -LiteralPath $cliDir -Force -Filter 'cloudfield.exe.old*').Count -eq 0) 'the next start removed cloudfield.exe.old once the old sidecar was gone'

    Write-Host '=== CLI-only install (role none), no desktop app ==='
    $installed = New-Sandbox 'clionly' -Empty
    $cliDir = Split-Path -Parent $installed
    Use-Release $oldRelease
    Invoke-Installer @{ Role = 'none' }
    Use-Release $newRelease
    Assert ((Get-Hash $installed) -eq $oldHash) 'scripts/install.ps1 -Role none installed the old CLI at the default path'
    $appDir = Join-Path $env:LOCALAPPDATA 'Programs\Cloudfield Desktop'
    Assert (-not (Test-Path -LiteralPath $appDir)) 'no desktop app is installed'
    $only = Invoke-Native $installed @('update') 600
    Assert ($only.Code -eq 0) 'cloudfield update succeeds on a CLI-only install'
    Assert ((Get-Hash $installed) -eq $newHash) 'the CLI-only install is the new build'
    Assert (-not (Test-Path -LiteralPath $appDir)) 'cloudfield update installed no desktop app'
    Assert (-not (Get-LastError)) 'no desktop build error was recorded'

    & "$PSScriptRoot/windows-defender.ps1" -Mode Verify -FakeRelease $FakeRelease
    Assert-NoNewDetections 'after the terminal and CLI-only updates'

    $preferences = Get-MpPreference
    if ((Get-MpComputerStatus).RealTimeProtectionEnabled -ne $true) { throw 'Defender realtime protection was turned off during the scenario.' }
    foreach ($flag in $scanningFlags) {
        if ($preferences.$flag) { throw "The scenario disabled Defender protection: $flag." }
    }
    foreach ($property in @('ExclusionPath', 'ExclusionProcess', 'ExclusionExtension')) {
        if (($preferences.$property -join "`0") -cne ($initialPreferences.$property -join "`0")) {
            throw "The scenario changed Defender $property."
        }
    }
    Write-Host "Defender real-time protection stayed on, with no exclusion but $($exclusions -join ' and '), through every update."
} catch {
    Write-Host $_.ScriptStackTrace
    & "$PSScriptRoot/defender-diagnostics.ps1"
    throw
} finally {
    $ErrorActionPreference = 'Continue'
    try {
        foreach ($process in @(Get-Process -Name 'cloudfield-desktop', 'cloudfield' -ErrorAction SilentlyContinue |
                Where-Object { $_.Path -and $_.Path -like "$root*" })) {
            & "$env:SystemRoot\System32\taskkill.exe" /PID $process.Id /T /F | Out-Null
        }
        foreach ($process in $releases) {
            if ($process -and -not $process.HasExited) { $process.Kill() }
        }
        & schtasks.exe /End /TN $taskName 2>&1 | Out-Null
        & schtasks.exe /Delete /TN $taskName /F 2>&1 | Out-Null
        & certutil.exe -delstore Root 'Cloudfield update smoke CA' 2>&1 | Out-Null
        foreach ($name in $saved.Keys) { [Environment]::SetEnvironmentVariable($name, $saved[$name], 'Process') }
    } catch {
        Write-Host "cleanup: $($_.Exception.Message)"
    }
}
