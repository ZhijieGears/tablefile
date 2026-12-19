// Package own calls this Gear's operations in process. Prepare functions turn a case into the request once, outside
// the timing (devkit v0.17.0 README, bench/); the Run functions only call the operation.
package own

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"unicode/utf8"

	"github.com/ZhijieGears/gearkit/go/charset"
	"golang.org/x/text/transform"

	"github.com/ZhijieGears/tablefile/gen"
	"github.com/ZhijieGears/tablefile/ops"
)

var limits = ops.DefaultLimits()

func File(c map[string]any) []byte {
	s, _ := c["file"].(string)
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

func PrepareBytes(c map[string]any) any { return File(c) }

func Charset(in any) any {
	b, _ := in.([]byte)
	return ops.DetectCharset(b, limits)
}

func Text(c map[string]any) any {
	b := File(c)
	enc, _ := c["encoding"].(map[string]any)
	name, _ := enc["name"].(string)
	e := charset.Lookup(name)
	if e2, n := charset.Sniff(b); e2 != 0 {
		e, b = e2, b[n:]
	}
	if e == charset.UTF8 && utf8.Valid(b) {
		return string(b)
	}
	out, _, err := transform.Bytes(e.NewDecoder(), b)
	if err != nil {
		panic(err)
	}
	return string(out)
}

type Dialect struct {
	Delimiter, Quote, Escape string
	Header                   bool
}

func DetectDialect(in any) any {
	s, _ := in.(string)
	d, q, e, h := ops.DetectDialect(s)
	return Dialect{Delimiter: d, Quote: q, Escape: e, Header: h}
}

func decode[R any](c map[string]any, field string) *R {
	var src any = c
	if field != "" {
		src = c[field]
	}
	b, err := json.Marshal(src)
	if err != nil {
		panic(err)
	}
	r := new(R)
	if err := json.Unmarshal(b, r); err != nil {
		panic(err)
	}
	return r
}

func PrepareReadCSV(c map[string]any) any {
	params, _ := c["params"].(map[string]any)
	req := map[string]any{"files": []any{c["file"]}}
	for k, v := range params {
		req[k] = v
	}
	b, _ := json.Marshal(req)
	var r gen.ReadCsvRequest
	if err := r.UnmarshalJSON(b); err != nil {
		panic(err)
	}
	return &r
}

func ReadCSV(in any) any {
	req, _ := in.(*gen.ReadCsvRequest)
	r, err := ops.ReadCSV(context.Background(), req.Files[0], req, limits)
	if err != nil {
		panic(err)
	}
	return r
}

func PrepareWriteCSV(c map[string]any) any {
	b, _ := json.Marshal(c["request"])
	var r gen.WriteCsvRequest
	if err := r.UnmarshalJSON(b); err != nil {
		panic(err)
	}
	return &r
}

func WriteCSV(in any) any {
	req, _ := in.(*gen.WriteCsvRequest)
	r, err := ops.WriteCSV(context.Background(), req, limits)
	if err != nil {
		panic(err)
	}
	return r
}

func PrepareReadTable(c map[string]any) any {
	params, _ := c["params"].(map[string]any)
	req := map[string]any{"files": []any{c["file"]}}
	for k, v := range params {
		req[k] = v
	}
	b, _ := json.Marshal(req)
	var r gen.ReadTableRequest
	if err := r.UnmarshalJSON(b); err != nil {
		panic(err)
	}
	return &r
}

func ReadTable(in any) any {
	req, _ := in.(*gen.ReadTableRequest)
	r, err := ops.ReadTable(context.Background(), req.Files[0], req, limits)
	if err != nil {
		panic(err)
	}
	return r
}

func PrepareWriteTable(c map[string]any) any {
	b, _ := json.Marshal(c["request"])
	var r gen.WriteTableRequest
	if err := r.UnmarshalJSON(b); err != nil {
		panic(err)
	}
	return &r
}

func RoundTrip(in any) any {
	req, _ := in.(*gen.WriteTableRequest)
	w, err := ops.WriteTable(context.Background(), req, limits)
	if err != nil || !w.Valid {
		panic(err)
	}
	r, err := ops.ReadTable(context.Background(), gen.File(w.File.Value), &gen.ReadTableRequest{}, limits)
	if err != nil {
		panic(err)
	}
	return r.Table.Value.Rows
}
