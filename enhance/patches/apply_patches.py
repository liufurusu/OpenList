#!/usr/bin/env python3
"""Apply the OpenList enhancement patches to a clean upstream checkout.

Usage:
    python apply_patches.py <repo-root> [--with-cas]

Default <repo-root> is the parent of this script's directory (the OpenList
repo root). The script is idempotent: running it twice changes nothing.

What it does by default:
  1. copies drivers/guangyapan/ into <repo>/drivers/
  2. adds one blank import to drivers/all.go (marked, so it can be removed)

With --with-cas it ALSO overwrites the CAS files in drivers/139, drivers/115
and drivers/189pc with the versions from the guangyapan fork. This is opt-in
because those files may be newer in official OpenList; always review the diff
and run `go test ./drivers/...` after enabling it.
"""
import argparse
import shutil
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
IMPORT_LINE = '\t_ "github.com/OpenListTeam/OpenList/v4/drivers/guangyapan"'
MARK_BEGIN = "// >>> enhance: guangyapan driver (begin)"
MARK_END = "// >>> enhance: guangyapan driver (end)"


def copy_tree(src: Path, dst: Path) -> int:
    n = 0
    for f in src.rglob("*"):
        if f.is_file():
            target = dst / f.relative_to(src)
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(f, target)
            n += 1
    return n


def patch_all_go(repo: Path) -> str:
    all_go = repo / "drivers" / "all.go"
    if not all_go.exists():
        return f"SKIP {all_go} (not found)"
    text = all_go.read_text(encoding="utf-8")
    if MARK_BEGIN in text:
        return f"OK   {all_go.relative_to(repo)} already patched"
    if 'drivers/guangyapan"' in text:
        # Upstream already ships the driver (newer than our reference copy).
        # Adding a second blank import would be a duplicate import compile error.
        return f"SKIP {all_go.relative_to(repo)}: upstream already imports guangyapan"
    block = f"{MARK_BEGIN}\n{IMPORT_LINE}\n{MARK_END}"
    # Insert just before the closing brace of the import block.
    idx = text.find("\n)")
    if idx < 0:
        return f"FAIL {all_go.relative_to(repo)}: import block not found"
    new = text[:idx] + "\n" + block + text[idx:]
    all_go.write_text(new, encoding="utf-8")
    return f"OK   {all_go.relative_to(repo)} import added"


def patch_cas(repo: Path) -> list[str]:
    out = []
    ref = HERE / "drivers" / "cas_reference"
    for driver in ("139", "115", "189pc"):
        src_dir = ref / driver
        if not src_dir.exists():
            continue
        dst_dir = repo / "drivers" / driver
        if not dst_dir.exists():
            out.append(f"SKIP drivers/{driver}: directory not found")
            continue
        for f in src_dir.glob("*.go"):
            dst = dst_dir / f.name
            if dst.exists():
                bak = dst.with_suffix(dst.suffix + ".enhance-bak")
                if not bak.exists():
                    shutil.copy2(dst, bak)
                out.append(f"BAK  {dst.relative_to(repo)} -> {bak.name}")
            shutil.copy2(f, dst)
            out.append(f"CAS  {dst.relative_to(repo)} overwritten (review!)")
    return out


def main() -> int:
    p = argparse.ArgumentParser()
    p.add_argument("repo", nargs="?", default=str(HERE.parent.parent), help="OpenList repo root")
    p.add_argument("--with-cas", action="store_true", help="also overwrite CAS driver files")
    args = p.parse_args()
    repo = Path(args.repo).resolve()
    if not (repo / "go.mod").exists():
        print(f"ERROR: {repo} does not look like an OpenList checkout (no go.mod)", file=sys.stderr)
        return 1

    print(f"repo: {repo}")
    src = HERE / "drivers" / "guangyapan"
    dst = repo / "drivers" / "guangyapan"
    if dst.exists():
        print("SKIP drivers/guangyapan/: upstream already ships this driver (do not downgrade)")
    else:
        n = copy_tree(src, dst)
        print(f"OK   drivers/guangyapan/ ({n} files copied)")
    print(patch_all_go(repo))
    if args.with_cas:
        for line in patch_cas(repo):
            print(line)
    else:
        print("SKIP CAS files (use --with-cas to enable, review diff first)")
    print("\nNext: go build ./... && go test ./drivers/...")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
