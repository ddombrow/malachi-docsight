"""Generate cmapdata/*.bin from pdfminer.six's predefined CJK CMaps.

The CMaps are Adobe's (cmap-resources, BSD-3-Clause), converted to JSON by
pdfminer.six (MIT). Each output file is zlib-compressed:

  "DSCM1" flags:u8 (bit 0: vertical)
  code runs:  count:u32, then n:u8 code:u32 count:u16 cid:u16
              (count codes of n bytes from code map to consecutive CIDs)
  2 unicode maps, horizontal then vertical, each:
              count:u32, then cid:u16 count:u16 len:u8 utf8[len]
              (count CIDs from cid map to consecutive code points from the
              text's single code point; count is 1 for longer text)

  venv/bin/python -I pdf/font/gen_cmaps.py
"""

import gzip
import json
import pathlib
import shutil
import struct
import zlib

import pdfminer

SRC = pathlib.Path(pdfminer.__file__).parent / "cmap"
OUT = pathlib.Path(__file__).resolve().parent / "cmapdata"


def code_runs(code2cid):
    flat = []

    def walk(node, prefix, depth):
        for k, v in node.items():
            code = (prefix << 8) | int(k)
            if isinstance(v, dict):
                walk(v, code, depth + 1)
            else:
                flat.append((depth + 1, code, v))

    walk(code2cid, 0, 0)
    flat.sort()
    runs = []
    for n, code, cid in flat:
        r = runs[-1] if runs else None
        if r and r[0] == n and r[1] + r[2] == code and r[3] + r[2] == cid and r[2] < 0xFFFF:
            r[2] += 1
        else:
            runs.append([n, code, 1, cid])
    return runs


def unicode_runs(cid2unichr):
    runs = []
    for cid, s in sorted((int(k), v) for k, v in cid2unichr.items()):
        r = runs[-1] if runs else None
        if (len(s) == 1 and r and r[3] is not None and r[0] + r[1] == cid
                and r[3] + r[1] == ord(s) and r[1] < 0xFFFF):
            r[1] += 1
        else:
            runs.append([cid, 1, s, ord(s) if len(s) == 1 else None])
    return runs


def main():
    shutil.rmtree(OUT, ignore_errors=True)
    OUT.mkdir()
    for path in sorted(SRC.glob("*.json.gz")):
        name = path.name[: -len(".json.gz")]
        data = json.load(gzip.open(path, "rt", encoding="utf-8"))
        out = bytearray(b"DSCM1")
        out.append(1 if data.get("IS_VERTICAL") else 0)
        runs = code_runs(data.get("CODE2CID") or {})
        out += struct.pack(">I", len(runs))
        for n, code, count, cid in runs:
            out += struct.pack(">BIHH", n, code, count, cid)
        for key in ("CID2UNICHR_H", "CID2UNICHR_V"):
            uruns = unicode_runs(data.get(key) or {})
            out += struct.pack(">I", len(uruns))
            for cid, count, s, _ in uruns:
                b = s.encode("utf-8", "surrogatepass")
                out += struct.pack(">HHB", cid, count, len(b)) + b
        (OUT / f"{name}.bin").write_bytes(zlib.compress(bytes(out), 9))
    print(f"wrote {len(list(OUT.iterdir()))} files to {OUT}")


if __name__ == "__main__":
    main()
