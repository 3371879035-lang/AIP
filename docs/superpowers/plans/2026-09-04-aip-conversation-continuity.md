# AIP Conversation Continuity Plan

**Status:** Completed by `aa2abd24c`; evidence is recorded in
`docs/aip/AIP_CONVERSATION_CONTINUITY_STAGE_RESULT.zh-CN.md`.

**Goal:** Make ordinary chat, exploration, clarification, and task admission
share one AIP-owned parent conversation without adding another model call or
restoring the legacy Controller as product owner.

## Ownership transfer

```text
replaces: stateless ProviderDecider requests containing only system + current user input
new owner: AIP Interaction owns which completed turn meanings enter the parent conversation
retained implementation: agent.Session provides thread-safe context storage mechanics only
exit proof: follow-up requests contain prior AIP turn results; separate deciders remain isolated
```

One `ProviderDecider` belongs to one AIP conversation. It serializes top-level
turn admission for that conversation, while separate conversations use separate
instances and remain independently runnable.

## Implementation

1. Add failing tests proving a second turn receives the first user input and
   validated AIP result, and that a failed turn is not committed to context.
2. Give `ProviderDecider` one retained `agent.Session` initialized with the AIP
   interaction system contract.
3. Build each provider request from the session snapshot plus the current user
   input.
4. Only after strict decode and semantic validation succeeds, append the user
   input and a deterministic JSON representation of the AIP result.
5. Serialize this snapshot/call/commit sequence per conversation; do not add a
   global lock or Run scheduler.
6. Prove chat remains one model call and creates no persistent Run state.
7. Run focused tests, repeated AIP tests, `go vet`, full repository tests, and
   `git diff --check`.

## Non-goals

- No Desktop, CLI, or ACP wiring in this substep.
- No new conversation persistence format or second transcript.
- No legacy Controller, Coordinator, Planner, or complete Runtime composition.
- No extra classifier, summarizer, model call, user-type route, or keyword list.
- No terminal, sandbox, Harness, or Authority change.

## Acceptance

- Follow-up turns receive prior validated AIP meaning in the same parent context.
- Invalid or interrupted turns leave no committed conversation residue.
- Each successful top-level turn makes exactly one provider call.
- Two AIP conversations cannot see each other's history.
- Run/Attempt/Authority/Evidence state remains separate from conversation context.
