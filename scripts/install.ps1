<#
.SYNOPSIS
  Installs the Cloudfield Windows client and, by default, its desktop app.

.DESCRIPTION
  PowerShell 5.1 and PowerShell 7 are supported.  There is no elevation,
  execution-policy change, or Defender setting.  Downloads use the Windows
  curl.exe when present, otherwise Invoke-WebRequest; they are written to a
  temporary directory, checked against checksums.txt and cloudfield-release.json,
  then copied beside and atomically swapped into the installed CLI path.  The
  desktop app is installed by the new CLI's `gui build`, whose output is shown
  as it runs, and opened from its Start Menu shortcut when the installer runs
  in a console that is not elevated or redirected.

.EXAMPLE
  powershell -ExecutionPolicy ByPass -c "irm https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.ps1 | iex"

.EXAMPLE
  powershell -NoProfile -File .\scripts\install.ps1

.EXAMPLE
  pwsh -NoProfile -File .\scripts\install.ps1 -Version v0.4.0-alpha.6 -Role none

.PARAMETER Version
  Release tag.  CLOUDFIELD_VERSION is used when omitted; otherwise the newest
  complete GitHub release is installed.  A pinned tag is installed exactly or
  not at all.

.PARAMETER BinDir
  CLI installation directory.  CLOUDFIELD_BIN_DIR is used when omitted;
  otherwise %LOCALAPPDATA%\Programs\Cloudfield is used.

.PARAMETER Role
  client (the default) installs the CLI and the desktop app.  none installs
  only the CLI.  CLOUDFIELD_ROLE supplies the default.

.NOTES
  CLOUDFIELD_REPO is the GitHub repository to install from, for a fork
  (default 3xDevOps/cloudfield).  CLOUDFIELD_BASE_URL is an HTTPS mirror of
  the release assets (default https://github.com/<repo>/releases/download).
#>
[CmdletBinding()]
param(
    [string] $Version,
    [string] $BinDir,
    [string] $Role
)

$script:CloudfieldColor = [string]::IsNullOrEmpty($env:NO_COLOR) -and -not [Console]::IsOutputRedirected

function Write-CloudfieldStep {
    param([Parameter(Mandatory = $true)][string] $Message)
    $script:CloudfieldStep++
    Write-Host ("[{0}/{1}] {2}" -f $script:CloudfieldStep, $script:CloudfieldSteps, $Message)
}

function Write-CloudfieldDetail {
    param([Parameter(Mandatory = $true)][AllowEmptyString()][string] $Message)
    Write-Host ('      ' + $Message)
}

function Write-CloudfieldStatus {
    param(
        [Parameter(Mandatory = $true)][string] $Word,
        [Parameter(Mandatory = $true)][ConsoleColor] $Color,
        [Parameter(Mandatory = $true)][AllowEmptyString()][string] $Message
    )
    if ($script:CloudfieldColor) {
        Write-Host $Word -ForegroundColor $Color -NoNewline
    }
    else {
        Write-Host $Word -NoNewline
    }
    Write-Host (' ' + $Message)
}

function Write-CloudfieldNextStep {
    param(
        [Parameter(Mandatory = $true)][AllowEmptyString()][string] $Number,
        [Parameter(Mandatory = $true)][string] $Command,
        [Parameter(Mandatory = $true)][string] $Note
    )
    Write-Host ('  {0,-3}' -f $Number) -NoNewline
    if ($script:CloudfieldColor) {
        Write-Host ('{0,-34}' -f $Command) -ForegroundColor DarkYellow -NoNewline
        Write-Host (' # ' + $Note) -ForegroundColor DarkGray
    }
    else {
        Write-Host ('{0,-34} # {1}' -f $Command, $Note)
    }
}

function Format-CloudfieldSize {
    param([Parameter(Mandatory = $true)][int64] $Bytes)
    if ($Bytes -ge 1MB) { return ('{0:0.0} MB' -f ($Bytes / 1MB)) }
    if ($Bytes -ge 1KB) { return ('{0:0.0} KB' -f ($Bytes / 1KB)) }
    return ('{0} B' -f $Bytes)
}

function Format-CloudfieldSeconds {
    param([Parameter(Mandatory = $true)][System.Diagnostics.Stopwatch] $Watch)
    return ('{0:0.0}s' -f $Watch.Elapsed.TotalSeconds)
}

function Get-CloudfieldAbsolutePath {
    param([Parameter(Mandatory = $true)][string] $Path)
    try {
        $provider = $null
        $drive = $null
        $resolved = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Path, [ref]$provider, [ref]$drive)
        if ($provider.Name -ne 'FileSystem') {
            throw 'installation paths must use the filesystem provider'
        }
        return [System.IO.Path]::GetFullPath($resolved)
    }
    catch {
        throw ("invalid path '{0}': {1}" -f $Path, $_.Exception.Message)
    }
}

function Remove-CloudfieldTrailingSeparators {
    param([Parameter(Mandatory = $true)][AllowEmptyString()][string] $Path)
    $value = $Path
    while ($value.Length -gt 3 -and ($value.EndsWith('\') -or $value.EndsWith('/'))) {
        $value = $value.Substring(0, $value.Length - 1)
    }
    return $value
}

function Get-CloudfieldPathComparisonValue {
    param([AllowEmptyString()][string] $Entry)
    if ($null -eq $Entry) {
        return ''
    }
    $value = $Entry.Trim()
    if ($value.Length -ge 2 -and $value.StartsWith('"') -and $value.EndsWith('"')) {
        $value = $value.Substring(1, $value.Length - 2)
    }
    $value = $value.Replace('/', '\')
    $value = Remove-CloudfieldTrailingSeparators $value
    return $value
}

function Test-CloudfieldPathEntryEquals {
    param(
        [AllowEmptyString()][string] $Entry,
        [Parameter(Mandatory = $true)][string] $Directory
    )
    $wanted = Get-CloudfieldPathComparisonValue $Directory
    $candidate = Get-CloudfieldPathComparisonValue $Entry
    if ([System.StringComparer]::OrdinalIgnoreCase.Equals($candidate, $wanted)) {
        return $true
    }
    # Keep the original PATH text untouched, but recognize an expandable user
    # entry such as %LOCALAPPDATA%\Programs\Cloudfield as the install directory.
    if ($candidate -ne '') {
        try {
            $expanded = [Environment]::ExpandEnvironmentVariables($candidate)
            $expanded = Get-CloudfieldPathComparisonValue $expanded
            return [System.StringComparer]::OrdinalIgnoreCase.Equals($expanded, $wanted)
        }
        catch {
            return $false
        }
    }
    return $false
}

function Test-CloudfieldPathWithin {
    param(
        [Parameter(Mandatory = $true)][string] $Child,
        [Parameter(Mandatory = $true)][string] $Parent
    )
    $childValue = Remove-CloudfieldTrailingSeparators (Get-CloudfieldAbsolutePath $Child)
    $parentValue = Remove-CloudfieldTrailingSeparators (Get-CloudfieldAbsolutePath $Parent)
    if ([System.StringComparer]::OrdinalIgnoreCase.Equals($childValue, $parentValue)) {
        return $true
    }
    return $childValue.StartsWith($parentValue + '\', [System.StringComparison]::OrdinalIgnoreCase) -or
        $childValue.StartsWith($parentValue + '/', [System.StringComparison]::OrdinalIgnoreCase)
}

function Get-CloudfieldNativeArchitecture {
    # On 32-bit PowerShell under WOW64, PROCESSOR_ARCHITEW6432 is the native
    # architecture while PROCESSOR_ARCHITECTURE describes the host process.
    $candidates = @(
        [Environment]::GetEnvironmentVariable('PROCESSOR_ARCHITEW6432', 'Process'),
        [Environment]::GetEnvironmentVariable('PROCESSOR_ARCHITECTURE', 'Process')
    )
    foreach ($candidate in $candidates) {
        if ([string]::IsNullOrWhiteSpace($candidate)) {
            continue
        }
        switch ($candidate.Trim().ToUpperInvariant()) {
            'AMD64' { return 'amd64' }
            'X86_64' { return 'amd64' }
            'ARM64' { return 'arm64' }
            'AARCH64' { return 'arm64' }
            default { throw ("unsupported Windows architecture '{0}' (supported: amd64, arm64)" -f $candidate) }
        }
    }
    # RuntimeInformation is a native OS probe on modern .NET and is present
    # in both Windows PowerShell's framework and PowerShell 7's .NET runtime.
    try {
        $runtimeArchitecture = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
        switch ($runtimeArchitecture.ToUpperInvariant()) {
            'X64' { return 'amd64' }
            'ARM64' { return 'arm64' }
        }
    }
    catch {
        # The environment probe above is available on supported Windows hosts;
        # retain a useful unsupported-architecture error if it is not.
    }
    $reported = ($candidates | Where-Object { -not [string]::IsNullOrWhiteSpace($_) } | Select-Object -First 1)
    if ([string]::IsNullOrWhiteSpace($reported)) {
        $reported = 'unknown'
    }
    throw ("unsupported Windows architecture '{0}' (supported: amd64, arm64)" -f $reported)
}

function Get-CloudfieldSemVer {
    param([Parameter(Mandatory = $true)][string] $Tag)
    $pattern = '^(?:v)?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$'
    if ($Tag -notmatch $pattern) {
        return $null
    }
    $major = $Matches[1]
    $minor = $Matches[2]
    $patch = $Matches[3]
    $pre = $Matches[4]
    $preParts = @()
    if ($null -ne $pre -and $pre -ne '') {
        $preParts = $pre -split '\.'
        foreach ($part in $preParts) {
            if ($part -match '^[0-9]+$' -and $part.Length -gt 1 -and $part.StartsWith('0')) {
                return $null
            }
        }
    }
    return [pscustomobject]@{
        Major = $major
        Minor = $minor
        Patch = $patch
        PreRelease = $preParts
        HasPreRelease = ($null -ne $pre -and $pre -ne '')
    }
}

function Compare-CloudfieldNumericStrings {
    param([Parameter(Mandatory = $true)][string] $Left, [Parameter(Mandatory = $true)][string] $Right)
    if ($Left.Length -ne $Right.Length) {
        if ($Left.Length -lt $Right.Length) { return -1 }
        return 1
    }
    return [System.String]::CompareOrdinal($Left, $Right)
}

function Compare-CloudfieldSemVer {
    param([Parameter(Mandatory = $true)] $Left, [Parameter(Mandatory = $true)] $Right)
    foreach ($property in @('Major', 'Minor', 'Patch')) {
        $comparison = Compare-CloudfieldNumericStrings $Left.$property $Right.$property
        if ($comparison -ne 0) { return $comparison }
    }
    if (-not $Left.HasPreRelease -and -not $Right.HasPreRelease) { return 0 }
    if (-not $Left.HasPreRelease) { return 1 }
    if (-not $Right.HasPreRelease) { return -1 }
    $count = [Math]::Min($Left.PreRelease.Count, $Right.PreRelease.Count)
    for ($i = 0; $i -lt $count; $i++) {
        $leftPart = [string]$Left.PreRelease[$i]
        $rightPart = [string]$Right.PreRelease[$i]
        $leftNumeric = $leftPart -match '^[0-9]+$'
        $rightNumeric = $rightPart -match '^[0-9]+$'
        if ($leftNumeric -and $rightNumeric) {
            $comparison = Compare-CloudfieldNumericStrings $leftPart $rightPart
        }
        elseif ($leftNumeric -and -not $rightNumeric) {
            $comparison = -1
        }
        elseif (-not $leftNumeric -and $rightNumeric) {
            $comparison = 1
        }
        else {
            $comparison = [System.String]::CompareOrdinal($leftPart, $rightPart)
        }
        if ($comparison -ne 0) { return $comparison }
    }
    if ($Left.PreRelease.Count -lt $Right.PreRelease.Count) { return -1 }
    if ($Left.PreRelease.Count -gt $Right.PreRelease.Count) { return 1 }
    return 0
}

function Assert-CloudfieldTag {
    param([Parameter(Mandatory = $true)][string] $Tag, [Parameter(Mandatory = $true)][string] $Role)
    if ($Role -ne 'client') {
        return
    }
    $minimum = Get-CloudfieldSemVer 'v0.5.1-alpha.4'
    $actual = Get-CloudfieldSemVer $Tag
    if ($null -eq $actual) {
        throw ("release tag '{0}' is not a semantic version; refusing desktop setup (pass -Role none to install the CLI without building)" -f $Tag)
    }
    if ((Compare-CloudfieldSemVer $actual $minimum) -lt 0) {
        throw ("release {0} is too old for supported Windows desktop setup; client installs require v0.5.1-alpha.4 or newer for the separate desktop layout, direct Node build, native shortcut, and recorded CLI binding (pass -Role none to install the CLI without building)" -f $Tag)
    }
}

function Invoke-CloudfieldCurl {
    param([Parameter(Mandatory = $true)][string] $Uri, [Parameter(Mandatory = $true)][string[]] $Arguments)
    # Never follow a redirect from https down to http; Assert-CloudfieldHttpsUri
    # admits http only for loopback.
    $protocols = if ($Uri.StartsWith('https:', [System.StringComparison]::OrdinalIgnoreCase)) { '=https' } else { '=http,https' }
    # -q must come first: it keeps curl from reading a .curlrc/_curlrc whose
    # insecure or proxy setting would undo the TLS checks on checksums.txt.
    $Arguments = @('-q', '--connect-timeout', '15', '--speed-limit', '1024', '--speed-time', '60', '--proto-redir', $protocols) + $Arguments + @($Uri)
    $oldEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $previousExit = Get-Variable LASTEXITCODE -Scope Global -ValueOnly -ErrorAction SilentlyContinue
    try {
        $output = @(& $script:CloudfieldCurl @Arguments 2>&1)
        $code = $LASTEXITCODE
    }
    finally {
        $ErrorActionPreference = $oldEap
        if ($null -ne $previousExit) {
            $global:LASTEXITCODE = $previousExit
        }
        else {
            Remove-Variable LASTEXITCODE -Scope Global -ErrorAction SilentlyContinue
        }
    }
    $stdout = @($output | Where-Object { $_ -isnot [System.Management.Automation.ErrorRecord] }) -join "`n"
    $stderr = @($output | Where-Object { $_ -is [System.Management.Automation.ErrorRecord] } | ForEach-Object { $_.Exception.Message }) -join ' '
    return [pscustomobject]@{ ExitCode = $code; Stdout = $stdout.Trim(); Stderr = $stderr.Trim() }
}

function Resolve-CloudfieldLatestVersion {
    param([Parameter(Mandatory = $true)][string] $Uri)
    try {
        $effective = $null
        # Follow the redirects one HEAD request at a time and stop at the
        # first tag URL: requesting GitHub's release page itself costs half
        # a second.
        $current = $Uri
        for ($hop = 0; $null -ne $script:CloudfieldCurl -and $hop -lt 20; $hop++) {
            $result = Invoke-CloudfieldCurl $current @('-fsSI', '--ssl-revoke-best-effort', '-o', 'NUL', '-w', '%{redirect_url}')
            if ($result.ExitCode -eq 22) {
                throw $result.Stderr
            }
            if ($result.ExitCode -ne 0) {
                $script:CloudfieldCurl = $null
                break
            }
            if ([string]::IsNullOrEmpty($result.Stdout)) {
                $effective = $current
                break
            }
            $current = $result.Stdout
            Assert-CloudfieldHttpsUri $current
            if (([Uri]$current).AbsolutePath -match '/tag/[^/]+/?$') {
                $effective = $current
                break
            }
        }
        if ([string]::IsNullOrWhiteSpace($effective)) {
            $ProgressPreference = 'SilentlyContinue'
            $response = Invoke-WebRequest -Uri $Uri -Method Head -UseBasicParsing -MaximumRedirection 20 -ErrorAction Stop
            $effective = if ($PSVersionTable.PSEdition -eq 'Desktop') {
                $response.BaseResponse.ResponseUri.AbsoluteUri
            } else {
                $response.BaseResponse.RequestMessage.RequestUri.AbsoluteUri
            }
        }
        if ([string]::IsNullOrWhiteSpace($effective)) {
            throw 'the response did not expose its final release URL'
        }
        Assert-CloudfieldHttpsUri $effective
        $tag = [System.Uri]$effective
        $segments = $tag.Segments
        if ($segments.Count -lt 1) { throw 'the response URL had no release tag' }
        $value = [Uri]::UnescapeDataString($segments[$segments.Count - 1].TrimEnd('/'))
        if ([string]::IsNullOrWhiteSpace($value) -or $value -eq 'latest') {
            throw 'the response did not redirect to a published tag'
        }
        return $value
    }
    catch {
        throw ("cannot resolve the latest release from {0}: {1}" -f $Uri, $_.Exception.Message)
    }
}

function Assert-CloudfieldHttpsUri {
    param([Parameter(Mandatory = $true)][string] $Uri)
    $parsed = $null
    if (-not [Uri]::TryCreate($Uri, [UriKind]::Absolute, [ref]$parsed)) {
        throw ("not an absolute URL: {0}" -f $Uri)
    }
    # Plain http is accepted only on loopback, where install-test.ps1 serves
    # its fixture releases.
    if ($parsed.Scheme -ne 'https' -and -not ($parsed.Scheme -eq 'http' -and $parsed.IsLoopback)) {
        throw ("refusing {0}: releases are downloaded over https only" -f $Uri)
    }
}

function Assert-CloudfieldReleaseTagForUri {
    param([Parameter(Mandatory = $true)][string] $Tag)
    if ([string]::IsNullOrWhiteSpace($Tag) -or $Tag -match '[\\/\?#]') {
        throw ("invalid release tag '{0}'" -f $Tag)
    }
}

function Get-CloudfieldChecksum {
    param(
        [Parameter(Mandatory = $true)][string] $ChecksumPath,
        [Parameter(Mandatory = $true)][string] $Asset
    )
    $checksumMatches = @()
    $lineNumber = 0
    foreach ($line in ([System.IO.File]::ReadAllLines($ChecksumPath))) {
        $lineNumber++
        if ([string]::IsNullOrWhiteSpace($line)) { continue }
        if ($line -notmatch '^\s*([0-9A-Fa-f]{64})\s+(\*?[^\s]+)\s*$') {
            throw ("malformed checksum entry on line {0} of checksums.txt" -f $lineNumber)
        }
        $filename = $Matches[2]
        if ($filename.StartsWith('*')) { $filename = $filename.Substring(1) }
        if ($filename -ceq $Asset) {
            $checksumMatches += $Matches[1].ToLowerInvariant()
        }
    }
    if ($checksumMatches.Count -eq 0) {
        return $null
    }
    if ($checksumMatches.Count -ne 1) {
        throw ("checksums.txt contains duplicate entries for {0}" -f $Asset)
    }
    return $checksumMatches[0]
}

function Test-CloudfieldSigningRequired {
    param([Parameter(Mandatory = $true)][string] $Tag)
    # Every release from v0.7.0-alpha.12 on is signed. Two missing manifest
    # files say nothing about age: a release being published, or one whose
    # manifest was deleted, looks the same. Only an older tag installs on
    # checksums.txt alone.
    $semver = Get-CloudfieldSemVer $Tag
    if ($null -eq $semver) { return $true }
    return (Compare-CloudfieldSemVer $semver (Get-CloudfieldSemVer 'v0.7.0-alpha.12')) -ge 0
}

function Get-CloudfieldHttpStatus {
    param([Parameter(Mandatory = $true)] $Exception)
    # Windows PowerShell raises WebException (HttpWebResponse) and PowerShell 7
    # raises HttpResponseException (HttpResponseMessage); both expose Response.
    if ($null -eq $Exception.Response) { return $null }
    return [int]$Exception.Response.StatusCode
}

function Test-CloudfieldRateLimited {
    param([Parameter(Mandatory = $true)] $Exception, $Status)
    if ($Status -ne 403 -and $Status -ne 429) { return $false }
    $headers = $Exception.Response.Headers
    if ($headers -is [System.Net.WebHeaderCollection]) {
        return $headers['X-RateLimit-Remaining'] -eq '0'
    }
    $values = $null
    if ($headers.TryGetValues('X-RateLimit-Remaining', [ref]$values)) {
        return @($values)[0] -eq '0'
    }
    return $false
}

function Format-CloudfieldRequestError {
    param([Parameter(Mandatory = $true)][string] $Uri, [Parameter(Mandatory = $true)] $ErrorRecord, $Status)
    if ($null -eq $Status) {
        return ("cannot reach {0}: {1}" -f $Uri, $ErrorRecord.Exception.Message)
    }
    $message = $ErrorRecord.Exception.Message
    if ($null -ne $ErrorRecord.ErrorDetails -and -not [string]::IsNullOrWhiteSpace($ErrorRecord.ErrorDetails.Message)) {
        $message = $ErrorRecord.ErrorDetails.Message
    }
    return ("{0} returned HTTP {1}: {2}" -f $Uri, $Status, $message)
}

function Receive-CloudfieldWebFile {
    param([Parameter(Mandatory = $true)][string] $Uri, [Parameter(Mandatory = $true)][string] $Path)
    # Windows PowerShell's progress bar slows Invoke-WebRequest by an order
    # of magnitude; this local preference ends with the function.
    $ProgressPreference = 'SilentlyContinue'
    for ($attempt = 1; ; $attempt++) {
        try {
            $response = Invoke-WebRequest -Uri $Uri -UseBasicParsing -MaximumRedirection 20 -OutFile $Path -PassThru -ErrorAction Stop
        }
        catch {
            $status = Get-CloudfieldHttpStatus $_.Exception
            if ($status -eq 404) { return $false }
            $retryable = $null -eq $status -or $status -eq 408 -or $status -ge 500 -or
                ($status -eq 429 -and -not (Test-CloudfieldRateLimited $_.Exception $status))
            if (-not $retryable -or $attempt -ge 3) {
                throw (Format-CloudfieldRequestError $Uri $_ $status)
            }
            Start-Sleep -Seconds 2
            continue
        }
        # Windows PowerShell follows a redirect from https to http; refuse
        # what such a redirect delivered.
        $final = if ($PSVersionTable.PSEdition -eq 'Desktop') {
            $response.BaseResponse.ResponseUri.AbsoluteUri
        } else {
            $response.BaseResponse.RequestMessage.RequestUri.AbsoluteUri
        }
        try {
            Assert-CloudfieldHttpsUri $final
        }
        catch {
            Remove-Item -LiteralPath $Path -Force -ErrorAction SilentlyContinue
            throw ("{0} redirected to {1}: {2}" -f $Uri, $final, $_.Exception.Message)
        }
        return $true
    }
}

function Receive-CloudfieldFileOnce {
    param([Parameter(Mandatory = $true)][string] $Uri, [Parameter(Mandatory = $true)][string] $Path)
    if ($null -eq $script:CloudfieldCurl) {
        return Receive-CloudfieldWebFile $Uri $Path
    }
    $result = Invoke-CloudfieldCurl $Uri @('-fsSL', '--retry', '3', '--ssl-revoke-best-effort', '-o', $Path, '-w', '%{http_code}')
    if ($result.ExitCode -eq 0) { return $true }
    if ($result.ExitCode -eq 22) {
        if ($result.Stdout -eq '404') { return $false }
        throw ("{0} returned HTTP {1}: {2}" -f $Uri, $result.Stdout, $result.Stderr)
    }
    # No HTTP answer: a system proxy curl.exe does not read, or a curl.exe
    # older than --ssl-revoke-best-effort. Invoke-WebRequest handles both.
    $curlError = 'curl.exe exited {0}: {1}' -f $result.ExitCode, $result.Stderr
    $script:CloudfieldCurl = $null
    try {
        return Receive-CloudfieldWebFile $Uri $Path
    }
    catch {
        throw ("{0} (before that, {1})" -f $_.Exception.Message, $curlError)
    }
}

function Receive-CloudfieldFile {
    param(
        [Parameter(Mandatory = $true)][string] $Uri,
        [Parameter(Mandatory = $true)][string] $Path,
        [int] $NotFoundAttempts = 1
    )
    $watch = [System.Diagnostics.Stopwatch]::StartNew()
    for ($attempt = 1; ; $attempt++) {
        if (Receive-CloudfieldFileOnce $Uri $Path) {
            $size = (Get-Item -LiteralPath $Path -ErrorAction Stop).Length
            Write-CloudfieldDetail ('{0,-34} {1,9}  {2}' -f [IO.Path]::GetFileName($Path), (Format-CloudfieldSize $size), (Format-CloudfieldSeconds $watch))
            return $true
        }
        Remove-Item -LiteralPath $Path -Force -ErrorAction SilentlyContinue
        if ($attempt -ge $NotFoundAttempts) { return $false }
        Start-Sleep -Seconds 2
    }
}

function Assert-CloudfieldManifest {
    param(
        [Parameter(Mandatory = $true)][string] $Path,
        [Parameter(Mandatory = $true)][string] $Tag,
        [Parameter(Mandatory = $true)][string] $Asset,
        [Parameter(Mandatory = $true)][string] $Expected,
        [Parameter(Mandatory = $true)][string] $BinaryPath
    )
    try {
        $manifest = [System.IO.File]::ReadAllText($Path) | ConvertFrom-Json -ErrorAction Stop
    }
    catch {
        throw ("cloudfield-release.json of {0} is not valid JSON: {1}" -f $Tag, $_.Exception.Message)
    }
    if ($manifest.schema -ne 1) {
        throw ("cloudfield-release.json of {0} has schema {1}; this installer reads schema 1" -f $Tag, $manifest.schema)
    }
    if ([string]$manifest.version -cne $Tag) {
        throw ("cloudfield-release.json of {0} names version '{1}'" -f $Tag, $manifest.version)
    }
    $entry = $null
    if ($null -ne $manifest.assets) {
        $entry = $manifest.assets.PSObject.Properties[$Asset]
    }
    if ($null -eq $entry) {
        throw ("cloudfield-release.json of {0} does not list {1}" -f $Tag, $Asset)
    }
    if ([string]$entry.Value.sha256 -cne $Expected) {
        throw ("cloudfield-release.json of {0} lists SHA-256 {1} for {2}, but checksums.txt and the download have {3}" -f $Tag, $entry.Value.sha256, $Asset, $Expected)
    }
    $size = (Get-Item -LiteralPath $BinaryPath -ErrorAction Stop).Length
    if ($null -eq $entry.Value.size -or [int64]$entry.Value.size -ne $size) {
        throw ("cloudfield-release.json of {0} lists size {1} for {2}, but the download is {3} bytes" -f $Tag, $entry.Value.size, $Asset, $size)
    }
}

function Read-CloudfieldRelease {
    param(
        [Parameter(Mandatory = $true)][string] $BaseUrl,
        [Parameter(Mandatory = $true)][string] $Tag,
        [Parameter(Mandatory = $true)][hashtable] $Wanted,
        [Parameter(Mandatory = $true)][string] $Directory,
        [Parameter(Mandatory = $true)][hashtable] $Release
    )
    $asset = $Wanted.Cli
    $Release.Tag = $Tag
    $Release.Ready = $false
    $Release.Missing = $null
    $Release.Reason = $null
    $Release.Unchanged = $false
    New-Item -ItemType Directory -Path $Directory -Force -ErrorAction Stop | Out-Null
    Write-CloudfieldDetail ('{0}/{1}/' -f $BaseUrl, $Tag)
    if (-not (Receive-CloudfieldFile ('{0}/{1}/checksums.txt' -f $BaseUrl, $Tag) (Join-Path $Directory 'checksums.txt'))) {
        $Release.Missing = 'checksums.txt'
        $Release.Reason = 'no checksums.txt'
        return
    }
    $present = @{}
    foreach ($name in @('cloudfield-release.json', 'cloudfield-release.json.sig')) {
        $present[$name] = Receive-CloudfieldFile ('{0}/{1}/{2}' -f $BaseUrl, $Tag, $name) (Join-Path $Directory $name)
    }
    $signed = $present['cloudfield-release.json']
    # Releases that predate signing have neither file; exactly one means the
    # upload is still in progress or was interrupted.
    if ($signed -ne $present['cloudfield-release.json.sig']) {
        $Release.Missing = if ($signed) { 'cloudfield-release.json.sig' } else { 'cloudfield-release.json' }
        $Release.Reason = 'no ' + $Release.Missing
        return
    }
    if (-not $signed -and (Test-CloudfieldSigningRequired $Tag)) {
        $Release.Missing = 'cloudfield-release.json'
        $Release.Reason = 'no cloudfield-release.json'
        return
    }
    $expected = Get-CloudfieldChecksum (Join-Path $Directory 'checksums.txt') $asset
    if ($null -eq $expected) {
        if ($signed) {
            $manifest = [System.IO.File]::ReadAllText((Join-Path $Directory 'cloudfield-release.json')) | ConvertFrom-Json -ErrorAction Stop
            if ($null -ne $manifest.assets -and $null -ne $manifest.assets.PSObject.Properties[$asset]) {
                throw ("cloudfield-release.json of {0} lists {1} but checksums.txt does not; not installing it" -f $Tag, $asset)
            }
        }
        $Release.Reason = 'checksums.txt does not list ' + $asset
        return
    }
    $binaryPath = Join-Path $Directory $asset
    $installedHash = $null
    if (Test-Path -LiteralPath $Wanted.Installed -PathType Leaf) {
        # An unreadable CLI is replaceable through its directory: download.
        $installedHash = (Get-FileHash -LiteralPath $Wanted.Installed -Algorithm SHA256 -ErrorAction SilentlyContinue).Hash
    }
    if ($null -ne $installedHash -and $installedHash.ToLowerInvariant() -ceq $expected) {
        $binaryPath = $Wanted.Installed
        $Release.Unchanged = $true
        Write-CloudfieldDetail ('{0}  not downloaded: {1} has the same SHA-256' -f $asset, $Wanted.Installed)
    }
    # checksums.txt already lists the binary, so a 404 may be CDN propagation.
    elseif (-not (Receive-CloudfieldFile ('{0}/{1}/{2}' -f $BaseUrl, $Tag, $asset) $binaryPath 3)) {
        $Release.Missing = $asset
        $Release.Reason = 'no ' + $asset
        return
    }
    else {
        $actual = (Get-FileHash -LiteralPath $binaryPath -Algorithm SHA256 -ErrorAction Stop).Hash.ToLowerInvariant()
        if ($actual -cne $expected) {
            Remove-Item -LiteralPath $binaryPath -Force -ErrorAction SilentlyContinue
            throw ("checksum mismatch for {0} of {1}: checksums.txt lists {2}, the download has {3}. The download was deleted and nothing was installed. Rerun the installer; if it fails again, something between you and {4} (a proxy or mirror) is changing the file - report it at https://github.com/3xDevOps/cloudfield/issues" -f $asset, $Tag, $expected, $actual, $BaseUrl)
        }
    }
    if ($signed) {
        Assert-CloudfieldManifest (Join-Path $Directory 'cloudfield-release.json') $Tag $asset $expected $binaryPath
        Write-CloudfieldDetail ('verified {0} SHA-256 and size against checksums.txt and cloudfield-release.json; cloudfield-release.json.sig is not checked (PowerShell has no ed25519 verifier)' -f $asset)
    }
    else {
        Write-CloudfieldDetail ('verified {0} SHA-256 against checksums.txt only: {1} predates release signing and has no cloudfield-release.json' -f $asset, $Tag)
    }
    $Release.Path = $binaryPath
    $Release.Expected = $expected
    $Release.Ready = $true
}

function Get-CloudfieldReleaseList {
    param([Parameter(Mandatory = $true)][string] $Uri)
    try {
        $response = Invoke-RestMethod -Uri $Uri -UseBasicParsing -Headers @{ Accept = 'application/vnd.github+json' } -ErrorAction Stop
    }
    catch {
        $status = Get-CloudfieldHttpStatus $_.Exception
        if (Test-CloudfieldRateLimited $_.Exception $status) {
            throw ("GitHub API rate limit exceeded (HTTP {0}, X-RateLimit-Remaining 0); pass -Version <tag> to install a specific release" -f $status)
        }
        throw ("cannot list releases: {0}" -f (Format-CloudfieldRequestError $Uri $_ $status))
    }
    # Windows PowerShell returns a JSON array as one object; foreach unrolls it.
    foreach ($release in $response) { $release }
}

function Find-CloudfieldCompleteRelease {
    param(
        [Parameter(Mandatory = $true)][string] $LatestUrl,
        [Parameter(Mandatory = $true)][string] $ApiUrl,
        [Parameter(Mandatory = $true)][string] $Repo,
        [Parameter(Mandatory = $true)][string] $BaseUrl,
        [Parameter(Mandatory = $true)][hashtable] $Wanted,
        [Parameter(Mandatory = $true)][string] $Architecture,
        [Parameter(Mandatory = $true)][string] $Role,
        [Parameter(Mandatory = $true)][string] $TempRoot,
        [Parameter(Mandatory = $true)][hashtable] $Release
    )
    $latest = Resolve-CloudfieldLatestVersion $LatestUrl
    Assert-CloudfieldReleaseTagForUri $latest
    Assert-CloudfieldTag $latest $Role
    Write-CloudfieldDetail ('latest release: {0}' -f $latest)
    Read-CloudfieldRelease $BaseUrl $latest $Wanted (Join-Path $TempRoot $latest) $Release
    if ($Release.Ready) { return }
    $latestReason = $Release.Reason
    $latestSemVer = Get-CloudfieldSemVer $latest

    $releases = @(Get-CloudfieldReleaseList $ApiUrl)
    $candidates = @()
    foreach ($entry in $releases) {
        $tag = [string]$entry.tag_name
        if ($entry.draft -eq $true -or $entry.prerelease -eq $true -or $tag -ceq $latest -or [string]::IsNullOrWhiteSpace($tag)) { continue }
        $semver = Get-CloudfieldSemVer $tag
        if ($null -eq $semver) { continue }
        $candidates += [pscustomobject]@{ Tag = $tag; SemVer = $semver; Assets = @($entry.assets | ForEach-Object { [string]$_.name }) }
    }
    for ($i = 1; $i -lt $candidates.Count; $i++) {
        $current = $candidates[$i]
        $j = $i - 1
        while ($j -ge 0 -and (Compare-CloudfieldSemVer $candidates[$j].SemVer $current.SemVer) -lt 0) {
            $candidates[$j + 1] = $candidates[$j]
            $j--
        }
        $candidates[$j + 1] = $current
    }
    Write-CloudfieldDetail ('{0} is not fully published yet ({1}); looking for the newest complete release' -f $latest, $latestReason)
    foreach ($candidate in $candidates) {
        $assets = $candidate.Assets
        # A fallback is always older than latest and always signed, so neither
        # a newer tag nor a 404 on every signature can pick it.
        if ($null -eq $latestSemVer -or (Compare-CloudfieldSemVer $candidate.SemVer $latestSemVer) -ge 0 -or
            $assets -cnotcontains 'checksums.txt' -or $assets -cnotcontains $Wanted.Cli -or
            $assets -cnotcontains 'cloudfield-release.json' -or $assets -cnotcontains 'cloudfield-release.json.sig') {
            continue
        }
        try {
            Assert-CloudfieldTag $candidate.Tag $Role
        }
        catch {
            continue
        }
        Read-CloudfieldRelease $BaseUrl $candidate.Tag $Wanted (Join-Path $TempRoot $candidate.Tag) $Release
        if ($Release.Ready) {
            Write-CloudfieldDetail ('installing {0}, the newest complete release' -f $candidate.Tag)
            return
        }
        Write-CloudfieldDetail ('skipping {0}: not fully published ({1})' -f $candidate.Tag, $Release.Reason)
    }
    throw ("no complete release for windows/{0} among the newest {1} releases of {2}; pass -Version <tag>" -f $Architecture, $releases.Count, $Repo)
}

function Get-CloudfieldRunningProcess {
    param([Parameter(Mandatory = $true)][string[]] $Paths)
    foreach ($process in Get-Process -Name 'cloudfield', 'cloudfield-desktop' -ErrorAction SilentlyContinue) {
        $path = $null
        try { $path = $process.Path } catch { continue }
        if ([string]::IsNullOrEmpty($path)) { continue }
        foreach ($wanted in $Paths) {
            if ([System.StringComparer]::OrdinalIgnoreCase.Equals($path, $wanted)) {
                $process
                break
            }
        }
    }
}

function Format-CloudfieldRunningMessage {
    param([Parameter(Mandatory = $true)][string] $Problem, [AllowEmptyCollection()] $Processes)
    $lines = @($Problem)
    $Processes = @($Processes)
    if ($Processes.Count -gt 0) {
        $lines += 'Cloudfield is running from the install directories:'
        foreach ($process in $Processes) {
            $lines += ('  {0} (pid {1}) {2}' -f $process.ProcessName, $process.Id, $process.Path)
        }
    }
    $lines += 'Nothing was changed.'
    $daemon = $null
    if (@($Processes | Where-Object { $_.ProcessName -eq 'cloudfield' }).Count -gt 0) {
        try { $daemon = Get-ScheduledTask -TaskName 'cloudfield-daemon' -ErrorAction SilentlyContinue } catch { }
    }
    if ($null -ne $daemon) {
        $lines += 'The sync daemon runs as the Scheduled Task cloudfield-daemon, which restarts it within a minute of Stop-Process. End it first:'
        $lines += '  schtasks /End /TN cloudfield-daemon'
    }
    if ($Processes.Count -gt 0) {
        $lines += 'Close Cloudfield, or stop it with:'
        $lines += ('  Stop-Process -Id {0}' -f (($Processes | ForEach-Object { $_.Id }) -join ','))
    }
    $lines += ('Then rerun: {0}' -f $script:CloudfieldRerun)
    if ($null -ne $daemon) {
        $lines += 'The sync daemon starts again at your next sign-in, or now with: schtasks /Run /TN cloudfield-daemon'
    }
    return ($lines -join [Environment]::NewLine)
}

function Install-CloudfieldCli {
    param(
        [Parameter(Mandatory = $true)][string] $DownloadedPath,
        [Parameter(Mandatory = $true)][string] $Directory,
        [Parameter(Mandatory = $true)][string] $ExpectedHash,
        [Parameter(Mandatory = $true)][string[]] $RunningPaths
    )
    $destination = Join-Path $Directory 'cloudfield.exe'
    if (Test-Path -LiteralPath $destination -PathType Container) {
        throw ("cannot install CLI: {0} is a directory" -f $destination)
    }
    if (Test-Path -LiteralPath $Directory -PathType Leaf) {
        throw ("cannot install CLI: {0} is a file" -f $Directory)
    }
    New-Item -ItemType Directory -Path $Directory -Force -ErrorAction Stop | Out-Null
    $stage = Join-Path $Directory ('.cloudfield-install-{0}.tmp' -f ([Guid]::NewGuid().ToString('N')))
    try {
        [System.IO.File]::Copy($DownloadedPath, $stage, $false)
        $stageHash = (Get-FileHash -LiteralPath $stage -Algorithm SHA256 -ErrorAction Stop).Hash.ToLowerInvariant()
        if ($stageHash -cne $ExpectedHash) {
            throw ("staged CLI checksum mismatch: expected {0}, got {1}" -f $ExpectedHash, $stageHash)
        }
        if (Test-Path -LiteralPath $destination -PathType Container) {
            throw ("cannot replace CLI: {0} is a directory" -f $destination)
        }
        if (Test-Path -LiteralPath $destination) {
            # File.Replace is a single filesystem operation and leaves the old
            # executable in place when Windows refuses a locked destination.
            [System.IO.File]::Replace($stage, $destination, [NullString]::Value, $true)
        }
        else {
            [System.IO.File]::Move($stage, $destination)
        }
    }
    catch {
        $cause = $_.Exception.GetBaseException()
        $problem = 'cannot replace {0}: {1}' -f $destination, $cause.Message
        $running = @(Get-CloudfieldRunningProcess $RunningPaths)
        # ERROR_SHARING_VIOLATION, ERROR_LOCK_VIOLATION and
        # ERROR_UNABLE_TO_REMOVE_REPLACED leave the installed CLI untouched.
        if ($running.Count -gt 0 -or @(32, 33, 1175) -contains ($cause.HResult -band 0xFFFF)) {
            throw (Format-CloudfieldRunningMessage $problem $running)
        }
        throw $problem
    }
    finally {
        if (Test-Path -LiteralPath $stage) {
            Remove-Item -LiteralPath $stage -Force -ErrorAction SilentlyContinue
        }
    }
    return $destination
}

# Byte for byte the shim internal/selfupdate's writeShim writes. Returns
# 'ours' when Name holds that shim afterwards, 'taken' when it holds
# anything else, which is left as it is, and 'failed' after a warning.
function Add-CloudfieldShim {
    param(
        [Parameter(Mandatory = $true)][string] $Directory,
        [Parameter(Mandatory = $true)][string] $Name
    )
    $shim = Join-Path $Directory $Name
    $stage = Join-Path $Directory ('.{0}.{1}.tmp' -f $Name, ([Guid]::NewGuid().ToString('N')))
    $text = '@"%~dp0cloudfield.exe" %*' + "`r`n"
    try {
        # Test-Path follows a link, so it misses one that dangles.
        if ([System.IO.Directory]::GetFileSystemEntries($Directory, $Name).Length -gt 0) {
            if ((Test-Path -LiteralPath $shim -PathType Leaf) -and [System.IO.File]::ReadAllText($shim) -ceq $text) { return 'ours' }
            return 'taken'
        }
        [System.IO.File]::WriteAllBytes($stage, [System.Text.Encoding]::ASCII.GetBytes($text))
        # File.Move refuses an existing destination, so a file that appeared
        # since the check is not replaced.
        [System.IO.File]::Move($stage, $shim)
        return 'ours'
    }
    catch {
        Write-Warning ("could not write {0}: {1}; cloudfield works as before" -f $shim, $_.Exception.GetBaseException().Message.TrimEnd('.'))
        return 'failed'
    }
    finally {
        if (Test-Path -LiteralPath $stage) {
            Remove-Item -LiteralPath $stage -Force -ErrorAction SilentlyContinue
        }
    }
}

function Get-CloudfieldInstalledVersion {
    param([Parameter(Mandatory = $true)][string] $CliPath)
    if (-not (Test-Path -LiteralPath $CliPath -PathType Leaf)) { return $null }
    # Release builds carry their tag in the VERSIONINFO Comments field; the
    # numeric ProductVersion drops the pre-release suffix.
    try {
        $tag = [System.Diagnostics.FileVersionInfo]::GetVersionInfo($CliPath).Comments
    }
    catch {
        return $null
    }
    if ([string]::IsNullOrWhiteSpace($tag) -or $null -eq (Get-CloudfieldSemVer $tag.Trim())) { return $null }
    return $tag.Trim()
}

function Invoke-CloudfieldGuiBuild {
    param([Parameter(Mandatory = $true)][string] $CliPath)
    $hadCloudfieldBin = Test-Path -LiteralPath 'Env:CLOUDFIELD_BIN'
    $oldCloudfieldBin = [Environment]::GetEnvironmentVariable('CLOUDFIELD_BIN', 'Process')
    # The CLI reads CLOUDFIELD_BIN ahead of CLOUDFIELD_BIN, so it is hidden for
    # the build.
    $hadCloudfieldBin = Test-Path -LiteralPath 'Env:CLOUDFIELD_BIN'
    $oldCloudfieldBin = [Environment]::GetEnvironmentVariable('CLOUDFIELD_BIN', 'Process')
    $previousExit = Get-Variable LASTEXITCODE -Scope Global -ValueOnly -ErrorAction SilentlyContinue
    $oldEap = $ErrorActionPreference
    $oldOutputEncoding = [Console]::OutputEncoding
    $rerun = "& '{0}' gui build" -f $CliPath.Replace("'", "''")
    try {
        [Environment]::SetEnvironmentVariable('CLOUDFIELD_BIN', $CliPath, 'Process')
        Remove-Item -LiteralPath 'Env:CLOUDFIELD_BIN' -Force -ErrorAction SilentlyContinue
        # npm and electron-builder write progress to stderr; under Windows
        # PowerShell 5.1 that must not become an installer error.
        $ErrorActionPreference = 'Continue'
        # PowerShell decodes a native command's piped stdout with the console
        # code page; the CLI writes UTF-8, as a non-ASCII profile path needs.
        # Without a console, as under CI, the setter throws; nothing then
        # depends on it.
        try { [Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false } catch { }
        $launcher = $null
        & $CliPath gui build | ForEach-Object {
            Write-Host $_
            if ($_ -like 'launcher *') { $launcher = $_.Substring('launcher '.Length) }
        }
        $exitCode = [int]$global:LASTEXITCODE
    }
    catch {
        throw ("the desktop app build failed: {0}. The CLI is installed; rerun: {1}" -f $_.Exception.Message.TrimEnd('.'), $rerun)
    }
    finally {
        $ErrorActionPreference = $oldEap
        try { [Console]::OutputEncoding = $oldOutputEncoding } catch { }
        if ($hadCloudfieldBin) {
            [Environment]::SetEnvironmentVariable('CLOUDFIELD_BIN', $oldCloudfieldBin, 'Process')
        }
        else {
            Remove-Item -LiteralPath 'Env:CLOUDFIELD_BIN' -Force -ErrorAction SilentlyContinue
        }
        if ($hadCloudfieldBin) {
            [Environment]::SetEnvironmentVariable('CLOUDFIELD_BIN', $oldCloudfieldBin, 'Process')
        }
        if ($null -ne $previousExit) {
            $global:LASTEXITCODE = $previousExit
        }
        else {
            Remove-Variable LASTEXITCODE -Scope Global -ErrorAction SilentlyContinue
        }
    }
    if ($exitCode -ne 0) {
        throw ("the desktop app build exited with code {0}. The CLI is installed; rerun: {1}" -f $exitCode, $rerun)
    }
    return $launcher
}

# Whether this process's token is elevated, read from its integrity label
# (S-1-16-<level>, High from 12288 up) rather than from Administrators
# membership, which misses operator groups UAC also elevates. whoami is
# found through the OS's System folder, not the SystemRoot variable. A token
# whose label cannot be read counts as elevated.
function Test-CloudfieldElevated {
    $previousExit = Get-Variable LASTEXITCODE -Scope Global -ValueOnly -ErrorAction SilentlyContinue
    try {
        $groups = & (Join-Path ([Environment]::GetFolderPath('System')) 'whoami.exe') /groups /fo csv /nh
        if ($global:LASTEXITCODE -ne 0) { return $true }
        return Test-CloudfieldHighIntegrity $groups
    }
    catch {
        return $true
    }
    finally {
        if ($null -ne $previousExit) {
            $global:LASTEXITCODE = $previousExit
        }
        else {
            Remove-Variable LASTEXITCODE -Scope Global -ErrorAction SilentlyContinue
        }
    }
}

# Whether `whoami /groups /fo csv` output carries a High or higher integrity
# label, or none at all.
function Test-CloudfieldHighIntegrity {
    param([AllowNull()][string[]] $Groups)
    $levels = @($Groups | ForEach-Object { if ($_ -match '"S-1-16-(\d+)"') { [int]$Matches[1] } })
    if ($levels.Count -eq 0) { return $true }
    return [bool](@($levels | Where-Object { $_ -ge 12288 }).Count)
}

# A person at this machine's screen runs the installer as themselves: CI and
# scripts redirect the console, a service has no desktop, and an elevated
# token would start the app elevated.
function Test-CloudfieldSomeoneToSee {
    if (-not [string]::IsNullOrEmpty($env:CI)) { return $false }
    if ([Console]::IsInputRedirected -or [Console]::IsOutputRedirected) { return $false }
    if (-not [Environment]::UserInteractive -or [Diagnostics.Process]::GetCurrentProcess().SessionId -eq 0) { return $false }
    return -not (Test-CloudfieldElevated)
}

# Starts the app through the Start Menu shortcut `gui build` printed, as the
# Start Menu would. Returns why it did not, or $null.
function Open-CloudfieldDesktop {
    param([AllowNull()][string] $Launcher)
    if ([string]::IsNullOrEmpty($Launcher) -or -not [IO.Path]::IsPathRooted($Launcher) -or -not $Launcher.EndsWith('.lnk', [StringComparison]::OrdinalIgnoreCase)) {
        return 'the desktop app build printed no launcher'
    }
    $start = New-Object System.Diagnostics.ProcessStartInfo $Launcher
    $start.UseShellExecute = $true
    try {
        $process = [Diagnostics.Process]::Start($start)
        if ($null -ne $process) { $process.Dispose() }
    }
    catch {
        $failure = $_.Exception
        if ($null -ne $failure.InnerException) { $failure = $failure.InnerException }
        return $failure.Message
    }
    return $null
}

function Get-CloudfieldUserPathRaw {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $false)
    if ($null -eq $key) {
        return $null
    }
    try {
        return $key.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    }
    finally {
        $key.Close()
    }
}

function Update-CloudfieldPath {
    param([Parameter(Mandatory = $true)][string] $Directory)
    $userPath = Get-CloudfieldUserPathRaw
    $userEntries = @()
    if ($null -ne $userPath -and $userPath.Length -gt 0) {
        $userEntries = $userPath -split ';'
    }
    $hasUserEntry = $false
    $keptUserEntries = @()
    foreach ($entry in $userEntries) {
        if (Test-CloudfieldPathEntryEquals $entry $Directory) {
            if (-not $hasUserEntry) {
                $keptUserEntries += $entry
                $hasUserEntry = $true
            }
        }
        else {
            $keptUserEntries += $entry
        }
    }
    $newUserPath = $userPath
    if ($hasUserEntry) {
        $newUserPath = $keptUserEntries -join ';'
    }
    else {
        if ([string]::IsNullOrEmpty($newUserPath)) {
            $newUserPath = $Directory
        }
        elseif ($newUserPath.EndsWith(';')) {
            $newUserPath = $newUserPath + $Directory
        }
        else {
            $newUserPath = $newUserPath + ';' + $Directory
        }
    }
    $changed = $newUserPath -cne $userPath
    if ($changed) {
        $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
        try {
            $kind = if ($key.GetValueNames() -contains 'Path') {
                $key.GetValueKind('Path')
            } else {
                [Microsoft.Win32.RegistryValueKind]::ExpandString
            }
            $key.SetValue('Path', $newUserPath, $kind)
        } finally {
            $key.Dispose()
        }
        # Explorer rereads the environment only on WM_SETTINGCHANGE. .NET
        # broadcasts it (SendMessageTimeout, HWND_BROADCAST, "Environment")
        # after any user-scope change; deleting an unset name changes nothing
        # else and leaves the Path value kind written above intact.
        [Environment]::SetEnvironmentVariable('CLOUDFIELD_INSTALL_UNSET', $null, 'User')
    }

    $processPath = [Environment]::GetEnvironmentVariable('Path', 'Process')
    $processEntries = @()
    if ($null -ne $processPath -and $processPath.Length -gt 0) {
        $processEntries = $processPath -split ';'
    }
    $hasProcessEntry = $false
    foreach ($entry in $processEntries) {
        if (Test-CloudfieldPathEntryEquals $entry $Directory) {
            $hasProcessEntry = $true
            break
        }
    }
    if (-not $hasProcessEntry) {
        if ([string]::IsNullOrEmpty($processPath)) {
            $processPath = $Directory
        }
        elseif ($processPath.EndsWith(';')) {
            $processPath = $processPath + $Directory
        }
        else {
            $processPath = $processPath + ';' + $Directory
        }
        [Environment]::SetEnvironmentVariable('Path', $processPath, 'Process')
        $env:Path = $processPath
    }
    return $changed
}

function Warn-CloudfieldShadowing {
    param([Parameter(Mandatory = $true)][string] $Directory, [Parameter(Mandatory = $true)][string] $CliPath)
    $pathValue = [Environment]::GetEnvironmentVariable('Path', 'Process')
    if ([string]::IsNullOrEmpty($pathValue)) { return }
    foreach ($entry in ($pathValue -split ';')) {
        if ([string]::IsNullOrWhiteSpace($entry)) { continue }
        if (Test-CloudfieldPathEntryEquals $entry $Directory) { break }
        try {
            $expandedEntry = [Environment]::ExpandEnvironmentVariables((Get-CloudfieldPathComparisonValue $entry))
            $candidate = Join-Path $expandedEntry 'cloudfield.exe'
            if (Test-Path -LiteralPath $candidate -PathType Leaf) {
                Write-Warning ("an existing CLI at {0} may shadow {1}; it was not removed" -f $candidate, $CliPath)
            }
        }
        catch {
            # A malformed unrelated PATH entry must remain untouched.
        }
    }
}

# CLOUDFIELD_<Name> when it is not blank, else CLOUDFIELD_<Name> (internal/envname).
function Get-CloudfieldEnv {
    param([Parameter(Mandatory = $true)][string] $Name)
    $value = [Environment]::GetEnvironmentVariable("CLOUDFIELD_$Name", 'Process')
    if ([string]::IsNullOrWhiteSpace($value)) {
        $value = [Environment]::GetEnvironmentVariable("CLOUDFIELD_$Name", 'Process')
    }
    return $value
}

function Invoke-CloudfieldInstall {
    param(
        [AllowNull()][string] $RequestedVersion,
        [AllowNull()][string] $RequestedBinDir,
        [AllowNull()][string] $RequestedRole
    )
    $ErrorActionPreference = 'Stop'
    $total = [System.Diagnostics.Stopwatch]::StartNew()
    if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) {
        throw 'this installer supports Windows only'
    }
    if ($PSVersionTable.PSEdition -eq 'Desktop') {
        # .NET Framework may default to TLS 1.0, which GitHub refuses.
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    }
    $script:CloudfieldCurl = Join-Path ([Environment]::GetEnvironmentVariable('SystemRoot', 'Process')) 'System32\curl.exe'
    if (-not (Test-Path -LiteralPath $script:CloudfieldCurl -PathType Leaf)) { $script:CloudfieldCurl = $null }
    $architecture = Get-CloudfieldNativeArchitecture
    $repo = Get-CloudfieldEnv 'REPO'
    if ([string]::IsNullOrWhiteSpace($repo)) { $repo = '3xDevOps/cloudfield' }
    $baseUrl = Get-CloudfieldEnv 'BASE_URL'
    if ([string]::IsNullOrWhiteSpace($baseUrl)) { $baseUrl = 'https://github.com/{0}/releases/download' -f $repo }
    $baseUrl = $baseUrl.TrimEnd('/')
    $latestUrl = [Environment]::GetEnvironmentVariable('CLOUDFIELD_LATEST_URL', 'Process')
    if ([string]::IsNullOrWhiteSpace($latestUrl)) { $latestUrl = 'https://github.com/{0}/releases/latest' -f $repo }
    $apiUrl = [Environment]::GetEnvironmentVariable('CLOUDFIELD_API_URL', 'Process')
    if ([string]::IsNullOrWhiteSpace($apiUrl)) { $apiUrl = 'https://api.github.com/repos/{0}/releases?per_page=100' -f $repo }
    foreach ($uri in @($baseUrl, $latestUrl, $apiUrl)) { Assert-CloudfieldHttpsUri $uri }

    $role = $RequestedRole
    if ([string]::IsNullOrWhiteSpace($role)) {
        $role = Get-CloudfieldEnv 'ROLE'
    }
    if ([string]::IsNullOrWhiteSpace($role)) { $role = 'client' }
    $role = $role.Trim().ToLowerInvariant()
    if ($role -ne 'client' -and $role -ne 'none') {
        throw ("unknown role '{0}' (use client or none)" -f $role)
    }

    $version = $RequestedVersion
    if ([string]::IsNullOrWhiteSpace($version)) {
        $version = Get-CloudfieldEnv 'VERSION'
    }
    $pinned = -not [string]::IsNullOrWhiteSpace($version)
    if ($pinned) {
        Assert-CloudfieldReleaseTagForUri $version
        Assert-CloudfieldTag $version $role
    }

    $localAppData = [Environment]::GetEnvironmentVariable('LOCALAPPDATA', 'Process')
    if ([string]::IsNullOrWhiteSpace($localAppData)) {
        $localAppData = [Environment]::GetFolderPath('LocalApplicationData')
    }
    if ([string]::IsNullOrWhiteSpace($localAppData)) {
        throw 'LOCALAPPDATA is not set; pass -BinDir with an absolute path'
    }
    if (-not [System.IO.Path]::IsPathRooted($localAppData)) {
        throw ("LOCALAPPDATA must be an absolute path: {0}" -f $localAppData)
    }
    $localAppData = Get-CloudfieldAbsolutePath $localAppData
    $binDir = $RequestedBinDir
    if ([string]::IsNullOrWhiteSpace($binDir)) {
        $binDir = Get-CloudfieldEnv 'BIN_DIR'
    }
    if ([string]::IsNullOrWhiteSpace($binDir)) {
        $binDir = Join-Path $localAppData 'Programs\Cloudfield'
    }
    $binDir = [Environment]::ExpandEnvironmentVariables($binDir)
    $binDir = Remove-CloudfieldTrailingSeparators (Get-CloudfieldAbsolutePath $binDir)
    # The desktop app's folder is named after its product name, Cloudfield before
    # the rename and Cloudfield after; `cloudfield gui build` picks which.
    $desktopDirs = @('Cloudfield', 'Cloudfield' | ForEach-Object { Join-Path $localAppData ('Programs\{0} Desktop' -f $_) })
    $desktopBuildDir = Join-Path $localAppData 'cloudfield\desktop-build'
    $nodeCacheDir = Join-Path $localAppData 'cloudfield\node'
    foreach ($blocked in ($desktopDirs + @($desktopBuildDir, $nodeCacheDir))) {
        if (Test-CloudfieldPathWithin $binDir $blocked) {
            throw ("refusing -BinDir {0}: it is inside the managed desktop or build cache {1}" -f $binDir, $blocked)
        }
    }

    $wanted = @{
        Cli = 'cloudfield-windows-{0}.exe' -f $architecture
        Installed = Join-Path $binDir 'cloudfield.exe'
    }
    $destination = $wanted.Installed
    $desktopPaths = @($desktopDirs | ForEach-Object { Join-Path $_ 'cloudfield-desktop.exe' })
    $opened = $false
    $openFailure = $null
    $script:CloudfieldStep = 0
    $script:CloudfieldSteps = if ($role -eq 'client') { 3 } else { 2 }
    $scope = if ($role -eq 'client') { 'CLI and desktop app' } else { 'CLI only' }
    Write-Host ('cloudfield install: windows/{0}, {1}' -f $architecture, $scope)
    $tempRoot = $null
    try {
        $tempRoot = Join-Path ([IO.Path]::GetTempPath()) ('.cloudfield-install-{0}' -f ([Guid]::NewGuid().ToString('N')))
        New-Item -ItemType Directory -Path $tempRoot -Force -ErrorAction Stop | Out-Null
        $release = @{}
        if ($pinned) {
            Write-CloudfieldStep ('downloading {0}' -f $version)
            Read-CloudfieldRelease $baseUrl $version $wanted (Join-Path $tempRoot $version) $release
            if ($null -ne $release.Missing) {
                throw ("{0} has no published {1}; it may still be building or may have failed - not installing a different version" -f $version, $release.Missing)
            }
            if (-not $release.Ready) {
                throw ("{0} is incomplete ({1}); it may still be building or may have failed - not installing a different version" -f $version, $release.Reason)
            }
        }
        else {
            Write-CloudfieldStep 'downloading the newest complete release'
            Find-CloudfieldCompleteRelease $latestUrl $apiUrl $repo $baseUrl $wanted $architecture $role $tempRoot $release
        }

        $runningPaths = @()
        if (-not $release.Unchanged) { $runningPaths += $destination }
        if ($role -eq 'client') { $runningPaths += $desktopPaths }
        if ($runningPaths.Count -gt 0) {
            $running = @(Get-CloudfieldRunningProcess $runningPaths)
            if ($running.Count -gt 0) {
                throw (Format-CloudfieldRunningMessage 'Cloudfield must be closed to replace it.' $running)
            }
        }
        if ($release.Unchanged) {
            Write-CloudfieldStep ('CLI {0} is already installed' -f $release.Tag)
        }
        else {
            $previous = Get-CloudfieldInstalledVersion $destination
            if ($null -ne $previous) {
                Write-CloudfieldStep ('installing the CLI: {0} -> {1}' -f $previous, $release.Tag)
            }
            else {
                Write-CloudfieldStep ('installing the CLI {0}' -f $release.Tag)
            }
            $destination = Install-CloudfieldCli $release.Path $binDir $release.Expected (@($destination) + $desktopPaths)
        }
        Write-CloudfieldDetail $destination
        $cloudfieldShim = Add-CloudfieldShim $binDir 'cloudfield.cmd'
        $cfdShim = Add-CloudfieldShim $binDir 'cfd.cmd'
        $cliName = if ($cfdShim -eq 'ours') { 'cfd' } elseif ($cloudfieldShim -eq 'ours') { 'cloudfield' } else { 'cloudfield' }
        if ($cfdShim -eq 'taken') {
            Write-CloudfieldDetail ("{0} is not Cloudfield's, so it was left as it is; type {1}" -f (Join-Path $binDir 'cfd.cmd'), $cliName)
        }
        try {
            $pathChanged = Update-CloudfieldPath $binDir
        } catch {
            throw ("CLI installed at {0}, but could not update the user PATH: {1}" -f $destination, $_.Exception.Message)
        }
        if ($pathChanged) {
            Write-CloudfieldDetail ('added {0} to the user PATH; terminals opened from now on find {1}' -f $binDir, $cliName)
        }
        Warn-CloudfieldShadowing $binDir $destination

        if ($role -eq 'client') {
            Write-CloudfieldStep 'installing the desktop app (the build output follows)'
            $launcher = Invoke-CloudfieldGuiBuild $destination
            # Both folders can exist; the one the install filled was written last.
            $installed = @($desktopPaths | Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Sort-Object { (Get-Item -LiteralPath (Split-Path -Parent $_)).LastWriteTimeUtc })
            Write-CloudfieldDetail ('installed {0}' -f $(if ($installed.Count -gt 0) { $installed[-1] } else { $desktopPaths[0] }))
            if (Test-CloudfieldSomeoneToSee) {
                $openFailure = Open-CloudfieldDesktop $launcher
                $opened = $null -eq $openFailure
            }
        }
        Write-CloudfieldStatus 'Done:' Green ('Cloudfield {0} is installed ({1}).' -f $release.Tag, (Format-CloudfieldSeconds $total))
        if ($opened) {
            Write-Host 'Cloudfield is open: connect your server there, or from a new terminal:'
        }
        elseif ($role -eq 'client') {
            Write-Host 'Open Cloudfield from the Start menu to connect your server, or from a new terminal:'
        }
        else {
            Write-Host 'Connect your server from a new terminal:'
        }
        # A claim link would reach cmd.exe through the .cmd shims, which split
        # it at &, so the step asks for the code.
        Write-CloudfieldNextStep '1.' "$cliName login" 'sign in with GitHub'
        Write-CloudfieldNextStep '2.' "$cliName link --claim <code>" 'your server, with the code its setup printed'
        Write-CloudfieldNextStep '' "$cliName servers" 'or join a server you were invited to'
        if ($null -ne $openFailure) {
            Write-Host ('cloudfield install: the desktop app is installed but did not open: {0}' -f $openFailure)
        }
    }
    finally {
        if ($null -ne $tempRoot -and (Test-Path -LiteralPath $tempRoot)) {
            Remove-Item -LiteralPath $tempRoot -Recurse -Force -ErrorAction SilentlyContinue
        }
    }
}

$script:CloudfieldRerun = 'the install command you ran'
if (-not [string]::IsNullOrEmpty($PSCommandPath)) {
    $parts = @("& '{0}'" -f $PSCommandPath.Replace("'", "''"))
    foreach ($name in @('Version', 'BinDir', 'Role')) {
        if ($PSBoundParameters.ContainsKey($name)) {
            $parts += ("-{0} '{1}'" -f $name, ([string]$PSBoundParameters[$name]).Replace("'", "''"))
        }
    }
    $script:CloudfieldRerun = $parts -join ' '
}

try {
    Invoke-CloudfieldInstall $Version $BinDir $Role
}
catch {
    [Console]::Error.WriteLine(("cloudfield install: error: {0}" -f $_.Exception.Message))
    # Run with -File or from a prompt, exit sets $LASTEXITCODE without a
    # second error record. From another script, rethrow so its catch runs;
    # under Invoke-Expression, exit would close the user's session.
    if (-not [string]::IsNullOrEmpty($PSCommandPath) -and [string]::IsNullOrEmpty($MyInvocation.PSCommandPath)) {
        exit 1
    }
    throw
}
