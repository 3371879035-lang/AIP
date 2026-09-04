# AIP Clean Core Domain Context

This file defines the stable domain vocabulary for the AIP Clean Core branch.
Architecture and implementation documents use these terms consistently.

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
