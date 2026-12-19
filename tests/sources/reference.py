# Writes tests/sources/pyarrow-read-table.json and tests/sources/fastavro-read-table.json: what pyarrow 26.0.1 and
# fastavro 1.14.0 read from the files in tests/data; given a directory of the files the Gear writes (behavior_test.go,
# TestReferenceReadsWrittenFiles), tests/sources/written.json: what they read from those. Both as the schema and the canonical cell texts of
# contract/openapi.yaml (info.description), written here independently of the Gear. Run from the repository root
# (tests/sources/reference.sh pins the versions):
#
#   uv run --no-project --python 3.14 --with pyarrow==26.0.1 --with fastavro==1.14.0 --with numpy==2.5.5 --with cramjam==2.15.0 \
#       python -I tests/sources/reference.py
import base64
import datetime
import decimal
import hashlib
import json
import math
import os
import platform
import sys
import uuid

import fastavro
import numpy as np
import pyarrow as pa
import pyarrow.ipc as ipc
import pyarrow.parquet as pq

DATA = "tests/data"
URLS = {
    "parquet": "https://github.com/apache/parquet-testing/tree/master/data",
    "avro": "https://github.com/apache/avro/tree/main/share/test/data",
    "arrow": "https://github.com/apache/arrow-testing/tree/master/data/arrow-ipc-stream/integration/1.0.0-littleendian",
}


def js_number(digits, n, sign):
    # ECMA-262 section 6.1.6.1.20 Number::toString from the shortest digits and the point position n.
    k = len(digits)
    if k <= n <= 21:
        return sign + digits + "0" * (n - k)
    if 0 < n <= 21:
        return sign + digits[:n] + "." + digits[n:]
    if -6 < n <= 0:
        return sign + "0." + "0" * (-n) + digits
    out = sign + digits[0] + ("." + digits[1:] if k > 1 else "")
    return out + ("e+" if n - 1 >= 0 else "e-") + str(abs(n - 1))


def float_text(x, bits):
    if math.isnan(x):
        return "NaN"
    if math.isinf(x):
        return "Infinity" if x > 0 else "-Infinity"
    if x == 0:
        return "-0" if math.copysign(1, x) < 0 else "0"
    if bits == 64:
        s = np.format_float_scientific(np.float64(x), unique=True, trim="-")
    else:
        s = np.format_float_scientific(np.float32(x) if bits == 32 else np.float16(x), unique=True, trim="-")
    sign = ""
    if s.startswith("-"):
        sign, s = "-", s[1:]
    mant, exp = s.split("e")
    digits = mant.replace(".", "").rstrip("0") or "0"
    return js_number(digits, int(exp) + 1, sign)


def date_text(days):
    d = datetime.date(1970, 1, 1) + datetime.timedelta(days=days)
    return d.isoformat()


DIGITS = {"s": 0, "ms": 3, "us": 6, "ns": 9}
PER = {"s": 1, "ms": 1000, "us": 10**6, "ns": 10**9}


def time_text(v, unit):
    sec, frac = divmod(v, PER[unit])
    out = "%02d:%02d:%02d" % (sec // 3600, sec // 60 % 60, sec % 60)
    if DIGITS[unit]:
        out += "." + str(frac).rjust(DIGITS[unit], "0")
    return out


def timestamp_text(v, unit, zoned):
    sec, frac = divmod(v, PER[unit])
    days, s = divmod(sec, 86400)
    return date_text(days) + "T" + time_text(s * PER[unit] + frac, unit) + ("Z" if zoned else "")


def unit_of(t):
    return t.unit


def field_of(f):
    # The contract's Field for an Arrow field.
    t = f.type
    out = {"name": f.name, "type": None, "nullable": f.nullable}
    if pa.types.is_dictionary(t):
        t = t.value_type
    if pa.types.is_null(t):
        out["type"] = "null"
    elif pa.types.is_boolean(t):
        out["type"] = "boolean"
    elif pa.types.is_integer(t):
        out["type"] = ("int" if pa.types.is_signed_integer(t) else "uint") + str(t.bit_width)
    elif pa.types.is_float16(t):
        out["type"] = "float16"
    elif pa.types.is_float32(t):
        out["type"] = "float32"
    elif pa.types.is_float64(t):
        out["type"] = "float64"
    elif pa.types.is_decimal(t):
        out.update(type="decimal", precision=t.precision, scale=t.scale)
    elif pa.types.is_string(t) or pa.types.is_large_string(t) or pa.types.is_string_view(t):
        out["type"] = "string"
    elif pa.types.is_fixed_size_binary(t):
        out.update(type="fixed_binary", width=t.byte_width)
    elif pa.types.is_binary(t) or pa.types.is_large_binary(t) or pa.types.is_binary_view(t):
        out["type"] = "binary"
    elif pa.types.is_date(t):
        out["type"] = "date"
    elif pa.types.is_time(t):
        out.update(type="time", unit=t.unit)
    elif pa.types.is_timestamp(t):
        out.update(type="timestamp", unit=t.unit)
        if t.tz:
            out["timezone"] = t.tz
    elif pa.types.is_duration(t):
        out.update(type="duration", unit=t.unit)
    elif pa.types.is_interval(t):
        out.update(type="interval", unit="ns")
    elif pa.types.is_map(t):
        out.update(type="map", key=field_of(t.key_field), value=field_of(t.item_field))
    elif pa.types.is_list(t) or pa.types.is_large_list(t) or pa.types.is_fixed_size_list(t):
        out.update(type="list", item=field_of(t.value_field))
    elif pa.types.is_struct(t):
        out.update(type="struct", fields=[field_of(t.field(i)) for i in range(t.num_fields)])
    else:
        raise ValueError(str(t))
    return out


def value_of(f, v):
    # The cell value of a Python value pyarrow gives (as_py): a canonical text, or lists and dicts for nesting.
    if v is None:
        return None
    t = f["type"]
    if t == "boolean":
        return "true" if v else "false"
    if t.startswith("int") or t.startswith("uint"):
        return str(v)
    if t in ("float16", "float32", "float64"):
        return float_text(float(v), int(t[5:]))
    if t == "decimal":
        q = decimal.Decimal(1).scaleb(-f["scale"])
        return str(v.quantize(q)) if f["scale"] >= 0 else str(int(v))
    if t == "string":
        return v
    if t in ("binary", "fixed_binary"):
        return base64.b64encode(v).decode()
    if t == "date":
        return v.isoformat()
    if t == "time":
        return v  # replaced by the raw values below
    if t == "list":
        return [value_of(f["item"], x) for x in v]
    if t == "map":
        return [[value_of(f["key"], k), value_of(f["value"], x)] for k, x in v]
    if t == "struct":
        return {c["name"]: value_of(c, v[c["name"]]) for c in f["fields"]}
    raise ValueError(t)


def raw_value(f, arr, i):
    # Times and timestamps from the integers Arrow stores, not from Python's datetime (which stops at microseconds).
    t = f["type"]
    if t == "time":
        width = pa.int32() if pa.types.is_time32(arr.type) else pa.int64()
        return time_text(arr.view(width)[i].as_py(), f["unit"])
    if t == "timestamp":
        return timestamp_text(arr.view(pa.int64())[i].as_py(), f["unit"], "timezone" in f)
    if t == "date":
        if pa.types.is_date32(arr.type):
            return date_text(arr.view(pa.int32())[i].as_py())
        return date_text(arr.view(pa.int64())[i].as_py() // 86400000)
    return None


def json_text(v):
    return json.dumps(v, ensure_ascii=False, separators=(",", ":"))


def cell(f, arr, i):
    if not arr[i].is_valid:
        return None
    if pa.types.is_dictionary(arr.type):
        arr = arr.dictionary_decode()
    if f["type"] in ("time", "timestamp", "date"):
        return raw_value(f, arr, i)
    v = value_of(f, arr[i].as_py())
    if f["type"] in ("list", "map", "struct"):
        return json_text(v)
    return v


def table_of(t):
    fields = [field_of(t.schema.field(i)) for i in range(t.num_columns)]
    rows = []
    cols = [t.column(i).combine_chunks() for i in range(t.num_columns)]
    for r in range(t.num_rows):
        rows.append([cell(fields[c], cols[c], r) for c in range(t.num_columns)])
    return fields, rows


def sha(path):
    with open(path, "rb") as f:
        return hashlib.sha256(f.read()).hexdigest()


def avro_field(name, s, named):
    # The contract's Field for an Avro schema as fastavro parses it.
    nullable = False
    if isinstance(s, list):
        rest = [b for b in s if b != "null"]
        nullable = len(rest) < len(s)
        if len(rest) != 1:
            raise ValueError("union")
        s = rest[0]
    if isinstance(s, str) and s in named:
        s = named[s]
    t = s["type"] if isinstance(s, dict) else s
    lt = s.get("logicalType") if isinstance(s, dict) else None
    out = {"name": name, "type": None, "nullable": nullable}
    if t == "record":
        named[s["name"]] = s
        out.update(type="struct", fields=[avro_field(x["name"], x["type"], named) for x in s["fields"]])
    elif t == "int":
        out["type"] = {"date": "date"}.get(lt, "int32")
    elif t == "long":
        out["type"] = "int64"
    elif t == "string":
        out["type"] = "string"
    elif t == "double":
        out["type"] = "float64"
    elif t == "float":
        out["type"] = "float32"
    elif t == "boolean":
        out["type"] = "boolean"
    elif t == "bytes":
        out["type"] = "binary"
    else:
        raise ValueError(t)
    return out


def avro_value(f, v):
    if v is None:
        return None
    t = f["type"]
    if t == "struct":
        return json_text({c["name"]: avro_value(c, v[c["name"]]) for c in f["fields"]})
    if t in ("int32", "int64"):
        return str(v)
    if t in ("float32", "float64"):
        return float_text(v, int(t[5:]))
    if t == "boolean":
        return "true" if v else "false"
    if t == "binary":
        return base64.b64encode(v).decode()
    if t == "date":
        return v.isoformat()
    return v


def avro_rows(path):
    with open(path, "rb") as f:
        rd = fastavro.reader(f)
        fields = [avro_any(x["name"], x["type"]) for x in rd.writer_schema["fields"]]
        return [[avro_cell(fi, rec[fi[0]]) for fi in fields] for rec in rd]


def avro_any(name, s):
    return (name, s)


def avro_cell(fi, v):
    # The written schema's cells (tests/make/tables.go writtenSchema) from fastavro's Python values.
    name, s = fi
    if v is None:
        return None
    if isinstance(s, list):
        s = [b for b in s if b != "null"][0]
    lt = s.get("logicalType") if isinstance(s, dict) else None
    t = s["type"] if isinstance(s, dict) else s
    if lt == "decimal":
        return str(v.quantize(decimal.Decimal(1).scaleb(-s["scale"])))
    if lt == "date":
        return v.isoformat()
    if lt in ("timestamp-micros", "timestamp-millis"):
        unit = "us" if lt.endswith("micros") else "ms"
        delta = v - datetime.datetime(1970, 1, 1, tzinfo=datetime.timezone.utc)
        micros = (delta.days * 86400 + delta.seconds) * 10**6 + delta.microseconds
        return timestamp_text(micros if unit == "us" else micros // 1000, unit, True)
    if lt in ("local-timestamp-micros", "local-timestamp-millis"):
        unit = "us" if lt.endswith("micros") else "ms"
        delta = v - datetime.datetime(1970, 1, 1)
        micros = (delta.days * 86400 + delta.seconds) * 10**6 + delta.microseconds
        return timestamp_text(micros if unit == "us" else micros // 1000, unit, False)
    if t == "boolean":
        return "true" if v else "false"
    if t in ("int", "long"):
        return str(v)
    if t in ("float", "double"):
        return float_text(v, 32 if t == "float" else 64)
    if t == "bytes":
        return base64.b64encode(v).decode()
    if t == "string":
        return v
    return json_text(avro_json(s, v))


def avro_json(s, v):
    if v is None:
        return None
    if isinstance(s, list):
        s = [b for b in s if b != "null"][0]
    t = s["type"] if isinstance(s, dict) else s
    if t == "array":
        return [avro_json(s["items"], x) for x in v]
    if t == "map":
        return [[k, avro_json(s["values"], x)] for k, x in sorted(v.items())]
    if t == "record":
        return {f["name"]: avro_json(f["type"], v[f["name"]]) for f in s["fields"]}
    if t == "float":
        return float_text(v, 32)
    if t == "double":
        return float_text(v, 64)
    if t in ("int", "long"):
        return str(v)
    return v


def written(directory):
    out = {"reference": {"name": "pyarrow", "version": pa.__version__, "runtime": "Python " + platform.python_version(),
                         "settings": "Parquet and Arrow with pyarrow; Avro with fastavro " + fastavro.__version__},
           "files": {}}
    for name in sorted(os.listdir(directory)):
        path = os.path.join(directory, name)
        if name.endswith(".avro"):
            rows = avro_rows(path)
        elif name.endswith(".parquet"):
            rows = table_of(pq.read_table(path))[1]
        elif name.endswith(".arrow"):
            rows = table_of(ipc.open_file(path).read_all())[1]
        else:
            rows = table_of(ipc.open_stream(path).read_all())[1]
        out["files"][name] = {"rows": rows}
    with open("tests/sources/written.json", "w", encoding="utf-8") as f:
        json.dump(out, f, ensure_ascii=False, indent=1)
        f.write("\n")


def main():
    if len(sys.argv) == 2:
        written(sys.argv[1])
        return
    runtime = "Python " + platform.python_version()
    arrow = {"reference": {"name": "pyarrow", "version": pa.__version__, "runtime": runtime,
                           "settings": "pyarrow.parquet.read_table, pyarrow.ipc.open_file and open_stream; to_table"},
             "files": {}}
    avro = {"reference": {"name": "fastavro", "version": fastavro.__version__, "runtime": runtime,
                          "settings": "fastavro.reader"}, "files": {}}
    for name in sorted(os.listdir(DATA)):
        path = os.path.join(DATA, name)
        if name.endswith(".parquet"):
            t, src = pq.read_table(path), URLS["parquet"]
        elif name.endswith(".arrow_file"):
            t, src = ipc.open_file(path).read_all(), URLS["arrow"]
        elif name.endswith(".stream"):
            t, src = ipc.open_stream(path).read_all(), URLS["arrow"]
        elif name.endswith(".avro"):
            with open(path, "rb") as f:
                rd = fastavro.reader(f)
                schema = rd.writer_schema
                fields = [avro_field(x["name"], x["type"], {}) for x in schema["fields"]]
                rows = [[avro_value(fi, rec[fi["name"]]) for fi in fields] for rec in rd]
            avro["files"][name] = {"source": URLS["avro"] + "/" + name, "sha256": sha(path), "schema": fields, "rows": rows}
            continue
        else:
            continue
        try:
            fields, rows = table_of(t)
        except ValueError as e:
            print(name, "skipped:", e, file=sys.stderr)
            continue
        arrow["files"][name] = {"source": src + "/" + name, "sha256": sha(path), "schema": fields, "rows": rows}
    for out, doc in (("tests/sources/pyarrow-read-table.json", arrow), ("tests/sources/fastavro-read-table.json", avro)):
        with open(out, "w", encoding="utf-8") as f:
            json.dump(doc, f, ensure_ascii=False, indent=1)
            f.write("\n")


if __name__ == "__main__":
    main()
