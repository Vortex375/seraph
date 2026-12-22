from __future__ import annotations

import base64
from collections.abc import Sequence
from typing import Any, Literal

from pydantic_ai import RunContext, ToolFailed

from chat.tools import ChatDeps, _errors_to_model
from images.client import ImageServiceError
from images.references import LoadedReferencePhoto, ReferencePhotoError

AspectRatio = Literal["1:1", "4:3", "3:4", "16:9", "9:16", "21:9"]


def _reference_prompt_line(loaded: Sequence[LoadedReferencePhoto]) -> str:
    """The generated prompt line naming which reference shows whom, by number (contracts/image-api.md).

    Photos arrive grouped by person (the picker's order); consecutive numbers of one person become
    one range so the line stays short.
    """
    groups: list[tuple[str, int, int]] = []
    for number, photo in enumerate(loaded, start=1):
        if groups and groups[-1][0] == photo.person:
            groups[-1] = (photo.person, groups[-1][1], number)
        else:
            groups.append((photo.person, number, number))
    parts = [
        f"reference {first} shows {person}" if first == last else f"references {first}-{last} show {person}"
        for person, first, last in groups
    ]
    return "Reference photos: " + "; ".join(parts) + "."


async def generate_image(
    ctx: RunContext[ChatDeps],
    prompt: str,
    aspect_ratio: AspectRatio | None = None,
    proposal_id: str | None = None,
) -> dict[str, Any]:
    """Create one Generated Image from an explicit text description; library photos go only through a confirmed proposal.

    Use only when the user's own message asks to create, generate, draw or change an image, and only once per turn.
    Do not use to find existing photos (use search_photos), after a photo search or a proposal in this turn, for an
    unclear request, or to retry a failed request.

    Args:
        prompt: Full description of the image to create.
        aspect_ratio: Requested shape, only when the user names one; unsupported values are omitted.
        proposal_id: A proposal the user confirmed with the button; only its exact photos are sent as references.
    """
    # There is deliberately no await between this check and assignment: parallel tool calls in one turn
    # cannot both pass the guard, and a failed first attempt still consumes the turn's single attempt.
    if ctx.deps.generation_attempted:
        raise ToolFailed("Only one image may be generated in a turn; do not retry the first request.")
    if ctx.deps.photo_search_used:
        raise ToolFailed(
            "A photo search or proposal already ran in this turn; do not generate an image in the same turn."
        )
    ctx.deps.generation_attempted = True

    try:
        images = ctx.deps.images
        store = ctx.deps.image_store
        if images is None:
            raise ToolFailed("Image generation is not set up on this server.")
        if store is None:
            raise ToolFailed("Image storage is not configured on this server.")
        if not ctx.run_id:
            raise ToolFailed("Image generation has no assistant message id.")

        # Contract check 3 (contracts/agent-tools.md): a proposal is usable only when the user
        # confirmed it with the button; an open, declined or foreign id gets the same answer, so
        # no library photo ever reaches the provider without that confirmation (FR-013).
        reference_photos: list[dict[str, str]] = []
        references: list[dict[str, Any]] = []
        sent_prompt = prompt
        capabilities = None
        if proposal_id is not None:
            proposal = await store.load_confirmed_proposal(ctx.deps.user_id, ctx.deps.session_id, proposal_id)
            if proposal is None:
                raise ToolFailed("The user has to confirm the photos with the button before they can be used.")
            reference_photos = [dict(photo) for photo in proposal.photos or []]
            if not reference_photos:
                raise ToolFailed("The confirmed proposal has no photos; propose a new set.")
            capabilities = await images.capabilities()
            # Contract check 5: the model must accept the number of references.
            limit = capabilities.input_references_max
            if len(reference_photos) > limit:
                if limit == 0:
                    raise ToolFailed("The image model takes no input images; generate from the description only.")
                raise ToolFailed(
                    f"The image model accepts at most {limit} reference photos, "
                    f"but the confirmed proposal has {len(reference_photos)}."
                )
            # Contract check 6: every photo is resolved for this user again (FR-015) and loaded
            # as a sanitized Thumbnail (FR-018); one failure means nothing is sent.
            pipeline = ctx.deps.references
            if pipeline is None:
                raise ToolFailed("Photo search is unavailable; the confirmed photos cannot be sent.")
            loaded = await pipeline.load(ctx.deps.user_id, reference_photos)
            references = [
                {
                    "type": "image_url",
                    "image_url": {"url": f"data:{photo.media_type};base64,{base64.b64encode(photo.data).decode()}"},
                }
                for photo in loaded
            ]
            sent_prompt = f"{prompt}\n\n{_reference_prompt_line(loaded)}"

        if capabilities is None:
            capabilities = await images.capabilities()
        ratio_applied = aspect_ratio is not None and aspect_ratio in capabilities.aspect_ratios
        result = await images.generate(
            sent_prompt,
            aspect_ratio=aspect_ratio if ratio_applied else None,
            references=references,
        )
        image = await store.save_image(
            session_id=ctx.deps.session_id,
            assistant_message_id=ctx.run_id,
            prompt=sent_prompt,
            media_type=result.media_type,
            data=result.data,
            reference_photos=reference_photos,
        )
    except ToolFailed:
        raise
    except ReferencePhotoError as exc:
        # The picker's and loader's messages are safe to return to the model as-is.
        raise ToolFailed(str(exc)) from None
    except ImageServiceError as exc:
        # Expected provider failures go to the model without being logged; provider text can echo user input.
        raise ToolFailed(str(exc)) from None
    except Exception:
        # In particular, do not log database exceptions: their parameters can contain the prompt or image bytes.
        raise ToolFailed("Image generation failed and no image was stored.") from None

    ctx.deps.generated_image = image
    return {
        "image_id": image.id,
        "references": list(dict.fromkeys(photo["person"] for photo in reference_photos)),
        "aspect_ratio_applied": ratio_applied,
    }


async def propose_reference_photos(
    ctx: RunContext[ChatDeps],
    people: list[str],
    exclude: list[str] | None = None,
) -> dict[str, Any]:
    """Propose Reference Photos of named People from the user's photo library for the user to confirm.

    Use when the user asks to create an image of someone from their own photo library, before anything is generated.
    Do not use for famous people or fictional characters (describe them in generate_image), to find photos to show
    (use search_photos), or a second time in one turn.

    Args:
        people: Names from the user's request, at least one.
        exclude: "provider_id:path" strings of photos the user rejected, as an earlier proposal returned.
    """
    # Set before the first await: a proposal is one per turn, and like a photo search it blocks
    # generate_image for the rest of this turn (R6), even when the proposal itself fails.
    if ctx.deps.proposal_attempted:
        raise ToolFailed("Only one photo proposal may be made in a turn; ask the user to check the first proposal.")
    ctx.deps.proposal_attempted = True
    ctx.deps.photo_search_used = True

    try:
        images = ctx.deps.images
        store = ctx.deps.image_store
        pipeline = ctx.deps.references
        if images is None:
            raise ToolFailed("Image generation is not set up on this server.")
        if store is None:
            raise ToolFailed("Image storage is not configured on this server.")
        if pipeline is None:
            raise ToolFailed("Photo search is not configured on this server.")
        if not ctx.run_id:
            raise ToolFailed("Image generation has no assistant message id.")

        capabilities = await images.capabilities()
        # Unknown, ambiguous and photo-less names, an unavailable search and a limit below the
        # number of people all fail here with a safe reason the agent passes on (FR-017).
        picked = await pipeline.pick(
            ctx.deps.user_id, people, exclude or [], capabilities.input_references_max
        )
        proposal = await store.create_proposal(
            session_id=ctx.deps.session_id,
            assistant_message_id=ctx.run_id,
            photos=[photo.to_dict() for photo in picked],
        )
    except ToolFailed:
        raise
    except ReferencePhotoError as exc:
        raise ToolFailed(str(exc)) from None
    except ImageServiceError as exc:
        raise ToolFailed(str(exc)) from None
    except Exception:
        # Do not log database exceptions: their parameters can contain user data.
        raise ToolFailed("The Reference Photos could not be proposed.") from None

    # The proposal is the answer's proposal card; it adds no Agent Links (R7), so the photos
    # never appear as a link strip, and the model cannot change them: only the button confirms.
    ctx.deps.proposal = proposal
    return {
        "proposal_id": proposal.id,
        "photos": [{"person": photo.person, "photo": photo.key} for photo in picked],
    }


IMAGE_TOOLS = [_errors_to_model(generate_image), _errors_to_model(propose_reference_photos)]
