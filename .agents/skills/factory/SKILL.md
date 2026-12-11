---
name: factory
description: "Hand off spec work packages to the pi software factory (coordinator/planner/implementor/reviewer/acceptance agents) and monitor their progress. Use when the user asks to run, delegate, supervise, or check on a factory run."
---

# Pi Software Factory

The factory lives at `<repo-root>/factory` (zero-dependency Node; needs `pi` on
PATH with a configured model). It runs collaborative agent sessions against a
speckit-style spec: each unchecked `- [ ] T0xx ...` task in the spec's
`tasks.md`/`spec.md`/`plan.md` becomes a work package (WP), dispatched by a
coordinator agent through planner → implementor → reviewer → acceptance, each
WP isolated in its own git worktree. Full docs: `factory/README.md`.

Your job as the handing-off agent: start runs, monitor them, report results,
and intervene only when the deterministic policy can't help (blocked/escalated
WP, repeated crashes). The factory supervises itself otherwise — don't poll
aggressively or edit its state files while a run is live.

## Preconditions (check before launching)

```bash
git -C <repo> rev-parse --is-inside-work-tree   # target must be a git repo
command -v pi && pi --list-models | head -3     # pi installed + credentialed
node --version                                   # >= 18
```

Optional sanity check of the factory itself (no LLM calls): `node factory/selftest.mjs`.

## Hand off work

1. Confirm the spec exists and has open tasks (`- [ ]` lines). If the user gave
   a feature name instead of a path, locate the spec dir first.
2. Ask/decide two things you cannot infer safely:
   - **target repo** (default: current repo)
   - **model(s)** — the factory defaults to `qwen/qwen4-35b-a3b` (built-in;
     override with `--model`, `FACTORY_MODEL`, or `FACTORY_DEFAULT_MODEL`).
     Offer stronger models for coordinator/reviewer via
     `FACTORY_MODEL_COORDINATOR` / `FACTORY_MODEL_REVIEWER` when the spec is
     non-trivial.
3. Launch in the background so you stay responsive:

```bash
cd <repo-root>
FACTORY_MODEL=<model> nohup node factory/bin/factory.mjs run \
  --spec <spec-path> --repo <repo> --verbose \
  > <home>/run.log 2>&1 &
echo $!   # supervisor pid; home defaults to <repo>/.factory/<spec-slug>
```

Accepted WPs are always merged (`--no-ff`) into the base branch on acceptance,
and each new WP worktree branches off the current base tip — work always builds
on everything accepted before it. A failed merge leaves the branch in place and
raises a `merge_conflict` incident; handle it per the Intervening section.

Useful flags: `--home <dir>` (custom state dir), `--max-wp n`,
`--stage-timeout-min`, `--wp-budget-min`, `--run-timeout-min`. Ensure `.factory/`
is gitignored in the target repo, and keep the base checkout clean (uncommitted
changes to files WPs touch make merges fail).

## Monitor progress

For a human-visible, auto-refreshing view (WP phases, live agents, incidents,
log tail), point the user at the web UI — it reads the same persisted state and
is safe next to a live run:

```bash
node factory/bin/factory.mjs serve --home <home>   # http://127.0.0.1:8791
```

Poll at a human-friendly cadence (every 1–5 minutes; do NOT tight-loop):

```bash
node factory/bin/factory.mjs status --home <home>   # WP phases, agents, incidents
tail -n 30 <home>/logs/supervisor.log               # every decision, one line each
tail -n 5 <home>/run.log                            # supervisor stdout
```

WP phases: `pending → planning → implementing → reviewing → accepting → accepted`
(or `escalated` / `blocked` / `aborted` / `failed`). Terminal = accepted,
aborted, failed. A run ends when the coordinator emits `finish`; then
`<home>/REPORT.md` holds the final report.

Deeper forensics when something looks wrong:
- `<home>/registry.json` — source of truth (WPs, agents, incidents).
- `<home>/sessions/*.jsonl` — full agent transcripts (what did that reviewer actually do?).
- `<home>/logs/<session>.stderr.log` — child process errors.

## Completion handoff to the user

When the run exits (or `REPORT.md` appears):
1. Read `<home>/REPORT.md` and `factory status` output.
2. Accepted work is already merged into the base branch; check for any
   `merge_conflict` incidents in the report — those WPs' `wp/*` branches were
   left unmerged and need manual integration (merge or PRs per user preference).
3. Summarize: accepted WPs, anything escalated/blocked/aborted and why
   (incidents section), and suggested next steps.
4. Offer cleanup: delete `<home>` and stale `wp/*` branches after integration.

## Intervening (rare)

- **WP `escalated`**: the coordinator agent usually decides (reassign vs abort)
  on its own. Only step in if the run has already finished or the coordinator
  is stuck — read the escalation event in `supervisor.log`, then either let a
  fresh `factory run --home <same home>` resume or tell the user the options.
- **`merge_conflict` incident**: an accepted WP's branch did not make it into
  the base (conflict, or the base checkout had uncommitted changes to files the
  merge touches). The base did not advance, so later WPs lack that work. Resolve
  by hand: clean/fix the base checkout, `git merge --no-ff <wp branch>`, then
  let the run continue.
- **WP `blocked` / repeated `pipeline_error` incidents**: inspect the incident
  and the failing agent's transcript; fix the root cause (brief, prompt,
  model), then re-run with the same `--home` to reuse session history.
- **Run stuck with no log activity for >10 min**: the supervisor watchdog
  should have acted; if the supervisor process itself is gone (`kill -0 <pid>`),
  check `run.log` for a crash and restart with the same `--home`.
- **Stop a run**: send SIGINT to the supervisor pid (graceful shutdown of all
  agents). Never `kill -9` the supervisor mid-turn; sessions survive but the
  in-flight turn is lost.
- Do not hand-edit `registry.json`, bus files, or sessions of a live run.