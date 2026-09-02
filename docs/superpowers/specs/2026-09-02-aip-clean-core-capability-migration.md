# AIP Clean Core Capability Migration

**Status:** Companion to the Clean Core design; awaiting user review

**Source baseline:** `34af76be31668b40a710e98e44c50a82ab9ff333`

**Alpha.11 source:** `ca32ec0616bbb0e37e77e8217c9a62e604b7a049`

## Migration Rules

1. Migrate capabilities and behavior, not Alpha.11 directory trees.
2. Migrate black-box tests before the implementation they constrain.
3. Reuse mature Reasonix-origin implementation only below the Execution Runtime
   seam.
4. A migrated adapter cannot hold the complete Reasonix Controller.
5. Every new authority path replaces the corresponding old path in the AIP
   binary; no long-lived dual production path is allowed.
6. Deferral means “not in the first vertical slice,” not “discarded.”

## Classification

- **Reuse directly:** retain the clean baseline implementation and test it
  through its existing deep interface.
- **Reuse through adapter:** retain implementation behind the new Execution
  Runtime seam.
- **Migrate behavior:** port invariants and black-box tests, then write a new
  implementation owned by Clean Core.
- **Extract selectively:** move a proven algorithm or persistence primitive only
  after its new owner and interface are established.
- **Do not migrate:** keep only as historical evidence.
- **Defer:** exclude from the first vertical slice and schedule later.

## Capability Table

| Capability | Clean baseline source | Alpha.11 source/evidence | Decision | First slice |
|---|---|---|---|---|
| Provider and model transport | `internal/provider` | Used throughout Alpha.11 | Reuse through adapter; no rewrite | Yes |
| Low-level Agent Loop | `internal/agent` | Alpha.11 parent and Worker execution | Reuse through adapter without Controller lifecycle | Yes |
| Tool registry and tool execution | `internal/tool`, built-in tools | Authority projections and Worker tools | Reuse through adapter; initial grant exposes only fixture-safe tools | Yes |
| Filesystem write tools | clean tool implementation | Alpha.11 permission-gate tests | Reuse implementation; migrate authority behavior | Yes |
| Shell and terminal execution | clean execution implementation | Python/toolchain failures are evidence | Reuse later through adapter; not needed by the language-neutral first fixture | No |
| Git mechanics | clean Git tools/worktree support | Candidate and rollback behavior | Reuse through adapter when a slice needs Git | No |
| Sandbox | `internal/sandbox`, platform enforcement | Alpha.11 Authority compilation | Reuse directly; never replace or reinterpret | Yes, minimal filesystem enforcement |
| Plugin and MCP execution | `internal/plugin` and clean registries | Alpha.11 external-effect tests | Reuse through adapter after Authority completion | No |
| Session mechanics | clean agent/session implementation | Alpha.11 parent sessions and receipts | Reuse only for execution context; never as Run authority | Yes, transient |
| Workspace isolation | `internal/worktree`, `internal/workspacelease` | Alpha.11 workspace and parallel tests | Extract/select clean primitives; first slice uses one isolated copy | Yes |
| Desktop shell and frontend mechanics | `desktop` baseline | Alpha.11 branding, workbench, tab tests | Defer; later wire to AIP records, not Reasonix state | No |
| Ownership contract | none in clean baseline | `docs/AIP_REASONIX_OWNERSHIP_CONTRACT.zh-CN.md` | Migrate behavior and terminology into `CONTEXT.md` and Clean Core tests | Yes |
| Anti-shell E2E | none in clean baseline | ownership tests and matrix | Migrate behavior; rewrite tests without `internal/control` imports | Yes, applicable subset |
| Interaction admission | Reasonix conversation flow | optional `aip_enter_task` | Do not migrate implementation; redesign explicit turn result | Yes |
| Fixed user-type routing | none required | historical three-type/prompt work | Do not migrate; use dynamic turn facts | No |
| Task understanding and correction | none in clean baseline | TaskFreezer and correction tests | Migrate behavior; new immutable Task Contract Revision | Basic contract now; correction later |
| FrozenTask implementation | none | Alpha.11 graph/native structure | Do not copy; only preserve user-meaning invariants | No |
| Run identity and state | none | GraphRunner, Run store, receipts | Migrate behavior; implement minimal Run owner first | Yes |
| Attempt ledger | none | GraphRunner ledger | Extract selectively after minimal Run interface is proven | One Attempt only |
| Checkpoint and resume | clean session checkpoints are not AIP checkpoints | Alpha.11 Run snapshot and ResumeManifest | Migrate behavior later; do not copy duplicate manifests | No |
| Authority capabilities | none as AIP product policy | `AuthorityEnvelope`, ownership tests | Migrate semantics and tests; new Authority owner | Minimal read/write grant |
| Risk facts and approval | clean tool metadata and sandbox facts | Alpha.11 ScopeRiskFacts and Host decision port | Extract facts selectively; complete in Authority sub-project | No external effects in first slice |
| Execution Runtime seam | none | Worker port still reaches Controller in several paths | New narrow interface with Mock and Reasonix adapters | Yes |
| Alpha.11 `internal/aip/adapter` | none | 5,000+ production lines, imports `internal/control` | Do not migrate; consult as failure and capability source | No |
| Alpha.11 `internal/aip/native` lifecycle | none | 12,000+ production lines, many `internal/control` imports | Do not migrate wholesale | No |
| Graph algorithms | none | `internal/aip/graph` | Extract only after Run/Attempt ownership is established | No |
| Harness mechanics | clean test/process tools | Alpha.11 runtime/Harness | Migrate behavior; first slice uses deterministic real-entry verifier | Yes |
| Fresh-context Checker | provider and Agent Loop | Alpha.11 checker package | Defer until Harness/Evidence path is stable | No |
| Evidence registry | none | Evidence receipts and Run snapshot links | Migrate behavior; new append-only ledger | Yes, minimal |
| Acceptance policy | none | claim validation and Harness ownership tests | Migrate behavior; first slice checks one deterministic contract | Yes |
| Delivery state | none | Alpha.11 Delivery reports and records | Migrate behavior; separate from Run and Verification | Yes |
| Presentation | Reasonix transcript rendering | Alpha.11 L1 delivery projection | Rewrite; no status inference from prose | Yes |
| Repeated-failure diagnosis | none | RepairScope, patch metrics, graph routing | Migrate behavior after multi-Attempt continuity exists | No |
| Anti-patch structural/local decision | none | Alpha.11 failure-diagnosis tests | Mandatory V1 sub-project, not part of first slice | No |
| Word and DOCX ingestion | basic attachment mechanics | Alpha.11 attachment authority fixes | Defer; later place behind AIP input module | No |
| PDF text extraction | none or external tools | Alpha.11 native parser addition | Defer; selectively reuse parser implementation only after input ownership | No |
| Images and vision adaptation | provider image capability | Alpha.11 ref/attachment notes | Defer to artifact ingestion | No |
| Parallel independent Runs | workspace leases and independent controllers | Alpha.11 unit/Desktop tests | Defer; retain baseline concurrency primitives | No |
| Long-term memory and feedback | none required for V1 core | experience, feedback, projectmemory | Do not migrate into V1 Clean Core; future research | No |
| Semantic compiler and formal experiments | none required for first slice | `internal/aip/semantic` | Defer; evaluate separately against V2 research value | No |
| Interaction evaluation suites | none | `internal/aip/interactioneval` | Keep as research evidence; do not import into product core | No |
| Competition-only material | none | release docs and fixtures | Do not migrate | No |

## Tests To Migrate First

The first slice rewrites these behaviors without copying old imports:

1. Worker `done` cannot override missing or failed Harness evidence.
2. Mock and Reasonix execution preserve the same AIP state semantics.
3. Worker capability requests cannot widen Authority.
4. Presentation hides runtime terms by reading typed records only.
5. Ordinary chat creates no Run or engineering Authority.
6. A top-level turn cannot end without an explicit disposition.
7. The AIP composition root excludes `internal/control` and old product policy.

Later sub-projects migrate:

- explicit attachment input versus local/model/network capabilities;
- correction invalidating an older Task Contract Revision;
- Attempt failure versus Run failure;
- Checkpoint restoration of Authority and Evidence;
- repeated-failure diagnosis before a third write;
- independent Run concurrency and same-workspace lease behavior.

## Historical Evidence Kept Outside The New Lifecycle

The following Alpha.11 materials remain readable from the frozen commit rather
than being copied into the new branch:

- complete `internal/aip/adapter` and `internal/aip/native` implementations;
- ownership audit and migration narrative;
- paid-evaluation outputs and competition release material;
- document parser patches;
- UI projections and compatibility paths;
- fixture packages that are not needed by the first slice.

This preserves failure knowledge without making the old lifecycle a dependency.
