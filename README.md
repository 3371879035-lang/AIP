# AIP

> 人-AI协作编程工具

AIP is an independent personal Alpha for helping people and AI collaborate on
real programming work. It is built by modifying the MIT-licensed
[DeepSeek-Reasonix](https://github.com/esengine/DeepSeek-Reasonix) source
kernel. AIP is not an official Reasonix release, plugin, or affiliated product.

## What AIP v1 does

Most AI coding tools make a user either write a very precise prompt or review a
large generated patch line by line. AIP v1 makes the division explicit:

```text
Person: state the desired outcome, boundaries, and value choices
       ↓
L1 parent session: restate and align the task in understandable language
       ↓
Model-native agent loop: inspect, implement, run tools, observe, and revise
       ↓
Optional L2: planning, research, recovery, or method redesign when needed
       ↓
Harness + fresh-context checker: establish what actually happened
       ↓
L1 delivery: explain files/modules/behavior, evidence, risk, and rollback
```

The execution loop remains one continuous model session. L2 is an optional,
read-only method responsibility, not a permanently active second coding agent.
The checker receives the frozen objective, artifacts, diff, and mechanical
evidence, but not the executor's private reasoning transcript.

## Human-facing behavior

- L1 restates the requested outcome, boundaries, and non-goals before work.
- Clear, low-risk tasks proceed without a blocking questionnaire. Ambiguities
  about value, permission, or irreversible risk are asked one at a time.
- For a new project, delivery is organized by created files, modules, and their
  functions. For an existing project, it is organized by changed modules and
  observable behavior rather than a demand for line-by-line review.
- Delivery distinguishes verified facts, partial work, unknowns, and manual
  acceptance items. It also describes the chosen approach, alternatives, risk,
  rollback path, and the basis for any pre-execution success estimate.

## Safety and model freedom

AIP does not prescribe the implementation method for normal work. Inside the
approved project sandbox, the model can choose ordinary files, commands,
tests, and repair steps. The host still enforces the non-negotiable parts:

- frozen user goal, authority envelope, and acceptance criteria;
- workspace boundaries, prohibited paths, hidden acceptance isolation, and
  dangerous-operation gates;
- a monotonic maximum of three code-writing attempts;
- candidate continuity between attempts and rejection of unchanged repeated
  method/evidence combinations;
- Harness-only technical verification and an independent final checker.

YOLO mode removes ordinary Reasonix tool confirmations. It never bypasses AIP
project boundaries, hidden-test isolation, or dangerous-operation rules.

When a required local service such as Docker or gamecore has not been started,
AIP records a `human-prerequisite` pause. That is not treated as a code defect
and does not consume a code-writing attempt.

## Configuration and launch

The AIP build prefers isolated data locations:

```powershell
$env:AIP_HOME = "D:\AIP\home"
$env:AIP_STATE_HOME = "D:\AIP\state"
```

`REASONIX_HOME` and `REASONIX_STATE_HOME` remain read-compatible fallbacks for
the inherited kernel. `AIP_HOME` and `AIP_STATE_HOME` always win when both are
present.

The intended Windows release artifacts are:

```text
AIP.exe
cli\aip.exe
AIP-v1-windows-amd64-portable.zip
```

Windows treats `AIP.exe` and `aip.exe` as the same path, so the desktop app
stays at the package root and the CLI is deliberately placed at `cli\\aip.exe`.

The competition build does not contact the upstream Reasonix update service.
Use an AIP release package to update it.

## Alpha boundaries

This version is for personal use and competition evaluation. It does not claim
unattended public reliability and does not include automatic Skill generation,
automatic cross-project learning, model fine-tuning, a new programming
language, or an independent hosted service.

The core engine is tested with deterministic fixtures and real engineering
experiments separately. An unsuccessful research experiment is reported as an
experiment result; it is never silently reclassified as a verified completion.

## Source and licenses

AIP preserves the upstream MIT [LICENSE](./LICENSE). See
[OPEN_SOURCE_NOTICES.md](./OPEN_SOURCE_NOTICES.md) for source provenance and
the main bundled dependency notices.

Technical acceptance records live in
[docs/AIP_V1_ALPHA_ACCEPTANCE.zh-CN.md](./docs/AIP_V1_ALPHA_ACCEPTANCE.zh-CN.md).
