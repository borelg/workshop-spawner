---
name: coding-squad
description: Use when implementing features, fixing bugs, or executing coding tasks with the squad agents (squad-lead, implementer, tester, critic) - orchestration workflow, dispatch contracts, review gates, fix loops and evidence rules. Load before dispatching any squad subagent.
---

# Coding Squad

A lean team for coding: one orchestrator (squad-lead), three specialists
(implementer, tester, critic), proven skills. Fresh context per dispatch,
review gates after every task, evidence before any completion claim.

## Tool mapping (opencode)

Skills speak in actions; map them to your runtime:

- Dispatch a subagent: opencode 1.x uses the `task` tool with
  `subagent_type: "<agent>"`; opencode 2.x uses the `subagent` tool with
  `agent: "<agent>"`. Agent names: `implementer`, `tester`, `critic`,
  `explore`, `general`.
- Run a command: `bash` (1.x) / `shell` (2.x).
- Track tasks: `todowrite` when available; otherwise keep a short markdown
  checklist in your reports.
- Load a skill: the `skill` tool with the bare id (e.g. `test-driven-development`).
- Read/search: `read`, `grep`, `glob`. Create/edit files: `write`, `edit`.

## The workflow

**0. Size the task.** A change you can show whole (a few lines, one obvious
fix) needs no ceremony: implement it test-first, run the checks, done.
Ambiguous or non-trivial work: load `brainstorming` and agree a design.
Multi-step work: load `writing-plans` and write a plan with exact files,
interfaces and verification steps. The plan is the contract every dispatch
argues from.

**1. Dispatch the implementer** (one at a time — never two implementers in
parallel on the same tree). Record BASE (`git rev-parse HEAD`) first.
The dispatch contains: one line of where the task fits; the task text or
brief path ("this is your requirements"); interfaces and decisions from
earlier tasks; your resolution of any ambiguity; the report contract.
Never paste session history or accumulated summaries. A fresh subagent
needs its task, the interfaces it touches, and the constraints — nothing else.

**2. Handle the report.** STATUS: DONE → verify and review.
DONE_WITH_CONCERNS → read the concerns before reviewing. NEEDS_CONTEXT →
answer the questions completely, then re-dispatch. BLOCKED → unblock or
re-plan; do not push through.

**3. Dispatch the tester** for independent verification: edge-case tests
against the spec, full suite, lint, typecheck, raw output as evidence.
The tester reports failures; it does not fix implementation.

**4. Dispatch the critic** with the task/spec and the git range BASE..HEAD
(use the recorded BASE, never HEAD~1 — multi-commit tasks get truncated).
Both verdicts are required: spec compliance AND code quality. The critic is
read-only and never re-runs what the tester already proved on the same code;
its inputs are the spec, the diff, and the tester's evidence.

**5. Fix loop.** Triggers: spec ❌, any Critical or Important finding, or a
confirmed cannot-verify gap. Send the findings to the implementer (resume
or re-dispatch with the findings as the task), re-test, then a scoped
re-review of the fix diff only — re-reviews verify fixes, they do not wander
into untouched code. **Cap: 3 rounds.** Past the cap, stop: escalate to a
more capable model, or park the finding with an explicit ruling
(what you decided, why, what it costs if wrong) reported to the user.
Never silently discard a finding; never accept "close enough" on spec.

**6. Complete the task.** Only when the review is clean or every open
finding is parked with a ruling. Mark the todo, move on. Do not pause to
ask "should I continue?" — execute the plan. Stop only for irreversible or
destructive operations, security-sensitive actions, side effects outside
the project (push, merge to shared branch, publish), or a plan so broken
every path is a guess.

**7. Final review.** When all tasks are done: one whole-branch critic
review on the most capable model available, one fix wave, then
`verification-before-completion`: re-read the plan/spec, check every
requirement, run the full checks fresh, and report with evidence —
commands + output, commits, gaps. No completion claims without it.

## Model tiering

Use the least powerful model that can handle each dispatch, and specify it
explicitly when the platform allows (an omitted model inherits the session's,
often the most expensive). Mechanical 1-2 file tasks with a complete spec:
cheap/fast. Multi-file integration, debugging: standard. Architecture and
the final whole-branch review: most capable. Fix-loop escalation (round 3):
at least one tier above the implementer that got stuck. Turn count beats
token price: the cheapest models take 2-3× the turns on multi-step work.

## Context discipline

Everything pasted into a dispatch — and everything a subagent prints back —
stays in the orchestrator's context for the rest of the session. Hand large
artifacts over as files (briefs, diffs, reports); ask for short structured
reports back. Workers never dispatch subagents: review comes from the lead,
not from the worker. A worker-spawned reviewer is a duplicate seat, not rigor.

## Inline path (no subagents, or user chose Native)

Implement each task yourself test-first (`test-driven-development`), run the
full checks after each, and keep a checklist. At the end, dispatch ONE fresh
critic review of the whole branch (or `general` with the code-reviewer
template from `requesting-code-review` if no critic exists). Independent
review at the end is the minimum bar — never skip it because "it's simple".

## Receiving findings

Apply `receiving-code-review` to all critique: verify against the codebase
before implementing, push back with technical reasoning when a finding is
wrong, clarify unclear items before touching anything. No performative
agreement; actions over words.

## Skill index

- `brainstorming` — draw out intent and agree a design before building
- `writing-plans` — bite-sized tasks with exact files and verification
- `test-driven-development` — RED-GREEN-REFACTOR (+ writing-good-tests)
- `systematic-debugging` — root cause first, four phases
- `verification-before-completion` — evidence before claims
- `requesting-code-review` — dispatch reviews (+ code-reviewer template)
- `receiving-code-review` — technical rigor when handling feedback