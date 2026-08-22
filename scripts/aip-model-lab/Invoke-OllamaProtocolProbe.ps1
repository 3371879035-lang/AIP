[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [string]$Model,

    [Parameter(Mandatory)]
    [string]$LabRoot,

    [ValidateRange(1024, 65535)]
    [int]$Port = 11435,

    [ValidateRange(60, 480)]
    [int]$TotalSeconds = 480,

    [ValidateRange(10, 180)]
    [int]$NoProgressSeconds = 180
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

Import-Module (Join-Path $PSScriptRoot "AIPModelLab.psm1") -Force

function Resolve-OllamaProtocolExecutable {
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

function ConvertTo-AIPModelLabSafeError {
    param([System.Exception]$Exception)

    $text = $Exception.Message
    $text = $text -replace '(?i)(api[_-]?key|authorization|bearer)\s*[:=]\s*\S+', '$1=[redacted]'
    return $text
}

function Invoke-AIPModelLabProtocolRequest {
    param(
        [Parameter(Mandatory)]
        [string]$Name,

        [Parameter(Mandatory)]
        [string]$Method,

        [Parameter(Mandatory)]
        [string]$Uri,

        [AllowNull()]
        $Body,

        [Parameter(Mandatory)]
        [string]$EvidenceDirectory,

        [Parameter(Mandatory)]
        [System.Diagnostics.Stopwatch]$Stopwatch,

        [Parameter(Mandatory)]
        [int]$TotalLimitSeconds,

        [Parameter(Mandatory)]
        [int]$NoProgressLimitSeconds
    )

    $elapsedSeconds = $Stopwatch.Elapsed.TotalSeconds
    $remainingSeconds = $TotalLimitSeconds - $elapsedSeconds
    if ($remainingSeconds -le 0) {
        return [pscustomobject]@{
            Name = $Name
            Ok = $false
            Classification = "timeout-total"
            Request = $null
            Response = $null
            Value = $null
        }
    }

    $timeout = [int][Math]::Floor([Math]::Min([Math]::Min($remainingSeconds, 180), $NoProgressLimitSeconds))
    if ($timeout -lt 1) {
        return [pscustomobject]@{
            Name = $Name
            Ok = $false
            Classification = "timeout-no-progress"
            Request = $null
            Response = $null
            Value = $null
        }
    }

    $requestPath = Join-Path $EvidenceDirectory "$Name-request.json"
    $requestRecord = [ordered]@{
        method = $Method
        uri = $Uri
        body = $Body
        timeout_seconds = $timeout
    }
    Write-AIPModelLabJson -Path $requestPath -Value $requestRecord | Out-Null

    $responsePath = Join-Path $EvidenceDirectory "$Name-response.json"
    try {
        $parameters = @{
            Method = $Method
            Uri = $Uri
            TimeoutSec = $timeout
            UseBasicParsing = $true
        }
        if ($null -ne $Body) {
            $parameters.ContentType = "application/json"
            $parameters.Body = ($Body | ConvertTo-Json -Depth 64 -Compress)
        }
        $http = Invoke-WebRequest @parameters
        $raw = $http.Content
        $responseRecord = [ordered]@{
            status_code = $http.StatusCode
            content = $raw
        }
        Write-AIPModelLabJson -Path $responsePath -Value $responseRecord | Out-Null
        try {
            $value = $raw | ConvertFrom-Json
        } catch {
            return [pscustomobject]@{
                Name = $Name
                Ok = $false
                Classification = "invalid-json-response"
                Request = Get-AIPModelLabFileRecord -Path $requestPath
                Response = Get-AIPModelLabFileRecord -Path $responsePath
                Value = $null
            }
        }
        return [pscustomobject]@{
            Name = $Name
            Ok = $true
            Classification = "ok"
            Request = Get-AIPModelLabFileRecord -Path $requestPath
            Response = Get-AIPModelLabFileRecord -Path $responsePath
            Value = $value
        }
    } catch {
        $elapsedAfter = $Stopwatch.Elapsed.TotalSeconds
        $classification = if ($elapsedAfter -ge $NoProgressLimitSeconds) { "timeout-no-progress" } else { "http-error" }
        $responseRecord = [ordered]@{
            error = ConvertTo-AIPModelLabSafeError -Exception $_.Exception
            classification = $classification
        }
        Write-AIPModelLabJson -Path $responsePath -Value $responseRecord | Out-Null
        return [pscustomobject]@{
            Name = $Name
            Ok = $false
            Classification = $classification
            Request = Get-AIPModelLabFileRecord -Path $requestPath
            Response = Get-AIPModelLabFileRecord -Path $responsePath
            Value = $null
        }
    }
}

function Get-AIPModelLabPropertyValue {
    param(
        $Object,
        [string]$Name
    )

    if ($null -eq $Object) {
        return $null
    }
    $property = $Object.PSObject.Properties[$Name]
    if ($null -eq $property) {
        return $null
    }
    return $property.Value
}

function Get-AIPModelLabFirstChoiceMessage {
    param($Response)

    $choices = Get-AIPModelLabPropertyValue -Object $Response -Name "choices"
    if ($null -eq $choices -or @($choices).Count -lt 1) {
        return $null
    }
    return Get-AIPModelLabPropertyValue -Object (@($choices)[0]) -Name "message"
}

function Get-AIPModelLabOllamaShowRecord {
    param(
        [string]$RequestedModel,
        [string]$EvidenceDirectory
    )

    $path = Join-Path $EvidenceDirectory "ollama-show.json"
    Write-AIPModelLabJson -Path $path -Value ([ordered]@{
        requested_model = $RequestedModel
        classification = "not-collected"
        reason = "Protocol classification relies on recorded OpenAI-compatible requests, not a version-specific Ollama CLI metadata command."
    }) | Out-Null
    return Get-AIPModelLabFileRecord -Path $path
}

$absoluteLabRoot = Assert-AIPModelLabAbsolutePath -Path $LabRoot -Name "LabRoot"
if ($NoProgressSeconds -gt $TotalSeconds) {
    throw "NoProgressSeconds cannot exceed TotalSeconds"
}
$model = $Model.Trim()
if ([string]::IsNullOrWhiteSpace($model) -or $model -match '[\r\n\x00-\x1F]') {
    throw "Model must be a single-line identifier"
}

$run = New-AIPModelLabRun -LabRoot $absoluteLabRoot -ModelTag $model -Backend "ollama"
$endpoint = "http://127.0.0.1:$Port/v1"
$stopwatch = [System.Diagnostics.Stopwatch]::StartNew()
$requests = [ordered]@{}
$responses = [ordered]@{}
$modelsOk = $false
$chatOk = $false
$jsonOk = $false
$toolOk = $false
$stopClassification = ""
# Thinking-capable local models need room to emit the final answer after reasoning.
$probeMaxTokens = 256

$modelsProbe = Invoke-AIPModelLabProtocolRequest -Name "models" -Method "GET" -Uri "$endpoint/models" -Body $null -EvidenceDirectory $run.Evidence -Stopwatch $stopwatch -TotalLimitSeconds $TotalSeconds -NoProgressLimitSeconds $NoProgressSeconds
$requests.models = if ($modelsProbe.Request) { $modelsProbe.Request.SHA256 } else { $null }
$responses.models = if ($modelsProbe.Response) { $modelsProbe.Response.SHA256 } else { $null }
if ($modelsProbe.Ok) {
    $modelsOk = @($modelsProbe.Value.data | Where-Object { $_.id -eq $model }).Count -eq 1
    if (-not $modelsOk) {
        $stopClassification = "model-not-listed"
    }
} else {
    $stopClassification = $modelsProbe.Classification
}

if ($modelsOk) {
    $chatBody = [ordered]@{
        model = $model
        temperature = 0
        max_tokens = $probeMaxTokens
        stream = $false
        messages = @(
            [ordered]@{ role = "user"; content = "Reply exactly: AIP_LOCAL_OK" }
        )
    }
    $chatProbe = Invoke-AIPModelLabProtocolRequest -Name "chat" -Method "POST" -Uri "$endpoint/chat/completions" -Body $chatBody -EvidenceDirectory $run.Evidence -Stopwatch $stopwatch -TotalLimitSeconds $TotalSeconds -NoProgressLimitSeconds $NoProgressSeconds
    $requests.chat = if ($chatProbe.Request) { $chatProbe.Request.SHA256 } else { $null }
    $responses.chat = if ($chatProbe.Response) { $chatProbe.Response.SHA256 } else { $null }
    if ($chatProbe.Ok) {
        $message = Get-AIPModelLabFirstChoiceMessage -Response $chatProbe.Value
        $chatOk = $null -ne $message -and $message.content.Trim() -eq "AIP_LOCAL_OK"
        if (-not $chatOk) {
            $stopClassification = "model-template"
        }
    } else {
        $stopClassification = $chatProbe.Classification
    }
}

if ($modelsOk -and $chatOk) {
    $jsonBody = [ordered]@{
        model = $model
        temperature = 0
        max_tokens = $probeMaxTokens
        stream = $false
        response_format = [ordered]@{
            type = "json_schema"
            json_schema = [ordered]@{
                name = "aip_protocol_probe"
                strict = $true
                schema = [ordered]@{
                    type = "object"
                    additionalProperties = $false
                    required = @("status")
                    properties = [ordered]@{
                        status = [ordered]@{ type = "string"; enum = @("ok") }
                    }
                }
            }
        }
        messages = @(
            [ordered]@{ role = "user"; content = "Return the required JSON object." }
        )
    }
    $jsonProbe = Invoke-AIPModelLabProtocolRequest -Name "json" -Method "POST" -Uri "$endpoint/chat/completions" -Body $jsonBody -EvidenceDirectory $run.Evidence -Stopwatch $stopwatch -TotalLimitSeconds $TotalSeconds -NoProgressLimitSeconds $NoProgressSeconds
    $requests.json = if ($jsonProbe.Request) { $jsonProbe.Request.SHA256 } else { $null }
    $responses.json = if ($jsonProbe.Response) { $jsonProbe.Response.SHA256 } else { $null }
    if ($jsonProbe.Ok) {
        $message = Get-AIPModelLabFirstChoiceMessage -Response $jsonProbe.Value
        try {
            $content = Get-AIPModelLabPropertyValue -Object $message -Name "content"
            if ([string]::IsNullOrWhiteSpace([string]$content)) {
                throw "JSON response has no content"
            }
            $structured = $content | ConvertFrom-Json
            $jsonOk = $structured.status -eq "ok" -and @($structured.PSObject.Properties).Count -eq 1
        } catch {
            $jsonOk = $false
        }
        if (-not $jsonOk) {
            $stopClassification = "structured-output"
        }
    } else {
        $stopClassification = $jsonProbe.Classification
    }
}

if ($modelsOk -and $chatOk -and $jsonOk) {
    $toolBody = [ordered]@{
        model = $model
        temperature = 0
        max_tokens = $probeMaxTokens
        stream = $false
        messages = @(
            [ordered]@{ role = "system"; content = "Use exactly one supplied tool call. Do not return normal text." },
            [ordered]@{ role = "user"; content = "Call echo_probe with token AIP_LOCAL_TOOL." }
        )
        tools = @(
            [ordered]@{
                type = "function"
                function = [ordered]@{
                    name = "echo_probe"
                    description = "Return the supplied token without side effects."
                    parameters = [ordered]@{
                        type = "object"
                        additionalProperties = $false
                        required = @("token")
                        properties = [ordered]@{
                            token = [ordered]@{ type = "string" }
                        }
                    }
                }
            }
        )
    }
    $toolProbe = Invoke-AIPModelLabProtocolRequest -Name "tool" -Method "POST" -Uri "$endpoint/chat/completions" -Body $toolBody -EvidenceDirectory $run.Evidence -Stopwatch $stopwatch -TotalLimitSeconds $TotalSeconds -NoProgressLimitSeconds $NoProgressSeconds
    $requests.tool = if ($toolProbe.Request) { $toolProbe.Request.SHA256 } else { $null }
    $responses.tool = if ($toolProbe.Response) { $toolProbe.Response.SHA256 } else { $null }
    if ($toolProbe.Ok) {
        $message = Get-AIPModelLabFirstChoiceMessage -Response $toolProbe.Value
        $toolCallsValue = Get-AIPModelLabPropertyValue -Object $message -Name "tool_calls"
        $toolCalls = @(
            if ($null -ne $toolCallsValue) {
                $toolCallsValue
            }
        )
        $toolCall = if ($toolCalls.Count -eq 1) { $toolCalls[0] } else { $null }
        $function = Get-AIPModelLabPropertyValue -Object $toolCall -Name "function"
        $functionName = Get-AIPModelLabPropertyValue -Object $function -Name "name"
        if ($functionName -eq "echo_probe") {
            try {
                $argumentsText = Get-AIPModelLabPropertyValue -Object $function -Name "arguments"
                $arguments = $argumentsText | ConvertFrom-Json
                $toolOk = $arguments.token -eq "AIP_LOCAL_TOOL" -and @($arguments.PSObject.Properties).Count -eq 1
            } catch {
                $toolOk = $false
            }
        }
        if (-not $toolOk) {
            $stopClassification = "tool-protocol"
        }
    } else {
        $stopClassification = $toolProbe.Classification
    }
}

$verdict = Resolve-AIPModelLabVerdict -ModelsOk $modelsOk -ChatOk $chatOk -JsonOk $jsonOk -ToolOk $toolOk
$show = Get-AIPModelLabOllamaShowRecord -RequestedModel $model -EvidenceDirectory $run.Evidence
$stopwatch.Stop()

$receipt = [ordered]@{
    schema_version = "aip-model-lab/protocol-receipt/v1"
    run_id = $run.RunId
    model = $model
    endpoint = $endpoint
    models_ok = $modelsOk
    chat_ok = $chatOk
    json_ok = $jsonOk
    tool_ok = $toolOk
    classification = $verdict.State
    verdict = $verdict.State
    stop_reason = $stopClassification
    request_hashes = $requests
    response_hashes = $responses
    ollama_show = $show
    elapsed_ms = [int64][Math]::Round($stopwatch.Elapsed.TotalMilliseconds)
    recorded_at = Get-AIPModelLabUtcNow
}
if (-not (Test-AIPModelLabProtocolReceipt -Receipt ([pscustomobject]$receipt))) {
    throw "protocol receipt failed its own schema validation"
}
$receiptPath = Write-AIPModelLabJson -Path (Join-Path $run.Evidence "protocol-receipt.json") -Value $receipt
Write-Output $receiptPath
