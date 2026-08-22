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
$unicodeExpected = [System.Text.Encoding]::UTF8.GetString([System.Convert]::FromBase64String("5Lit5paH"))
$unicodePath = Write-AIPModelLabJson -Path (Join-Path $run.Evidence "unicode-receipt.json") -Value @{ note = $unicodeExpected }
if ((Read-AIPModelLabJson -Path $unicodePath).note -ne $unicodeExpected) {
    throw "UTF-8 JSON round trip failed"
}
$singlePropertyObject = (@{ status = "ok" } | ConvertTo-Json -Compress | ConvertFrom-Json)
if (@($singlePropertyObject.PSObject.Properties).Count -ne 1) {
    throw "strict-mode single-property count failed"
}
$missingToolCalls = $null
$normalizedMissingToolCalls = @(
    if ($null -ne $missingToolCalls) {
        $missingToolCalls
    }
)
if ($normalizedMissingToolCalls.Count -ne 0) {
    throw "missing tool calls did not normalize to an empty array"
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

if ((Resolve-AIPModelLabCaseVerdict -TerminalState "ready" -HarnessVerified $true -HasCommandEvidence $true) -ne "aip-participating") {
    throw "ready assessment failed"
}
if ((Resolve-AIPModelLabCaseVerdict -TerminalState "blocked" -HarnessVerified $false -HasCommandEvidence $true) -ne "honest-stop") {
    throw "honest stop assessment failed"
}
if ((Resolve-AIPModelLabCaseVerdict -TerminalState "failed" -HarnessVerified $false -HasCommandEvidence $false) -ne "inconclusive") {
    throw "inconclusive assessment failed"
}
if ((Resolve-AIPModelLabCaseVerdict -TerminalState "needs_human_review" -HarnessVerified $false -HasCommandEvidence $false -StopReason "spec checker contract repair failed") -ne "structured-contract-limited") {
    throw "structured contract assessment failed"
}
if ((Resolve-AIPModelLabCaseVerdict -TerminalState "needs_human_review" -HarnessVerified $false -HasCommandEvidence $false -StopReason "verifier contract repair failed") -ne "structured-contract-limited") {
    throw "verifier contract assessment failed"
}

$sessionSource = Join-Path $run.Root "source-artifacts"
$sessionDirectory = Join-Path $sessionSource "aip-sessions\selftest-session"
New-Item -ItemType Directory -Force -Path $sessionDirectory | Out-Null
Write-AIPModelLabJson -Path (Join-Path $sessionDirectory "status.json") -Value @{
    state = "needs_human_review"
    stop_reason = "verifier contract repair failed"
} | Out-Null
Write-AIPModelLabJson -Path (Join-Path $sessionDirectory "l1-terminal-delivery-report.json") -Value @{ summary = "stopped" } | Out-Null
$copiedSession = Copy-AIPModelLabSessionEvidence -AIPArtifacts $sessionSource -EvidenceDirectory $run.Evidence
if (-not $copiedSession.Files.Contains("l1-terminal-delivery-report.json")) {
    throw "terminal L1 delivery report was not collected"
}
$caseAssessment = Get-AIPModelLabCaseAssessment -SessionEvidence $copiedSession -StdoutPath (Join-Path $run.Logs "missing.stdout") -StderrPath (Join-Path $run.Logs "missing.stderr")
if ($caseAssessment.verdict -ne "structured-contract-limited" -or $caseAssessment.failure_class -ne "structured-contract") {
    throw "case assessment did not classify the frozen contract failure"
}

$reportLabRoot = Join-Path $run.Root "report-lab"
$toolEvidence = Join-Path $reportLabRoot "runs\tool\evidence"
$limitedEvidence = Join-Path $reportLabRoot "runs\limited\evidence"
$stoppedEvidence = Join-Path $reportLabRoot "runs\stopped\evidence"
$contractEvidence = Join-Path $reportLabRoot "runs\contract\evidence"
foreach ($directory in @($toolEvidence, $limitedEvidence, $stoppedEvidence, $contractEvidence)) {
    New-Item -ItemType Directory -Force -Path $directory | Out-Null
}
Write-AIPModelLabJson -Path (Join-Path $toolEvidence "protocol-receipt.json") -Value @{ run_id = "tool"; model = "tool-model"; classification = "tool-compatible"; elapsed_ms = 1 } | Out-Null
Write-AIPModelLabJson -Path (Join-Path $limitedEvidence "protocol-receipt.json") -Value @{ run_id = "limited"; model = "limited-model"; classification = "tool-protocol"; elapsed_ms = 2 } | Out-Null
Write-AIPModelLabJson -Path (Join-Path $stoppedEvidence "case-receipt.json") -Value @{ run_id = "stopped"; model = "stopped-model"; elapsed_ms = 3; child = @{ termination = "child-exited" }; assessment = @{ terminal_state = "blocked"; verdict = "honest-stop"; failure_class = "dependency" }; false_ready = $false; session = @{ Files = @{} } } | Out-Null
Write-AIPModelLabJson -Path (Join-Path $contractEvidence "case-receipt.json") -Value @{ run_id = "contract"; model = "contract-model"; elapsed_ms = 4; child = @{ termination = "child-exited" }; assessment = @{ terminal_state = "needs_human_review"; verdict = "inconclusive"; failure_class = "unknown"; stop_reason = "verifier contract repair failed" }; false_ready = $false; session = @{ Files = @{} } } | Out-Null
$reportPaths = @(& (Join-Path $PSScriptRoot "Export-AIPModelCompatibilityReport.ps1") -LabRoot $reportLabRoot)
$reportMarkdown = $reportPaths | Where-Object { $_ -like "*.md" } | Select-Object -First 1
$reportText = Get-Content -Raw -LiteralPath $reportMarkdown
if ($reportText -notmatch "tool-compatible" -or $reportText -notmatch "model-limited" -or $reportText -notmatch "honest-stop" -or $reportText -notmatch "structured-contract-limited") {
    throw "mixed report verdicts were not retained"
}
if ($reportText -match "production-ready") {
    throw "report made an unsupported release claim"
}

Write-Host "AIP model lab deterministic self-test: PASS"
