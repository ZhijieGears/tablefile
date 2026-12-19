# The Python candidates of the detection parts, measured natively (launchpad gears/README.md section 2.3, step one):
# clevercsv 0.8.5 and csv.Sniffer of Python 3.14 for 字符集探测's sibling CSV 方言探测, charset-normalizer 3.5.3 and
# chardet 7.7.0 for 字符集探测, on the cases of tests/cases/detect-csv.json. Run from bench/ (bench/native.yaml):
#
#   python -I native/detect.py <candidate> <part>   (Python 3.14, as bench/native.yaml runs it)
#
# It prints, per devkit v0.17.0 gearbench, "value <ns> <cpu-ns> <B>" per sample, "mem <bytes>" when GEARBENCH_MEM=1
# and "cases <passed>/<total>". A case passes as in bench/compare/parts.go: a charset that decodes the file to the
# expected text; the delimiter and the header expected, and the quote when the file quotes a field.
import base64
import codecs
import csv
import io
import json
import os
import sys
import time
import tracemalloc

BOMS = [(b"\xff\xfe\x00\x00", "utf-32-le"), (b"\x00\x00\xfe\xff", "utf-32-be"), (b"\xef\xbb\xbf", "utf-8"),
        (b"\xfe\xff", "utf-16-be"), (b"\xff\xfe", "utf-16-le"), (b"\x84\x31\x95\x33", "gb18030")]

# The WHATWG names of tests/cases/detect-csv.json as Python codecs.
NAMES = {"windows-874": "cp874", "x-mac-cyrillic": "mac_cyrillic", "macintosh": "mac_roman", "IBM866": "cp866",
         "UTF-16LE": "utf-16-le", "UTF-16BE": "utf-16-be"}


def cases():
    with open(os.path.join("..", "tests", "cases", "detect-csv.json"), encoding="utf-8") as f:
        return json.load(f)["cases"]


def strip_bom(b):
    for bom, name in BOMS:
        if b.startswith(bom):
            return b[len(bom):], name
    return b, None


def decode(b, name):
    try:
        return b.decode(NAMES.get(name, name), errors="replace")
    except LookupError:
        return None


def expected_text(c):
    b, bom = strip_bom(base64.b64decode(c["file"]))
    return decode(b, bom or c["encoding"]["name"])


def charset_normalizer(b):
    import charset_normalizer

    r = charset_normalizer.from_bytes(b).best()
    return r.encoding if r else None


def chardet(b):
    import chardet as cd

    return cd.detect(b)["encoding"]


def clevercsv(text):
    import clevercsv as cc

    d = cc.Sniffer().sniff(text)
    try:
        header = cc.Sniffer().has_header(text)
    except Exception:  # noqa: BLE001 # a sample it cannot judge has no header
        header = False
    return (d.delimiter, d.quotechar, d.escapechar, header)


def sniffer(text):
    s = csv.Sniffer()
    try:
        d = s.sniff(text)
    except csv.Error:
        return None
    try:
        header = s.has_header(text)
    except csv.Error:
        header = False
    return (d.delimiter, d.quotechar, d.escapechar or "", header)


def charset_ok(got, c):
    raw = base64.b64decode(c["file"])
    b, bom = strip_bom(raw)
    if bom is not None:
        return got is not None and (codecs.lookup(got).name == codecs.lookup(bom).name or decode(b, got) == decode(b, bom))
    want = c["encoding"]["name"]
    return got is not None and decode(raw, got) == decode(raw, want)


def dialect_ok(got, c):
    if got is None:
        return False
    delim, quote, _, header = got
    want = c["dialect"]
    if delim != want["delimiter"] or bool(header) != c["header"]:
        return False
    text = expected_text(c)
    return (want["quote"] + want["delimiter"]) not in text or quote == want["quote"]


PARTS = {
    "字符集探测": (lambda c: base64.b64decode(c["file"]), charset_ok, {"charset-normalizer": charset_normalizer, "chardet": chardet}),
    "CSV 方言探测": (expected_text, dialect_ok, {"clevercsv": clevercsv, "csv.Sniffer": sniffer}),
}


def bench(candidate, part):
    prepare, ok, cands = PARTS[part]
    run = cands[candidate]
    cs = cases()
    ins = [prepare(c) for c in cs]
    passed = 0
    for c, x in zip(cs, ins):
        try:
            passed += bool(ok(run(x), c))
        except Exception as e:  # noqa: BLE001 # a candidate that cannot run a case fails it
            print(f"{c['note']}: {e}", file=sys.stderr)
    print(f"cases {passed}/{len(cs)}")

    def safe(x):
        try:
            run(x)
        except Exception:  # noqa: BLE001 # counted above as a failed case
            pass

    if os.environ.get("GEARBENCH_MEM") == "1":
        tracemalloc.start()
        before = tracemalloc.get_traced_memory()[0]
        for x in ins:
            safe(x)
        print(f"mem {tracemalloc.get_traced_memory()[0] - before}")
        tracemalloc.stop()
    # Allocations in a pass of their own, as tracing slows every allocation down: the peak per value (Python 3.14
    # tracemalloc).
    tracemalloc.start()
    tracemalloc.reset_peak()
    for x in ins:
        safe(x)
    alloc = tracemalloc.get_traced_memory()[1] // len(ins)
    tracemalloc.stop()
    for _ in range(int(os.environ.get("GEARBENCH_COUNT", "5"))):
        w0, c0 = time.perf_counter_ns(), time.process_time_ns()
        for x in ins:
            safe(x)
        w1, c1 = time.perf_counter_ns(), time.process_time_ns()
        print(f"value {(w1 - w0) // len(ins)} {(c1 - c0) // len(ins)} {alloc}")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit("usage: detect.py <candidate> <part>")
    bench(sys.argv[1], sys.argv[2])
