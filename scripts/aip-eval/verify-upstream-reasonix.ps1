[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$ManifestPath
)

$ErrorActionPreference = "Stop"
$manifest = Get-Content -LiteralPath $ManifestPath -Raw | ConvertFrom-Json
if ($manifest.version -ne "aip.reasonix-baseline/v1" -or $manifest.commit -ne "34af76be31668b40a710e98e44c50a82ab9ff333") {
    throw "Unexpected Reasonix baseline identity."
}
if (-not (Test-Path -LiteralPath $manifest.binary)) {
    throw "Reasonix baseline binary is missing."
}
$actual = (Get-FileHash -LiteralPath $manifest.binary -Algorithm SHA256).Hash.ToLowerInvariant()
if ($actual -ne $manifest.sha256) {
    throw "Reasonix baseline binary hash mismatch."
}
Write-Output "verified $($manifest.commit) $actual"
