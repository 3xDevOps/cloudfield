<#
.SYNOPSIS
  Runs the standalone regression suite for scripts/install.ps1.

.DESCRIPTION
  This suite has no Pester or external test-framework dependency.  It compiles
  one tiny Go fixture (the fixture is never executed by the test harness
  itself), serves controlled releases, a latest-release redirect, and a GitHub
  releases API response from a local .NET HttpListener, and
  launches the real installer in a separate PowerShell process.  It snapshots
  and restores the current user's PATH and process environment in finally.

  Invoke from either supported PowerShell runtime:
    powershell -NoProfile -File scripts/install-test.ps1
    pwsh -NoProfile -File scripts/install-test.ps1
#>
[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'

function Assert-CloudfieldTest {
    param([bool] $Condition, [string] $Message)
    if (-not $Condition) {
        throw ('install-test: ' + $Message)
    }
}

function Assert-CloudfieldEqual {
    param($Expected, $Actual, [string] $Message)
    if ($Expected -cne $Actual) {
        throw ('install-test: {0}; expected [{1}], got [{2}]' -f $Message, $Expected, $Actual)
    }
}

function Get-CloudfieldTestBytesEqual {
    param([string] $Left, [string] $Right)
    if (-not (Test-Path -LiteralPath $Left) -or -not (Test-Path -LiteralPath $Right)) {
        return $false
    }
    return (Get-FileHash -LiteralPath $Left -Algorithm SHA256).Hash -ceq
        (Get-FileHash -LiteralPath $Right -Algorithm SHA256).Hash
}

function Quote-CloudfieldProcessArgument {
    param([Parameter(Mandatory = $true)][string] $Value)
    if ($Value -notmatch '[\s"]') { return $Value }
    $escaped = $Value.Replace('"', '\"')
    $trailing = 0
    for ($i = $Value.Length - 1; $i -ge 0 -and $Value[$i] -eq '\'; $i--) {
        $trailing++
    }
    if ($trailing -gt 0) {
        $escaped += ('\' * $trailing)
    }
    return '"' + $escaped + '"'
}

function Get-CloudfieldPowerShellExecutable {
    $candidate = if ($PSVersionTable.PSEdition -eq 'Desktop') {
        Join-Path $PSHOME 'powershell.exe'
    }
    else {
        Join-Path $PSHOME 'pwsh.exe'
    }
    Assert-CloudfieldTest (Test-Path -LiteralPath $candidate -PathType Leaf) ("cannot find the current PowerShell executable: {0}" -f $candidate)
    return $candidate
}

function Invoke-CloudfieldPowerShellFile {
    param(
        [string] $ScriptPath,
        [string[]] $Arguments = @(),
        [hashtable] $Environment = @{},
        [string] $PipedUrl
    )
    $start = New-Object System.Diagnostics.ProcessStartInfo
    $start.FileName = Get-CloudfieldPowerShellExecutable
    $start.WorkingDirectory = $root
    $argumentText = if ($PipedUrl) {
        @('-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-Command', (Quote-CloudfieldProcessArgument ('irm {0} | iex' -f $PipedUrl)))
    }
    else {
        @('-NoProfile', '-NonInteractive', '-File', (Quote-CloudfieldProcessArgument $ScriptPath))
    }
    foreach ($argument in $Arguments) {
        $argumentText += (Quote-CloudfieldProcessArgument ([string]$argument))
    }
    $start.Arguments = ($argumentText -join ' ')
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    foreach ($name in @('CLOUDFIELD_VERSION', 'CLOUDFIELD_BIN_DIR', 'CLOUDFIELD_ROLE', 'CLOUDFIELD_REPO', 'CLOUDFIELD_BASE_URL',
            'CLOUDFIELD_LATEST_URL', 'CLOUDFIELD_API_URL', 'CLOUDFIELD_BIN', 'CLOUDFIELD_FIXTURE_LOG', 'CLOUDFIELD_DESKTOP_TARGET',
            'CLOUDFIELD_GUI_FAIL', 'PROCESSOR_ARCHITEW6432', 'PROCESSOR_ARCHITECTURE', 'LOCALAPPDATA', 'CURL_HOME')) {
        $start.EnvironmentVariables.Remove($name)
    }
    foreach ($name in $Environment.Keys) {
        $value = $Environment[$name]
        if ($null -eq $value) {
            $start.EnvironmentVariables.Remove([string]$name)
        }
        else {
            $start.EnvironmentVariables[[string]$name] = [string]$value
        }
    }
    $process = New-Object System.Diagnostics.Process
    $process.StartInfo = $start
    Assert-CloudfieldTest $process.Start() ("could not start {0}" -f $start.FileName)
    $stdoutTask = $process.StandardOutput.ReadToEndAsync()
    $stderrTask = $process.StandardError.ReadToEndAsync()
    if (-not $process.WaitForExit(60000)) {
        $process.Kill()
        throw 'install-test: installer process timed out'
    }
    $stdout = $stdoutTask.Result
    $stderr = $stderrTask.Result
    return [pscustomobject]@{
        ExitCode = $process.ExitCode
        Stdout = $stdout
        Stderr = $stderr
        Output = $stdout + $stderr
    }
}

function Start-CloudfieldFixtureServer {
    param(
        [Parameter(Mandatory = $true)][string] $Root,
        [Parameter(Mandatory = $true)][string] $ReadyPath,
        [Parameter(Mandatory = $true)][string] $StopPath,
        [Parameter(Mandatory = $true)][string] $RequestLog
    )
    $tcp = New-Object System.Net.Sockets.TcpListener -ArgumentList @([Net.IPAddress]::Loopback, 0)
    $tcp.Start()
    $port = ([Net.IPEndPoint]$tcp.LocalEndpoint).Port
    $tcp.Stop()
    $job = Start-Job -ArgumentList $Root, $port, $ReadyPath, $StopPath, $RequestLog -ScriptBlock {
        param($Root, $Port, $ReadyPath, $StopPath, $RequestLog)
        $listener = New-Object System.Net.HttpListener
        $listener.Prefixes.Add(('http://127.0.0.1:{0}/' -f $Port))
        try {
            $listener.Start()
            [IO.File]::WriteAllText($ReadyPath, 'ready')
            while (-not (Test-Path -LiteralPath $StopPath)) {
                $pending = $listener.GetContextAsync()
                while (-not $pending.Wait(100)) {
                    if (Test-Path -LiteralPath $StopPath) { break }
                }
                if (Test-Path -LiteralPath $StopPath) { break }
                $context = $pending.Result
                $relative = $context.Request.Url.AbsolutePath.Trim('/')
                Add-Content -LiteralPath $RequestLog -Value $relative
                $response = $context.Response
                $agentFile = Join-Path $Root 'only-agent.txt'
                if ((Test-Path -LiteralPath $agentFile -PathType Leaf) -and
                    -not ([string]$context.Request.UserAgent).StartsWith([IO.File]::ReadAllText($agentFile))) {
                    $response.Abort()
                    continue
                }
                $response.StatusCode = 404
                $body = $null
                $latestFile = Join-Path $Root 'latest.txt'
                if ($relative -eq 'latest' -and (Test-Path -LiteralPath $latestFile -PathType Leaf)) {
                    $response.StatusCode = 302
                    $response.RedirectLocation = ('http://127.0.0.1:{0}/tag/{1}' -f $Port, [IO.File]::ReadAllText($latestFile).Trim())
                }
                elseif ($relative.StartsWith('tag/')) {
                    $response.StatusCode = 200
                    $body = [Text.Encoding]::UTF8.GetBytes('release page')
                }
                elseif ($relative -eq 'api') {
                    $response.StatusCode = [int][IO.File]::ReadAllText((Join-Path $Root 'api-status.txt'))
                    $rateLimitFile = Join-Path $Root 'api-ratelimit.txt'
                    if (Test-Path -LiteralPath $rateLimitFile -PathType Leaf) {
                        $response.AddHeader('X-RateLimit-Remaining', [IO.File]::ReadAllText($rateLimitFile).Trim())
                    }
                    $response.ContentType = 'application/json'
                    $body = [IO.File]::ReadAllBytes((Join-Path $Root 'api.json'))
                }
                elseif ($relative -match '^[0-9A-Za-z][0-9A-Za-z.+-]*/[0-9A-Za-z][0-9A-Za-z.+-]*$') {
                    $file = Join-Path $Root $relative
                    if (Test-Path -LiteralPath $file -PathType Leaf) {
                        $response.StatusCode = 200
                        $body = [IO.File]::ReadAllBytes($file)
                    }
                }
                if ($null -ne $body -and $context.Request.HttpMethod -ne 'HEAD') {
                    $response.ContentLength64 = $body.Length
                    $response.OutputStream.Write($body, 0, $body.Length)
                }
                $context.Response.Close()
            }
        }
        finally {
            if ($listener.IsListening) { $listener.Stop() }
            $listener.Close()
        }
    }
    for ($i = 0; $i -lt 100; $i++) {
        if (Test-Path -LiteralPath $ReadyPath) { break }
        Start-Sleep -Milliseconds 100
    }
    if (-not (Test-Path -LiteralPath $ReadyPath)) {
        try { Stop-Job -Job $job -ErrorAction SilentlyContinue } catch {}
        try { Remove-Job -Job $job -Force -ErrorAction SilentlyContinue } catch {}
        throw 'install-test: local release server did not start'
    }
    return [pscustomobject]@{ Job = $job; BaseUrl = ('http://127.0.0.1:{0}' -f $port) }
}

function Stop-CloudfieldFixtureServer {
    param($Server, [string] $StopPath)
    if ($null -eq $Server) { return }
    try { [IO.File]::WriteAllText($StopPath, 'stop') } catch {}
    try { Wait-Job -Job $Server.Job -Timeout 5 | Out-Null } catch {}
    try { Stop-Job -Job $Server.Job -ErrorAction SilentlyContinue } catch {}
    try { Remove-Job -Job $Server.Job -Force -ErrorAction SilentlyContinue } catch {}
}

function Write-CloudfieldPayload {
    param([Parameter(Mandatory = $true)][string] $Path, [Parameter(Mandatory = $true)][string] $Payload)
    if (Test-Path -LiteralPath $Payload -PathType Leaf) {
        Copy-Item -LiteralPath $Payload -Destination $Path -Force
    }
    else {
        [IO.File]::WriteAllText($Path, $Payload)
    }
}

function Write-CloudfieldRelease {
    param(
        [Parameter(Mandatory = $true)][string] $ReleaseRoot,
        [Parameter(Mandatory = $true)][string] $Tag,
        [Parameter(Mandatory = $true)][string] $AmdPayload,
        [Parameter(Mandatory = $true)][string] $ArmPayload,
        [bool] $BadAmdChecksum = $false,
        [string] $ManifestVersion = $Tag,
        [string[]] $Omit = @()
    )
    $dir = Join-Path $ReleaseRoot $Tag
    if (Test-Path -LiteralPath $dir) { Remove-Item -LiteralPath $dir -Recurse -Force }
    New-Item -ItemType Directory -Path $dir -Force | Out-Null
    $amdPath = Join-Path $dir 'cloudfield-windows-amd64.exe'
    $armPath = Join-Path $dir 'cloudfield-windows-arm64.exe'
    Write-CloudfieldPayload $amdPath $AmdPayload
    Write-CloudfieldPayload $armPath $ArmPayload
    $amdHash = (Get-FileHash -LiteralPath $amdPath -Algorithm SHA256).Hash.ToLowerInvariant()
    $armHash = (Get-FileHash -LiteralPath $armPath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($BadAmdChecksum) { $amdHash = ('0' * 64) }
    $lines = @(('{0}  cloudfield-windows-amd64.exe' -f $amdHash))
    $lines += ('{0}  cloudfield-windows-arm64.exe' -f $armHash)
    [IO.File]::WriteAllText((Join-Path $dir 'checksums.txt'), (($lines -join "`r`n") + "`r`n"))
    $manifest = [ordered]@{
        schema = 1
        version = $ManifestVersion
        commit = '0000000000000000000000000000000000000000'
        published_at = '2026-01-01T00:00:00Z'
        notes_url = 'https://example.invalid/notes'
        store_schema = 1
        assets = [ordered]@{
            'cloudfield-windows-amd64.exe' = [ordered]@{ sha256 = $amdHash; size = (Get-Item -LiteralPath $amdPath).Length }
            'cloudfield-windows-arm64.exe' = [ordered]@{ sha256 = $armHash; size = (Get-Item -LiteralPath $armPath).Length }
        }
    }
    [IO.File]::WriteAllText((Join-Path $dir 'cloudfield-release.json'), (ConvertTo-Json -InputObject $manifest -Depth 5))
    [IO.File]::WriteAllText((Join-Path $dir 'cloudfield-release.json.sig'), 'dW52ZXJpZmllZA==')
    foreach ($name in $Omit) {
        Remove-Item -LiteralPath (Join-Path $dir $name) -Force
    }
}

function Write-CloudfieldApi {
    param(
        [Parameter(Mandatory = $true)][string] $ReleaseRoot,
        [string[]] $Tags = @(),
        [string[]] $Drafts = @(),
        [string[]] $Prereleases = @(),
        [int] $Status = 200,
        [string] $RateLimitRemaining,
        [string] $Message = 'API rate limit exceeded'
    )
    $entries = @()
    foreach ($tag in $Tags) {
        $dir = Join-Path $ReleaseRoot $tag
        $assets = @()
        if (Test-Path -LiteralPath $dir) {
            $assets = @(Get-ChildItem -LiteralPath $dir -File | ForEach-Object { [ordered]@{ name = $_.Name } })
        }
        $entries += [ordered]@{ tag_name = $tag; draft = ($Drafts -contains $tag); prerelease = ($Prereleases -contains $tag); assets = $assets }
    }
    $body = if ($Status -eq 200) { ConvertTo-Json -InputObject @($entries) -Depth 5 } else { ConvertTo-Json -Compress -InputObject ([ordered]@{ message = $Message }) }
    [IO.File]::WriteAllText((Join-Path $ReleaseRoot 'api.json'), $body)
    [IO.File]::WriteAllText((Join-Path $ReleaseRoot 'api-status.txt'), [string]$Status)
    $rateLimitFile = Join-Path $ReleaseRoot 'api-ratelimit.txt'
    if ([string]::IsNullOrEmpty($RateLimitRemaining)) {
        Remove-Item -LiteralPath $rateLimitFile -Force -ErrorAction SilentlyContinue
    }
    else {
        [IO.File]::WriteAllText($rateLimitFile, $RateLimitRemaining)
    }
}

function Set-CloudfieldUserPath {
    param([AllowNull()][string] $Value)
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    if ($null -eq $key) {
        $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
    }
    try {
        $kind = if ($null -ne $Value -and $Value.Contains('%')) {
            [Microsoft.Win32.RegistryValueKind]::ExpandString
        }
        else {
            [Microsoft.Win32.RegistryValueKind]::String
        }
        $key.SetValue('Path', $Value, $kind)
    }
    finally {
        $key.Close()
    }
}

function Get-CloudfieldNormalizedPathEntry {
    param([string] $Entry)
    if ($null -eq $Entry) { return '' }
    $value = $Entry.Trim().Trim('"').Replace('/', '\')
    while ($value.Length -gt 3 -and $value.EndsWith('\')) {
        $value = $value.Substring(0, $value.Length - 1)
    }
    return $value.ToLowerInvariant()
}

function Get-CloudfieldTestUserPath {
    return $userEnvironment.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
}

if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) {
    throw 'install-test: this suite must run on Windows'
}

$installer = Join-Path $PSScriptRoot 'install.ps1'
Assert-CloudfieldTest (Test-Path -LiteralPath $installer -PathType Leaf) ("installer not found: {0}" -f $installer)
$goCommand = Get-Command go -ErrorAction SilentlyContinue
Assert-CloudfieldTest ($null -ne $goCommand) 'Go is required to compile the isolated CLI fixture'

$userEnvironment = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
if ($null -eq $userEnvironment) {
    $userEnvironment = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
}
$hadUserPath = $userEnvironment.GetValueNames() -contains 'Path'
$originalUserPath = $userEnvironment.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
$originalUserPathKind = if ($hadUserPath) { $userEnvironment.GetValueKind('Path') } else { $null }
$root = Join-Path ([IO.Path]::GetTempPath()) ('.cloudfield-install-test-{0}' -f ([Guid]::NewGuid().ToString('N')))
$server = $null
$stopPath = Join-Path $root 'server.stop'
try {
    New-Item -ItemType Directory -Path $root -Force | Out-Null
    $source = Join-Path $root 'fixture.go'
    $fixture = Join-Path $root 'fixture.exe'
    $fixtureSource = @'
package main

import (
    "fmt"
    "os"
    "path/filepath"
    "strings"
)

func main() {
    if len(os.Args) == 3 && os.Args[1] == "launched" {
        _ = os.WriteFile(os.Args[2], []byte("launched"), 0644)
        return
    }
    logPath := os.Getenv("CLOUDFIELD_FIXTURE_LOG")
    if logPath != "" {
        _ = os.WriteFile(logPath, []byte("invoked"), 0644)
    }
    if strings.Join(os.Args[1:], " ") != "gui build" {
        fmt.Fprintln(os.Stderr, "unsupported fixture command")
        os.Exit(64)
    }
    fmt.Println("fixture stdout progress")
    if launcher := os.Getenv("CLOUDFIELD_FIXTURE_LAUNCHER"); launcher != "" {
        fmt.Println("launcher " + launcher)
    }
    fmt.Fprintln(os.Stderr, "fixture stderr progress")
    exe, err := os.Executable()
    if err != nil || !strings.EqualFold(exe, os.Getenv("CLOUDFIELD_BIN")) {
        fmt.Fprintln(os.Stderr, "CLOUDFIELD_BIN must name the running CLI")
        os.Exit(65)
    }
    if os.Getenv("CLOUDFIELD_GUI_FAIL") != "" {
        fmt.Fprintln(os.Stderr, "fixture desktop failure")
        os.Exit(23)
    }
    target := os.Getenv("CLOUDFIELD_DESKTOP_TARGET")
    if target != "" {
        _ = os.MkdirAll(filepath.Dir(target), 0755)
        _ = os.WriteFile(target, []byte("desktop fixture"), 0644)
    }
}
'@
    [IO.File]::WriteAllText($source, $fixtureSource)
    # Compilation creates the fixture but does not execute it.  The first
    # execution of the fixture is therefore necessarily after installer hash
    # verification, inside the GUI-build path under test.  Build outside the
    # repository module so this temporary one-file package is portable.
    $oldGo111 = [Environment]::GetEnvironmentVariable('GO111MODULE', 'Process')
    $oldGoCache = [Environment]::GetEnvironmentVariable('GOCACHE', 'Process')
    try {
        [Environment]::SetEnvironmentVariable('GO111MODULE', 'off', 'Process')
        [Environment]::SetEnvironmentVariable('GOCACHE', (Join-Path $root 'go-cache'), 'Process')
        Push-Location $root
        & $goCommand.Source build -o $fixture 'fixture.go'
        Assert-CloudfieldEqual 0 $LASTEXITCODE 'Go fixture compilation failed'
    }
    finally {
        Pop-Location
        [Environment]::SetEnvironmentVariable('GO111MODULE', $oldGo111, 'Process')
        [Environment]::SetEnvironmentVariable('GOCACHE', $oldGoCache, 'Process')
    }

    $releaseRoot = Join-Path $root 'release'
    New-Item -ItemType Directory -Path $releaseRoot -Force | Out-Null
    $readyPath = Join-Path $root 'server.ready'
    $requestLog = Join-Path $root 'requests.log'
    [IO.File]::WriteAllText($requestLog, '')
    $server = Start-CloudfieldFixtureServer $releaseRoot $readyPath $stopPath $requestLog
    $baseUrl = $server.BaseUrl
    $version = 'v0.5.1-alpha.4'

    # A poisoned checksum must not replace an existing executable, append PATH,
    # or execute the downloaded fixture.
    $checksumCase = Join-Path $root 'checksum-case'
    $checksumBin = Join-Path $checksumCase 'bin'
    New-Item -ItemType Directory -Path $checksumBin -Force | Out-Null
    $oldCli = Join-Path $checksumBin 'cloudfield.exe'
    [IO.File]::WriteAllText($oldCli, 'old checksum-case CLI')
    $beforePath = '%SystemRoot%\System32;C:\unrelated-tools'
    Set-CloudfieldUserPath $beforePath
    Write-CloudfieldRelease $releaseRoot $version $fixture $fixture -BadAmdChecksum $true
    $checksumLog = Join-Path $checksumCase 'fixture.log'
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', $version, '-Role', 'none', '-BinDir', $checksumBin) @{
        CLOUDFIELD_BASE_URL = $baseUrl
        CLOUDFIELD_FIXTURE_LOG = $checksumLog
    }
    Assert-CloudfieldEqual 1 $result.ExitCode 'bad checksum unexpectedly succeeded'
    Assert-CloudfieldTest ($result.Stderr.Contains('The download was deleted and nothing was installed.')) ("bad checksum did not say what happened: " + $result.Output)
    # Under -File the error is printed once, without a PowerShell error record.
    $errorLines = @($result.Stderr -split "`r?`n" | Where-Object { $_ -ne '' })
    Assert-CloudfieldEqual 1 $errorLines.Count ("bad checksum printed more than one error line: " + $result.Stderr)
    Assert-CloudfieldTest ($errorLines[0].StartsWith('cloudfield install: error: checksum mismatch for cloudfield-windows-amd64.exe')) ("bad checksum error line: " + $result.Stderr)
    Assert-CloudfieldEqual 'old checksum-case CLI' ([IO.File]::ReadAllText($oldCli)) 'bad checksum replaced the existing CLI'
    Assert-CloudfieldEqual $beforePath (Get-CloudfieldTestUserPath) 'bad checksum changed user PATH'
    Assert-CloudfieldTest (-not (Test-Path -LiteralPath $checksumLog)) 'bad checksum executed the fixture'
    Write-CloudfieldRelease $releaseRoot $version $fixture $fixture
    $checksumPath = Join-Path (Join-Path $releaseRoot $version) 'checksums.txt'
    $validManifest = [IO.File]::ReadAllText($checksumPath)
    foreach ($manifest in @($validManifest + $validManifest, 'invalid checksum', (('0' * 64) + '  another.exe'))) {
        [IO.File]::WriteAllText($checksumPath, $manifest)
        $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', $version, '-Role', 'none', '-BinDir', $checksumBin) @{
            CLOUDFIELD_BASE_URL = $baseUrl
        }
        Assert-CloudfieldTest ($result.ExitCode -ne 0) 'invalid checksum manifest was accepted'
        Assert-CloudfieldEqual 'old checksum-case CLI' ([IO.File]::ReadAllText($oldCli)) 'invalid manifest replaced the CLI'
        Assert-CloudfieldEqual $beforePath (Get-CloudfieldTestUserPath) 'invalid manifest changed user PATH'
    }

    Write-CloudfieldRelease $releaseRoot $version $fixture $fixture
    $lockedFile = [IO.File]::Open($oldCli, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
    try {
        $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', $version, '-Role', 'none', '-BinDir', $checksumBin) @{
            CLOUDFIELD_BASE_URL = $baseUrl
        }
        Assert-CloudfieldTest ($result.ExitCode -ne 0) 'locked CLI replacement was reported as success'
        Assert-CloudfieldTest ($result.Stderr.Contains('cloudfield install: error: cannot replace ' + $oldCli + ': ')) ("locked CLI did not name the file: " + $result.Output)
        Assert-CloudfieldTest ($result.Stderr.Contains('Nothing was changed.') -and $result.Stderr.Contains("Then rerun: & '" + $installer + "' -Version '" + $version + "'")) ("locked CLI did not give the rerun command: " + $result.Output)
    } finally {
        $lockedFile.Dispose()
    }
    Assert-CloudfieldEqual 'old checksum-case CLI' ([IO.File]::ReadAllText($oldCli)) 'locked CLI was damaged'

    # A running CLI is named with the command that stops it, before any change.
    $runningBin = Join-Path $root 'running-bin'
    New-Item -ItemType Directory -Path $runningBin -Force | Out-Null
    $runningCli = Join-Path $runningBin 'cloudfield.exe'
    Copy-Item -LiteralPath (Join-Path $env:SystemRoot 'System32\PING.EXE') -Destination $runningCli
    $runningProcess = Start-Process -FilePath $runningCli -ArgumentList @('-n', '60', '127.0.0.1') -WindowStyle Hidden -PassThru
    try {
        $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', $version, '-Role', 'none', '-BinDir', $runningBin) @{
            CLOUDFIELD_BASE_URL = $baseUrl
        }
    } finally {
        Stop-Process -Id $runningProcess.Id -Force -ErrorAction SilentlyContinue
        $runningProcess.WaitForExit()
    }
    Assert-CloudfieldTest ($result.ExitCode -ne 0) 'install over a running CLI was reported as success'
    foreach ($expected in @(('cloudfield (pid {0}) {1}' -f $runningProcess.Id, $runningCli), 'Nothing was changed.', ('Stop-Process -Id {0}' -f $runningProcess.Id))) {
        Assert-CloudfieldTest ($result.Stderr.Contains($expected)) ("running CLI message lacks [{0}]: {1}" -f $expected, $result.Output)
    }
    Assert-CloudfieldTest (Get-CloudfieldTestBytesEqual (Join-Path $env:SystemRoot 'System32\PING.EXE') $runningCli) 'install over a running CLI replaced it'
    Assert-CloudfieldEqual $beforePath (Get-CloudfieldTestUserPath) 'locked CLI changed user PATH'

    $runningLocal = Join-Path $root 'running-local'
    $runningDesktop = Join-Path $runningLocal 'Programs\Cloudfield Desktop\cloudfield-desktop.exe'
    New-Item -ItemType Directory -Path (Split-Path -Parent $runningDesktop) -Force | Out-Null
    Copy-Item -LiteralPath (Join-Path $env:SystemRoot 'System32\PING.EXE') -Destination $runningDesktop
    Write-CloudfieldRelease $releaseRoot $version $fixture $fixture
    $desktopProcess = Start-Process -FilePath $runningDesktop -ArgumentList @('-n', '60', '127.0.0.1') -WindowStyle Hidden -PassThru
    try {
        $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', $version) @{
            CLOUDFIELD_BASE_URL = $baseUrl
            LOCALAPPDATA = $runningLocal
        }
    } finally {
        Stop-Process -Id $desktopProcess.Id -Force -ErrorAction SilentlyContinue
        $desktopProcess.WaitForExit()
    }
    Assert-CloudfieldTest ($result.ExitCode -ne 0) 'install beside a running desktop app was reported as success'
    foreach ($expected in @(('cloudfield-desktop (pid {0}) {1}' -f $desktopProcess.Id, $runningDesktop), 'Nothing was changed.')) {
        Assert-CloudfieldTest ($result.Stderr.Contains($expected)) ("running desktop message lacks [{0}]: {1}" -f $expected, $result.Output)
    }
    Assert-CloudfieldTest (-not (Test-Path -LiteralPath (Join-Path $runningLocal 'Programs\Cloudfield\cloudfield.exe'))) 'install beside a running desktop app installed the CLI'

    # A fresh default install invokes the exact installed CLI and leaves the
    # generated desktop executable beside (not inside) the CLI directory.
    $freshLocal = Join-Path $root 'fresh-localappdata'
    New-Item -ItemType Directory -Path $freshLocal -Force | Out-Null
    $freshLog = Join-Path $root 'fresh.log'
    $freshUserPath = '%SystemRoot%\System32;;C:\unrelated-tools;'
    Set-CloudfieldUserPath $freshUserPath
    Write-CloudfieldRelease $releaseRoot $version $fixture $fixture
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', $version) @{
        CLOUDFIELD_BASE_URL = $baseUrl
        LOCALAPPDATA = $freshLocal
        CLOUDFIELD_FIXTURE_LOG = $freshLog
        CLOUDFIELD_DESKTOP_TARGET = (Join-Path $freshLocal 'Programs\Cloudfield Desktop\cloudfield-desktop.exe')
        CLOUDFIELD_BIN = 'caller-sentinel'
        PATH = (Join-Path $env:SystemRoot 'System32')
        PATHEXT = '.EXE;.CMD'
    }
    $freshBin = Join-Path $freshLocal 'Programs\Cloudfield'
    $freshCli = Join-Path $freshBin 'cloudfield.exe'
    $freshDesktop = Join-Path $freshLocal 'Programs\Cloudfield Desktop\cloudfield-desktop.exe'
    Assert-CloudfieldEqual 0 $result.ExitCode ("fresh default install failed: " + $result.Output)
    Assert-CloudfieldTest (Get-CloudfieldTestBytesEqual $fixture $freshCli) 'fresh install did not retain the CLI executable'
    Assert-CloudfieldTest (Test-Path -LiteralPath $freshDesktop -PathType Leaf) 'GUI build did not create the sibling desktop executable'
    foreach ($expected in @(
            '[3/3] installing the desktop app (the build output follows)',
            'fixture stdout progress',
            ('      installed {0}' -f $freshDesktop),
            ('Done: Cloudfield {0} is installed (' -f $version),
            'Open Cloudfield from the Start menu to connect your server, or from a new terminal:',
            '  1. cfd login                          # sign in with GitHub',
            '  2. cfd link --claim <code>            # your server, with the code its setup printed')) {
        Assert-CloudfieldTest ($result.Stdout.Contains($expected)) ("fresh install output lacks [{0}]: {1}" -f $expected, $result.Output)
    }
    # Its console is redirected, so nobody is there to see the app.
    foreach ($unexpected in @('Cloudfield is open', 'did not open', 'tailnet')) {
        Assert-CloudfieldTest (-not $result.Output.Contains($unexpected)) ("redirected install tried to open the app: " + $result.Output)
    }

    # Every installer run here has a redirected console, so the launch is
    # tested on the installer's own functions. The shortcut starts the fixture,
    # which records that it ran and exits: no app is left running.
    $installerAst = [Management.Automation.Language.Parser]::ParseFile($installer, [ref]$null, [ref]$null)
    foreach ($name in @('Invoke-CloudfieldGuiBuild', 'Test-CloudfieldElevated', 'Test-CloudfieldHighIntegrity', 'Test-CloudfieldSomeoneToSee', 'Open-CloudfieldDesktop')) {
        $definition = $installerAst.Find({ param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq $name }, $true)
        Assert-CloudfieldTest ($null -ne $definition) ("install.ps1 has no function {0}" -f $name)
        . ([scriptblock]::Create($definition.Extent.Text))
    }
    # Each gate is checked on its own: CI is cleared or set alone, and the
    # runner's elevated token is stood in for by one that is not, so neither
    # can answer for the gate under test.
    $realElevated = ${function:Test-CloudfieldElevated}
    ${function:Test-CloudfieldElevated} = { $false }
    $oldCI = $env:CI
    try {
        if ([Console]::IsOutputRedirected) {
            $env:CI = $null
            Assert-CloudfieldTest (-not (Test-CloudfieldSomeoneToSee)) 'a redirected console counted as someone to see the app'
        }
        else {
            $env:CI = 'true'
            Assert-CloudfieldTest (-not (Test-CloudfieldSomeoneToSee)) 'CI counted as someone to see the app'
        }
    }
    finally {
        $env:CI = $oldCI
        ${function:Test-CloudfieldElevated} = $realElevated
    }

    # A token Windows treats as Administrator is elevated, so its label is
    # High; a hosted runner's is. An operator token can be elevated without
    # Administrators, so only this direction holds.
    $principal = New-Object Security.Principal.WindowsPrincipal ([Security.Principal.WindowsIdentity]::GetCurrent())
    if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        # Unreadable labels also answer elevated, so first prove this one reads.
        $label = & (Join-Path ([Environment]::GetFolderPath('System')) 'whoami.exe') /groups /fo csv /nh
        Assert-CloudfieldTest (@(@($label) -match '"S-1-16-(12288|16384)"').Count -gt 0) ("an Administrator token has no High or System label: " + ($label -join "`n"))
        $global:LASTEXITCODE = 7
        Assert-CloudfieldTest (Test-CloudfieldElevated) 'an Administrator token was not read as elevated'
    }
    else {
        $global:LASTEXITCODE = 7
        [void](Test-CloudfieldElevated)
    }
    Assert-CloudfieldEqual 7 $global:LASTEXITCODE 'the elevation check changed LASTEXITCODE'
    # The Actions step exits with whatever LASTEXITCODE is left.
    $global:LASTEXITCODE = 0
    $users = '"BUILTIN\Users","Alias","S-1-5-32-545","Mandatory group, Enabled by default, Enabled group"'
    foreach ($case in @(
            @{ Label = 'S-1-16-8192'; Elevated = $false },
            @{ Label = 'S-1-16-8448'; Elevated = $false },
            @{ Label = 'S-1-16-12288'; Elevated = $true },
            @{ Label = 'S-1-16-16384'; Elevated = $true },
            @{ Label = 'S-1-16-20480'; Elevated = $true })) {
        $groups = @($users, ('"Mandatory Label\Some Level","Label","{0}",""' -f $case.Label))
        Assert-CloudfieldEqual $case.Elevated (Test-CloudfieldHighIntegrity $groups) ("integrity label {0}" -f $case.Label)
    }
    Assert-CloudfieldTest (Test-CloudfieldHighIntegrity @($users)) 'a token with no integrity label was not treated as elevated'
    Assert-CloudfieldTest (Test-CloudfieldHighIntegrity $null) 'no whoami output was not treated as elevated'
    $launchCase = Join-Path $root 'launch-case'
    New-Item -ItemType Directory -Path $launchCase -Force | Out-Null
    # A profile path outside the console code page reaches the installer intact.
    $priorBin = [Environment]::GetEnvironmentVariable('CLOUDFIELD_BIN', 'Process')
    $env:CLOUDFIELD_FIXTURE_LAUNCHER = Join-Path $launchCase ("J{0}rg {1}\Cloudfield.lnk" -f [char]0x00F6, [char]0x6771)
    try {
        $printedLauncher = Invoke-CloudfieldGuiBuild $fixture
    }
    finally {
        $expectedLauncher = $env:CLOUDFIELD_FIXTURE_LAUNCHER
        Remove-Item -LiteralPath 'Env:CLOUDFIELD_FIXTURE_LAUNCHER' -ErrorAction SilentlyContinue
    }
    Assert-CloudfieldEqual $priorBin ([Environment]::GetEnvironmentVariable('CLOUDFIELD_BIN', 'Process')) 'successful GUI build did not restore CLOUDFIELD_BIN'
    # Only a process with a console can switch its code page; a person
    # running the installer always has one.
    $hasConsole = $true
    try { [Console]::OutputEncoding = [Console]::OutputEncoding } catch { $hasConsole = $false }
    if ($hasConsole) {
        Assert-CloudfieldEqual $expectedLauncher $printedLauncher 'a non-ASCII launcher path did not survive the build output'
    }
    else {
        Write-Host 'install-test: no console, so the non-ASCII launcher path is not checked'
    }
    $launchShortcut = Join-Path $launchCase 'Cloudfield.lnk'
    $env:CLOUDFIELD_FIXTURE_LAUNCHER = $launchShortcut
    try {
        $printedLauncher = Invoke-CloudfieldGuiBuild $fixture
    }
    finally {
        Remove-Item -LiteralPath 'Env:CLOUDFIELD_FIXTURE_LAUNCHER' -ErrorAction SilentlyContinue
    }
    Assert-CloudfieldEqual $launchShortcut $printedLauncher 'the installer did not read the launcher gui build printed'
    $launched = Join-Path $launchCase 'launched.txt'
    $link = (New-Object -ComObject WScript.Shell).CreateShortcut($launchShortcut)
    $link.TargetPath = $fixture
    $link.Arguments = 'launched "{0}"' -f $launched
    $link.WorkingDirectory = $launchCase
    $link.Save()
    Assert-CloudfieldEqual $null (Open-CloudfieldDesktop $launchShortcut) 'the shortcut did not start'
    $deadline = [DateTime]::UtcNow.AddSeconds(30)
    while (-not (Test-Path -LiteralPath $launched) -and [DateTime]::UtcNow -lt $deadline) { Start-Sleep -Milliseconds 100 }
    Assert-CloudfieldTest (Test-Path -LiteralPath $launched) 'the shortcut did not start its target'
    $missingFailure = Open-CloudfieldDesktop (Join-Path $launchCase 'missing.lnk')
    Assert-CloudfieldTest (-not [string]::IsNullOrWhiteSpace($missingFailure)) 'a missing shortcut was reported as started'
    Assert-CloudfieldEqual 'the desktop app build printed no launcher' (Open-CloudfieldDesktop $null) 'no launcher was not reported'

    Assert-CloudfieldTest ($result.Stderr.Contains('fixture stderr progress')) ("desktop build stderr did not reach the console: " + $result.Output)
    Assert-CloudfieldTest (-not $result.Stderr.Contains('NativeCommandError')) ("desktop build stderr became an error record: " + $result.Stderr)
    Assert-CloudfieldTest ((Get-CloudfieldTestUserPath).StartsWith($freshUserPath)) 'fresh install altered unrelated PATH entries'
    # Match internal/selfupdate.writeShim byte for byte.
    $shimText = '@"%~dp0cloudfield.exe" %*' + "`r`n"
    $freshShim = Join-Path $freshBin 'cloudfield.cmd'
    Assert-CloudfieldTest (-not (Test-Path -LiteralPath $freshShim)) 'fresh install created a redundant cloudfield.cmd'
    $freshCfd = Join-Path $freshBin 'cfd.cmd'
    Assert-CloudfieldEqual $shimText ([Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes($freshCfd))) 'fresh install did not write the cfd.cmd shim'
    Assert-CloudfieldTest ([Environment]::GetEnvironmentVariable('Path', 'User').StartsWith([Environment]::ExpandEnvironmentVariables($freshUserPath))) 'fresh install stopped expanding PATH tokens'

    # Reinstall twice: unrelated files survive and a case/trailing-slash PATH
    # entry is recognized without destroying expandable tokens.
    $unrelated = Join-Path $freshBin 'keep-me.txt'
    [IO.File]::WriteAllText($unrelated, 'unrelated user file')
    $tokenPath = '%SystemRoot%\System32;' + $freshBin.ToUpperInvariant() + '\'
    Set-CloudfieldUserPath $tokenPath
    $reinstallLog = Join-Path $root 'reinstall.log'
    Write-CloudfieldRelease $releaseRoot $version $fixture $fixture
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', $version, '-Role', 'none', '-BinDir', ($freshBin + '\')) @{
        CLOUDFIELD_BASE_URL = $baseUrl
        CLOUDFIELD_FIXTURE_LOG = $reinstallLog
    }
    Assert-CloudfieldEqual 0 $result.ExitCode ("first reinstall failed: " + $result.Output)
    [IO.File]::WriteAllText($requestLog, '')
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', $version, '-Role', 'none', '-BinDir', $freshBin) @{
        CLOUDFIELD_BASE_URL = $baseUrl
        CLOUDFIELD_FIXTURE_LOG = $reinstallLog
    }
    Assert-CloudfieldEqual 0 $result.ExitCode ("second reinstall failed: " + $result.Output)
    Assert-CloudfieldTest ($result.Stdout.Contains(('[2/2] CLI {0} is already installed' -f $version))) ("unchanged reinstall did not say so: " + $result.Output)
    Assert-CloudfieldTest (-not ([IO.File]::ReadAllText($requestLog).Contains('cloudfield-windows-amd64.exe'))) 'unchanged reinstall downloaded the CLI again'
    Assert-CloudfieldEqual 'unrelated user file' ([IO.File]::ReadAllText($unrelated)) 'reinstall deleted an unrelated file'
    Assert-CloudfieldTest (-not (Test-Path -LiteralPath $freshShim)) 'reinstall created a redundant cloudfield.cmd'
    Assert-CloudfieldEqual $shimText ([Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes($freshCfd))) 'reinstall changed cfd.cmd'
    Assert-CloudfieldTest (-not $result.Output.Contains('cfd.cmd')) ("reinstall called its own cfd.cmd another's: " + $result.Output)
    $finalUserPath = Get-CloudfieldTestUserPath
    Assert-CloudfieldTest ($finalUserPath.Contains('%SystemRoot%\System32')) 'reinstall lost an expandable PATH token'
    $normalizedEntries = @($finalUserPath -split ';' | ForEach-Object { Get-CloudfieldNormalizedPathEntry $_ })
    $normalizedBin = Get-CloudfieldNormalizedPathEntry $freshBin
    Assert-CloudfieldEqual 1 (@($normalizedEntries | Where-Object { $_ -eq $normalizedBin }).Count) 'reinstall duplicated the install directory in PATH'

    # A disappearing installed file leaves Get-FileHash with no output.
    $wrapper = Join-Path $root 'unreadable.ps1'
    [IO.File]::WriteAllText($wrapper, @'
Set-StrictMode -Version 2.0
# Load the Windows PowerShell function before defining its test override.
Import-Module Microsoft.PowerShell.Utility -ErrorAction Stop
function Get-FileHash {
    [CmdletBinding()]
    param($LiteralPath, $Algorithm)
    if ($LiteralPath -eq $env:UNREADABLE_CLI) { return }
    Microsoft.PowerShell.Utility\Get-FileHash -LiteralPath $LiteralPath -Algorithm $Algorithm
}
& $env:TEST_INSTALLER -Version $env:TEST_VERSION -Role none -BinDir (Split-Path $env:UNREADABLE_CLI)
'@
    )
    [IO.File]::WriteAllText($requestLog, '')
    $result = Invoke-CloudfieldPowerShellFile $wrapper @() @{
        TEST_INSTALLER = $installer
        TEST_VERSION = $version
        UNREADABLE_CLI = $freshCli
        CLOUDFIELD_BASE_URL = $baseUrl
        CLOUDFIELD_FIXTURE_LOG = $reinstallLog
    }
    Assert-CloudfieldEqual 0 $result.ExitCode ("unreadable reinstall failed: " + $result.Output)
    Assert-CloudfieldTest ([IO.File]::ReadAllText($requestLog).Contains('cloudfield-windows-amd64.exe')) 'unreadable CLI was not downloaded again'

    # The documented one-line install pipes the script into Invoke-Expression:
    # options come from the environment, and a failure must not exit the
    # caller's session, so PowerShell's own error record follows the error line.
    $pipedBin = Join-Path $root 'piped-bin'
    $pipedCli = Join-Path $pipedBin 'cloudfield.exe'
    $servedScripts = Join-Path $releaseRoot 'scripts'
    New-Item -ItemType Directory -Path $servedScripts -Force | Out-Null
    Copy-Item -LiteralPath $installer -Destination $servedScripts
    $pipedUrl = $baseUrl + '/scripts/install.ps1'
    $pipedEnv = @{
        CLOUDFIELD_BASE_URL = $baseUrl
        CLOUDFIELD_VERSION = $version
        CLOUDFIELD_ROLE = 'none'
        CLOUDFIELD_BIN_DIR = $pipedBin
    }
    Write-CloudfieldRelease $releaseRoot $version $fixture $fixture -BadAmdChecksum $true
    $result = Invoke-CloudfieldPowerShellFile -PipedUrl $pipedUrl -Environment $pipedEnv
    Assert-CloudfieldEqual 1 $result.ExitCode ("piped install with a bad checksum did not fail: " + $result.Output)
    Assert-CloudfieldTest ($result.Stderr.Contains('cloudfield install: error: checksum mismatch for cloudfield-windows-amd64.exe')) ("piped install did not print the error: " + $result.Output)
    Assert-CloudfieldTest (-not (Test-Path -LiteralPath $pipedCli)) 'piped install with a bad checksum installed the CLI'
    Write-CloudfieldRelease $releaseRoot $version $fixture $fixture
    $result = Invoke-CloudfieldPowerShellFile -PipedUrl $pipedUrl -Environment $pipedEnv
    Assert-CloudfieldEqual 0 $result.ExitCode ("piped install failed: " + $result.Output)
    Assert-CloudfieldTest (Get-CloudfieldTestBytesEqual $fixture $pipedCli) 'piped install did not install the release CLI'

    # -Role none permits historical releases without invoking the fixture/build.
    $noneBin = Join-Path $root 'none-bin'
    $noneLog = Join-Path $root 'none.log'
    New-Item -ItemType Directory -Path $noneBin -Force | Out-Null
    # Leave both foreign batch files alone.
    $takenShim = Join-Path $noneBin 'cloudfield.cmd'
    [IO.File]::WriteAllText($takenShim, 'not ours')
    $takenCfd = Join-Path $noneBin 'cfd.cmd'
    [IO.File]::WriteAllText($takenCfd, 'not ours')
    Write-CloudfieldRelease $releaseRoot 'v0.4.0-alpha.6' $fixture $fixture
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', 'v0.4.0-alpha.6', '-Role', 'none', '-BinDir', $noneBin) @{
        CLOUDFIELD_BASE_URL = $baseUrl
        CLOUDFIELD_FIXTURE_LOG = $noneLog
    }
    Assert-CloudfieldEqual 0 $result.ExitCode ("CLI-only install failed: " + $result.Output)
    Assert-CloudfieldTest (Test-Path -LiteralPath (Join-Path $noneBin 'cloudfield.exe') -PathType Leaf) 'CLI-only install did not install the CLI'
    Assert-CloudfieldEqual 'not ours' ([IO.File]::ReadAllText($takenShim)) 'install replaced a cloudfield.cmd it did not write'
    Assert-CloudfieldTest (-not $result.Output.Contains('cloudfield.cmd')) ("install warned about a cloudfield.cmd that is not its own: " + $result.Output)
    Assert-CloudfieldEqual 'not ours' ([IO.File]::ReadAllText($takenCfd)) 'install replaced a cfd.cmd it did not write'
    Assert-CloudfieldTest ($result.Stdout.Contains(("{0} is not Cloudfield's, so it was left as it is; type cloudfield" -f $takenCfd))) ("install did not say it left a cfd.cmd that is not its own: " + $result.Output)
    Assert-CloudfieldTest ($result.Stdout.Contains('1. cloudfield login')) 'installer recommended a foreign cfd.cmd'
    Assert-CloudfieldTest (-not (Test-Path -LiteralPath $noneLog)) 'CLI-only opt out invoked GUI build'

    # An earlier cfd.cmd on PATH can shadow our new launcher.
    $cloudfieldBin = Join-Path $root 'cloudfield-bin'
    $cloudfieldLog = Join-Path $root 'cloudfield.log'
    New-Item -ItemType Directory -Path $cloudfieldBin -Force | Out-Null
    [IO.File]::WriteAllText((Join-Path $root 'cfd.cmd'), '@exit /b 99')
    $result = Invoke-CloudfieldPowerShellFile $installer @() @{
        PATH = $root + ';' + (Join-Path $env:SystemRoot 'System32')
        PATHEXT = '.EXE;.CMD'
        CLOUDFIELD_BASE_URL = $baseUrl
        CLOUDFIELD_VERSION = 'v0.4.0-alpha.6'
        CLOUDFIELD_ROLE = 'none'
        CLOUDFIELD_BIN_DIR = $cloudfieldBin
        CLOUDFIELD_FIXTURE_LOG = $cloudfieldLog
    }
    Assert-CloudfieldEqual 0 $result.ExitCode ("CLOUDFIELD_ install failed: " + $result.Output)
    Assert-CloudfieldTest (Test-Path -LiteralPath (Join-Path $cloudfieldBin 'cloudfield.exe') -PathType Leaf) 'CLOUDFIELD_BIN_DIR or CLOUDFIELD_VERSION was not used'
    Assert-CloudfieldTest (-not (Test-Path -LiteralPath $cloudfieldLog)) 'CLOUDFIELD_ROLE=none invoked GUI build'
    Assert-CloudfieldEqual $shimText ([IO.File]::ReadAllText((Join-Path $cloudfieldBin 'cfd.cmd'))) 'CLI-only install omitted cfd.cmd'
    Assert-CloudfieldTest ($result.Stdout.Contains('1. cloudfield login')) 'installer recommended a shadowed cfd.cmd'

    # A desktop failure leaves the newly installed CLI and restores CLOUDFIELD_BIN.
    # Called from a script with & or dot-sourced, the installer prints the
    # error once and throws, so the caller's catch sees it.
    $failureCase = Join-Path $root 'failure-case'
    $failureBin = Join-Path $failureCase 'bin'
    New-Item -ItemType Directory -Path $failureBin -Force | Out-Null
    $failureLog = Join-Path $root 'failure.log'
    $restoreResult = Join-Path $root 'restored-cloudfield-bin.txt'
    $installerLiteral = $installer.Replace("'", "''")
    $failureCaseLiteral = $failureCase.Replace("'", "''")
    $restoreLiteral = $restoreResult.Replace("'", "''")
    Write-CloudfieldRelease $releaseRoot $version $fixture $fixture
    foreach ($operator in @('&', '.')) {
        $wrapper = Join-Path $root 'caller-wrapper.ps1'
        $wrapperSource = @"
`$env:CLOUDFIELD_BIN = 'caller-sentinel'
Set-Location -LiteralPath '$failureCaseLiteral'
try {
    $operator '$installerLiteral' -Version '$version' -Role client -BinDir '.\bin'
    'caller was not told'
}
catch {
    'caller caught: ' + `$_.Exception.Message
}
[IO.File]::WriteAllText('$restoreLiteral', [Environment]::GetEnvironmentVariable('CLOUDFIELD_BIN', 'Process'))
"@
        [IO.File]::WriteAllText($wrapper, $wrapperSource)
        Remove-Item -LiteralPath $restoreResult -Force -ErrorAction SilentlyContinue
        $result = Invoke-CloudfieldPowerShellFile $wrapper @() @{
            CLOUDFIELD_BASE_URL = $baseUrl
            CLOUDFIELD_FIXTURE_LOG = $failureLog
            CLOUDFIELD_GUI_FAIL = '1'
        }
        Assert-CloudfieldEqual 0 $result.ExitCode ("wrapper under {0} failed: {1}" -f $operator, $result.Output)
        Assert-CloudfieldTest ($result.Stdout.Contains('caller caught: the desktop app build exited with code 23. The CLI is installed; rerun: ')) ("installer under {0} did not throw to its caller: {1}" -f $operator, $result.Output)
        Assert-CloudfieldTest ($result.Stderr.Contains('cloudfield install: error: the desktop app build exited with code 23')) ("desktop failure was not reported: " + $result.Output)
        Assert-CloudfieldTest ($result.Stderr.Contains('fixture desktop failure')) ("desktop failure output did not reach the console: " + $result.Output)
        Assert-CloudfieldEqual 1 ([regex]::Matches($result.Stderr, 'exited with code 23').Count) ("desktop failure under {0} printed the error more than once: {1}" -f $operator, $result.Stderr)
        Assert-CloudfieldTest (Test-Path -LiteralPath (Join-Path $failureBin 'cloudfield.exe') -PathType Leaf) 'desktop failure lost the installed CLI'
        Assert-CloudfieldEqual 'caller-sentinel' ([IO.File]::ReadAllText($restoreResult)) ("installer under {0} did not restore CLOUDFIELD_BIN" -f $operator)
    }

    # Old client releases are rejected before download/install/build mutation;
    # role none remains the deliberate escape hatch for an old CLI.
    $unsafeBin = Join-Path $root 'unsafe-bin'
    New-Item -ItemType Directory -Path $unsafeBin -Force | Out-Null
    $unsafeCli = Join-Path $unsafeBin 'cloudfield.exe'
    [IO.File]::WriteAllText($unsafeCli, 'old unsafe CLI')
    $unsafeLog = Join-Path $root 'unsafe.log'
    $unsafeBeforePath = '%SystemRoot%\System32;C:\safe-tools'
    foreach ($oldVersion in @('v0.4.0-alpha.5', 'v0.4.0-alpha.6', 'v0.5.0-alpha.1', 'v0.5.1-alpha.3')) {
        Set-CloudfieldUserPath $unsafeBeforePath
        [IO.File]::WriteAllText($requestLog, '')
        $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', $oldVersion, '-Role', 'client', '-BinDir', $unsafeBin) @{
            CLOUDFIELD_BASE_URL = $baseUrl
            CLOUDFIELD_FIXTURE_LOG = $unsafeLog
        }
        Assert-CloudfieldTest ($result.ExitCode -ne 0) ("unsafe old client release was accepted: " + $oldVersion)
        Assert-CloudfieldEqual 'old unsafe CLI' ([IO.File]::ReadAllText($unsafeCli)) 'unsafe release mutated the CLI'
        Assert-CloudfieldEqual $unsafeBeforePath (Get-CloudfieldTestUserPath) 'unsafe release changed user PATH'
        Assert-CloudfieldEqual '' ([IO.File]::ReadAllText($requestLog)) 'unsafe release requested a download'
        Assert-CloudfieldTest (-not (Test-Path -LiteralPath $unsafeLog)) 'unsafe release executed the fixture'
    }

    # The exact floor is exercised by the fresh install above; later numeric
    # prereleases and stable releases must also install and build successfully.
    foreach ($supportedVersion in @('v0.5.1-alpha.10', 'v0.5.1')) {
        $supportedBin = Join-Path $root $supportedVersion
        $supportedLog = Join-Path $supportedBin 'build.log'
        New-Item -ItemType Directory -Path $supportedBin -Force | Out-Null
        Write-CloudfieldRelease $releaseRoot $supportedVersion $fixture $fixture
        $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', $supportedVersion, '-Role', 'client', '-BinDir', $supportedBin) @{
            CLOUDFIELD_BASE_URL = $baseUrl
            CLOUDFIELD_FIXTURE_LOG = $supportedLog
        }
        Assert-CloudfieldEqual 0 $result.ExitCode ("supported release install failed: " + $result.Output)
        Assert-CloudfieldTest (Get-CloudfieldTestBytesEqual $fixture (Join-Path $supportedBin 'cloudfield.exe')) 'supported release did not install the CLI'
        Assert-CloudfieldTest (Test-Path -LiteralPath $supportedLog -PathType Leaf) 'supported release did not invoke GUI build'
    }

    # Simulate 32-bit PowerShell on a 64-bit ARM host.  The native override is
    # authoritative and only the arm64 asset may be requested/installed.
    $archBin = Join-Path $root 'architecture-bin'
    New-Item -ItemType Directory -Path $archBin -Force | Out-Null
    $archLog = Join-Path $root 'architecture.log'
    [IO.File]::WriteAllText($requestLog, '')
    Write-CloudfieldRelease $releaseRoot $version $fixture 'arm-native-payload'
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', $version, '-Role', 'none', '-BinDir', $archBin) @{
        CLOUDFIELD_BASE_URL = $baseUrl
        CLOUDFIELD_FIXTURE_LOG = $archLog
        PROCESSOR_ARCHITEW6432 = 'ARM64'
        PROCESSOR_ARCHITECTURE = 'x86'
    }
    Assert-CloudfieldEqual 0 $result.ExitCode ("native architecture detection install failed: " + $result.Output)
    Assert-CloudfieldEqual 'arm-native-payload' ([IO.File]::ReadAllText((Join-Path $archBin 'cloudfield.exe'))) 'native architecture detection selected the wrong asset'
    $requests = [IO.File]::ReadAllText($requestLog)
    Assert-CloudfieldTest ($requests.Contains('cloudfield-windows-arm64.exe')) 'architecture test did not request arm64 asset'
    Assert-CloudfieldTest (-not $requests.Contains('cloudfield-windows-amd64.exe')) 'architecture test requested the emulated x86 asset'

    # Release selection.  Payloads are text because -Role none never runs them,
    # which lets each assertion name the exact release that was installed.
    $selectBin = Join-Path $root 'select-bin'
    New-Item -ItemType Directory -Path $selectBin -Force | Out-Null
    $selectCli = Join-Path $selectBin 'cloudfield.exe'
    $selectEnv = @{
        CLOUDFIELD_BASE_URL = $baseUrl
        CLOUDFIELD_LATEST_URL = ($baseUrl + '/latest')
        CLOUDFIELD_API_URL = ($baseUrl + '/api')
    }
    foreach ($tag in @('v0.6.0', 'v0.7.0-alpha.8', 'v0.7.0-alpha.9', 'v0.7.0-alpha.10', 'v0.7.0-alpha.11', 'v0.7.0-alpha.13', 'v0.7.0-alpha.14', 'v0.7.0-alpha.15', 'v0.7.0-alpha.16', 'v0.7.0-alpha.17', 'v0.7.0-alpha.18', 'nightly')) {
        $omit = @()
        $badChecksum = $false
        $manifestVersion = $tag
        switch ($tag) {
            'v0.6.0' { $omit = @('cloudfield-release.json', 'cloudfield-release.json.sig') }
            'v0.7.0-alpha.8' { $omit = @('cloudfield-release.json.sig') }
            'v0.7.0-alpha.10' { $omit = @('cloudfield-windows-amd64.exe') }
            'v0.7.0-alpha.11' { $omit = @('cloudfield-release.json.sig') }
            'v0.7.0-alpha.17' { $omit = @('cloudfield-release.json') }
            'v0.7.0-alpha.18' { $omit = @('cloudfield-release.json', 'cloudfield-release.json.sig') }
            'v0.7.0-alpha.15' { $badChecksum = $true }
            'v0.7.0-alpha.16' { $manifestVersion = 'v0.7.0-alpha.9' }
        }
        Write-CloudfieldRelease $releaseRoot $tag ('cli ' + $tag) ('arm ' + $tag) -BadAmdChecksum $badChecksum -ManifestVersion $manifestVersion -Omit $omit
    }
    $allTags = @('nightly', 'v0.7.0-alpha.18', 'v0.7.0-alpha.17', 'v0.7.0-alpha.14', 'v0.7.0-alpha.13', 'v0.7.0-alpha.12', 'v0.7.0-alpha.11', 'v0.7.0-alpha.10', 'v0.7.0-alpha.9', 'v0.7.0-alpha.8', 'v0.6.0')
    Write-CloudfieldApi $releaseRoot -Tags $allTags -Drafts @('v0.7.0-alpha.13') -Prereleases @('v0.7.0-alpha.14')

    $fallbackCases = @(
        @{ Latest = 'v0.7.0-alpha.12'; Reason = 'no checksums.txt' },
        @{ Latest = 'v0.7.0-alpha.11'; Reason = 'no cloudfield-release.json.sig' },
        @{ Latest = 'v0.7.0-alpha.17'; Reason = 'no cloudfield-release.json' },
        @{ Latest = 'v0.7.0-alpha.18'; Reason = 'no cloudfield-release.json' },
        @{ Latest = 'v0.7.0-alpha.10'; Reason = 'no cloudfield-windows-amd64.exe' }
    )
    foreach ($case in $fallbackCases) {
        [IO.File]::WriteAllText($selectCli, 'old select CLI')
        [IO.File]::WriteAllText((Join-Path $releaseRoot 'latest.txt'), $case.Latest)
        [IO.File]::WriteAllText($requestLog, '')
        $result = Invoke-CloudfieldPowerShellFile $installer @('-Role', 'none', '-BinDir', $selectBin) $selectEnv
        Assert-CloudfieldEqual 0 $result.ExitCode ("fallback from {0} failed: {1}" -f $case.Latest, $result.Output)
        Assert-CloudfieldEqual 'cli v0.7.0-alpha.9' ([IO.File]::ReadAllText($selectCli)) ("fallback from {0} installed the wrong release" -f $case.Latest)
        $expected = '{0} is not fully published yet ({1}); looking for the newest complete release' -f $case.Latest, $case.Reason
        Assert-CloudfieldTest ($result.Stdout.Contains($expected)) ("fallback did not explain itself; expected [{0}] in: {1}" -f $expected, $result.Output)
        Assert-CloudfieldTest ($result.Stdout.Contains('installing v0.7.0-alpha.9, the newest complete release')) ("fallback did not name the installed version: " + $result.Output)
        Assert-CloudfieldTest ($result.Stdout.Contains('verified cloudfield-windows-amd64.exe SHA-256 and size against checksums.txt and cloudfield-release.json; cloudfield-release.json.sig is not checked (PowerShell has no ed25519 verifier)')) ("fallback did not report the unverified signature: " + $result.Output)
        Assert-CloudfieldTest (-not $result.Stdout.Contains('skipping')) ("fallback reported unprobed releases: " + $result.Output)
        $requests = @([IO.File]::ReadAllLines($requestLog))
        foreach ($ignored in @('v0.7.0-alpha.18/', 'v0.7.0-alpha.17/', 'v0.7.0-alpha.14/', 'v0.7.0-alpha.13/', 'v0.7.0-alpha.11/', 'v0.7.0-alpha.10/', 'nightly/', 'v0.7.0-alpha.8/', 'v0.6.0/')) {
            if ($ignored -eq ($case.Latest + '/')) { continue }
            Assert-CloudfieldTest (@($requests | Where-Object { $_.StartsWith($ignored) }).Count -eq 0) ("fallback requested {0} assets: {1}" -f $ignored, ($requests -join ', '))
        }
    }

    # A pinned complete release installs without consulting latest or the API.
    [IO.File]::WriteAllText($requestLog, '')
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', 'v0.7.0-alpha.9', '-Role', 'none', '-BinDir', $selectBin) $selectEnv
    Assert-CloudfieldEqual 0 $result.ExitCode ("pinned complete release failed: " + $result.Output)
    Assert-CloudfieldEqual 'cli v0.7.0-alpha.9' ([IO.File]::ReadAllText($selectCli)) 'pinned complete release installed the wrong CLI'
    $requests = @([IO.File]::ReadAllLines($requestLog))
    Assert-CloudfieldTest (@($requests | Where-Object { -not $_.StartsWith('v0.7.0-alpha.9/') }).Count -eq 0) ("pinned release requested other paths: " + ($requests -join ', '))

    # The old CLI's version comes from its VERSIONINFO, never from running
    # it; without one, the upgrade names only the new version.
    $upgradeBin = Join-Path $root 'upgrade-bin'
    $upgradeLog = Join-Path $root 'upgrade.log'
    New-Item -ItemType Directory -Path $upgradeBin -Force | Out-Null
    Copy-Item -LiteralPath $fixture -Destination (Join-Path $upgradeBin 'cloudfield.exe')
    $upgradeEnv = $selectEnv.Clone()
    $upgradeEnv.CLOUDFIELD_FIXTURE_LOG = $upgradeLog
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', 'v0.7.0-alpha.9', '-Role', 'none', '-BinDir', $upgradeBin) $upgradeEnv
    Assert-CloudfieldEqual 0 $result.ExitCode ("upgrade failed: " + $result.Output)
    Assert-CloudfieldTest ($result.Stdout.Contains('[2/2] installing the CLI v0.7.0-alpha.9')) ("upgrade without VERSIONINFO named an old version: " + $result.Output)
    Assert-CloudfieldTest (-not (Test-Path -LiteralPath $upgradeLog)) 'upgrade executed the old CLI'

    # A release from before v0.7.0-alpha.12 has neither manifest file; pinned
    # or latest, it installs on checksums.txt alone and says so.
    [IO.File]::WriteAllText((Join-Path $releaseRoot 'latest.txt'), 'v0.6.0')
    foreach ($arguments in @(@('-Version', 'v0.6.0'), @())) {
        [IO.File]::WriteAllText($selectCli, 'old select CLI')
        [IO.File]::WriteAllText($requestLog, '')
        $result = Invoke-CloudfieldPowerShellFile $installer ($arguments + @('-Role', 'none', '-BinDir', $selectBin)) $selectEnv
        Assert-CloudfieldEqual 0 $result.ExitCode ("unsigned release failed: " + $result.Output)
        Assert-CloudfieldEqual 'cli v0.6.0' ([IO.File]::ReadAllText($selectCli)) 'unsigned release installed the wrong CLI'
        Assert-CloudfieldTest ($result.Stdout.Contains('verified cloudfield-windows-amd64.exe SHA-256 against checksums.txt only: v0.6.0 predates release signing and has no cloudfield-release.json')) ("unsigned release did not report checksum-only verification: " + $result.Output)
        Assert-CloudfieldTest (-not ([IO.File]::ReadAllLines($requestLog) -contains 'api')) 'unsigned release consulted the API'
    }

    $unbranded = Join-Path $releaseRoot 'v0.8.0'
    New-Item -ItemType Directory -Path $unbranded -Force | Out-Null
    [IO.File]::WriteAllText((Join-Path $unbranded 'checksums.txt'), ('0' * 64) + '  unrelated.exe')

    # Every failure below leaves the existing CLI in place.
    $failureCases = @(
        @{ Args = @('-Version', 'v0.8.0'); Message = 'v0.8.0 has no published cloudfield-release.json'; Only = 'v0.8.0/' },
        @{ Args = @('-Version', 'v0.7.0-alpha.12'); Message = 'v0.7.0-alpha.12 has no published checksums.txt; it may still be building or may have failed - not installing a different version'; Only = 'v0.7.0-alpha.12/' },
        @{ Args = @('-Version', 'v0.7.0-alpha.10'); Message = 'v0.7.0-alpha.10 has no published cloudfield-windows-amd64.exe; it may still be building or may have failed - not installing a different version'; Only = 'v0.7.0-alpha.10/' },
        @{ Args = @('-Version', 'v0.7.0-alpha.8'); Message = 'v0.7.0-alpha.8 has no published cloudfield-release.json.sig; it may still be building or may have failed - not installing a different version'; Only = 'v0.7.0-alpha.8/' },
        @{ Args = @('-Version', 'v0.7.0-alpha.17'); Message = 'v0.7.0-alpha.17 has no published cloudfield-release.json; it may still be building or may have failed - not installing a different version'; Only = 'v0.7.0-alpha.17/' },
        @{ Args = @('-Version', 'v0.7.0-alpha.18'); Message = 'v0.7.0-alpha.18 has no published cloudfield-release.json; it may still be building or may have failed - not installing a different version'; Only = 'v0.7.0-alpha.18/' },
        @{ Args = @(); Latest = 'v0.7.0-alpha.15'; Message = 'checksum mismatch for cloudfield-windows-amd64.exe of v0.7.0-alpha.15'; NoApi = $true },
        @{ Args = @(); Latest = 'v0.7.0-alpha.16'; Message = "cloudfield-release.json of v0.7.0-alpha.16 names version 'v0.7.0-alpha.9'"; NoApi = $true }
    )
    foreach ($case in $failureCases) {
        [IO.File]::WriteAllText($selectCli, 'old select CLI')
        if ($case.ContainsKey('Latest')) {
            [IO.File]::WriteAllText((Join-Path $releaseRoot 'latest.txt'), $case.Latest)
        }
        [IO.File]::WriteAllText($requestLog, '')
        $result = Invoke-CloudfieldPowerShellFile $installer ($case.Args + @('-Role', 'none', '-BinDir', $selectBin)) $selectEnv
        Assert-CloudfieldTest ($result.ExitCode -ne 0) ("expected failure succeeded: " + $case.Message)
        Assert-CloudfieldTest ($result.Stderr.Contains($case.Message)) ("expected [{0}] in: {1}" -f $case.Message, $result.Output)
        Assert-CloudfieldEqual 'old select CLI' ([IO.File]::ReadAllText($selectCli)) ("failure replaced the CLI: " + $case.Message)
        $requests = @([IO.File]::ReadAllLines($requestLog))
        if ($case.ContainsKey('Only')) {
            Assert-CloudfieldTest (@($requests | Where-Object { -not $_.StartsWith($case.Only) }).Count -eq 0) ("pinned failure fell back: " + ($requests -join ', '))
        }
        if ($case.ContainsKey('NoApi')) {
            Assert-CloudfieldTest (-not ($requests -contains 'api')) ("integrity failure fell back: " + ($requests -join ', '))
        }
    }

    [IO.File]::WriteAllText($selectCli, 'old select CLI')
    [IO.File]::WriteAllText((Join-Path $releaseRoot 'latest.txt'), 'v0.7.0-alpha.12')
    Write-CloudfieldApi $releaseRoot -Tags @('v0.7.0-alpha.12', 'v0.7.0-alpha.11')
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Role', 'none', '-BinDir', $selectBin) $selectEnv
    Assert-CloudfieldTest ($result.ExitCode -ne 0) 'an all-incomplete release list succeeded'
    Assert-CloudfieldTest ($result.Stderr.Contains('no complete release for windows/amd64 among the newest 2 releases of cloudfield-ai/cloudfield; pass -Version <tag>')) ("no-candidate failure was not explained: " + $result.Output)
    Assert-CloudfieldTest ($result.Stdout.Contains('v0.7.0-alpha.12 is not fully published yet (no checksums.txt)')) ("no-candidate failure did not name the probed release: " + $result.Output)
    Assert-CloudfieldEqual 'old select CLI' ([IO.File]::ReadAllText($selectCli)) 'no-candidate failure replaced the CLI'

    [IO.File]::WriteAllText((Join-Path $releaseRoot 'latest.txt'), 'v0.8.0')
    Write-CloudfieldApi $releaseRoot -Tags @('v0.8.0', 'v0.7.0-alpha.14', 'v0.7.0-alpha.13') -Drafts @('v0.7.0-alpha.13') -Prereleases @('v0.7.0-alpha.14')
    [IO.File]::WriteAllText($requestLog, '')
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Role', 'none', '-BinDir', $selectBin) $selectEnv
    Assert-CloudfieldTest ($result.ExitCode -ne 0) 'an install without a Cloudfield stable release succeeded'
    Assert-CloudfieldEqual 'cloudfield install: error: The first Cloudfield stable release is being published. Try again shortly.' ($result.Stderr.Trim()) 'first stable release error'
    Assert-CloudfieldTest (@([IO.File]::ReadAllLines($requestLog) | Where-Object { $_.StartsWith('v0.7.') }).Count -eq 0) 'probed a draft or prerelease'
    Assert-CloudfieldEqual 'old select CLI' ([IO.File]::ReadAllText($selectCli)) 'missing first stable release replaced the CLI'

    Write-CloudfieldApi $releaseRoot -Status 403 -RateLimitRemaining '0'
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Role', 'none', '-BinDir', $selectBin) $selectEnv
    Assert-CloudfieldTest ($result.ExitCode -ne 0) 'a rate-limited API succeeded'
    Assert-CloudfieldTest ($result.Stderr.Contains('GitHub API rate limit exceeded (HTTP 403, X-RateLimit-Remaining 0); pass -Version <tag> to install a specific release')) ("rate limit was not reported: " + $result.Output)
    Assert-CloudfieldEqual 'old select CLI' ([IO.File]::ReadAllText($selectCli)) 'rate-limit failure replaced the CLI'

    $closed = New-Object System.Net.Sockets.TcpListener -ArgumentList @([Net.IPAddress]::Loopback, 0)
    $closed.Start()
    $closedUrl = 'http://127.0.0.1:{0}/latest' -f ([Net.IPEndPoint]$closed.LocalEndpoint).Port
    $closed.Stop()
    $unreachableEnv = $selectEnv.Clone()
    $unreachableEnv.CLOUDFIELD_LATEST_URL = $closedUrl
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Role', 'none', '-BinDir', $selectBin) $unreachableEnv
    Assert-CloudfieldTest ($result.ExitCode -ne 0) 'an unreachable GitHub succeeded'
    Assert-CloudfieldTest ($result.Stderr.Contains('cannot resolve the latest release from ' + $closedUrl + ': ')) ("unreachable host did not name the URL: " + $result.Output)
    Assert-CloudfieldTest (-not $result.Output.Contains('no complete release')) ("unreachable host was reported as no release: " + $result.Output)
    Assert-CloudfieldEqual 'old select CLI' ([IO.File]::ReadAllText($selectCli)) 'unreachable host replaced the CLI'

    # Any other API error shows the body's message, not just the status line.
    [IO.File]::WriteAllText((Join-Path $releaseRoot 'latest.txt'), 'v0.7.0-alpha.12')
    Write-CloudfieldApi $releaseRoot -Status 500 -Message 'Server Error: try again'
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Role', 'none', '-BinDir', $selectBin) $selectEnv
    Assert-CloudfieldTest ($result.ExitCode -ne 0) 'a failing API succeeded'
    Assert-CloudfieldTest ($result.Stderr.Contains('returned HTTP 500: ') -and $result.Stderr.Contains('Server Error: try again')) ("API error body was not shown: " + $result.Output)

    # The fallback only takes a signed release older than latest: an
    # unsigned one (v0.6.0) is never chosen in its place.
    [IO.File]::WriteAllText((Join-Path $releaseRoot 'latest.txt'), 'v0.7.0-alpha.8')
    Write-CloudfieldApi $releaseRoot -Tags @('v0.7.0-alpha.8', 'v0.6.0')
    [IO.File]::WriteAllText($requestLog, '')
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Role', 'none', '-BinDir', $selectBin) $selectEnv
    Assert-CloudfieldTest ($result.ExitCode -ne 0) 'fallback installed an unsigned release'
    Assert-CloudfieldTest ($result.Stderr.Contains('no complete release for windows/amd64')) ("unsigned fallback was not refused: " + $result.Output)
    Assert-CloudfieldTest (@([IO.File]::ReadAllLines($requestLog) | Where-Object { $_.StartsWith('v0.6.0/') }).Count -eq 0) 'fallback probed an unsigned release'
    Assert-CloudfieldEqual 'old select CLI' ([IO.File]::ReadAllText($selectCli)) 'unsigned fallback replaced the CLI'

    # A candidate too old for desktop setup is skipped, not fatal.
    Write-CloudfieldRelease $releaseRoot 'v0.5.0' 'cli v0.5.0' 'arm v0.5.0'
    [IO.File]::WriteAllText((Join-Path $releaseRoot 'latest.txt'), 'v0.7.0-alpha.12')
    Write-CloudfieldApi $releaseRoot -Tags @('v0.7.0-alpha.12', 'v0.5.0')
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Role', 'client', '-BinDir', $selectBin) $selectEnv
    Assert-CloudfieldTest ($result.ExitCode -ne 0) 'a too-old fallback succeeded'
    Assert-CloudfieldTest ($result.Stderr.Contains('no complete release for windows/amd64')) ("too-old fallback was not skipped: " + $result.Output)
    Assert-CloudfieldTest (-not $result.Output.Contains('too old')) ("too-old fallback threw instead of skipping: " + $result.Output)

    # curl.exe ignores .curlrc: with one naming a dead proxy and the server
    # dropping every client but curl, the install still succeeds.
    $curlHome = Join-Path $root 'curl-home'
    New-Item -ItemType Directory -Path $curlHome -Force | Out-Null
    foreach ($name in @('.curlrc', '_curlrc')) {
        [IO.File]::WriteAllText((Join-Path $curlHome $name), "proxy = `"http://127.0.0.1:1`"`n")
    }
    $curlrcEnv = $selectEnv.Clone()
    $curlrcEnv.CURL_HOME = $curlHome
    $agentFile = Join-Path $releaseRoot 'only-agent.txt'
    [IO.File]::WriteAllText((Join-Path $releaseRoot 'latest.txt'), 'v0.7.0-alpha.9')
    [IO.File]::WriteAllText($agentFile, 'curl/')
    [IO.File]::WriteAllText($selectCli, 'old select CLI')
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Role', 'none', '-BinDir', $selectBin) $curlrcEnv
    Assert-CloudfieldEqual 0 $result.ExitCode ("curl.exe read a .curlrc: " + $result.Output)
    Assert-CloudfieldEqual 'cli v0.7.0-alpha.9' ([IO.File]::ReadAllText($selectCli)) 'curl.exe install with a .curlrc installed the wrong CLI'

    # When curl.exe gets no HTTP answer (here the server drops it),
    # Invoke-WebRequest resolves and downloads the release instead.
    [IO.File]::WriteAllText($agentFile, 'Mozilla/')
    [IO.File]::WriteAllText($selectCli, 'old select CLI')
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Role', 'none', '-BinDir', $selectBin) $selectEnv
    Remove-Item -LiteralPath $agentFile -Force
    Assert-CloudfieldEqual 0 $result.ExitCode ("Invoke-WebRequest fallback failed: " + $result.Output)
    Assert-CloudfieldEqual 'cli v0.7.0-alpha.9' ([IO.File]::ReadAllText($selectCli)) 'Invoke-WebRequest fallback installed the wrong CLI'
    [IO.File]::WriteAllText($selectCli, 'old select CLI')

    # Only https, except the loopback fixture server, is accepted.
    $insecureEnv = $selectEnv.Clone()
    $insecureEnv.CLOUDFIELD_BASE_URL = 'http://example.invalid/releases/download'
    [IO.File]::WriteAllText($requestLog, '')
    $result = Invoke-CloudfieldPowerShellFile $installer @('-Version', 'v0.7.0-alpha.9', '-Role', 'none', '-BinDir', $selectBin) $insecureEnv
    Assert-CloudfieldTest ($result.ExitCode -ne 0) 'an http mirror was accepted'
    Assert-CloudfieldTest ($result.Stderr.Contains('refusing http://example.invalid/releases/download: releases are downloaded over https only')) ("http mirror was not refused: " + $result.Output)
    Assert-CloudfieldEqual 'old select CLI' ([IO.File]::ReadAllText($selectCli)) 'http mirror replaced the CLI'
    Write-Output 'install-test: ok'
}
finally {
    Stop-CloudfieldFixtureServer $server $stopPath
    try {
        if ($hadUserPath) {
            $userEnvironment.SetValue('Path', $originalUserPath, $originalUserPathKind)
        }
        else {
            $userEnvironment.DeleteValue('Path', $false)
        }
    }
    finally {
        $userEnvironment.Dispose()
    }
    if (Test-Path -LiteralPath $root) {
        Remove-Item -LiteralPath $root -Recurse -Force -ErrorAction SilentlyContinue
    }
}
