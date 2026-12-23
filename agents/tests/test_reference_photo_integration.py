"""Real dev-stack Reference Photo Thumbnail test (US3, T028/FR-018).

Run with the NATS, Spaces/MongoDB, file-provider-dir, file-provider-thumbs and
thumbnailer services from docker-compose.dev.yml. No chat or image model is called.
"""

from __future__ import annotations

import asyncio
import json
import os
import struct
import uuid
from collections.abc import AsyncIterator, Iterator
from contextlib import suppress
from io import BytesIO
from pathlib import Path
from typing import Any, cast

import pytest
import pytest_asyncio
from fastavro import parse_schema, schemaless_reader, schemaless_writer
from nats.aio.client import Client as NatsClient
from nats.errors import ConnectionClosedError, NoRespondersError, NoServersError

from chat.file_access import AgentFileAccessService
from fileprovider.client import FileProviderClient
from images.references import ReferencePhotoPipeline
from spaces.client import SpacesClient

NATS_URL = os.getenv("NATS_URL", "nats://localhost:4222")
SOURCE_PROVIDER_ID = os.getenv("SERAPH_TEST_SOURCE_PROVIDER", "dirtest")
THUMBNAIL_PROVIDER_ID = os.getenv("SERAPH_TEST_THUMBNAIL_PROVIDER", "thumbs")
REPO_ROOT = Path(__file__).resolve().parents[2]
SCHEMA_DOCUMENTS = json.loads((REPO_ROOT / "thumbnailer/thumbnailer/messages_schema.avsc").read_text())
REQUEST_SCHEMA = parse_schema(SCHEMA_DOCUMENTS[0])
RESPONSE_SCHEMA = parse_schema(SCHEMA_DOCUMENTS[1])


class DevServiceUnavailable(RuntimeError):
    """A required dev service answered that its own dependency is unavailable."""


def _encode(schema: Any, payload: dict[str, Any]) -> bytes:
    buffer = BytesIO()
    schemaless_writer(buffer, schema, payload)
    return buffer.getvalue()


def _decode(schema: Any, payload: bytes) -> dict[str, Any]:
    return cast(dict[str, Any], schemaless_reader(BytesIO(payload), schema, None))


async def _probe_dev_services(nc: NatsClient) -> None:
    spaces = await nc.request(
        "seraph.spaces.crud",
        json.dumps({"operation": "READ", "space": {"users": ["wp03-probe"]}}).encode(),
        timeout=2.0,
    )
    spaces_response = json.loads(spaces.data.decode())
    if spaces_response.get("error"):
        raise DevServiceUnavailable(f"Spaces/MongoDB is unavailable: {spaces_response['error']}")

    # Both providers must answer real file-provider requests, not merely NATS connect.
    for provider_id in (SOURCE_PROVIDER_ID, THUMBNAIL_PROVIDER_ID):
        await asyncio.wait_for(FileProviderClient(provider_id, nc).stat("/"), timeout=3.0)

    # An invalid request is a harmless liveness probe: a real thumbnailer answers
    # with its validation error, while no responder means the dev service is absent.
    message = await nc.request(
        "seraph.thumbnail.request",
        _encode(REQUEST_SCHEMA, {"providerId": "", "path": "", "width": 1024, "height": 1024}),
        timeout=2.0,
    )
    response = _decode(RESPONSE_SCHEMA, message.data)
    assert "invalid empty providerId" in response.get("error", ""), response


async def _ignore_nats_error(error: Exception) -> None:
    del error


async def _close_nats(nc: NatsClient) -> None:
    with suppress(Exception):
        await asyncio.wait_for(nc.close(), timeout=1)


@pytest_asyncio.fixture
async def dev_nats() -> AsyncIterator[NatsClient]:
    nc = NatsClient()
    try:
        await asyncio.wait_for(
            nc.connect(
                servers=[NATS_URL],
                connect_timeout=2,
                allow_reconnect=False,
                error_cb=_ignore_nats_error,
            ),
            timeout=3,
        )
    except (NoServersError, ConnectionClosedError, OSError) as exc:
        await _close_nats(nc)
        pytest.skip(f"NATS is absent at {NATS_URL}: {exc}")
    try:
        await _probe_dev_services(nc)
    except (
        DevServiceUnavailable,
        NoServersError,
        NoRespondersError,
        ConnectionClosedError,
        ConnectionError,
        TimeoutError,
    ) as exc:
        await _close_nats(nc)
        pytest.skip(f"Required dev services are absent at {NATS_URL}: {exc}")
    try:
        yield nc
    finally:
        await _close_nats(nc)


def _ifd_entries(tiff: bytes, offset: int) -> dict[int, tuple[int, int, bytes]]:
    count = struct.unpack_from("<H", tiff, offset)[0]
    entries: dict[int, tuple[int, int, bytes]] = {}
    for index in range(count):
        entry_offset = offset + 2 + index * 12
        tag, value_type, value_count = struct.unpack_from("<HHI", tiff, entry_offset)
        entries[tag] = (value_type, value_count, tiff[entry_offset + 8 : entry_offset + 12])
    return entries


def _jpeg_with_camera_and_gps_exif() -> bytes:
    """Add a little-endian EXIF block with Make, Model and GPS coordinates to the repo JPEG."""
    source = (REPO_ROOT / "thumbnailer/thumbnailer/sample.jpg").read_bytes()
    assert source[:2] == b"\xff\xd8"

    # TIFF layout: header, IFD0 (3 entries), Make, Model, GPS IFD (4 entries),
    # then three latitude and three longitude rationals.
    tiff = bytearray(b"II*\x00\x08\x00\x00\x00")
    tiff += struct.pack("<H", 3)
    tiff += struct.pack("<HHII", 0x010F, 2, 8, 50)  # Make, ASCII, offset
    tiff += struct.pack("<HHII", 0x0110, 2, 8, 58)  # Model, ASCII, offset
    tiff += struct.pack("<HHII", 0x8825, 4, 1, 66)  # GPS IFD offset
    tiff += struct.pack("<I", 0)
    assert len(tiff) == 50
    tiff += b"TestCam\x00Model X\x00"
    assert len(tiff) == 66

    tiff += struct.pack("<H", 4)
    tiff += struct.pack("<HHI4s", 1, 2, 2, b"N\x00\x00\x00")
    tiff += struct.pack("<HHII", 2, 5, 3, 120)  # GPSLatitude
    tiff += struct.pack("<HHI4s", 3, 2, 2, b"E\x00\x00\x00")
    tiff += struct.pack("<HHII", 4, 5, 3, 144)  # GPSLongitude
    tiff += struct.pack("<I", 0)
    assert len(tiff) == 120
    tiff += struct.pack("<IIIIII", 52, 1, 30, 1, 0, 1)
    tiff += struct.pack("<IIIIII", 13, 1, 24, 1, 0, 1)
    assert len(tiff) == 168

    payload = b"Exif\x00\x00" + bytes(tiff)
    app1 = b"\xff\xe1" + struct.pack(">H", len(payload) + 2) + payload
    return source[:2] + app1 + source[2:]


def _jpeg_segments(data: bytes) -> Iterator[tuple[int, bytes]]:
    """Yield marker payloads up to the scan, independently of the thumbnailer."""
    assert data[:2] == b"\xff\xd8"
    offset = 2
    while offset + 4 <= len(data):
        assert data[offset] == 0xFF
        while data[offset] == 0xFF:
            offset += 1
        marker = data[offset]
        offset += 1
        if marker == 0xDA:  # start of scan; metadata segments are before it
            return
        if marker == 0xD9 or marker == 0x01 or 0xD0 <= marker <= 0xD7:
            continue
        length = struct.unpack_from(">H", data, offset)[0]
        yield marker, data[offset + 2 : offset + length]
        offset += length


def _jpeg_dimensions(data: bytes) -> tuple[int, int]:
    sof_markers = {0xC0, 0xC1, 0xC2, 0xC3, 0xC5, 0xC6, 0xC7, 0xC9, 0xCA, 0xCB, 0xCD, 0xCE, 0xCF}
    for marker, payload in _jpeg_segments(data):
        if marker in sof_markers:
            height, width = struct.unpack_from(">HH", payload, 1)
            return width, height
    raise AssertionError("JPEG has no start-of-frame dimensions")


async def _create_space(nc: NatsClient, user_id: str, space_name: str, mount_path: str) -> str:
    message = await nc.request(
        "seraph.spaces.crud",
        json.dumps(
            {
                "operation": "CREATE",
                "space": {
                    "users": [user_id],
                    "fileProviders": [
                        {
                            "spaceProviderId": space_name,
                            "providerId": SOURCE_PROVIDER_ID,
                            "path": mount_path,
                        }
                    ],
                },
            }
        ).encode(),
        timeout=5.0,
    )
    response = json.loads(message.data.decode())
    assert not response.get("error"), response
    return str(response["space"][0]["Id"])


async def _delete_space(nc: NatsClient, space_id: str) -> None:
    await nc.request(
        "seraph.spaces.crud",
        json.dumps({"operation": "DELETE", "space": {"Id": space_id}}).encode(),
        timeout=5.0,
    )


@pytest.mark.asyncio
async def test_real_thumbnailer_returns_a_small_jpeg_without_exif_location_or_camera_data(
    dev_nats: NatsClient,
) -> None:
    suffix = uuid.uuid4().hex
    user_id = f"wp03-{suffix}"
    space_name = f"wp03-{suffix}"
    root = f"/{space_name}"
    source_path = f"{root}/photo.jpg"
    space_id: str | None = None
    providers: dict[str, FileProviderClient] = {}

    def provider(provider_id: str) -> FileProviderClient:
        if provider_id not in providers:
            providers[provider_id] = FileProviderClient(provider_id, dev_nats)
        return providers[provider_id]

    source = provider(SOURCE_PROVIDER_ID)
    original = _jpeg_with_camera_and_gps_exif()
    exif = next(payload for marker, payload in _jpeg_segments(original) if marker == 0xE1)
    tiff = exif[6:]
    ifd0_offset = struct.unpack_from("<I", tiff, 4)[0]
    ifd0 = _ifd_entries(tiff, ifd0_offset)
    assert {0x010F, 0x0110, 0x8825} <= ifd0.keys()
    gps_offset = struct.unpack("<I", ifd0[0x8825][2])[0]
    assert {1, 2, 3, 4} <= _ifd_entries(tiff, gps_offset).keys()
    assert b"TestCam\x00" in original
    assert b"Model X\x00" in original

    try:
        await source.mkdir(root, 0o755)
        handle = await source.open_file(source_path, os.O_CREAT | os.O_TRUNC | os.O_WRONLY, 0o644)
        try:
            await handle.write(original)
        finally:
            await handle.close()
        space_id = await _create_space(dev_nats, user_id, space_name, root)

        pipeline = ReferencePhotoPipeline(
            file_access=AgentFileAccessService(
                spaces_client=SpacesClient(dev_nats),
                file_provider_factory=provider,
                search_client=None,
            ),
            nc=dev_nats,
            file_provider_factory=provider,
        )
        # A row written before spec 010 still carries "person"; it must keep loading (research R10).
        loaded = await pipeline.load(
            user_id,
            [{"person": "Anna", "provider_id": space_name, "path": "/photo.jpg"}],
        )

        assert len(loaded) == 1
        result = loaded[0].data
        assert result[:2] == b"\xff\xd8"
        assert result[-2:] == b"\xff\xd9"
        width, height = _jpeg_dimensions(result)
        assert 0 < width <= 1024
        assert 0 < height <= 1024
        assert all(
            marker != 0xE1 or not payload.startswith(b"Exif\x00\x00")
            for marker, payload in _jpeg_segments(result)
        )
        assert b"TestCam" not in result
        assert b"Model X" not in result
    finally:
        # Remove the deterministic cached Thumbnail as well as the source and Space.
        with suppress(Exception):
            message = await dev_nats.request(
                "seraph.thumbnail.request",
                _encode(
                    REQUEST_SCHEMA,
                    {"providerId": SOURCE_PROVIDER_ID, "path": source_path, "width": 1024, "height": 1024},
                ),
                timeout=2.0,
            )
            response = _decode(RESPONSE_SCHEMA, message.data)
            if not response.get("error"):
                await provider(str(response["providerId"])).remove_all(str(response["path"]))
        with suppress(Exception):
            await source.remove_all(root)
        if space_id is not None:
            with suppress(Exception):
                await _delete_space(dev_nats, space_id)
