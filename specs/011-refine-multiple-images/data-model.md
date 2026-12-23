# Data Model

## SourceImage (`source_images`)
| Field | Change |
|---|---|
| `position` | new, integer, not null, default 1; 1..32, the pick order, never changes |
| `session_id` | no longer unique alone; unique with `position` |

Migration `0005_source_images_position` (idempotent): add the column; drop `source_images_session_id_key`; add
`uq_source_images_session_position` if missing. Existing rows become picture 1.

## GeneratedImage
No schema change. `based_on_id` holds the first id of `based_on`; `reference_photos` is the union of those of every
Generated Image in `based_on` plus the confirmed proposal's.

## Deletion
Unchanged: all Source Images go with their chat.
