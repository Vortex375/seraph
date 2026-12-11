---
status: accepted
date: 2026-12-11
---

# The music library is a `music` service read model served through the gateway's Subsonic handler

Seraph supports the Subsonic API for third-party music clients. Like Gallery Mode, that needs a
server-side **read model** of the library — Tracks indexed from user-owned Music Folders — built by
consuming file-change events rather than querying the File Index directly. This decision fixes three
things: which service owns what, where the library comes from, and how requests on `/subsonic/rest/*`
are authenticated. It complements [ADR 0001](0001-gallery-read-model-and-device-mirror.md), whose
read-model shape (event-driven indexing, per-user folder visibility resolved at query time, backfill
for pre-existing files) this feature deliberately reuses rather than restates.

## Considered options

**Letting the `music` service serve HTTP itself.** Rejected: the gateway is Seraph's only HTTP ingress,
and a second public port would mean a copy of OIDC/session auth in a backend service — exactly the
duplication the architecture forbids. Sending audio bytes over NATS request/reply was also rejected:
megabytes would be chunked for no gain, while the gateway already reads files through the File Provider
client with seekable readers (`http.ServeContent` gives Range support).

**Extending `gallery` instead of adding a `music` service.** Rejected: different read model, different
lifecycle. The spec and CONTEXT.md treat Gallery Mode and the music library as parallel features, not
one.

## Decision

**Service split (R2).** A new Go module `music` (MongoDB database `seraph-music`) owns the library, the
Music Folders and per-user listening data, mirroring `gallery`. The Subsonic HTTP surface lives in
`api-gateway/subsonic` as a `GatewayHandler` like `api-gateway/gallery`: it authenticates, parses
parameters, forwards one NATS request per call to `music`, and encodes the reply as XML or JSON.
Byte-serving endpoints (`stream`, `download`, `getCoverArt`) ask `music` to resolve an id to a physical
`(providerId, path)` for that user, then serve the bytes from the gateway.

**Ingestion copies the gallery pipeline exactly (R3).** The `music` service adds a durable JetStream
consumer `SERAPH_MUSIC_INGEST` on `SERAPH_FILE_CHANGED`, filters events through an in-memory prefix
cache of every user's resolved Music Folders, backfills a newly added folder through the paged
`seraph.fileindex.list` request resuming from a cursor, follows `spaces.changed` to re-resolve prefixes,
and rescans through the File Provider walk. Tags come from `seraph.audio.tags` (audio-metadata) per
file, and only for audio files; folder images are recorded as cover candidates, never tagged. Generalizing
gallery's ingestion into a shared library first was considered and **deferred**: two copies are cheap to
compare, and the right abstraction becomes visible after `music` exists. Extracting it now would mean
refactoring a heavily tested service as a precondition. See ADR 0001 for why the pipeline has this shape
(tombstones, idempotency on `(providerId, path)`, `spaces.changed`).

**Authentication order on `/subsonic/rest/*` (R7).** Each request is authenticated in this order:

1. `apiKey` present: if any of `u`/`p`/`t`/`s` is also present, error **43** (conflicting parameters);
   otherwise look up SHA-256(key) among stored keys — no match returns error **44**. A match sets the
   user id and updates `lastUsedAt`, throttled to once a minute per key.
2. `u` with `p`, or `t` with `s`, and no `apiKey`: error **42** (auth mechanism not supported); clients
   are expected to fall back to apiKey.
3. Neither: delegate to the existing `Auth.AuthMiddleware` (session cookie, bearer token, Basic with an
   app password), with its HTTP-level failures mapped to Subsonic error **40** in the requested format.

`getOpenSubsonicExtensions` stays public, as the extension requires, and `noAuth` mode treats every
request as user `anonymous`, as everywhere else. Keys are 32 random bytes, base64url-encoded with a
`seraph_` prefix and shown once; they are stored hashed (SHA-256) in a `subsonicApiKeys` collection in
the gateway's auth database next to `tokens`, with `userId`, `name`, `createdAt` and `lastUsedAt`. A fast
hash is correct here because the key is 256 random bits, not a human password.

**Known ceiling:** a key maps to a user id, not to an IdP session — disabling a user at the identity
provider does not disable their keys (Space access is still re-checked on every request). The upgrade
path, if it ever matters, is to bind a key to the user's stored refresh token, as app passwords do, and
introspect it.

## Consequences

- Two services consume `SERAPH_FILE_CHANGED` with near-identical pipelines. That duplication is
  deliberate and temporary: extracting a shared ingestion library is a recorded follow-up once both
  copies exist and can be compared.
- Music-specific concerns (track identity across moves, album/artist grouping, folder browsing ids) stay
  behind `music`; nothing about them leaks into the gateway beyond one NATS contract.
- Third-party clients reach Seraph with a Subsonic API key alone; the Seraph app's bearer token and web
  sessions keep working unchanged via the delegated middleware.
