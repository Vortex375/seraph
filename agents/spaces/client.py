import json
from dataclasses import dataclass
from pathlib import PurePosixPath
from typing import Any

from nats.aio.client import Client as NatsClient

from spaces.access import SpaceScope

SPACE_CRUD_TOPIC = "seraph.spaces.crud"
SPACE_RESOLVE_TOPIC = "seraph.spaces.resolve"


class NoSpaceAccess(ValueError):
    """The user is not assigned the Space, or no Space with that name exists.

    The message is the tool contract's error: ``no access to a space called '<space>'``.
    """

    def __init__(self, space: str) -> None:
        super().__init__(f"no access to a space called '{space}'")
        self.space = space


@dataclass(frozen=True)
class ResolvedSpace:
    """A Space resolved over ``seraph.spaces.resolve`` to its real file provider and mount path.

    ``spaceProviderId`` and ``providerId`` differ for a mount (the R1 bug): tool paths name the
    Space, file providers are addressed by the resolved provider and path.
    """

    provider_id: str
    path: str
    read_only: bool = False


@dataclass(frozen=True)
class SpacesClient:
    nc: NatsClient

    @staticmethod
    def _normalize_scope_path(value: str) -> str:
        if not value:
            return "/"

        normalized = value if value.startswith("/") else f"/{value}"
        canonical_parts: list[str] = []
        for part in PurePosixPath(normalized).parts:
            if part in ("", "/", "."):
                continue
            if part == "..":
                raise ValueError("space path escapes root")
            canonical_parts.append(part)

        if not canonical_parts:
            return "/"

        return "/" + "/".join(canonical_parts)

    @classmethod
    def _scope_from_provider(cls, provider: dict[str, Any]) -> SpaceScope | None:
        """One fileProviders entry as a scope, or ``None`` when unusable. Never falls back from one ID to the other."""
        space = str(provider.get("spaceProviderId") or "").strip()
        provider_id = str(provider.get("providerId") or "").strip()
        path_value = provider.get("path")
        if not space or not provider_id or path_value is None:
            return None

        try:
            path_prefix = cls._normalize_scope_path(str(path_value).strip())
        except ValueError:
            return None

        return SpaceScope(space=space, provider_id=provider_id, path_prefix=path_prefix)

    async def get_scopes_for_user(self, user_id: str) -> list[SpaceScope]:
        payload = {
            "operation": "READ",
            "space": {
                "users": [user_id],
            },
        }
        msg = await self.nc.request(SPACE_CRUD_TOPIC, json.dumps(payload).encode("utf-8"), timeout=5.0)
        response = json.loads(msg.data.decode("utf-8"))

        scope_map: dict[tuple[str, str, str], SpaceScope] = {}
        for space in response.get("space", []):
            for provider in space.get("fileProviders", []):
                scope = self._scope_from_provider(provider)
                if scope is None:
                    continue
                scope_map[(scope.space, scope.provider_id, scope.path_prefix)] = scope

        # Sorted so that to_space_location's "first match" is deterministic.
        return sorted(scope_map.values(), key=lambda scope: (scope.space, scope.provider_id, scope.path_prefix))

    async def resolve(self, user_id: str, space: str) -> ResolvedSpace:
        """Resolve a Space (a ``spaceProviderId``) to its provider, mount path and read-only flag.

        Raises :class:`NoSpaceAccess` when the user is not assigned the Space or it does not exist
        (a non-empty ``error`` or an empty ``providerId`` means no access, contracts/nats.md).
        """
        payload = {"userId": user_id, "spaceProviderId": space}
        msg = await self.nc.request(SPACE_RESOLVE_TOPIC, json.dumps(payload).encode("utf-8"), timeout=5.0)
        response = json.loads(msg.data.decode("utf-8"))
        provider_id = str(response.get("providerId") or "").strip()
        if response.get("error") or not provider_id:
            raise NoSpaceAccess(space)
        return ResolvedSpace(
            provider_id=provider_id,
            path=str(response.get("path") or ""),
            read_only=bool(response.get("readOnly")),
        )

    async def list_space_names(self, user_id: str) -> list[str]:
        """The user's Spaces' ``spaceProviderId``s — the file browser's top level — sorted."""
        payload = {
            "operation": "READ",
            "space": {
                "users": [user_id],
            },
        }
        msg = await self.nc.request(SPACE_CRUD_TOPIC, json.dumps(payload).encode("utf-8"), timeout=5.0)
        response = json.loads(msg.data.decode("utf-8"))

        names: set[str] = set()
        for space in response.get("space", []):
            for provider in space.get("fileProviders", []):
                name = str(provider.get("spaceProviderId") or "").strip()
                if name:
                    names.add(name)

        return sorted(names)
