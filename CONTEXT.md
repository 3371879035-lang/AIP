# AIP Clean Core Domain Context

This file defines the stable domain vocabulary for the AIP Clean Core branch.
Architecture and implementation documents use these terms consistently.

## Core Product Requirements

- The interaction model understands and explains the user's intended result in
  ordinary language. AIP does not substitute a fixed decomposition template for
  that understanding. Clear requests proceed directly; genuine ambiguity or a
  user-owned decision calls for clarification, not a confirmation box every turn.
- A rough idea can develop through ordinary conversation before work starts.
  Adapt to the information and feedback in that conversation, not three fixed
  user categories. Corrections must replace the old interpretation in later work.
- The working model chooses the language, algorithm, tools and implementation.
  Reuse mature capabilities; do not prescribe a detailed workflow or turn example
  tasks into universal language, command, version or path restrictions.
- Repeated implementation failures require a fresh diagnosis using observed
  failures, changes and verification evidence. The model must be able to revise
  the underlying approach or stop changing code, not only add another local fix.
  Historical lessons inform that choice; they are not proof that a new fix works.
- Work can pause and resume without making the user restate the goal. Independent
  conversations can run concurrently without overwriting shared project changes.
- Default automatic delivery applies results with a recoverable backup. A user
  request to review first takes precedence. State what was verified and what was
  not; partial verification does not forbid delivering a useful candidate.
  Independent model inspection is opt-in, not an extra default call. Explicit
  review reuses the sealed Attempt and Delivery in the same Run; it does not
  rerun implementation or application. Repeated-failure diagnosis remains active.
- Normal output is concise and understandable. Detailed execution and audit
  records remain available without becoming the default conversation.

These are requirements, not a claim that every behavior has passed current
end-to-end acceptance. Current source and fresh execution evidence determine the
implementation status; historical release reports do not.

## V1 Delivery Scope

The user selected trusted local use for V1 on 2026-11-07. Keep existing Authority,
backups, task continuity and honest verification. Do not silently enable dedicated
Windows accounts or tighten ordinary file access to make isolation tests pass.
Strong isolation from malicious scripts, including protection of AIP private
authentication material, is deferred. Keep the negative tests and report this
limitation; do not describe trusted-use acceptance as proof of strong isolation.

## Product Identity

### AIP

The product users interact with. AIP owns user-visible meaning, persistent work,
authority, evidence, acceptance, and delivery.

### Source Provenance

The historical origin of a mature implementation. Provenance remains visible
in Git history, licenses, open-source notices, and useful source comments. It
does not create a runtime owner, product identity, or second lifecycle.

### Capability Recomposition

Moving one mature implementation capability into the AIP architecture under an
AIP production owner. The migration unit is a capability such as model access,
context mechanics, a tool, terminal execution, or sandbox enforcement. A
complete legacy product, Controller, or Runtime is never the migration unit.

### Production Owner

The sole AIP module authorized to decide one class of product fact. An
implementation can be retained from an earlier codebase without retaining its
former production owner.

### Production Hot Path

The dependency and call graph reachable from the shipped `aip` product. A
legacy implementation may remain in source history or compatibility tests, but
its former product policy has exited only when it is no longer reachable from
this hot path.

## Interaction And Work

### Interaction Turn

One top-level user turn owned by AIP. Every Interaction Turn produces exactly
one explicit disposition: `chat`, `explore`, `clarify`, or `run`.

An Interaction Turn does not necessarily create persistent work. Ordinary
conversation remains lightweight.

### Task Contract Revision

An immutable revision of the user-confirmable goal, observable result,
constraints, non-goals, and unresolved decisions. It does not freeze the
model's implementation choices such as language, algorithm, files, or commands
unless the user or repository explicitly requires them.

### Run

A persistent unit of work used when the request requires multiple steps,
durable progress, recovery, risk governance, or evidence-backed delivery. A
complex read-only audit can be a Run; a simple answer is not.

### Attempt

One bounded execution effort inside a Run. An Attempt failure is an execution
fact and does not by itself terminate the Run.

Pausing, transport interruption and process restart do not start a new
implementation: explicit continuation reopens the same Attempt and working
directory. Its signed versions preserve the interrupted intervals and user
actions. A genuine implementation retry or task-contract revision still creates
a new Attempt; verification-only continuation does not rerun implementation.

### Checkpoint

A durable restoration point for Run state, Authority, Attempt progress, and
Evidence relationships. It is not merely a chat transcript checkpoint.

## Authority And Execution

### Authority Grant

The single product decision describing what a Run may read, disclose, send,
write, delete, or affect externally. Execution capabilities and the Sandbox
consume this decision but cannot widen it.

### Execution Engine

The AIP-owned composition of model access, context mechanics, the low-level
Agent Loop, tools, terminal, Git, MCP/plugins, and sandbox enforcement. These
capabilities may retain mature source implementations, but the production graph
does not contain a complete legacy product Runtime or Controller object.

The Execution Engine receives an authorized task view and returns execution
facts, proposed actions, candidate artifacts, capability requests, and errors.
It cannot declare Run completion, Verification, Delivery, Authority approval,
or user-task satisfaction.

### Execution Fact

An observed event produced by execution: a tool action, command result, file
change, candidate artifact, execution error, or capability request. Execution
Facts are inputs to AIP governance, not product decisions.

### Sandbox

The existing operating-system enforcement implementation for filesystem,
process, and network restrictions. It enforces compiled Authority but does not
define product permission meaning.

## Evidence And Outcome

### Evidence

A sourced fact about the task or candidate, such as a diff, command result,
test result, artifact hash, or independent review finding.

### Evidence Ledger

The authoritative append-only relation between a Run, its Attempts, candidates,
and Evidence. Worker narration is not Evidence unless it points to an observed
fact.

### Verification

The strength of independent support for a candidate: `verified`,
`partially_verified`, or `unverified`.

### Delivery

What AIP offers or has delivered to the user: `none`, `candidate`, or
`delivered`. Delivery and Verification are independent.

### Presentation

A read-only user-facing projection of authoritative AIP facts. Presentation may
translate and compress facts, but cannot infer, modify, complete, or upgrade
Run, Authority, Verification, or Delivery.

## Ownership Rule

One fact has one authoritative owner. This does not mean one giant object owns
the whole system. Interaction Turn, Task Contract Revision, Run, Authority
Grant, Evidence Ledger, Verification, and Delivery remain separate records
linked by stable identifiers.
