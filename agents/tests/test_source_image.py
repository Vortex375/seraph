"""Source Image sanitizing (spec 010 research R3, FR-009)."""

from io import BytesIO
from typing import Any

import pytest
from PIL import Image, ImageCms

from images.source import MAX_EDGE, SourceImageError, sanitize


def _encode(image: Image.Image, format: str, **options: Any) -> bytes:
    output = BytesIO()
    image.save(output, format, **options)
    return output.getvalue()


def _open(data: bytes) -> Image.Image:
    return Image.open(BytesIO(data))


def test_metadata_is_gone_orientation_applied_and_the_colour_profile_kept() -> None:
    exif = Image.Exif()
    exif[0x010F] = "TestCam"  # Make
    exif[0x0112] = 6  # Orientation: rotate 90 degrees
    exif.get_ifd(0x8825)[1] = "N"  # GPSLatitudeRef
    profile = ImageCms.ImageCmsProfile(ImageCms.createProfile("sRGB")).tobytes()
    original = _encode(
        Image.new("RGB", (40, 20), "red"), "JPEG", exif=exif, comment=b"secret place", icc_profile=profile
    )

    media_type, data = sanitize(original)

    assert media_type == "image/jpeg"
    result = _open(data)
    assert result.size == (20, 40)
    assert dict(result.getexif()) == {}
    assert result.info.get("icc_profile") == profile
    assert b"TestCam" not in data and b"secret place" not in data


def test_the_long_edge_is_limited() -> None:
    _, data = sanitize(_encode(Image.new("RGB", (MAX_EDGE * 2, 100)), "PNG"))

    assert _open(data).size == (MAX_EDGE, 50)


def test_transparency_stays_png() -> None:
    media_type, data = sanitize(_encode(Image.new("RGBA", (8, 8), (1, 2, 3, 4)), "WEBP", lossless=True))

    assert media_type == "image/png"
    assert _open(data).getpixel((0, 0)) == (1, 2, 3, 4)


@pytest.mark.parametrize("data", [b"", b"not an image", b"%!PS-Adobe-3.0 EPSF-3.0\n%%BoundingBox: 0 0 10 10\n"])
def test_unreadable_data_is_refused(data: bytes) -> None:
    with pytest.raises(SourceImageError):
        sanitize(data)
