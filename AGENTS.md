# Repository Overview

Seraph is a WebDAV/CardDAV/CalDAV/Subsonic server with a distributed microservice architecture.
Backend services are Go microservices; the mobile app is Flutter/Dart; the web UI is Angular/TypeScript;
the document-chat agent (`agents/`) is a Python/FastAPI service.

Most top-level folders are Go modules (a microservice or a shared library), all listed in `go.work`.
The exceptions are `agents/`, `app/`, `webapp/`, `docs/`, `scripts/`, `test/` and `vendor-forks/`.
Services communicate over NATS (JetStream) and use `fx` for dependency injection.

# Tech Stack

- Backend microservices: Go `1.27.4` with multi-module workspace via `go.work`
- Backend architecture: distributed microservices with Uber `fx` dependency injection
- Messaging/eventing: NATS with JetStream
- Backend data storage: MongoDB; `gallery-ai` stores embeddings in PostgreSQL with `pgvector`
- Gallery ML inference: Immich's `immich-machine-learning` container (CLIP embeddings, faces), called by `gallery-ai`
- Observability: `slog`-based logging and OpenTelemetry tracing
- Schema/code generation: Avro schemas with generated Go sources (`avrogen`/`fastavro` related workflow)
- Web app: Angular `18`, TypeScript `5.5`, RxJS, Jasmine/Karma
- Mobile app: Flutter with Dart `>=3.4.3 <4.0.0`
- Mobile libraries in use: Dio, Get/GetX, Provider, OIDC, WebDAV client, media_kit/audio packages
- Agents app: Python `3.12` with FastAPI and Pydantic AI (`pydantic-ai-slim[openai]`), any OpenAI-compatible
  chat/embedding endpoint (`OPENAI_BASE_URL`; the dev stack uses OpenRouter); no UI of its own, the Flutter app
  is the chat client via the api-gateway
- Agents data/storage: PostgreSQL with `pgvector` (SQLAlchemy async + psycopg)
- Agents tooling/integration: NATS (`nats-py`), Avro (`fastavro`), OpenTelemetry, `uv`, `mypy`, `ruff`, `pytest`
- Native/media integration: TagLib via SWIG wrapper

# Repository Layout

- Go microservices (each has its own `go.mod`): `api-gateway/`, `spaces/`, `shares/`, `file-indexer/`, `jobs/`,
  `thumbnailer/`, `audio-metadata/`, `gallery/`, `gallery-ai/`, `file-provider-dir/`, `file-provider-smb/`,
  `log-viewer/`.
- Shared Go libraries: `entities/`, `events/`, `messaging/`, `logging/`, `tracing/`, `config/`, `mongodb/`,
  `service-discovery/`, `file-provider/` (file-provider protocol, plus `cmd/fileprovider-testserver` used by
  agents integration tests), `util/`, `taglib/`.
- `vendor-forks/go-smb2/`: patched fork wired in via a `replace` in `go.work`.
- `webapp/seraph-web-app/`: Angular web app (Angular CLI 18.x).
- `app/seraph_app/`: Flutter mobile app.
- `agents/`: Pydantic AI document-chat service (Python/FastAPI + Postgres/pgvector).
- `events/`, `service-discovery/`, `thumbnailer/thumbnailer/`, `audio-metadata/audiometadata/`: codegen Makefiles
  (avrogen for NATS schemas); see Code Generation.
- `taglib/`: SWIG wrapper for TagLib; see `taglib/README.md` for build notes.
- `docs/` (ADRs, agent docs, research), `CONTEXT.md` (domain context).
- `docker-compose.yml` / `docker-compose.dev.yml`: full stack (NATS, MongoDB, `agents-db`, all services).

# Build, Lint, Test Commands

## Go microservices (per module)

Go modules live in many directories. Run commands from the module directory.

- Build: `go build ./...`
- Run tests: `go test ./...`
- Run a single test: `go test ./... -run TestSpaceCrud`
- Run a single package test: `go test ./spaces -run TestSpaceCrud`

Notes:
- Integration tests in `spaces/` use Docker + Testcontainers + embedded NATS.
- Set up Docker before running those tests.
- On this machine the Testcontainers-based Go integration tests skip silently unless `DOCKER_HOST` is set
  to the Rancher Desktop socket: `DOCKER_HOST=unix:///home/vortex/.rd/docker.sock`. A skip is not a pass.
  Between consecutive runs the ryuk reaper container can make setup fail with `unexpected container status
  "removing"`; add `TESTCONTAINERS_RYUK_DISABLED=true` in that case.

## Angular web app

Location: `webapp/seraph-web-app/`

- Install: `npm install`
- Dev server: `npm run start`
- Build: `npm run build`
- Test: `npm run test`
- Run a single test spec: `npx ng test --include=src/app/path/to/file.spec.ts`

Lint:
- No lint script is defined in `package.json`.
- `.editorconfig` is enforced (2-space indent, single quotes in TS).

## Flutter app

Location: `app/seraph_app/`

- Pub get: `flutter pub get`
- Build (debug): `flutter run`
- Build (release APK): `flutter build apk`
- Test: `flutter test`
- Run a single test: `flutter test test/widget_test.dart`
- Analyze (lint): `flutter analyze` (uses `flutter_lints` via `analysis_options.yaml`)
- Build (web, the real gate): `flutter build web --release --base-href=/app/`
- Build (release APK): `flutter build apk` — **mandatory when the change touches
  anything under `android/`** (native code, manifests, gradle, plugins, or the
  Flutter-to-native channel/plugin wiring). The web build does not exercise any
  Android build target, so an Android-only break (a malformed plugin manifest, a
  Kotlin compile error, a missing gradle module) goes undetected by `flutter
  build web` and `flutter analyze` alike. Do not accept a change that touches
  `android/` on the web build alone; gate it on the APK build as well.

**`flutter analyze` clean does not mean the code builds.** Analyze has passed on code
that broke the web build. Do not accept a Dart change — and do not resolve a Dart
ticket — on `flutter analyze` alone; gate it on the web release build above.

- Widget tests (`testWidgets`) run in a fake-async zone; anything touching real
  file IO — e.g. `MyAudioHandler`'s `get_storage`-backed history — never completes there.
  Seed such state via `tester.runAsync(...)` and flush save chains after taps with
  `tester.runAsync(() => Future.delayed(...))` + `pumpAndSettle`
  (see `app/seraph_app/test/media_player/history_view_test.dart`).
  Create `Completer` gates inside the `testWidgets` body, not `setUp`: completing
  one created in the outer zone may not resume the fake-async test. Likewise,
  `pumpAndSettle` cannot finish while an indeterminate progress indicator is
  visible; advance a fixed duration instead.
- Test fakes that extend another fake which `implements` a controller with
  fields (e.g. `FakeAudioPlayer implements AudioPlayerController`): declaring
  same-named *fields* in the subclass trips the `overridden_fields` lint (an
  analyze failure, since the baseline is zero-issue). Provide those members as
  getters over private fields instead. The now-playing view also needs a taller
  test viewport (`tester.view.physicalSize = Size(800, 1200)`) or its column
  overflows.
- get 4.7 does NOT replace an existing `Get.put` registration when a later
  `put` hands it a *subtype* instance (`Get.put<Base>(sub)` after
  `Get.put<Base>(base)` leaves `Get.find<Base>()` returning `base`). A test
  that needs a different fake for one type must pass it through the test's
  setup helper (e.g. `setUpGallery(shareController: ...)`), not re-put it.

**`flutter analyze` must report zero issues, not merely zero errors — this is now a
required gate.** The baseline is clean, so any info or warning `flutter analyze`
reports is a regression introduced by the change under review. This gate is
necessary but not sufficient: a zero-issue `flutter analyze` still does not mean the
code builds (see above) — separately run the web release build, and the APK build
when `android/` is touched, before accepting the change.

## Agents app (Pydantic AI)

Location: `agents/`

- Docker dev: `docker compose up -d --build`
- Run API locally: `uv run python -m app.main`
- Setup venv (uv): `./scripts/venv_setup.sh` (or `uv sync`)
- Add/change a dependency: edit `pyproject.toml`, run `uv lock`, then `./scripts/generate_requirements.sh`
  (the Docker image installs from `requirements.txt`, so both lockfiles must be updated)
- Lint: `uv run ruff check .`
- Type check: `uv run mypy .`
- Both at once: `uv run ./scripts/validate.sh`; format: `uv run ./scripts/format.sh`

Agents structure:
- `app/main.py`: FastAPI entry point (`create_app()`); the lifespan connects NATS once and builds the
  `AgentFactory` (model, retrieval, spaces, file access) into `app.state`.
- `app/settings.py`: settings from env (`OPENAI_API_KEY`, `OPENAI_BASE_URL`, `CHAT_MODEL_NAME`,
  `IMAGE_GENERATION_MODEL_NAME`, `NATS_URL`, ...).
- `api/`: HTTP routes with typed `Depends` (`get_db_session`, `get_session_factory`, `get_agent_factory`,
  `get_spaces_client`). `api/chat.py` starts each turn as a background task and relays its events as SSE.
  `api/photos.py` serves `POST /api/v1/photos/query` (the app posts one typed English sentence, the
  response is the resolved Photo Query); wire formats in `specs/002-ask-your-photos/contracts/http.md`.
- `chat/photo_query.py`: the Photo Query draft, the model-backed `PhotoQueryParser`, and
  `PhotoQueryResolver`, which matches people/places against the user's own folders (unmatched names land
  in `unresolved`). People match by full name (exact wins) or by whole words, casefolded with collapsed
  whitespace; a typed name matching several Persons adds all of them and is listed in `ambiguous`
  (`AmbiguousName {name, persons}` on `ResolvedPhotoQuery`) per plan R5. `chat/gallery_client.py`: the async NATS client for `seraph.gallery.people`,
  `.places` and `.search` — agents always go through the gallery service, never to gallery-ai directly.
  `chat/tools.py` registers the `search_photos` tool built on these. `scripts/eval_photo_query.py`
  (with `scripts/photo_query_eval.json`) is the opt-in eval of the parser over a 30-query set: real
  model needs `OPENAI_API_KEY` (expect ≥ 90%); `--offline` replays expected drafts with a
  `FunctionModel`.
- `chat/`: the agent. `agent_factory.py` builds the Pydantic AI `Agent` per turn (`ChatAgent` = agent + deps +
  message history, `ChatAgent.stream()` yields text deltas) plus history (de)serialization; `turns.py` runs one
  turn on one DB session, yielding typed `TurnEvent`s and persisting turn state, links, failures and
  history; `tools.py` holds the file tools and `ChatDeps`; `music_tools.py` the read-only music tools
  (`search_music`, `artist_albums`, `album_tracks`, `list_playlists`, `playlist_tracks`); `links.py` the
  `AgentLink` and `LinkCollector` behind the answer's links; `prompts.py` the system prompt;
  `session_service.py` reads sessions and history for the API.
- `images/`, `chat/image_tools.py`: image generation (spec 007). `IMAGE_GENERATION_MODEL_NAME` picks the image
  model, independently of `CHAT_MODEL_NAME`; blank or absent means the feature is off (the prompt then says image
  generation is not set up and no image tools are registered). The model is an OpenRouter Image API model, so image
  generation needs an OpenRouter key: `OPENAI_BASE_URL=https://openrouter.ai/api/v1` with `OPENAI_API_KEY` (e.g.
  `IMAGE_GENERATION_MODEL_NAME=google/gemini-nano-banana-3`). `images/client.py` is that API's client
  (capabilities from `GET {base}/images/models`, generation via `POST {base}/images` with
  `provider.data_collection: "deny"`; failures become `ImageServiceError`s the model explains);
  `images/references.py` checks the images the agent proposes (access, image file type, Thumbnail, model limit;
  all or nothing, it picks nothing itself) and loads their metadata-free Thumbnails; `images/source.py` sanitizes
  an uploaded Source Image (upright, long edge at most 2048 px, no metadata but the colour profile);
  `images/store.py` persists Source Images, Generated Images and Reference Proposals in the agents' own Postgres
  (`source_images`, `generated_images`, `reference_proposals`), owned by their chat and deleted with it (ADR 0005)
  — never in a Space, never indexed by file search or Gallery Mode. `chat/image_tools.py` registers
  `generate_image` and `propose_reference_photos(images)` (exact `{provider_id, path}` entries from search or file
  tool results; no names) only when the model is configured. Confirmation rule: the user's files and library photos
  reach the provider only after the user confirms the proposal with the "Use these photos" button (the app sends
  `confirm_proposal_id`; a typed "yes" is never a confirmation). One press covers one turn: `chat/turns.py`
  passes the request's id into `ChatDeps.confirmed_proposal_id`, the only proposal `generate_image` accepts, and
  adds the instruction that tells the model the button was pressed. `scripts/eval_image_intent.py` (with
  `scripts/image_intent_eval.json`) is the opt-in search/generation intent eval: the real model needs
  `OPENAI_API_KEY` and reports SC-001/SC-002; `--offline` replays expected tool calls with a `FunctionModel`
  (wiring rehearsal only, no acceptance claim).
- Source Images (specs 010 and 011, refine from a viewer or the gallery selection): `GET /api/v1/chat/capabilities`
  says whether an image model that takes input images is configured; `POST /api/v1/chat/refinements` (multipart part
  `image` repeated in picture order, at most 32 of 40 MB each; 409, 413, 415, the latter two naming the picture)
  creates a chat with its numbered Source Images, all or none, and the prompt is then an ordinary first message. Those
  pictures need no proposal: the chat gets a per-chat instruction listing "picture n = id" (`chat/prompts.py`), and
  `generate_image(based_on=[ids])` accepts them, appending which reference is which picture when there are several.
  The app never checks the model's input limit; the tool refuses and names it. The image route also serves them, and
  history returns `source_images` (and the first as `source_image`) on the chat's first user message.
- `music/`: the async NATS client for the music service's read-only Subsonic surface (`music/client.py`).
  It sends only the allowlisted methods from `specs/003-helpful-chat-agent/contracts/nats.md` and raises
  anything else before sending it, so no conversation can change the player's state or any playlist (SC-004).
- `knowledge/`, `retrieval/`: spaces-aware semantic search over pgvector chunks.
- `ingestion/`, `documents/`: consume `SERAPH_FILE_CHANGED` events and index documents/chunks.
- `fileprovider/`, `spaces/`: NATS clients for file providers and space scopes.
- `auth/`: current-user resolution. `db/`: async engine/session, URL helpers, additive migrations.

### Test infrastructure (agents)

Most agents tests need PostgreSQL, NATS, and MongoDB. Start the minimal services:
```bash
docker compose -f docker-compose.dev.yml up -d nats mongodb agents-db
```

Then run tests with the required environment variables:
```bash
RUNTIME_ENV=dev \
DB_HOST=localhost DB_PORT=5432 DB_USER=ai DB_PASS=ai DB_DATABASE=ai \
NATS_URL=nats://localhost:4222 \
uv run pytest tests/ -v
```

Run a single test file:
```bash
uv run pytest tests/test_chat_api.py -v
```

Run a test by name:
```bash
uv run pytest tests/test_chat_api.py -k test_create_message -v
```

Notes:
- The ingestion integration tests (`test_ingestion_integration.py`) additionally
  require `OPENAI_API_KEY` to be set; they are skipped otherwise.
- A running dev-stack agents container also consumes `SERAPH_FILE_CHANGED` from the same NATS,
  stealing messages from `test_ingestion_create_update_delete` (it fails, not skips). Stop
  `agents-api` before that suite; the `test_chat_docker_integration.py` tests need it up, so run
  the two suites in separate passes.
- `test_ingestion_integration.py` and `test_fileprovider_client_integration.py` start the Go
  `file-provider/cmd/fileprovider-testserver` via `go run`, so a Go toolchain must be on `PATH`.
- `test_retrieval_repository.py` skips itself when Postgres is unreachable.
- Postgres-backed tests (`test_retrieval_repository.py`, `test_ingestion_integration.py`, `test_links.py`'s
  migration test, `test_image_store.py`) drop and recreate every table. They never touch the dev stack's
  data: `tests/conftest.py` sets `DB_DATABASE` to `<DB_DATABASE>_test` (so `ai_test`) before anything imports
  `db`, and creates that database with pgvector in the same `agents-db` if it is missing. Keep that prelude
  first in `conftest.py`; `db.db_url` is fixed at import time.
- The DB credentials above match the defaults defined in
  `docker-compose.dev.yml` under the `agents-db` service.

### Database migrations

The agents service runs additive migrations automatically during startup
(`app/main.py` -> `db/migrations.py`). These migrations run after
`Base.metadata.create_all` and only add missing schema elements to existing
tables (for example, the `agent_state` column on `chat_sessions`).

If you change a model in a way that cannot be expressed as an additive
column addition (rename, drop, type change), you must extend
`db/migrations.py` or introduce a full migration framework such as Alembic.

### Docker dev integration tests

`tests/test_chat_docker_integration.py` exercises the real API deployed via
`docker-compose.dev.yml`. It covers the full chat workflow:

1. Health check
2. Create a chat session
3. List sessions
4. Stream a message response
5. List persisted messages
6. Delete the session

Start the dev services first:

```bash
docker compose -f docker-compose.dev.yml up -d --build
```

Run the integration tests:

```bash
uv run pytest tests/test_chat_docker_integration.py -v
```

To run the end-to-end agent response test, `OPENAI_API_KEY` must be available
in the test process environment (the dev container already requires it):

```bash
OPENAI_API_KEY=<your-key> uv run pytest tests/test_chat_docker_integration.py -v
```

A custom API base URL can be targeted with `AGENTS_API_URL` (default is
`http://localhost:8000`).

# Code Generation

These are file-specific Makefile rules for generating Go sources from Avro schemas.
Run them in the listed directories when changing the schema files.

- `events/`: `make` (generates `events.go` from `schema.avsc`)
- `service-discovery/`: `make` (generates `messages.go` from `messages_schema.avsc`)
- `thumbnailer/thumbnailer/`: `make` (generates `messages.go` from `messages_schema.avsc`)
- `audio-metadata/audiometadata/`: `make` (generates `messages.go` from `messages_schema.avsc`)

`gallery/geo/`: `make generate` downloads GeoNames/Natural Earth data and regenerates the committed
`data/geodata.bin.gz`. Run it only when refreshing the dataset, never as part of a build.

# Code Style Guidelines

## Go

Formatting and imports:
- Use `gofmt` for formatting; files appear gofmt-aligned.
- Imports are grouped with standard library first, then a blank line, then third-party/internal.
- Keep import paths consistent with module names, e.g. `umbasa.net/seraph/...`.

Naming:
- Exported types and functions use `UpperCamelCase`.
- Internal variables are `lowerCamelCase` or short names when scoped (`err`, `res`, `nc`).
- Topics/constants use `UpperCamelCase` constants, e.g. `SpaceResolveTopic`.

Dependency injection:
- `fx.In`/`fx.Out` structs named `Params`/`Result` are common.
- Modules are passed to `fx.New` in `main.go`; startup hooks use `fx.Lifecycle`.

Error handling:
- Check and return errors immediately.
- Wrap errors with `fmt.Errorf("...: %w", err)` when adding context.
- Use `errors.New` for validation errors and `errors.Is` for sentinel checks.
- In request/response handlers, return error strings on the response instead of panicking.

Logging/tracing:
- Use `logging.Logger` with `slog` under the hood.
- Tracing uses `umbasa.net/seraph/tracing` with OpenTelemetry; propagate context.

MongoDB usage:
- Use `context.Context` for DB operations.
- `FindOne`, `Find`, `FindOneAndUpdate` patterns are used with error checks.

Testing:
- Tests use `testing`, `testify/assert`, and sometimes `testcontainers-go`.
- Integration tests often set up NATS and Mongo; isolate resources per test run.

Files:
- Go files include a copyright/license header at the top.

## TypeScript / Angular

Formatting:
- `.editorconfig` enforces 2-space indent and single quotes in `.ts`.
- Keep trailing whitespace trimmed and final newline present.

Testing:
- Tests are run via Angular CLI (`ng test`).
- Single-test runs use `--include` to target a spec file.

## Flutter / Dart

Linting:
- Uses `flutter_lints` via `analysis_options.yaml`.
- `flutter analyze` must come back with zero issues (the baseline is clean; any
  finding is a regression) — but treat a clean run as a lint gate, not a build check.
  It is known to pass on code that fails `flutter build web --release`. Verify Dart
  changes with the web release build (see the Flutter app commands above).

Formatting:
- Use `dart format` or `flutter format` for Dart files.
- Trap: the `dart format` bundled with the SDK at
  `/home/vortex/Development/flutter/flutter/bin` restyles much of the
  committed `app/seraph_app` code differently from the style the files are
  checked in with, producing large unrelated diffs. Do not run it repo-wide
  as part of a feature change; match the existing file style by hand.

Testing:
- `flutter test` for all tests; pass a specific file for single tests.

## Python / Pydantic AI

Formatting and linting:
- Use Ruff (line length 120) and keep configs in `agents/pyproject.toml`.
- `ruff` and `mypy` are the expected lint/type tools.

Typing:
- Prefer type hints on public functions.
- `mypy` uses strict-ish settings (`check_untyped_defs`, `no_implicit_optional`) with the pydantic plugin.

Pydantic AI patterns:
- Tools are plain async functions taking `RunContext[ChatDeps]`, registered in `BASE_TOOLS` / `FILE_TOOLS`
  in `chat/tools.py`. The docstring (with an `Args:` section) becomes the tool and parameter descriptions.
- Tools that surface items add them to `ctx.deps.links` (the `LinkCollector` in `chat/links.py`) as
  `AgentLink`s; the collector assigns each its `ref` (`L1`, `L2`, …) and `chat/turns.py` de-duplicates and
  persists them. The model links an item as `[text](ref:Ln)` with the `ref` the tool returned; links exist
  only from what tools returned, never from the model's text.
- Tools are wrapped with `_errors_to_model`, which turns any exception into `ToolFailed(str(exc))`: the model
  gets a failed tool result (`outcome='failed'`) it can explain, instead of the user's turn aborting (Pydantic AI
  aborts the run on any other exception raised inside a tool). Raise `ToolFailed` yourself for expected
  terminal failures, and `ModelRetry` only when the model should retry with different arguments; the wrapper
  re-raises both `ToolFailed` and `ModelRetry` unchanged.
- The system prompt is the static `DOCUMENT_CHAT_PROMPT` (`chat/prompts.py`). The current date/time is a separate
  instruction block registered with `on_change="append"`: it is re-evaluated on every request, and a change is
  appended to history as an `InstructionDeltaPart` instead of rewriting the cached prompt prefix, so the model
  always has the current time and sees when earlier turns happened. The `chat_sessions.system_prompt` column
  is legacy and unused.
- Sessions still carrying a placeholder title (`PLACEHOLDER_TITLES` in `chat/session_service.py`, e.g. the
  Flutter app's "New chat") are named after their first successful turn by `AgentFactory.title()`, a separate
  small agent with `TITLE_PROMPT`. It runs after the `done` event, and a failure keeps the placeholder.
- Every tool docstring states what the tool does, when to use it, and when not to (naming the tool to use
  instead). Keep them to one line each; `test_every_tool_says_what_it_does_when_to_use_it_and_when_not` checks it.
- Message history is stored in `chat_sessions.agent_state` as `ModelMessagesTypeAdapter` JSON. Each turn's
  assistant message id is the Pydantic AI `run_id`, which links history to `ChatTurnState` and
  `ChatTurnSource` rows. Unreadable (legacy) history loads as `None` instead of failing.
- Async tests need the explicit `@pytest.mark.asyncio` marker (pytest-asyncio runs in strict mode; an
  unmarked `async def test_*` silently does not run). Test agents with
  `pydantic_ai.models.function.FunctionModel` (or `agent.override(model=...)`), not by
  stubbing framework classes. `tests/conftest.py` provides a SQLite `session_factory`, `make_factory` and an
  `app`/`client` with dependencies overridden (no lifespan, so no Postgres/NATS); doubles live in
  `tests/support.py`. Do not monkeypatch private functions.
- A `FunctionModel` function must return a `ModelResponse`; for an `Agent(output_type=Model)`
  script structured output by returning
  `ModelResponse(parts=[ToolCallPart(tool_name=info.output_tools[0].name, args={...})])`.
  Dynamic instructions (`agent.instructions(fn)`) show up in `AgentInfo.instructions`, so a
  test can assert on them there. See `agents/tests/test_photos_api.py`.
- The agents service serves routes under `/api/v1/...` and the api-gateway agents proxy does
  not strip the prefix; a new agents endpoint needs a matching gateway route in
  `api-gateway/agents/agents.go` (`/v1/<name>` and `/v1/<name>/*path`).

# Agent Notes

- A repo-wide `go.work` exists at `go.work` listing the Go modules; use it for multi-module work.
- **Space ID and provider ID are different namespaces; never compare or substitute one for the other.**
  `spaceProviderId` is the user-visible Space name; `providerId` is the physical file provider that indexed
  files, documents, tracks and photos are keyed on. Resolve a Space path with `seraph.spaces.resolve`, join
  the user's part with `spaces.ResolvePath` (never a bare `path.Join`, which lets `..` escape the Space), and
  translate physical results back before they leave the service (`resolvedFolder`/`translate` in gallery and
  music, `toSpaceCoordinates` in file-indexer, `to_space_location` in agents). Match path prefixes on a
  segment boundary: `/alice` must not match `/alice2`. Search and gallery replies call their field
  `providerId` but carry the Space ID. In tests always use different values for the two.
- The agents API trusts `X-Seraph-User`. Never publish its port outside `docker-compose.dev.yml`.
- The api-gateway accepts only OIDC tokens issued to `auth.clientId`, `auth.appClientId` or a client in
  `auth.allowedClients`, or whose audience contains `auth.clientId`.
- WebDAV create-only uploads use `If-None-Match: *` and
  `fileprovider.RenameNoReplace`; local providers use `NewLocalDir`. Never fall
  back to a replacing `Rename`. Deploy the api-gateway and file providers before
  app clients that rely on conditional PUT.
- Mongo pipeline updates in migration JSON (golang-migrate): reading an array element with the
  field-path syntax `$items.0.field` silently evaluated to an empty array on mongo:8 (observed in the
  shares `000002` down migration, 2026-12). Use `{"$arrayElemAt": ["$items.field", 0]}` instead.
  The `shares/shares` integration tests exercise both migration directions.
- Avoid changing generated files unless updating the source schema/inputs.
- Follow existing patterns around NATS topics, tracing, and Mongo DB access.
- Keep changes localized to the service/module you are working on.

## Production access (`.env.seraph-prod`)

If `.env.seraph-prod` exists in the repo root, it holds credentials for the production instance.
It is gitignored; never commit it, print its values, or copy it elsewhere. Keep it at mode `600`.

Format (plain `KEY=value` lines, no `export`):

- `SERAPH_URL`: base URL of the production API.
- `OIDC_TOKEN_URL`: the OIDC provider's token endpoint.
- `OIDC_CLIENT_ID`: the public client ID used for the refresh grant.
- `SERAPH_REFRESH_TOKEN`: an OIDC refresh token. There is no stored access token.

To get access, run a refresh-token grant:

1. `POST` to `OIDC_TOKEN_URL` with form fields `grant_type=refresh_token`, `refresh_token=$SERAPH_REFRESH_TOKEN`
   and `client_id=$OIDC_CLIENT_ID`.
2. The response contains an `access_token` that lives about 300 seconds. Send it as
   `Authorization: Bearer <token>` to `SERAPH_URL`. Refresh again when it expires.
3. **The provider rotates refresh tokens.** Each successful grant invalidates the old
   `SERAPH_REFRESH_TOKEN` and returns a new `refresh_token`. Write the new one back into
   `.env.seraph-prod` immediately, before doing anything else (write to a temp file with mode `600`, then
   rename over the original so a crash cannot truncate it). If the write is lost, access is lost
   and the user must issue a new token.

Rules:

- Use it only when the task needs production, and keep requests read-only unless the user says otherwise.
- Never log or echo tokens; report only status codes and non-secret facts.
- If the refresh fails with an `invalid_grant`-style error, stop and tell the user. Do not retry in a loop.
- Do not refresh just to check that the file is valid; every refresh rotates the token.

## Agent skills

### Issue tracker

Issues and specs live as local markdown files under `.scratch/<feature-slug>/`. See `docs/agents/issue-tracker.md`.

### Triage labels

Default canonical label vocabulary (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`). See `docs/agents/triage-labels.md`.

### Domain docs

Single-context layout — `CONTEXT.md` + `docs/adr/` at the repo root. See `docs/agents/domain.md`.

## Environment notes

- `flutter` is not on `PATH` in agent sessions here; the SDK lives at
  `/home/vortex/Development/flutter/flutter/bin` (add it to `PATH`).
- Local Android emulator and web validation may need `QT_QPA_PLATFORM=xcb` (an inherited `wayland`
  value prevents the emulator's Qt startup) and `CHROME_EXECUTABLE=/usr/bin/chromium`. For an
  emulator reaching a host-loopback test server over the app's allowed cleartext loopback, use
  `adb -s <device> reverse tcp:<port> tcp:<port>` and connect to `127.0.0.1` on the device.
- Flutter integration tests use the standard `test_driver/integration_test.dart`. On web, start
  `chromedriver --port=4444` and run `flutter drive` with `--driver=test_driver/integration_test.dart`,
  `--target=integration_test/<name>_test.dart`, `-d web-server`, `--driver-port=4444` and
  `--chrome-binary=/usr/bin/chromium`; do not substitute `flutter test -d chrome`. Keep shared helpers under
  `integration_test/`: web target compilation cannot import a relative helper from `test/`.
- `flutter test` VM tests CANNOT reach a real service: flutter_test installs `_MockHttpOverrides`, which
  answers every real HTTP client with an empty `400` and never touches the network. A check that must cross
  a real service boundary (gateway, WebDAV Space, agents API) therefore has to be an `integration_test`
  target run on a real device (`flutter test -d <device>` / `flutter drive -d web-server`); a widget test
  against the production classes only proves the app side. Related traps: `tester.runAsync` converts a
  thrown error into a `null` result (catch inside the callback instead of `expectLater(..., throwsA)`), and
  dio's web XHR sends `withCredentials`, so a CORS harness proxy must echo the request Origin and send
  `Access-Control-Allow-Credentials: true` - a wildcard `Access-Control-Allow-Origin: *` is rejected.
- The real api-gateway answers a write into a read-only Space with **405 Method Not Allowed**, not 403:
  the atomic PUT stages the upload next to the target and `x/net/webdav`'s handlePut maps the read-only
  Write failure to 405 (documented in `api-gateway/webdav/atomic_put.go`). App code that classifies
  read-only failures by status (`translateWebDavError`) must treat 405 as the read-only signal too.
- Kotlin in `app/seraph_app/android`: this Flutter version's embedding has NO
  `io.flutter.plugin.common.Task` and NO `io.flutter.plugin.common.PlatformException`.
  `MethodChannel.invokeMethod(String, Object)` returns `void`; the Result-shaped
  overload is `invokeMethod(String, Object, MethodChannel.Result)`, whose
  `error` override is `(String, String?, Any?)`. The SDK's
  `ProxyFileDescriptorCallback` is the top-level `android.os.ProxyFileDescriptorCallback`
  with `onRead(long, int, byte[])` - not a `StorageManager` nested class with a
  `ByteBuffer`. `androidx.core` (FileProvider) is on the app classpath already.
  Running `./gradlew` directly needs `JAVA_HOME=/usr/lib/jvm/java-17-openjdk`
  (the system `java` is 8). A literal `*/*` inside a Kotlin block comment
  (KDoc included) terminates the comment at its `*/` and breaks the build -
  write the wildcard out in prose there.
- `dart:ffi` is NOT available on Web: importing it anywhere in the
  `main.dart` graph fails `flutter build web` at compile time (dart2js).
  Native-only code goes in its own file behind a conditional import -
  `import 'x_web.dart' if (dart.library.ffi) 'x_ffi.dart';` (verified:
  dart2js picks the stub, the VM/native picks the ffi file) - plus a
  `kIsWeb` runtime guard. `dart:io` DOES compile on Web (stub). Prefer a
  MethodChannel to the platform's own API over hand-rolled FFI where one
  exists: this repo's Send free-space check went that route after an FFI
  `statvfs` buffer proved overflow-prone (a too-small buffer corrupts the
  heap and no gate executes FFI code) - see `MainActivity.kt`'s `freeSpace`
  (`StatFs`) and `FileService.freeSpaceBytes`.
- `FileSystemEntity.setLastModifiedSync` does not exist in dart:io - only
  `File` has it. Tests that backdate a directory's mtime have no Dart API;
  age a session by its members' mtimes instead (see `SendFiles`' cleanup).
- Agent sessions here run with a **private `/tmp`** (PrivateTmp): files
  written to `/tmp` are invisible to the Docker daemon, so a `docker run -v
  /tmp/...:/data` bind mount arrives **empty** and services report "no such
  file or directory" for content that plainly exists. Put anything a container
  must read or write (walkthrough test data, fixtures) under a shared path
  such as `/home/vortex/...`, and verify with `docker run --rm -v <host>:<ctr>
  alpine ls <ctr>` before debugging the service.
- Consistent sharing (spec 006) goes through the `seraph/share` MethodChannel:
  Dart side `app/seraph_app/lib/src/share/android_share_bridge.dart`
  (`AndroidShareBridge`, called only when `!kIsWeb && Platform.isAndroid`),
  native side `MainActivity.kt` plus `RelayProvider.kt`. Dart→native methods:
  `openWith`, `openDeviceCopy`, `send`, `sendText`; native→Dart `authHeaders`
  is the relay's credential callback. `RelayProvider` is a ContentProvider
  (authority `<packageName>.relay`) that streams a file from the server to a
  third-party app as `content://…relay/<id>/<name>` and fetches auth headers
  from Dart per read - the OIDC token never leaves the Dart process. Anything
  touching this channel or the relay changes `android/`, so gate it with
  `flutter build apk` - `flutter analyze` and the web build do not exercise
  the Android side at all.
