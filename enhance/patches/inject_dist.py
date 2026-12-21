#!/usr/bin/env python3
"""Inject the enhance static pages into OpenList's build.sh (CI only).

Official build.sh wipes public/dist and re-downloads the frontend dist on
every release build. This script patches the two web-fetch functions so that
after the official dist is unpacked, the member-center pages from
enhance/web/dist/static are copied into public/dist/static.

Idempotent: running it twice changes nothing (marker check).
Only called from GitHub Actions, never committed as a change to build.sh.
"""
import re
import sys
from pathlib import Path

MARK = "# >>> enhance: inject member center pages"
SNIPPET = """  # >>> enhance: inject member center pages
  if [ -d enhance/web/dist/static ]; then
    mkdir -p public/dist/static
    cp -r enhance/web/dist/static/. public/dist/static/
    echo "enhance: member center pages injected into public/dist/static"
  fi
  # <<< enhance
"""


def inject(text: str, func_name: str) -> tuple[str, bool]:
    start = text.find(f"{func_name}() {{")
    if start < 0:
        return text, False
    # Already patched somewhere in this function?
    end_hint = text.find("\n}", start)
    if end_hint < 0:
        return text, False
    if MARK in text[start:end_hint]:
        return text, False
    pos = end_hint + 1  # right after the newline, before "}"
    return text[:pos] + SNIPPET + text[pos:], True


def main() -> int:
    path = Path(sys.argv[1] if len(sys.argv) > 1 else "build.sh")
    text = path.read_text(encoding="utf-8")
    changed = False
    for fn in ("FetchWebRelease", "FetchWebRolling"):
        text, did = inject(text, fn)
        changed = changed or did
    if changed:
        path.write_text(text, encoding="utf-8")
        print("enhance: build.sh patched (dist injection added)")
    else:
        print("enhance: build.sh already patched or functions not found")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
