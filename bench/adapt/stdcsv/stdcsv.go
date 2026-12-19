// Package stdcsv reads and writes CSV with Go's encoding/csv (Go 1.27.5), the reference reader most Go code uses:
// one delimiter, the double quote only, quotes doubled, LazyQuotes for stray quotes; no other quote, no escape, no
// charset, no types. Cases outside that fail.
package stdcsv

import (
	"bytes"
	"encoding/base64"
	"encoding/csv"
	"errors"
	"io"

	"github.com/ZhijieGears/tablefile/gen"
)

type ReadInput struct {
	file   []byte
	comma  rune
	header bool
	ok     bool
}

func PrepareRead(c map[string]any) any {
	s, _ := c["file"].(string)
	b, _ := base64.StdEncoding.DecodeString(s)
	d, _ := c["dialect"].(map[string]any)
	delim, _ := d["delimiter"].(string)
	q, _ := d["quote"].(string)
	e, _ := d["escape"].(string)
	h, _ := c["header"].(bool)
	in := ReadInput{file: b, header: h, ok: len(delim) == 1 && q == `"` && e == ""}
	if len(delim) == 1 {
		in.comma = rune(delim[0])
	}
	return in
}

func Read(in any) any {
	x, _ := in.(ReadInput)
	if !x.ok {
		return nil
	}
	r := csv.NewReader(bytes.NewReader(x.file))
	r.Comma = x.comma
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	var recs [][]string
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil
		}
		recs = append(recs, rec)
	}
	t := gen.Table{Rows: gen.Rows{}}
	if x.header && len(recs) > 0 {
		t.Columns, recs = recs[0], recs[1:]
	}
	for _, rec := range recs {
		row := make([]gen.NilString, len(rec))
		for i, f := range rec {
			row[i] = gen.NilString{Value: f}
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

type WriteInput struct {
	t    gen.Table
	crlf bool
	ok   bool
}

func PrepareWrite(c map[string]any) any {
	r, _ := c["request"].(map[string]any)
	tb, _ := r["table"].(map[string]any)
	cols, _ := tb["columns"].([]any)
	rows, _ := tb["rows"].([]any)
	in := WriteInput{crlf: true, ok: len(r) == 1}
	for _, c := range cols {
		s, _ := c.(string)
		in.t.Columns = append(in.t.Columns, s)
	}
	for _, row := range rows {
		cells, _ := row.([]any)
		var out []gen.NilString
		for _, c := range cells {
			s, ok := c.(string)
			out = append(out, gen.NilString{Value: s, Null: !ok})
		}
		in.t.Rows = append(in.t.Rows, out)
	}
	return in
}

func Write(in any) any {
	x, _ := in.(WriteInput)
	if !x.ok {
		return nil
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.UseCRLF = x.crlf
	_ = w.Write(x.t.Columns)
	for _, r := range x.t.Rows {
		rec := make([]string, len(r))
		for i, c := range r {
			rec[i] = c.Value
		}
		_ = w.Write(rec)
	}
	w.Flush()
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}
