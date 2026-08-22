[CmdletBinding()]
param(
    [string]$LabRoot = (Join-Path $env:TEMP "aip-model-lab-selftest")
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

Import-Module (Join-Path $PSScriptRoot "AIPModelLab.psm1") -Force

$run = New-AIPModelLabRun -LabRoot $LabRoot -ModelTag "selftest:0" -Backend "test"
if (-not (Test-Path -LiteralPath $run.Root)) {
    throw "run root was not created"
}
if ($run.RunId -notmatch "^\d{8}T\d{6}\.\d{3}Z-[a-f0-9]{8}$") {
    throw "bad run id: $($run.RunId)"
}

$path = Write-AIPModelLabJson -Path (Join-Path $run.Evidence "receipt.json") -Value @{
    kind   = "selftest"
    state  = "ok"
    run_id = $run.RunId
}
if ((Read-AIPModelLabJson -Path $path).state -ne "ok") {
    throw "JSON round trip failed"
}
if ((Get-AIPModelLabSHA256 -Path $path) -notmatch "^[A-F0-9]{64}$") {
    throw "receipt hash missing"
}

if ((Resolve-AIPModelLabVerdict -ModelsOk $true -ChatOk $true -JsonOk $true -ToolOk $true).State -ne "tool-compatible") {
    throw "tool verdict failed"
}
if ((Resolve-AIPModelLabVerdict -ModelsOk $true -ChatOk $true -JsonOk $false -ToolOk $false).State -ne "structured-output") {
    throw "JSON verdict failed"
}
if ((Resolve-AIPModelLabVerdict -ModelsOk $false -ChatOk $false -JsonOk $false -ToolOk $false).State -ne "service") {
    throw "service verdict failed"
}

& (Join-Path $PSScriptRoot "New-ReasonixLocalProvider.ps1") -Home $run.Home -Model "qwen3:0.6b" -Port 11435
$toml = Get-Content -Raw (Join-Path $run.Home "config.toml")
if ($toml -notmatch [regex]::Escape('base_url = "http://127.0.0.1:11435/v1"')) {
    throw "loopback base URL missing"
}
if ($toml -match "deepseek|api\.deepseek|sk-|api_key_env") {
    throw "cloud credential leaked into isolated config"
}

$protocolShape = [pscustomobject]@{
    model = "selftest:0"
    endpoint = "http://127.0.0.1:11435/v1"
    models_ok = $true
    chat_ok = $true
    json_ok = $true
    tool_ok = $true
    classification = "tool-compatible"
    request_hashes = [pscustomobject]@{ models = "A" }
    response_hashes = [pscustomobject]@{ models = "B" }
    elapsed_ms = 1
}
if (-not (Test-AIPModelLabProtocolReceipt -Receipt $protocolShape)) {
    throw "protocol receipt shape failed"
}

Write-Host "AIP model lab deterministic self-test: PASS"
