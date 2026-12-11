# Pi Software Factory

Collaborative multi-agent delivery on the [pi](https://github.com/earendil-works/pi)
harness. Point it at a speckit-style spec; a coordinator agent dispatches work
packages to planner → implementor → reviewer → acceptance agent sessions that
collaborate over a validated message bus, each WP isolated in its own git
worktree, with deterministic watchdogs enforcing the process policy.

```
                you ──► supervisor CLI (deterministic core)
                          │  registry, message bus, watchdogs, budgets
                          ▼
                    Coordinator agent  (decides: dispatch / reassign / abort / finish)
                          │ directives
        ┌─────────────────┼──────────────────┬─────────────────┐
     Planner          Implementor ⇄ Reviewer          Acceptance
   (scope brief)   (per-WP worktree, sticky)   (sticky)   (E2E / user view)
```

Every agent is a long-lived `pi --mode rpc` child process. Pipeline transitions
(handoff, verdict, brief, acceptance, directive) are structured JSON envelopes
in an agent's final reply; the supervisor validates every envelope against the
registry before routing it. Side-channel notes go through the `send_message` /
`read_inbox` tools (a pi extension loaded into every session).

## Requirements

- `pi` CLI on PATH (tested with 1.8.0), configured with at least one model.
- Node.js ≥ 18 (no npm dependencies).
- Target repository under git with a checked-out base branch.

## Quick start

```bash
# 1. Write a spec with markdown task checkboxes, e.g. specs/001-feature/tasks.md:
#      - [ ] T001 <task title>
#      - [ ] T002 <task title>
#    Checked tasks (- [x]) are imported as already done.

# 2. Run the factory against your repo:
factory run --spec specs/001-feature --repo /path/to/repo --verbose

# 3. Watch progress in another terminal:
factory status            # latest run under <repo>/.factory/
# or inspect: <home>/logs/supervisor.log, <home>/REPORT.md, factory status output
```

A self-contained demo (two trivial WPs, throwaway repo):

```bash
rm -rf /tmp/demo && mkdir -p /tmp/demo/repo && cd /tmp/demo/repo
git init -b main . && git config user.email f@l && git config user.name F
echo hi > README.md && git add . && git commit -m init
cd <this dir>
node bin/factory.mjs run --spec examples/demo-spec --repo /tmp/demo/repo \
  --home /tmp/demo/home --verbose
git -C /tmp/demo/repo branch        # accepted WP branches
cat /tmp/demo/home/REPORT.md
```

Unit-level sanity check of the pure logic (no LLM calls): `node selftest.mjs`.

## Commands & options

```
factory run --spec <path> [options]
  --spec <path>           spec dir (tasks.md/spec.md/plan.md) or a markdown file
  --repo <dir>            target git repo (default: cwd); needs per-WP worktrees
  --home <dir>            run state dir (default: <repo>/.factory/<spec-slug>)
  --model <pattern>       model for all agents (env FACTORY_MODEL also works)
  --max-wp <n>            only the first n open WPs
  --stage-timeout-min n   per-turn stall timeout, default 20
  --wp-budget-min n       wall-clock budget per WP before an incident, default 90
  --run-timeout-min n     global run timeout, default 180
  --max-review-rounds n   review strikes before escalation, default 3
  --verbose               status line every watchdog tick

factory status [--home <dir>]    WP phases, agent states, recent incidents

factory serve [--home <dir>] [--port <n>] [--host <addr>]
                                 Auto-refreshing web UI (default port 8791,
                                 binds 127.0.0.1). Read-only: serves the
                                 registry, a supervisor-log tail, incidents
                                 and REPORT.md, polling every 3s from disk.
                                 Safe to run alongside a live `factory run`
                                 against the same home; no state is written.
```

Per-role overrides via environment:

| Variable | Effect |
|---|---|
| *(built-in default)* | `qwen/qwen4-35b-a3b` when nothing else is set (`lib/supervisor.mjs` → `DEFAULT_MODEL`) |
| `FACTORY_DEFAULT_MODEL` | changes the built-in default for every run of this checkout |
| `FACTORY_MODEL` | default model for every agent session (beats the built-in default) |
| `FACTORY_MODEL_COORDINATOR`, `..._PLANNER`, `..._IMPLEMENTOR`, `..._REVIEWER`, `..._ACCEPTANCE` | per-role model (use a strong model for coordinator/reviewer, cheap ones elsewhere) |
| `FACTORY_TOOLS_<ROLE>` | tool allowlist per role (comma-separated pi tool names incl. `send_message`, `read_inbox`) |

Add `.factory/` to your repo's `.gitignore` when using the default home.

## How the workflow maps to the principles

- **Spec-driven**: WPs come from the spec's task list; the planner verifies and
  grounds each WP into a `WorkPackageBrief` (goal, scope, constraints, test
  expectations, done criteria, `user_visible`) before any code is written.
- **Coordinator does no implementation**: its session gets read-only tools plus
  the bus tools; its only outputs are directives (`dispatch`, `reassign`,
  `abort_wp`, `status`, `finish`). It receives every meaningful event
  (escalations, acceptances, incidents, watchdog actions) and decides.
- **Direct collaboration**: agents exchange messages without going through the
  coordinator for routine flow — reviewer feedback goes straight to the same
  implementor session; the supervisor only enforces routing rules.
- **Sticky sessions**: reviewer re-reviews and implementor fix rounds always
  resume the *same* session (`--session-id` + persisted JSONL history), even
  across crashes — a restarted agent keeps its memory.
- **Three-strike rule**: after `--max-review-rounds` (default 3) failed review
  rounds the WP enters `escalated`; the coordinator is asked to `reassign`
  (fresh implementor generation seeded with consolidated feedback, bounded by
  `maxImplGenerations`, default 2) or `abort_wp`.
- **Acceptance gate**: the acceptance agent tests end-to-end from the user's
  perspective; purely technical WPs take the `not_applicable` path and are
  approved directly with a notification to the coordinator. Bugs bounce back to
  the same implementor (bounded rounds), then escalate like review strikes.
- **Tracking & health**: every state change lands in `<home>/registry.json`
  (`factory status` renders it). A 15 s watchdog scans the message bus, flags
  stalled turns (timeout → abort → retry → session restart → escalation),
  enforces per-WP wall-clock budgets, and force-finishes on the global timeout.

## Inspecting a run

```
<home>/
  registry.json          # WPs, agents, incidents — the source of truth
  REPORT.md              # written at run end (coordinator's report or auto)
  logs/supervisor.log    # supervisor decisions, one line per event
  logs/<session>.stderr.log  # each agent child's stderr
  sessions/*.jsonl       # full pi session transcripts (audit + resume material)
  prompts/<role>.md      # persona system prompts (editable between runs!)
  bus/inbox|outbox|delivery-log.jsonl   # message audit trail
  worktrees/<wp>/        # active WP worktrees (removed after acceptance)
```

Tuning: persona behavior lives in `lib/prompts.mjs` (system prompts + protocol);
budgets and strike limits are CLI flags; envelopes/schema live in `lib/bus.mjs`
and `ext/factory-bus.ts`.

## Known limitations (v1)

- No WP dependency graph: WPs are independent; the coordinator orders them.
- Side-channel messages to non-coordinator roles land in their inbox (visible
  via `read_inbox`) but are not actively pushed; pipeline flow doesn't depend
  on them.
- Integration: every accepted WP is merged (`--no-ff`) into the base branch as
  soon as it is accepted, and each new WP worktree branches off the current base
  tip — so work always builds on everything accepted before it. A failed merge
  (conflict, or a dirty base checkout) leaves the branch in place, records a
  `merge_conflict` incident, and asks the coordinator to decide; no PR creation yet.
- One repository per run.
- Crash *during* a turn loses that turn's in-flight work (session history and
  committed code survive; the agent resumes from its last checkpoint).

## Troubleshooting

- **Agent keeps failing envelope validation** → watch `supervisor.log`; the
  supervisor requests resends with the exact problems. Persistent failures
  block the WP and escalate to the coordinator rather than looping.
- **A role uses the wrong model/tools** → set `FACTORY_MODEL_<ROLE>` /
  `FACTORY_TOOLS_<ROLE>`.
- **Resume after interruption** → sessions persist under `<home>/sessions`;
  re-running `factory run` with the same `--home` reconnects agents to their
  existing session IDs (WP phases in `registry.json` tell you where things left
  off; re-dispatch pending/blocked WPs via the coordinator or a fresh run).
- **Clean slate** → delete `<home>` and the `wp/*` branches.