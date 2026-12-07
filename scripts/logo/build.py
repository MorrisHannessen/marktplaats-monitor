"""Builds the Marktplaats Monitor logo files from one drawing.

Writes, from the repo root:
  internal/web/static/assets/icon.svg              the mark (the Lookout) on its ink tile
  internal/web/static/assets/logo.svg              the mark with the name beside it
  internal/web/static/assets/apple-touch-icon.png  180 px home-screen icon, full bleed
  internal/web/static/favicon.ico                  16 to 256 px, for browsers without SVG favicons

The SVG files use attributes only: no <style>, <script>, <text> or links to
other files (the app's CSP blocks inline styles, and MCP clients may refuse
SVGs that can run code). The name is Instrument Serif, the app's heading font,
shaped with HarfBuzz (so kerning applies) and turned into outlines.

The finished files are committed; run this only when the logo changes:

  MSYS_NO_PATHCONV=1 docker run --rm -v "$(pwd -W):/w" -w /w python:3.12-slim sh -c \
    "apt-get update -qq && apt-get install -y -qq libcairo2 >/dev/null && \
     pip install -q fonttools==4.68.0 brotli==1.2.1 uharfbuzz==0.57.0 cairosvg==2.9.1 pillow==13.0.0 && \
     python scripts/logo/build.py"

With these versions the output is byte-identical to the committed files.

frontend/src/Lookout.tsx draws the same mark inline so the eyes can move;
keep the two in step.
"""
import io
import math

import cairosvg
import uharfbuzz as hb
from fontTools.pens.boundsPen import BoundsPen
from fontTools.pens.svgPathPen import SVGPathPen
from fontTools.pens.transformPen import TransformPen
from fontTools.ttLib import TTFont
from PIL import Image

INK, ACCENT = '#191919', '#ef5b24'
NAME = 'Marktplaats Monitor'
FONT = 'internal/web/static/fonts/instrument-serif-latin.woff2'
ASSETS = 'internal/web/static/assets/'

# The Lookout on a 64-unit grid: two eyes peeking over an orange ledge, looking
# up and to the right (towards the name in the lockup). The ledge top sits at
# 44, a whole pixel at 16 and 32 px. The corners are continuous curves, not
# circle arcs. The ink stops just behind the ledge, so it can't show as a dark
# fringe around the orange corners. `shine` is left out of the 16 px favicon,
# where it would only be a grey speck.
def mark(bleed=False, shine=True):
    ink = 'M0 0H64V46H0Z' if bleed else 'M0 46V18C0 5.5 5.5 0 18 0H46C58.5 0 64 5.5 64 18V46Z'
    ledge = 'M0 44H64V64H0Z' if bleed else 'M0 44H64V46C64 58.5 58.5 64 46 64H18C5.5 64 0 58.5 0 46Z'
    lines = [
        f'  <path d="{ink}" fill="{INK}"/>',
        '  <circle cx="17.5" cy="33" r="13" fill="#fff"/>',
        '  <circle cx="46.5" cy="33" r="13" fill="#fff"/>',
        f'  <circle cx="21" cy="30.5" r="7.5" fill="{INK}"/>',
        f'  <circle cx="50" cy="30.5" r="7.5" fill="{INK}"/>',
    ]
    if shine:
        lines += ['  <circle cx="23.7" cy="27.8" r="2.4" fill="#fff"/>', '  <circle cx="52.7" cy="27.8" r="2.4" fill="#fff"/>']
    return '\n'.join(lines + [f'  <path d="{ledge}" fill="{ACCENT}"/>'])

def svg(view_box, body):
    return f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="{view_box}">\n  <title>{NAME}</title>\n{body}\n</svg>\n'

def num(value):
    text = f'{value:.1f}'.rstrip('0').rstrip('.')
    return '0' if text == '-0' else text

# The name: 42 units to the em, baseline at 47 (which centres the capitals on
# the tile), starting 16 units after it.
def name_path(size=42, baseline=47, left=80):
    font = TTFont(FONT)
    font.flavor = None
    raw = io.BytesIO()
    font.save(raw)
    face = hb.Face(raw.getvalue())
    shaper = hb.Font(face)
    buf = hb.Buffer()
    buf.add_str(NAME)
    buf.guess_segment_properties()
    hb.shape(shaper, buf, {'kern': True, 'liga': True})
    glyphs, order = font.getGlyphSet(), font.getGlyphOrder()
    scale = size / font['head'].unitsPerEm
    pen, bounds = SVGPathPen(glyphs, ntos=num), BoundsPen(glyphs)
    x = 0
    for info, pos in zip(buf.glyph_infos, buf.glyph_positions):
        glyph = order[info.codepoint]
        at = (scale, 0, 0, -scale, left + (x + pos.x_offset) * scale, baseline - pos.y_offset * scale)
        glyphs[glyph].draw(TransformPen(pen, at))
        glyphs[glyph].draw(TransformPen(bounds, at))
        x += pos.x_advance
    # Where the ink ends, not the advance width: the last letter can reach past it.
    return pen.getCommands(), max(bounds.bounds[2], left + x * scale), x / font['head'].unitsPerEm

# Drawn at 8x and scaled down, which gives smoother edges than drawing at the
# final size.
def png(source, size):
    big = Image.open(io.BytesIO(cairosvg.svg2png(bytestring=source.encode(), output_width=size * 8, output_height=size * 8))).convert('RGBA')
    return big.resize((size, size), Image.Resampling.LANCZOS)

def main():
    icon = svg('0 0 64 64', mark())
    open(ASSETS + 'icon.svg', 'w', encoding='utf-8', newline='\n').write(icon)

    path, right, ems = name_path()
    width = math.ceil(right + .5)  # half a unit to spare, so antialiasing is not cut off
    open(ASSETS + 'logo.svg', 'w', encoding='utf-8', newline='\n').write(svg(f'0 0 {width} 64', mark() + f'\n  <path d="{path}" fill="{INK}"/>'))

    # iOS rounds the corners itself, so the home-screen icon is full bleed.
    png(svg('0 0 64 64', mark(bleed=True)), 180).save(ASSETS + 'apple-touch-icon.png', optimize=True)

    sizes = [16, 32, 48, 64, 128, 256]
    images = [png(svg('0 0 64 64', mark(shine=size > 16)), size) for size in sizes]
    images[-1].save('internal/web/static/favicon.ico', format='ICO', sizes=[(s, s) for s in sizes], append_images=images[:-1])

    print(f'logo.svg is {width} x 64; the name is {ems:.4f} em wide')

if __name__ == '__main__':
    main()
