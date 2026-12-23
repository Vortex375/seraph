"""Simple additive database migrations for the agents service.

These migrations run after ``Base.metadata.create_all`` on startup. They are
intentionally minimal and only cover additive schema changes that
``create_all`` cannot apply to existing tables (e.g. adding a missing
column). Future, more complex schema changes may require a full migration
framework such as Alembic.
"""

from __future__ import annotations

import logging

from sqlalchemy import text
from sqlalchemy.ext.asyncio import AsyncConnection

logger = logging.getLogger(__name__)

_MIGRATIONS: list[tuple[str, str]] = [
    (
        "0001_add_chat_session_agent_state",
        """
        ALTER TABLE chat_sessions
        ADD COLUMN IF NOT EXISTS agent_state JSON DEFAULT '{}'::json;
        """,
    ),
    (
        "0002_add_chat_session_system_prompt",
        """
        ALTER TABLE chat_sessions
        ADD COLUMN IF NOT EXISTS system_prompt TEXT;
        """,
    ),
    (
        # Agent Link columns and the widened per-message unique constraint (data-model.md "Agent").
        # Strictly additive: existing rows keep NULLs and read back as file links (FR-011). The old
        # constraint cannot survive because music links share the empty provider_id and path.
        "0003_add_chat_turn_source_link_columns",
        """
        ALTER TABLE chat_turn_sources ADD COLUMN IF NOT EXISTS kind VARCHAR(16);
        ALTER TABLE chat_turn_sources ADD COLUMN IF NOT EXISTS target_id VARCHAR(255);
        ALTER TABLE chat_turn_sources ADD COLUMN IF NOT EXISTS context_id VARCHAR(255);
        ALTER TABLE chat_turn_sources ADD COLUMN IF NOT EXISTS label TEXT;
        ALTER TABLE chat_turn_sources ADD COLUMN IF NOT EXISTS ref VARCHAR(16);
        ALTER TABLE chat_turn_sources DROP CONSTRAINT IF EXISTS uq_chat_turn_sources_message_provider_path;
        DO $$
        BEGIN
            IF NOT EXISTS (
                SELECT 1 FROM pg_constraint
                WHERE conrelid = 'chat_turn_sources'::regclass
                  AND conname = 'uq_chat_turn_sources_message_link'
            ) THEN
                ALTER TABLE chat_turn_sources
                ADD CONSTRAINT uq_chat_turn_sources_message_link
                UNIQUE (session_id, assistant_message_id, kind, provider_id, path, target_id);
            END IF;
        END
        $$;
        """,
    ),
    (
        # 0003's constraint treats NULLs as distinct, and file/folder links store target_id NULL, so it never
        # rejected a duplicate file link. Recreate it NULLS NOT DISTINCT (Postgres 15+) where it is not yet.
        "0004_chat_turn_source_link_nulls_not_distinct",
        """
        DO $$
        BEGIN
            IF EXISTS (
                SELECT 1 FROM pg_index i JOIN pg_constraint c ON c.conindid = i.indexrelid
                WHERE c.conrelid = 'chat_turn_sources'::regclass
                  AND c.conname = 'uq_chat_turn_sources_message_link'
                  AND NOT i.indnullsnotdistinct
            ) THEN
                ALTER TABLE chat_turn_sources DROP CONSTRAINT uq_chat_turn_sources_message_link;
                ALTER TABLE chat_turn_sources
                ADD CONSTRAINT uq_chat_turn_sources_message_link
                UNIQUE NULLS NOT DISTINCT (session_id, assistant_message_id, kind, provider_id, path, target_id);
            END IF;
        END
        $$;
        """,
    ),
    (
        # A chat may have several Source Images (spec 011): number them; existing rows become picture 1.
        "0005_source_images_position",
        """
        ALTER TABLE source_images ADD COLUMN IF NOT EXISTS position INTEGER NOT NULL DEFAULT 1;
        ALTER TABLE source_images DROP CONSTRAINT IF EXISTS source_images_session_id_key;
        DO $$
        BEGIN
            IF NOT EXISTS (
                SELECT 1 FROM pg_constraint
                WHERE conrelid = 'source_images'::regclass
                  AND conname = 'uq_source_images_session_position'
            ) THEN
                ALTER TABLE source_images
                ADD CONSTRAINT uq_source_images_session_position UNIQUE (session_id, position);
            END IF;
        END
        $$;
        """,
    ),
]


async def apply_migrations(conn: AsyncConnection) -> None:
    """Apply all additive migrations idempotently."""
    for name, sql in _MIGRATIONS:
        await conn.run_sync(lambda sync_conn: sync_conn.execute(text(sql)))
        logger.info("Applied migration: %s", name)
