# AIP Alpha.5 Control Inversion Implementation Plan

**Goal:** Make AIP the only user-facing turn host for chat, exploration, and execution while retaining the existing runtime as an internal capability layer.

**Architecture:** A single AIP turn host classifies every top-level turn as `chat`, `explore`, or `execute`. Chat remains a zero-extra-call conversation path; execute keeps the existing evidence, Harness, and checker boundaries. Product identity and new state paths are AIP-only.

**Boundaries:** Preserve the current branch, Alpha.4 build, and untracked artifacts. Do not rename the Go module in this release. Do not add automatic skills, cross-project learning, or a new agent role.

## Work

1. Add regression coverage proving all top-level turns enter the host exactly once.
2. Replace conditional AIP routing with a host-owned `TurnDisposition`; route uncertain work to read-only exploration.
3. Move the conversation and task spans behind a runtime port and remove the old conditional fallback API.
4. Keep a single execution state authority and delete the superseded coordinator/parent-builder entry points.
5. Make AIP the unconditional desktop identity and default state namespace; retain upstream naming only in legal attribution and internal compatibility readers.
6. Run targeted, package, desktop, frontend, build, and distribution verification before producing Alpha.5.
