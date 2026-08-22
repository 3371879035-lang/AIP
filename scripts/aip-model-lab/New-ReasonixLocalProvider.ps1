[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [Alias("Home")]
    [string]$ReasonixHome,

    [Parameter(Mandatory)]
    [string]$Model,

    [ValidateRange(1024, 65535)]
    [int]$Port = 11435
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

Import-Module (Join-Path $PSScriptRoot "AIPModelLab.psm1") -Force

$absoluteHome = Assert-AIPModelLabAbsolutePath -Path $ReasonixHome -Name "Home"
$model = $Model.Trim()
if ([string]::IsNullOrWhiteSpace($model) -or $model -match '[\r\n\x00-\x1F]' -or $model.Contains('"')) {
    throw "Model must be a single-line TOML-safe identifier"
}

New-Item -ItemType Directory -Force -Path $absoluteHome | Out-Null
$configPath = Join-Path $absoluteHome "config.toml"
$toml = @"
config_version = 5
default_model = "ollama-local/$model"
language = "zh"

[telemetry]
cli_metrics = "off"

[desktop]
provider_access = ["ollama-local"]

[sandbox]
network = false

[[providers]]
name = "ollama-local"
kind = "openai"
base_url = "http://127.0.0.1:$Port/v1"
models_url = "http://127.0.0.1:$Port/v1/models"
models = ["$model"]
default = "$model"
context_window = 8192
max_output_tokens = 1024
reasoning_protocol = "none"
"@

Write-AIPModelLabText -Path $configPath -Text $toml | Out-Null
$receipt = [ordered]@{
    schema_version = "aip-model-lab/provider-config/v1"
    created_at = Get-AIPModelLabUtcNow
    provider = "ollama-local"
    endpoint = "http://127.0.0.1:$Port/v1"
    model = $model
    cloud_credentials_present = $false
    config = Get-AIPModelLabFileRecord -Path $configPath
}
$receiptPath = Write-AIPModelLabJson -Path (Join-Path $absoluteHome "provider-config.json") -Value $receipt
Write-Output $receiptPath
