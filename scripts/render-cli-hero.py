#!/usr/bin/env python3
"""Render ANSI-colored CLI output to a sleek dark terminal HTML page for crisp PNG capture."""

import argparse
import html
import re
import sys

ANSI_RE = re.compile(r"\x1b\[([0-9;]*)m")

STANDARD_16 = [
    "#1c2128", "#ff7b72", "#56d364", "#e3b341",
    "#58a6ff", "#bc8cff", "#39c5cf", "#c9d1d9",
    "#6e7681", "#ffa198", "#7ee787", "#f2cc60",
    "#79c0ff", "#d2a8ff", "#56d4dd", "#f0f6fc",
]


def xterm256(n: int) -> str:
    if 0 <= n < 16:
        return STANDARD_16[n]
    if 16 <= n < 232:
        n -= 16
        r = n // 36
        g = (n % 36) // 6
        b = n % 6
        levels = [0, 95, 135, 175, 215, 255]
        return f"#{levels[r]:02x}{levels[g]:02x}{levels[b]:02x}"
    if 232 <= n <= 255:
        v = 8 + (n - 232) * 10
        return f"#{v:02x}{v:02x}{v:02x}"
    return "#e6edf3"


BLOCK_RE = re.compile(r"([\u2500-\u259f])")


def escape_cells(chunk: str) -> str:
    escaped = html.escape(chunk, quote=False)
    return BLOCK_RE.sub(r'<span class="cell">\1</span>', escaped)


def ansi_to_html(text: str) -> str:
    out: list[str] = []
    pos = 0
    fg: str | None = None
    bg: str | None = None
    bold = False
    dim = False
    italic = False
    underline = False

    def emit(chunk: str) -> None:
        if not chunk:
            return
        escaped = escape_cells(chunk)
        styles: list[str] = []
        if fg:
            styles.append(f"color:{fg}")
        if bg:
            styles.append(f"background:{bg}")
        if bold:
            styles.append("font-weight:700")
        if dim:
            styles.append("opacity:0.65")
        if italic:
            styles.append("font-style:italic")
        if underline:
            styles.append("text-decoration:underline")
        if styles:
            out.append(f'<span style="{";".join(styles)}">{escaped}</span>')
        else:
            out.append(escaped)

    for m in ANSI_RE.finditer(text):
        emit(text[pos : m.start()])
        pos = m.end()
        codes = [int(c) if c else 0 for c in m.group(1).split(";")]
        i = 0
        while i < len(codes):
            c = codes[i]
            if c == 0:
                fg = bg = None
                bold = dim = italic = underline = False
            elif c == 1:
                bold = True
            elif c == 2:
                dim = True
            elif c == 3:
                italic = True
            elif c == 4:
                underline = True
            elif c == 22:
                bold = dim = False
            elif c == 23:
                italic = False
            elif c == 24:
                underline = False
            elif 30 <= c <= 37:
                fg = STANDARD_16[c - 30]
            elif c == 39:
                fg = None
            elif 90 <= c <= 97:
                fg = STANDARD_16[c - 90 + 8]
            elif 40 <= c <= 47:
                bg = STANDARD_16[c - 40]
            elif c == 49:
                bg = None
            elif 100 <= c <= 107:
                bg = STANDARD_16[c - 100 + 8]
            elif c in (38, 48) and i + 1 < len(codes):
                is_fg = c == 38
                mode = codes[i + 1]
                if mode == 5 and i + 2 < len(codes):
                    color = xterm256(codes[i + 2])
                    if is_fg:
                        fg = color
                    else:
                        bg = color
                    i += 2
                elif mode == 2 and i + 4 < len(codes):
                    color = f"#{codes[i+2]:02x}{codes[i+3]:02x}{codes[i+4]:02x}"
                    if is_fg:
                        fg = color
                    else:
                        bg = color
                    i += 4
            i += 1
    emit(text[pos:])
    return "".join(out)


def build_html(ansi_text: str, title: str, footer: str) -> str:
    body_html = ansi_to_html(ansi_text.rstrip("\n"))
    footer_html = (
        f'\n<span style="color:#6e7681">\n{html.escape(footer)}</span>' if footer else ""
    )
    return f"""<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<link rel="preconnect" href="https://fonts.googleapis.com">
<link rel="preconnect" href="https://fonts.gstatic.com" crossorigin>
<link href="https://fonts.googleapis.com/css2?family=JetBrains+Mono:wght@400;700&display=swap" rel="stylesheet">
<style>
  * {{ box-sizing: border-box; margin: 0; padding: 0; }}
  html, body {{
    background: transparent;
    display: inline-block;
    font-family: "JetBrains Mono", "Fira Code", "SFMono-Regular", "DejaVu Sans Mono", "Liberation Mono", Menlo, Consolas, monospace;
  }}
  .frame {{
    padding: 20px;
    background: linear-gradient(135deg, #0b1020 0%, #111827 50%, #0d1526 100%);
    display: inline-block;
    border-radius: 16px;
  }}
  .terminal {{
    background: #0d1117;
    color: #e6edf3;
    border: 1px solid #30363d;
    border-radius: 12px;
    box-shadow: 0 22px 54px rgba(0, 0, 0, 0.55);
    overflow: hidden;
    display: inline-block;
  }}
  .titlebar {{
    background: #161b22;
    border-bottom: 1px solid #21262d;
    padding: 10px 14px;
    display: flex;
    align-items: center;
    gap: 8px;
  }}
  .dot {{
    width: 12px;
    height: 12px;
    border-radius: 50%;
    display: inline-block;
  }}
  .dot.red {{ background: #ff5f56; }}
  .dot.yellow {{ background: #ffbd2e; }}
  .dot.green {{ background: #27c93f; }}
  .title {{
    margin-left: 10px;
    font-size: 12.5px;
    color: #8b949e;
    letter-spacing: 0.01em;
  }}
  pre {{
    padding: 18px 22px 20px 22px;
    font-family: inherit;
    font-size: 13.5px;
    line-height: 1.38;
    white-space: pre;
    font-variant-ligatures: none;
    -webkit-font-smoothing: antialiased;
  }}
  .cell {{
    display: inline-block;
    width: 1ch;
    text-align: center;
  }}
</style>
</head>
<body>
  <div class="frame" id="hero">
    <div class="terminal">
      <div class="titlebar">
        <span class="dot red"></span>
        <span class="dot yellow"></span>
        <span class="dot green"></span>
        <span class="title">{html.escape(title)}</span>
      </div>
      <pre>{body_html}{footer_html}</pre>
    </div>
  </div>
</body>
</html>
"""


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--title", default="$ tokenbadger spend today --watch")
    ap.add_argument("--footer", default="refreshing every 30s · Ctrl-C to quit")
    ap.add_argument("-o", "--output", required=True)
    args = ap.parse_args()
    ansi_text = sys.stdin.read()
    with open(args.output, "w", encoding="utf-8") as f:
        f.write(build_html(ansi_text, args.title, args.footer))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
