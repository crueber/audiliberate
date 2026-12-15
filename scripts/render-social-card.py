#!/usr/bin/env python3
"""Render Audiliberate favicon, app icons, and compressed social cards.

Derives raster icons from desktop/build/appicon.png and ensures both
docs/assets/social-preview.png (1280x640) and assets/social/card.png (1200x630)
stay under 300 KB cleanly and idempotently using Pillow.
"""

from __future__ import annotations

import os
import tempfile
from pathlib import Path

from PIL import Image

ROOT = Path(__file__).resolve().parent.parent
APP_ICON = ROOT / "desktop" / "build" / "appicon.png"
SOCIAL_PREVIEW = ROOT / "docs" / "assets" / "social-preview.png"
CARD_PNG = ROOT / "assets" / "social" / "card.png"

FAVICON_ICO = ROOT / "docs" / "favicon.ico"
APPLE_TOUCH_ICON = ROOT / "docs" / "apple-touch-icon.png"
ICON_512 = ROOT / "docs" / "assets" / "icon-512.png"
ICON_256 = ROOT / "docs" / "assets" / "icon.png"

# Solid squircle region inside the 1024x1024 master icon (excludes drop shadow).
SQUIRCLE_BBOX = (96, 96, 928, 928)
SQUIRCLE_BG = (16, 21, 27, 255)  # #10151b matches top squircle edge
MAX_SOCIAL_BYTES = 300_000
TARGET_SOCIAL_BYTES = 295_000
MAX_ICON_BYTES = 100_000


def atomic_save(img: Image.Image, dest: Path, **save_kwargs: object) -> int:
    dest.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=f".{dest.stem}_", suffix=dest.suffix, dir=dest.parent)
    os.close(fd)
    tmp_path = Path(tmp_name)
    try:
        img.save(tmp_path, **save_kwargs)
        os.replace(tmp_path, dest)
    finally:
        if tmp_path.exists():
            tmp_path.unlink(missing_ok=True)
    return dest.stat().st_size


def render_icons() -> None:
    if not APP_ICON.is_file():
        raise FileNotFoundError(f"Missing master icon: {APP_ICON}")

    with Image.open(APP_ICON) as raw:
        master = raw.convert("RGBA")

    squircle = master.crop(SQUIRCLE_BBOX)

    # 1. Multi-size favicon.ico (16x16, 32x32, 48x48) without outer shadow halo.
    ico_base = squircle.resize((48, 48), Image.Resampling.LANCZOS)
    ico_size = atomic_save(ico_base, FAVICON_ICO, format="ICO", sizes=[(16, 16), (32, 32), (48, 48)])

    # 2. Opaque 180x180 Apple touch icon (composited onto #10151b).
    touch_bg = Image.new("RGBA", (180, 180), SQUIRCLE_BG)
    touch_fg = squircle.resize((180, 180), Image.Resampling.LANCZOS)
    touch_bg.alpha_composite(touch_fg)
    touch_size = atomic_save(touch_bg.convert("RGB"), APPLE_TOUCH_ICON, format="PNG", optimize=True)

    # 3. 512x512 maskable/any PWA icon (padded cleanly for Android maskable safe zone).
    pwa_bg = Image.new("RGBA", (512, 512), SQUIRCLE_BG)
    pwa_fg = squircle.resize((464, 464), Image.Resampling.LANCZOS)
    pwa_bg.alpha_composite(pwa_fg, dest=(24, 24))
    pwa_size = atomic_save(pwa_bg.convert("RGB"), ICON_512, format="PNG", optimize=True)

    # 4. 256x256 crisp RGBA web/README icon (< 100 KB).
    web_icon = squircle.resize((256, 256), Image.Resampling.LANCZOS)
    web_size = atomic_save(web_icon, ICON_256, format="PNG", optimize=True)
    if web_size > MAX_ICON_BYTES:
        quantized = web_icon.quantize(colors=256, method=Image.Quantize.FASTOCTREE)
        web_size = atomic_save(quantized, ICON_256, format="PNG", optimize=True)
    if web_size > MAX_ICON_BYTES:
        raise RuntimeError(f"{ICON_256} exceeds {MAX_ICON_BYTES} bytes: {web_size}")

    print(
        f"Icons rendered: favicon.ico={ico_size}B, apple-touch-icon.png={touch_size}B, "
        f"icon-512.png={pwa_size}B, icon.png={web_size}B"
    )


def quantize_social(img: Image.Image) -> Image.Image:
    return img.convert("RGB").quantize(
        colors=256,
        method=Image.Quantize.MEDIANCUT,
        dither=Image.Dither.FLOYDSTEINBERG,
    )


def render_social_cards() -> None:
    if not SOCIAL_PREVIEW.is_file():
        raise FileNotFoundError(f"Missing social preview artwork: {SOCIAL_PREVIEW}")

    with Image.open(SOCIAL_PREVIEW) as src:
        sp_size = src.size
        sp_bytes = SOCIAL_PREVIEW.stat().st_size
        if sp_size != (1280, 640):
            raise RuntimeError(f"Expected {SOCIAL_PREVIEW} to be 1280x640, got {sp_size}")

        # Idempotent compression: only quantize when larger than target threshold.
        if sp_bytes > TARGET_SOCIAL_BYTES:
            sp_quant = quantize_social(src)
            sp_bytes = atomic_save(sp_quant, SOCIAL_PREVIEW, format="PNG", optimize=True)

        # Derive 1200x630 Open Graph card by scaling to 1200x600 and extending
        # the top/bottom 15px ambient gradient rows seamlessly (preserves safe margins).
        scaled = src.convert("RGB").resize((1200, 600), Image.Resampling.LANCZOS)

    if sp_bytes > MAX_SOCIAL_BYTES:
        raise RuntimeError(f"{SOCIAL_PREVIEW} exceeds {MAX_SOCIAL_BYTES} bytes: {sp_bytes}")

    card = Image.new("RGB", (1200, 630))
    top_row = scaled.crop((0, 0, 1200, 1))
    bot_row = scaled.crop((0, 599, 1200, 600))
    for y in range(15):
        card.paste(top_row, (0, y))
    card.paste(scaled, (0, 15))
    for y in range(615, 630):
        card.paste(bot_row, (0, y))

    card_quant = quantize_social(card)
    card_bytes = atomic_save(card_quant, CARD_PNG, format="PNG", optimize=True)
    if card_bytes > MAX_SOCIAL_BYTES:
        raise RuntimeError(f"{CARD_PNG} exceeds {MAX_SOCIAL_BYTES} bytes: {card_bytes}")

    print(f"Social cards rendered: social-preview.png={sp_bytes}B, card.png={card_bytes}B")


def main() -> None:
    render_icons()
    render_social_cards()


if __name__ == "__main__":
    main()
