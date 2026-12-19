package ops

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"sort"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/parquet-go/parquet-go"
	"github.com/twmb/avro"
	"github.com/twmb/avro/ocf"

	"github.com/ZhijieGears/tablefile/gen"
)

var errNotNullable = errors.New("null in a field that is not nullable")

// window is a request's rows: the first data row (from 1) and how many, -1 for all.
type window struct {
	first, count int64
}

func windowOf(w gen.OptWindow) window {
	if !w.Set {
		return window{first: 1, count: -1}
	}
	return window{first: w.Value.First.Or(1), count: w.Value.Count.Or(-1)}
}

// before says row (from 1) comes before the window; after that it is past it.
func (w window) before(row int64) bool { return row < w.first }

func (w window) after(row int64) bool { return w.count >= 0 && row >= w.first+w.count }

// tableOut collects the rows of a window within the cells limit.
type tableOut struct {
	fields []gen.Field
	rows   gen.Rows
	cells  int64
	l      Limits
	is     *issues
	more   bool
	read   int64
}

// add appends a row; false when the window or the cells limit is full (more is then set).
func (t *tableOut) room(row int64, w window) bool {
	if w.after(row) {
		t.more = true
		return false
	}
	if t.cells+int64(max(len(t.fields), 1)) > t.l.Cells {
		t.is.add(issue(IssueLimit, fmt.Sprintf("cells (%d): the rows from %d on are left out", t.l.Cells, row)))
		t.more = true
		return false
	}
	return true
}

func (t *tableOut) add(row int64, values []any) {
	cells := make([]gen.NilString, len(values))
	for i, v := range values {
		cells[i] = cellOf(&t.fields[i], v)
	}
	t.rows = append(t.rows, cells)
	t.cells += int64(len(values))
	t.read = row
}

func (t *tableOut) result(format gen.TableFormat) gen.ReadTableResult {
	names := make([]string, len(t.fields))
	for i := range t.fields {
		names[i] = t.fields[i].Name
	}
	return gen.ReadTableResult{Valid: true, Format: gen.NewOptTableFormat(format), Schema: t.fields,
		Table: gen.NewOptTable(gen.Table{Columns: names, Rows: t.rows}), More: gen.NewOptBool(t.more),
		Records: gen.NewOptInt64(t.read)}
}

// projection gives the indexes of the top-level columns asked for, in the request's order.
func projection(names []string, asked []string, is *issues) []int {
	if asked == nil {
		out := make([]int, len(names))
		for i := range out {
			out[i] = i
		}
		return out
	}
	var out []int
	for _, a := range asked {
		k := -1
		for i, n := range names {
			if n == a {
				k = i
				break
			}
		}
		if k < 0 {
			is.add(issue(IssueUnknownColumn, a))
			continue
		}
		out = append(out, k)
	}
	return out
}

// tableFormat recognises a table file by its content (the magic numbers of each format's specification).
func tableFormat(b []byte) (gen.TableFormat, bool) {
	switch {
	case len(b) >= 12 && string(b[:4]) == "PAR1" && string(b[len(b)-4:]) == "PAR1":
		return gen.TableFormatParquet, true
	case len(b) >= 12 && string(b[:6]) == arrowMagic:
		return gen.TableFormatArrow, true
	case len(b) >= 4 && string(b[:4]) == avroMagic:
		return gen.TableFormatAvro, true
	case len(b) >= 8 && string(b[:4]) == "\xff\xff\xff\xff":
		// The continuation marker that starts every encapsulated IPC message (Columnar.html, "Encapsulated
		// message format").
		return gen.TableFormatArrowStream, true
	}
	return "", false
}

// ReadTable is readTable for one file.
func ReadTable(ctx context.Context, f gen.File, req *gen.ReadTableRequest, l Limits) (res gen.ReadTableResult, err error) {
	is := newIssues(l.Problems)
	b, bad := fileBytes(f, l)
	if bad != nil {
		return gen.ReadTableResult{Problems: []gen.Issue{*bad}}, nil
	}
	format, ok := tableFormat(b)
	if !ok {
		return gen.ReadTableResult{Problems: []gen.Issue{issue(IssueNotTable, "")}}, nil
	}
	defer func() {
		// The libraries panic on some malformed input (and the budget allocator past decoded_bytes): the file is
		// what is wrong, not the request.
		if r := recover(); r != nil {
			code, detail := IssueMalformed, fmt.Sprint(r)
			if _, ok := r.(budgetError); ok {
				code, detail = IssueLimit, fmt.Sprintf("decoded_bytes (%d)", l.DecodedBytes)
			}
			res, err = gen.ReadTableResult{Format: gen.NewOptTableFormat(format), Problems: []gen.Issue{issue(code, detail)}}, nil
		}
	}()
	t := &tableOut{l: l, is: is}
	w := windowOf(req.Rows)
	switch format {
	case gen.TableFormatParquet:
		res, err = readParquet(ctx, b, req, w, t)
	case gen.TableFormatAvro:
		res, err = readAvro(ctx, b, req, w, t)
	default:
		res, err = readArrow(ctx, b, req, w, t)
	}
	if err != nil {
		if ctx.Err() != nil {
			return gen.ReadTableResult{}, ctx.Err()
		}
		code := IssueMalformed
		if errors.Is(err, errBudget) {
			code, err = IssueLimit, fmt.Errorf("decoded_bytes (%d)", l.DecodedBytes)
		}
		var u unsupported
		if errors.As(err, &u) {
			code = IssueUnsupported
		}
		is.add(issue(code, err.Error()))
		res = gen.ReadTableResult{Format: gen.NewOptTableFormat(format)}
	}
	res.Problems = is.list
	res.ProblemsCount = gen.NewOptInt64(is.count)
	return res, nil
}

// unsupported is a feature of a file the Gear does not read.
type unsupported struct{ error }

func readParquet(ctx context.Context, b []byte, req *gen.ReadTableRequest, w window, t *tableOut) (gen.ReadTableResult, error) {
	f, err := parquet.OpenFile(bytes.NewReader(b), int64(len(b)), parquet.SkipPageIndex(true),
		parquet.SkipBloomFilters(true), parquet.FileCompressionCodecs(boundedCodecs()...))
	if err != nil {
		return gen.ReadTableResult{}, err
	}
	md := f.Metadata()
	if len(md.Schema) == 0 {
		return gen.ReadTableResult{}, errParquet
	}
	sr := &schemaReader{els: md.Schema, l: t.l}
	root, _ := sr.next()
	top, err := sr.children(root, 0, 0, 0)
	if err != nil {
		return gen.ReadTableResult{}, unsupportedIf(err)
	}
	if sr.i != len(md.Schema) || sr.leafs != len(f.Schema().Columns()) {
		return gen.ReadTableResult{}, errParquet
	}
	names := make([]string, len(top))
	for i, p := range top {
		names[i] = p.field.Name
	}
	sel := projection(names, req.Columns, t.is)
	var leaves []int
	for _, k := range sel {
		t.fields = append(t.fields, top[k].field)
		leaves = append(leaves, top[k].leaves...)
	}
	sort.Ints(leaves)
	budget := t.l.DecodedBytes
	a := alive{ctx: ctx}
	vals := make([][]parquet.Value, sr.leafs)
	values := make([]any, len(sel))
	var start int64
	full := false
	for g, rg := range f.RowGroups() {
		n := rg.NumRows()
		if full || n <= 0 || start+n < w.first {
			start += max(n, 0)
			continue
		}
		readers := map[int]*columnRows{}
		skip := max(0, w.first-1-start)
		for _, c := range leaves {
			if g >= len(md.RowGroups) || c >= len(md.RowGroups[g].Columns) {
				return gen.ReadTableResult{}, errParquet
			}
			if err := checkPages(b, &md.RowGroups[g].Columns[c].MetaData, &budget); err != nil {
				return gen.ReadTableResult{}, err
			}
			pages := rg.ColumnChunks()[c].Pages()
			if skip > 0 {
				if err := pages.SeekToRow(skip); err != nil {
					return gen.ReadTableResult{}, err
				}
			}
			readers[c] = &columnRows{pages: pages, buf: make([]parquet.Value, 256)}
		}
		for r := skip; r < n; r++ {
			if err := a.err(); err != nil {
				return gen.ReadTableResult{}, err
			}
			row := start + r + 1
			if !t.room(row, w) {
				full = true
				break
			}
			for _, c := range leaves {
				v, err := readers[c].next()
				if err != nil {
					return gen.ReadTableResult{}, err
				}
				if len(v) == 0 {
					return gen.ReadTableResult{}, errors.New("a column chunk has fewer rows than its row group")
				}
				vals[c] = v
			}
			for i, k := range sel {
				values[i] = top[k].assemble(vals)
			}
			t.add(row, values)
		}
		for _, r := range readers {
			_ = r.pages.Close()
		}
		start += n
	}
	res := t.result(gen.TableFormatParquet)
	res.Records = gen.NewOptInt64(md.NumRows)
	res.RowGroups = gen.NewOptInt(len(md.RowGroups))
	if md.CreatedBy != "" {
		res.CreatedBy = gen.NewOptString(md.CreatedBy)
	}
	if len(md.RowGroups) > 0 && len(md.RowGroups[0].Columns) > 0 {
		res.Codec = gen.NewOptString(codecName(md.RowGroups[0].Columns[0].MetaData.Codec.String()))
	}
	for _, kv := range md.KeyValueMetadata {
		res.Metadata = append(res.Metadata, gen.KeyValue{Key: kv.Key, Value: kv.Value})
	}
	return res, nil
}

func unsupportedIf(err error) error {
	if errors.Is(err, errParquet) {
		return err
	}
	return unsupported{err}
}

// codecName gives the contract's name of a codec.
func codecName(s string) string {
	switch s {
	case "UNCOMPRESSED", "null", "":
		return "none"
	case "SNAPPY":
		return "snappy"
	case "GZIP":
		return "gzip"
	case "BROTLI":
		return "brotli"
	case "LZ4":
		return "lz4"
	case "LZ4_RAW":
		return "lz4_raw"
	case "ZSTD", "zstandard":
		return "zstd"
	}
	return s
}

func readArrow(ctx context.Context, b []byte, req *gen.ReadTableRequest, w window, t *tableOut) (gen.ReadTableResult, error) {
	mem := &budgetAllocator{left: t.l.DecodedBytes}
	src, format, err := openArrow(b, mem)
	if err != nil {
		return gen.ReadTableResult{}, err
	}
	defer src.close()
	all := src.schema.Fields()
	if len(all) > t.l.Fields {
		return gen.ReadTableResult{}, fmt.Errorf("more columns than the fields limit (%d)", t.l.Fields)
	}
	fields := make([]gen.Field, len(all))
	names := make([]string, len(all))
	for i, af := range all {
		g, err := arrowField(af, 1, t.l)
		if err != nil {
			return gen.ReadTableResult{}, unsupported{err}
		}
		fields[i], names[i] = g, af.Name
	}
	sel := projection(names, req.Columns, t.is)
	for _, k := range sel {
		t.fields = append(t.fields, fields[k])
	}
	a := alive{ctx: ctx}
	values := make([]any, len(sel))
	var row int64
	batches := 0
	for full := false; !full; {
		rec, err := src.next()
		if err != nil {
			return gen.ReadTableResult{}, err
		}
		if rec == nil {
			break
		}
		batches++
		n := rec.NumRows()
		if row+n < w.first {
			row += n
			rec.Release()
			continue
		}
		for r := range n {
			if err := a.err(); err != nil {
				rec.Release()
				return gen.ReadTableResult{}, err
			}
			row++
			if w.before(row) {
				continue
			}
			if !t.room(row, w) {
				full = true
				break
			}
			for i, k := range sel {
				values[i] = arrowValue(rec.Column(k), int(r), &fields[k])
			}
			t.add(row, values)
		}
		rec.Release()
	}
	res := t.result(format)
	res.RowGroups = gen.NewOptInt(batches)
	md := src.schema.Metadata()
	for i, k := range md.Keys() {
		res.Metadata = append(res.Metadata, gen.KeyValue{Key: k, Value: md.Values()[i]})
	}
	return res, nil
}

func readAvro(ctx context.Context, b []byte, req *gen.ReadTableRequest, w window, t *tableOut) (gen.ReadTableResult, error) {
	block := min(t.l.DecodedBytes, 1<<30)
	rd, err := ocf.NewReader(bytes.NewReader(b), ocf.WithMaxBlockBytes(block), ocf.WithMaxDecompressedBlockBytes(block),
		ocf.WithDecodeOpts(avro.TaggedUnions()))
	if err != nil {
		return gen.ReadTableResult{}, err
	}
	defer func() { _ = rd.Close() }()
	root, err := avroField(rd.Schema().Root(), "value", 0, t.l)
	if err != nil {
		return gen.ReadTableResult{}, unsupported{err}
	}
	record := root.field.Type == TypeStruct && root.inner == nil
	var cols []*anode
	if record {
		cols = root.children
	} else {
		cols = []*anode{root}
	}
	if len(cols) > t.l.Fields {
		return gen.ReadTableResult{}, fmt.Errorf("more columns than the fields limit (%d)", t.l.Fields)
	}
	names := make([]string, len(cols))
	for i, c := range cols {
		if record {
			c.field.Name = root.field.Fields[i].Name
		}
		names[i] = c.field.Name
	}
	sel := projection(names, req.Columns, t.is)
	for _, k := range sel {
		t.fields = append(t.fields, cols[k].field)
	}
	a := alive{ctx: ctx}
	values := make([]any, len(sel))
	var row int64
	for {
		if err := a.err(); err != nil {
			return gen.ReadTableResult{}, err
		}
		var v any
		if err := rd.Decode(&v); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return gen.ReadTableResult{}, err
		}
		row++
		if w.before(row) {
			continue
		}
		if !t.room(row, w) {
			break
		}
		for i, k := range sel {
			x := v
			if record {
				m, ok := v.(map[string]any)
				if !ok {
					return gen.ReadTableResult{}, errShape
				}
				x = m[names[k]]
			}
			if values[i], err = cols[k].value(x); err != nil {
				return gen.ReadTableResult{}, err
			}
		}
		t.add(row, values)
	}
	res := t.result(gen.TableFormatAvro)
	md := rd.Metadata()
	keys := make([]string, 0, len(md))
	for k := range md {
		if k != "avro.schema" && k != "avro.codec" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		res.Metadata = append(res.Metadata, gen.KeyValue{Key: k, Value: string(md[k])})
	}
	res.Codec = gen.NewOptString(codecName(string(md["avro.codec"])))
	return res, nil
}

// checkValue checks a cell value against its field: nulls, shapes and every scalar's text.
func checkValue(f *gen.Field, v any) error {
	if v == nil {
		if !f.Nullable && f.Type != TypeNull {
			return errNotNullable
		}
		return nil
	}
	switch f.Type {
	case TypeList:
		for _, it := range v.([]any) {
			if err := checkValue(f.Item, it); err != nil {
				return err
			}
		}
	case TypeMap:
		for _, it := range v.([]any) {
			kv := it.([2]any)
			if err := checkValue(f.Key, kv[0]); err != nil {
				return err
			}
			if err := checkValue(f.Value, kv[1]); err != nil {
				return err
			}
		}
	case TypeStruct:
		for i, c := range v.(structVal) {
			if err := checkValue(&f.Fields[i], c); err != nil {
				return err
			}
		}
	case TypeUnion:
		u := v.(unionVal)
		return checkValue(&f.Fields[u.variant], u.v)
	default:
		_, err := scalarText(f, v.(string))
		return err
	}
	return nil
}

// WriteTable is writeTable.
func WriteTable(ctx context.Context, req *gen.WriteTableRequest, l Limits) (gen.WriteResult, error) {
	t := req.Table
	if err := checkTable(t, l); err != nil {
		return gen.WriteResult{}, err
	}
	if err := checkSchema(req.Schema, 1, l); err != nil {
		return gen.WriteResult{}, err
	}
	if len(req.Schema) != len(t.Columns) {
		return gen.WriteResult{}, badRequest("schema: %d fields for %d columns", len(req.Schema), len(t.Columns))
	}
	for i := range req.Schema {
		if req.Schema[i].Name != t.Columns[i] {
			return gen.WriteResult{}, badRequest("schema: field %d is %q, the column %q", i+1, req.Schema[i].Name, t.Columns[i])
		}
	}
	is := newIssues(l.Problems)
	a := alive{ctx: ctx}
	rows := make([][]any, len(t.Rows))
	for r, cells := range t.Rows {
		if err := a.err(); err != nil {
			return gen.WriteResult{}, err
		}
		rows[r] = make([]any, len(cells))
		for c := range cells {
			f := &req.Schema[c]
			v, err := valueOf(f, cells[c])
			if err == nil {
				err = checkValue(f, v)
			}
			if err != nil {
				code := IssueType
				if errors.Is(err, errNotNullable) {
					code = IssueNotNullable
				}
				p := issue(code, string(f.Type)+": "+err.Error())
				p.Row, p.Column = gen.NewOptInt64(int64(r+1)), gen.NewOptInt(c+1)
				is.add(p)
				continue
			}
			rows[r][c] = v
		}
	}
	if is.count > 0 {
		return gen.WriteResult{Problems: is.list}, nil
	}
	var buf bytes.Buffer
	var err error
	codec := req.Codec.Or(gen.WriteTableRequestCodecNone)
	n := req.RowGroupRows.Or(1 << 20)
	switch req.Format {
	case gen.TableFormatParquet:
		err = writeParquet(&buf, req, rows, codec, n)
	case gen.TableFormatAvro:
		err = writeAvro(&buf, req, rows, codec, n)
	default:
		err = writeArrow(&buf, req, rows, codec, n)
	}
	if err != nil {
		var re *RequestError
		if errors.As(err, &re) {
			return gen.WriteResult{}, err
		}
		return gen.WriteResult{}, fmt.Errorf("writing %s: %w", req.Format, err)
	}
	if int64(buf.Len()) > l.FileBytes {
		return gen.WriteResult{Problems: []gen.Issue{issue(IssueLimit, fmt.Sprintf("file_bytes (%d): the file would be larger", l.FileBytes))}}, nil
	}
	return gen.WriteResult{Valid: true, Problems: []gen.Issue{}, File: gen.NewOptString(base64.StdEncoding.EncodeToString(buf.Bytes())),
		Bytes: gen.NewOptInt64(int64(buf.Len()))}, nil
}

func writeParquet(w io.Writer, req *gen.WriteTableRequest, rows [][]any, codec gen.WriteTableRequestCodec, n int64) error {
	c, err := parquetCodec(codec)
	if err != nil {
		return err
	}
	g := orderedGroup{}
	plans := make([]*plan, len(req.Schema))
	next := 0
	for i := range req.Schema {
		node, err := parquetNode(&req.Schema[i])
		if err != nil {
			return err
		}
		g.names = append(g.names, req.Schema[i].Name)
		g.nodes = append(g.nodes, node)
		plans[i] = newPlan(&req.Schema[i], 0, 0, &next)
	}
	opts := []parquet.WriterOption{parquet.NewSchema("schema", g), parquet.Compression(c), parquet.MaxRowsPerRowGroup(n),
		parquet.CreatedBy("tablefile", "0.1.0", "")}
	for _, kv := range req.Metadata {
		opts = append(opts, parquet.KeyValueMetadata(kv.Key, kv.Value))
	}
	pw := parquet.NewWriter(w, opts...)
	s := &shredder{cols: make([][]parquet.Value, next)}
	batch := make([]parquet.Row, 0, 256)
	for _, r := range rows {
		for c := range s.cols {
			s.cols[c] = s.cols[c][:0]
		}
		for c, v := range r {
			if err := s.value(plans[c], v, 0); err != nil {
				return err
			}
		}
		var row parquet.Row
		for _, col := range s.cols {
			row = append(row, col...)
		}
		batch = append(batch, row)
		if len(batch) == cap(batch) {
			if _, err := pw.WriteRows(batch); err != nil {
				return err
			}
			batch = batch[:0]
		}
	}
	if _, err := pw.WriteRows(batch); err != nil {
		return err
	}
	return pw.Close()
}

func writeArrow(w io.Writer, req *gen.WriteTableRequest, rows [][]any, codec gen.WriteTableRequestCodec, n int64) error {
	for i := range req.Schema {
		if err := arrowWritable(&req.Schema[i]); err != nil {
			return err
		}
	}
	var keys, vals []string
	for _, kv := range req.Metadata {
		keys, vals = append(keys, kv.Key), append(vals, kv.Value)
	}
	md := arrow.NewMetadata(keys, vals)
	schema := arrow.NewSchema(arrowFields(req.Schema), &md)
	opts := []ipc.Option{ipc.WithSchema(schema)}
	switch codec {
	case gen.WriteTableRequestCodecNone:
	case gen.WriteTableRequestCodecLz4:
		opts = append(opts, ipc.WithLZ4())
	case gen.WriteTableRequestCodecZstd:
		opts = append(opts, ipc.WithZstd())
	default:
		return badRequest("codec: Arrow writes none, lz4 or zstd")
	}
	var write func(arrow.RecordBatch) error
	var closeW func() error
	if req.Format == gen.TableFormatArrowStream {
		sw := ipc.NewWriter(w, opts...)
		write, closeW = sw.Write, sw.Close
	} else {
		fw, err := ipc.NewFileWriter(w, opts...)
		if err != nil {
			return err
		}
		write, closeW = fw.Write, fw.Close
	}
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	flush := func() error {
		rec := b.NewRecordBatch()
		defer rec.Release()
		return write(rec)
	}
	k := int64(0)
	for _, r := range rows {
		for c, v := range r {
			if err := appendArrow(b.Field(c), &req.Schema[c], v); err != nil {
				return err
			}
		}
		if k++; k == n {
			if err := flush(); err != nil {
				return err
			}
			k = 0
		}
	}
	if k > 0 || len(rows) == 0 {
		if err := flush(); err != nil {
			return err
		}
	}
	return closeW()
}

// arrowWritable checks the types Arrow's union codes can hold: at most 127 variants (Schema.fbs, Union typeIds).
func arrowWritable(f *gen.Field) error {
	if f.Type == TypeUnion && len(f.Fields) > 127 {
		return badRequest("schema: %q: an Arrow union has at most 127 variants", f.Name)
	}
	for _, c := range []*gen.Field{f.Item, f.Key, f.Value} {
		if c != nil {
			if err := arrowWritable(c); err != nil {
				return err
			}
		}
	}
	for i := range f.Fields {
		if err := arrowWritable(&f.Fields[i]); err != nil {
			return err
		}
	}
	return nil
}

func writeAvro(w io.Writer, req *gen.WriteTableRequest, rows [][]any, codec gen.WriteTableRequestCodec, n int64) error {
	js, err := avroSchemaJSON(req.Schema)
	if err != nil {
		return err
	}
	s, err := avro.Parse(js)
	if err != nil {
		return fmt.Errorf("the Avro schema: %w", err)
	}
	root, err := avroField(s.Root(), "row", 0, Limits{Depth: 1 << 20, Fields: 1 << 30})
	if err != nil {
		return err
	}
	c, err := avroCodec(codec)
	if err != nil {
		return err
	}
	opts := []ocf.WriterOpt{ocf.WithBlockCount(int(min(n, 1<<30)))}
	if c != nil {
		opts = append(opts, ocf.WithCodec(c))
	}
	if len(req.Metadata) > 0 {
		md := map[string][]byte{}
		for _, kv := range req.Metadata {
			md[kv.Key] = []byte(kv.Value)
		}
		opts = append(opts, ocf.WithMetadata(md))
	}
	ow, err := ocf.NewWriter(w, s, opts...)
	if err != nil {
		return err
	}
	for _, r := range rows {
		rec := make(avro.ArrayRecord, len(r))
		for c, v := range r {
			x, err := avroGo(&req.Schema[c], v, root.children[c])
			if err != nil {
				return err
			}
			rec[c] = x
		}
		if err := ow.Encode(rec); err != nil {
			return err
		}
	}
	return ow.Close()
}
