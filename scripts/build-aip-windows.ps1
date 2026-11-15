param(
    [string]$Version = "dev",
    [string]$OutputRoot = "",
    [string]$ElectronRoot = $env:AIP_ELECTRON_ROOT
)

$ErrorActionPreference = "Stop"
$Root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
if (!$ElectronRoot) { $ElectronRoot = Join-Path $Root 'desktop\electron\node_modules\electron\dist' }
$ElectronVersion = (Get-Content -LiteralPath (Join-Path $Root 'desktop\electron\package.json') -Raw | ConvertFrom-Json).devDependencies.electron
if (!(Test-Path -LiteralPath (Join-Path $ElectronRoot 'electron.exe')) -or
    !(Test-Path -LiteralPath (Join-Path $ElectronRoot 'version')) -or
    (Get-Content -LiteralPath (Join-Path $ElectronRoot 'version') -Raw).Trim() -ne $ElectronVersion) {
    throw "Electron $ElectronVersion is required; install desktop/electron dependencies or set AIP_ELECTRON_ROOT"
}
$Revision = (git -C $Root rev-parse HEAD).Trim()
if ($LASTEXITCODE -ne 0) { throw "Cannot identify the source revision" }
$Changes = git -C $Root status --porcelain --untracked-files=normal
if ($LASTEXITCODE -ne 0) { throw "Cannot inspect the source revision" }
if ($Changes) { $Revision += "+dirty" }
if (-not $OutputRoot) {
    $OutputRoot = Join-Path $Root ("artifacts\AIP-{0}-windows-amd64" -f $Version)
}
$OutputRoot = [System.IO.Path]::GetFullPath($OutputRoot)
if ((Test-Path -LiteralPath $OutputRoot) -and @(Get-ChildItem -LiteralPath $OutputRoot -Force).Count -gt 0) {
    throw "Build output must be empty; refusing to package stale files: $OutputRoot"
}
New-Item -ItemType Directory -Force -Path $OutputRoot | Out-Null
$BinRoot = Join-Path $OutputRoot "bin"
New-Item -ItemType Directory -Force -Path $BinRoot | Out-Null

$Go = if ($env:AIP_GO) { $env:AIP_GO } else { "go" }
$Ldflags = "-s -w -X main.version=$Version -X main.revision=$Revision"

& $Go build -trimpath -ldflags $Ldflags -o (Join-Path $BinRoot "aip.exe") (Join-Path $Root "cmd\aip")
if ($LASTEXITCODE -ne 0) { throw "AIP CLI build failed with exit code $LASTEXITCODE" }
& $Go build -trimpath -ldflags '-s -w' -o (Join-Path $BinRoot 'aip-execution.exe') (Join-Path $Root 'cmd\aip-execution')
if ($LASTEXITCODE -ne 0) { throw "AIP execution worker build failed with exit code $LASTEXITCODE" }
Push-Location (Join-Path $Root "desktop")
try {
    & $Go build -trimpath -tags production -ldflags "-s -w -H windowsgui -X main.version=$Version" -o (Join-Path $OutputRoot "AIP.exe") .\cmd\aip-desktop
    if ($LASTEXITCODE -ne 0) { throw "AIP Desktop build failed with exit code $LASTEXITCODE" }
} finally {
    Pop-Location
}

$DesktopRoot = Join-Path $OutputRoot 'desktop'
New-Item -ItemType Directory -Path $DesktopRoot | Out-Null
Get-ChildItem -LiteralPath $ElectronRoot -Force | Copy-Item -Destination $DesktopRoot -Recurse
Rename-Item -LiteralPath (Join-Path $DesktopRoot 'electron.exe') -NewName 'AIPDesktop.exe'
$ShellRoot = Join-Path $DesktopRoot 'resources\app'
New-Item -ItemType Directory -Force -Path $ShellRoot | Out-Null
foreach ($Name in @('main.cjs', 'preload.cjs', 'host.cjs', 'package.json', 'LICENSE.DeepSeek-Harness')) {
    Copy-Item -LiteralPath (Join-Path $Root "desktop\electron\$Name") -Destination $ShellRoot
}
Copy-Item -LiteralPath (Join-Path $Root 'desktop\cmd\aip-desktop\frontend\dist') -Destination (Join-Path $ShellRoot 'frontend') -Recurse

foreach ($name in @("README.md", "README.zh-CN.md", "LICENSE", "OPEN_SOURCE_NOTICES.md")) {
    $source = Join-Path $Root $name
    if (Test-Path -LiteralPath $source) {
        Copy-Item -LiteralPath $source -Destination (Join-Path $OutputRoot $name) -Force
    }
}

$Files = Get-ChildItem -LiteralPath $OutputRoot -File -Recurse | Sort-Object FullName | ForEach-Object {
    [ordered]@{
        name = [System.IO.Path]::GetRelativePath($OutputRoot, $_.FullName).Replace("\", "/")
        size = $_.Length
        sha256 = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    }
}
$Manifest = [ordered]@{
    product = "AIP"
    version = $Version
    revision = $Revision
    platform = "windows-amd64"
    desktopRuntime = [ordered]@{ name = 'Electron'; version = $ElectronVersion }
    entries = [ordered]@{ desktop = "AIP.exe"; cli = "bin/aip.exe"; worker = 'bin/aip-execution.exe' }
    files = @($Files)
}
$Manifest | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $OutputRoot "manifest.json") -Encoding utf8NoBOM
Write-Output $OutputRoot
