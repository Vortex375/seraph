# Agent tool changes

## `propose_reference_photos`

```json
{ "images": [ { "provider_id": "photos", "path": "/2024/harbour.jpg" } ] }
```

Replaces the spec 007 arguments `people` and `exclude`. `provider_id` is the Space name (`space` in the file
tools' results). One proposal per turn; `generate_image` stays blocked for the rest of that turn.

Returns `{ "proposal_id", "photos": [ { "provider_id", "path" } ] }`, or a failed result (research R9).

## `generate_image`

Arguments unchanged. `based_on` also accepts the chat's Source Image id. The result's `references` lists the
`{provider_id, path}` of the Reference Photos used.
