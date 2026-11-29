#!/usr/bin/env python3
"""Draws the Doofer icons: a remote key seen from the front, with the white
dot of a press on it. Blue when connected, grey when not. Run from this
directory: python3 make_icons.py (no dependencies)."""
import struct, zlib

SS = 4  # supersampling per axis

def hexrgb(h):
    return tuple(int(h[i:i + 2], 16) for i in (1, 3, 5))

def inside_rrect(x, y, x0, y0, x1, y1, r):
    if x < x0 or x > x1 or y < y0 or y > y1:
        return False
    cx = min(max(x, x0 + r), x1 - r)
    cy = min(max(y, y0 + r), y1 - r)
    return (x - cx) ** 2 + (y - cy) ** 2 <= r * r

def render(size, face, edge, dot):
    """Returns rows of (r, g, b, a), top row first."""
    face, edge, dot = hexrgb(face), hexrgb(edge), hexrgb(dot)
    m = size * 0.06            # margin
    travel = size * 0.08       # the darker edge under the key
    r = size * 0.26
    x0, y0, x1, y1 = m, m, size - m, size - m
    dot_r = size * 0.15
    dcx, dcy = size / 2, (y0 + y1 - travel) / 2
    rows = []
    for py in range(size):
        row = []
        for px in range(size):
            acc = [0.0, 0.0, 0.0, 0.0]
            for sy in range(SS):
                for sx in range(SS):
                    x = px + (sx + 0.5) / SS
                    y = py + (sy + 0.5) / SS
                    col = None
                    if inside_rrect(x, y, x0, y0, x1, y1 - travel, r):
                        col = dot if (x - dcx) ** 2 + (y - dcy) ** 2 <= dot_r ** 2 else face
                    elif inside_rrect(x, y, x0, y0 + travel, x1, y1, r):
                        col = edge
                    if col:
                        acc[0] += col[0]; acc[1] += col[1]; acc[2] += col[2]; acc[3] += 1
            n = acc[3]
            if n:
                row.append((round(acc[0] / n), round(acc[1] / n), round(acc[2] / n), round(255 * n / SS / SS)))
            else:
                row.append((0, 0, 0, 0))
        rows.append(row)
    return rows

def dib(size, rows):
    hdr = struct.pack('<IiiHHIIiiII', 40, size, size * 2, 1, 32, 0, 0, 0, 0, 0, 0)
    px = b''.join(bytes((b, g, r, a)) for row in reversed(rows) for (r, g, b, a) in row)
    mask_stride = ((size + 31) // 32) * 4
    return hdr + px + b'\0' * mask_stride * size

def png(size, rows):
    raw = b''.join(b'\0' + b''.join(bytes(p) for p in row) for row in rows)
    def chunk(t, d):
        return struct.pack('>I', len(d)) + t + d + struct.pack('>I', zlib.crc32(t + d) & 0xffffffff)
    return (b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', struct.pack('>IIBBBBB', size, size, 8, 6, 0, 0, 0))
            + chunk(b'IDAT', zlib.compress(raw, 9)) + chunk(b'IEND', b''))

def ico(path, sizes, colors):
    images = []
    for s in sizes:
        rows = render(s, *colors)
        images.append((s, png(s, rows) if s >= 256 else dib(s, rows)))
    out = struct.pack('<HHH', 0, 1, len(images))
    offset = 6 + 16 * len(images)
    for s, data in images:
        out += struct.pack('<BBBBHHII', s % 256, s % 256, 0, 0, 1, 32, len(data), offset)
        offset += len(data)
    out += b''.join(d for _, d in images)
    open(path, 'wb').write(out)

BLUE = ('#3e63dd', '#2a47a8', '#ffffff')
GREY = ('#8b8d98', '#60626c', '#ffffff')
ico('doofer.ico', [16, 20, 24, 32, 40, 48, 64, 256], BLUE)
ico('tray-online.ico', [16, 20, 24, 32, 40, 48, 64], BLUE)
ico('tray-offline.ico', [16, 20, 24, 32, 40, 48, 64], GREY)
