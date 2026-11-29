"""Build Doofer's icon and logo (K3: a light keycap with an orange "d", then "oofer").

Letters are outlines from Bricolage Grotesque ExtraBold (wght 800, opsz 48),
so the SVGs and PNGs do not depend on an installed font.

usage: brand.py FONT.ttf OUT_DIR
"""

import pathlib
import sys

import resvg_py
from fontTools.pens.boundsPen import BoundsPen
from fontTools.pens.svgPathPen import SVGPathPen
from fontTools.pens.transformPen import TransformPen
from fontTools.ttLib import TTFont
from fontTools.varLib.instancer import instantiateVariableFont

ORANGE, KEY_SIDE, KEY_TOP = "#FF5A1F", "#C9CFD8", "#F7F8FA"
INK, INK_DARK = "#1B2230", "#ECEEF2"

font_path, out = sys.argv[1], pathlib.Path(sys.argv[2])
out.mkdir(parents=True, exist_ok=True)
font = instantiateVariableFont(TTFont(font_path), {"wght": 800, "opsz": 48, "wdth": 100})
UPM = font["head"].unitsPerEm
GLYPHS, CMAP = font.getGlyphSet(), font.getBestCmap()
ASC, DESC = font["hhea"].ascent / UPM, -font["hhea"].descent / UPM


def glyph(ch: str, x: float, baseline: float, size: float) -> tuple[str, float, tuple]:
    """SVG path data of one letter, its advance and its bounds, in user units."""
    g = GLYPHS[CMAP[ord(ch)]]
    s = size / UPM
    t = (s, 0, 0, -s, x, baseline)
    pen = SVGPathPen(GLYPHS)
    g.draw(TransformPen(pen, t))
    bp = BoundsPen(GLYPHS)
    g.draw(TransformPen(bp, t))
    return pen.getCommands(), g.width * s, bp.bounds


def keycap() -> str:
    """The key in a 48 x 48 box, with the "d" centred on its top face."""
    face_x, face_y, face_w, face_h = 5, 2, 38, 36
    _, _, (x0, y0, x1, y1) = glyph("d", 0, 0, 33)
    x = face_x + face_w / 2 - (x0 + x1) / 2
    base = face_y + face_h / 2 - (y0 + y1) / 2
    d, _, _ = glyph("d", x, base, 33)
    return (
        f'<rect width="48" height="48" rx="11" fill="{KEY_SIDE}"/>'
        f'<rect x="{face_x}" y="{face_y}" width="{face_w}" height="{face_h}" rx="8" fill="{KEY_TOP}"/>'
        f'<path d="{d}" fill="{ORANGE}"/>'
    )


def svg(view: tuple, body: str) -> str:
    x, y, w, h = (round(v, 3) for v in view)
    return f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="{x} {y} {w} {h}">{body}</svg>\n'


def logo(ink: str) -> tuple[str, float, float]:
    """The key, then "oofer" as the page sets it: 44 px text beside a 46 px
    key, 3 px apart, centred on each other, tracking -0.03 em."""
    k = 48 / 46
    size, gap = 44 * k, 3 * k
    top = (48 - 44 * k) / 2  # the line box (line-height 1) centred on the key
    base = top + (44 * k - (ASC + DESC) * size) / 2 + ASC * size
    x, paths, right, ymin, ymax = 48 + gap, [], 48.0, 0.0, 48.0
    for ch in "oofer":
        d, adv, (bx0, by0, bx1, by1) = glyph(ch, x, base, size)
        paths.append(d)
        right, ymin, ymax = max(right, bx1), min(ymin, by0), max(ymax, by1)
        x += adv - 0.03 * size
    body = keycap() + f'<path d="{" ".join(paths)}" fill="{ink}"/>'
    w, h = right, ymax - ymin
    return svg((0, ymin, w, h), body), w, h


def png(svg_text: str, path: pathlib.Path, width: int | None, height: int) -> None:
    path.write_bytes(bytes(resvg_py.svg_to_bytes(svg_string=svg_text, width=width, height=height)))


icon = svg((0, 0, 48, 48), keycap())
(out / "icon.svg").write_text(icon, encoding="utf-8")
png(icon, out / "icon.png", 256, 256)
png(icon, out / "icon@2x.png", 512, 512)

for name, ink in (("logo", INK), ("dark_logo", INK_DARK)):
    text, w, h = logo(ink)
    (out / f"{name}.svg").write_text(text, encoding="utf-8")
    for suffix, height in (("", 128), ("@2x", 256)):
        png(text, out / f"{name}{suffix}.png", None, height)

for p in sorted(out.iterdir()):
    print(p.name, p.stat().st_size)
