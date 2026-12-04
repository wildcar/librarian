# ocrbench

OCR bake-off on real scans: renders pages, runs several engines, scores them
against key facts read by eye. Results and the reference live outside the repo
(they contain personal data), in the archive's `_эксперименты/` folder.

```bash
py -3.14 -m venv .venv && .venv/Scripts/pip install pymupdf pillow rapidfuzz mcp uv
.venv/Scripts/uv venv -p 3.12 .venv312 && .venv/Scripts/uv pip install -p .venv312 surya-ocr paddlepaddle paddleocr

C=$LOCALAPPDATA/librarian/ocrbench
.venv/Scripts/python render.py "<source folder>" $C            # pages → PNG, manifest
.venv/Scripts/python run_tesseract.py $C                        # needs tesseract + rus tessdata_best
.venv312/Scripts/python run_paddle.py $C --only <ids>
LLAMA_CPP_BINARY=<llama-server.exe> .venv312/Scripts/python run_surya.py $C --only <ids>
.venv/Scripts/python run_router.py $C --models <id1,id2> --only <ids>   # ROUTER_URL/ROUTER_TOKEN in ../../.env
.venv/Scripts/python score.py $C <reference.json> <out dir>
.venv/Scripts/python split.py $C <split_reference.json> <out dir>      # document boundaries: rules, decide, hybrid, chat
.venv/Scripts/python layers.py $C <split_reference.json> <persons.json> <out dir> --models <ids>   # essential text + de-identified summaries
```

On the server (no `python3-venv`): `uv venv .venv && uv pip install -p .venv pymupdf pillow rapidfuzz mcp`,
then `.venv/bin/python …`.

Phone photos: `render.py` also takes image files (one page each, copied as they are, EXIF
included) and adds them to the manifest of earlier runs. `run_router.py --photos` reads only
them; `--exif` turns a photo by its EXIF orientation first (the Go pipeline does not), output
in `router-<model>+exif`. Pages without a hand-made reference are compared between engines:

```bash
.venv/bin/python compare.py $C <out dir> --base router-google_gemini-4-argon [--photos]
```

It lists, per engine and page, the numbers the base has and the engine lacks and the other
way round (places for a person to look, not errors of either side), plus odd text lengths,
looping and `[?]` counts.

Scoring: a fact scores 1 when found verbatim after normalisation (case, ё,
punctuation, Latin/Cyrillic look-alikes), 0.5 on a fuzzy match (≥ 85), else 0.
