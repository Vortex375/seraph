"""Space-coordinate file access tests (US1).

The agent works in Space coordinates (data-model.md `Space location`): a tool path names a
``spaceProviderId`` and a space-relative path; the service resolves the Space over
``seraph.spaces.resolve`` to the real provider and path (the R1 mount bug is a Space whose
``spaceProviderId`` differs from its ``providerId`` with a non-root path) and joins them the
same way ``api-gateway/webdav/delegating_fs.go`` does.
"""

import sys
from pathlib import Path

import pytest

sys.path.append(str(Path(__file__).resolve().parents[1]))

from chat.file_access import AgentFileAccessService  # noqa: E402
from chat.search_client import SearchFileHit  # noqa: E402
from spaces.client import NoSpaceAccess, ResolvedSpace  # noqa: E402
from tests.support import (  # noqa: E402
    StubFile,
    StubFileProvider,
    StubSearchClient,
    StubSpaces,
    make_file_info,
)


def make_service(spaces: StubSpaces, **kwargs):
    kwargs.setdefault("file_provider_factory", lambda provider_id: None)
    kwargs.setdefault("search_client", None)
    return AgentFileAccessService(spaces_client=spaces, **kwargs)


RESOLVED_MOUNT = ResolvedSpace(provider_id="real-provider", path="/wallpaper", read_only=False)
MOUNT_SPACES = {"test": RESOLVED_MOUNT}


@pytest.mark.asyncio
async def test_resolve_maps_space_coordinates_to_provider_coordinates() -> None:
    """The R1 bug: spaceProviderId 'test' is backed by provider 'real-provider' at a non-root path."""
    spaces = StubSpaces(spaces=MOUNT_SPACES)
    provider = StubFileProvider(paths={"/wallpaper/round_moons.jpg": make_file_info("round_moons.jpg", 12, 1, False)})

    service = make_service(spaces, file_provider_factory=lambda pid: provider)

    result = await service.file_info(user_id="alice", space="test", path="/round_moons.jpg")

    assert provider.stat_calls == ["/wallpaper/round_moons.jpg"]
    assert result["space"] == "test"
    assert result["path"] == "/round_moons.jpg"
    assert result["is_dir"] is False
    assert result["size"] == 12


@pytest.mark.asyncio
async def test_resolve_joins_space_root_and_mount_path() -> None:
    spaces = StubSpaces(spaces={"docs": ResolvedSpace(provider_id="p1", path="/", read_only=False)})
    provider = StubFileProvider(
        paths={"/spec.md": make_file_info("spec.md", 4, 2, False)},
        files={"/spec.md": StubFile(b"hello\n")},
    )

    service = make_service(spaces, file_provider_factory=lambda pid: provider)

    result = await service.read_file(user_id="alice", space="docs", path="/spec.md")

    assert provider.stat_calls == ["/spec.md"]
    assert result["text"] == "hello"


@pytest.mark.asyncio
async def test_relative_path_is_normalized_before_resolve_join() -> None:
    spaces = StubSpaces(spaces=MOUNT_SPACES)
    provider = StubFileProvider(paths={"/wallpaper/a.txt": make_file_info("a.txt", 1, 1, False)})

    service = make_service(spaces, file_provider_factory=lambda pid: provider)

    result = await service.file_info(user_id="alice", space="test", path="a.txt")

    assert result["path"] == "/a.txt"
    assert provider.stat_calls == ["/wallpaper/a.txt"]


@pytest.mark.asyncio
async def test_dotdot_escaping_the_space_is_rejected() -> None:
    spaces = StubSpaces(spaces=MOUNT_SPACES)
    service = make_service(spaces, file_provider_factory=lambda pid: StubFileProvider())

    with pytest.raises(ValueError, match="escapes"):
        await service.list_folder(user_id="alice", space="test", path="/../secret")

    with pytest.raises(ValueError, match="escapes"):
        await service.file_info(user_id="alice", space="test", path="/pics/../../secret")


@pytest.mark.asyncio
async def test_unknown_space_fails_with_no_access_message() -> None:
    spaces = StubSpaces(spaces=MOUNT_SPACES)
    service = make_service(spaces, file_provider_factory=lambda pid: StubFileProvider())

    with pytest.raises(NoSpaceAccess, match="no access to a space called 'other'"):
        await service.list_folder(user_id="alice", space="other", path="/")

    assert spaces.resolve_calls == [("alice", "other")]


@pytest.mark.asyncio
async def test_list_spaces_returns_the_users_space_names() -> None:
    spaces = StubSpaces(spaces={"b-space": RESOLVED_MOUNT, "a-space": RESOLVED_MOUNT})
    service = make_service(spaces)

    assert await service.list_spaces(user_id="alice") == ["a-space", "b-space"]


@pytest.mark.asyncio
async def test_list_folder_sorts_folders_first_and_pages_at_200() -> None:
    entries = [make_file_info(f"file{i:03d}.txt", i, i, False) for i in range(180)]
    entries += [make_file_info(f"dir{i:02d}", 0, i, True) for i in range(20)]
    spaces = StubSpaces(spaces=MOUNT_SPACES)
    provider = StubFileProvider(dirs={"/wallpaper": entries})

    service = make_service(spaces, file_provider_factory=lambda pid: provider)

    first = await service.list_folder(user_id="alice", space="test", path="/", page=1)
    assert first["page"] == 1
    assert first["total"] == 200
    assert first["has_more"] is False
    names_page_1 = [entry["name"] for entry in first["entries"]]
    # folders first, then by name; 20 dirs + 180 files fit in one page
    assert names_page_1[:20] == [f"dir{i:02d}" for i in range(20)]
    assert names_page_1[20:] == [f"file{i:03d}.txt" for i in range(180)]
    assert first["entries"][0]["is_dir"] is True
    assert first["entries"][0]["path"] == "/dir00"
    assert first["entries"][20]["path"] == "/file000.txt"

    # A bigger folder: 250 entries split across two pages of 200.
    many = [make_file_info(f"e{i:03d}", i, i, False) for i in range(250)]
    provider_big = StubFileProvider(dirs={"/wallpaper": many})
    service_big = make_service(spaces, file_provider_factory=lambda pid: provider_big)

    page1 = await service_big.list_folder(user_id="alice", space="test", path="/", page=1)
    assert page1["page"] == 1
    assert page1["total"] == 250
    assert page1["has_more"] is True
    assert len(page1["entries"]) == 200

    page2 = await service_big.list_folder(user_id="alice", space="test", path="/", page=2)
    assert page2["page"] == 2
    assert page2["has_more"] is False
    assert len(page2["entries"]) == 50
    assert [entry["name"] for entry in page2["entries"]] == [f"e{i:03d}" for i in range(200, 250)]


@pytest.mark.asyncio
async def test_resolve_is_cached_once_per_space_per_service_instance() -> None:
    spaces = StubSpaces(spaces=MOUNT_SPACES)
    provider = StubFileProvider(
        paths={"/wallpaper/a.txt": make_file_info("a.txt", 1, 1, False)},
        dirs={"/wallpaper": [make_file_info("a.txt", 1, 1, False)]},
        files={"/wallpaper/a.txt": StubFile(b"a.txt\n")},
    )
    service = make_service(spaces, file_provider_factory=lambda pid: provider)

    await service.list_folder(user_id="alice", space="test", path="/")
    await service.file_info(user_id="alice", space="test", path="/a.txt")
    await service.read_file(user_id="alice", space="test", path="/a.txt")

    assert spaces.resolve_calls == [("alice", "test")]


@pytest.mark.asyncio
async def test_resolve_cache_is_per_instance() -> None:
    spaces = StubSpaces(spaces=MOUNT_SPACES)
    provider = StubFileProvider(paths={"/wallpaper/a.txt": make_file_info("a.txt", 1, 1, False)})

    first = make_service(spaces, file_provider_factory=lambda pid: provider)
    second = make_service(spaces, file_provider_factory=lambda pid: provider)

    await first.file_info(user_id="alice", space="test", path="/a.txt")
    await second.file_info(user_id="alice", space="test", path="/a.txt")

    assert spaces.resolve_calls == [("alice", "test"), ("alice", "test")]


@pytest.mark.asyncio
async def test_missing_path_fails_with_not_found() -> None:
    spaces = StubSpaces(spaces=MOUNT_SPACES)
    service = make_service(spaces, file_provider_factory=lambda pid: StubFileProvider())

    with pytest.raises(FileNotFoundError, match="not found"):
        await service.file_info(user_id="alice", space="test", path="/gone.txt")


@pytest.mark.asyncio
async def test_read_file_on_a_folder_names_list_folder() -> None:
    spaces = StubSpaces(spaces=MOUNT_SPACES)
    provider = StubFileProvider(paths={"/wallpaper/sub": make_file_info("sub", 0, 1, True)})

    service = make_service(spaces, file_provider_factory=lambda pid: provider)

    with pytest.raises(ValueError, match="list_folder"):
        await service.read_file(user_id="alice", space="test", path="/sub")


@pytest.mark.asyncio
async def test_read_file_on_a_binary_file_names_file_info() -> None:
    spaces = StubSpaces(spaces=MOUNT_SPACES)

    class StubBinaryFile(StubFile):
        async def read(self, size: int) -> bytes:
            del size
            return b"\xff\xfe\x00\x01"

    provider = StubFileProvider(
        paths={"/wallpaper/img.bin": make_file_info("img.bin", 4, 1, False)},
        files={"/wallpaper/img.bin": StubBinaryFile()},
    )
    service = make_service(
        spaces, file_provider_factory=lambda pid: provider, max_read_bytes=32, max_inline_file_size=128
    )

    with pytest.raises(ValueError, match="file_info"):
        await service.read_file(user_id="alice", space="test", path="/img.bin")


@pytest.mark.asyncio
async def test_read_file_returns_the_requested_line_window() -> None:
    spaces = StubSpaces(spaces=MOUNT_SPACES)
    provider = StubFileProvider(
        paths={"/wallpaper/spec.txt": make_file_info("spec.txt", 24, 1, False)},
        files={"/wallpaper/spec.txt": StubFile(b"line1\nline2\nline3\nline4\n")},
    )
    service = make_service(
        spaces, file_provider_factory=lambda pid: provider, max_read_bytes=128, max_inline_file_size=128
    )

    result = await service.read_file(user_id="alice", space="test", path="/spec.txt", start_line=2, max_lines=2)

    assert result["path"] == "/spec.txt"
    assert result["text"] == "line2\nline3"
    assert result["start_line"] == 2
    assert result["end_line"] == 3
    assert result["truncated"] is False


@pytest.mark.asyncio
async def test_read_file_can_seek_to_later_lines_within_inline_limit() -> None:
    line_map = {
        0: b"line1\nline2\nline3\n",
        18: b"line4\nline5\nline6\n",
    }

    class StubSeekableFile(StubFile):
        def __init__(self) -> None:
            super().__init__()
            self.offset = 0

        async def seek(self, offset: int, whence: int) -> int:
            assert whence == 0
            self.offset = offset
            return self.offset

        async def read(self, size: int) -> bytes:
            assert size == 18
            return line_map.get(self.offset, b"")

    spaces = StubSpaces(spaces=MOUNT_SPACES)
    provider = StubFileProvider(
        paths={"/wallpaper/spec.txt": make_file_info("spec.txt", 36, 1, False)},
        files={"/wallpaper/spec.txt": StubSeekableFile()},
    )
    service = make_service(
        spaces, file_provider_factory=lambda pid: provider, max_read_bytes=18, max_inline_file_size=128
    )

    result = await service.read_file(user_id="alice", space="test", path="/spec.txt", start_line=4, max_lines=2)

    assert result["text"] == "line4\nline5"
    assert result["start_line"] == 4
    assert result["end_line"] == 5
    assert result["truncated"] is False


@pytest.mark.asyncio
async def test_read_file_treats_eof_as_normal_completion() -> None:
    class StubEofFile(StubFile):
        def __init__(self) -> None:
            super().__init__()
            self.calls = 0

        async def read(self, size: int) -> bytes:
            assert size == 8
            self.calls += 1
            if self.calls == 1:
                return b"line1\n"
            raise EOFError("eof")

    spaces = StubSpaces(spaces=MOUNT_SPACES)
    provider = StubFileProvider(
        paths={"/wallpaper/spec.txt": make_file_info("spec.txt", 6, 1, False)},
        files={"/wallpaper/spec.txt": StubEofFile()},
    )
    service = make_service(
        spaces, file_provider_factory=lambda pid: provider, max_read_bytes=8, max_inline_file_size=128
    )

    result = await service.read_file(user_id="alice", space="test", path="/spec.txt", max_lines=2)

    assert result["text"] == "line1"
    assert result["truncated"] is False


@pytest.mark.asyncio
async def test_search_files_returns_space_coordinate_hits_with_is_dir() -> None:
    search = StubSearchClient(
        hits=[
            SearchFileHit(provider_id="test", path="/taxes/2024", is_dir=True),
            SearchFileHit(provider_id="test", path="/taxes/2024/report.pdf", is_dir=False),
        ]
    )
    service = make_service(StubSpaces(), search_client=search)

    hits = await service.search_files(user_id="alice", query="taxes")

    assert search.calls == [("alice", "taxes")]
    assert hits == [
        {"space": "test", "path": "/taxes/2024", "is_dir": True},
        {"space": "test", "path": "/taxes/2024/report.pdf", "is_dir": False},
    ]


@pytest.mark.asyncio
async def test_search_files_without_a_search_client_returns_nothing() -> None:
    service = make_service(StubSpaces(), search_client=None)

    assert await service.search_files(user_id="alice", query="anything") == []