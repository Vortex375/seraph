"""Turn an uploaded picture into the Source Image a chat keeps (spec 010 research R3)."""

from __future__ import annotations

from io import BytesIO

from PIL import Image, ImageOps

MAX_EDGE = 2048
# Raster formats only: Pillow would otherwise also hand EPS to Ghostscript.
FORMATS = ("JPEG", "PNG", "WEBP", "GIF", "BMP", "TIFF")


class SourceImageError(ValueError):
    """The uploaded data is not a readable image."""


def sanitize(data: bytes) -> tuple[str, bytes]:
    """``(media_type, data)``: upright, long edge at most ``MAX_EDGE``, no metadata but the colour profile.

    CPU-bound; call it off the event loop. Animated files keep their first frame.
    """
    try:
        with Image.open(BytesIO(data), formats=FORMATS) as image:
            # A CMYK or greyscale profile does not describe the RGB pixels written below.
            profile = image.info.get("icc_profile") if image.mode in ("RGB", "RGBA", "P") else None
            upright = ImageOps.exif_transpose(image)
            transparent = upright.has_transparency_data
            result = upright.convert("RGBA" if transparent else "RGB")
        result.thumbnail((MAX_EDGE, MAX_EDGE))
        # The savers copy EXIF, XMP and comments from ``info``.
        result.info.clear()
        output = BytesIO()
        result.save(output, "PNG" if transparent else "JPEG", icc_profile=profile, quality=90)
    except Exception:
        # Decoder errors are of many types and can echo file content.
        raise SourceImageError("The file is not a readable image.") from None
    return ("image/png" if transparent else "image/jpeg"), output.getvalue()
