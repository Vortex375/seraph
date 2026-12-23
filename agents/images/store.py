from collections.abc import Sequence

from sqlalchemy import select, update
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker
from sqlalchemy.orm import defer, undefer

from documents.models import ChatSession, GeneratedImage, ReferenceProposal, SourceImage


class ImageStore:
    """Source Image, Generated Image and Reference Proposal persistence; each operation uses its own DB transaction."""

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

    async def create_source_chat(
        self, user_id: str, images: Sequence[tuple[str, bytes]]
    ) -> tuple[ChatSession, list[SourceImage]]:
        """A new chat and its Source Images, as ``(media_type, data)`` in picture order; all or nothing."""
        async with self._session_factory() as db:
            # A placeholder title, so the chat is named after its first turn.
            chat_session = ChatSession(user_id=user_id, title="New chat")
            db.add(chat_session)
            await db.flush()
            sources = [
                SourceImage(session_id=chat_session.id, position=position, media_type=media_type, data=data)
                for position, (media_type, data) in enumerate(images, start=1)
            ]
            db.add_all(sources)
            await db.commit()
            return chat_session, sources

    async def get_source_image(self, user_id: str, session_id: str, image_id: str) -> SourceImage | None:
        async with self._session_factory() as db:
            result = await db.execute(
                select(SourceImage)
                .join(ChatSession, ChatSession.id == SourceImage.session_id)
                .where(
                    SourceImage.id == image_id,
                    SourceImage.session_id == session_id,
                    ChatSession.user_id == user_id,
                )
                .options(undefer(SourceImage.data))
            )
            return result.scalar_one_or_none()

    async def create_proposal(
        self,
        *,
        session_id: str,
        assistant_message_id: str,
        photos: list[dict[str, str]],
    ) -> ReferenceProposal:
        """Store a new open proposal and decline only older open proposals in the same chat.

        The parent chat row is locked first, serializing creators within one chat so the next
        transaction's update sees the preceding committed proposal. The update and insert share that
        transaction. A failed insert rolls back the declines, and final states are never made open again.
        """
        async with self._session_factory() as db:
            try:
                # A missing parent locks no row, preserving the subsequent FK failure. SQLite compiles
                # this as a plain SELECT, while Postgres takes the parent row lock.
                await db.execute(select(ChatSession.id).where(ChatSession.id == session_id).with_for_update())
                await db.execute(
                    update(ReferenceProposal)
                    .where(
                        ReferenceProposal.session_id == session_id,
                        ReferenceProposal.status == "open",
                    )
                    .values(status="declined")
                )
                proposal = ReferenceProposal(
                    session_id=session_id,
                    assistant_message_id=assistant_message_id,
                    photos=photos,
                    status="open",
                )
                db.add(proposal)
                await db.commit()
            except Exception:
                await db.rollback()
                raise
            return proposal

    async def confirm_proposal(self, user_id: str, session_id: str, proposal_id: str) -> ReferenceProposal | None:
        """Confirm an open proposal owned by ``user_id`` in ``session_id`` with one conditional update.

        The owner, session and state predicates are part of the UPDATE itself. Thus duplicate,
        cross-session, cross-user and concurrent confirmations all affect zero rows and return None;
        there is no read-before-write race that could let two callers confirm the same proposal.
        """
        async with self._session_factory() as db:
            try:
                result = await db.execute(
                    update(ReferenceProposal)
                    .where(
                        ReferenceProposal.id == proposal_id,
                        ReferenceProposal.session_id == session_id,
                        ReferenceProposal.status == "open",
                        select(ChatSession.id)
                        .where(ChatSession.id == session_id, ChatSession.user_id == user_id)
                        .exists(),
                    )
                    .values(status="confirmed")
                    .returning(ReferenceProposal)
                )
                proposal = result.scalar_one_or_none()
                await db.commit()
            except Exception:
                await db.rollback()
                raise
            return proposal

    async def load_confirmed_proposal(
        self, user_id: str, session_id: str, proposal_id: str
    ) -> ReferenceProposal | None:
        """Load exact Reference Photo coordinates only for the owner's confirmed proposal."""
        async with self._session_factory() as db:
            result = await db.execute(
                select(ReferenceProposal)
                .join(ChatSession, ChatSession.id == ReferenceProposal.session_id)
                .where(
                    ReferenceProposal.id == proposal_id,
                    ReferenceProposal.session_id == session_id,
                    ReferenceProposal.status == "confirmed",
                    ChatSession.user_id == user_id,
                )
            )
            return result.scalar_one_or_none()

    async def proposals_by_message(self, session_id: str) -> dict[str, ReferenceProposal]:
        """Return the one proposal belonging to each assistant message in a chat."""
        async with self._session_factory() as db:
            result = await db.execute(
                select(ReferenceProposal)
                .where(ReferenceProposal.session_id == session_id)
                .order_by(ReferenceProposal.created_at, ReferenceProposal.id)
            )
            return {proposal.assistant_message_id: proposal for proposal in result.scalars()}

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
