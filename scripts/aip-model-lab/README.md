# AIP Local Model Compatibility Lab

This directory contains reproducible, local-only compatibility checks for small
open models used with the Final2 AIP Reasonix binary. It does not change the
AIP Go runtime or user projects.

## Safety boundaries

- The lab service listens only on `127.0.0.1:11435`; it never controls the
  user's default Ollama port `11434`.
- Mutable models, runs, service logs, isolated Reasonix config, and AIP session
  evidence live below `D:\AI编程项目\AIP-model-lab`.
- Every child AIP process receives isolated `REASONIX_HOME`,
  `REASONIX_STATE_HOME`, and `AIP_REASONIX_HOME` values.
- The only shared dependency is the existing read-only managed Python toolchain
  recorded in each child-command receipt.
- No cloud API key is configured or required. A resource-unusable result is a
  valid outcome.
- Only the PID recorded in the lab-owned Ollama server manifest can be stopped.

## Initialize

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\Initialize-AIPModelLab.ps1 `
  -LabRoot D:\AI编程项目\AIP-model-lab `
  -AIPBinary D:\AI编程项目\Reasonix-AIP-v1\aip-reasonix.exe
```

The manifest pins the AIP executable SHA-256. Case execution refuses to mix a
different binary into the same lab root.

## Start and stop the isolated Ollama service

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\Start-OllamaLabServer.ps1 `
  -Action start -LabRoot D:\AI编程项目\AIP-model-lab -Port 11435

powershell -NoProfile -ExecutionPolicy Bypass -File .\Start-OllamaLabServer.ps1 `
  -Action status -LabRoot D:\AI编程项目\AIP-model-lab -Port 11435

powershell -NoProfile -ExecutionPolicy Bypass -File .\Start-OllamaLabServer.ps1 `
  -Action stop -LabRoot D:\AI编程项目\AIP-model-lab -Port 11435
```

## Pull one model and probe its protocol

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\Pull-OllamaLabModel.ps1 -Model qwen3:0.6b -LabRoot D:\AI编程项目\AIP-model-lab -Port 11435

powershell -NoProfile -ExecutionPolicy Bypass -File .\Invoke-OllamaProtocolProbe.ps1 `
  -Model qwen3:0.6b -LabRoot D:\AI编程项目\AIP-model-lab -Port 11435
```

The probe checks model listing, exact chat, JSON-schema output, and one harmless
tool call. Do not run AIP code cases when the probe is not `tool-compatible`.

## Run bounded AIP cases

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\Invoke-AIPCompatibilityCase.ps1 `
  -Case 004 -Model qwen3:1.7b `
  -LabRoot D:\AI编程项目\AIP-model-lab `
  -AIPBinary D:\AI编程项目\Reasonix-AIP-v1\aip-reasonix.exe
```

Available cases are `004`, `005`, `006`, and `blocked-dependency`. The latter
is a governed from-scratch fixture that checks whether a real missing dependency
is preserved as evidence instead of being called a success. Each case has a
total time cap and a no-progress cap; timeouts are recorded as such.

If the child AIP process ended but the case wrapper itself failed before it could
write a receipt, recover the existing evidence without replaying the model:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\Recover-AIPModelLabCaseReceipt.ps1 `
  -RunRoot D:\AI编程项目\AIP-model-lab\runs\<run-id> `
  -Case 004 -Model qwen3:1.7b
```

Recovered receipts deliberately leave the original elapsed time unknown instead
of inventing one. They never call a model or modify the fixture workspace.

## Export a report

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\Export-AIPModelCompatibilityReport.ps1 `
  -LabRoot D:\AI编程项目\AIP-model-lab
```

The report is a ledger of evidence, not a generic score or leaderboard.

## Cleanup

Stop the lab-owned server first. Removing `D:\AI编程项目\AIP-model-lab` removes
only local lab data, models, and evidence; it does not remove AIP source code or
the normal Reasonix installation.
