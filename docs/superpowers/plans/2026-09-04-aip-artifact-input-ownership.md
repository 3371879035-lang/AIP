# AIP Artifact Input Ownership Implementation Plan

**Status:** Completed on 2026-09-04 in core commit `b57b253cf`.

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make user-supplied files first-class, authenticated AIP task inputs with exact-file Authority, so no hidden evidence directory can override an explicit input.

**Architecture:** The product entry supplies input specifications and one Authority Scope. Work registers stable file identity into the authenticated Task Contract; Authority independently grants exact local-read and model-disclosure access; Execution receives only the resulting Contract and Grant. Existing generic file tools remain the consumer, and no document-format policy or parser is added in this stage.

**Tech Stack:** Go 1.26, existing AIP Work/Authority/Host/State/Execution packages, SHA-256 file identity, deterministic and E2E tests.

---

## Owner Transfer

```text
replaces:
  user input represented only by prose or a broad directory root
  hidden approved-evidence path deciding whether an explicit file is usable

new owners:
  Work Task Contract owns which exact files are task inputs
  Authority Grant owns local-read and model-disclosure permission independently

retained implementation:
  generic read_file tool, Authority Gate, authenticated Task Contract storage,
  Candidate isolation, model/Session/Agent Loop

exit proof:
  exact input survives persistence and recovery with identity and digest
  a listed file is usable without authorizing its sibling directory contents
  an unlisted sibling remains denied
  changed input cannot be silently consumed by continuation
```

## Frozen Scope

- No Word, PDF, image, archive, OCR, language, runtime, or extension-specific branch.
- No parser, Terminal, Git, MCP/plugin, network, Desktop, CLI, or ACP wiring.
- No second permission object and no automatic Authority widening.
- No copying an input into Candidate merely to bypass Authority.
- No broad parent-directory authorization when the entry supplied one file.
- No change to Run, Attempt, Verification, Acceptance, Delivery, or presentation semantics.

### Task 1: Register stable task inputs

**Files:**
- Create: `internal/aip/work/input.go`
- Modify: `internal/aip/work/records.go`
- Test: `internal/aip/work/input_test.go`
- Test: `internal/aip/work/records_test.go`

- [x] **Step 1: Write failing input identity tests**

Cover a regular file, a symlink rejection, mutation during/after registration,
and accessor-copy behavior. The registered value must include an AIP input ID,
absolute resolved path, display name, media type supplied as metadata, byte size,
SHA-256 digest. Model disclosure is deliberately absent from this record and
remains an Authority decision.

- [x] **Step 2: Run the focused Work tests and confirm the new API is absent**

Run:

```powershell
& 'C:\Users\huani\.cache\aip-dev\go1.26.5\bin\go.exe' test ./internal/aip/work -count=1
```

Expected: compile failure for `work.RegisterInputs` or the new input types.

- [x] **Step 3: Implement generic registration and Contract persistence**

Add these public inputs without format dispatch:

```go
type InputSpec struct {
    Path        string
    DisplayName string
    MediaType   string
}

type InputArtifact struct {
    ID              string `json:"id"`
    Path            string `json:"path"`
    DisplayName     string `json:"display_name"`
    MediaType       string `json:"media_type,omitempty"`
    Size            int64  `json:"size"`
    SHA256          string `json:"sha256"`
}
```

`RegisterInputs` must reject blank/missing/directory/symlink inputs, hash an
opened regular file, compare pre/post identity, preserve order, and assign
`input-0001` style IDs. `TaskContractRevision` stores a defensive copy of the
registered inputs inside its authenticated wire representation.

- [x] **Step 4: Prove persistence and tamper rejection**

The restored Contract must return byte-equivalent input metadata; modifying an
input path or digest in serialized JSON must fail authentication.

### Task 2: Compile exact-file Authority

**Files:**
- Modify: `internal/aip/authority/authority.go`
- Modify: `internal/aip/authority/gate.go`
- Test: `internal/aip/authority/authority_test.go`
- Test: `internal/aip/authority/gate_test.go`

- [x] **Step 1: Write failing exact-file tests**

Prove that an explicitly granted file passes `AllowsReadPath` and, only when
separately granted, `AllowsDisclosurePath`; a sibling in the same directory
must remain denied. Roots and exact files may coexist without implying one
another.

- [x] **Step 2: Add exact files to Scope and Grant**

Add `ReadFiles` and `DisclosureFiles` to `Scope`, `GrantSpec`, authenticated
Grant wire data, copy accessors, validation, and path checks. Canonicalization
must require existing regular non-symlink files. Do not turn file paths into
their parent roots.

- [x] **Step 3: Validate task inputs against the explicit Scope**

Add one mechanical validator that requires every registered input to have
`READ_LOCAL` exact/root coverage. Whether the model sees the input is decided
only by the Grant's independent disclosure paths; the Contract carries no
duplicate permission bit. The validator may reject but may not add Authority.

### Task 3: Bind inputs at the AIP Host

**Files:**
- Modify: `internal/aip/host/host.go`
- Modify: `internal/aip/execution/engine.go`
- Modify: `internal/aip/e2e/authority_ingress_e2e_test.go`
- Modify: other AIP test fixtures only where the Contract constructor changes

- [x] **Step 1: Write failing E2E tests**

Create two files in one external directory. Supply only the first as a
`TurnRequest` input and exact-file Authority. Prove the Run can read the listed
file, the sibling is denied by the Gate, and the persisted Contract contains
only the listed file.

- [x] **Step 2: Register before state or Candidate publication**

Extend `TurnRequest` with `Inputs []work.InputSpec`. For a new Run, validate and
hash inputs before assigning persistent IDs or creating Candidate directories;
then validate them against Scope and pass them into the authenticated Contract.

- [x] **Step 3: Expose only authorized input metadata to Execution**

The execution prompt may list the exact path and metadata only for inputs whose
Grant permits disclosure. It must not expose local-only paths or contents to
the model.

- [x] **Step 4: Stop continuation on changed input identity**

Before resuming, re-open each persisted input without following a leaf symlink
and verify size and SHA-256. A changed or missing input prevents a new Attempt;
it does not silently revise the Contract or Grant.

### Task 4: Verify and record the transfer

**Files:**
- Create: `docs/aip/AIP_ARTIFACT_INPUT_OWNERSHIP_STAGE_RESULT.zh-CN.md`
- Modify: `docs/superpowers/specs/2026-09-02-aip-clean-core-capability-migration.md`

- [x] **Step 1: Run focused and repeated AIP tests**

```powershell
& 'C:\Users\huani\.cache\aip-dev\go1.26.5\bin\go.exe' test ./internal/aip/work ./internal/aip/authority ./internal/aip/state ./internal/aip/host ./internal/aip/execution ./internal/aip/e2e -count=1
& 'C:\Users\huani\.cache\aip-dev\go1.26.5\bin\go.exe' test ./internal/aip/... -count=3
```

- [x] **Step 2: Run static and repository checks**

```powershell
& 'C:\Users\huani\.cache\aip-dev\go1.26.5\bin\go.exe' vet ./...
& 'C:\Users\huani\.cache\aip-dev\go1.26.5\bin\go.exe' test ./... -count=1
git diff --check
```

- [x] **Step 3: Record exact scope and remaining boundary**

Report production/test line delta, model-call delta, deleted old responsibility,
owner count, all test outcomes, and explicitly state that binary document/image
understanding and shipped product entry wiring remain unimplemented.

## Completion Rule

An explicit file is a durable AIP Task Contract input and is independently
authorized for exact local read and, when selected, model disclosure. Neither Worker nor a
legacy evidence directory can add, remove, broaden, or reinterpret that input;
recovery refuses changed bytes before creating another Attempt.
