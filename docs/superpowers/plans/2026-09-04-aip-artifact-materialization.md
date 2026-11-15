# AIP Artifact Materialization Implementation Plan

**Status:** Completed on 2026-09-04 in core commit `de8dbf589`.

> **For agentic workers:** Execute this plan sequentially. Do not add a format
> exception to Host, Authority, Run, or Delivery code to make a fixture pass.

**Goal:** Let the AIP Execution Engine consume an exact, authenticated and
authorized task input as text or an image without restoring a hidden evidence
path or a complete legacy attachment runtime.

**Architecture:** A new `internal/aip/artifact` capability owns bounded local
materialization of task inputs. It receives only `work.InputArtifact` records,
revalidates their identity immediately before use, and exposes one generic
`inspect_artifact` tool. DOCX parsing uses ZIP/XML from the standard library;
PDF text extraction reuses the mature local `pdftotext`/installed-Python-library
implementation currently buried in `internal/control`; image bytes use the
existing structural `tool.ImageTool` channel. Authority remains the only
product permission owner and the low-level Agent Loop remains only a caller.

**Tech Stack:** Go 1.26, standard-library ZIP/XML and MIME detection, existing
Tool/ImageTool protocol, existing provider image channel, existing process and
secret-environment helpers.

---

## Owner Transfer

```text
replaces:
  control.readFileRef owning PDF interpretation as product behavior
  binary task inputs being visible in the Contract but unusable by Execution

new owner:
  internal/aip/artifact owns bounded local materialization

retained implementation:
  pdftotext/Python-library extraction mechanics
  Tool/ImageTool dispatch and provider image transport
  AIP Work input identity and Authority Gate

exit proof:
  AIP can inspect authorized external DOCX, text-layer PDF, and image inputs
  an unregistered sibling remains inaccessible
  a changed input is rejected before bytes reach the model
  control delegates PDF extraction and contains no extractor subprocess logic
```

## Frozen Scope

- No OCR, cloud conversion, network upload, shell tool, or new dependency.
- No claim that a text-only model understood an image.
- No automatic disclosure of local-only task inputs.
- No extension-, language-, runtime-, or fixture-specific rule in Host,
  Authority, Run, Verification, Acceptance, Delivery, or Presentation.
- No Desktop/CLI/ACP attachment wiring, parallel scheduler, or product rename.
- No broad directory grant and no automatic Authority widening.

## Task 1: Define failing capability tests

**Files:**
- Create: `internal/aip/artifact/inspect_test.go`
- Modify: `internal/aip/execution/engine_test.go`
- Modify: `internal/aip/authority/gate_test.go`

- [x] Prove one tool consumes a registered DOCX without shell access.
- [x] Prove PDF extraction is bounded and reports its local extractor.
- [x] Prove an image is returned through `ImageTool`, while its text result says
  that understanding depends on the selected model.
- [x] Prove mutation after registration is rejected and an unregistered sibling
  cannot be selected.
- [x] Prove AIP Engine exposes `inspect_artifact` only behind exact read and
  disclosure Authority.

## Task 2: Implement one AIP-owned artifact capability

**Files:**
- Create: `internal/aip/artifact/inspect.go`
- Create: `internal/aip/artifact/docx.go`
- Create: `internal/aip/artifact/pdf.go`

- [x] Match requests against exact Contract input paths and revalidate SHA-256.
- [x] Bound file size, extracted text, archive entry expansion, stderr, and
  subprocess duration as capability resource limits, not user policy.
- [x] Extract DOCX text from the standard Word XML parts without running shell.
- [x] Move the existing PDF subprocess mechanics into the new package and use
  `proc.SetCancelKillsTree`, `proc.HideWindow`, and `secrets.ProcessEnv`.
- [x] Return image data URLs through the existing structural image channel.

## Task 3: Compose it into AIP and remove the old parser owner

**Files:**
- Modify: `internal/aip/execution/engine.go`
- Modify: `internal/aip/authority/gate.go`
- Modify: `internal/control/refs.go`
- Modify: `internal/control/refs_test.go`

- [x] Register the artifact tool from the authenticated Contract inputs.
- [x] Add only the generic read/disclose action to the existing Authority Gate.
- [x] Make legacy reference rendering delegate to the AIP artifact extractor.
- [x] Delete PDF executable discovery, subprocess, buffer, timeout, and Python
  script ownership from `internal/control`.

## Task 4: Verify and record the transfer

**Files:**
- Create: `docs/aip/AIP_ARTIFACT_MATERIALIZATION_STAGE_RESULT.zh-CN.md`
- Modify: `docs/superpowers/specs/2026-09-02-aip-clean-core-capability-migration.md`

- [x] Run focused artifact, Authority, Execution, Control, Host, and E2E tests.
- [x] Run `go test ./internal/aip/... -count=3`, `go vet ./...`, full repository
  tests, and `git diff --check`.
- [x] Record production/test delta, default model-call delta, old responsibility
  removed, retained limits, and unrelated repository failures exactly.

## Completion Rule

This stage completes only when materialization is one AIP capability consuming
the existing Contract and Authority, the old Control package no longer owns PDF
extraction mechanics, and negative tests prove exact-input confinement and
identity revalidation. Passing one Word or PDF fixture alone is not completion.
