// Package avrolibs runs the Avro part (write a table as an object container file, read it back as cells) with the Go
// Avro libraries twmb/avro v1.11.0 and linkedin/goavro v2.15.0 (hamba/avro v2.31.0 is left out: govulncheck v1.10.0
// finds GO-2026-5046 to 5048 unfixed in it). Each turns the cells into its Go values, encodes, decodes and turns its values back into cells, as a Gear built on it would; the file goes through
// base64 as in the contract.
package avrolibs

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"time"

	"github.com/linkedin/goavro/v2"
	"github.com/twmb/avro"
	twmbocf "github.com/twmb/avro/ocf"

	"github.com/ZhijieGears/tablefile/gen"
	"github.com/ZhijieGears/tablefile/ops"
)

type Input struct {
	fields []gen.Field
	rows   gen.Rows
	schema string
	codec  string
}

func Prepare(c map[string]any) any {
	b, _ := json.Marshal(c["request"])
	var r gen.WriteTableRequest
	if err := r.UnmarshalJSON(b); err != nil {
		panic(err)
	}
	fields := make([]any, len(r.Schema))
	for i := range r.Schema {
		fields[i] = map[string]any{"name": r.Schema[i].Name, "type": schemaOf(&r.Schema[i], r.Schema[i].Name)}
	}
	s, _ := json.Marshal(map[string]any{"type": "record", "name": "row", "fields": fields})
	return Input{fields: r.Schema, rows: r.Table.Rows, schema: string(s), codec: string(r.Codec.Or("none"))}
}

func schemaOf(f *gen.Field, path string) any {
	var t any
	logical := func(base, lt string) any { return map[string]any{"type": base, "logicalType": lt} }
	switch f.Type {
	case "boolean":
		t = "boolean"
	case "int8", "int16", "int32":
		t = "int"
	case "int64":
		t = "long"
	case "float32":
		t = "float"
	case "float64":
		t = "double"
	case "string":
		t = "string"
	case "binary":
		t = "bytes"
	case "decimal":
		t = map[string]any{"type": "bytes", "logicalType": "decimal", "precision": f.Precision.Or(38), "scale": f.Scale.Or(0)}
	case "date":
		t = logical("int", "date")
	case "timestamp":
		unit := map[string]string{"ms": "millis", "us": "micros"}[string(f.Unit.Or("us"))]
		if f.Timezone.Set {
			t = logical("long", "timestamp-"+unit)
		} else {
			t = logical("long", "local-timestamp-"+unit)
		}
	case "list":
		t = map[string]any{"type": "array", "items": schemaOf(f.Item, path+"_item")}
	case "map":
		t = map[string]any{"type": "map", "values": schemaOf(f.Value, path+"_value")}
	case "struct":
		var fs []any
		for i := range f.Fields {
			fs = append(fs, map[string]any{"name": f.Fields[i].Name, "type": schemaOf(&f.Fields[i], path+"_"+f.Fields[i].Name)})
		}
		t = map[string]any{"type": "record", "name": path, "fields": fs}
	default:
		panic("no Avro type for " + string(f.Type))
	}
	if f.Nullable {
		return []any{"null", t}
	}
	return t
}

func native(f *gen.Field, v any, union func(f *gen.Field, x any) any, record func(names []string, vals []any) any) (any, error) {
	if v == nil {
		return nil, nil
	}
	var out any
	var err error
	switch f.Type {
	case "list":
		items, _ := v.([]any)
		l := make([]any, len(items))
		for i, it := range items {
			if l[i], err = native(f.Item, it, union, record); err != nil {
				return nil, err
			}
		}
		out = l
	case "map":
		items, _ := v.([]any)
		mm := map[string]any{}
		for _, it := range items {
			kv, _ := it.([2]any)
			k, _ := kv[0].(string)
			if mm[k], err = native(f.Value, kv[1], union, record); err != nil {
				return nil, err
			}
		}
		out = mm
	case "struct":
		fs, _ := v.([]any)
		names := make([]string, len(fs))
		vals := make([]any, len(fs))
		for i := range fs {
			names[i] = f.Fields[i].Name
			if vals[i], err = native(&f.Fields[i], fs[i], union, record); err != nil {
				return nil, err
			}
		}
		out = record(names, vals)
	default:
		s, _ := v.(string)
		out, err = scalar(f, s)
	}
	if err != nil {
		return nil, err
	}
	if f.Nullable {
		return union(f, out), nil
	}
	return out, nil
}

func scalar(f *gen.Field, s string) (any, error) {
	switch f.Type {
	case "boolean":
		return strconv.ParseBool(s)
	case "int8", "int16", "int32":
		n, err := strconv.ParseInt(s, 10, 32)
		return int32(n), err
	case "int64":
		return strconv.ParseInt(s, 10, 64)
	case "float32":
		x, err := parseFloat(s, 32)
		return float32(x), err
	case "float64":
		return parseFloat(s, 64)
	case "string":
		return s, nil
	case "binary":
		return base64.StdEncoding.DecodeString(s)
	case "decimal":
		u, err := ops.ParseDecimal(f, s)
		if err != nil {
			return nil, err
		}
		return new(big.Rat).SetFrac(u, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(f.Scale.Or(0))), nil)), nil
	case "date":
		d, err := ops.ParseDate(s)
		return time.Unix(int64(d)*86400, 0).UTC(), err
	case "timestamp":
		v, err := ops.ParseTimestamp(f, s)
		if f.Unit.Or("us") == "ms" {
			return time.UnixMilli(v).UTC(), err
		}
		return time.UnixMicro(v).UTC(), err
	}
	return nil, fmt.Errorf("no Go value for %s", f.Type)
}

func parseFloat(s string, bits int) (float64, error) {
	switch s {
	case "NaN", "Infinity", "-Infinity":
		return strconv.ParseFloat(s, bits)
	}
	return strconv.ParseFloat(s, bits)
}

func cell(f *gen.Field, v any, tagged bool) any {
	if m, ok := v.(map[string]any); ok && tagged && f.Nullable && len(m) == 1 {
		for _, x := range m {
			v = x
		}
	}
	if v == nil {
		return nil
	}
	switch f.Type {
	case "list":
		items, _ := v.([]any)
		out := make([]any, len(items))
		for i, it := range items {
			out[i] = cell(f.Item, it, tagged)
		}
		return out
	case "map":
		mm, _ := v.(map[string]any)
		keys := make([]string, 0, len(mm))
		for k := range mm {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]any, len(keys))
		for i, k := range keys {
			out[i] = [2]any{k, cell(f.Value, mm[k], tagged)}
		}
		return out
	case "struct":
		out := make([]any, len(f.Fields))
		switch x := v.(type) {
		case map[string]any:
			for i := range f.Fields {
				out[i] = cell(&f.Fields[i], x[f.Fields[i].Name], tagged)
			}
		case []any:
			for i := range f.Fields {
				out[i] = cell(&f.Fields[i], x[i], tagged)
			}
		}
		return out
	}
	switch x := v.(type) {
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case int64:
		return strconv.FormatInt(x, 10)
	case float32:
		return ops.FormatFloat(float64(x), 32)
	case float64:
		return ops.FormatFloat(x, 64)
	case string:
		return x
	case []byte:
		return base64.StdEncoding.EncodeToString(x)
	case *big.Rat:
		r := new(big.Rat).Mul(x, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(f.Scale.Or(0))), nil)))
		return ops.FormatDecimal(r.Num(), f.Scale.Or(0))
	case time.Time:
		if f.Type == "date" {
			return ops.FormatDate(x.Unix() / 86400)
		}
		if !f.Timezone.Set {
			x = time.Date(x.Year(), x.Month(), x.Day(), x.Hour(), x.Minute(), x.Second(), x.Nanosecond(), time.UTC)
		}
		if f.Unit.Or("us") == "ms" {
			return ops.FormatTimestamp(x.UnixMilli(), "ms", f.Timezone.Set)
		}
		return ops.FormatTimestamp(x.UnixMicro(), "us", f.Timezone.Set)
	}
	return fmt.Sprint(v)
}

func rowsOf(in Input, tagged bool, values func(i int) []any) gen.Rows {
	out := make(gen.Rows, len(in.rows))
	for i := range out {
		vs := values(i)
		out[i] = make([]gen.NilString, len(in.fields))
		for c := range in.fields {
			out[i][c] = ops.CellOf(&in.fields[c], cell(&in.fields[c], vs[c], tagged))
		}
	}
	return out
}

func valuesOf(in Input, union func(f *gen.Field, x any) any, record func([]string, []any) any) [][]any {
	out := make([][]any, len(in.rows))
	for i, r := range in.rows {
		out[i] = make([]any, len(r))
		for c := range r {
			v, err := ops.ValueOf(&in.fields[c], r[c])
			if err != nil {
				panic(err)
			}
			if out[i][c], err = native(&in.fields[c], v, union, record); err != nil {
				panic(err)
			}
		}
	}
	return out
}

func bare(_ *gen.Field, x any) any { return x }

func arrayRecord(_ []string, vals []any) any { return avro.ArrayRecord(vals) }

func mapRecord(names []string, vals []any) any {
	m := make(map[string]any, len(names))
	for i, n := range names {
		m[n] = vals[i]
	}
	return m
}

// Twmb writes and reads back with twmb/avro v1.11.0.
func Twmb(in any) any {
	x, _ := in.(Input)
	s, err := avro.Parse(x.schema)
	if err != nil {
		panic(err)
	}
	var codec twmbocf.Codec
	switch x.codec {
	case "deflate":
		codec = twmbocf.DeflateCodec(6)
	case "snappy":
		codec = twmbocf.SnappyCodec()
	case "zstd":
		if codec, err = twmbocf.ZstdCodec(nil, nil); err != nil {
			panic(err)
		}
	}
	var buf bytes.Buffer
	var opts []twmbocf.WriterOpt
	if codec != nil {
		opts = append(opts, twmbocf.WithCodec(codec))
	}
	w, err := twmbocf.NewWriter(&buf, s, opts...)
	if err != nil {
		panic(err)
	}
	for _, r := range valuesOf(x, bare, arrayRecord) {
		if err := w.Encode(avro.ArrayRecord(r)); err != nil {
			panic(err)
		}
	}
	if err := w.Close(); err != nil {
		panic(err)
	}
	file, _ := base64.StdEncoding.DecodeString(base64.StdEncoding.EncodeToString(buf.Bytes()))
	rd, err := twmbocf.NewReader(bytes.NewReader(file), twmbocf.WithDecodeOpts(avro.TaggedUnions()))
	if err != nil {
		panic(err)
	}
	var read [][]any
	for {
		var v any
		if err := rd.Decode(&v); err != nil {
			break
		}
		m, _ := v.(map[string]any)
		row := make([]any, len(x.fields))
		for c := range x.fields {
			row[c] = m[x.fields[c].Name]
		}
		read = append(read, row)
	}
	return rowsOf(x, true, func(i int) []any { return read[i] })
}

func names(x Input) []string {
	out := make([]string, len(x.fields))
	for i := range x.fields {
		out[i] = x.fields[i].Name
	}
	return out
}

func goavroUnion(f *gen.Field, v any) any {
	if v == nil {
		return nil
	}
	b := map[string]string{
		"boolean": "boolean", "int8": "int", "int16": "int", "int32": "int", "int64": "long",
		"float32": "float", "float64": "double", "string": "string", "binary": "bytes", "decimal": "bytes.decimal",
		"date": "int.date", "list": "array", "map": "map", "struct": f.Name,
	}[string(f.Type)]
	if f.Type == "timestamp" {
		b = "long.timestamp-micros"
		if f.Unit.Or("us") == "ms" {
			b = "long.timestamp-millis"
		}
		if !f.Timezone.Set {
			b = "long.local-timestamp-" + map[gen.TimeUnit]string{"ms": "millis", "us": "micros"}[f.Unit.Or("us")]
		}
	}
	return map[string]any{b: v}
}

// Goavro writes and reads back with linkedin/goavro v2.15.0.
func Goavro(in any) any {
	x, _ := in.(Input)
	var buf bytes.Buffer
	codec := map[string]string{
		"none": goavro.CompressionNullLabel, "deflate": goavro.CompressionDeflateLabel,
		"snappy": goavro.CompressionSnappyLabel, "zstd": "zstandard",
	}[x.codec]
	w, err := goavro.NewOCFWriter(goavro.OCFConfig{W: &buf, Schema: x.schema, CompressionName: codec})
	if err != nil {
		panic(err)
	}
	var batch []any
	for _, r := range valuesOf(x, goavroUnion, mapRecord) {
		batch = append(batch, mapRecord(names(x), r))
	}
	if err := w.Append(batch); err != nil {
		panic(err)
	}
	file, _ := base64.StdEncoding.DecodeString(base64.StdEncoding.EncodeToString(buf.Bytes()))
	rd, err := goavro.NewOCFReader(bytes.NewReader(file))
	if err != nil {
		panic(err)
	}
	var read [][]any
	for rd.Scan() {
		v, err := rd.Read()
		if err != nil {
			panic(err)
		}
		m, _ := v.(map[string]any)
		row := make([]any, len(x.fields))
		for c := range x.fields {
			row[c] = m[x.fields[c].Name]
		}
		read = append(read, row)
	}
	return rowsOf(x, true, func(i int) []any { return read[i] })
}
