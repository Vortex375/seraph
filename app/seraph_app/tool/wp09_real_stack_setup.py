#!/usr/bin/env python3
"""Set up and independently verify WP09's non-paid real-stack Save fixture.

Run with the agents uv environment (for psycopg). The only fabricated content is
 the fixed Generated Image byte string; chats, Spaces, HTTP, NATS, WebDAV and
Postgres are the real services started by wp09_real_stack.compose.yaml.
"""

from __future__ import annotations

import argparse
import base64
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
from typing import Any
from urllib.error import HTTPError
from urllib.parse import quote
from urllib.request import Request, urlopen

import psycopg
from psycopg.types.json import Jsonb

GATEWAY = os.environ.get("WP09_GATEWAY_URL", "http://127.0.0.1:18080").rstrip("/")
SPACE = "wp09-save"
READ_ONLY_SPACE = "wp09-readonly"
IMAGE_ID = "11111111-1111-1111-1111-111111111111"
MESSAGE_ID = "22222222-2222-2222-2222-222222222222"
TURN_ROW_ID = "33333333-3333-3333-3333-333333333333"
CREATED_AT = datetime(2026, 12, 21, 18, 4, 11, tzinfo=timezone.utc)
BASE_NAME = "generated-20261221-180411-11111111.png"
SECOND_NAME = "generated-20261221-180411-11111111 (1).png"
ONE_PIXEL_PNG = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
)
ORIGINAL_COLLISION_BYTES = b"original-image-must-survive"


def http(method: str, path: str, body: bytes | None = None, headers: dict[str, str] | None = None) -> tuple[int, bytes]:
    request = Request(GATEWAY + quote(path, safe="/%"), data=body, headers=headers or {}, method=method)
    try:
        with urlopen(request, timeout=30) as response:  # noqa: S310 - fixed local test gateway
            return response.status, response.read()
    except HTTPError as error:
        return error.code, error.read()


def expect(method: str, path: str, statuses: set[int], body: bytes | None = None, headers: dict[str, str] | None = None) -> bytes:
    status, response = http(method, path, body, headers)
    if status not in statuses:
        raise RuntimeError(f"{method} {path}: expected {sorted(statuses)}, got {status}: {response[:500]!r}")
    return response


def json_request(method: str, path: str, payload: dict[str, Any], statuses: set[int]) -> dict[str, Any]:
    response = expect(
        method,
        path,
        statuses,
        json.dumps(payload).encode(),
        {"Content-Type": "application/json"},
    )
    return json.loads(response)


def db_connection() -> psycopg.Connection[Any]:
    return psycopg.connect(
        host=os.environ.get("WP09_DB_HOST", "127.0.0.1"),
        port=int(os.environ.get("WP09_DB_PORT", "55432")),
        dbname=os.environ.get("WP09_DB_DATABASE", "ai"),
        user=os.environ.get("WP09_DB_USER", "ai"),
        password=os.environ.get("WP09_DB_PASSWORD", "ai"),
        autocommit=True,
    )


def create_space(space_provider_id: str, path: str, read_only: bool) -> None:
    json_request(
        "POST",
        "/api/spaces",
        {
            "title": f"WP09 {space_provider_id}",
            "users": ["anonymous"],
            "fileProviders": [
                {
                    "spaceProviderId": space_provider_id,
                    "providerId": "dirtest",
                    "path": path,
                    "readOnly": read_only,
                }
            ],
        },
        {201},
    )


def mkcol(path: str) -> None:
    expect("MKCOL", path, {201, 405})


def setup(fixture_out: Path) -> dict[str, Any]:
    create_space(SPACE, "/", False)
    for folder in ("Photos", "Collision", "readonly", "readonly/Photos"):
        mkcol(f"/dav/p/{SPACE}/{folder}")
    create_space(READ_ONLY_SPACE, "/readonly", True)
    expect(
        "PUT",
        f"/dav/p/{SPACE}/Collision/{BASE_NAME}",
        {201, 204},
        ORIGINAL_COLLISION_BYTES,
        {"If-None-Match": "*", "Content-Type": "application/octet-stream"},
    )

    session = json_request("POST", "/api/v1/chat/sessions", {"title": "WP09 real Save fixture"}, {201})
    session_id = str(session["id"])
    with db_connection() as connection:
        with connection.cursor() as cursor:
            cursor.execute(
                """
                INSERT INTO chat_turn_states
                    (id, session_id, user_id, assistant_message_id, status, content, error, created_at, updated_at)
                VALUES (%s, %s, 'anonymous', %s, 'finished', 'Fixed non-paid Generated Image', NULL, %s, %s)
                """,
                (TURN_ROW_ID, session_id, MESSAGE_ID, CREATED_AT, CREATED_AT),
            )
            cursor.execute(
                """
                INSERT INTO generated_images
                    (id, session_id, assistant_message_id, prompt, media_type, data,
                     reference_photos, based_on_id, created_at)
                VALUES (%s, %s, %s, 'fixed non-paid fixture', 'image/png', %s, %s, NULL, %s)
                """,
                (IMAGE_ID, session_id, MESSAGE_ID, ONE_PIXEL_PNG, Jsonb([]), CREATED_AT),
            )

    image_path = f"/api/v1/chat/sessions/{session_id}/images/{IMAGE_ID}"
    if expect("GET", image_path, {200}) != ONE_PIXEL_PNG:
        raise RuntimeError("the real chat image endpoint did not return the fixed fixture bytes")

    fixture = {
        "gatewayUrl": GATEWAY,
        "sessionId": session_id,
        "imageId": IMAGE_ID,
        "messageId": MESSAGE_ID,
        "spaceProviderId": SPACE,
        "readOnlySpaceProviderId": READ_ONLY_SPACE,
        "baseName": BASE_NAME,
        "secondName": SECOND_NAME,
        "imageSha256": hashlib.sha256(ONE_PIXEL_PNG).hexdigest(),
    }
    fixture_out.parent.mkdir(parents=True, exist_ok=True)
    fixture_out.write_text(json.dumps(fixture, indent=2) + "\n")
    return fixture


def verify_deleted(fixture: dict[str, Any]) -> dict[str, Any]:
    session_id = str(fixture["sessionId"])
    space = str(fixture["spaceProviderId"])
    base_name = str(fixture["baseName"])
    second_name = str(fixture["secondName"])
    expect("GET", f"/api/v1/chat/sessions/{session_id}/images/{fixture['imageId']}", {404})
    expect("GET", f"/dav/p/{fixture['readOnlySpaceProviderId']}/Photos/{base_name}", {404})
    for path, expected in (
        (f"/dav/p/{space}/Photos/{base_name}", ONE_PIXEL_PNG),
        (f"/dav/p/{space}/Photos/{second_name}", ONE_PIXEL_PNG),
        (f"/dav/p/{space}/Collision/{base_name}", ORIGINAL_COLLISION_BYTES),
        (f"/dav/p/{space}/Collision/{second_name}", ONE_PIXEL_PNG),
    ):
        if expect("GET", path, {200}) != expected:
            raise RuntimeError(f"saved content changed at {path}")

    with db_connection() as connection:
        with connection.cursor() as cursor:
            cursor.execute("SELECT count(*) FROM generated_images WHERE session_id = %s", (session_id,))
            image_rows = cursor.fetchone()[0]
            cursor.execute("SELECT count(*) FROM chat_sessions WHERE id = %s", (session_id,))
            session_rows = cursor.fetchone()[0]
    if image_rows != 0 or session_rows != 0:
        raise RuntimeError(f"chat deletion did not persist: image rows={image_rows}, session rows={session_rows}")
    return {
        "chatImageStatus": 404,
        "generatedImageRows": image_rows,
        "chatSessionRows": session_rows,
        "savedCopiesReopened": 3,
        "collisionOriginalPreserved": True,
        "readOnlyFileAbsent": True,
    }


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--fixture-out", type=Path)
    parser.add_argument("--verify-deleted", type=Path, metavar="FIXTURE_JSON")
    args = parser.parse_args()
    if (args.fixture_out is None) == (args.verify_deleted is None):
        parser.error("pass exactly one of --fixture-out or --verify-deleted")
    if args.fixture_out is not None:
        result: dict[str, Any] = setup(args.fixture_out)
    else:
        result = verify_deleted(json.loads(args.verify_deleted.read_text()))
    print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()
