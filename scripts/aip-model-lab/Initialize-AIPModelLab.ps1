[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [string]$LabRoot,

    [Parameter(Mandatory)]
    [string]$AIPBinary
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

Import-Module (Join-Path $PSScriptRoot "AIPModelLab.psm1") -Force

$absoluteLabRoot = Assert-AIPModelLabAbsolutePath -Path $LabRoot -Name "LabRoot"
$absoluteBinary = Assert-AIPModelLabAbsolutePath -Path $AIPBinary -Name "AIPBinary"
if (-not (Test-Path -LiteralPath $absoluteBinary -PathType Leaf)) {
    throw "AIPBinary does not exist: $absoluteBinary"
}

foreach ($name in @("models", "runs", "reports", "services")) {
    New-Item -ItemType Directory -Force -Path (Join-Path $absoluteLabRoot $name) | Out-Null
}

$manifest = [ordered]@{
    schema_version = "aip-model-lab/v1"
    initialized_at = Get-AIPModelLabUtcNow
    lab_root = $absoluteLabRoot
    aip_binary = Get-AIPModelLabFileRecord -Path $absoluteBinary
    system = Get-AIPModelLabSystemSummary
}
$path = Write-AIPModelLabJson -Path (Join-Path $absoluteLabRoot "lab-manifest.json") -Value $manifest
Write-Host "AIP model lab initialized: $path"
