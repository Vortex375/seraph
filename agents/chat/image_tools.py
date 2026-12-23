from __future__ import annotations

import base64
from typing import Any, Literal, TypedDict

from pydantic_ai import RunContext, ToolFailed

from chat.tools import ChatDeps, _errors_to_model
from documents.models import GeneratedImage, SourceImage
from images.client import ImageServiceError
from images.references import ReferencePhotoError

AspectRatio = Literal["1:1", "4:3", "3:4", "16:9", "9:16", "21:9"]


def _image_reference(media_type: str, data: bytes) -> dict[str, Any]:
    """One ``references`` entry carrying exactly these bytes (an image or a sanitized Thumbnail)."""
    return {
        "type": "image_url",
        "image_url": {"url": f"data:{media_type};base64,{base64.b64encode(data).decode()}"},
    }


class ImageRef(TypedDict):
    """One image in Space coordinates, the form `search_photos` returns."""

    provider_id: str
    path: str


async def generate_image(
    ctx: RunContext[ChatDeps],
    prompt: str,
    aspect_ratio: AspectRatio | None = None,
    proposal_id: str | None = None,
    based_on: list[str] | None = None,
) -> dict[str, Any]:
    """Create one Generated Image from a text description; the user's pictures go only through a confirmed proposal.

    Use only when the user's own message asks to create, generate, draw or change an image, and only once per turn.
    To change or combine Generated Images and Source Images of this chat, pass their ids as `based_on`: they and
    their confirmed Reference Photos carry over without a new confirmation, unless the change adds new pictures.
    Do not use to find existing photos (use search_photos), after a photo search or a proposal in this turn, for an
    unclear request, or to retry a failed request.

    Args:
        prompt: Full description of the image to create.
        aspect_ratio: Requested shape, only when the user names one; unsupported values are omitted.
        proposal_id: The proposal the user confirmed with the button for this turn; no earlier one is accepted.
        based_on: Ids of this chat's Generated or Source Images to use; they are sent first, in this order.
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

        # Contract check 3 (contracts/agent-tools.md): a proposal is usable only in the turn its button
        # press started, so one press allows at most one send. The id comes from the API request, never
        # from the model or the message text; any other id gets the same answer (FR-013).
        reference_photos: list[dict[str, str]] = []
        if proposal_id is not None:
            proposal = (
                await store.load_confirmed_proposal(ctx.deps.user_id, ctx.deps.session_id, proposal_id)
                if proposal_id == ctx.deps.confirmed_proposal_id
                else None
            )
            if proposal is None:
                raise ToolFailed(
                    "The user has to confirm the photos with the button before they can be used. A press counts "
                    "once: to send photos again, propose them again."
                )
            reference_photos = [dict(photo) for photo in proposal.photos or []]
            if not reference_photos:
                raise ToolFailed("The confirmed proposal has no photos; propose a new set.")

        # Contract check 4 (FR-006): the image to change must live in this session. get_image joins
        # the session and checks the user, so an unknown or foreign id gets the same refusal; the
        # earlier row is only read, never changed, and its confirmed photos stay confirmed for the
        # version chain (FR-013), so a change needs no new confirmation (research.md R9).
        earlier: list[GeneratedImage | SourceImage] = []
        for image_id in dict.fromkeys(based_on or []):
            found = await store.get_image(
                ctx.deps.user_id, ctx.deps.session_id, image_id
            ) or await store.get_source_image(ctx.deps.user_id, ctx.deps.session_id, image_id)
            if found is None:
                raise ToolFailed("The image to change is not in this chat; ask which Generated Image to change.")
            earlier.append(found)

        capabilities = await images.capabilities()
        # Contract check 5: the model must accept the number of references, and each image of this
        # chat counts as one of them (T040). Nothing is dropped to make a request fit (spec 011 FR-009).
        limit = capabilities.input_references_max
        sent_count = len(reference_photos) + len(earlier)
        if sent_count > limit:
            if limit == 0:
                raise ToolFailed(
                    "The image model takes no input images, so it cannot change a Generated Image."
                    if earlier
                    else "The image model takes no input images; generate from the description only."
                )
            detail = (
                f"the confirmed proposal has {len(reference_photos)}"
                if not earlier
                else f"this request sends {sent_count} references, including images of this chat"
            )
            raise ToolFailed(f"The image model accepts at most {limit} input images, but {detail}.")

        # R9: images of this chat go first; their own bytes are the references, the photos they were
        # made from are neither sent again nor dropped from the new row.
        references = [_image_reference(found.media_type, found.data) for found in earlier]
        if reference_photos:
            # Contract check 6: every photo is resolved for this user again (FR-015) and loaded
            # as a sanitized Thumbnail (FR-018); one failure means nothing is sent.
            pipeline = ctx.deps.references
            if pipeline is None:
                raise ToolFailed("File access is not configured; the confirmed photos cannot be sent.")
            loaded = await pipeline.load(ctx.deps.user_id, reference_photos)
            references.extend(_image_reference(photo.media_type, photo.data) for photo in loaded)

        # With several Source Images a reference number need not be the picture number, so the server
        # says which is which instead of relying on the chat model (spec 011 research R6).
        sources = ctx.deps.source_image_ids
        if len(sources) > 1 and earlier:
            labels = [
                f"Reference {number} is picture {sources.index(found.id) + 1}."
                if found.id in sources
                else f"Reference {number} is an earlier result."
                for number, found in enumerate(earlier, start=1)
            ]
            prompt = f"{prompt}\n\n{' '.join(labels)}"

        ratio_applied = aspect_ratio is not None and aspect_ratio in capabilities.aspect_ratios
        result = await images.generate(
            prompt,
            aspect_ratio=aspect_ratio if ratio_applied else None,
            references=references,
        )
        # The new row lists the earlier image's Reference Photos plus the newly confirmed ones
        # (data-model.md `generated_images.reference_photos`), deduplicated by photo coordinates;
        # the earlier row is retained untouched.
        combined_photos: list[dict[str, str]] = []
        seen_keys: set[tuple[str, str]] = set()
        carried = [photo for found in earlier if isinstance(found, GeneratedImage) for photo in found.reference_photos]
        for photo in [*carried, *reference_photos]:
            key = (photo.get("provider_id", ""), photo.get("path", ""))
            if key in seen_keys:
                continue
            seen_keys.add(key)
            combined_photos.append({"provider_id": key[0], "path": key[1]})
        image = await store.save_image(
            session_id=ctx.deps.session_id,
            assistant_message_id=ctx.run_id,
            prompt=prompt,
            media_type=result.media_type,
            data=result.data,
            reference_photos=combined_photos,
            based_on_id=earlier[0].id if earlier else None,
        )
    except ToolFailed:
        raise
    except ReferencePhotoError as exc:
        # The check's and loader's messages are safe to return to the model as-is.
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
        "references": combined_photos,
        "aspect_ratio_applied": ratio_applied,
    }


async def propose_reference_photos(ctx: RunContext[ChatDeps], images: list[ImageRef]) -> dict[str, Any]:
    """Propose exact images of the user's files or photo library as input, for the user to confirm with a button.

    Use before an existing picture is changed or used as a reference, with images from search or folder results.
    Do not use to only show pictures (use search_photos), for famous people or fictional characters, or twice a turn.

    Args:
        images: The chosen images, each with the `provider_id` (the file tools' `space`) and `path` a tool returned.
    """
    # Set before the first await: a proposal is one per turn, and like a photo search it blocks
    # generate_image for the rest of this turn (R6), even when the proposal itself fails.
    if ctx.deps.proposal_attempted:
        raise ToolFailed("Only one photo proposal may be made in a turn; ask the user to check the first proposal.")
    ctx.deps.proposal_attempted = True
    ctx.deps.photo_search_used = True

    try:
        client = ctx.deps.images
        store = ctx.deps.image_store
        pipeline = ctx.deps.references
        if client is None:
            raise ToolFailed("Image generation is not set up on this server.")
        if store is None:
            raise ToolFailed("Image storage is not configured on this server.")
        if pipeline is None:
            raise ToolFailed("File access is not configured on this server.")
        if not ctx.run_id:
            raise ToolFailed("Image generation has no assistant message id.")

        capabilities = await client.capabilities()
        # All or nothing: anything the user may not open, or that is no image, refuses the whole set (FR-016).
        chosen = await pipeline.check(
            ctx.deps.user_id, [{"provider_id": image["provider_id"], "path": image["path"]} for image in images],
            capabilities.input_references_max,
        )
        proposal = await store.create_proposal(
            session_id=ctx.deps.session_id,
            assistant_message_id=ctx.run_id,
            photos=[photo.to_dict() for photo in chosen],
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
        "photos": [photo.to_dict() for photo in chosen],
    }


IMAGE_TOOLS = [_errors_to_model(generate_image), _errors_to_model(propose_reference_photos)]
