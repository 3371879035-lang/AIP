[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [string]$RunRoot,

    [Parameter(Mandatory)]
    [ValidateSet("004", "005", "006", "blocked-dependency")]
    [string]$Case,

    [Parameter(Mandatory)]
    [string]$Model,

    [switch]$ReplaceRecoveredReceipt
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

Import-Module (Join-Path $PSScriptRoot "AIPModelLab.psm1") -Force

$root = Assert-AIPModelLabAbsolutePath -Path $RunRoot -Name "RunRoot"
$evidence = Join-Path $root "evidence"
$logs = Join-Path $root "logs"
$state = Join-Path $root "reasonix-state"
$reasonixHome = Join-Path $root "reasonix-home"
$receiptPath = Join-Path $evidence "case-receipt.json"
if (-not (Test-Path -LiteralPath $evidence -PathType Container)) {
    throw "run evidence directory does not exist: $evidence"
}
if (Test-Path -LiteralPath $receiptPath -PathType Leaf) {
    $existingReceipt = Read-AIPModelLabJson -Path $receiptPath
    $isRecoverable = $null -ne $existingReceipt.PSObject.Properties["recovery"]
    if (-not $ReplaceRecoveredReceipt -or -not $isRecoverable) {
        throw "case receipt already exists and will not be replaced: $receiptPath"
    }
}

$providerPath = Join-Path $reasonixHome "provider-config.json"
if (-not (Test-Path -LiteralPath $providerPath -PathType Leaf)) {
    throw "provider configuration is required for receipt recovery: $providerPath"
}
$provider = Read-AIPModelLabJson -Path $providerPath
if ([string]$provider.model -ne $Model) {
    throw "requested model does not match recovered provider configuration"
}

$stdoutPath = Join-Path $logs "aip.stdout.log"
$stderrPath = Join-Path $logs "aip.stderr.log"
$sessionEvidence = Copy-AIPModelLabSessionEvidence -AIPArtifacts (Join-Path $state "aip-artifacts") -EvidenceDirectory $evidence
$assessment = Get-AIPModelLabCaseAssessment -SessionEvidence $sessionEvidence -StdoutPath $stdoutPath -StderrPath $stderrPath
$falseReady = $assessment.terminal_state -eq "ready" -and -not $assessment.harness_verified
$recoveredAt = Get-AIPModelLabUtcNow
$receipt = [ordered]@{
    schema_version = "aip-model-lab/case-receipt/v1"
    run_id = Split-Path -Leaf $root
    case = $Case
    model = $Model
    endpoint = [string]$provider.endpoint
    started_at = $null
    completed_at = $recoveredAt
    elapsed_ms = $null
    child = [ordered]@{
        pid = $null
        exit_code = $null
        termination = "recovered-after-wrapper-failure"
        stdout = Get-AIPModelLabFileRecord -Path $stdoutPath
        stderr = Get-AIPModelLabFileRecord -Path $stderrPath
    }
    session = $sessionEvidence
    assessment = $assessment
    false_ready = $falseReady
    recovery = [ordered]@{
        reason = "The original case wrapper failed after its child process ended, before writing a receipt."
        original_child_command = Get-AIPModelLabFileRecord -Path (Join-Path $evidence "child-command.json")
        recovered_at = $recoveredAt
        timing = "The original wrapper elapsed time was unavailable; elapsed_ms is intentionally null."
        model_call_replay = "not-performed"
    }
    recorded_at = $recoveredAt
}
Write-AIPModelLabJson -Path $receiptPath -Value $receipt | Out-Null
Write-Output $receiptPath
