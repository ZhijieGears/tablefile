package ops

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/ZhijieGears/gearkit/go/charset"
	"golang.org/x/text/encoding"

	"github.com/ZhijieGears/tablefile/gen"
)

// csvWriter writes records in a dialect; its output is UTF-8, encoded per cell when the charset is another.
type csvWriter struct {
	out     bytes.Buffer
	d       dialect
	eol     string
	quoting gen.WriteCsvRequestQuoting
	enc     *encoding.Encoder
	scratch []byte
}

// needsQuotes says a field must be quoted to read back as itself ([RFC 4180] section 2, rule 6): it holds the
// delimiter, the quote, the escape, CR or LF, or starts or ends with a space that readers may trim.
func (w *csvWriter) needsQuotes(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == w.d.delim || c == '\r' || c == '\n' || w.d.quoting && c == w.d.quote || w.d.escaping && c == w.d.escape {
			return true
		}
	}
	return s[0] == ' ' || s[len(s)-1] == ' ' || w.d.commenting && s[0] == w.d.comment
}

// field writes one field; false when it needs quotes the quoting does not allow.
func (w *csvWriter) field(s string) bool {
	quote := false
	switch w.quoting {
	case gen.WriteCsvRequestQuotingAll:
		quote = true
	case gen.WriteCsvRequestQuotingText:
		quote = !numberText(s) || w.needsQuotes(s)
	case gen.WriteCsvRequestQuotingNone:
		if w.needsQuotes(s) {
			return false
		}
	default:
		quote = w.needsQuotes(s)
	}
	if !quote || !w.d.quoting {
		w.out.WriteString(s)
		return !quote
	}
	w.out.WriteByte(w.d.quote)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == w.d.quote && w.d.escaping:
			w.out.WriteByte(w.d.escape)
		case c == w.d.quote:
			w.out.WriteByte(w.d.quote)
		case w.d.escaping && c == w.d.escape:
			w.out.WriteByte(w.d.escape)
		}
		w.out.WriteByte(c)
	}
	w.out.WriteByte(w.d.quote)
	return true
}

// formulaStart says a cell would run as a formula in a spreadsheet program (OWASP, CSV Injection,
// https://owasp.org/www-community/attacks/CSV_Injection).
func formulaStart(s string) bool {
	return s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0]))
}

// WriteCSV is writeCsv.
func WriteCSV(ctx context.Context, req *gen.WriteCsvRequest, l Limits) (gen.WriteResult, error) {
	d, err := requestDialect(dialect{delim: ',', quote: '"', quoting: true}, req.Dialect)
	if err != nil {
		return gen.WriteResult{}, err
	}
	enc := charset.UTF8
	if req.Encoding.Set {
		if enc, err = declaredCharset(req.Encoding); err != nil {
			return gen.WriteResult{}, err
		}
	}
	encoder := enc.NewEncoder()
	if encoder == nil {
		return gen.WriteResult{}, badRequest("encoding: %s is not written", enc.Name())
	}
	w := &csvWriter{d: d, eol: "\r\n", quoting: req.Quoting.Or(gen.WriteCsvRequestQuotingMinimal)}
	if enc != charset.UTF8 {
		w.enc = encoder
	}
	switch req.Dialect.Value.LineEnding.Or(gen.DialectLineEndingCrlf) {
	case gen.DialectLineEndingLf:
		w.eol = "\n"
	case gen.DialectLineEndingCr:
		w.eol = "\r"
	}
	t := req.Table
	if err := checkTable(t, l); err != nil {
		return gen.WriteResult{}, err
	}
	is := newIssues(l.Problems)
	var file bytes.Buffer
	if req.Bom.Or(false) {
		file.Write(enc.BOM())
	}
	nullText := req.NullText.Or("")
	guard := req.FormulaGuard.Or(false)
	a := alive{ctx: ctx}
	writeRow := func(row int64, cells []gen.NilString, names []string) {
		w.out.Reset()
		n := len(names) + len(cells)
		for c := range n {
			if c > 0 {
				w.out.WriteByte(d.delim)
			}
			s := ""
			switch {
			case names != nil:
				s = names[c]
			case cells[c].Null:
				s = nullText
			default:
				s = cells[c].Value
			}
			if guard && formulaStart(s) {
				s = "'" + s
			}
			if !w.field(s) {
				p := issue(IssueQuoting, "the field needs quotes")
				p.Row = gen.NewOptInt64(row)
				p.Column = gen.NewOptInt(c + 1)
				is.add(p)
			}
		}
		w.out.WriteString(w.eol)
		if w.enc == nil {
			file.Write(w.out.Bytes())
			return
		}
		b, err := w.enc.Bytes(w.out.Bytes())
		if err != nil {
			p := issue(IssueUnencodable, unencodable(w.out.String(), w.enc, enc))
			p.Row = gen.NewOptInt64(row)
			is.add(p)
			return
		}
		file.Write(b)
	}
	if req.Header.Or(true) {
		writeRow(0, nil, t.Columns)
	}
	for i, r := range t.Rows {
		if err := a.err(); err != nil {
			return gen.WriteResult{}, err
		}
		writeRow(int64(i+1), r, nil)
		if int64(file.Len()) > l.FileBytes {
			is.add(issue(IssueLimit, fmt.Sprintf("file_bytes (%d): the file would be larger", l.FileBytes)))
			break
		}
	}
	if is.count > 0 {
		return gen.WriteResult{Problems: is.list}, nil
	}
	return gen.WriteResult{Valid: true, Problems: []gen.Issue{}, File: gen.NewOptString(base64.StdEncoding.EncodeToString(file.Bytes())),
		Bytes: gen.NewOptInt64(int64(file.Len()))}, nil
}

// unencodable names the first character of s the charset cannot write.
func unencodable(s string, e *encoding.Encoder, enc charset.Encoding) string {
	for _, r := range s {
		if _, err := e.String(string(r)); err != nil {
			return fmt.Sprintf("%s cannot write %q (U+%04X)", enc.Name(), r, r)
		}
	}
	return enc.Name() + " cannot write the row"
}

// checkTable checks a request's table: distinct column names, rows as long as the columns, within the cells limit.
func checkTable(t gen.Table, l Limits) error {
	seen := make(map[string]bool, len(t.Columns))
	for _, c := range t.Columns {
		if seen[c] {
			return badRequest("table.columns: %q is there twice", c)
		}
		seen[c] = true
	}
	if int64(len(t.Rows))*int64(max(len(t.Columns), 1)) > l.Cells {
		return badRequest("table: more cells than the cells limit (%d)", l.Cells)
	}
	for i, r := range t.Rows {
		if len(r) != len(t.Columns) {
			return badRequest("table.rows[%d] has %d cells for %d columns", i, len(r), len(t.Columns))
		}
	}
	return nil
}
