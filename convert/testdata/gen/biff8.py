"""Write testdata/biff8.xls, a BIFF8 workbook that exercises the hard parts
of reading .xls: a shared string table long enough to split across
CONTINUE records (with strings split mid-way, in both 8- and 16-bit form),
dates, booleans, RK-packed and IEEE numbers, and two sheets.

  venv/bin/pip install xlwt && venv/bin/python -I convert/testdata/gen/biff8.py
"""
import datetime
import pathlib

import xlwt

out = pathlib.Path(__file__).resolve().parent.parent / "biff8.xls"
wb = xlwt.Workbook(encoding="utf-8")
ws = wb.add_sheet("Data")
date = xlwt.easyxf(num_format_str="YYYY-MM-DD")
ws.write(0, 0, "Key")
ws.write(0, 1, "Value")
# 600 distinct strings of ~40 characters: about 24 KB of SST, which must
# break across CONTINUE records. Every third is non-Latin, so some breaks
# fall inside 16-bit strings.
for i in range(600):
    s = f"row-{i:04d}-" + ("ελληνικά-日本語" if i % 3 == 0 else "latin-text-padding") + "-" * (i % 7)
    ws.write(i + 1, 0, s)
    ws.write(i + 1, 1, i * 3 - 100)  # small ints are stored as RK
ws.write(601, 0, "pi")
ws.write(601, 1, 3.14159265358979)
ws.write(602, 0, "when")
ws.write(602, 1, datetime.date(2024, 2, 29), date)
ws.write(603, 0, "flag")
ws.write(603, 1, True)
ws.write(604, 0, "big")
ws.write(604, 1, 12345678.9)
ws2 = wb.add_sheet("Second ✓")
ws2.write(2, 3, "offset cell")
wb.save(str(out))
print("wrote", out)
