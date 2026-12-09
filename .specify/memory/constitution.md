# Seraph Constitution

## Core Principles

### I. User Data Is Never Lost

Seraph is a self-hosted home for a family's files, contacts, calendars, music and photos.

- A write MUST leave the target either absent or complete; no code path may leave a partial
  file at a final path.
- Sync and backup flows MUST NOT propagate deletions implicitly; destroying a user's copy
  requires an explicit, warned user action.
- Success is reported only on independent evidence of what the server holds, not on a
  request's own response alone.
- Collisions MUST NOT overwrite; keep both versions.

Rationale: a backup that can destroy the only copy is worse than no backup (ADR 0002).

### II. Service Boundaries over NATS

- Each backend capability lives in its own Go module listed in `go.work`; shared code goes in
  the shared libraries (`entities`, `events`, `messaging`, ...), not copied between services.
- Services talk over NATS (JetStream); message contracts are defined in Avro schemas and Go
  sources are generated from them. Generated files MUST NOT be edited by hand.
- Wiring uses Uber `fx`; tracing context MUST be propagated across every NATS hop.
- Clients address files through Spaces, never raw file providers; Spaces are the unit of
  access control.

Rationale: independent services stay deployable and debuggable only if their contracts are
explicit and their traces connect.

### III. Build Gates Before Acceptance (NON-NEGOTIABLE)

A change is not accepted until the gates for every stack it touches pass:

- Go: `go build ./...` and `go test ./...` in each touched module; code is `gofmt`-clean.
- Flutter: `flutter analyze` reports zero issues AND `flutter build web --release
  --base-href=/app/` succeeds; any change under `android/` also requires `flutter build apk`.
- Agents (Python): `uv run ruff check .`, `uv run mypy .` and `uv run pytest` pass.
- Web app: `npm run build` and `npm run test` pass.

A lint pass is never evidence that code builds. A test run that skipped everything is not a
pass and MUST be reported as skipped.

Rationale: analyze-clean Dart has broken the shipped web build before; silent skips have
hidden real failures.

### IV. Real Dependencies in Integration Tests

- Behavior that crosses a service boundary, a NATS contract, or a database MUST be covered by
  an integration test against the real dependency (Testcontainers, embedded NATS, the
  `docker-compose.dev.yml` services), isolated per test run.
- Agents are tested with Pydantic AI's `FunctionModel`/`agent.override`, not by stubbing
  framework classes or monkeypatching private functions.
- Every bug fix SHOULD land with a test that fails without the fix.

Rationale: mocks of the boundary are where contract drift hides.

### V. Simplicity and Localized Change

- Keep changes inside the module being worked on; cross-module edits need a stated reason.
- No speculative abstractions: no interface with a single implementation, no configuration
  for a value that never changes, no scaffolding for later.
- Prefer the standard library and already-installed dependencies; a new dependency MUST be
  justified in the change description.
- Fix bugs at the root cause, where all callers route through, not at one call site.

Rationale: a small team maintains many services; every extra layer is paid for at 3am.

## Technology & Security Constraints

- Stack is fixed as documented in `AGENTS.md` (Go workspace + `fx` + NATS + MongoDB; Python
  3.12 FastAPI + Pydantic AI + Postgres/pgvector; Angular 18; Flutter). Changing a core
  technology requires an ADR in `docs/adr/`.
- Data models evolve additively: schema changes that are not pure additions (rename, drop,
  type change) MUST ship with a migration.
- Secrets and production credentials (`.env.seraph-prod`, tokens, keys) MUST NOT be
  committed, logged or echoed. Production access is read-only unless the user says otherwise.
- Logging uses `slog`; tracing uses OpenTelemetry via `umbasa.net/seraph/tracing`.
- Domain terms follow `CONTEXT.md`; new terms are added there before they appear in code.

## Development Workflow

- Non-trivial features start as a Spec Kit spec before implementation;
  architectural decisions with lasting consequences are recorded as ADRs.
- Commits follow Conventional Commits, scoped by module (e.g. `app:`, `gallery:`, `go:`).
- Every change states which gates from Principle III were run and their result; reviewers
  reject changes whose gates were skipped or not reported.
- Issues are tracked as markdown under `.scratch/<feature-slug>/` (`docs/agents/issue-tracker.md`).

## Governance

This constitution supersedes conflicting practices. `AGENTS.md` is the runtime development
guide; where it is more specific it applies, and where it conflicts with this document this
document wins until one of them is amended.

- Amendments are made by editing this file in a dedicated commit that states the change and
  the version bump, and updates any affected guidance (`AGENTS.md`, ADRs) in the same change.
- Versioning: MAJOR for removing or redefining a principle; MINOR for a new principle or
  section or materially expanded guidance; PATCH for clarifications and wording.
- Compliance: every plan (`/speckit-plan`) runs a Constitution Check against these principles,
  and every review verifies them. Deviations MUST be justified in the plan's complexity
  tracking or rejected.

**Version**: 1.0.1 | **Ratified**: 2026-12-09 | **Last Amended**: 2026-12-09
