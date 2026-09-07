# AIP Configured Model Composition Plan

> Execute inline using executing-plans. Continues the approved capability-by-capability migration; no new product or sandbox design.

**Goal:** AIP Compose creates its model connections from an explicitly selected configuration, without boot.Build or a Controller dependency.

**Architecture:** Move the existing configured Provider constructor to internal/aip/model. Remove the old implementation and migrate all existing call sites. Reuse config parsing and Provider protocols. Compose accepts either explicit low-level Providers or a configuration source, never ambiguous mixtures. Harness remains injected until its own stage.

**Tech Stack:** Existing Go config, provider registry/protocols, AIP Host and Compose.

## Decisions

- Do not call LoadForRoot or the edit-loader default/migration chain. Decode a single explicit existing configuration snapshot with the existing TOML parser, encoding utility and config types. The new configured composition resolves api_key_env from the process environment only; unmigrated callers retain their existing credential resolution through the migrated constructor. No implicit legacy home/.env lookup in AIP startup or new configuration format.
- Reuse the default model specified in that file when the role has no explicit selection. Unknown model, missing required credentials, invalid config, and unsupported provider fail before AIP state creation. Do not silently select another model.
- The loader only consumes model/proxy configuration. Legacy Agent prompts, approval, Goal, hooks, tools, and sandbox policy do not become AIP product decisions.
- Preserve all existing Provider options, including effort, custom headers/body, vision and Responses stateful behavior. Do not change protocol implementations.
- No CLI/Desktop cutover, plugin migration, new Harness, installation or remote push in this slice.

## Checklist

- [x] Add failing configured Compose and factory tests.
- [x] Move Provider constructor to AIP model; delete old constructor and migrate callers.
- [x] Add strict explicit model configuration loading and integrate into the existing Compose function.
- [x] Test local HTTP streaming into AIP Chat, model options, invalid input before state creation, and absence of old Controller dependencies.
- [x] Run model/Compose, AIP, boot/CLI and Desktop compile checks, vet and diff checks. CLI statusline and Desktop stdversion failures reproduced at the clean starting revision; recorded, not masked.
- [x] Record migration delta and remaining composition gaps; save local checkpoint.

## Review Correction

The initial strict edit-loader reuse was rejected by a new failing test: an empty
file inherited the legacy default model when its environment key existed. The
final loader uses the same TOML format and parser without old product defaults
or normalization. A separate failing HTTP assertion exposed old credential-file
resolution; new AIP composition now resolves only explicit process environment
names. Neither case is fixed by selecting a fallback model or changing home paths.
