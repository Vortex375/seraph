from __future__ import annotations

import base64
from collections.abc import Sequence
from typing import Any, Literal

from pydantic_ai import RunContext, ToolFailed

from chat.tools import ChatDeps, _errors_to_model
from documents.models import GeneratedImage
from images.client import ImageServiceError
from images.references import LoadedReferencePhoto, ReferencePhotoError

AspectRatio = Literal["1:1", "4:3", "3:4", "16:9", "9:16", "21:9"]


def _image_reference(media_type: str, data: bytes) -> dict[str, Any]:
    """One ``references`` entry carrying exactly these bytes (an image or a sanitized Thumbnail)."""
    return {
        "type": "image_url",
        "image_url": {"url": f"data:{media_type};base64,{base64.b64encode(data).decode()}"},
    }


def _reference_prompt_line(loaded: Sequence[LoadedReferencePhoto], start: int = 1) -> str:
    """The generated prompt line naming which reference shows whom, by number (contracts/image-api.md).

    Photos arrive grouped by person (the picker's order); consecutive numbers of one person become
    one range so the line stays short. ``start`` is the 1-based reference number of the first
    photo, so a refinement keeps the earlier image's number (research.md R9).
    """
    groups: list[tuple[str, int, int]] = []
    for offset, photo in enumerate(loaded):
        number = start + offset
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
    based_on: str | None = None,
) -> dict[str, Any]:
    """Create one Generated Image from an explicit text description; library photos go only through a confirmed proposal.

    Use only when the user's own message asks to create, generate, draw or change an image, and only once per turn.
    To change a Generated Image of this chat, pass its id as `based_on`: the earlier image and its confirmed
    Reference Photos carry over without a new confirmation, unless the change adds new photos.
    Do not use to find existing photos (use search_photos), after a photo search or a proposal in this turn, for an
    unclear request, or to retry a failed request.

    Args:
        prompt: Full description of the image to create.
        aspect_ratio: Requested shape, only when the user names one; unsupported values are omitted.
        proposal_id: A proposal the user confirmed with the button; only its exact photos are sent as references.
        based_on: Id of the Generated Image in this chat to change; it is sent first as the reference.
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
        if proposal_id is not None:
            proposal = await store.load_confirmed_proposal(ctx.deps.user_id, ctx.deps.session_id, proposal_id)
            if proposal is None:
                raise ToolFailed("The user has to confirm the photos with the button before they can be used.")
            reference_photos = [dict(photo) for photo in proposal.photos or []]
            if not reference_photos:
                raise ToolFailed("The confirmed proposal has no photos; propose a new set.")

        # Contract check 4 (FR-006): the image to change must live in this session. get_image joins
        # the session and checks the user, so an unknown or foreign id gets the same refusal; the
        # earlier row is only read, never changed, and its confirmed photos stay confirmed for the
        # version chain (FR-013), so a change needs no new confirmation (research.md R9).
        earlier: GeneratedImage | None = None
        if based_on is not None:
            earlier = await store.get_image(ctx.deps.user_id, ctx.deps.session_id, based_on)
            if earlier is None:
                raise ToolFailed("The image to change is not in this chat; ask which Generated Image to change.")

        capabilities = await images.capabilities()
        # Contract check 5: the model must accept the number of references, and the earlier image
        # counts as one of them (T040).
        limit = capabilities.input_references_max
        sent_count = len(reference_photos) + (1 if earlier is not None else 0)
        if sent_count > limit:
            if limit == 0:
                raise ToolFailed(
                    "The image model takes no input images, so it cannot change a Generated Image."
                    if earlier is not None
                    else "The image model takes no input images; generate from the description only."
                )
            detail = (
                f"the confirmed proposal has {len(reference_photos)}"
                if earlier is None
                else f"this request sends {sent_count} references, including the earlier image"
            )
            raise ToolFailed(f"The image model accepts at most {limit} input images, but {detail}.")

        references: list[dict[str, Any]] = []
        sent_prompt = prompt
        if earlier is not None:
            # R9: the earlier Generated Image goes first; its own bytes are the reference, its
            # photos are neither sent again nor dropped from the new row.
            references.append(_image_reference(earlier.media_type, earlier.data))
        if reference_photos:
            # Contract check 6: every photo is resolved for this user again (FR-015) and loaded
            # as a sanitized Thumbnail (FR-018); one failure means nothing is sent.
            pipeline = ctx.deps.references
            if pipeline is None:
                raise ToolFailed("Photo search is unavailable; the confirmed photos cannot be sent.")
            loaded = await pipeline.load(ctx.deps.user_id, reference_photos)
            first_photo_number = len(references) + 1
            references.extend(_image_reference(photo.media_type, photo.data) for photo in loaded)
            sent_prompt = f"{prompt}\n\n{_reference_prompt_line(loaded, start=first_photo_number)}"

        ratio_applied = aspect_ratio is not None and aspect_ratio in capabilities.aspect_ratios
        result = await images.generate(
            sent_prompt,
            aspect_ratio=aspect_ratio if ratio_applied else None,
            references=references,
        )
        # The new row lists the earlier image's Reference Photos plus the newly confirmed ones
        # (data-model.md `generated_images.reference_photos`), deduplicated by photo coordinates;
        # the earlier row is retained untouched.
        combined_photos: list[dict[str, str]] = []
        seen_keys: set[tuple[str, str]] = set()
        for photo in [*(earlier.reference_photos if earlier is not None else []), *reference_photos]:
            key = (photo.get("provider_id", ""), photo.get("path", ""))
            if key in seen_keys:
                continue
            seen_keys.add(key)
            combined_photos.append(dict(photo))
        image = await store.save_image(
            session_id=ctx.deps.session_id,
            assistant_message_id=ctx.run_id,
            prompt=sent_prompt,
            media_type=result.media_type,
            data=result.data,
            reference_photos=combined_photos,
            based_on_id=earlier.id if earlier is not None else None,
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
        "references": list(dict.fromkeys(photo["person"] for photo in combined_photos)),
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
