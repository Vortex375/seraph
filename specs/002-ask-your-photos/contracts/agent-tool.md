# Agent tool contract: `search_photos`

Registered in `BASE_TOOLS` (`agents/chat/tools.py`), wrapped with `_errors_to_model`. Docstring follows the
one-line what / when / when-not rule checked by `test_every_tool_says_what_it_does_when_to_use_it_and_when_not`:

- What: find the user's photos by what they show, who is in them, where and when they were taken.
- When: the user asks for photos or pictures.
- When not: questions about document content (use `search_knowledge_base`) or file names (use `search_files`).

Arguments (all optional; at least one must be given, else `ModelRetry`):

| Arg | Type | Meaning |
|---|---|---|
| `text` | str | visual description, English, no names/places/dates |
| `people` | list[str] | person names; all must appear. A name matches exactly, or by whole words (`"Anna"` → Anna Smith); a name matching several Persons requires all of them (R5) |
| `place` | str | `"Lisbon"` or `"Paris, France"` |
| `captured_from`, `captured_to` | `YYYY-MM-DD` | inclusive |
| `tag` | str | a content tag |

Result returned to the model:

```json
{ "count": 132, "shown": 50,
  "photos": [{ "provider_id": "space1", "path": "/Photos/2026/a.jpg" }],
  "unresolved": { "people": ["Zoe"], "place": null },
  "ambiguous": [{ "name": "Anna", "matched": ["Anna Smith", "Anna Jones"] }] }
```

`ambiguous` lists typed names that matched more than one Person (all of them were searched for). The reply
must name them and offer to narrow (FR-018a); the model narrows by calling again with one full name.
It is the contracts/http.md `ambiguous` with names only (`matched` instead of `persons: [{id, name}]`):
the model never needs Person ids.

Side effect: the `shown` photos are appended to `ctx.deps.citations` (`{provider_id, path, label: path}`),
in result order. `ai-unavailable` → `ToolFailed("photo search is not available")`.
