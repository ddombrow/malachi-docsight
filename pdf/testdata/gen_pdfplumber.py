"""Record pdfplumber's tables (and the paths they come from) as goldens.

For each NAME.pdf under DIR this writes NAME.tables.json: per page, the
lines, rects and curves pdfplumber sees ([kind, x0, top, x1, bottom],
rounded to 0.01, page-relative with y growing down) and the tables
page.find_tables() finds with default settings: bbox and extract() rows.
A file pdfplumber cannot read gets NAME.tables.error.txt instead.

pdfplumber 0.11.11 pins pdfminer.six 20260107, the version gen_pdfminer.py
records, so its characters are the ones docsight already matches:

  venv/bin/pip install pdfplumber==0.11.11
  venv/bin/python -I pdf/testdata/gen_pdfplumber.py DIR [--jobs=N] [--timeout=S] [--force]
"""

import json
import multiprocessing
import pathlib
import signal
import sys

import pdfplumber

PASSWORDS = {"encryption/aes-256-r6.pdf": "usersecret"}
for _n in ["aes-128", "aes-128-m", "aes-256", "aes-256-m", "base", "rc4-40", "rc4-128"]:
    PASSWORDS[f"encryption/{_n}.pdf"] = "foo"


def r(v):
    return round(float(v), 2)


def record(job):
    root, path, timeout = job
    rel = path.relative_to(root).as_posix()
    stem = str(path.with_suffix(""))

    def alarm(signum, frame):
        raise TimeoutError(f"pdfplumber took over {timeout}s")

    if timeout:
        signal.signal(signal.SIGALRM, alarm)
        signal.alarm(timeout)
    try:
        pages = []
        with pdfplumber.open(path, password=PASSWORDS.get(rel, "")) as pdf:
            for page in pdf.pages:
                ox, oy = page.bbox[0], page.bbox[1]
                paths = []
                for kind in ("line", "rect", "curve"):
                    for o in page.objects.get(kind, []):
                        paths.append([kind, r(o["x0"] - ox), r(o["top"] - oy), r(o["x1"] - ox), r(o["bottom"] - oy)])
                tables = []
                for t in page.find_tables():
                    x0, top, x1, bottom = t.bbox
                    tables.append({
                        "bbox": [r(x0 - ox), r(top - oy), r(x1 - ox), r(bottom - oy)],
                        "rows": t.extract(),
                    })
                pages.append({"paths": paths, "tables": tables})
    except Exception as e:  # noqa: BLE001 - recorded, not hidden
        pathlib.Path(stem + ".tables.error.txt").write_text(f"{type(e).__name__}: {e}\n")
        return f"{rel}: error {type(e).__name__}"
    finally:
        if timeout:
            signal.alarm(0)
    with open(stem + ".tables.json", "w", encoding="utf-8", errors="surrogatepass") as f:
        json.dump(pages, f, ensure_ascii=False, separators=(",", ":"))
    n = sum(len(p["tables"]) for p in pages)
    return f"{rel}: {len(pages)} pages, {n} tables"


def main():
    args = [a for a in sys.argv[1:] if not a.startswith("--")]
    opts = dict(a[2:].split("=", 1) for a in sys.argv[1:] if a.startswith("--") and "=" in a)
    root = pathlib.Path(args[0] if args else pathlib.Path(__file__).parent / "pdfminer").resolve()
    jobs = []
    for path in sorted(root.rglob("*.pdf")):
        stem = str(path.with_suffix(""))
        done = [pathlib.Path(stem + ext) for ext in (".tables.json", ".tables.error.txt")]
        if any(p.exists() for p in done):
            if "--force" not in sys.argv:
                continue
            for p in done:
                p.unlink(missing_ok=True)
        jobs.append((root, path, int(opts.get("timeout", 0))))
    with multiprocessing.Pool(int(opts.get("jobs", 1)), maxtasksperchild=1) as pool:
        for line in pool.imap_unordered(record, jobs):
            print(line, flush=True)


if __name__ == "__main__":
    main()
