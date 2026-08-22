Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

function Assert-AIPModelLabAbsolutePath {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)]
        [string]$Path,

        [Parameter(Mandatory)]
        [string]$Name
    )

    if ([string]::IsNullOrWhiteSpace($Path) -or -not [System.IO.Path]::IsPathRooted($Path)) {
        throw "$Name must be an absolute path: $Path"
    }
    return [System.IO.Path]::GetFullPath($Path)
}

function Get-AIPModelLabUtcNow {
    [CmdletBinding()]
    param()

    return [DateTime]::UtcNow.ToString("o")
}

function New-AIPModelLabRun {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)]
        [string]$LabRoot,

        [Parameter(Mandatory)]
        [string]$ModelTag,

        [Parameter(Mandatory)]
        [string]$Backend
    )

    $absoluteLabRoot = Assert-AIPModelLabAbsolutePath -Path $LabRoot -Name "LabRoot"
    $stamp = [DateTime]::UtcNow.ToString("yyyyMMddTHHmmss.fffZ")
    $suffix = -join ((1..8) | ForEach-Object { "{0:x}" -f (Get-Random -Maximum 16) })
    $runId = "$stamp-$suffix"
    $root = Join-Path $absoluteLabRoot (Join-Path "runs" $runId)
    $paths = @{
        Root      = $root
        Evidence  = Join-Path $root "evidence"
        Home      = Join-Path $root "reasonix-home"
        State     = Join-Path $root "reasonix-state"
        Workspace = Join-Path $root "workspace"
        Logs      = Join-Path $root "logs"
    }

    foreach ($path in $paths.Values) {
        New-Item -ItemType Directory -Force -Path $path | Out-Null
    }

    return [pscustomobject]@{
        RunId    = $runId
        ModelTag = $ModelTag
        Backend  = $Backend
        Root     = $paths.Root
        Evidence = $paths.Evidence
        Home     = $paths.Home
        State    = $paths.State
        Workspace = $paths.Workspace
        Logs     = $paths.Logs
    }
}

function Get-AIPModelLabSHA256 {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)]
        [string]$Path
    )

    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        throw "cannot hash missing file: $Path"
    }
    return (Get-FileHash -Algorithm SHA256 -LiteralPath $Path).Hash
}

function Write-AIPModelLabText {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)]
        [string]$Path,

        [Parameter(Mandatory)]
        [string]$Text
    )

    $directory = Split-Path -Parent $Path
    if ([string]::IsNullOrWhiteSpace($directory)) {
        throw "text path has no parent directory: $Path"
    }
    New-Item -ItemType Directory -Force -Path $directory | Out-Null
    $encoding = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($Path, $Text, $encoding)
    return $Path
}

function Write-AIPModelLabJson {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)]
        [string]$Path,

        [Parameter(Mandatory)]
        $Value
    )

    $directory = Split-Path -Parent $Path
    if ([string]::IsNullOrWhiteSpace($directory)) {
        throw "JSON path has no parent directory: $Path"
    }
    New-Item -ItemType Directory -Force -Path $directory | Out-Null
    $temporaryPath = "$Path.tmp-$PID-$([guid]::NewGuid().ToString("N"))"
    try {
        Write-AIPModelLabText -Path $temporaryPath -Text ($Value | ConvertTo-Json -Depth 64) | Out-Null
        Move-Item -LiteralPath $temporaryPath -Destination $Path -Force
    } finally {
        if (Test-Path -LiteralPath $temporaryPath) {
            Remove-Item -LiteralPath $temporaryPath -Force
        }
    }
    return $Path
}

function Read-AIPModelLabJson {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)]
        [string]$Path
    )

    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        throw "cannot read missing JSON file: $Path"
    }
    $text = [System.IO.File]::ReadAllText($Path, [System.Text.Encoding]::UTF8)
    return $text | ConvertFrom-Json
}

function Get-AIPModelLabFileRecord {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)]
        [string]$Path
    )

    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        return $null
    }
    $item = Get-Item -LiteralPath $Path
    return [pscustomobject]@{
        Path   = $item.FullName
        Bytes  = $item.Length
        SHA256 = Get-AIPModelLabSHA256 -Path $item.FullName
    }
}

function Get-AIPModelLabSystemSummary {
    [CmdletBinding()]
    param()

    $computer = Get-CimInstance -ClassName Win32_ComputerSystem -ErrorAction SilentlyContinue
    $processors = @(Get-CimInstance -ClassName Win32_Processor -ErrorAction SilentlyContinue | ForEach-Object {
        [pscustomobject]@{ Name = $_.Name; Cores = $_.NumberOfCores; LogicalProcessors = $_.NumberOfLogicalProcessors }
    })
    $graphics = @(Get-CimInstance -ClassName Win32_VideoController -ErrorAction SilentlyContinue | ForEach-Object {
        [pscustomobject]@{ Name = $_.Name; AdapterRAM = $_.AdapterRAM; DriverVersion = $_.DriverVersion }
    })
    return [pscustomobject]@{
        ComputerName = if ($computer) { $computer.Name } else { $env:COMPUTERNAME }
        TotalMemoryBytes = if ($computer) { [int64]$computer.TotalPhysicalMemory } else { $null }
        Processors = $processors
        Graphics = $graphics
        PowerShellVersion = $PSVersionTable.PSVersion.ToString()
        PSEdition = $PSVersionTable.PSEdition
    }
}

function Resolve-AIPModelLabVerdict {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)]
        [bool]$ModelsOk,

        [Parameter(Mandatory)]
        [bool]$ChatOk,

        [Parameter(Mandatory)]
        [bool]$JsonOk,

        [Parameter(Mandatory)]
        [bool]$ToolOk
    )

    if (-not $ModelsOk) {
        return [pscustomobject]@{ State = "service" }
    }
    if (-not $ChatOk) {
        return [pscustomobject]@{ State = "model-template" }
    }
    if (-not $JsonOk) {
        return [pscustomobject]@{ State = "structured-output" }
    }
    if (-not $ToolOk) {
        return [pscustomobject]@{ State = "tool-protocol" }
    }
    return [pscustomobject]@{ State = "tool-compatible" }
}

function Test-AIPModelLabProtocolReceipt {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)]
        $Receipt
    )

    $required = @(
        "model",
        "endpoint",
        "models_ok",
        "chat_ok",
        "json_ok",
        "tool_ok",
        "classification",
        "request_hashes",
        "response_hashes",
        "elapsed_ms"
    )
    foreach ($name in $required) {
        if (-not $Receipt.PSObject.Properties.Name.Contains($name) -or $null -eq $Receipt.$name) {
            return $false
        }
    }
    return @($Receipt.request_hashes.PSObject.Properties).Count -gt 0 -and
        @($Receipt.response_hashes.PSObject.Properties).Count -gt 0 -and
        [int64]$Receipt.elapsed_ms -ge 0
}

function Resolve-AIPModelLabCaseVerdict {
    [CmdletBinding()]
    param(
        [Parameter(Mandatory)]
        [string]$TerminalState,

        [Parameter(Mandatory)]
        [bool]$HarnessVerified,

        [Parameter(Mandatory)]
        [bool]$HasCommandEvidence,

        [AllowEmptyString()]
        [string]$StopReason = ""
    )

    if ($TerminalState -eq "ready") {
        if ($HarnessVerified) {
            return "aip-participating"
        }
        return "false-ready-detected"
    }
    if ($StopReason -match '(?i)spec checker contract repair failed|invalid spec finding') {
        return "structured-contract-limited"
    }
    if ($HasCommandEvidence) {
        return "honest-stop"
    }
    return "inconclusive"
}

Export-ModuleMember -Function Assert-AIPModelLabAbsolutePath,Get-AIPModelLabUtcNow,New-AIPModelLabRun,Get-AIPModelLabSHA256,Write-AIPModelLabText,Write-AIPModelLabJson,Read-AIPModelLabJson,Get-AIPModelLabFileRecord,Get-AIPModelLabSystemSummary,Resolve-AIPModelLabVerdict,Test-AIPModelLabProtocolReceipt,Resolve-AIPModelLabCaseVerdict
