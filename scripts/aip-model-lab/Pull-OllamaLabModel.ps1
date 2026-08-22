[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [string]$Model,

    [Parameter(Mandatory)]
    [string]$LabRoot,

    [ValidateRange(1024, 65535)]
    [int]$Port = 11435,

    [ValidateRange(1, 60)]
    [int]$MaxMinutes = 20,

    [string]$OllamaExe = ""
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

Import-Module (Join-Path $PSScriptRoot "AIPModelLab.psm1") -Force

function Resolve-AIPModelLabOllamaExecutable {
    param([string]$RequestedPath)

    if (-not [string]::IsNullOrWhiteSpace($RequestedPath)) {
        $candidate = Assert-AIPModelLabAbsolutePath -Path $RequestedPath -Name "OllamaExe"
        if (-not (Test-Path -LiteralPath $candidate -PathType Leaf)) {
            throw "Ollama executable does not exist: $candidate"
        }
        return $candidate
    }

    $command = Get-Command "ollama.exe" -ErrorAction SilentlyContinue
    if (-not $command) {
        $command = Get-Command "ollama" -ErrorAction SilentlyContinue
    }
    if ($command) {
        return $command.Source
    }

    $defaultPath = Join-Path $env:LOCALAPPDATA "Programs\Ollama\ollama.exe"
    if (Test-Path -LiteralPath $defaultPath -PathType Leaf) {
        return $defaultPath
    }
    throw "Ollama executable is not installed"
}

$absoluteLabRoot = Assert-AIPModelLabAbsolutePath -Path $LabRoot -Name "LabRoot"
$modelName = $Model.Trim()
if ([string]::IsNullOrWhiteSpace($modelName) -or $modelName -match '[\r\n\x00-\x1F]') {
    throw "Model must be a single-line identifier"
}
$serverManifestPath = Join-Path (Join-Path $absoluteLabRoot "services") "ollama-server-$Port.json"
if (-not (Test-Path -LiteralPath $serverManifestPath -PathType Leaf)) {
    throw "lab Ollama server manifest is required: $serverManifestPath"
}
$serverManifest = Read-AIPModelLabJson -Path $serverManifestPath
if ($serverManifest.state -ne "running") {
    throw "lab Ollama server is not marked running"
}

$run = New-AIPModelLabRun -LabRoot $absoluteLabRoot -ModelTag $modelName -Backend "ollama"
$executable = Resolve-AIPModelLabOllamaExecutable -RequestedPath $OllamaExe
$stdoutPath = Join-Path $run.Logs "ollama-pull.stdout.log"
$stderrPath = Join-Path $run.Logs "ollama-pull.stderr.log"
$previousHost = [Environment]::GetEnvironmentVariable("OLLAMA_HOST", "Process")
$previousModels = [Environment]::GetEnvironmentVariable("OLLAMA_MODELS", "Process")
$startedAt = Get-AIPModelLabUtcNow
$stopwatch = [System.Diagnostics.Stopwatch]::StartNew()
$termination = "child-exited"

try {
    [Environment]::SetEnvironmentVariable("OLLAMA_HOST", "127.0.0.1:$Port", "Process")
    [Environment]::SetEnvironmentVariable("OLLAMA_MODELS", (Join-Path $absoluteLabRoot "models"), "Process")
    $process = Start-Process -FilePath $executable -ArgumentList ("pull " + $modelName) -WorkingDirectory $run.Root -PassThru -WindowStyle Hidden -RedirectStandardOutput $stdoutPath -RedirectStandardError $stderrPath
} finally {
    [Environment]::SetEnvironmentVariable("OLLAMA_HOST", $previousHost, "Process")
    [Environment]::SetEnvironmentVariable("OLLAMA_MODELS", $previousModels, "Process")
}

$deadline = [DateTime]::UtcNow.AddMinutes($MaxMinutes)
while (-not $process.HasExited) {
    Start-Sleep -Seconds 2
    $process.Refresh()
    if ([DateTime]::UtcNow -ge $deadline) {
        $termination = "timeout-total"
        Stop-Process -Id $process.Id -ErrorAction SilentlyContinue
        break
    }
}
$process.WaitForExit()
$stopwatch.Stop()
$process.Refresh()
$exitCode = $null
try {
    $exitCode = [int]$process.ExitCode
} catch {
    $exitCode = $null
}

$receipt = [ordered]@{
    schema_version = "aip-model-lab/ollama-pull/v1"
    run_id = $run.RunId
    model = $modelName
    endpoint = "http://127.0.0.1:$Port"
    executable = Get-AIPModelLabFileRecord -Path $executable
    server_manifest = Get-AIPModelLabFileRecord -Path $serverManifestPath
    termination = $termination
    exit_code = $exitCode
    elapsed_ms = [int64][Math]::Round($stopwatch.Elapsed.TotalMilliseconds)
    stdout = Get-AIPModelLabFileRecord -Path $stdoutPath
    stderr = Get-AIPModelLabFileRecord -Path $stderrPath
    recorded_at = Get-AIPModelLabUtcNow
}
$receiptPath = Write-AIPModelLabJson -Path (Join-Path $run.Evidence "ollama-pull-receipt.json") -Value $receipt
Write-Output $receiptPath
