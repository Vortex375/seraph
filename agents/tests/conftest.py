"""Shared fixtures. The prelude below runs before anything imports ``db``, whose ``db_url`` is fixed at import."""

import os

import psycopg
from psycopg import sql
from psycopg.conninfo import make_conninfo

# Several tests drop and recreate every table. Point them at their own database next to the configured one, so a
# test run can never wipe the dev stack's chats (the dev agents-db answers on the same localhost:5432).
_configured_database = os.environ.get("DB_DATABASE", "ai")
TEST_DATABASE = _configured_database if _configured_database.endswith("_test") else f"{_configured_database}_test"
os.environ["DB_DATABASE"] = TEST_DATABASE


def _ensure_test_database() -> None:
    """Create the test database (with pgvector) if Postgres is up; tests that need it skip themselves otherwise."""
    conninfo = make_conninfo(
        host=os.environ.get("DB_HOST", "localhost"),
        port=os.environ.get("DB_PORT", "5432"),
        user=os.environ.get("DB_USER", "ai"),
        password=os.environ.get("DB_PASS", "ai"),
        connect_timeout="2",
    )
    try:
        with psycopg.connect(make_conninfo(conninfo, dbname="postgres"), autocommit=True) as admin:
            exists = admin.execute("SELECT 1 FROM pg_database WHERE datname = %s", (TEST_DATABASE,)).fetchone()
            if not exists:
                admin.execute(sql.SQL("CREATE DATABASE {}").format(sql.Identifier(TEST_DATABASE)))
        with psycopg.connect(make_conninfo(conninfo, dbname=TEST_DATABASE), autocommit=True) as conn:
            conn.execute("CREATE EXTENSION IF NOT EXISTS vector")
    except psycopg.OperationalError:
        pass


_ensure_test_database()

from collections.abc import AsyncIterator, Callable, Iterator
from pathlib import Path
from typing import Any

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from pydantic_ai.models.function import FunctionModel
from sqlalchemy import create_engine
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker, create_async_engine
from sqlalchemy.pool import NullPool

from api.chat import get_agent_factory
from api.documents import get_spaces_client
from app.main import create_app
from app.settings import Settings
from chat.agent_factory import AgentFactory
from db.session import get_db_session, get_session_factory
from documents.models import Base
from tests.support import StubRetrieval, StubSpaces


@pytest.fixture
def session_factory(tmp_path: Path) -> Iterator[async_sessionmaker[AsyncSession]]:
    """A file-backed SQLite database; NullPool keeps it usable from both pytest's and TestClient's event loops."""
    path = tmp_path / "agents.db"
    sync_engine = create_engine(f"sqlite:///{path}")
    Base.metadata.create_all(sync_engine)
    sync_engine.dispose()
    yield async_sessionmaker(
        create_async_engine(f"sqlite+aiosqlite:///{path}", poolclass=NullPool), expire_on_commit=False
    )


@pytest.fixture
def make_factory() -> Callable[..., AgentFactory]:
    def make(
        stream_function: Any, spaces: StubSpaces | None = None, retrieval: Any = None, title_function: Any = None
    ) -> AgentFactory:
        """``stream_function`` scripts the chat agent; ``title_function`` the non-streamed title request."""
        return AgentFactory(
            model=FunctionModel(function=title_function, stream_function=stream_function),
            retrieval_service=retrieval or StubRetrieval(),
            spaces_client=spaces or StubSpaces(),
        )

    return make


@pytest.fixture
def app(session_factory: async_sessionmaker[AsyncSession], make_factory: Callable[..., AgentFactory]) -> FastAPI:
    """The real app with its DB, agent and spaces dependencies pointed at test doubles.

    The agent replies "ok"; assign ``app.state.factory`` to script a different model.
    """

    async def reply_ok(messages: Any, info: Any) -> AsyncIterator[str]:
        yield "ok"

    app = create_app(Settings())
    app.state.factory = make_factory(reply_ok)

    async def db_session() -> AsyncIterator[AsyncSession]:
        async with session_factory() as session:
            yield session

    app.dependency_overrides[get_db_session] = db_session
    app.dependency_overrides[get_session_factory] = lambda: session_factory
    app.dependency_overrides[get_agent_factory] = lambda: app.state.factory
    app.dependency_overrides[get_spaces_client] = lambda: StubSpaces()
    return app


@pytest.fixture
def client(app: FastAPI) -> Iterator[TestClient]:
    # No `with`: the lifespan (Postgres schema, NATS, ingestion) does not run.
    client = TestClient(app, headers={"X-Seraph-User": "alice"})
    yield client
    client.close()
