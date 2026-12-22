from __future__ import annotations

from typing import Any, Literal

from pydantic_ai import RunContext, ToolFailed

from chat.tools import ChatDeps, _errors_to_model
from images.client import ImageServiceError

AspectRatio = Literal["1:1", "4:3", "3:4", "16:9", "9:16", "21:9"]


async def generate_image(
    ctx: RunContext[ChatDeps],
    prompt: str,
    aspect_ratio: AspectRatio | None = None,
) -> dict[str, Any]:
    """Create one Generated Image from an explicit text description, with no library photos.

    Use only when the user's own message asks to create, generate, draw or change an image, and only once per turn.
    Do not use to find existing photos (use search_photos), after a photo search in this turn, for an unclear request,
    or to retry a failed request.

    Args:
        prompt: Full description of the image to create.
        aspect_ratio: Requested shape, only when the user names one; unsupported values are omitted.
    """
    # There is deliberately no await between this check and assignment: parallel tool calls in one turn
    # cannot both pass the guard, and a failed first attempt still consumes the turn's single attempt.
    if ctx.deps.generation_attempted:
        raise ToolFailed("Only one image may be generated in a turn; do not retry the first request.")
    if ctx.deps.photo_search_used:
        raise ToolFailed("A photo search already ran in this turn; do not generate an image in the same turn.")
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

        capabilities = await images.capabilities()
        ratio_applied = aspect_ratio is not None and aspect_ratio in capabilities.aspect_ratios
        result = await images.generate(
            prompt,
            aspect_ratio=aspect_ratio if ratio_applied else None,
            references=[],
        )
        image = await store.save_image(
            session_id=ctx.deps.session_id,
            assistant_message_id=ctx.run_id,
            prompt=prompt,
            media_type=result.media_type,
            data=result.data,
            reference_photos=[],
        )
    except ToolFailed:
        raise
    except ImageServiceError as exc:
        # Expected provider failures go to the model without being logged; provider text can echo user input.
        raise ToolFailed(str(exc)) from None
    except Exception:
        # In particular, do not log database exceptions: their parameters can contain the prompt or image bytes.
        raise ToolFailed("Image generation failed and no image was stored.") from None

    ctx.deps.generated_image = image
    return {
        "image_id": image.id,
        "references": [],
        "aspect_ratio_applied": ratio_applied,
    }


IMAGE_TOOLS = [_errors_to_model(generate_image)]
