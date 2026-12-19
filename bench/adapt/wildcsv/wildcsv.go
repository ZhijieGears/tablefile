// Package wildcsv detects CSV dialects and reads CSV with Altitud-Studio-S-L-U/wildcsv v0.1.0. Its own decoding knows
// UTF-8, UTF-16 and windows-1252 only, so reading gets the case's charset decoded by gearkit charset (its
// Options.Decode); the table is the header and the records, short records padded with nulls and long ones cut, as
// contract/openapi.yaml readCsv says, and typed columns are not converted (a Gear built on it would add that layer).
package wildcsv

import (
	"bytes"
	"errors"
	"io"
	"strconv"

	"github.com/Altitud-Studio-S-L-U/wildcsv"
	"github.com/ZhijieGears/gearkit/go/charset"
	"golang.org/x/text/transform"

	"github.com/ZhijieGears/tablefile/bench/adapt/own"
	"github.com/ZhijieGears/tablefile/gen"
)

func DetectDialect(in any) any {
	s, _ := in.(string)
	d, err := wildcsv.Detect(bytes.NewReader([]byte(s)), &wildcsv.Options{Encoding: wildcsv.UTF8})
	if err != nil {
		return own.Dialect{}
	}
	out := own.Dialect{Delimiter: string(d.Dialect.Delimiter), Header: d.Header == wildcsv.HeaderPresent, Quote: `"`}
	if d.Dialect.Quote != 0 {
		out.Quote = string(d.Dialect.Quote)
	}
	if d.Dialect.Escape != 0 {
		out.Escape = string(d.Dialect.Escape)
	}
	return out
}

type ReadInput struct {
	file    []byte
	enc     charset.Encoding
	dialect wildcsv.Dialect
	header  bool
	first   int64
	count   int64
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func rune1(s string) rune {
	for _, r := range s {
		return r
	}
	return 0
}

func PrepareRead(c map[string]any) any {
	enc, _ := c["encoding"].(map[string]any)
	d, _ := c["dialect"].(map[string]any)
	h, _ := c["header"].(bool)
	in := ReadInput{
		file: own.File(c), enc: charset.Lookup(str(enc, "name")), header: h, first: 1, count: -1,
		dialect: wildcsv.Dialect{Delimiter: rune1(str(d, "delimiter")), Quote: rune1(str(d, "quote")), Escape: rune1(str(d, "escape"))},
	}
	params, _ := c["params"].(map[string]any)
	if rows, ok := params["rows"].(map[string]any); ok {
		if f, ok := rows["first"].(interface{ Int64() (int64, error) }); ok {
			in.first, _ = f.Int64()
		}
		if n, ok := rows["count"].(interface{ Int64() (int64, error) }); ok {
			in.count, _ = n.Int64()
		}
	}
	return in
}

func Read(in any) any {
	x, _ := in.(ReadInput)
	b := x.file
	if e, n := charset.Sniff(b); e != 0 {
		x.enc, b = e, b[n:]
	}
	dec := func(r io.Reader) io.Reader { return transform.NewReader(r, x.enc.NewDecoder()) }
	r, err := wildcsv.NewReader(bytes.NewReader(b), &wildcsv.Options{Dialect: &x.dialect, Decode: dec, Concurrency: 1})
	if err != nil {
		return nil
	}
	defer func() { _ = r.Close() }()
	t := gen.Table{Rows: gen.Rows{}}
	width := -1
	row := int64(0)
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil
		}
		if len(rec) == 1 && rec[0] == "" {
			continue
		}
		if width < 0 {
			width = len(rec)
			if x.header {
				t.Columns = rec
				continue
			}
		}
		row++
		if row < x.first || x.count >= 0 && row >= x.first+x.count {
			continue
		}
		cells := make([]gen.NilString, width)
		for i := range cells {
			if i < len(rec) {
				cells[i] = gen.NilString{Value: rec[i]}
			} else {
				cells[i] = gen.NilString{Null: true}
			}
		}
		t.Rows = append(t.Rows, cells)
	}
	if t.Columns == nil {
		t.Columns = make([]string, max(width, 0))
	}
	t.Columns = names(t.Columns)
	return t
}

// names gives the header the names of contract/openapi.yaml readCsv: column_N for an empty or absent one, _2, _3 for
// repeats.
func names(cols []string) []string {
	out := make([]string, len(cols))
	taken := map[string]bool{}
	for i, n := range cols {
		name := n
		if name == "" {
			name = "column_" + strconv.Itoa(i+1)
		}
		base := name
		for k := 2; taken[name]; k++ {
			name = base + "_" + strconv.Itoa(k)
		}
		taken[name] = true
		out[i] = name
	}
	return out
}
