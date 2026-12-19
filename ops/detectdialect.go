package ops

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ZhijieGears/gearkit/go/charset"

	"github.com/ZhijieGears/tablefile/gen"
)

// defaultDelimiters are the delimiters detection considers when the request names none (contract/openapi.yaml,
// DetectRequest.delimiters).
const defaultDelimiters = ",;\t|: "

// detectionText is how much of the sample the dialect is scored on: enough records to tell, bounded work.
const detectionText = 128 << 10

// detected is a dialect found by detectDialect.
type detected struct {
	d          dialect
	ok         bool // false when the sample has no record
	header     bool
	fields     int
	confidence float64
}

// detectDialect scores every dialect that could have produced the text as CleverCSV does (van den Burg, Nazábal and
// Sutton, "Wrangling messy CSV files by detecting row and type patterns", Data Mining and Knowledge Discovery 33
// (2019), section 4; https://github.com/alan-turing-institute/CleverCSV, MIT): the pattern score, how consistently
// the records have the same number of fields, times the type score, the share of cells of a known type.
func detectDialect(text string, complete bool, delimiters string) detected {
	text = cutText(text, complete)
	if strings.TrimSpace(text) == "" {
		return detected{d: dialect{delim: ',', quote: '"', quoting: true}}
	}
	var best detected
	bestScore := -1.0
	quotes := []byte{0}
	for _, q := range []byte{'"', '\''} {
		if strings.IndexByte(text, q) >= 0 {
			quotes = append(quotes, q)
		}
	}
	escapes := []byte{0}
	if strings.IndexByte(text, '\\') >= 0 {
		escapes = append(escapes, '\\')
	}
	delims := []byte{}
	for i := 0; i < len(delimiters); i++ {
		if strings.IndexByte(text, delimiters[i]) >= 0 {
			delims = append(delims, delimiters[i])
		}
	}
	if len(delims) == 0 {
		delims = append(delims, delimiters[0])
	}
	for _, del := range delims {
		for _, q := range quotes {
			if q == del {
				continue
			}
			for _, e := range escapes {
				d := dialect{delim: del, quote: q, quoting: q != 0, escape: e, escaping: e != 0}
				recs := sampleRecords(text, true, d)
				score := patternScore(recs) * typeScore(recs)
				// Ties keep the earlier dialect: the delimiters in the order given, quotes before none, no escape first.
				if score > bestScore+1e-12 || bestScore < 0 {
					bestScore = score
					best = detected{d: d, ok: len(recs) > 0, fields: modeLength(recs)}
					if len(recs) > 0 {
						best.confidence = min(1, score/float64(len(recs)))
					}
				}
			}
		}
	}
	// A dialect whose quote never quotes anything is the same as one without; report the usual quote then.
	if !best.d.quoting {
		best.d.quote, best.d.quoting = '"', true
		if best.d.delim == '"' {
			best.d.quote = '\''
		}
	}
	best.header = detectHeader(sampleRecords(text, true, best.d))
	return best
}

// cutText keeps whole lines of at most detectionText bytes; a cut sample loses its last, maybe partial, line.
func cutText(text string, complete bool) string {
	if len(text) > detectionText {
		text, complete = text[:detectionText], false
	}
	if !complete {
		if i := strings.LastIndexAny(text, "\r\n"); i > 0 {
			text = text[:i+1]
		}
	}
	return text
}

// sampleRecords parses UTF-8 text in a dialect.
func sampleRecords(text string, complete bool, d dialect) [][]string {
	text = cutText(text, complete)
	s := newCSVScanner(strings.NewReader(text), d, 0, true, 0, 1, DefaultLimits())
	var out [][]string
	for s.next() && len(out) < 5000 {
		rec := make([]string, len(s.rec.ends))
		for f := range rec {
			rec[f] = string(s.field(f))
		}
		out = append(out, rec)
	}
	return out
}

// patternScore is CleverCSV's P: (1/K) sum over the K distinct record lengths L of N_L (L-1)/L, with N_L the
// records of length L and a length of 1 counted as 0.001 (section 4.1 of the paper).
func patternScore(recs [][]string) float64 {
	if len(recs) == 0 {
		return 0
	}
	counts := map[int]int{}
	for _, r := range recs {
		counts[len(r)]++
	}
	sum := 0.0
	for l, n := range counts {
		w := float64(l-1) / float64(l)
		if l == 1 {
			w = 0.001
		}
		sum += float64(n) * w
	}
	return sum / float64(len(counts))
}

// typeScore is CleverCSV's T: the share of cells of a known type, at least 1e-10 so that it never zeroes P.
func typeScore(recs [][]string) float64 {
	cells, known := 0, 0
	for _, r := range recs {
		for _, c := range r {
			cells++
			if cellKind(c) != kindText {
				known++
			}
		}
	}
	if cells == 0 || known == 0 {
		return 1e-10
	}
	return float64(known) / float64(cells)
}

func modeLength(recs [][]string) int {
	counts := map[int]int{}
	best, bestN := 0, 0
	for _, r := range recs {
		counts[len(r)]++
		if n := counts[len(r)]; n > bestN || n == bestN && len(r) > best {
			best, bestN = len(r), n
		}
	}
	return best
}

type kind uint8

const (
	kindText kind = iota
	kindEmpty
	kindNumber
	kindDate
	kindTime
	kindBoolean
	kindURL
	kindEmail
	kindNA
	kindWord
)

// cellKind is the type of a cell as CleverCSV's type detection (clevercsv/detect_type.py) recognises them: empty,
// numbers (signs, grouping, decimal comma or point, exponents, percentages and currency signs), dates, times and
// date-times, booleans, URLs, e-mail addresses and the usual texts of missing values; one word of letters is also
// known (CleverCSV's "unicode alphanumeric" class) and anything else text.
func cellKind(c string) kind {
	c = strings.TrimSpace(c)
	switch {
	case c == "":
		return kindEmpty
	case isNumberCell(c):
		return kindNumber
	case isDateCell(c):
		return kindDate
	case isTimeCell(c):
		return kindTime
	}
	if i := strings.IndexAny(c, "T "); i > 0 && isDateCell(c[:i]) && isTimeCell(strings.TrimRight(c[i+1:], "Z")) {
		return kindDate
	}
	switch strings.ToLower(c) {
	case "true", "false", "yes", "no":
		return kindBoolean
	case "na", "n/a", "nan", "null", "none", "#n/a", "-", "--", "nil":
		return kindNA
	}
	if strings.HasPrefix(c, "http://") || strings.HasPrefix(c, "https://") || strings.HasPrefix(c, "www.") {
		return kindURL
	}
	if at := strings.IndexByte(c, '@'); at > 0 && strings.Contains(c[at:], ".") && !strings.ContainsAny(c, " ,;") {
		return kindEmail
	}
	if isWord(c) {
		return kindWord
	}
	return kindText
}

func isWord(c string) bool {
	for _, r := range c {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' && r != '.' {
			return false
		}
	}
	return true
}

func isNumberCell(c string) bool {
	c = strings.TrimSuffix(c, "%")
	for _, sym := range []string{"$", "€", "£", "¥", "₹", "₩"} {
		c = strings.TrimSuffix(strings.TrimPrefix(c, sym), sym)
	}
	c = strings.TrimSpace(c)
	if numberText(c) {
		return true
	}
	// Grouped or with a decimal comma: 1,234.5 1.234,5 1 234,5 1'234.5
	digits, seps := 0, 0
	for i, r := range c {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case (r == '+' || r == '-') && i == 0:
		case r == ',' || r == '.' || r == '\'' || r == ' ' || r == '\u00a0' || r == '\u202f':
			seps++
		default:
			return false
		}
	}
	return digits > 0 && seps <= digits/2+1
}

func isDateCell(c string) bool {
	if _, ok := parseDate(c); ok {
		return true
	}
	for _, sep := range []string{"/", ".", "-"} {
		parts := strings.Split(c, sep)
		if len(parts) != 3 {
			continue
		}
		ok := true
		for _, p := range parts {
			if !digitsOnly(p) || len(p) > 4 {
				ok = false
			}
		}
		if ok && (len(parts[0]) == 4 || len(parts[2]) == 4 || len(parts[2]) == 2) {
			return true
		}
	}
	return false
}

func isTimeCell(c string) bool {
	if i := strings.IndexAny(c, "+-"); i > 0 {
		c = c[:i]
	}
	_, ok := parseTime(c, "ns")
	return ok
}

// detectHeader decides whether the first record names the columns, as Python's csv.Sniffer.has_header does
// (Lib/csv.py of Python 3.14): each column votes for a header when its first cell is of another kind than the cells
// below it, or when the cells below all have one length and the first another; against when they agree. Columns
// whose cells below are all text and of mixed lengths abstain. Unlike Python, a vote on kinds weighs two.
func detectHeader(recs [][]string) bool {
	if len(recs) < 2 {
		return false
	}
	head := recs[0]
	body := recs[1:min(len(recs), 21)]
	votes := 0
	for c := range head {
		kinds := map[kind]int{}
		lengths := map[int]int{}
		n := 0
		for _, r := range body {
			if c >= len(r) {
				continue
			}
			n++
			k := cellKind(r[c])
			if k == kindWord {
				k = kindText
			}
			kinds[k]++
			lengths[utf8.RuneCountInString(r[c])]++
		}
		if n == 0 {
			continue
		}
		hk := cellKind(head[c])
		if hk == kindWord {
			hk = kindText
		}
		if len(kinds) == 1 || len(kinds) == 2 && kinds[kindEmpty] > 0 {
			var bodyKind kind
			for k := range kinds {
				if k != kindEmpty {
					bodyKind = k
				}
			}
			if bodyKind != kindText {
				// A type that differs counts twice as much as a length that does: it rarely happens by chance.
				if hk != bodyKind && hk != kindEmpty {
					votes += 2
				} else {
					votes -= 2
				}
				continue
			}
		}
		if len(lengths) == 1 {
			for l := range lengths {
				if l != utf8.RuneCountInString(head[c]) {
					votes++
				} else {
					votes--
				}
			}
		}
	}
	return votes > 0
}

// DetectCSV is detectCsv for one file.
func DetectCSV(f gen.File, req *gen.DetectRequest, l Limits) (gen.DetectResult, error) {
	is := newIssues(l.Problems)
	b, bad := fileBytes(f, l)
	if bad != nil {
		return gen.DetectResult{Problems: []gen.Issue{*bad}}, nil
	}
	declared, err := declaredCharset(req.Encoding)
	if err != nil {
		return gen.DetectResult{}, err
	}
	delims := req.Delimiters.Or(defaultDelimiters)
	for i := 0; i < len(delims); i++ {
		if delims[i] >= 0x80 || delims[i] == '\r' || delims[i] == '\n' || delims[i] == '"' || delims[i] == '\'' {
			return gen.DetectResult{}, badRequest("delimiters must be ASCII characters other than CR, LF and quotes")
		}
	}
	cs := resolveCharset(b, declared, l, is)
	smp, complete := sample(b, cs.bom, l)
	text := decodeSample(smp, cs.enc)
	if cs.enc != charset.UTF8 && strings.Contains(text, "\uFFFD") && !strings.Contains(string(smp), "\uFFFD") {
		is.add(issue(IssueEncodingInvalid, "bytes not valid in "+cs.enc.Name()+" became U+FFFD"))
	}
	det := detectDialect(text, complete, delims)
	res := gen.DetectResult{Valid: true, Problems: is.list, Encoding: gen.NewOptEncodingResult(cs.result()),
		Dialect: gen.NewOptDialect(det.d.result(lineEnding(text))), Header: gen.NewOptBool(det.header),
		Fields: gen.NewOptInt(det.fields), Confidence: gen.NewOptFloat64(det.confidence)}
	return res, nil
}
