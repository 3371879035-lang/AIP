[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidateSet("start", "status", "stop")]
    [string]$Action,

    [Parameter(Mandatory)]
    [string]$LabRoot,

    [ValidateRange(1024, 65535)]
    [int]$Port = 11435,

    [string]$OllamaExe = ""
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

Import-Module (Join-Path $PSScriptRoot "AIPModelLab.psm1") -Force

function Resolve-OllamaExecutable {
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
    return $null
}

function Get-OllamaLabManifestPath {
    param([string]$Root, [int]$ListenPort)

    return Join-Path (Join-Path $Root "services") "ollama-server-$ListenPort.json"
}

function Get-OllamaLabLiveLogRecord {
    param([string]$Path)

    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        return $null
    }
    $item = Get-Item -LiteralPath $Path
    return [pscustomobject]@{
        Path = $item.FullName
        Bytes = $item.Length
        SHA256 = $null
        HashStatus = "deferred-while-writer-active"
    }
}

function Write-OllamaLabResult {
    param([string]$ServicesRoot, [hashtable]$Value)

    New-Item -ItemType Directory -Force -Path $ServicesRoot | Out-Null
    $path = Join-Path $ServicesRoot ("ollama-$($Value.action)-$($Value.port)-$([DateTime]::UtcNow.ToString('yyyyMMddTHHmmssfffZ')).json")
    Write-AIPModelLabJson -Path $path -Value $Value | Out-Null
    Write-Output $path
}

function Get-OllamaLabListeningProcessId {
    param([int]$ListenPort)

    $command = Get-Command "Get-NetTCPConnection" -ErrorAction SilentlyContinue
    if (-not $command) {
        return $null
    }
    $listener = Get-NetTCPConnection -State Listen -LocalPort $ListenPort -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($listener) {
        return [int]$listener.OwningProcess
    }
    return $null
}

function Invoke-OllamaLabHealth {
    param([int]$ListenPort, [int]$TimeoutSeconds = 3)

    return Invoke-RestMethod -Method Get -Uri "http://127.0.0.1:$ListenPort/api/version" -TimeoutSec $TimeoutSeconds
}

$absoluteLabRoot = Assert-AIPModelLabAbsolutePath -Path $LabRoot -Name "LabRoot"
$servicesRoot = Join-Path $absoluteLabRoot "services"
$manifestPath = Get-OllamaLabManifestPath -Root $absoluteLabRoot -ListenPort $Port
$exe = Resolve-OllamaExecutable -RequestedPath $OllamaExe

if (-not $exe) {
    $result = [ordered]@{
        schema_version = "aip-model-lab/ollama-server/v1"
        action = $Action
        classification = "ollama-not-installed"
        port = $Port
        endpoint = "http://127.0.0.1:$Port"
        recorded_at = Get-AIPModelLabUtcNow
    }
    Write-OllamaLabResult -ServicesRoot $servicesRoot -Value $result
    exit 2
}

if ($Action -eq "status") {
    $manifest = if (Test-Path -LiteralPath $manifestPath) { Read-AIPModelLabJson -Path $manifestPath } else { $null }
    $listenerProcessId = Get-OllamaLabListeningProcessId -ListenPort $Port
    $health = $null
    $healthError = ""
    if ($listenerProcessId) {
        try {
            $health = Invoke-OllamaLabHealth -ListenPort $Port
        } catch {
            $healthError = $_.Exception.Message
        }
    }
    $result = [ordered]@{
        schema_version = "aip-model-lab/ollama-server/v1"
        action = "status"
        classification = if ($listenerProcessId -and $health) { "running" } elseif ($listenerProcessId) { "listener-unhealthy" } else { "stopped" }
        port = $Port
        endpoint = "http://127.0.0.1:$Port"
        listener_pid = $listenerProcessId
        manifest_present = [bool]$manifest
        health = $health
        health_error = $healthError
        recorded_at = Get-AIPModelLabUtcNow
    }
    Write-OllamaLabResult -ServicesRoot $servicesRoot -Value $result
    exit 0
}

if ($Action -eq "stop") {
    if (-not (Test-Path -LiteralPath $manifestPath)) {
        $result = [ordered]@{
            schema_version = "aip-model-lab/ollama-server/v1"
            action = "stop"
            classification = "no-lab-server-manifest"
            port = $Port
            recorded_at = Get-AIPModelLabUtcNow
        }
        Write-OllamaLabResult -ServicesRoot $servicesRoot -Value $result
        exit 0
    }

    $manifest = Read-AIPModelLabJson -Path $manifestPath
    $process = Get-Process -Id ([int]$manifest.pid) -ErrorAction SilentlyContinue
    if (-not $process) {
        $result = [ordered]@{
            schema_version = "aip-model-lab/ollama-server/v1"
            action = "stop"
            classification = "stale-lab-server-manifest"
            port = $Port
            pid = $manifest.pid
            recorded_at = Get-AIPModelLabUtcNow
        }
        Write-OllamaLabResult -ServicesRoot $servicesRoot -Value $result
        exit 0
    }
    if ($process.ProcessName -ne "ollama") {
        throw "refusing to stop non-Ollama process $($process.ProcessName) with lab PID $($manifest.pid)"
    }
    Stop-Process -Id $process.Id -ErrorAction Stop
    $result = [ordered]@{
        schema_version = "aip-model-lab/ollama-server/v1"
        action = "stop"
        classification = "stopped-lab-server"
        port = $Port
        pid = $process.Id
        recorded_at = Get-AIPModelLabUtcNow
    }
    Write-OllamaLabResult -ServicesRoot $servicesRoot -Value $result
    exit 0
}

$existingListener = Get-OllamaLabListeningProcessId -ListenPort $Port
if ($existingListener) {
    $result = [ordered]@{
        schema_version = "aip-model-lab/ollama-server/v1"
        action = "start"
        classification = "port-occupied"
        port = $Port
        listener_pid = $existingListener
        recorded_at = Get-AIPModelLabUtcNow
    }
    Write-OllamaLabResult -ServicesRoot $servicesRoot -Value $result
    exit 3
}

$logRoot = Join-Path $servicesRoot "ollama-$Port"
New-Item -ItemType Directory -Force -Path $logRoot | Out-Null
$stdoutPath = Join-Path $logRoot "ollama.stdout.log"
$stderrPath = Join-Path $logRoot "ollama.stderr.log"
$names = @("OLLAMA_HOST", "OLLAMA_MODELS", "OLLAMA_MAX_LOADED_MODELS", "OLLAMA_NUM_PARALLEL", "OLLAMA_KEEP_ALIVE")
$previous = @{}
foreach ($name in $names) {
    $previous[$name] = [Environment]::GetEnvironmentVariable($name, "Process")
}

try {
    $env:OLLAMA_HOST = "127.0.0.1:$Port"
    $env:OLLAMA_MODELS = Join-Path $absoluteLabRoot "models"
    $env:OLLAMA_MAX_LOADED_MODELS = "1"
    $env:OLLAMA_NUM_PARALLEL = "1"
    $env:OLLAMA_KEEP_ALIVE = "0"
    $process = Start-Process -FilePath $exe -ArgumentList "serve" -WindowStyle Hidden -PassThru -RedirectStandardOutput $stdoutPath -RedirectStandardError $stderrPath
} finally {
    foreach ($name in $names) {
        [Environment]::SetEnvironmentVariable($name, $previous[$name], "Process")
    }
}

$deadline = [DateTime]::UtcNow.AddSeconds(60)
$health = $null
$healthError = ""
while ([DateTime]::UtcNow -lt $deadline) {
    try {
        $health = Invoke-OllamaLabHealth -ListenPort $Port
        break
    } catch {
        $healthError = $_.Exception.Message
        Start-Sleep -Seconds 1
    }
}

if (-not $health) {
    $owned = Get-Process -Id $process.Id -ErrorAction SilentlyContinue
    if ($owned -and $owned.ProcessName -eq "ollama") {
        Stop-Process -Id $owned.Id -ErrorAction SilentlyContinue
    }
    $result = [ordered]@{
        schema_version = "aip-model-lab/ollama-server/v1"
        action = "start"
        classification = "server-start-failed"
        port = $Port
        pid = $process.Id
        health_error = $healthError
        stdout = Get-AIPModelLabFileRecord -Path $stdoutPath
        stderr = Get-AIPModelLabFileRecord -Path $stderrPath
        recorded_at = Get-AIPModelLabUtcNow
    }
    Write-OllamaLabResult -ServicesRoot $servicesRoot -Value $result
    exit 1
}

$manifest = [ordered]@{
    schema_version = "aip-model-lab/ollama-server/v1"
    state = "running"
    pid = $process.Id
    executable = Get-AIPModelLabFileRecord -Path $exe
    endpoint = "http://127.0.0.1:$Port"
    port = $Port
    model_root = Join-Path $absoluteLabRoot "models"
    configured_environment = [ordered]@{
        OLLAMA_HOST = "127.0.0.1:$Port"
        OLLAMA_MODELS = Join-Path $absoluteLabRoot "models"
        OLLAMA_MAX_LOADED_MODELS = "1"
        OLLAMA_NUM_PARALLEL = "1"
        OLLAMA_KEEP_ALIVE = "0"
    }
    version = $health
    stdout = Get-OllamaLabLiveLogRecord -Path $stdoutPath
    stderr = Get-OllamaLabLiveLogRecord -Path $stderrPath
    started_at = Get-AIPModelLabUtcNow
}
Write-AIPModelLabJson -Path $manifestPath -Value $manifest | Out-Null
Write-Output $manifestPath
