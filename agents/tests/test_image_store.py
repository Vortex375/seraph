import asyncio
from pathlib import Path
from typing import cast
from uuid import uuid4

import pytest
from sqlalchemy import Table, create_engine, delete, select, text
from sqlalchemy.exc import IntegrityError
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker, create_async_engine

from chat.session_service import SessionService
from db import db_url
from db.session import _build_async_db_url
from db.migrations import apply_migrations
from documents.models import Base, ChatSession, GeneratedImage, ReferenceProposal, SourceImage
from images.store import ImageStore

PAYLOAD = b"\x89PNG\r\n\x1a\n\x00binary\xffpayload"
REFERENCE_PHOTOS = [{"provider_id": "photos", "path": "/2026/anna.jpg"}]


async def _seed_session(
    session_factory: async_sessionmaker[AsyncSession], session_id: str, user_id: str = "alice"
) -> None:
    async with session_factory() as db:
        db.add(ChatSession(id=session_id, user_id=user_id, title="Images"))
        await db.commit()


async def _create_proposal(
    store: ImageStore,
    session_id: str = "session-1",
    assistant_message_id: str = "message-1",
    photos: list[dict[str, str]] | None = None,
) -> ReferenceProposal:
    return await store.create_proposal(
        session_id=session_id,
        assistant_message_id=assistant_message_id,
        photos=photos or REFERENCE_PHOTOS,
    )


async def _proposal_status(
    session_factory: async_sessionmaker[AsyncSession], proposal_id: str
) -> str:
    async with session_factory() as db:
        proposal = await db.get(ReferenceProposal, proposal_id)
        assert proposal is not None
        return proposal.status


async def _save_image(
    store: ImageStore,
    session_id: str = "session-1",
    assistant_message_id: str = "message-1",
    data: bytes = PAYLOAD,
    based_on_id: str | None = None,
) -> GeneratedImage:
    return await store.save_image(
        session_id=session_id,
        assistant_message_id=assistant_message_id,
        prompt="A lighthouse in a storm",
        media_type="image/png",
        data=data,
        reference_photos=REFERENCE_PHOTOS,
        based_on_id=based_on_id,
    )


def _can_connect_db() -> bool:
    engine = create_engine(db_url)
    try:
        with engine.connect() as conn:
            conn.execute(text("SELECT 1"))
        return True
    except Exception:
        return False
    finally:
        engine.dispose()


@pytest.mark.asyncio
async def test_image_round_trips_bytes_and_metadata(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory, "session-1")
    store = ImageStore(session_factory)

    saved = await _save_image(store)
    loaded = await store.get_image("alice", "session-1", saved.id)

    assert loaded is not None
    assert loaded.id == saved.id
    assert loaded.session_id == "session-1"
    assert loaded.assistant_message_id == "message-1"
    assert loaded.prompt == "A lighthouse in a storm"
    assert loaded.media_type == "image/png"
    assert loaded.data == PAYLOAD
    assert loaded.reference_photos == REFERENCE_PHOTOS
    assert loaded.based_on_id is None
    assert loaded.created_at is not None


@pytest.mark.asyncio
async def test_second_image_for_the_same_assistant_message_is_rejected(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory, "session-1")
    store = ImageStore(session_factory)
    await _save_image(store)

    with pytest.raises(IntegrityError):
        await _save_image(store, data=b"a second image")

    async with session_factory() as db:
        images = (await db.scalars(select(GeneratedImage))).all()
    assert len(images) == 1


@pytest.mark.asyncio
async def test_get_image_is_scoped_to_the_owner_and_session(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory, "session-1", "alice")
    await _seed_session(session_factory, "session-2", "alice")
    await _seed_session(session_factory, "session-3", "bob")
    store = ImageStore(session_factory)
    saved = await _save_image(store)

    assert await store.get_image("bob", "session-1", saved.id) is None
    assert await store.get_image("alice", "session-2", saved.id) is None
    assert await store.get_image("bob", "session-3", saved.id) is None
    assert await store.get_image("alice", "missing", saved.id) is None
    owned = await store.get_image("alice", "session-1", saved.id)
    assert owned is not None and owned.data == PAYLOAD


@pytest.mark.asyncio
async def test_images_by_message_groups_metadata_without_loading_bytes(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory, "session-1")
    store = ImageStore(session_factory)
    first = await _save_image(store, assistant_message_id="message-1")
    second = await _save_image(store, assistant_message_id="message-2", data=b"second", based_on_id=first.id)

    grouped = await store.images_by_message("session-1")

    assert set(grouped) == {"message-1", "message-2"}
    assert [image.id for image in grouped["message-1"]] == [first.id]
    assert [image.id for image in grouped["message-2"]] == [second.id]
    assert grouped["message-2"][0].based_on_id == first.id
    assert all("data" not in vars(image) for images in grouped.values() for image in images)


@pytest.mark.asyncio
async def test_delete_session_explicitly_removes_only_its_images(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory, "session-1", "alice")
    await _seed_session(session_factory, "session-2", "alice")
    store = ImageStore(session_factory)
    await _save_image(store, session_id="session-1", assistant_message_id="message-1")
    await _save_image(store, session_id="session-1", assistant_message_id="message-2")
    other = await _save_image(store, session_id="session-2", assistant_message_id="message-3")

    async with session_factory() as db:
        assert await SessionService(db).delete_session("alice", "session-1") is True

    async with session_factory() as db:
        remaining = (await db.scalars(select(GeneratedImage).where(GeneratedImage.session_id == "session-1"))).all()
        other_row = await db.get(GeneratedImage, other.id)
    assert remaining == []
    assert other_row is not None
    assert await store.images_by_message("session-1") == {}
    other_loaded = await store.get_image("alice", "session-2", other.id)
    assert other_loaded is not None and other_loaded.data == PAYLOAD


@pytest.mark.asyncio
async def test_a_source_chat_is_readable_by_its_owner_only_and_deleted_with_the_chat(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory, "session-1", "alice")
    store = ImageStore(session_factory)

    chat_session, (source,) = await store.create_source_chat("alice", [("image/jpeg", PAYLOAD)])

    assert (chat_session.user_id, chat_session.title, source.session_id) == ("alice", "New chat", chat_session.id)
    loaded = await store.get_source_image("alice", chat_session.id, source.id)
    assert loaded is not None and (loaded.media_type, loaded.data) == ("image/jpeg", PAYLOAD)
    assert await store.get_source_image("bob", chat_session.id, source.id) is None
    assert await store.get_source_image("alice", "session-1", source.id) is None
    assert await store.get_image("alice", chat_session.id, source.id) is None, "not a Generated Image"

    async with session_factory() as db:
        assert await SessionService(db).delete_session("alice", chat_session.id) is True
    async with session_factory() as db:
        assert (await db.scalars(select(SourceImage))).all() == []


@pytest.mark.asyncio
async def test_a_failed_source_insert_leaves_no_chat(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    with pytest.raises(IntegrityError):
        await ImageStore(session_factory).create_source_chat(
            "alice", [("image/jpeg", PAYLOAD), ("image/jpeg", cast(bytes, None))]
        )

    async with session_factory() as db:
        assert (await db.scalars(select(ChatSession))).all() == []
        assert (await db.scalars(select(SourceImage))).all() == []


@pytest.mark.asyncio
async def test_postgres_creates_a_source_chat_and_cascades_its_deletion() -> None:
    if not _can_connect_db():
        pytest.skip("Postgres not available for source image test")

    async_engine = create_async_engine(_build_async_db_url(db_url))
    session_factory = async_sessionmaker(async_engine, expire_on_commit=False)
    session_id = ""
    try:
        async with async_engine.begin() as conn:
            await conn.run_sync(cast(Table, ChatSession.__table__).create, checkfirst=True)
            await conn.run_sync(cast(Table, SourceImage.__table__).drop, checkfirst=True)
            await conn.run_sync(cast(Table, SourceImage.__table__).create)

        chat_session, (source,) = await ImageStore(session_factory).create_source_chat(
            "source-owner", [("image/png", b"png")]
        )
        session_id = chat_session.id
        async with session_factory() as db:
            await db.execute(delete(ChatSession).where(ChatSession.id == session_id))
            await db.commit()
        async with session_factory() as db:
            assert await db.get(SourceImage, source.id) is None
    finally:
        async with session_factory() as db:
            await db.execute(delete(ChatSession).where(ChatSession.id == session_id))
            await db.commit()
        await async_engine.dispose()


@pytest.mark.asyncio
async def test_delete_session_leaves_a_saved_space_copy(
    session_factory: async_sessionmaker[AsyncSession], tmp_path: Path
) -> None:
    """US4-AS3: chat storage and the user's saved Space copy have independent lifetimes."""
    await _seed_session(session_factory, "session-1", "alice")
    store = ImageStore(session_factory)
    saved = await _save_image(store)
    saved_copy = tmp_path / "space-a" / "Photos" / "generated.png"
    saved_copy.parent.mkdir(parents=True)
    saved_copy.write_bytes(PAYLOAD)

    async with session_factory() as db:
        assert await SessionService(db).delete_session("alice", "session-1") is True

    assert await store.get_image("alice", "session-1", saved.id) is None
    assert saved_copy.read_bytes() == PAYLOAD


@pytest.mark.asyncio
async def test_postgres_cascades_session_delete_and_rejects_orphaned_images() -> None:
    if not _can_connect_db():
        pytest.skip("Postgres not available for generated image cascade test")

    session_id = str(uuid4())
    async_engine = create_async_engine(_build_async_db_url(db_url))
    session_factory = async_sessionmaker(async_engine, expire_on_commit=False)
    try:
        async with async_engine.begin() as conn:
            # Add only missing tables needed by this test. Never drop or recreate dev-database tables.
            chat_sessions_table = cast(Table, ChatSession.__table__)
            generated_images_table = cast(Table, GeneratedImage.__table__)
            await conn.run_sync(chat_sessions_table.create, checkfirst=True)
            await conn.run_sync(generated_images_table.create, checkfirst=True)

        await _seed_session(session_factory, session_id, "image-store-owner")
        store = ImageStore(session_factory)
        saved = await store.save_image(
            session_id=session_id,
            assistant_message_id=f"message-{uuid4()}",
            prompt="cascade test",
            media_type="image/webp",
            data=b"webp bytes",
            reference_photos=[],
        )

        async with session_factory() as db:
            chat_session = await db.get(ChatSession, session_id)
            assert chat_session is not None
            await db.delete(chat_session)
            await db.commit()

        async with session_factory() as db:
            assert await db.get(GeneratedImage, saved.id) is None

        with pytest.raises(IntegrityError):
            await store.save_image(
                session_id=session_id,
                assistant_message_id=f"orphan-{uuid4()}",
                prompt="must not be stored",
                media_type="image/png",
                data=b"orphan",
                reference_photos=[],
            )
    finally:
        async with session_factory() as db:
            await db.execute(delete(GeneratedImage).where(GeneratedImage.session_id == session_id))
            await db.execute(delete(ChatSession).where(ChatSession.id == session_id))
            await db.commit()
        await async_engine.dispose()


@pytest.mark.asyncio
async def test_a_newer_proposal_declines_only_older_open_rows_in_its_session(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory, "session-1", "alice")
    await _seed_session(session_factory, "session-2", "alice")
    store = ImageStore(session_factory)
    first = await _create_proposal(store, assistant_message_id="message-1")
    other_session = await _create_proposal(store, session_id="session-2", assistant_message_id="other-message")

    second = await _create_proposal(store, assistant_message_id="message-2")

    async with session_factory() as db:
        first_row = await db.get(ReferenceProposal, first.id)
        second_row = await db.get(ReferenceProposal, second.id)
        other_row = await db.get(ReferenceProposal, other_session.id)
    assert first_row is not None and first_row.status == "declined"
    assert second_row is not None and second_row.status == "open"
    assert other_row is not None and other_row.status == "open", "another chat must not decline this proposal"

    third = await _create_proposal(store, assistant_message_id="message-3")
    assert await _proposal_status(session_factory, first.id) == "declined"
    assert await _proposal_status(session_factory, second.id) == "declined"
    assert await _proposal_status(session_factory, third.id) == "open"
    assert await _proposal_status(session_factory, other_session.id) == "open"


@pytest.mark.asyncio
async def test_duplicate_assistant_message_id_rolls_back_the_whole_create(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory, "session-1", "alice")
    store = ImageStore(session_factory)
    original = await _create_proposal(store, assistant_message_id="message-1")

    with pytest.raises(IntegrityError):
        await _create_proposal(
            store,
            assistant_message_id="message-1",
            photos=[{"provider_id": "photos", "path": "/2026/ben.jpg"}],
        )

    assert await _proposal_status(session_factory, original.id) == "open"
    async with session_factory() as db:
        rows = (await db.scalars(select(ReferenceProposal))).all()
    assert len(rows) == 1
    assert rows[0].id == original.id
    assert rows[0].photos == REFERENCE_PHOTOS


@pytest.mark.asyncio
async def test_confirmed_and_declined_proposals_are_final_and_confirmed_load_is_owner_scoped(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory, "session-1", "alice")
    await _seed_session(session_factory, "session-2", "alice")
    store = ImageStore(session_factory)
    confirmed = await _create_proposal(store, assistant_message_id="message-1")

    loaded = await store.confirm_proposal("alice", "session-1", confirmed.id)
    assert loaded is not None and loaded.status == "confirmed"
    assert await store.confirm_proposal("alice", "session-1", confirmed.id) is None
    assert await store.confirm_proposal("bob", "session-1", confirmed.id) is None
    assert await store.confirm_proposal("alice", "session-2", confirmed.id) is None
    assert await store.load_confirmed_proposal("alice", "session-1", confirmed.id) is not None
    assert await store.load_confirmed_proposal("bob", "session-1", confirmed.id) is None
    assert await store.load_confirmed_proposal("alice", "session-2", confirmed.id) is None

    await _create_proposal(store, assistant_message_id="message-2")
    assert await _proposal_status(session_factory, confirmed.id) == "confirmed"

    declined = await _create_proposal(store, assistant_message_id="message-3")
    await _create_proposal(store, assistant_message_id="message-4")
    assert await store.confirm_proposal("alice", "session-1", declined.id) is None
    assert await store.load_confirmed_proposal("alice", "session-1", declined.id) is None
    assert await _proposal_status(session_factory, declined.id) == "declined"


@pytest.mark.asyncio
async def test_simultaneous_confirmations_have_exactly_one_winner(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory, "session-1", "alice")
    store = ImageStore(session_factory)
    proposal = await _create_proposal(store)

    results = await asyncio.gather(
        store.confirm_proposal("alice", "session-1", proposal.id),
        store.confirm_proposal("alice", "session-1", proposal.id),
    )

    assert sum(result is not None for result in results) == 1
    assert sum(result is None for result in results) == 1
    async with session_factory() as db:
        row = await db.get(ReferenceProposal, proposal.id)
        assert row is not None and row.status == "confirmed"


@pytest.mark.asyncio
async def test_proposals_are_grouped_by_message_and_deleted_with_their_chat(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    await _seed_session(session_factory, "session-1", "alice")
    await _seed_session(session_factory, "session-2", "alice")
    store = ImageStore(session_factory)
    first = await _create_proposal(store, assistant_message_id="message-1")
    second = await _create_proposal(store, session_id="session-2", assistant_message_id="message-2")

    grouped = await store.proposals_by_message("session-1")
    assert set(grouped) == {"message-1"}
    assert grouped["message-1"].id == first.id
    assert grouped["message-1"].photos == REFERENCE_PHOTOS

    async with session_factory() as db:
        assert await SessionService(db).delete_session("alice", "session-1") is True
    async with session_factory() as db:
        assert await db.get(ReferenceProposal, first.id) is None
        assert await db.get(ReferenceProposal, second.id) is not None
    assert await store.proposals_by_message("session-1") == {}
    assert await store.load_confirmed_proposal("alice", "session-1", first.id) is None


@pytest.mark.asyncio
async def test_postgres_cascades_session_delete_and_rejects_orphaned_proposals() -> None:
    if not _can_connect_db():
        pytest.skip("Postgres not available for reference proposal cascade test")

    session_id = str(uuid4())
    async_engine = create_async_engine(_build_async_db_url(db_url))
    session_factory = async_sessionmaker(async_engine, expire_on_commit=False)
    try:
        async with async_engine.begin() as conn:
            # Add only missing tables needed by this test. Never drop or recreate dev-database tables.
            await conn.run_sync(cast(Table, ChatSession.__table__).create, checkfirst=True)
            await conn.run_sync(cast(Table, ReferenceProposal.__table__).create, checkfirst=True)

        await _seed_session(session_factory, session_id, "proposal-store-owner")
        store = ImageStore(session_factory)
        proposal = await _create_proposal(store, session_id=session_id, assistant_message_id=f"message-{uuid4()}")

        async with session_factory() as db:
            chat_session = await db.get(ChatSession, session_id)
            assert chat_session is not None
            await db.delete(chat_session)
            await db.commit()
        async with session_factory() as db:
            assert await db.get(ReferenceProposal, proposal.id) is None

        with pytest.raises(IntegrityError):
            await _create_proposal(store, session_id=session_id, assistant_message_id=f"orphan-{uuid4()}")
    finally:
        async with session_factory() as db:
            await db.execute(delete(ReferenceProposal).where(ReferenceProposal.session_id == session_id))
            await db.execute(delete(ChatSession).where(ChatSession.id == session_id))
            await db.commit()
        await async_engine.dispose()


@pytest.mark.asyncio
async def test_postgres_simultaneous_confirmations_are_atomic() -> None:
    if not _can_connect_db():
        pytest.skip("Postgres not available for concurrent reference proposal confirmation test")

    session_id = str(uuid4())
    async_engine = create_async_engine(_build_async_db_url(db_url))
    session_factory = async_sessionmaker(async_engine, expire_on_commit=False)
    try:
        async with async_engine.begin() as conn:
            await conn.run_sync(cast(Table, ChatSession.__table__).create, checkfirst=True)
            await conn.run_sync(cast(Table, ReferenceProposal.__table__).create, checkfirst=True)
        await _seed_session(session_factory, session_id, "concurrent-proposal-owner")
        store = ImageStore(session_factory)
        proposal = await _create_proposal(store, session_id=session_id, assistant_message_id=f"message-{uuid4()}")

        results = await asyncio.gather(
            store.confirm_proposal("concurrent-proposal-owner", session_id, proposal.id),
            store.confirm_proposal("concurrent-proposal-owner", session_id, proposal.id),
        )

        assert sum(result is not None for result in results) == 1
        assert sum(result is None for result in results) == 1
        assert await _proposal_status(session_factory, proposal.id) == "confirmed"
    finally:
        async with session_factory() as db:
            await db.execute(delete(ReferenceProposal).where(ReferenceProposal.session_id == session_id))
            await db.execute(delete(ChatSession).where(ChatSession.id == session_id))
            await db.commit()
        await async_engine.dispose()


@pytest.mark.asyncio
async def test_postgres_concurrent_creation_leaves_one_open_and_one_declined() -> None:
    if not _can_connect_db():
        pytest.skip("Postgres not available for concurrent reference proposal creation test")

    session_ids = [str(uuid4()) for _ in range(12)]
    async_engine = create_async_engine(_build_async_db_url(db_url))
    session_factory = async_sessionmaker(async_engine, expire_on_commit=False)
    try:
        async with async_engine.begin() as conn:
            await conn.run_sync(cast(Table, ChatSession.__table__).create, checkfirst=True)
            await conn.run_sync(cast(Table, ReferenceProposal.__table__).create, checkfirst=True)
        for session_id in session_ids:
            await _seed_session(session_factory, session_id, "concurrent-create-owner")
        store = ImageStore(session_factory)
        invalid_pairs: list[tuple[str, list[str]]] = []

        for session_id in session_ids:
            await asyncio.gather(
                store.create_proposal(
                    session_id=session_id,
                    assistant_message_id=f"{session_id}-a",
                    photos=REFERENCE_PHOTOS,
                ),
                store.create_proposal(
                    session_id=session_id,
                    assistant_message_id=f"{session_id}-b",
                    photos=REFERENCE_PHOTOS,
                ),
            )
            async with session_factory() as db:
                statuses = (
                    await db.scalars(select(ReferenceProposal.status).where(ReferenceProposal.session_id == session_id))
                ).all()
            if sorted(statuses) != ["declined", "open"]:
                invalid_pairs.append((session_id, list(statuses)))

        assert invalid_pairs == [], "each concurrent pair must have one open winner and one declined loser"
    finally:
        async with session_factory() as db:
            await db.execute(delete(ReferenceProposal).where(ReferenceProposal.session_id.in_(session_ids)))
            await db.execute(delete(ChatSession).where(ChatSession.id.in_(session_ids)))
            await db.commit()
        await async_engine.dispose()


@pytest.mark.asyncio
async def test_postgres_upgrades_a_single_source_image_table_to_numbered_pictures() -> None:
    """Spec 011 T001: the 010 table keeps its row as picture 1 and takes a second one; running twice is harmless."""
    if not _can_connect_db():
        pytest.skip("Postgres not available for the source image migration test")

    engine = create_async_engine(_build_async_db_url(db_url))
    insert = "INSERT INTO source_images (id, session_id, {}media_type, data, created_at) VALUES ({}, 'x', now())"
    try:
        async with engine.begin() as conn:
            await conn.run_sync(Base.metadata.drop_all)
            await conn.run_sync(Base.metadata.create_all)
            await conn.execute(text("DROP TABLE source_images"))
            await conn.execute(text(
                "CREATE TABLE source_images (id VARCHAR(36) PRIMARY KEY, session_id VARCHAR(36) NOT NULL UNIQUE "
                "REFERENCES chat_sessions(id) ON DELETE CASCADE, media_type VARCHAR(64) NOT NULL, "
                "data BYTEA NOT NULL, created_at TIMESTAMPTZ NOT NULL)"
            ))
            await conn.execute(text(
                "INSERT INTO chat_sessions (id, user_id, title, agent_state, created_at, updated_at, last_message_at) "
                "VALUES ('chat', 'alice', 't', '{}', now(), now(), now())"
            ))
            await conn.execute(text(insert.format("", "'one', 'chat', 'image/png'")))
        for _ in range(2):
            async with engine.begin() as conn:
                await apply_migrations(conn)
        async with engine.begin() as conn:
            await conn.execute(text(insert.format("position, ", "'two', 'chat', 2, 'image/png'")))
            rows = await conn.execute(text("SELECT id, position FROM source_images ORDER BY position"))
            assert [tuple(row) for row in rows] == [("one", 1), ("two", 2)]
    finally:
        async with engine.begin() as conn:
            await conn.run_sync(Base.metadata.drop_all)
        await engine.dispose()


@pytest.mark.asyncio
async def test_source_images_keep_the_picked_order_and_go_with_their_chat(
    session_factory: async_sessionmaker[AsyncSession],
) -> None:
    chat_session, sources = await ImageStore(session_factory).create_source_chat(
        "alice", [("image/png", b"cat"), ("image/png", b"lake"), ("image/png", b"dog")]
    )
    assert [source.position for source in sources] == [1, 2, 3]
    async with session_factory() as db:
        assert await SessionService(db).delete_session("alice", chat_session.id) is True
    async with session_factory() as db:
        assert (await db.scalars(select(SourceImage))).all() == []
