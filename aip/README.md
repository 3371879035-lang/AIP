# AIP-Reasonix native contract

This directory contains the language-neutral AIP contract used by the Go
mainline and the TypeScript compatibility line.

- `spec/contracts.v1.3.schema.json` defines the current semantic authoring,
  Canonical Program, coverage, Worker manifest, and self-host evidence views.
  `spec/contracts.v1.2.schema.json` remains the runtime-observation extension.
  Neither model output nor observation data can authorize commands or declare
  success.
- `toolchains.v1.2.json` pins external observer tools outside the repository.
- `prior-art/` records the source, license, absorbed design, and rejected
  surface for non-trivial external components.
- `spec/contracts.v0.8.schema.json` remains the native runtime compatibility
  schema.
- `testdata/canonical-v0.8.*` is the current cross-runtime canonical JSON golden.
- The v0.6 schema and golden remain frozen compatibility fixtures.
- Model output is always a candidate. Scope, commands, state, and success are
  runtime-owned fields.
- `../docs/AIP_V1_ALPHA_ACCEPTANCE.zh-CN.md` records the verified first-version
  Alpha boundary, real-run evidence, local build identity, and deferred work.

The upstream source is pinned in `UPSTREAM.lock`. The official `reasonix`
installation is not overwritten by this fork.
