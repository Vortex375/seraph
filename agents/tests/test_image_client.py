import base64
import json
import logging
from collections.abc import AsyncIterator, Callable
from contextlib import asynccontextmanager
from typing import Any

import httpx
import pytest

from images.client import ImageClient

MODEL = "google/gemini-nano-banana-3"
BASE_URL = "https://openrouter.ai/api/v1"
API_KEY = "test-secret-key"
PROMPT = "A lighthouse in a storm, as a watercolour"
IMAGE_BYTES = b"\x89PNG\r\n\x1a\n\x00binary\xffpayload"


def _image_response(media_type: str = "image/png", data: bytes = IMAGE_BYTES, cost: float = 0.03) -> httpx.Response:
    return httpx.Response(
        200,
        json={
            "data": [{"b64_json": base64.b64encode(data).decode("ascii"), "media_type": media_type}],
            "usage": {"cost": cost},
        },
    )


def _capabilities_response(*, ratios: list[str] | None = None, reference_limit: int | None = 2) -> httpx.Response:
    supported: dict[str, Any] = {}
    if reference_limit is not None:
        supported["input_references"] = {"max": reference_limit}
    if ratios is not None:
        supported["aspect_ratio"] = {"values": ratios}
    return httpx.Response(200, json={"data": [{"id": MODEL, "supported_parameters": supported}]})


@asynccontextmanager
async def _client(handler: Callable[[httpx.Request], httpx.Response]) -> AsyncIterator[ImageClient]:
    async with httpx.AsyncClient(transport=httpx.MockTransport(handler)) as http_client:
        yield ImageClient(
            model_name=MODEL,
            api_key=API_KEY,
            base_url=BASE_URL,
            http_client=http_client,
        )


@pytest.mark.asyncio
async def test_generate_sends_the_exact_minimal_request_with_data_collection_denied() -> None:
    requests: list[httpx.Request] = []

    def handler(request: httpx.Request) -> httpx.Response:
        requests.append(request)
        assert request.url == f"{BASE_URL}/images"
        assert request.headers["Authorization"] == f"Bearer {API_KEY}"
        assert json.loads(request.content) == {
            "model": MODEL,
            "prompt": PROMPT,
            "provider": {"data_collection": "deny"},
        }
        return _image_response()

    async with _client(handler) as client:
        result = await client.generate(PROMPT)

    assert result.media_type == "image/png"
    assert result.data == IMAGE_BYTES
    assert len(requests) == 1


@pytest.mark.asyncio
async def test_generate_sends_the_exact_request_with_ratio_and_ordered_references() -> None:
    references = [
        {"type": "image_url", "image_url": {"url": "data:image/jpeg;base64,Zmlyc3Q="}},
        {"type": "image_url", "image_url": {"url": "data:image/jpeg;base64,c2Vjb25k"}},
    ]

    def handler(request: httpx.Request) -> httpx.Response:
        assert json.loads(request.content) == {
            "model": MODEL,
            "prompt": PROMPT,
            "aspect_ratio": "16:9",
            "input_references": references,
            "provider": {"data_collection": "deny"},
        }
        return _image_response(media_type="image/webp", data=b"webp")

    async with _client(handler) as client:
        result = await client.generate(PROMPT, aspect_ratio="16:9", references=references)

    assert result.media_type == "image/webp"
    assert result.data == b"webp"


@pytest.mark.asyncio
async def test_capabilities_are_read_once_and_cached() -> None:
    calls = 0

    def handler(request: httpx.Request) -> httpx.Response:
        nonlocal calls
        calls += 1
        assert request.method == "GET"
        assert request.url == f"{BASE_URL}/images/models"
        return _capabilities_response(ratios=["1:1", "16:9"], reference_limit=4)

    async with _client(handler) as client:
        first = await client.capabilities()
        second = await client.capabilities()

    assert first == second
    assert first.input_references_max == 4
    assert first.aspect_ratios == ("1:1", "16:9")
    assert calls == 1


@pytest.mark.asyncio
async def test_capabilities_are_retried_after_a_failure_then_cached() -> None:
    calls = 0

    def handler(request: httpx.Request) -> httpx.Response:
        nonlocal calls
        calls += 1
        if calls == 1:
            return httpx.Response(500, json={"error": {"message": "capabilities unavailable"}})
        return _capabilities_response(ratios=["1:1"], reference_limit=None)

    async with _client(handler) as client:
        with pytest.raises(Exception, match="capabilities unavailable"):
            await client.capabilities()
        capabilities = await client.capabilities()
        assert await client.capabilities() == capabilities

    assert capabilities.input_references_max == 0
    assert capabilities.aspect_ratios == ("1:1",)
    assert calls == 2


@pytest.mark.asyncio
async def test_an_unlisted_model_is_an_error_and_the_next_call_reads_capabilities_again() -> None:
    calls = 0

    def handler(request: httpx.Request) -> httpx.Response:
        nonlocal calls
        calls += 1
        if calls == 1:
            return httpx.Response(200, json={"data": []})
        return _capabilities_response(ratios=["1:1"])

    async with _client(handler) as client:
        with pytest.raises(Exception, match="not listed"):
            await client.capabilities()
        assert (await client.capabilities()).aspect_ratios == ("1:1",)

    assert calls == 2


@pytest.mark.asyncio
@pytest.mark.parametrize("error_type", [httpx.ReadTimeout, httpx.ConnectError])
async def test_timeout_and_connection_errors_have_one_clear_message_and_are_not_retried(
    error_type: type[httpx.TransportError],
) -> None:
    calls = 0

    def handler(request: httpx.Request) -> httpx.Response:
        nonlocal calls
        calls += 1
        raise error_type("low-level connection detail", request=request)

    async with _client(handler) as client:
        with pytest.raises(Exception, match="^The image service did not answer$"):
            await client.generate(PROMPT)

    assert calls == 1


@pytest.mark.asyncio
async def test_provider_error_message_is_shortened_to_300_characters_and_not_retried() -> None:
    message = "Refused by the provider: " + "x" * 400
    calls = 0

    def handler(request: httpx.Request) -> httpx.Response:
        nonlocal calls
        calls += 1
        return httpx.Response(400, json={"error": {"message": message}})

    async with _client(handler) as client:
        with pytest.raises(Exception) as caught:
            await client.generate(PROMPT)

    assert str(caught.value) == message[:300]
    assert len(str(caught.value)) == 300
    assert calls == 1


@pytest.mark.asyncio
@pytest.mark.parametrize("path", ["capabilities", "generate"])
async def test_404_on_either_path_has_the_documented_message_and_is_not_retried(path: str) -> None:
    calls = 0

    def handler(request: httpx.Request) -> httpx.Response:
        nonlocal calls
        calls += 1
        return httpx.Response(404, json={"error": {"message": "provider-specific detail"}})

    async with _client(handler) as client:
        with pytest.raises(Exception, match="^The configured provider does not offer image generation$"):
            if path == "capabilities":
                await client.capabilities()
            else:
                await client.generate(PROMPT)

    assert calls == 1


@pytest.mark.asyncio
async def test_no_image_in_the_response_is_an_error_and_is_not_retried() -> None:
    calls = 0

    def handler(request: httpx.Request) -> httpx.Response:
        nonlocal calls
        calls += 1
        return httpx.Response(200, json={"data": []})

    async with _client(handler) as client:
        with pytest.raises(Exception, match="^The image service returned no image$"):
            await client.generate(PROMPT)

    assert calls == 1


@pytest.mark.asyncio
async def test_unknown_media_type_is_rejected() -> None:
    async with _client(lambda request: _image_response(media_type="image/gif")) as client:
        with pytest.raises(Exception, match="unsupported media type"):
            await client.generate(PROMPT)


@pytest.mark.asyncio
async def test_image_over_32_mb_is_rejected(monkeypatch: pytest.MonkeyPatch) -> None:
    import images.client as client_module

    assert client_module.MAX_IMAGE_BYTES == 32 * 1024 * 1024
    monkeypatch.setattr(client_module, "MAX_IMAGE_BYTES", 4)

    async with _client(lambda request: _image_response(data=b"12345")) as client:
        with pytest.raises(Exception, match="larger than 32 MB"):
            await client.generate(PROMPT)


@pytest.mark.asyncio
async def test_invalid_base64_image_data_is_rejected() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, json={"data": [{"b64_json": "not base64!", "media_type": "image/png"}]})

    async with _client(handler) as client:
        with pytest.raises(Exception, match="invalid image data"):
            await client.generate(PROMPT)


@pytest.mark.asyncio
async def test_logs_contain_cost_but_never_the_key_prompt_image_data_or_request_body(
    caplog: pytest.LogCaptureFixture,
) -> None:
    encoded = base64.b64encode(IMAGE_BYTES).decode("ascii")
    references = [{"type": "image_url", "image_url": {"url": f"data:image/png;base64,{encoded}"}}]

    def handler(request: httpx.Request) -> httpx.Response:
        return _image_response(cost=0.03)

    async with _client(handler) as client:
        with caplog.at_level(logging.INFO):
            await client.generate(PROMPT, aspect_ratio="16:9", references=references)

    logs = caplog.text
    assert "0.03" in logs
    assert API_KEY not in logs
    assert PROMPT not in logs
    assert encoded not in logs
    assert repr(IMAGE_BYTES) not in logs
    assert '"prompt"' not in logs
    assert '"input_references"' not in logs


@pytest.mark.asyncio
async def test_a_non_numeric_cost_is_never_written_to_logs(caplog: pytest.LogCaptureFixture) -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        response = _image_response()
        payload = response.json()
        payload["usage"]["cost"] = PROMPT
        return httpx.Response(200, json=payload)

    async with _client(handler) as client:
        with caplog.at_level(logging.INFO):
            await client.generate(PROMPT)

    assert PROMPT not in caplog.text
    assert API_KEY not in caplog.text
