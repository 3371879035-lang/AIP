param(
    [string]$Version = "dev",
    [string]$OutputRoot = ""
)

$ErrorActionPreference = "Stop"
$Root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$Revision = (git -C $Root rev-parse HEAD).Trim()
if (-not $OutputRoot) {
    $OutputRoot = Join-Path $Root ("artifacts\AIP-{0}-windows-amd64" -f $Version)
}
$OutputRoot = [System.IO.Path]::GetFullPath($OutputRoot)
New-Item -ItemType Directory -Force -Path $OutputRoot | Out-Null
$BinRoot = Join-Path $OutputRoot "bin"
New-Item -ItemType Directory -Force -Path $BinRoot | Out-Null

$Go = if ($env:AIP_GO) { $env:AIP_GO } else { "go" }
$Ldflags = "-s -w -X main.version=$Version -X main.revision=$Revision"

& $Go build -trimpath -ldflags $Ldflags -o (Join-Path $BinRoot "aip.exe") (Join-Path $Root "cmd\aip")
Push-Location (Join-Path $Root "desktop")
try {
    & $Go build -trimpath -ldflags "-s -w -X main.version=$Version" -o (Join-Path $OutputRoot "AIP.exe") .\cmd\aip-desktop
} finally {
    Pop-Location
}

foreach ($name in @("LICENSE", "OPEN_SOURCE_NOTICES.md")) {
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
    entries = [ordered]@{ desktop = "AIP.exe"; cli = "bin/aip.exe" }
    files = @($Files)
}
$Manifest | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $OutputRoot "manifest.json") -Encoding utf8NoBOM
Write-Output $OutputRoot
