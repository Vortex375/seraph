"""Space-coordinate file access for the agent's file tools (US1).

The agent works in Space coordinates (data-model.md ``Space location``): every path names a
Space (a ``spaceProviderId`` the file browser's top level shows) and a space-relative path.
Each Space resolves once per turn (per service instance) over ``seraph.spaces.resolve`` to
the real provider and mount path, unless a caller explicitly rechecks access. This fixes the
R1 mount bug, a Space whose ``spaceProviderId`` differs from its ``providerId`` — and the two are joined the same way
``api-gateway/webdav/delegating_fs.go`` does.
"""

from __future__ import annotations

import os
import posixpath
from dataclasses import dataclass
from itertools import islice
from typing import Any, Callable

from spaces.access import _normalize_path
from spaces.client import NoSpaceAccess, ResolvedSpace  # noqa: F401  (NoSpaceAccess is the tools' error contract)

# Folder listing pages (data-model.md `Folder listing page`): at most 200 entries, folders first.
PAGE_SIZE = 200


@dataclass(frozen=True)
class ResolvedFile:
    """A user-authorized file in both Space and real file-provider coordinates."""

    space: str
    space_path: str
    provider_id: str
    path: str
    info: Any


class AgentFileAccessService:
    """Read-only file access in Space coordinates.

    One instance per chat turn: the resolve cache (:meth:`_authorize`) then lives exactly one
    turn, so a Space resolved for one turn is resolved again for the next.
    """

    def __init__(
        self,
        *,
        spaces_client: Any,
        file_provider_factory: Callable[[str], Any],
        search_client: Any,
        max_read_bytes: int = 128 * 1024,
        max_inline_file_size: int = 256 * 1024,
    ) -> None:
        self._spaces_client = spaces_client
        self._file_provider_factory = file_provider_factory
        self._search_client = search_client
        self._max_read_bytes = max_read_bytes
        self._max_inline_file_size = max_inline_file_size
        self._resolved: dict[str, ResolvedSpace] = {}

    async def list_spaces(self, *, user_id: str) -> list[str]:
        """The user's Spaces' names, sorted — the file browser's top level."""
        return await self._spaces_client.list_space_names(user_id)

    async def search_files(self, *, user_id: str, query: str) -> list[dict[str, Any]]:
        """The file browser's search: the same hits it shows, in Space coordinates."""
        if self._search_client is None:
            return []
        hits = await self._search_client.search_files(user_id=user_id, query=query)
        return [{"space": hit.provider_id, "path": hit.path, "is_dir": hit.is_dir} for hit in hits]

    async def list_folder(self, *, user_id: str, space: str, path: str = "/", page: int = 1) -> dict[str, Any]:
        """One page of a folder listing: folders first, then by name, at most ``PAGE_SIZE`` entries."""
        resolved, relative = await self._authorize(user_id=user_id, space=space, path=path)
        client = self._file_provider_factory(resolved.provider_id)
        entries = await self._readdir(client, self._join(resolved, relative))

        ordered = sorted(entries, key=lambda entry: (not entry.is_dir, entry.name))
        total = len(ordered)
        page = max(page, 1)
        start = (page - 1) * PAGE_SIZE
        window = ordered[start : start + PAGE_SIZE]

        return {
            "space": space,
            "entries": [
                {
                    "name": entry.name,
                    "path": _join_relative(relative, entry.name),
                    "is_dir": entry.is_dir,
                    "size": entry.size,
                    "modified": entry.mod_time,
                }
                for entry in window
            ],
            "page": page,
            "total": total,
            "has_more": page * PAGE_SIZE < total,
        }

    async def resolve_file(
        self,
        *,
        user_id: str,
        space: str,
        path: str,
        recheck: bool = False,
    ) -> ResolvedFile:
        """Resolve and stat a file as this user, returning its real provider coordinates.

        This is the access-check seam for consumers that must pass real provider
        coordinates to another service, rather than Space coordinates. ``recheck``
        bypasses the per-turn Space-resolution and file-provider stat caches when
        access and existence must be reconfirmed.
        """
        resolved, relative = await self._authorize(user_id=user_id, space=space, path=path, recheck=recheck)
        provider_path = self._join(resolved, relative)
        client = self._file_provider_factory(resolved.provider_id)
        info = await self._stat(client, provider_path, recheck=recheck)
        return ResolvedFile(
            space=space,
            space_path=relative,
            provider_id=resolved.provider_id,
            path=provider_path,
            info=info,
        )

    async def file_info(self, *, user_id: str, space: str, path: str) -> dict[str, Any]:
        """A file's or folder's details: whether it is a folder, its size and modification time."""
        resolved = await self.resolve_file(user_id=user_id, space=space, path=path)
        info = resolved.info
        return {
            "space": space,
            "path": resolved.space_path,
            "is_dir": info.is_dir,
            "size": info.size,
            "modified": info.mod_time,
        }

    async def read_file(
        self,
        *,
        user_id: str,
        space: str,
        path: str,
        start_line: int = 1,
        max_lines: int = 80,
        max_chars: int = 12000,
    ) -> dict[str, Any]:
        """A window of lines of a text file; raises naming ``list_folder``/``file_info`` when the
        path is a folder or not readable as text."""
        resolved, relative = await self._authorize(user_id=user_id, space=space, path=path)
        client = self._file_provider_factory(resolved.provider_id)
        info = await self._stat(client, self._join(resolved, relative))

        start_line = max(start_line, 1)
        max_lines = max(max_lines, 1)
        if info.is_dir:
            raise ValueError(f"'{relative}' is a folder; use list_folder to list it")
        if info.size > self._max_inline_file_size:
            raise ValueError(f"'{relative}' is too large to read inline; use file_info for its metadata")

        handle = await self._open(client, self._join(resolved, relative))
        try:
            text, truncated = await self._read_text_window(
                handle,
                start_line=start_line,
                max_lines=max_lines,
            )
        finally:
            await handle.close()

        if text is None:
            raise ValueError(f"'{relative}' is not a text file; use file_info for its metadata")

        excerpt = text
        if len(excerpt) > max_chars:
            excerpt = excerpt[:max_chars].rstrip()
            truncated = True
        lines = excerpt.splitlines()
        end_line = start_line + len(lines) - 1 if lines else None
        return {
            "path": relative,
            "text": excerpt,
            "start_line": start_line,
            "end_line": end_line,
            "truncated": truncated,
        }

    async def _read_text_window(self, handle: Any, *, start_line: int, max_lines: int) -> tuple[str | None, bool]:
        skipped = 0
        buffered_lines: list[str] = []
        tail = b""
        chunk_index = 0
        truncated = False

        while len(buffered_lines) < max_lines:
            if hasattr(handle, "seek"):
                await handle.seek(chunk_index * self._max_read_bytes, os.SEEK_SET)
            try:
                payload = await handle.read(self._max_read_bytes)
            except EOFError:
                break
            if not payload:
                break
            chunk_index += 1
            try:
                decoded = (tail + payload).decode("utf-8")
                tail = b""
            except UnicodeDecodeError:
                if chunk_index == 1:
                    return None, False
                truncated = True
                break

            lines = decoded.splitlines(keepends=True)
            if decoded and not decoded.endswith(("\n", "\r")):
                tail = lines.pop().encode("utf-8") if lines else decoded.encode("utf-8")
            for line in lines:
                skipped += 1
                if skipped < start_line:
                    continue
                buffered_lines.append(line.rstrip("\r\n"))
                if len(buffered_lines) == max_lines:
                    break
            if len(buffered_lines) < max_lines and chunk_index * self._max_read_bytes >= self._max_inline_file_size:
                truncated = True
                break

        if tail and len(buffered_lines) < max_lines:
            try:
                decoded_tail = tail.decode("utf-8")
            except UnicodeDecodeError:
                return None, False
            skipped += 1
            if skipped >= start_line:
                buffered_lines.append(decoded_tail.rstrip("\r\n"))

        return "\n".join(islice(buffered_lines, 0, max_lines)), truncated

    async def _authorize(
        self,
        *,
        user_id: str,
        space: str,
        path: str,
        recheck: bool = False,
    ) -> tuple[ResolvedSpace, str]:
        """Resolve ``space`` (cached once per Space per instance) and normalize the space-relative
        path, rejecting ``..`` segments that would escape the Space."""
        resolved = None if recheck else self._resolved.get(space)
        if resolved is None:
            resolved = await self._spaces_client.resolve(user_id, space)
            self._resolved[space] = resolved
        try:
            relative = _normalize_path(path)
        except ValueError as exc:
            raise ValueError(f"the path '{path}' escapes the space '{space}'") from exc
        return resolved, relative

    @staticmethod
    def _join(resolved: ResolvedSpace, relative: str) -> str:
        """Join the mount path and the space-relative path, as api-gateway's delegating_fs.go does."""
        base = resolved.path if resolved.path else "/"
        joined = posixpath.normpath(posixpath.join(base.rstrip("/") + "/", relative.lstrip("/") or ""))
        if not joined.startswith("/"):
            joined = "/" + joined
        return joined

    async def _readdir(self, client: Any, provider_path: str) -> list[Any]:
        handle = await self._open(client, provider_path)
        try:
            return await handle.readdir(0)
        finally:
            await handle.close()

    async def _open(self, client: Any, provider_path: str) -> Any:
        try:
            return await client.open_file(provider_path, os.O_RDONLY, 0)
        except FileNotFoundError as exc:
            raise FileNotFoundError("not found") from exc

    async def _stat(self, client: Any, provider_path: str, *, recheck: bool = False) -> Any:
        try:
            if recheck:
                return await client.stat(provider_path, use_cache=False)
            return await client.stat(provider_path)
        except FileNotFoundError as exc:
            raise FileNotFoundError("not found") from exc


def _join_relative(base: str, name: str) -> str:
    """The space-relative path of an entry listed at ``base``."""
    joined = posixpath.normpath(posixpath.join(base.rstrip("/") + "/", name))
    if not joined.startswith("/"):
        joined = "/" + joined
    return joined