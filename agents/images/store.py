from sqlalchemy import select
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker
from sqlalchemy.orm import defer, undefer

from documents.models import ChatSession, GeneratedImage


class ImageStore:
    """Generated Image persistence; every operation uses its own DB session and transaction."""

    def __init__(self, session_factory: async_sessionmaker[AsyncSession]) -> None:
        self._session_factory = session_factory

    async def save_image(
        self,
        *,
        session_id: str,
        assistant_message_id: str,
        prompt: str,
        media_type: str,
        data: bytes,
        reference_photos: list[dict[str, str]] | None = None,
        based_on_id: str | None = None,
    ) -> GeneratedImage:
        async with self._session_factory() as db:
            image = GeneratedImage(
                session_id=session_id,
                assistant_message_id=assistant_message_id,
                prompt=prompt,
                media_type=media_type,
                data=data,
                reference_photos=reference_photos or [],
                based_on_id=based_on_id,
            )
            db.add(image)
            try:
                await db.commit()
            except Exception:
                await db.rollback()
                raise
            return image

    async def get_image(self, user_id: str, session_id: str, image_id: str) -> GeneratedImage | None:
        async with self._session_factory() as db:
            result = await db.execute(
                select(GeneratedImage)
                .join(ChatSession, ChatSession.id == GeneratedImage.session_id)
                .where(
                    GeneratedImage.id == image_id,
                    GeneratedImage.session_id == session_id,
                    ChatSession.user_id == user_id,
                )
                .options(undefer(GeneratedImage.data))
            )
            return result.scalar_one_or_none()

    async def images_by_message(self, session_id: str) -> dict[str, list[GeneratedImage]]:
        async with self._session_factory() as db:
            result = await db.execute(
                select(GeneratedImage)
                .where(GeneratedImage.session_id == session_id)
                .options(defer(GeneratedImage.data))
                .order_by(GeneratedImage.created_at, GeneratedImage.id)
            )
            grouped: dict[str, list[GeneratedImage]] = {}
            for image in result.scalars():
                grouped.setdefault(image.assistant_message_id, []).append(image)
            return grouped
