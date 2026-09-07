# AIP Plugin Capability Composition Plan

> Execute with executing-plans under the approved capability recomposition contract.

**Goal:** Reuse MCP transport/discovery/tool implementations under AIP-owned per-execution authorization and lifecycle, without importing boot or Controller.

**Architecture:** Move configuration-to-transport mapping to toolset and remove the equivalent mapping from boot. Existing legacy callers append their remaining product policy explicitly. AIP consumes transport facts, compiles current Grant into launch settings, connects a fresh plugin Host per execution, binds discovered tools to the same Authority Gate, and closes connections before returning execution facts. No configuration Source or remote readOnlyHint grants authority.

**Tech Stack:** Existing Go config.PluginEntry, plugin.Host/Spec, tool.Registry, Authority Gate, Sandbox and Agent Protocol.

## Scope

- No new sandbox, persistent approval store, task state machine, default plugin, or model call.
- Plugin entries are explicit host composition inputs, never Worker-provided configuration.
- Uninspected remote operations require existing ExternalEffect and SendToNetwork capabilities, independent of readOnlyHint. Local plugin processes consume existing process/sandbox capabilities; no silent unconfined fallback.
- Startup failure is an execution fact; denial is a capability request. Neither directly terminates Run or declares completion.
- New entry/configuration and tool catalogs are copied; no shared connection across Runs or live catalog mutation.
- Product installation, full Desktop cutover, plugin marketplace/install workflows and non-Run plugin exploration remain outside this step.

## Steps

- [x] Add failing configuration and real MCP execution tests.
- [x] Extract transport mapping, delete old mapping and retain explicit legacy-only policy at its caller.
- [x] Compile plugin launches and discovered-tool calls through the current AIP Authority.
- [x] Compose per-execution MCP lifecycle into Engine and expose configured plugins in Compose.
- [x] Verify no unauthorized connection, honest failure facts, cancellation/closure, independent executions, and no legacy product dependencies.
- [x] Run regression, vet, inspect changes and record remaining product gaps without calling this complete Desktop fusion.

## Review Resolution

The reused opaque transports are not a narrow confidentiality sandbox. All
stdio activation consumes existing explicit host-process, read/write, network,
credential, disclosure and external-effect consent on every OS. Remote
activation consumes network, credential, disclosure and external-effect consent.
No secret-string guessing, command rules, new capability or backend was added.
The child sandbox remains defense in depth; overall local launch evidence says
host/uncontrolled even on platforms with child confinement.

Startup interruptions do not consume the implementation-failure budget. The
same two failed attempts reuse authenticated diagnosis evidence across later
interruptions. These invariants have failing-then-passing regressions.

Final scope result: docs/aip/AIP_PLUGIN_COMPOSITION_STAGE_RESULT.zh-CN.md.
Whole-repository regression is NOT fully green; the result records failures,
isolated reruns, platform limitations and skipped tests. No product release.
