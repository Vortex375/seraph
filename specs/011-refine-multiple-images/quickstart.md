# Quickstart: validate Refine Several Images

Prerequisites as in [010](../010-refine-image-with-ai/quickstart.md) (dev stack with an image model; costs money).
Upgrade a stack that already has 010 data, so migration 0005 runs on a filled table.

| # | Do | Expect |
|---|---|---|
| 1 | Open an old 010 chat after the upgrade | its image is still shown |
| 2 | Select 3 photos, deselect the second | numbers read 1, 2 |
| 3 | Select cat, then lake; refine with "cat from the first, scenery from the second" | dialog and chat show 1, 2; result matches |
| 4 | "Use the dog from picture 3" in a 3-photo chat | new version, no confirm button |
| 5 | Reload the chat | same photos, same numbers |
| 6 | Select more photos than the model takes | chat opens, answer names the limit; "just use 1 and 2" works |
| 7 | Include a HEIC photo | "Picture n" named, no chat, selection kept |
| 8 | One photo selected | behaves like the viewer button |

Gates: see [plan.md](plan.md), Constitution Check.
