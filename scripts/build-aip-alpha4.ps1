[CmdletBinding()]
param(
    [string]$Version = "v1.0.0-alpha.11",
    [string]$OutputDirectory = ""
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

$versionMatch = [regex]::Match($Version, '^v?(\d+)\.(\d+)\.(\d+)(?:-alpha\.(\d+))?$')
if (-not $versionMatch.Success) {
    throw "AIP version '$Version' must use vMAJOR.MINOR.PATCH or vMAJOR.MINOR.PATCH-alpha.N"
}
$revision = if ($versionMatch.Groups[4].Success) { $versionMatch.Groups[4].Value } else { "0" }
$windowsVersion = "$($versionMatch.Groups[1].Value).$($versionMatch.Groups[2].Value).$($versionMatch.Groups[3].Value).$revision"

$repoRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot ".."))
$desktopRoot = Join-Path $repoRoot "desktop"
$workspaceRoot = Split-Path -Parent $repoRoot

function Resolve-BuildTool([string]$EnvironmentName, [string]$BundledPath, [string]$CommandName) {
    $configured = [Environment]::GetEnvironmentVariable($EnvironmentName)
    if (-not [string]::IsNullOrWhiteSpace($configured)) {
        $configuredPath = [IO.Path]::GetFullPath($configured)
        if (Test-Path -LiteralPath $configuredPath -PathType Leaf) {
            return $configuredPath
        }
        throw "$EnvironmentName points to a missing executable: $configuredPath"
    }

    if (Test-Path -LiteralPath $BundledPath -PathType Leaf) {
        return [IO.Path]::GetFullPath($BundledPath)
    }

    $command = Get-Command $CommandName -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($null -ne $command) {
        return $command.Source
    }

    throw "Required build tool '$CommandName' was not found. Install the bundled toolchain, add it to PATH, or set $EnvironmentName."
}

$go = Resolve-BuildTool "AIP_GO" (Join-Path $workspaceRoot ".toolchains\go1.26.5\go\bin\go.exe") "go"
$wails = Resolve-BuildTool "AIP_WAILS" (Join-Path $workspaceRoot ".toolchains\wails-v2.12.0\wails.exe") "wails"

if ([string]::IsNullOrWhiteSpace($OutputDirectory)) {
    $OutputDirectory = Join-Path $workspaceRoot "AIP-builds\AIP-v1.0.0-alpha.11-20260901-native-artifact-ingestion"
}

foreach ($required in @($go, $wails, (Join-Path $repoRoot "cmd\aip\main.go"))) {
    if (-not (Test-Path -LiteralPath $required)) {
        throw "Required build input is missing: $required"
    }
}

# Wails shells out to `go`, so expose the pinned toolchain to its child process.
$goBin = Split-Path -Parent $go
$env:PATH = "$goBin;$env:PATH"

$outputRoot = [IO.Path]::GetFullPath($OutputDirectory)
if (Test-Path -LiteralPath $outputRoot) {
    throw "Refusing to overwrite an existing AIP release directory: $outputRoot"
}

function Get-ReleaseMember([string]$Root, [string]$Path) {
    $item = Get-Item -LiteralPath (Join-Path $Root $Path)
    $hash = (Get-FileHash -LiteralPath $item.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    return [ordered]@{
        path = $Path.Replace("\", "/")
        bytes = [int64]$item.Length
        sha256 = $hash
    }
}

function Copy-ReleaseMember([string]$SourceRoot, [string]$TargetRoot, [string]$Path) {
    $source = Join-Path $SourceRoot $Path
    $target = Join-Path $TargetRoot $Path
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $target) | Out-Null
    Copy-Item -LiteralPath $source -Destination $target -Force
}

$sourceRevision = (& git -C $repoRoot rev-parse HEAD).Trim()
$trackedSourceDirty = $false
& git -C $repoRoot diff --quiet --exit-code
if ($LASTEXITCODE -ne 0) {
    $trackedSourceDirty = $true
}
& git -C $repoRoot diff --cached --quiet --exit-code
if ($LASTEXITCODE -ne 0) {
    $trackedSourceDirty = $true
}
if ($trackedSourceDirty) {
    $sourceRevision = "$sourceRevision+dirty"
}
$sourceRevisionLDFlag = "-X reasonix/internal/remote/protocol.linkedSourceRevision=$sourceRevision"

New-Item -ItemType Directory -Force -Path $outputRoot | Out-Null
$cliDirectory = Join-Path $outputRoot "cli"
New-Item -ItemType Directory -Force -Path $cliDirectory | Out-Null

$cliOutput = Join-Path $cliDirectory "aip.exe"
& $go build -trimpath -ldflags "-s -w -X main.version=$Version $sourceRevisionLDFlag" -o $cliOutput "./cmd/aip"
if ($LASTEXITCODE -ne 0) {
    throw "AIP CLI build failed with exit code $LASTEXITCODE"
}

Push-Location $desktopRoot
try {
    & $wails build -clean -trimpath -o "AIP" -ldflags "-s -w -X main.version=$Version $sourceRevisionLDFlag"
    if ($LASTEXITCODE -ne 0) {
        throw "AIP desktop build failed with exit code $LASTEXITCODE"
    }
} finally {
    Pop-Location
}

$desktopOutput = @(
    (Join-Path $desktopRoot "build\bin\AIP.exe"),
    (Join-Path $desktopRoot "build\bin\AIP")
) | Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1
if ($null -eq $desktopOutput) {
    throw "Wails did not produce an AIP desktop executable in $desktopRoot\build\bin"
}
$releaseDesktop = Join-Path $outputRoot "AIP.exe"
Copy-Item -LiteralPath $desktopOutput -Destination $releaseDesktop -Force

# Stamp the portable copy because Wails v2.12 can omit Windows version resources
# when its output has no .exe extension.
Push-Location $desktopRoot
try {
    & $go run "./cmd/windows-resource" `
        -exe $releaseDesktop `
        -icon (Join-Path $desktopRoot "build\windows\icon.ico") `
        -version $windowsVersion `
        -description "AIP Human-AI Collaborative Coding Tool" `
        -internal-name "AIP" `
        -original-filename "AIP.exe"
    if ($LASTEXITCODE -ne 0) {
        throw "AIP Windows resource stamping failed with exit code $LASTEXITCODE"
    }
} finally {
    Pop-Location
}

$versionInfo = (Get-Item -LiteralPath $releaseDesktop).VersionInfo
if ($versionInfo.ProductName -ne "AIP") {
    throw "Desktop version metadata ProductName is '$($versionInfo.ProductName)', expected 'AIP'"
}
if ($versionInfo.ProductVersion -ne $windowsVersion) {
    throw "Desktop version metadata ProductVersion is '$($versionInfo.ProductVersion)', expected '$windowsVersion'"
}

Copy-Item -LiteralPath (Join-Path $repoRoot "LICENSE") -Destination (Join-Path $outputRoot "LICENSE") -Force
Copy-Item -LiteralPath (Join-Path $repoRoot "docs\release\AIP_PORTABLE_README.zh-CN.md") -Destination (Join-Path $outputRoot "README.md") -Force
Copy-Item -LiteralPath (Join-Path $repoRoot "docs\release\OPEN_SOURCE_NOTICES.md") -Destination (Join-Path $outputRoot "OPEN_SOURCE_NOTICES.md") -Force
Copy-Item -LiteralPath (Join-Path $repoRoot "scripts\install-aip-command.ps1") -Destination (Join-Path $outputRoot "install-aip-command.ps1") -Force
Copy-Item -LiteralPath (Join-Path $repoRoot "scripts\uninstall-aip-command.ps1") -Destination (Join-Path $outputRoot "uninstall-aip-command.ps1") -Force

$members = @(
    "AIP.exe",
    "cli\aip.exe",
    "LICENSE",
    "README.md",
    "OPEN_SOURCE_NOTICES.md",
    "install-aip-command.ps1",
    "uninstall-aip-command.ps1"
)

$portableRoot = Join-Path $outputRoot "portable"
New-Item -ItemType Directory -Force -Path $portableRoot | Out-Null
foreach ($member in $members) {
    Copy-ReleaseMember $outputRoot $portableRoot $member
}

$archiveName = "AIP-$Version-windows-amd64-portable.zip"
$archivePath = Join-Path $outputRoot $archiveName
Compress-Archive -Path (Join-Path $portableRoot "*") -DestinationPath $archivePath -CompressionLevel Optimal

$verificationRoot = Join-Path $outputRoot "portable-verify"
Expand-Archive -LiteralPath $archivePath -DestinationPath $verificationRoot
$portableVerification = @()
foreach ($member in $members) {
    $source = Get-ReleaseMember $portableRoot $member
    $verified = Get-ReleaseMember $verificationRoot $member
    if ($source.sha256 -ne $verified.sha256) {
        throw "Portable verification hash mismatch for $member"
    }
    $source["verified_sha256"] = $verified.sha256
    $portableVerification += $source
}

$payload = foreach ($member in $members) {
    Get-ReleaseMember $outputRoot $member
}
$archive = Get-ReleaseMember $outputRoot $archiveName

[ordered]@{
    archive = $archiveName
    members = $portableVerification
    all_member_hashes_match = $true
} | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath (Join-Path $outputRoot "portable-verification.json") -Encoding utf8

[ordered]@{
    version = $Version
    source_revision = $sourceRevision
    source_tree = [ordered]@{
        tracked_changes = if ($trackedSourceDirty) { "present" } else { "clean" }
        untracked_experiment_artifacts = "excluded from this release package"
    }
    build_time = (Get-Date).ToUniversalTime().ToString("o")
    platform = "windows-amd64"
    product = "AIP Human-AI Collaborative Coding Tool"
    upstream = [ordered]@{
        project = "DeepSeek-Reasonix"
        license = "MIT"
    }
    tools = [ordered]@{
        go = (& $go version).Trim()
        wails = (& $wails version).Trim()
        pnpm = (& pnpm --version).Trim()
    }
    payload = $payload
    portable_archive = $archive
    verification = [ordered]@{
        desktop_product_metadata = "passed"
        portable_payload_hashes = "passed"
        upstream_updates_disabled = "AIP product policy; no upstream update endpoint is enabled"
    }
} | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath (Join-Path $outputRoot "build-manifest.json") -Encoding utf8

$checksums = @($payload + $archive | ForEach-Object { "$($_.sha256)  $($_.path)" })
$checksums | Set-Content -LiteralPath (Join-Path $outputRoot "SHA256SUMS.txt") -Encoding ascii

Write-Host "AIP package built: $outputRoot"
Write-Host "Portable archive: $archivePath"
