"""Record pdfminer.six's view of each PDF in testdata/pdfminer, as goldens.

For each NAME.pdf this writes, next to it:

  NAME.chars.json  every character pdfminer renders, page by page, in the
                   order the content streams draw them: text, bounding box
                   (rounded to 0.01), font name and size. This checks the
                   parser, fonts and interpreter without layout analysis.
  NAME.txt         pdfminer's extract_text with default LAParams, which is
                   what markitdown outputs. This checks layout analysis.

A file pdfminer cannot open gets NAME.error.txt with its exception instead.
Files that already have goldens are skipped unless --force is given.
--jobs=N runs N files at once; --timeout=S gives up on a file after S
seconds (recorded as an error golden, which the tests skip).

Run with the pdfminer.six version named in VERSION:

  python -m venv venv && venv/bin/pip install pdfminer.six==20260107
  venv/bin/python -I pdf/testdata/gen_pdfminer.py [DIR]

DIR defaults to testdata/pdfminer. Pointed at another directory, such as a
local copy of the pdf.js corpus, it records goldens there for the Go tests
to check when DOCSIGHT_PDF_CORPUS names that directory.
"""

import json
import multiprocessing
import pathlib
import signal
import sys

import pdfminer
from pdfminer.converter import PDFPageAggregator
from pdfminer.high_level import extract_text
from pdfminer.layout import LTChar, LTContainer
from pdfminer.pdfinterp import PDFPageInterpreter, PDFResourceManager
from pdfminer.pdfpage import PDFPage

VERSION = "20260107"
ROOT = pathlib.Path(__file__).resolve().parent / "pdfminer"

# The passwords pdfminer's own tests open the encrypted samples with.
PASSWORDS = {
    "encryption/aes-256-r6.pdf": "usersecret",
}
for name in ["aes-128", "aes-128-m", "aes-256", "aes-256-m", "base", "rc4-40", "rc4-128"]:
    PASSWORDS[f"encryption/{name}.pdf"] = "foo"


def chars(path: pathlib.Path, password: str) -> list:
    rsrc = PDFResourceManager()
    device = PDFPageAggregator(rsrc, laparams=None)
    interp = PDFPageInterpreter(rsrc, device)
    pages = []
    with path.open("rb") as f:
        for page in PDFPage.get_pages(f, password=password):
            interp.process_page(page)
            out = []

            def walk(item):
                if isinstance(item, LTChar):
                    out.append([
                        item.get_text(),
                        round(item.x0, 2), round(item.y0, 2),
                        round(item.x1, 2), round(item.y1, 2),
                        item.fontname if isinstance(item.fontname, str) else repr(item.fontname),
                        round(item.size, 2),
                    ])
                elif isinstance(item, LTContainer):
                    for child in item:
                        walk(child)

            walk(device.get_result())
            pages.append(out)
    return pages


def record(job) -> str:
    root, path, timeout = job
    rel = path.relative_to(root).as_posix()
    password = PASSWORDS.get(rel, "")
    stem = path.with_suffix("")

    def alarm(signum, frame):
        raise TimeoutError(f"pdfminer took over {timeout}s")

    if timeout:
        signal.signal(signal.SIGALRM, alarm)
        signal.alarm(timeout)
    try:
        text = extract_text(str(path), password=password)
        pages = chars(path, password)
    except Exception as e:  # noqa: BLE001 - recorded, not hidden
        pathlib.Path(str(stem) + ".error.txt").write_text(f"{type(e).__name__}: {e}\n")
        return f"{rel}: error {type(e).__name__}"
    finally:
        if timeout:
            signal.alarm(0)
    pathlib.Path(str(stem) + ".txt").write_text(text, encoding="utf-8", errors="surrogatepass")
    with open(str(stem) + ".chars.json", "w", encoding="utf-8", errors="surrogatepass") as f:
        f.write("[\n")
        for i, page in enumerate(pages):
            f.write(" [\n")
            f.write(",\n".join("  " + json.dumps(c, ensure_ascii=False) for c in page))
            f.write("\n ]" + ("," if i < len(pages) - 1 else "") + "\n")
        f.write("]\n")
    return f"{rel}: {len(pages)} pages, {sum(map(len, pages))} chars"


def main() -> None:
    root = ROOT
    args = [a for a in sys.argv[1:] if not a.startswith("--")]
    opts = dict(a[2:].split("=", 1) for a in sys.argv[1:] if a.startswith("--") and "=" in a)
    if args:
        root = pathlib.Path(args[0]).resolve()
    if pdfminer.__version__ != VERSION:
        sys.exit(f"want pdfminer.six {VERSION}, have {pdfminer.__version__}")
    timeout = int(opts.get("timeout", 0))
    jobs = []
    for path in sorted(root.rglob("*.pdf")):
        stem = path.with_suffix("")
        done = [pathlib.Path(str(stem) + ext) for ext in (".chars.json", ".txt", ".error.txt")]
        if any(p.exists() for p in done):
            if "--force" not in sys.argv:
                continue
            for p in done:
                p.unlink(missing_ok=True)
        jobs.append((root, path, timeout))
    with multiprocessing.Pool(int(opts.get("jobs", 1)), maxtasksperchild=1) as pool:
        for line in pool.imap_unordered(record, jobs):
            print(line, flush=True)


if __name__ == "__main__":
    main()
