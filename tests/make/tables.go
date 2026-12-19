package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// reference is a tests/sources file: what a reference reader read from each file of tests/data.
type reference struct {
	Files map[string]struct {
		Source string            `json:"source"`
		Schema []m               `json:"schema"`
		Rows   [][]*string       `json:"rows"`
	} `json:"files"`
}

func readReference(name string) (reference, error) {
	var r reference
	b, err := os.ReadFile(filepath.Join("tests", "sources", name))
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

func formatOf(name string) string {
	switch {
	case strings.HasSuffix(name, ".parquet"):
		return "parquet"
	case strings.HasSuffix(name, ".avro"):
		return "avro"
	case strings.HasSuffix(name, ".stream"):
		return "arrow_stream"
	}
	return "arrow"
}

func rowsOf(rows [][]*string) [][]any {
	out := make([][]any, len(rows))
	for i, r := range rows {
		out[i] = make([]any, len(r))
		for j, c := range r {
			if c != nil {
				out[i][j] = *c
			}
		}
	}
	return out
}

func names(schema []m) []string {
	out := make([]string, len(schema))
	for i, f := range schema {
		out[i] = f["name"].(string)
	}
	return out
}

// tableCases read every file of tests/data and compare with what pyarrow 26.0.1 and fastavro 1.14.0 read from it
// (tests/sources/reference.py); the file's own facts (metadata, codec, writer, row groups) are echoed.
func tableCases() ([]m, error) {
	var out []m
	for _, src := range []string{"pyarrow-read-table.json", "fastavro-read-table.json"} {
		ref, err := readReference(src)
		if err != nil {
			return nil, err
		}
		files := make([]string, 0, len(ref.Files))
		for f := range ref.Files {
			files = append(files, f)
		}
		sort.Strings(files)
		for _, name := range files {
			f := ref.Files[name]
			raw, err := os.ReadFile(filepath.Join("tests", "data", name))
			if err != nil {
				return nil, err
			}
			rows := rowsOf(f.Rows)
			out = append(out, m{"note": name + " as " + src[:strings.Index(src, "-")] + " reads it", "file": b64(raw),
				"valid": true, "problems": []m{}, "problems_count": 0, "format": formatOf(name), "schema": f.Schema,
				"table": m{"columns": names(f.Schema), "rows": rows}, "records": len(rows), "more": false})
			if name == "alltypes_plain.parquet" {
				// Two columns in the request's order, rows 3 to 5 of 8.
				sel := []int{9, 0}
				var schema []m
				for _, k := range sel {
					schema = append(schema, f.Schema[k])
				}
				var win [][]any
				for _, r := range rows[2:5] {
					win = append(win, []any{r[9], r[0]})
				}
				out = append(out, m{"note": name + ": two columns and rows 3 to 5", "params": m{"columns": []string{"string_col", "id", "nope"}, "rows": m{"first": 3, "count": 3}},
					"file": b64(raw), "valid": true, "problems": []m{{"code": "unknown_column"}}, "problems_count": 1, "format": "parquet",
					"schema": schema, "table": m{"columns": []string{"string_col", "id"}, "rows": win}, "records": 8, "more": true})
			}
		}
	}
	pq, err := os.ReadFile(filepath.Join("tests", "data", "alltypes_plain.parquet"))
	if err != nil {
		return nil, err
	}
	out = append(out,
		m{"note": "not a table file", "file": b64([]byte("id,name\n1,a\n")), "valid": false, "problems": []m{{"code": "not_table"}}},
		m{"note": "a Parquet file cut short keeps its magic but loses its footer", "file": b64(append(append([]byte{}, pq[:len(pq)/2]...), "PAR1"...)),
			"valid": false, "problems": []m{{"code": "malformed"}}, "problems_count": 1, "format": "parquet"},
		m{"note": "not base64", "file": "%%%", "valid": false, "problems": []m{{"code": "not_base64"}}},
	)
	return out, nil
}

// writeTableCases write the same table in every format and codec; the file is echoed (it depends on the writer),
// tests/sources/written.json holds what pyarrow and fastavro read back from it (TestReferenceReadsWrittenFiles).
func writeTableCases() []m {
	schema := writtenSchema()
	table := m{"columns": names(schema), "rows": writtenRows()}
	var out []m
	for _, c := range []struct{ format, codec string }{
		{"parquet", "none"}, {"parquet", "snappy"}, {"parquet", "gzip"}, {"parquet", "zstd"}, {"parquet", "lz4_raw"}, {"parquet", "brotli"},
		{"arrow", "none"}, {"arrow", "lz4"}, {"arrow", "zstd"}, {"arrow_stream", "none"},
		{"avro", "none"}, {"avro", "deflate"}, {"avro", "snappy"}, {"avro", "zstd"},
	} {
		out = append(out, m{"note": c.format + " " + c.codec, "request": m{"format": c.format, "codec": c.codec, "schema": schema,
			"table": table, "row_group_rows": 2}, "valid": true, "problems": []m{}})
	}
	bad := m{"columns": []string{"n", "d"}, "rows": [][]any{{"1", "2024-02-30"}, {nil, "2024-01-01"}, {"x", "2024-01-02"}}}
	out = append(out, m{"note": "cells that do not read as their types and a null that may not be", "request": m{"format": "parquet",
		"schema": []m{{"name": "n", "type": "int32", "nullable": false}, {"name": "d", "type": "date", "nullable": true}}, "table": bad},
		"valid": false, "problems": []m{
			{"code": "type", "row": 1, "column": 2}, {"code": "not_nullable", "row": 2, "column": 1}, {"code": "type", "row": 3, "column": 1},
		}})
	return out
}

func writtenSchema() []m {
	return []m{
		{"name": "id", "type": "int64", "nullable": false},
		{"name": "small", "type": "int16", "nullable": true},
		{"name": "flag", "type": "boolean", "nullable": true},
		{"name": "ratio", "type": "float64", "nullable": true},
		{"name": "amount", "type": "decimal", "nullable": true, "precision": 20, "scale": 4},
		{"name": "name", "type": "string", "nullable": true},
		{"name": "raw", "type": "binary", "nullable": true},
		{"name": "day", "type": "date", "nullable": true},
		{"name": "at", "type": "timestamp", "nullable": true, "unit": "us", "timezone": "UTC"},
		{"name": "local", "type": "timestamp", "nullable": true, "unit": "ms"},
		{"name": "tags", "type": "list", "nullable": true, "item": m{"name": "element", "type": "string", "nullable": true}},
		{"name": "attrs", "type": "map", "nullable": true, "key": m{"name": "key", "type": "string", "nullable": false},
			"value": m{"name": "value", "type": "int32", "nullable": true}},
		{"name": "point", "type": "struct", "nullable": true, "fields": []m{
			{"name": "x", "type": "float32", "nullable": false}, {"name": "label", "type": "string", "nullable": true}}},
	}
}

func writtenRows() [][]any {
	return [][]any{
		{"1", "-32768", "true", "0.1", "12345678901234.5678", "Grüße 日本", "AAEC/w==", "2024-02-29", "2024-02-29T12:34:56.789012Z", "1999-12-31T23:59:59.999",
			`["a",null,"c"]`, `[["k","1"],["z",null]]`, `{"x":"1.5","label":"p"}`},
		{"2", nil, "false", "NaN", "-0.0001", "", "", "1970-01-01", "1969-12-31T23:59:59.999999Z", "1970-01-01T00:00:00.000", `[]`, `[]`, `{"x":"-0","label":null}`},
		{"3", "32767", nil, "-Infinity", nil, nil, nil, nil, nil, nil, nil, nil, nil},
	}
}

