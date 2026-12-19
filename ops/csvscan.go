package ops

import (
	"errors"
	"io"

	"github.com/ZhijieGears/gearkit/go/charset"

	"github.com/ZhijieGears/tablefile/gen"
)

// dialect is a CSV dialect with its characters as bytes: every one is ASCII (contract/openapi.yaml, Dialect).
type dialect struct {
	delim, quote, escape, comment byte
	quoting, escaping, commenting bool
}

// scanProblem is a problem the scanner found in a record.
type scanProblem struct {
	code   gen.IssueCode
	line   int64
	offset int64
	field  int // 1-based; 0 for the record
	detail string
}

// record is one CSV record: its fields' raw bytes (in the file's charset, quotes and escapes removed) in arena.
type record struct {
	number, line, offset int64
	ends                 []int // the end of each field in arena
	over                 []bool
	total                int // the fields, those past the fields limit included
	problems             []scanProblem
}

// csvScanner splits a stream of bytes in an ASCII-compatible charset into records ([RFC 4180] section 2, with the
// deviations of contract/openapi.yaml readCsv). It reads src in chunks, so its memory is the chunk and the record.
// Bytes of a multi-byte charset's characters are stepped over with charset.CharLen (gearkit charset), since their
// trail bytes may equal a delimiter or an escape.
type csvScanner struct {
	src   io.Reader
	buf   []byte
	i, n  int
	eof   bool
	base  int64 // the file offset of buf[0]
	line  int64
	multi charset.Encoding // the charset to step with; 0 when every byte above 0x7F stands alone
	exact bool             // offsets are offsets in the file
	d     dialect
	// special marks the bytes that end a run of plain bytes outside and inside quotes.
	outside, inside [256]bool
	fieldMax        int
	fieldsMax       int
	arena           []byte
	rec             record
	records         int64
	readErr         error
}

const chunk = 64 << 10

func newCSVScanner(src io.Reader, d dialect, multi charset.Encoding, exact bool, base int64, line int64, l Limits) *csvScanner {
	s := &csvScanner{src: src, buf: make([]byte, chunk), d: d, multi: multi, exact: exact, base: base, line: line,
		fieldMax: l.FieldBytes, fieldsMax: l.Fields}
	for _, b := range []byte{'\r', '\n'} {
		s.outside[b], s.inside[b] = true, true
	}
	s.outside[d.delim] = true
	if d.quoting {
		s.outside[d.quote], s.inside[d.quote] = true, true
	}
	if d.escaping {
		s.outside[d.escape], s.inside[d.escape] = true, true
	}
	if multi != 0 {
		for b := 0x80; b < 0x100; b++ {
			s.outside[b], s.inside[b] = true, true
		}
	}
	return s
}

// fill makes at least want bytes available at s.i unless the stream ends first; it gives the bytes available.
func (s *csvScanner) fill(want int) int {
	for s.n-s.i < want && !s.eof {
		if s.i > 0 {
			copy(s.buf, s.buf[s.i:s.n])
			s.base += int64(s.i)
			s.n -= s.i
			s.i = 0
		}
		if s.n == len(s.buf) {
			s.buf = append(s.buf, make([]byte, len(s.buf))...)
		}
		k, err := s.src.Read(s.buf[s.n:])
		s.n += k
		if err != nil {
			s.eof = true
			if !errors.Is(err, io.EOF) {
				s.readErr = err
			}
		}
	}
	return s.n - s.i
}

func (s *csvScanner) offset() int64 {
	if !s.exact {
		return -1
	}
	return s.base + int64(s.i)
}

func (s *csvScanner) problem(code gen.IssueCode, field int, detail string) {
	s.rec.problems = append(s.rec.problems, scanProblem{code: code, line: s.line, offset: s.offset(), field: field, detail: detail})
}

// appendField adds b to the current field, within the field limit.
func (s *csvScanner) appendField(b []byte) {
	f := len(s.rec.ends)
	if f >= s.fieldsMax || s.rec.over[f] {
		return
	}
	start := 0
	if f > 0 {
		start = s.rec.ends[f-1]
	}
	if len(s.arena)-start+len(b) > s.fieldMax {
		s.rec.over[f] = true
		s.arena = s.arena[:start]
		return
	}
	s.arena = append(s.arena, b...)
}

func (s *csvScanner) endField() {
	s.rec.total++
	f := len(s.rec.ends)
	if s.rec.total > s.fieldsMax {
		if s.rec.total == s.fieldsMax+1 {
			s.problem(IssueLimit, 0, "fields: the record's fields past the limit are left out")
		}
		return
	}
	if s.rec.over[f] {
		s.problem(IssueFieldTooLarge, f+1, "")
	}
	s.rec.ends = append(s.rec.ends, len(s.arena))
	s.rec.over = append(s.rec.over, false)
}

// newline consumes CR, LF or CRLF at s.i.
func (s *csvScanner) newline() {
	c := s.buf[s.i]
	s.i++
	if c == '\r' && s.fill(1) > 0 && s.buf[s.i] == '\n' {
		s.i++
	}
	s.line++
}

// plain copies the run of bytes at s.i up to the next byte in special, stepping over multi-byte characters; it
// stops at a special byte or at the end of the stream.
func (s *csvScanner) plain(special *[256]bool) {
	for {
		if s.fill(4) == 0 {
			return
		}
		j := s.i
		for j < s.n && !special[s.buf[j]] {
			j++
		}
		if j > s.i {
			s.appendField(s.buf[s.i:j])
			s.i = j
			continue
		}
		c := s.buf[s.i]
		if c < 0x80 || s.multi == 0 {
			return
		}
		k := s.multi.CharLen(s.buf[s.i:s.n], s.eof)
		if k == 0 {
			k = 1
		}
		s.appendField(s.buf[s.i : s.i+k])
		s.i += k
	}
}

// next scans the next record; false at the end of the stream. Empty lines and comment lines are skipped.
func (s *csvScanner) next() bool {
	s.arena = s.arena[:0]
	s.rec.ends = s.rec.ends[:0]
	s.rec.over = append(s.rec.over[:0], false)
	s.rec.problems = s.rec.problems[:0]
	s.rec.total = 0
	for {
		if s.fill(1) == 0 {
			return false
		}
		c := s.buf[s.i]
		if c == '\r' || c == '\n' {
			s.newline()
			continue
		}
		if s.d.commenting && c == s.d.comment {
			for s.fill(1) > 0 && s.buf[s.i] != '\r' && s.buf[s.i] != '\n' {
				s.i++
			}
			if s.fill(1) > 0 {
				s.newline()
			}
			continue
		}
		break
	}
	s.records++
	s.rec.number, s.rec.line, s.rec.offset = s.records, s.line, s.offset()
	for {
		// The start of a field.
		if s.fill(1) > 0 && s.d.quoting && s.buf[s.i] == s.d.quote {
			s.quoted()
		} else {
			s.plainField(false)
		}
		if s.fill(1) == 0 {
			s.endField()
			return true
		}
		c := s.buf[s.i]
		if c == s.d.delim {
			s.i++
			s.endField()
			continue
		}
		// CR or LF.
		s.endField()
		s.newline()
		return true
	}
}

// plainField reads an unquoted field, or the rest of a field after its closing quote (after true): up to the
// delimiter or the end of the line, a quote inside it kept as text and reported.
func (s *csvScanner) plainField(after bool) {
	stray := after
	if after {
		s.problem(IssueStrayQuote, len(s.rec.ends)+1, "text after the closing quote")
	}
	for {
		s.plain(&s.outside)
		if s.fill(1) == 0 {
			return
		}
		c := s.buf[s.i]
		if c == s.d.delim || c == '\r' || c == '\n' {
			return
		}
		if s.d.escaping && c == s.d.escape && s.d.escape != s.d.quote {
			s.escaped()
			continue
		}
		// The quote, inside an unquoted field.
		if !stray {
			s.problem(IssueStrayQuote, len(s.rec.ends)+1, "a quote inside an unquoted field")
			stray = true
		}
		s.appendField(s.buf[s.i : s.i+1])
		s.i++
	}
}

// quoted reads a quoted field from its opening quote: doubled quotes (or escaped ones, with an escape) are quotes,
// CR and LF are text; after the closing quote, anything before the delimiter is kept and reported.
func (s *csvScanner) quoted() {
	line, offset := s.line, s.offset()
	s.i++
	for {
		s.plain(&s.inside)
		if s.fill(1) == 0 {
			s.rec.problems = append(s.rec.problems, scanProblem{code: IssueUnterminatedQuote, line: line, offset: offset,
				field: len(s.rec.ends) + 1})
			return
		}
		c := s.buf[s.i]
		switch {
		case c == '\r' || c == '\n':
			start := s.i
			s.newline()
			s.appendField(s.buf[start:s.i])
		case s.d.escaping && c == s.d.escape && s.d.escape != s.d.quote:
			s.escaped()
		default: // the quote
			s.i++
			if s.fill(1) > 0 && s.buf[s.i] == s.d.quote && (!s.d.escaping || s.d.escape == s.d.quote) {
				s.appendField(s.buf[s.i : s.i+1])
				s.i++
				continue
			}
			if s.fill(1) == 0 {
				return
			}
			if c := s.buf[s.i]; c == s.d.delim || c == '\r' || c == '\n' {
				return
			}
			s.plainField(true)
			return
		}
	}
}

// escaped reads the escape at s.i and the character after it: that character as text (Python's csv escapechar,
// https://docs.python.org/3/library/csv.html#csv.Dialect.escapechar), the escape kept too when the character is
// not one it is needed for (the delimiter, the quote, itself, CR or LF), as writers then mean the escape itself.
func (s *csvScanner) escaped() {
	c := s.buf[s.i]
	s.i++
	if s.fill(1) == 0 {
		s.appendField([]byte{c})
		return
	}
	n := s.buf[s.i]
	k := 1
	if s.multi != 0 && n >= 0x80 {
		if k = s.multi.CharLen(s.buf[s.i:s.n], s.eof); k == 0 {
			k = 1
		}
	}
	if n != s.d.delim && n != s.d.quote && n != c && n != '\r' && n != '\n' {
		s.appendField([]byte{c})
	}
	if n == '\r' || n == '\n' {
		start := s.i
		s.newline()
		s.appendField(s.buf[start:s.i])
		return
	}
	s.appendField(s.buf[s.i : s.i+k])
	s.i += k
}

// field gives the raw bytes of field f of the current record.
func (s *csvScanner) field(f int) []byte {
	start := 0
	if f > 0 {
		start = s.rec.ends[f-1]
	}
	return s.arena[start:s.rec.ends[f]]
}

// position is where the next record starts.
func (s *csvScanner) position() (int64, int64, int64) {
	for {
		if s.fill(1) == 0 {
			break
		}
		c := s.buf[s.i]
		if c == '\r' || c == '\n' {
			s.newline()
			continue
		}
		break
	}
	return s.records + 1, s.line, s.offset()
}

// CountRecords scans RFC 4180 CSV in UTF-8 from r and counts its records, calling each every 100000 records: the
// streaming core alone, for the memory test and the benchmarks of large files.
func CountRecords(r io.Reader, each func()) (int64, error) {
	s := newCSVScanner(r, dialect{delim: ',', quote: '"', quoting: true}, 0, true, 0, 1, DefaultLimits())
	var n int64
	for s.next() {
		if n++; n%100000 == 0 && each != nil {
			each()
		}
	}
	return n, s.readErr
}
