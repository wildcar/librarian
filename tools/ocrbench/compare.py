"""Compare engines page by page without a hand-made reference.

Usage: python compare.py <cache_dir> <out_dir> --base <engine dir> [--photos]

For pages nobody has read by eye (phone photos) the engines are compared with
each other. The numbers on a page are what a wrong reading hurts most, so for
every engine and page the script lists the numbers the base engine has and the
engine lacks, and the numbers the engine has and the base lacks. A disagreement
is not an error of either side: it is a place for a person to look at the page.
It also reports the signs of a reading gone wrong: a text much shorter or
longer than the base's, a line repeated many times (a model looping), and how
many words the engine gave up on ([?]).

Writes compare.json and compare.md into out_dir.
"""
import argparse
import json
import re
from collections import Counter
from pathlib import Path

NUMBER = re.compile(r"\d+(?:[.,:/\-]\d+)*")


def numbers(text: str) -> Counter:
    """Numbers of a page as written, with decimal commas and stray dots evened out."""
    out = Counter()
    for m in NUMBER.findall(text):
        m = m.replace(",", ".").strip(".")
        if len(re.sub(r"\D", "", m)) >= 2:  # single digits are list marks and noise
            out[m] += 1
    return out


def loop(text: str) -> int:
    """How many times the most repeated non-trivial line occurs."""
    lines = [ln.strip() for ln in text.splitlines() if len(ln.strip()) >= 12]
    return max(Counter(lines).values(), default=0)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("cache")
    ap.add_argument("out")
    ap.add_argument("--base", required=True, help="engine dir name under <cache>/out")
    ap.add_argument("--photos", action="store_true", help="only the phone photos")
    args = ap.parse_args()

    cache = Path(args.cache)
    manifest = json.loads((cache / "manifest.json").read_text(encoding="utf-8"))
    pages = [e for e in manifest if e.get("photo") or not args.photos]
    base_dir = cache / "out" / args.base
    engines = sorted(p.name for p in (cache / "out").iterdir() if p.is_dir() and p.name != args.base)

    result = {}
    for eng in engines:
        d = cache / "out" / eng
        costs = json.loads((d / "costs.json").read_text()) if (d / "costs.json").exists() else {}
        timings = json.loads((d / "timings.json").read_text()) if (d / "timings.json").exists() else {}
        rows = {}
        for e in pages:
            pid = e["page_id"]
            bf, ef = base_dir / f"{pid}.txt", d / f"{pid}.txt"
            if not bf.exists() or not ef.exists():
                continue
            bt, et = bf.read_text(encoding="utf-8"), ef.read_text(encoding="utf-8")
            bn, en = numbers(bt), numbers(et)
            rows[pid] = {
                "source": e["source"],
                "base_numbers": sum(bn.values()),
                "lacks": sorted((bn - en).elements()),
                "adds": sorted((en - bn).elements()),
                "length": round(len(et) / max(1, len(bt)), 2),
                "loop": loop(et),
                "gave_up": et.count("[?]"),
                "base_gave_up": bt.count("[?]"),
            }
        if not rows:
            continue
        total = sum(r["base_numbers"] for r in rows.values())
        lacks = sum(len(r["lacks"]) for r in rows.values())
        adds = sum(len(r["adds"]) for r in rows.values())
        result[eng] = {
            "pages": len(rows),
            "base_numbers": total,
            "lacks": lacks,
            "adds": adds,
            "agree": round(1 - lacks / max(1, total), 3),
            "odd_length": sorted(p for p, r in rows.items() if r["length"] < 0.7 or r["length"] > 1.4),
            "loops": sorted(p for p, r in rows.items() if r["loop"] >= 5),
            "gave_up": sum(r["gave_up"] for r in rows.values()),
            "base_gave_up": sum(r["base_gave_up"] for r in rows.values()),
            "usd_per_page": round(sum(costs.get(p) or 0 for p in rows) / len(rows), 4),
            "sec_per_page": round(sum(timings.get(p) or 0 for p in rows) / len(rows), 1),
            "rows": rows,
        }

    out = Path(args.out)
    out.mkdir(parents=True, exist_ok=True)
    (out / "compare.json").write_text(json.dumps(result, ensure_ascii=False, indent=1), encoding="utf-8")

    lines = [f"База: {args.base}", "",
             "| Движок | Страниц | Чисел у базы | Нет у движка | Лишние у движка | Совпало | Странная длина | Зацикливание | [?] движок / база | сек/стр | $/стр |",
             "|---|---|---|---|---|---|---|---|---|---|---|"]
    for eng, r in sorted(result.items(), key=lambda kv: -kv[1]["agree"]):
        lines.append(f"| {eng} | {r['pages']} | {r['base_numbers']} | {r['lacks']} | {r['adds']} | {r['agree']:.1%} | "
                     f"{len(r['odd_length'])} | {len(r['loops'])} | {r['gave_up']} / {r['base_gave_up']} | "
                     f"{r['sec_per_page']} | {r['usd_per_page']} |")
    for eng, r in result.items():
        lines += ["", f"## {eng}: где смотреть глазами", ""]
        for pid, row in r["rows"].items():
            if row["lacks"] or row["adds"]:
                lines.append(f"- {pid} ({row['source']}): нет {row['lacks']}; лишние {row['adds']}")
    (out / "compare.md").write_text("\n".join(lines) + "\n", encoding="utf-8")
    print("\n".join(lines[:4 + len(result)]))


if __name__ == "__main__":
    main()
