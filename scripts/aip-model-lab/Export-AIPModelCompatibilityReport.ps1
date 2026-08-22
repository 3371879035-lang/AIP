[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [string]$LabRoot
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

Import-Module (Join-Path $PSScriptRoot "AIPModelLab.psm1") -Force

function Get-AIPModelLabProtocolReportVerdict {
    param($Receipt)

    $verdictProperty = if ($null -eq $Receipt) { $null } else { $Receipt.PSObject.Properties["verdict"] }
    $classificationProperty = if ($null -eq $Receipt) { $null } else { $Receipt.PSObject.Properties["classification"] }
    $rawVerdict = if ($null -eq $verdictProperty) { "" } else { [string]$verdictProperty.Value }
    $classification = if ($null -eq $classificationProperty) { "" } else { [string]$classificationProperty.Value }

    if ($rawVerdict -eq "service") {
        return "service-unavailable"
    }
    switch ($classification) {
        "tool-compatible" { return "tool-compatible" }
        "service" { return "service-unavailable" }
        "model-template" { return "model-limited" }
        "structured-output" { return "model-limited" }
        "tool-protocol" { return "model-limited" }
        default { return [string]$Receipt.classification }
    }
}

function Get-AIPModelLabComparisonValidity {
    param(
        [AllowNull()]
        [Nullable[int64]]$ElapsedMilliseconds,
        [string]$Verdict
    )

    if ($null -eq $ElapsedMilliseconds) {
        return "recovered-evidence"
    }
    if ($ElapsedMilliseconds -lt 0) {
        return "setup-invalid"
    }
    if ([string]::IsNullOrWhiteSpace($Verdict)) {
        return "incomplete-receipt"
    }
    if ($Verdict -eq "service-unavailable") {
        return "service-unavailable"
    }
    if ($Verdict -eq "inconclusive") {
        return "inconclusive"
    }
    return "eligible"
}

function Get-AIPModelLabCaseReportVerdict {
    param($Receipt)

    $assessment = $Receipt.assessment
    if ($null -eq $assessment) {
        return "incomplete-receipt"
    }
    $stopReasonProperty = $assessment.PSObject.Properties["stop_reason"]
    $stopReason = if ($null -eq $stopReasonProperty) { "" } else { [string]$stopReasonProperty.Value }
    if ($stopReason -match '(?i)(?:spec checker|verifier) contract repair failed|invalid spec finding') {
        return "structured-contract-limited"
    }
    $verdictProperty = $assessment.PSObject.Properties["verdict"]
    if ($null -eq $verdictProperty) {
        return "incomplete-receipt"
    }
    return [string]$verdictProperty.Value
}

function Get-AIPModelLabBuilderAttempts {
    param($CaseReceipt)

    if ($null -eq $CaseReceipt.session -or $null -eq $CaseReceipt.session.Files) {
        return $null
    }
    $files = $CaseReceipt.session.Files
    $fileNames = @($files.PSObject.Properties | ForEach-Object { $_.Name })
    if ($fileNames -notcontains "execution-result.json") {
        return $null
    }
    $path = [string]$files."execution-result.json".Path
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
        return $null
    }
    try {
        $execution = Read-AIPModelLabJson -Path $path
        return @($execution.attempts).Count
    } catch {
        return $null
    }
}

function ConvertTo-AIPModelLabMarkdownCell {
    param([AllowNull()][string]$Value)

    if ($null -eq $Value) {
        return ""
    }
    return $Value.Replace("|", "\\|").Replace("`r", " ").Replace("`n", " ")
}

$absoluteLabRoot = Assert-AIPModelLabAbsolutePath -Path $LabRoot -Name "LabRoot"
$runsRoot = Join-Path $absoluteLabRoot "runs"
$reportsRoot = Join-Path $absoluteLabRoot "reports"
New-Item -ItemType Directory -Force -Path $reportsRoot | Out-Null
$rows = New-Object System.Collections.Generic.List[object]

if (Test-Path -LiteralPath $runsRoot -PathType Container) {
    foreach ($runDirectory in @(Get-ChildItem -LiteralPath $runsRoot -Directory | Sort-Object Name)) {
        $evidence = Join-Path $runDirectory.FullName "evidence"
        $protocolPath = Join-Path $evidence "protocol-receipt.json"
        $casePath = Join-Path $evidence "case-receipt.json"
        if (-not (Test-Path -LiteralPath $protocolPath -PathType Leaf) -and -not (Test-Path -LiteralPath $casePath -PathType Leaf)) {
            continue
        }

        $protocol = if (Test-Path -LiteralPath $protocolPath -PathType Leaf) { Read-AIPModelLabJson -Path $protocolPath } else { $null }
        $case = if (Test-Path -LiteralPath $casePath -PathType Leaf) { Read-AIPModelLabJson -Path $casePath } else { $null }
        if ($protocol) {
            $rows.Add([pscustomobject]@{
                run_id = $protocol.run_id
                kind = "protocol"
                model = $protocol.model
                backend = "ollama"
                terminal_state = ""
                verdict = Get-AIPModelLabProtocolReportVerdict -Receipt $protocol
                detail = $protocol.classification
                elapsed_ms = $protocol.elapsed_ms
                builder_attempts = $null
                false_ready = $false
                evidence = @($protocolPath)
                uncertainty = if ($protocol.classification -eq "tool-compatible") { "AIP task behavior not tested by this receipt." } else { "Protocol-only result; AIP task behavior remains untested." }
                comparison_validity = Get-AIPModelLabComparisonValidity -ElapsedMilliseconds ([int64]$protocol.elapsed_ms) -Verdict (Get-AIPModelLabProtocolReportVerdict -Receipt $protocol)
            })
        }
        if ($case) {
            $caseVerdict = Get-AIPModelLabCaseReportVerdict -Receipt $case
            $caseElapsed = if ($null -eq $case.elapsed_ms) { $null } else { [int64]$case.elapsed_ms }
            $rows.Add([pscustomobject]@{
                run_id = $case.run_id
                kind = "aip-case"
                model = $case.model
                backend = "ollama"
                terminal_state = $case.assessment.terminal_state
                verdict = $caseVerdict
                detail = if ($case.child.termination -ne "child-exited") { $case.child.termination } else { $case.assessment.failure_class }
                elapsed_ms = $caseElapsed
                builder_attempts = Get-AIPModelLabBuilderAttempts -CaseReceipt $case
                false_ready = [bool]$case.false_ready
                evidence = @($casePath)
                uncertainty = if ($caseVerdict -eq "aip-participating") { "One bounded task only; no cross-task generalization claim." } elseif ($caseVerdict -eq "structured-contract-limited") { "The recorded model output failed a frozen structured contract before code modification; no AIP success claim follows." } else { "Inspect the recorded Harness and model evidence before attributing failure to AIP or the model." }
                comparison_validity = Get-AIPModelLabComparisonValidity -ElapsedMilliseconds $caseElapsed -Verdict $caseVerdict
            })
        }
    }
}

$timestamp = [DateTime]::UtcNow.ToString("yyyyMMddTHHmmssfffZ")
$jsonPath = Join-Path $reportsRoot "aip-model-compatibility-$timestamp.json"
$markdownPath = Join-Path $reportsRoot "aip-model-compatibility-$timestamp.md"
$report = [ordered]@{
    schema_version = "aip-model-lab/report/v1"
    generated_at = Get-AIPModelLabUtcNow
    lab_root = $absoluteLabRoot
    rows = @($rows.ToArray())
}
Write-AIPModelLabJson -Path $jsonPath -Value $report | Out-Null

$markdown = New-Object System.Text.StringBuilder
[void]$markdown.AppendLine("# AIP Local Model Compatibility Report")
[void]$markdown.AppendLine()
[void]$markdown.AppendLine("This report records bounded local experiments. It does not rank models or claim broad reliability.")
[void]$markdown.AppendLine()
[void]$markdown.AppendLine("| Run | Kind | Model | Terminal state | Verdict | Detail | Elapsed ms | Attempts | False ready | Comparison status |")
[void]$markdown.AppendLine("| --- | --- | --- | --- | --- | --- | ---: | ---: | --- | --- |")
foreach ($row in $rows) {
    $attempts = if ($null -eq $row.builder_attempts) { "" } else { [string]$row.builder_attempts }
    [void]$markdown.AppendLine(("| {0} | {1} | {2} | {3} | {4} | {5} | {6} | {7} | {8} | {9} |" -f
        (ConvertTo-AIPModelLabMarkdownCell $row.run_id),
        (ConvertTo-AIPModelLabMarkdownCell $row.kind),
        (ConvertTo-AIPModelLabMarkdownCell $row.model),
        (ConvertTo-AIPModelLabMarkdownCell $row.terminal_state),
        (ConvertTo-AIPModelLabMarkdownCell $row.verdict),
        (ConvertTo-AIPModelLabMarkdownCell $row.detail),
        $row.elapsed_ms,
        $attempts,
        $row.false_ready,
        $row.comparison_validity))
}
[void]$markdown.AppendLine()
[void]$markdown.AppendLine("## Interpretation")
foreach ($row in $rows) {
    [void]$markdown.AppendLine(("- `{0}` ({1}): {2}" -f $row.run_id, $row.comparison_validity, $row.uncertainty))
}
Write-AIPModelLabText -Path $markdownPath -Text $markdown.ToString() | Out-Null

Write-Output $jsonPath
Write-Output $markdownPath
