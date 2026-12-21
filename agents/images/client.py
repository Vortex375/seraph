from __future__ import annotations

import asyncio
import base64
import binascii
import logging
from dataclasses import dataclass
from typing import Any, Protocol

import httpx

logger = logging.getLogger(__name__)

DEFAULT_OPENAI_BASE_URL = "https://api.openai.com/v1"
DEFAULT_TIMEOUT_SECONDS = 180.0
MAX_IMAGE_BYTES = 32 * 1024 * 1024
SUPPORTED_MEDIA_TYPES = frozenset({"image/png", "image/jpeg", "image/webp"})

NO_ANSWER_MESSAGE = "The image service did not answer"
NO_IMAGE_MESSAGE = "The image service returned no image"
PROVIDER_DOES_NOT_OFFER_IMAGES_MESSAGE = "The configured provider does not offer image generation"


class ImageServiceError(Exception):
    """An image-provider failure whose message is safe to return to the chat model."""


@dataclass(frozen=True)
class ImageCapabilities:
    input_references_max: int = 0
    aspect_ratios: tuple[str, ...] = ()


@dataclass(frozen=True)
class ImageResult:
    media_type: str
    data: bytes


class ImageService(Protocol):
    async def capabilities(self) -> ImageCapabilities: ...

    async def generate(
        self,
        prompt: str,
        aspect_ratio: str | None = None,
        references: list[dict[str, Any]] | None = None,
    ) -> ImageResult: ...


class ImageClient:
    """OpenRouter Image API client; capabilities are cached only after a successful read."""

    def __init__(
        self,
        model_name: str,
        api_key: str | None,
        base_url: str | None = None,
        *,
        http_client: httpx.AsyncClient | None = None,
        timeout: float = DEFAULT_TIMEOUT_SECONDS,
    ) -> None:
        self._model_name = model_name
        self._api_key = api_key
        self._base_url = (base_url or "").strip().rstrip("/") or DEFAULT_OPENAI_BASE_URL
        self._timeout = timeout
        self._http_client = http_client or httpx.AsyncClient(timeout=timeout)
        self._owns_http_client = http_client is None
        self._capabilities: ImageCapabilities | None = None
        self._capabilities_lock = asyncio.Lock()

    async def aclose(self) -> None:
        if self._owns_http_client:
            await self._http_client.aclose()

    async def capabilities(self) -> ImageCapabilities:
        if self._capabilities is not None:
            return self._capabilities
        async with self._capabilities_lock:
            if self._capabilities is not None:
                return self._capabilities
            response = await self._get("/images/models")
            capabilities = self._parse_capabilities(response)
            self._capabilities = capabilities
            return capabilities

    async def generate(
        self,
        prompt: str,
        aspect_ratio: str | None = None,
        references: list[dict[str, Any]] | None = None,
    ) -> ImageResult:
        body: dict[str, Any] = {
            "model": self._model_name,
            "prompt": prompt,
        }
        if aspect_ratio:
            body["aspect_ratio"] = aspect_ratio
        if references:
            body["input_references"] = references
        body["provider"] = {"data_collection": "deny"}

        response = await self._post("/images", body)
        payload = self._json_object(response)
        data = payload.get("data")
        first = data[0] if isinstance(data, list) and data and isinstance(data[0], dict) else None
        if first is None:
            raise ImageServiceError(NO_IMAGE_MESSAGE)
        encoded = first.get("b64_json")
        if not isinstance(encoded, str) or not encoded:
            raise ImageServiceError(NO_IMAGE_MESSAGE)

        media_type = first.get("media_type")
        if media_type not in SUPPORTED_MEDIA_TYPES:
            raise ImageServiceError("The image service returned an unsupported media type")
        try:
            image_data = base64.b64decode(encoded, validate=True)
        except (binascii.Error, ValueError):
            raise ImageServiceError("The image service returned invalid image data") from None
        if len(image_data) > MAX_IMAGE_BYTES:
            raise ImageServiceError("The image service returned an image larger than 32 MB")

        usage = payload.get("usage")
        cost = usage.get("cost") if isinstance(usage, dict) else None
        if isinstance(cost, (int, float)) and not isinstance(cost, bool):
            # Only numeric cost is operational metadata; never log provider strings, request data or image bytes.
            logger.info("Image generation usage cost: %s", cost)
        return ImageResult(media_type=media_type, data=image_data)

    async def _get(self, path: str) -> httpx.Response:
        try:
            response = await self._http_client.get(
                f"{self._base_url}{path}", headers=self._headers(), timeout=self._timeout
            )
        except httpx.TransportError:
            raise ImageServiceError(NO_ANSWER_MESSAGE) from None
        self._raise_for_status(response)
        return response

    async def _post(self, path: str, body: dict[str, Any]) -> httpx.Response:
        try:
            response = await self._http_client.post(
                f"{self._base_url}{path}", headers=self._headers(), json=body, timeout=self._timeout
            )
        except httpx.TransportError:
            raise ImageServiceError(NO_ANSWER_MESSAGE) from None
        self._raise_for_status(response)
        return response

    def _headers(self) -> dict[str, str]:
        return {"Authorization": f"Bearer {self._api_key}"} if self._api_key else {}

    @staticmethod
    def _raise_for_status(response: httpx.Response) -> None:
        if 200 <= response.status_code < 300:
            return
        if response.status_code == 404:
            raise ImageServiceError(PROVIDER_DOES_NOT_OFFER_IMAGES_MESSAGE)
        raise ImageServiceError(ImageClient._provider_error_message(response))

    @staticmethod
    def _provider_error_message(response: httpx.Response) -> str:
        try:
            payload = response.json()
        except ValueError:
            payload = None
        error = payload.get("error") if isinstance(payload, dict) else None
        message = error.get("message") if isinstance(error, dict) else None
        if not isinstance(message, str) or not message:
            message = f"The image service returned HTTP {response.status_code}"
        return message[:300]

    def _parse_capabilities(self, response: httpx.Response) -> ImageCapabilities:
        payload = self._json_object(response)
        entries = payload.get("data")
        entry = None
        if isinstance(entries, list):
            entry = next(
                (item for item in entries if isinstance(item, dict) and item.get("id") == self._model_name),
                None,
            )
        if entry is None:
            raise ImageServiceError(f"The configured image model {self._model_name!r} is not listed by the provider")

        supported = entry.get("supported_parameters")
        supported = supported if isinstance(supported, dict) else {}
        references = supported.get("input_references")
        references = references if isinstance(references, dict) else {}
        reference_limit = references.get("max")
        if not isinstance(reference_limit, int) or isinstance(reference_limit, bool) or reference_limit < 0:
            reference_limit = 0

        ratio = supported.get("aspect_ratio")
        ratio = ratio if isinstance(ratio, dict) else {}
        values = ratio.get("values")
        ratios = tuple(value for value in values if isinstance(value, str)) if isinstance(values, list) else ()
        return ImageCapabilities(input_references_max=reference_limit, aspect_ratios=ratios)

    @staticmethod
    def _json_object(response: httpx.Response) -> dict[str, Any]:
        try:
            payload = response.json()
        except ValueError:
            raise ImageServiceError("The image service returned an invalid response") from None
        if not isinstance(payload, dict):
            raise ImageServiceError("The image service returned an invalid response")
        return payload
