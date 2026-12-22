# Validate the exact downloaded CI package; no Go installation or rebuild required.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$ArtifactDirectory,
    [Parameter(Mandatory)][ValidatePattern('^[0-9a-f]{40}$')][string]$ExpectedRevision
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
# Nonzero native exit codes are asserted explicitly, including expected failures.
$PSNativeCommandUseErrorActionPreference = $false

$expectedNames = @('uptime-monitor_linux_amd64.tar.gz', 'uptime-monitor_windows_amd64.zip')
$hashes = @{}
foreach ($line in Get-Content -LiteralPath (Join-Path $ArtifactDirectory 'SHA256SUMS')) {
    if ($line -notmatch '^([0-9a-f]{64})  (uptime-monitor_(?:linux_amd64\.tar\.gz|windows_amd64\.zip))$') {
        throw 'Malformed SHA256SUMS entry'
    }
    $name = $Matches[2]
    if ($hashes.ContainsKey($name)) { throw 'Duplicate SHA256SUMS entry' }
    $hashes[$name] = $Matches[1]
}
if ($hashes.Count -ne 2) { throw 'SHA256SUMS must contain both platform archives' }
foreach ($name in $expectedNames) {
    $actual = (Get-FileHash -LiteralPath (Join-Path $ArtifactDirectory $name) -Algorithm SHA256).Hash
    if ($actual -ine $hashes[$name]) { throw "SHA256 mismatch: $name" }
}

$unpacked = Join-Path ([System.IO.Path]::GetTempPath()) ('uptime-package-' + [guid]::NewGuid().ToString('N'))
try {
    Expand-Archive -LiteralPath (Join-Path $ArtifactDirectory 'uptime-monitor_windows_amd64.zip') -DestinationPath $unpacked
    $executable = Join-Path $unpacked 'uptime-monitor/uptime-monitor.exe'
    if (-not (Test-Path -LiteralPath (Join-Path $unpacked 'uptime-monitor/README.md') -PathType Leaf)) {
        throw 'Packaged README is missing'
    }
    if (-not (Test-Path -LiteralPath (Join-Path $unpacked 'uptime-monitor/docs/guide.md') -PathType Leaf)) {
        throw 'Packaged user guide is missing'
    }
    $versionText = & $executable -version
    if ($LASTEXITCODE -ne 0) { throw "Packaged -version failed: $LASTEXITCODE" }
    $version = ($versionText -join "`n") | ConvertFrom-Json
    if ($version.name -ne 'uptime-monitor' -or $version.os -ne 'windows' -or $version.arch -ne 'amd64' -or
        $version.revision -ne $ExpectedRevision -or $version.modified -ne $false -or
        [string]::IsNullOrWhiteSpace($version.go_version)) {
        throw 'Packaged binary provenance does not match the expected clean Windows/amd64 commit'
    }
    $helpText = & $executable -help 2>&1
    if ($LASTEXITCODE -ne 0 -or ($helpText -join "`n") -notmatch '-expect-content-type') {
        throw 'Packaged CLI help failed or is missing the expected option'
    }
    $invalidOutput = & $executable -expect-content-type '*/*' http://127.0.0.1:1 2>&1
    if ($LASTEXITCODE -ne 2 -or ($invalidOutput -join "`n") -notmatch 'expect-content-type requires') {
        throw 'Packaged CLI did not reject an invalid media-type expectation with exit code 2'
    }
    # Exercise the extracted executable itself; the harness never invokes Go.
    # Python 3.10+ is a validation dependency, not a CLI runtime dependency.
    & python (Join-Path $PSScriptRoot 'check_http_contract.py') --binary $executable --expected-revision $ExpectedRevision
    if ($LASTEXITCODE -ne 0) { throw 'Downloaded Windows HTTP executable contract failed' }
    # The expected failure was handled; leave a successful native status for CI.
    $global:LASTEXITCODE = 0
    Write-Output ('Verified downloaded Windows package: ' + ($versionText -join "`n"))
}
finally {
    if (Test-Path -LiteralPath $unpacked) { Remove-Item -LiteralPath $unpacked -Recurse -Force }
}
