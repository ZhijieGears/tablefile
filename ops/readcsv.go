package ops

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ZhijieGears/gearkit/go/charset"
	"golang.org/x/text/transform"

	"github.com/ZhijieGears/tablefile/gen"
)

// fileCharset is the charset a file is read in and how it was found.
type fileCharset struct {
	enc          charset.Encoding
	bom          int
	source       string
	confidence   float64
	alternatives []string
}

func (c fileCharset) result() gen.EncodingResult {
	r := gen.EncodingResult{Name: c.enc.Name(), Source: c.source}
	if c.source == "detected" {
		r.Confidence = gen.NewOptFloat64(c.confidence)
		r.Alternatives = c.alternatives
	}
	return r
}

// declaredCharset reads a request's encoding label; 0 when absent.
func declaredCharset(label gen.OptEncoding) (charset.Encoding, error) {
	if !label.Set {
		return 0, nil
	}
	e := charset.Lookup(string(label.Value))
	if e == 0 || e == charset.Replacement {
		return 0, badRequest("encoding %q names no charset the Gear reads", label.Value)
	}
	return e, nil
}

// sample is the start of the text after any byte order mark, within sample_bytes; complete when it is all of it.
func sample(b []byte, bom int, l Limits) ([]byte, bool) {
	b = b[bom:]
	if len(b) > l.SampleBytes {
		return b[:l.SampleBytes], false
	}
	return b, true
}

// resolveCharset finds the charset of a file: its byte order mark, else the declared one (read as UTF-8 when the
// bytes are UTF-8, gearkit charset.Mislabeled), else detected.
func resolveCharset(b []byte, declared charset.Encoding, l Limits, is *issues) fileCharset {
	if e, n := charset.Sniff(b); e != 0 {
		return fileCharset{enc: e, bom: n, source: "bom"}
	}
	s, complete := sample(b, 0, l)
	if declared != 0 {
		if charset.Mislabeled(declared, s, complete) {
			is.add(issue(IssueEncodingMislabeled, "declared "+declared.Name()+", read as UTF-8"))
			return fileCharset{enc: charset.UTF8, source: "mislabeled"}
		}
		return fileCharset{enc: declared, source: "declared"}
	}
	return detectCharset(s, complete)
}

// decodeSample gives the sample as UTF-8 text.
func decodeSample(s []byte, enc charset.Encoding) string {
	if enc == charset.UTF8 && utf8.Valid(s) {
		return string(s)
	}
	out, _, err := transform.Bytes(enc.NewDecoder(), s)
	if err != nil {
		return ""
	}
	return string(out)
}

func asciiByte(field, s string) (byte, error) {
	if len(s) != 1 || s[0] >= 0x80 {
		return 0, badRequest("dialect.%s must be one ASCII character", field)
	}
	return s[0], nil
}

// requestDialect applies the dialect given in a request over a detected or default one.
func requestDialect(base dialect, d gen.OptDialect) (dialect, error) {
	if !d.Set {
		return base, nil
	}
	var err error
	if v, ok := d.Value.Delimiter.Get(); ok {
		if base.delim, err = asciiByte("delimiter", v); err != nil {
			return base, err
		}
	}
	for _, f := range []struct {
		name string
		v    gen.OptString
		b    *byte
		on   *bool
	}{
		{"quote", d.Value.Quote, &base.quote, &base.quoting},
		{"escape", d.Value.Escape, &base.escape, &base.escaping},
		{"comment", d.Value.Comment, &base.comment, &base.commenting},
	} {
		v, ok := f.v.Get()
		if !ok {
			continue
		}
		*f.on = v != ""
		if v != "" {
			if *f.b, err = asciiByte(f.name, v); err != nil {
				return base, err
			}
		}
	}
	if base.delim == '\r' || base.delim == '\n' || base.quoting && base.quote == base.delim ||
		base.commenting && (base.comment == base.delim || base.quoting && base.comment == base.quote) {
		return base, badRequest("dialect: the delimiter, quote and comment must differ and not be CR or LF")
	}
	return base, nil
}

func (d dialect) result(lineEnding string) gen.Dialect {
	out := gen.Dialect{Delimiter: gen.NewOptString(string(d.delim)), Quote: gen.NewOptString(""),
		Escape: gen.NewOptString(""), Comment: gen.NewOptString("")}
	if d.quoting {
		out.Quote = gen.NewOptString(string(d.quote))
	}
	if d.escaping {
		out.Escape = gen.NewOptString(string(d.escape))
	}
	if d.commenting {
		out.Comment = gen.NewOptString(string(d.comment))
	}
	if lineEnding != "" {
		out.LineEnding = gen.NewOptDialectLineEnding(gen.DialectLineEnding(lineEnding))
	}
	return out
}

// lineEnding is the first line ending of the text: crlf, lf or cr; "" when it has none.
func lineEnding(text string) string {
	i := strings.IndexAny(text, "\r\n")
	switch {
	case i < 0:
		return ""
	case text[i] == '\n':
		return "lf"
	case i+1 < len(text) && text[i+1] == '\n':
		return "crlf"
	}
	return "cr"
}

// multiByte gives the charset whose characters the scanner steps over, 0 when bytes above 0x7F stand alone.
func multiByte(e charset.Encoding) charset.Encoding {
	switch e { //nolint:exhaustive // the multi-byte ASCII-compatible charsets of gearkit charset
	case charset.GBK, charset.GB18030, charset.Big5, charset.ShiftJIS, charset.EUCJP, charset.EUCKR:
		return e
	}
	return 0
}

// textReader gives the stream the scanner reads: the raw bytes for ASCII-compatible charsets (offsets exact), the
// text decoded to UTF-8 for the others.
func textReader(b []byte, c fileCharset, from int64) (io.Reader, charset.Encoding, bool) {
	if c.enc.ASCIICompatible() {
		return bytes.NewReader(b[from:]), multiByte(c.enc), true
	}
	return transform.NewReader(bytes.NewReader(b[c.bom:]), c.enc.NewDecoder()), 0, false
}

// fieldDecoder turns raw fields into text in the file's charset.
type fieldDecoder struct {
	enc     charset.Encoding
	dec     transform.Transformer
	buf     []byte
	invalid bool
}

func newFieldDecoder(c fileCharset) *fieldDecoder {
	d := &fieldDecoder{enc: c.enc}
	if c.enc.ASCIICompatible() && c.enc != charset.UTF8 {
		d.dec = c.enc.NewDecoder()
	}
	return d
}

func asciiOnly(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return false
		}
	}
	return true
}

func (d *fieldDecoder) text(b []byte) string {
	if asciiOnly(b) {
		return string(b)
	}
	dec := d.dec
	if dec == nil {
		// UTF-8, or a charset decoded before parsing (whose text is UTF-8 now).
		if utf8.Valid(b) {
			return string(b)
		}
		dec = charset.UTF8.NewDecoder()
	}
	if cap(d.buf) < len(b)*3+16 {
		d.buf = make([]byte, len(b)*3+16)
	}
	dec.Reset()
	n, _, err := dec.Transform(d.buf[:cap(d.buf)], b, true)
	if err != nil {
		out, _, _ := transform.Bytes(dec, b)
		return d.checked(b, out)
	}
	return d.checked(b, d.buf[:n])
}

func (d *fieldDecoder) checked(in, out []byte) string {
	if bytes.Count(out, []byte("\uFFFD")) > bytes.Count(in, []byte("\uFFFD")) {
		d.invalid = true
	}
	return string(out)
}

// csvColumn is a column's type in readCsv.
type csvColumn struct {
	typ              gen.FieldType
	precision, scale int
	unit, zone       string
}

func (c csvColumn) field(name string) gen.Field {
	f := gen.Field{Name: name, Type: c.typ, Nullable: true}
	switch c.typ {
	case TypeDecimal:
		f.Precision = gen.NewOptInt(c.precision)
		f.Scale = gen.NewOptInt(c.scale)
	case TypeTime, TypeTimestamp:
		f.Unit = gen.NewOptTimeUnit(gen.TimeUnit(c.unit))
		if c.zone != "" {
			f.Timezone = gen.NewOptString("UTC")
		}
	}
	return f
}

func csvColumnOf(c gen.CsvColumn) (csvColumn, error) {
	out := csvColumn{typ: c.Type, precision: c.Precision.Or(38), scale: c.Scale.Or(0), unit: string(c.Unit.Or("us")),
		zone: c.Timezone.Or("")}
	switch c.Type {
	case TypeBoolean, TypeInt8, TypeInt16, TypeInt32, TypeInt64, TypeUint8, TypeUint16, TypeUint32, TypeUint64,
		TypeFloat32, TypeFloat64, TypeString, TypeDate:
	case TypeDecimal:
		if out.scale > out.precision {
			return out, badRequest("columns: a decimal's scale is over its precision")
		}
	case TypeTime:
		if !c.Unit.Set {
			out.unit = "ms"
		}
	case TypeTimestamp:
		if out.zone != "" && !validZone(out.zone) {
			return out, badRequest("columns: timezone %q is no IANA zone or offset", out.zone)
		}
	default:
		return out, badRequest("columns: CSV cells do not read as %s", c.Type)
	}
	return out, nil
}

// numbers are the separators of number cells.
type numbers struct {
	decimal, grouping byte
}

func (n numbers) clean(s string) string {
	if n.grouping != 0 && strings.IndexByte(s, n.grouping) >= 0 {
		s = strings.ReplaceAll(s, string(n.grouping), "")
	}
	if n.decimal != '.' && strings.IndexByte(s, n.decimal) >= 0 {
		s = strings.Replace(s, string(n.decimal), ".", 1)
	}
	return strings.TrimSpace(s)
}

// read gives the canonical text of a cell as the column's type; false when it does not read as it.
func (c csvColumn) read(s string, n numbers) (string, bool) {
	switch c.typ {
	case TypeString:
		return s, true
	case TypeBoolean:
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "true", "t", "yes", "y", "1":
			return "true", true
		case "false", "f", "no", "n", "0":
			return "false", true
		}
		return "", false
	case TypeInt8, TypeInt16, TypeInt32, TypeInt64:
		v, err := strconv.ParseInt(strings.TrimPrefix(n.clean(s), "+"), 10, intBits(c.typ))
		return strconv.FormatInt(v, 10), err == nil && digitsOnly(strings.TrimLeft(n.clean(s), "+-"))
	case TypeUint8, TypeUint16, TypeUint32, TypeUint64:
		v, err := strconv.ParseUint(strings.TrimPrefix(n.clean(s), "+"), 10, intBits(c.typ))
		return strconv.FormatUint(v, 10), err == nil && digitsOnly(strings.TrimLeft(n.clean(s), "+"))
	case TypeFloat32, TypeFloat64:
		return readFloat(n.clean(s), intBits(c.typ))
	case TypeDecimal:
		u, ok := parseDecimal(n.clean(s), c.precision, c.scale)
		if !ok {
			return "", false
		}
		return formatDecimal(u, c.scale), true
	case TypeDate:
		d, ok := parseDate(strings.TrimSpace(s))
		if !ok {
			return "", false
		}
		return formatDate(d), true
	case TypeTime:
		t, ok := parseTime(strings.TrimSpace(s), c.unit)
		if !ok {
			return "", false
		}
		return formatTime(t, c.unit), true
	case TypeTimestamp:
		v, ok := readTimestamp(strings.TrimSpace(s), c.unit, c.zone)
		if !ok {
			return "", false
		}
		return formatTimestamp(v, c.unit, c.zone != ""), true
	}
	return "", false
}

// readFloat reads a decimal number or NaN, Infinity, -Infinity (inf and nan in any case too) as a float of bits.
func readFloat(s string, bits int) (string, bool) {
	switch strings.ToLower(s) {
	case "nan":
		return "NaN", true
	case "inf", "+inf", "infinity", "+infinity":
		return "Infinity", true
	case "-inf", "-infinity":
		return "-Infinity", true
	}
	if !numberText(s) {
		return "", false
	}
	f, err := strconv.ParseFloat(s, bits)
	if err != nil {
		return "", false
	}
	return formatFloat(f, bits), true
}

// readTimestamp reads a timestamp text as units since the epoch: in UTC for a zoned column (local times read in
// the zone), else the local time (an offset is not read).
func readTimestamp(s, unit, zone string) (int64, bool) {
	v, offset, hasOffset, ok := parseTimestamp(s, unit)
	if !ok {
		return 0, false
	}
	per := unitPerSecond(unit)
	if zone == "" {
		return v, !hasOffset
	}
	if !hasOffset {
		sec, _ := floorDiv(v, per)
		if offset, ok = zoneOffset(zone, sec); !ok {
			return 0, false
		}
	}
	return v - offset*per, true
}

func intBits(t gen.FieldType) int {
	switch t {
	case TypeInt8, TypeUint8:
		return 8
	case TypeInt16, TypeUint16, TypeFloat16:
		return 16
	case TypeInt32, TypeUint32, TypeFloat32:
		return 32
	}
	return 64
}

// header makes column names distinct and not empty, reporting each it renames.
func header(names []string, is *issues) []string {
	out := make([]string, len(names))
	taken := make(map[string]bool, len(names))
	for c, n := range names {
		name := n
		if name == "" {
			name = "column_" + strconv.Itoa(c+1)
		}
		base := name
		for k := 2; taken[name]; k++ {
			name = base + "_" + strconv.Itoa(k)
		}
		if name != n {
			p := issue(IssueColumnRenamed, n)
			p.Record = gen.NewOptInt64(1)
			p.Column = gen.NewOptInt(c + 1)
			is.add(p)
		}
		taken[name] = true
		out[c] = name
	}
	return out
}

// ReadCSV is readCsv for one file.
func ReadCSV(ctx context.Context, f gen.File, req *gen.ReadCsvRequest, l Limits) (gen.ReadCsvResult, error) {
	is := newIssues(l.Problems)
	b, bad := fileBytes(f, l)
	if bad != nil {
		return gen.ReadCsvResult{Problems: []gen.Issue{*bad}}, nil
	}
	declared, err := declaredCharset(req.Encoding)
	if err != nil {
		return gen.ReadCsvResult{}, err
	}
	cs := resolveCharset(b, declared, l, is)
	smp, complete := sample(b, cs.bom, l)
	text := decodeSample(smp, cs.enc)
	base := dialect{delim: ',', quote: '"', quoting: true}
	hasHeader, headerSet := req.Header.Get()
	given := req.Dialect.Set && req.Dialect.Value.Delimiter.Set && req.Dialect.Value.Quote.Set
	if !given || !headerSet {
		det := detectDialect(text, complete, defaultDelimiters)
		if !given && det.ok {
			base = det.d
		}
		if !headerSet {
			hasHeader = det.header
		}
	}
	d, err := requestDialect(base, req.Dialect)
	if err != nil {
		return gen.ReadCsvResult{}, err
	}
	if !headerSet && given {
		hasHeader = detectHeader(sampleRecords(text, complete, d))
	}
	r := csvReading{ctx: ctx, b: b, cs: cs, d: d, header: hasHeader, l: l, is: is, req: req}
	return r.run()
}

type csvReading struct {
	ctx    context.Context
	b      []byte
	cs     fileCharset
	d      dialect
	header bool
	l      Limits
	is     *issues
	req    *gen.ReadCsvRequest
}

func (r *csvReading) scanner(offset, line, record int64) *csvScanner {
	src, multi, exact := textReader(r.b, r.cs, offset)
	s := newCSVScanner(src, r.d, multi, exact, offset, line, r.l)
	s.records = record - 1
	return s
}

func (r *csvReading) run() (gen.ReadCsvResult, error) {
	res := gen.ReadCsvResult{Valid: true, Encoding: gen.NewOptEncodingResult(r.cs.result()),
		Dialect: gen.NewOptDialect(r.d.result(lineEnding(decodeSample(r.b[r.cs.bom:min(len(r.b), r.cs.bom+4096)], r.cs.enc)))),
		Header:  gen.NewOptBool(r.header)}
	dec := newFieldDecoder(r.cs)
	var names []string
	expected := -1
	s := r.scanner(int64(r.cs.bom), 1, 1)
	if r.header && s.next() {
		for f := range len(s.rec.ends) {
			names = append(names, dec.text(s.field(f)))
		}
		r.scanProblems(s, nil)
		names = header(names, r.is)
		expected = len(names)
	}
	first, count := r.req.Rows.Value.First.Or(1), r.req.Rows.Value.Count.Or(-1)
	if !r.req.Rows.Set {
		first, count = 1, -1
	}
	dataRow := int64(1)
	if st, ok := r.req.Start.Get(); ok {
		if st.Offset < int64(r.cs.bom) || st.Offset > int64(len(r.b)) || !r.cs.enc.ASCIICompatible() {
			return res, badRequest("start is not a position in the file")
		}
		hdr := int64(0)
		if r.header {
			hdr = 1
		}
		if st.Record <= hdr {
			return res, badRequest("start is the header")
		}
		s = r.scanner(st.Offset, st.Line, st.Record)
		dataRow = st.Record - hdr
		if first < dataRow {
			return res, badRequest("rows.first is before start")
		}
	}
	columns, err := r.columns(names)
	if err != nil {
		return res, err
	}
	n := numbers{decimal: r.req.DecimalSeparator.Or(".")[0]}
	if g := r.req.GroupingSeparator.Or(""); g != "" {
		n.grouping = g[0]
	}
	nulls := r.req.Nulls
	rows := gen.Rows{}
	var cells int64
	a := alive{ctx: r.ctx}
	more := false
	for s.next() {
		if err := a.err(); err != nil {
			return res, err
		}
		if s.readErr != nil {
			return res, s.readErr
		}
		if expected < 0 {
			expected = min(s.rec.total, r.l.Fields)
		}
		row := dataRow
		dataRow++
		if row < first {
			continue
		}
		if count >= 0 && row >= first+count || cells+int64(max(expected, 1)) > r.l.Cells {
			more = true
			if cells+int64(max(expected, 1)) > r.l.Cells {
				r.is.add(issue(IssueLimit, fmt.Sprintf("cells (%d): the rows from %d on are left out", r.l.Cells, row)))
			}
			res.Next = gen.NewOptPosition(gen.Position{Record: s.rec.number, Line: s.rec.line, Offset: s.rec.offset})
			if !s.exact {
				res.Next.Reset()
			}
			break
		}
		r.scanProblems(s, &row)
		if s.rec.total != expected {
			p := r.recordIssue(IssueFieldCount, s, row, fmt.Sprintf("%d fields, %d expected", s.rec.total, expected))
			r.is.add(p)
		}
		cellsOf := make([]gen.NilString, expected)
		for c := range expected {
			if c >= len(s.rec.ends) || s.rec.over[c] {
				cellsOf[c] = gen.NilString{Null: true}
				continue
			}
			text := dec.text(s.field(c))
			cellsOf[c] = r.cell(text, columns, c, n, nulls, s, row)
		}
		rows = append(rows, cellsOf)
		cells += int64(expected)
		res.Records = gen.NewOptInt64(row)
	}
	if s.readErr != nil {
		return res, s.readErr
	}
	if dec.invalid {
		r.is.add(issue(IssueEncodingInvalid, "bytes not valid in "+r.cs.enc.Name()+" became U+FFFD"))
	}
	if expected < 0 {
		expected = len(names)
	}
	if names == nil {
		for c := range expected {
			names = append(names, "column_"+strconv.Itoa(c+1))
		}
	}
	res.Schema = make([]gen.Field, len(names))
	for c, name := range names {
		res.Schema[c] = columns.of(c).field(name)
	}
	res.Table = gen.NewOptTable(gen.Table{Columns: names, Rows: rows})
	res.More = gen.NewOptBool(more)
	res.Problems = r.is.list
	res.ProblemsCount = gen.NewOptInt64(r.is.count)
	return res, nil
}

type csvColumns []csvColumn

func (c csvColumns) of(i int) csvColumn {
	if i < len(c) {
		return c[i]
	}
	return csvColumn{typ: TypeString}
}

// columns places the request's column types by name (or by position when none has a name).
func (r *csvReading) columns(names []string) (csvColumns, error) {
	if len(r.req.Columns) == 0 {
		return nil, nil
	}
	named := r.req.Columns[0].Name.Set
	out := csvColumns{}
	for i, c := range r.req.Columns {
		if c.Name.Set != named {
			return nil, badRequest("columns: name all of them or none")
		}
		t, err := csvColumnOf(c)
		if err != nil {
			return nil, err
		}
		at := i
		if named {
			at = -1
			for k, n := range names {
				if n == c.Name.Value {
					at = k
				}
			}
			if at < 0 {
				r.is.add(issue(IssueUnknownColumn, c.Name.Value))
				continue
			}
		}
		for len(out) <= at {
			out = append(out, csvColumn{typ: TypeString})
		}
		out[at] = t
	}
	return out, nil
}

func (r *csvReading) cell(text string, columns csvColumns, c int, n numbers, nulls []string, s *csvScanner, row int64) gen.NilString {
	col := columns.of(c)
	for _, v := range nulls {
		if text == v {
			return gen.NilString{Null: true}
		}
	}
	if col.typ == TypeString {
		return gen.NilString{Value: text}
	}
	if strings.TrimSpace(text) == "" {
		return gen.NilString{Null: true}
	}
	v, ok := col.read(text, n)
	if !ok {
		p := r.recordIssue(IssueType, s, row, string(col.typ)+": "+clip(text))
		p.Column = gen.NewOptInt(c + 1)
		r.is.add(p)
		return gen.NilString{Null: true}
	}
	return gen.NilString{Value: v}
}

func clip(s string) string {
	if len(s) <= 64 {
		return s
	}
	i := 64
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i] + "…"
}

func (r *csvReading) recordIssue(code gen.IssueCode, s *csvScanner, row int64, detail string) gen.Issue {
	p := issue(code, detail)
	p.Record = gen.NewOptInt64(s.rec.number)
	p.Line = gen.NewOptInt64(s.rec.line)
	if s.rec.offset >= 0 {
		p.Offset = gen.NewOptInt64(s.rec.offset)
	}
	p.Row = gen.NewOptInt64(row)
	return p
}

// scanProblems lists the problems the scanner found in the current record (row nil for the header).
func (r *csvReading) scanProblems(s *csvScanner, row *int64) {
	for _, sp := range s.rec.problems {
		p := issue(sp.code, sp.detail)
		p.Record = gen.NewOptInt64(s.rec.number)
		p.Line = gen.NewOptInt64(sp.line)
		if sp.offset >= 0 {
			p.Offset = gen.NewOptInt64(sp.offset)
		}
		if row != nil {
			p.Row = gen.NewOptInt64(*row)
		}
		if sp.field > 0 {
			p.Column = gen.NewOptInt(sp.field)
		}
		r.is.add(p)
	}
}
