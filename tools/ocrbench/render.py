"""Copy sample PDFs and photos into a local cache; render every PDF page to PNG.

Usage: python render.py <source_dir> <cache_dir> [--dpi 300]

Writes <cache_dir>/pdf/<sha256>.pdf, <cache_dir>/pages/<sha12>-pNN.png and
<cache_dir>/manifest.json (one entry per page with its source path). An image
file (a phone photo) is one page, copied as it is, EXIF included, so that the
engines get what the pipeline would get. A run adds to the manifest of earlier
runs: pages of another source folder stay in it.
"""
import argparse
import hashlib
import json
import shutil
from pathlib import Path

import pymupdf

IMAGES = {".jpg", ".jpeg", ".png", ".webp", ".tif", ".tiff", ".bmp"}


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("source")
    ap.add_argument("cache")
    ap.add_argument("--dpi", type=int, default=300)
    args = ap.parse_args()

    src, cache = Path(args.source), Path(args.cache)
    (cache / "pdf").mkdir(parents=True, exist_ok=True)
    (cache / "pages").mkdir(parents=True, exist_ok=True)

    mf = cache / "manifest.json"
    old = json.loads(mf.read_text(encoding="utf-8")) if mf.exists() else []
    manifest = []
    for path in sorted(p for p in src.rglob("*") if p.suffix.lower() in IMAGES):
        sha = hashlib.sha256(path.read_bytes()).hexdigest()
        out = cache / "pages" / f"{sha[:12]}-p01{path.suffix.lower()}"
        if not out.exists():
            shutil.copyfile(path, out)
        manifest.append({
            "page_id": out.stem,
            "sha256": sha,
            "page": 1,
            "pages": 1,
            "source": str(path.relative_to(src)).replace("\\", "/"),
            "image": out.name,
            "photo": True,
        })
        print(f"{path.relative_to(src)}: photo")
    for path in sorted(src.rglob("*.pdf")):
        data = path.read_bytes()
        sha = hashlib.sha256(data).hexdigest()
        local = cache / "pdf" / f"{sha}.pdf"
        if not local.exists():
            shutil.copyfile(path, local)
        doc = pymupdf.open(local)
        for i, page in enumerate(doc, start=1):
            out = cache / "pages" / f"{sha[:12]}-p{i:02d}.png"
            if not out.exists():
                page.get_pixmap(dpi=args.dpi, colorspace=pymupdf.csGRAY).save(out)
            manifest.append({
                "page_id": out.stem,
                "sha256": sha,
                "page": i,
                "pages": doc.page_count,
                "source": str(path.relative_to(src)).replace("\\", "/"),
                "image": out.name,
            })
        print(f"{path.relative_to(src)}: {doc.page_count} pages")
    seen = {e["page_id"] for e in manifest}
    manifest = [e for e in old if e["page_id"] not in seen] + manifest
    mf.write_text(
        json.dumps(manifest, ensure_ascii=False, indent=1), encoding="utf-8")
    print(f"total pages: {len(manifest)}")


if __name__ == "__main__":
    main()
