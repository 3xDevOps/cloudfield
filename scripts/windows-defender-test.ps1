<#
.SYNOPSIS
  Runs the standalone regression suite for scripts/windows-defender.ps1.

.DESCRIPTION
  This suite has no Pester or external test-framework dependency. It runs the
  real script in this process with every Defender, service, clock and sleep
  command it calls replaced by a function, so it needs no Defender and runs on
  any PowerShell 5.1 or 7, on Windows or elsewhere:
    powershell -NoProfile -File scripts/windows-defender-test.ps1
    pwsh -NoProfile -File scripts/windows-defender-test.ps1
#>
[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
$target = Join-Path $PSScriptRoot 'windows-defender.ps1'
$temp = Join-Path ([IO.Path]::GetTempPath()) ('windows-defender-test-' + [guid]::NewGuid().ToString('N'))
$exclusion = "$env:SystemDrive\Users\*\AppData\Local\Temp\provjobd.exe*"
$fake = @{}
$saved = @{}
foreach ($name in @('GITHUB_ACTIONS', 'RUNNER_ENVIRONMENT', 'RUNNER_TEMP', 'GITHUB_STEP_SUMMARY', 'GITHUB_RUN_ID', 'GITHUB_RUN_ATTEMPT')) {
    $saved[$name] = [Environment]::GetEnvironmentVariable($name)
}

function Assert-DefenderTest([bool]$Condition, [string]$Message) {
    if (-not $Condition) { throw "windows-defender-test: $Message" }
}

function Get-Service {
    [pscustomobject]@{ Status = 'Running'; StartType = $fake.startType }
}
function Start-Service { $fake.started++ }
function Start-Sleep { }
function Get-Date {
    $fake.clock = $fake.clock.AddSeconds(10)
    $fake.clock
}
function Get-MpComputerStatus {
    $fake.statusCalls++
    $up = & $fake.running ((Get-PSCallStack)[1].FunctionName)
    [pscustomobject]@{
        AMServiceEnabled = $up
        AntivirusEnabled = $up
        RealTimeProtectionEnabled = $up
        AntivirusSignatureVersion = if ($up) { '1.0.0.0' } else { $null }
        AntivirusSignatureLastUpdated = $null
        AMEngineVersion = '1.1.0.0'
        AMProductVersion = '4.18.0.0'
        AMServiceVersion = '4.18.0.0'
    }
}
function Get-MpPreference {
    $fake.preferenceCalls++
    $preferences = [ordered]@{
        MAPSReporting = 2
        SubmitSamplesConsent = 1
        ExclusionPath = $fake.exclusions
        ExclusionProcess = $null
        ExclusionExtension = $null
    }
    foreach ($flag in @('DisableRealtimeMonitoring', 'DisableIOAVProtection', 'DisableBehaviorMonitoring',
            'DisableScriptScanning', 'DisableArchiveScanning', 'DisableBlockAtFirstSeen')) {
        $preferences[$flag] = $flag -eq $fake.disabledFlag
    }
    [pscustomobject]$preferences
}
function Add-MpPreference { }
function Remove-MpPreference { }
function Set-MpPreference { }
function Get-MpThreatDetection { }

function Invoke-DefenderCase([string]$Mode, [scriptblock]$Running, [string]$StartType = 'Automatic', [string]$DisabledFlag, [string[]]$Exclusions = @($exclusion)) {
    $fake.running = $Running
    $fake.startType = $StartType
    $fake.disabledFlag = $DisabledFlag
    $fake.exclusions = $Exclusions
    $fake.clock = [datetime]'2026-01-01T00:00:00'
    $fake.statusCalls = 0
    $fake.preferenceCalls = 0
    $fake.started = 0
    Remove-Item -LiteralPath (Join-Path $temp 'aether-defender-state.json') -ErrorAction SilentlyContinue
    try {
        & $target -Mode $Mode *> $null
        return $null
    } catch {
        return "$_"
    }
}

$alwaysUp = { $true }
$downOnceInAssert = {
    param($caller)
    if ($caller -ne 'Assert-Protection' -or $fake.wentDown) { return $true }
    $fake.wentDown = $true
    $false
}
$downInAssert = { param($caller) $caller -ne 'Assert-Protection' }
$state = Join-Path $temp 'aether-defender-state.json'

try {
    $null = New-Item -ItemType Directory -Path $temp
    $env:GITHUB_ACTIONS = 'true'
    $env:RUNNER_ENVIRONMENT = 'github-hosted'
    $env:RUNNER_TEMP = $temp
    $env:GITHUB_STEP_SUMMARY = Join-Path $temp 'summary.md'
    $env:GITHUB_RUN_ID = '1'
    $env:GITHUB_RUN_ATTEMPT = '1'
    # Prepare waits for this background update instead of running MpCmdRun.
    Set-Content -LiteralPath (Join-Path $temp 'aether-defender-update.pid') -Value "$([int]::MaxValue) 0"
    Set-Content -LiteralPath (Join-Path $temp 'aether-defender-update.ok') -Value '1'
    Set-Content -LiteralPath (Join-Path $temp 'aether-defender-update.log') -Value ''

    foreach ($mode in @('Prepare', 'Verify')) {
        $fake.wentDown = $false
        $failure = Invoke-DefenderCase $mode $downOnceInAssert
        Assert-DefenderTest ($null -eq $failure) "${mode}: protection that reads off once after Defender answered is waited out, got: $failure"
        Assert-DefenderTest ($fake.wentDown) "${mode}: the protection check read the off state"
        Assert-DefenderTest ((Test-Path -LiteralPath $state) -eq ($mode -eq 'Prepare')) "${mode}: only Prepare writes the detection baseline"
        Write-Host "ok: $mode waits out protection that reads off after Defender answered"

        $failure = Invoke-DefenderCase $mode $downInAssert
        Assert-DefenderTest ("$failure" -like '*must actually be running. WinDefend: Running') "${mode}: protection that stays off fails at the deadline naming WinDefend's status, got: $failure"
        Assert-DefenderTest ($fake.clock -gt [datetime]'2026-01-01T00:05:00') "${mode}: protection that stays off is retried until the deadline"
        Assert-DefenderTest (-not (Test-Path -LiteralPath $state)) "${mode}: a failed check writes no baseline"
        Write-Host "ok: $mode fails at the deadline when protection stays off"

        $failure = Invoke-DefenderCase $mode $alwaysUp -DisabledFlag 'DisableRealtimeMonitoring'
        Assert-DefenderTest ("$failure" -like '*Defender protection is not enabled: DisableRealtimeMonitoring=True') "${mode}: a disabled scanning flag fails, got: $failure"
        Assert-DefenderTest ($fake.preferenceCalls -eq $(if ($mode -eq 'Prepare') { 2 } else { 1 })) "${mode}: a disabled scanning flag fails without a retry ($($fake.preferenceCalls) preference reads)"
        Write-Host "ok: $mode fails at once on a disabled scanning flag"

        $failure = Invoke-DefenderCase $mode $alwaysUp -StartType 'Disabled'
        Assert-DefenderTest ("$failure" -like '*The WinDefend service is disabled on this runner image.') "${mode}: a disabled WinDefend service fails, got: $failure"
        Assert-DefenderTest ($fake.statusCalls -eq 0 -and $fake.started -eq 0) "${mode}: a disabled WinDefend service is neither queried nor started"
        Write-Host "ok: $mode fails at once on a disabled WinDefend service"

        $failure = Invoke-DefenderCase $mode $alwaysUp -Exclusions @($exclusion, 'C:\extra')
        Assert-DefenderTest ("$failure" -like "*Defender's exclusions are not exactly *") "${mode}: an extra exclusion fails, got: $failure"
        Assert-DefenderTest ($fake.preferenceCalls -eq $(if ($mode -eq 'Prepare') { 2 } else { 1 })) "${mode}: an extra exclusion fails without a retry ($($fake.preferenceCalls) preference reads)"
        Write-Host "ok: $mode fails at once on an extra exclusion"
    }
} finally {
    foreach ($name in $saved.Keys) {
        [Environment]::SetEnvironmentVariable($name, $saved[$name])
    }
    Remove-Item -LiteralPath $temp -Recurse -Force -ErrorAction SilentlyContinue
}
Write-Host 'windows-defender-test: all cases passed'
