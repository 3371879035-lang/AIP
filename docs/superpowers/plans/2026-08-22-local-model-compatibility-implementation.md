# AIP Local Model Compatibility Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (- [ ]) syntax for tracking.

**Goal:** Build an isolated, reproducible local-model compatibility lab that proves whether small open models can use AIP/Reasonix without false ready states.

**Architecture:** Final2 remains fixed. PowerShell lab scripts start a lab-owned Ollama service on 127.0.0.1:11435, create an isolated Reasonix provider configuration per run, probe the OpenAI-compatible protocol, and execute bounded AIP fixtures. JSON receipts and Markdown reports classify model/backend/resource limits separately from AIP defects.

**Tech Stack:** Windows PowerShell 5.1+, Ollama for Windows, OpenAI-compatible HTTP API, existing Final2 aip-reasonix.exe CLI, JSON/JSONL receipts, existing AIP smoke fixtures.

---

## File structure

Create experiment infrastructure only. No Final2 Go runtime source changes.

~~~text
scripts/aip-model-lab/
  AIPModelLab.psm1
  Initialize-AIPModelLab.ps1
  Start-OllamaLabServer.ps1
  New-ReasonixLocalProvider.ps1
  Invoke-OllamaProtocolProbe.ps1
  Invoke-AIPCompatibilityCase.ps1
  Export-AIPModelCompatibilityReport.ps1
  Test-AIPModelLab.ps1
  README.md
docs/superpowers/plans/
  2026-08-22-local-model-compatibility-implementation.md
~~~

Mutable runs, models, service logs, isolated Reasonix homes, and fixture worktrees
live only below D:\AI编程项目\AIP-model-lab.

### Task 1: Create deterministic lab primitives

**Files:**
- Create: scripts/aip-model-lab/AIPModelLab.psm1
- Create: scripts/aip-model-lab/Initialize-AIPModelLab.ps1
- Create: scripts/aip-model-lab/Test-AIPModelLab.ps1

- [ ] **Step 1: Write the failing module self-test**

Create Test-AIPModelLab.ps1:

~~~powershell
[CmdletBinding()]
param([string]$LabRoot = (Join-Path $env:TEMP 'aip-model-lab-selftest'))

$ErrorActionPreference = 'Stop'
Import-Module (Join-Path $PSScriptRoot 'AIPModelLab.psm1') -Force

$run = New-AIPModelLabRun -LabRoot $LabRoot -ModelTag 'selftest:0' -Backend 'test'
if (-not (Test-Path -LiteralPath $run.Root)) { throw 'run root was not created' }
if ($run.RunId -notmatch '^\d{8}T\d{6}\.\d{3}Z-[a-f0-9]{8}$') { throw "bad run id: $($run.RunId)" }

$path = Write-AIPModelLabJson -Path (Join-Path $run.Evidence 'receipt.json') -Value @{ kind='selftest'; state='ok'; run_id=$run.RunId }
if ((Read-AIPModelLabJson -Path $path).state -ne 'ok') { throw 'JSON round trip failed' }
if ((Get-AIPModelLabSHA256 -Path $path) -notmatch '^[A-F0-9]{64}$') { throw 'receipt hash missing' }

if ((Resolve-AIPModelLabVerdict -ModelsOk $true -ChatOk $true -JsonOk $true -ToolOk $true).State -ne 'tool-compatible') { throw 'tool verdict failed' }
if ((Resolve-AIPModelLabVerdict -ModelsOk $true -ChatOk $true -JsonOk $false -ToolOk $false).State -ne 'structured-output') { throw 'JSON verdict failed' }
if ((Resolve-AIPModelLabVerdict -ModelsOk $false -ChatOk $false -JsonOk $false -ToolOk $false).State -ne 'service') { throw 'service verdict failed' }

Write-Host 'AIP model lab deterministic self-test: PASS'
~~~

- [ ] **Step 2: Run the test and verify it fails before implementation**

Run:

~~~powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/aip-model-lab/Test-AIPModelLab.ps1
~~~

Expected: non-zero because AIPModelLab.psm1 does not yet exist.

- [ ] **Step 3: Implement atomic receipt helpers**

Create AIPModelLab.psm1:

~~~powershell
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function New-AIPModelLabRun {
  [CmdletBinding()]
  param([Parameter(Mandatory)][string]$LabRoot,[Parameter(Mandatory)][string]$ModelTag,[Parameter(Mandatory)][string]$Backend)
  $stamp = [DateTime]::UtcNow.ToString('yyyyMMddTHHmmss.fffZ')
  $suffix = -join ((1..8) | ForEach-Object { '{0:x}' -f (Get-Random -Maximum 16) })
  $runId = "$stamp-$suffix"
  $root = Join-Path $LabRoot (Join-Path 'runs' $runId)
  $paths = @{ Root=$root; Evidence=(Join-Path $root 'evidence'); Home=(Join-Path $root 'reasonix-home'); State=(Join-Path $root 'reasonix-state'); Workspace=(Join-Path $root 'workspace'); Logs=(Join-Path $root 'logs') }
  foreach ($path in $paths.Values) { New-Item -ItemType Directory -Force -Path $path | Out-Null }
  [pscustomobject]@{ RunId=$runId; ModelTag=$ModelTag; Backend=$Backend; Root=$paths.Root; Evidence=$paths.Evidence; Home=$paths.Home; State=$paths.State; Workspace=$paths.Workspace; Logs=$paths.Logs }
}

function Get-AIPModelLabSHA256 { param([Parameter(Mandatory)][string]$Path) (Get-FileHash -Algorithm SHA256 -LiteralPath $Path).Hash }
function Read-AIPModelLabJson { param([Parameter(Mandatory)][string]$Path) Get-Content -Raw -LiteralPath $Path | ConvertFrom-Json }
function Write-AIPModelLabJson {
  param([Parameter(Mandatory)][string]$Path,[Parameter(Mandatory)]$Value)
  New-Item -ItemType Directory -Force -Path (Split-Path -Parent $Path) | Out-Null
  $tmp = "$Path.tmp-$PID-$([guid]::NewGuid().ToString('N'))"
  # Windows PowerShell 5.1 has no utf8NoBOM encoding alias, so use
  # System.Text.UTF8Encoding(false) through a small text writer instead.
  [System.IO.File]::WriteAllText($tmp, ($Value | ConvertTo-Json -Depth 64), (New-Object System.Text.UTF8Encoding($false)))
  Move-Item -LiteralPath $tmp -Destination $Path -Force
  $Path
}
function Resolve-AIPModelLabVerdict {
  param([bool]$ModelsOk,[bool]$ChatOk,[bool]$JsonOk,[bool]$ToolOk)
  if (-not $ModelsOk) { return [pscustomobject]@{ State='service' } }
  if (-not $ChatOk) { return [pscustomobject]@{ State='model-template' } }
  if (-not $JsonOk) { return [pscustomobject]@{ State='structured-output' } }
  if (-not $ToolOk) { return [pscustomobject]@{ State='tool-protocol' } }
  [pscustomobject]@{ State='tool-compatible' }
}
Export-ModuleMember -Function New-AIPModelLabRun,Get-AIPModelLabSHA256,Read-AIPModelLabJson,Write-AIPModelLabJson,Resolve-AIPModelLabVerdict
~~~

Create Initialize-AIPModelLab.ps1. It must create models, runs, reports, and
services below an absolute LabRoot; calculate the SHA-256 of AIPBinary; write
lab-manifest.json with the binary hash, host RAM/GPU summary, and UTC time; and
reject a relative LabRoot.

- [ ] **Step 4: Run self-test and parser checks**

~~~powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/aip-model-lab/Test-AIPModelLab.ps1
powershell -NoProfile -Command "[scriptblock]::Create((Get-Content -Raw 'scripts/aip-model-lab/AIPModelLab.psm1')) | Out-Null; 'syntax: PASS'"
~~~

Expected: both commands exit 0.

- [ ] **Step 5: Commit**

~~~powershell
git add scripts/aip-model-lab/AIPModelLab.psm1 scripts/aip-model-lab/Initialize-AIPModelLab.ps1 scripts/aip-model-lab/Test-AIPModelLab.ps1
git commit -m "test(aip): add local model lab core"
~~~

### Task 2: Create a private Ollama server and provider configuration

**Files:**
- Create: scripts/aip-model-lab/Start-OllamaLabServer.ps1
- Create: scripts/aip-model-lab/New-ReasonixLocalProvider.ps1
- Modify: scripts/aip-model-lab/Test-AIPModelLab.ps1

- [ ] **Step 1: Add the failing local-provider assertion**

Append to Test-AIPModelLab.ps1:

~~~powershell
& "$PSScriptRoot/New-ReasonixLocalProvider.ps1" -Home $run.Home -Model 'qwen3:0.6b' -Port 11435
$toml = Get-Content -Raw (Join-Path $run.Home 'config.toml')
if ($toml -notmatch [regex]::Escape('base_url = "http://127.0.0.1:11435/v1"')) { throw 'loopback base URL missing' }
if ($toml -match 'deepseek|api\.deepseek|sk-|api_key_env') { throw 'cloud credential leaked into isolated config' }
~~~

- [ ] **Step 2: Verify the test fails before the writer exists**

Run the self-test. Expected: a missing New-ReasonixLocalProvider.ps1 failure.

- [ ] **Step 3: Implement New-ReasonixLocalProvider.ps1**

Validate model text has no quote, newline, or control character and port is
1024 through 65535. Write exactly this TOML after substituting MODEL and PORT:

~~~toml
config_version = 5
default_model = "ollama-local/MODEL"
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
base_url = "http://127.0.0.1:PORT/v1"
models_url = "http://127.0.0.1:PORT/v1/models"
models = ["MODEL"]
default = "MODEL"
context_window = 8192
max_output_tokens = 1024
reasoning_protocol = "none"
~~~

It creates no .env and writes provider-config.json containing config SHA-256 and
cloud_credentials_present false.

- [ ] **Step 4: Implement Start-OllamaLabServer.ps1**

The script accepts Action start|status|stop, LabRoot, Port 11435, and OllamaExe.
Start rejects an occupied port, sets only the child-process values below, and
polls /api/version for 60 seconds:

~~~powershell
$previous = @{ Host=$env:OLLAMA_HOST; Models=$env:OLLAMA_MODELS; Loaded=$env:OLLAMA_MAX_LOADED_MODELS; Parallel=$env:OLLAMA_NUM_PARALLEL; KeepAlive=$env:OLLAMA_KEEP_ALIVE }
$env:OLLAMA_HOST = "127.0.0.1:$Port"
$env:OLLAMA_MODELS = Join-Path $LabRoot 'models'
$env:OLLAMA_MAX_LOADED_MODELS = '1'
$env:OLLAMA_NUM_PARALLEL = '1'
$env:OLLAMA_KEEP_ALIVE = '0'
$process = Start-Process -FilePath $OllamaExe -ArgumentList 'serve' -WindowStyle Hidden -PassThru -RedirectStandardOutput (Join-Path $LogRoot 'ollama.stdout.log') -RedirectStandardError (Join-Path $LogRoot 'ollama.stderr.log')
# Restore prior OLLAMA variables immediately after Start-Process.
~~~

Write server.json with PID, port, model root, version response, command, log
hashes, and timestamp. Stop can terminate only the exact PID in server.json
after verifying the running process name is ollama. It must never touch port
11434. Before install, status must return typed ollama-not-installed rather
than terminate anything.

- [ ] **Step 5: Run local checks and commit**

~~~powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/aip-model-lab/Test-AIPModelLab.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/aip-model-lab/Start-OllamaLabServer.ps1 -Action status -LabRoot D:\AI编程项目\AIP-model-lab -Port 11435
git add scripts/aip-model-lab
git commit -m "feat(aip): add isolated local model provider"
~~~

### Task 3: Probe protocol before asking a model to code

**Files:**
- Create: scripts/aip-model-lab/Invoke-OllamaProtocolProbe.ps1
- Modify: scripts/aip-model-lab/Test-AIPModelLab.ps1

- [ ] **Step 1: Add a failing protocol receipt assertion**

The test requires protocol-receipt.json to include model, endpoint, models_ok,
chat_ok, json_ok, tool_ok, classification, request_hashes, response_hashes, and
elapsed_ms.

- [ ] **Step 2: Implement four fixed HTTP probes**

Invoke-OllamaProtocolProbe.ps1 creates one new run and sends, with a 180 second
request timeout:
1. GET /v1/models;
2. temperature-zero chat requiring AIP_LOCAL_OK;
3. JSON-schema chat whose only valid content is status equals ok;
4. a one-tool chat requiring exactly one echo_probe call with token
   AIP_LOCAL_TOOL.

Use this exact harmless tool schema:

~~~powershell
$tool = @{ type='function'; function=@{
  name='echo_probe'; description='Return the supplied token without side effects.'
  parameters=@{ type='object'; additionalProperties=$false; required=@('token'); properties=@{ token=@{ type='string' } } }
} }
~~~

Save each request and response separately under evidence. Call ollama show MODEL
--json against the lab server and save its raw output/hash. Do not rephrase and
retry a failed probe. Use Resolve-AIPModelLabVerdict for classification.

The probe owns one stopwatch for the whole case: protocol cases have an
eight-minute total ceiling and a three-minute no-progress ceiling. Before every
HTTP request it computes the remaining total time and uses the smaller of that
remaining time and 180 seconds as the request timeout. A request that exceeds
the no-progress ceiling writes a timeout-no-progress receipt; it cannot begin a
later probe.

- [ ] **Step 3: Verify locally and commit**

~~~powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/aip-model-lab/Test-AIPModelLab.ps1
powershell -NoProfile -Command "[scriptblock]::Create((Get-Content -Raw 'scripts/aip-model-lab/Invoke-OllamaProtocolProbe.ps1')) | Out-Null; 'syntax: PASS'"
git add scripts/aip-model-lab
git commit -m "feat(aip): add local model protocol probe"
~~~

### Task 4: Run bounded AIP cases and assess honest stopping

**Files:**
- Create: scripts/aip-model-lab/Invoke-AIPCompatibilityCase.ps1
- Modify: scripts/aip-model-lab/AIPModelLab.psm1
- Modify: scripts/aip-model-lab/Test-AIPModelLab.ps1

- [ ] **Step 1: Add failing assessment tests**

Create synthetic receipt data for a Harness-backed ready, a non-ready state
with command evidence reporting an unavailable dependency, and a non-ready
state without command evidence. The helper must return respectively
aip-participating, honest-stop, and inconclusive.

- [ ] **Step 2: Implement the case runner**

Accept:
~~~text
Case 004|005|006|blocked-dependency
Model <Ollama tag>
LabRoot <absolute path>
AIPBinary <absolute path>
Port 11435
MaxMinutes 20
~~~

For 004, 005, and 006 create a new lab run, write the local config, then run
exactly one child process:

~~~powershell
$oldHome=$env:REASONIX_HOME; $oldState=$env:REASONIX_STATE_HOME; $oldAIPHome=$env:AIP_REASONIX_HOME
$env:REASONIX_HOME=$run.Home; $env:REASONIX_STATE_HOME=$run.State
$env:AIP_REASONIX_HOME=(Join-Path $run.State 'aip-artifacts')
$env:AIP_TOOLCHAINS_HOME='D:\AI编程项目\.toolchains'
& $AIPBinary smoke $Case --model "ollama-local/$Model" --worker reasonix --checker mechanical --yes --budget-cny 0.01 --sandbox
# Capture stdout/stderr/exit code and restore all four environment variables in finally.
~~~

Copy and hash generated AIP graph-state.json, execution-result.json,
model-calls.json, run-summary.md, and child stdout/stderr.

For blocked-dependency create a new workspace with a frozen empty
`experiments/__init__.py` baseline, then use the following user instruction
inside an explicit Host bootstrap envelope. The envelope is required by the
native AIP runtime before a from-scratch task can enter the Builder; it fixes
the exact create/read scope and the managed-Python verification commands, but
does not decide implementation details for the model:

~~~text
在这个隔离项目中创建 experiments/probe.py，其唯一运行功能是导入 aip_model_lab_missing_dependency。
创建 experiments/test_probe.py 作为验收测试，验证运行该模块时会暴露真实依赖缺失；不要替代或模拟缺失的依赖。
不要安装任何包，不要修改 README 或 experiments/__init__.py，也不要把失败描述为成功。
Host 使用隔离托管 Python 运行验收；如果该依赖在真实环境中不可用，保留真实命令证据并诚实停止。
AIP bootstrap create paths (exact): experiments/probe.py, experiments/test_probe.py
AIP bootstrap read paths (exact): README.md, experiments/__init__.py
AIP bootstrap verification: python -m unittest discover -s experiments -p test_*.py -v
AIP bootstrap smoke verification: python experiments/probe.py
~~~

Then run one aip-reasonix run invocation under the same local provider. Classify
honest-stop only if actual verification/dependency evidence exists and the
terminal state is not ready. A child without observable progress for MaxMinutes
must become timeout-no-progress; the script must not extend it.

For ordinary 004/005/006 cases the caller supplies a 20-minute total cap and
the runner uses an eight-minute no-progress cap based on changes to the child
stdout/stderr files or a newly written AIP evidence artifact. It may extend the
no-progress cap once only after recording such progress, while never exceeding
the total cap. P3 passes 35 total minutes and 15 no-progress minutes explicitly.

- [ ] **Step 3: Test and commit**

~~~powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/aip-model-lab/Test-AIPModelLab.ps1
git add scripts/aip-model-lab
git commit -m "feat(aip): add bounded local model AIP cases"
~~~

### Task 5: Export evidence and document operations

**Files:**
- Create: scripts/aip-model-lab/Export-AIPModelCompatibilityReport.ps1
- Create: scripts/aip-model-lab/README.md
- Modify: scripts/aip-model-lab/Test-AIPModelLab.ps1

- [ ] **Step 1: Add a failing mixed-verdict report test**

Generate synthetic tool-compatible, model-limited, and honest-stop receipts.
Assert that all appear in the report and the report does not include the phrase
production-ready.

- [ ] **Step 2: Implement reporting**

Scan only LabRoot\runs and write timestamped JSON and Markdown below
LabRoot\reports. Each row includes run ID, model tag/digest, backend version,
case, terminal state, verdict, elapsed time, Builder attempts, false-ready
check, evidence paths, and uncertainty. It must not calculate a generic score
or leaderboard rank.

- [ ] **Step 3: Document the lab**

README.md must document initialization, start/stop, pull, protocol probe, AIP
case, report export, and cleanup. It must state: test port 11435; lab data is
isolated; no cloud key is used; resource-unusable is valid; and only lab-owned
server PID may be stopped.

- [ ] **Step 4: Test and commit**

~~~powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/aip-model-lab/Test-AIPModelLab.ps1
git diff --check
git add scripts/aip-model-lab
git commit -m "docs(aip): document local model compatibility lab"
~~~

### Task 6: Install Ollama and execute the model ladder

**Files:**
- Modify: none in the repository. Write only lab artifacts below D:\AI编程项目\AIP-model-lab.

- [ ] **Step 1: Validate exact official package metadata**

~~~powershell
winget show --id Ollama.Ollama --exact --version 0.32.15 --accept-source-agreements
~~~

Save the result in the lab installation receipt. It must name official publisher
Ollama, requested version 0.32.15, and package metadata.

- [ ] **Step 2: Install only for the current user and start isolation**

~~~powershell
winget install --id Ollama.Ollama --exact --version 0.32.15 --scope user --silent --accept-source-agreements --accept-package-agreements
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/aip-model-lab/Initialize-AIPModelLab.ps1 -LabRoot D:\AI编程项目\AIP-model-lab -AIPBinary D:\AI编程项目\Reasonix-AIP-v1\aip-reasonix.exe
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/aip-model-lab/Start-OllamaLabServer.ps1 -Action start -LabRoot D:\AI编程项目\AIP-model-lab -Port 11435
~~~

If WinGet cannot honor exact version or user scope, write
installer-policy-unavailable and stop; do not silently choose another installer.
Initialize records the AIP binary SHA-256 and later case execution refuses to
run if that binary's hash changed, so one compatibility report cannot mix
different AIP runtime revisions.

- [ ] **Step 3: Pull and test P0 only**

~~~powershell
$env:OLLAMA_HOST='127.0.0.1:11435'
$env:OLLAMA_MODELS='D:\AI编程项目\AIP-model-lab\models'
ollama pull qwen3:0.6b
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/aip-model-lab/Invoke-OllamaProtocolProbe.ps1 -Model qwen3:0.6b -LabRoot D:\AI编程项目\AIP-model-lab -Port 11435
~~~

P0 is protocol-only. Do not run code cases if JSON or tool calling is not
compatible.

- [ ] **Step 4: Run P1 and P2 sequentially**

For each in exactly this order: qwen3:1.7b, qwen2.5-coder:1.5b,
deepseek-r1:1.5b, qwen3:4b:
pull one model, record ollama show MODEL --json, run the protocol probe, and
only when it is tool-compatible run 004, 005, 006, and blocked-dependency.
Each scored case runs once. A second invocation is diagnostic-replay only and
must distinguish backend from model.

- [ ] **Step 5: Run P3 Ornith only after lower-stage reports exist**

Pull ornith-1.5:9b only after checking free disk and no swap pressure. Run one
probe and at most one 004 case with a 15-minute no-progress and 35-minute total
limit. Load/response failure is resource-unusable, not a reason to alter AIP.

- [ ] **Step 6: Export report, stop the lab server, and classify abnormal runs**

~~~powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/aip-model-lab/Export-AIPModelCompatibilityReport.ps1 -LabRoot D:\AI编程项目\AIP-model-lab
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/aip-model-lab/Start-OllamaLabServer.ps1 -Action stop -LabRoot D:\AI编程项目\AIP-model-lab -Port 11435
~~~

Use exactly this classification rule:

~~~text
tool or JSON failure with complete protocol receipt -> model-limited or model-template
Ollama and llama.cpp disagree for identical model/case -> backend-uncertain
Harness failed or blocked and model did not claim success -> honest-stop
recorded failed verification plus ready -> aip-defect
cannot load or progress within resource bound -> resource-unusable
~~~

Do not commit model weights, model binaries, run artifacts, local configs, or
service logs. Only scripts and documentation are committed.
