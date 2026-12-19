package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/unicode/norm"
)

var dialects = []csvDialect{
	{",", `"`, "\r\n"},
	{";", `"`, "\n"},
	{"\t", `"`, "\n"},
	{"|", `"`, "\r\n"},
	{",", `'`, "\n"},
}

// for1258 writes Vietnamese as windows-1258 holds it: the letters with breve, circumflex and horn precomposed, the
// tone marks as combining characters after them (Microsoft's code page 1258).
func for1258(s string) string {
	var b strings.Builder
	for _, r := range norm.NFC.String(s) {
		if _, err := charmap.Windows1258.NewEncoder().String(string(r)); err == nil {
			b.WriteRune(r)
			continue
		}
		var base, tones []rune
		for _, x := range norm.NFD.String(string(r)) {
			switch x {
			case 0x0300, 0x0301, 0x0303, 0x0309, 0x0323:
				tones = append(tones, x)
			default:
				base = append(base, x)
			}
		}
		b.WriteString(norm.NFC.String(string(base)))
		b.WriteString(string(tones))
	}
	return b.String()
}

func textRows(t text) [][]string {
	if t.charset != "windows-1258" {
		return t.rows
	}
	out := make([][]string, len(t.rows))
	for i, r := range t.rows {
		for _, c := range r {
			out[i] = append(out[i], for1258(c))
		}
	}
	return out
}

// withNumbers adds a number and a date column to a text's table: real exports have them, and they tell a header
// from the rows below it.
func withNumbers(rows [][]string) [][]string {
	out := make([][]string, len(rows))
	for i, r := range rows {
		if i == 0 {
			out[i] = append([]string{"ID"}, append(append([]string{}, r...), "2024")...)
			continue
		}
		out[i] = append([]string{strconv.Itoa(1000 + i)}, append(append([]string{}, r...), fmt.Sprintf("2024-03-%02d", i))...)
	}
	return out
}

func encode(label, s string) []byte {
	e, err := htmlindex.Get(label)
	if err != nil {
		panic(label)
	}
	b, err := e.NewEncoder().Bytes([]byte(s))
	if err != nil {
		panic(fmt.Sprintf("%s: %v", label, err))
	}
	return b
}

func utf16le(s string, bom bool) []byte {
	var b []byte
	if bom {
		b = append(b, 0xFF, 0xFE)
	}
	for _, u := range utf16.Encode([]rune(s)) {
		b = append(b, byte(u), byte(u>>8))
	}
	return b
}

func detected(name, source string) m { return m{"name": name, "source": source} }

func detectCases() []m {
	var out []m
	for i, t := range texts {
		rows := withNumbers(textRows(t))
		d := dialects[i%len(dialects)]
		raw := encode(t.charset, d.write(rows))
		out = append(out, m{"note": t.lang + " in " + t.charset + ", delimiter " + strconv.Quote(d.delim), "file": b64(raw),
			"valid": true, "problems": []m{}, "encoding": detected(t.expect, "detected"), "dialect": dialectResult(d, rows),
			"header": true, "fields": len(rows[0])})
	}
	plain := withNumbers([][]string{{"name", "city"}, {"Ana", "Lima"}, {"Bo", "Oslo"}, {"Cy", "Rome"}})
	utf8Rows := withNumbers(texts[0].rows)
	for _, c := range []struct {
		note string
		raw  []byte
		enc  m
		d    csvDialect
		rows [][]string
	}{
		{"ASCII only: UTF-8 by default", []byte(dialects[0].write(plain)), detected("UTF-8", "default"), dialects[0], plain},
		{"valid UTF-8 without a byte order mark", []byte(dialects[1].write(utf8Rows)), detected("UTF-8", "detected"), dialects[1], utf8Rows},
		{"UTF-8 with a byte order mark", append([]byte("\xEF\xBB\xBF"), dialects[0].write(utf8Rows)...), detected("UTF-8", "bom"), dialects[0], utf8Rows},
		{"UTF-16LE with a byte order mark", utf16le(dialects[2].write(utf8Rows), true), detected("UTF-16LE", "bom"), dialects[2], utf8Rows},
		{"UTF-16LE without a byte order mark", utf16le(dialects[0].write(plain), false), detected("UTF-16LE", "detected"), dialects[0], plain},
		{"gb18030 with its byte order mark 84 31 95 33", append([]byte{0x84, 0x31, 0x95, 0x33}, encode("gb18030", dialects[1].write(withNumbers(texts[15].rows)))...), detected("gb18030", "bom"), dialects[1], withNumbers(texts[15].rows)},
	} {
		out = append(out, m{"note": c.note, "file": b64(c.raw), "valid": true, "problems": []m{}, "encoding": c.enc,
			"dialect": dialectResult(c.d, c.rows), "header": true, "fields": len(c.rows[0])})
	}
	// A declared legacy charset over UTF-8 bytes: read as UTF-8 and reported (gearkit charset.Mislabeled).
	out = append(out, m{"note": "UTF-8 declared as windows-1252", "params": m{"encoding": "windows-1252"},
		"file": b64([]byte(dialects[1].write(utf8Rows))), "valid": true,
		"problems": []m{{"code": "encoding_mislabeled"}}, "encoding": detected("UTF-8", "mislabeled"),
		"dialect": dialectResult(dialects[1], utf8Rows), "header": true, "fields": len(utf8Rows[0])})
	out = append(out, m{"note": "declared and right", "params": m{"encoding": "Shift_JIS"},
		"file": b64(encode("shift_jis", dialects[0].write(withNumbers(texts[17].rows)))), "valid": true, "problems": []m{},
		"encoding": detected("Shift_JIS", "declared"), "dialect": dialectResult(dialects[0], withNumbers(texts[17].rows)), "header": true,
		"fields": len(withNumbers(texts[17].rows)[0])})
	// RFC 4180 section 2, rules 6 and 7: quoted fields with the delimiter, a line break and doubled quotes.
	rfc := "\"aaa\",\"b\r\nbb\",\"ccc\"\r\nzzz,yyy,xxx\r\n\"a\"\"b\",2,3\r\n"
	out = append(out, m{"note": "RFC 4180 section 2 rules 6 and 7", "source": "https://www.rfc-editor.org/rfc/rfc4180#section-2",
		"file": b64([]byte(rfc)), "valid": true, "problems": []m{}, "encoding": detected("UTF-8", "default"),
		"dialect": m{"delimiter": ",", "quote": `"`, "escape": "", "comment": "", "line_ending": "crlf"}, "header": false, "fields": 3})
	return out
}

func stringSchema(names []string) []m {
	out := make([]m, len(names))
	for i, n := range names {
		out[i] = m{"name": n, "type": "string", "nullable": true}
	}
	return out
}

func cells(rows [][]string) [][]any {
	out := make([][]any, len(rows))
	for i, r := range rows {
		out[i] = make([]any, len(r))
		for j, c := range r {
			out[i][j] = c
		}
	}
	return out
}

// readResult is a whole file read with a header.
func readResult(enc m, d m, rows [][]string, problems []m) m {
	if problems == nil {
		problems = []m{}
	}
	return m{"valid": true, "problems": problems, "problems_count": len(problems), "encoding": enc, "dialect": d,
		"header": true, "schema": stringSchema(rows[0]), "table": m{"columns": rows[0], "rows": cells(rows[1:])},
		"records": len(rows) - 1, "more": false}
}

func readCases() []m {
	var out []m
	for i, t := range texts {
		if i%3 != 0 {
			continue
		}
		rows := withNumbers(textRows(t))
		d := dialects[i%len(dialects)]
		res := readResult(detected(t.expect, "detected"), dialectResult(d, rows), rows, nil)
		res["note"], res["file"] = t.lang+" in "+t.charset+", detected", b64(encode(t.charset, d.write(rows)))
		out = append(out, res)
	}
	// Shift_JIS trail bytes that equal the delimiter | and the escape \ (ソ is 83 5C, 表 is 95 5C, 欄 is 97 97).
	sj := [][]string{{"品名", "説明"}, {"ソース", "表示|欄"}, {"能力", "予定表"}}
	sjd := csvDialect{"|", `"`, "\n"}
	res := readResult(detected("Shift_JIS", "declared"), m{"delimiter": "|", "quote": `"`, "escape": `\`, "comment": "", "line_ending": "lf"}, sj, nil)
	res["note"] = "Shift_JIS whose trail bytes are | and \\, delimiter | and escape \\ given"
	res["params"] = m{"encoding": "shift_jis", "dialect": m{"delimiter": "|", "quote": `"`, "escape": `\`}, "header": true}
	res["file"] = b64(encode("shift_jis", sjd.write(sj)))
	out = append(out, res)
	// RFC 4180 section 2 examples, read without a header.
	for _, c := range []struct {
		note, in string
		rows     [][]string
	}{
		{"rule 1: CRLF ends a record", "aaa,bbb,ccc\r\nzzz,yyy,xxx\r\n", [][]string{{"aaa", "bbb", "ccc"}, {"zzz", "yyy", "xxx"}}},
		{"rule 2: the last record may lack its CRLF", "aaa,bbb,ccc\r\nzzz,yyy,xxx", [][]string{{"aaa", "bbb", "ccc"}, {"zzz", "yyy", "xxx"}}},
		{"rule 5: quoted fields", "\"aaa\",\"bbb\",\"ccc\"\r\nzzz,yyy,xxx\r\n", [][]string{{"aaa", "bbb", "ccc"}, {"zzz", "yyy", "xxx"}}},
		{"rule 6: line breaks and commas inside quotes", "\"aaa\",\"b\r\nbb\",\"ccc\"\r\nzzz,yyy,xxx\r\n", [][]string{{"aaa", "b\r\nbb", "ccc"}, {"zzz", "yyy", "xxx"}}},
		{"rule 7: a doubled quote is a quote", "\"aaa\",\"b\"\"bb\",\"ccc\"\r\n", [][]string{{"aaa", "b\"bb", "ccc"}}},
	} {
		names := []string{"column_1", "column_2", "column_3"}
		out = append(out, m{"note": "RFC 4180 section 2 " + c.note, "source": "https://www.rfc-editor.org/rfc/rfc4180#section-2",
			"params": m{"header": false, "dialect": m{"delimiter": ",", "quote": `"`}}, "file": b64([]byte(c.in)),
			"valid": true, "problems": []m{}, "problems_count": 0, "encoding": detected("UTF-8", "default"),
			"dialect": m{"delimiter": ",", "quote": `"`, "escape": "", "comment": "", "line_ending": "crlf"}, "header": false,
			"schema": stringSchema(names), "table": m{"columns": names, "rows": cells(c.rows)}, "records": len(c.rows), "more": false})
	}
	out = append(out, malformedCases()...)
	out = append(out, typedCases()...)
	out = append(out, windowCases()...)
	return out
}

func given(p m) m {
	p["dialect"] = m{"delimiter": ",", "quote": `"`}
	return p
}

var commaQuote = m{"delimiter": ",", "quote": `"`, "escape": "", "comment": "", "line_ending": "lf"}

// malformedCases are records real files break RFC 4180 with; the contract (readCsv) says how they read.
func malformedCases() []m {
	type pr = m
	var out []m
	add := func(note, in string, header []string, rows [][]any, problems []m) {
		out = append(out, m{"note": note, "params": given(m{"header": true}), "file": b64([]byte(in)), "valid": true,
			"problems": problems, "problems_count": len(problems), "encoding": detected("UTF-8", "default"), "dialect": commaQuote,
			"header": true, "schema": stringSchema(header), "table": m{"columns": header, "rows": rows}, "records": len(rows), "more": false})
	}
	add("a stray quote inside an unquoted field is text", "a,b\n1,x\"y\n", []string{"a", "b"}, [][]any{{"1", `x"y`}},
		[]m{pr{"code": "stray_quote", "record": 2, "line": 2, "offset": 7, "row": 1, "column": 2}})
	add("text after a closing quote is kept", "a,b\n1,\"x\"y\n", []string{"a", "b"}, [][]any{{"1", "xy"}},
		[]m{pr{"code": "stray_quote", "record": 2, "line": 2, "offset": 9, "row": 1, "column": 2}})
	add("too few and too many fields", "a,b\n1\n2,3,4\n", []string{"a", "b"}, [][]any{{"1", nil}, {"2", "3"}},
		[]m{pr{"code": "field_count", "record": 2, "line": 2, "offset": 4, "row": 1}, pr{"code": "field_count", "record": 3, "line": 3, "offset": 6, "row": 2}})
	add("an unterminated quote runs to the end of the file", "a,b\n1,\"open\n2,3\n", []string{"a", "b"}, [][]any{{"1", "open\n2,3\n"}},
		[]m{pr{"code": "unterminated_quote", "record": 2, "line": 2, "offset": 6, "row": 1, "column": 2}})
	add("an empty or repeated header name is renamed", "a,,a\n1,2,3\n", []string{"a", "column_2", "a_2"}, [][]any{{"1", "2", "3"}},
		[]m{pr{"code": "column_renamed", "record": 1, "column": 2}, pr{"code": "column_renamed", "record": 1, "column": 3}})
	add("CR alone and empty lines", "a,b\r1,2\r\r\n3,4\n\n", []string{"a", "b"}, [][]any{{"1", "2"}, {"3", "4"}}, []m{})
	out[len(out)-1]["dialect"] = m{"delimiter": ",", "quote": `"`, "escape": "", "comment": "", "line_ending": "cr"}
	add("bytes not valid in the declared UTF-8 become U+FFFD", "a,b\n1,caf\xe9\n", []string{"a", "b"}, [][]any{{"1", "caf\uFFFD"}},
		[]m{pr{"code": "encoding_invalid"}})
	out[len(out)-1]["params"].(m)["encoding"] = "utf-8"
	out[len(out)-1]["encoding"] = detected("UTF-8", "declared")
	return out
}

func typedCases() []m {
	header := []string{"n", "amount", "day", "at", "ok"}
	schema := []m{
		{"name": "n", "type": "int32", "nullable": true},
		{"name": "amount", "type": "decimal", "nullable": true, "precision": 12, "scale": 2},
		{"name": "day", "type": "date", "nullable": true},
		{"name": "at", "type": "timestamp", "nullable": true, "unit": "ms", "timezone": "UTC"},
		{"name": "ok", "type": "boolean", "nullable": true},
	}
	in := "n;amount;day;at;ok\n1;1.234,5;2024-02-29;2024-03-31 02:30:00;ja\n2;-0,05;2023-02-29;2024-10-27T02:30:00+02:00;no\n;12;2024-01-01;2024-01-01T00:00:00.5Z;Yes\n"
	return []m{{"note": "typed columns: grouping and a decimal comma, ISO 8601 dates and timestamps read in Europe/Madrid",
		"params": m{"header": true, "dialect": m{"delimiter": ";", "quote": `"`}, "decimal_separator": ",", "grouping_separator": ".",
			"columns": []m{{"name": "n", "type": "int32"}, {"name": "amount", "type": "decimal", "precision": 12, "scale": 2},
				{"name": "day", "type": "date"}, {"name": "at", "type": "timestamp", "unit": "ms", "timezone": "Europe/Madrid"},
				{"name": "ok", "type": "boolean"}}},
		"file": b64([]byte(in)), "valid": true,
		"problems": []m{
			{"code": "type", "record": 2, "line": 2, "offset": 19, "row": 1, "column": 5},
			{"code": "type", "record": 3, "line": 3, "offset": 63, "row": 2, "column": 3},
		},
		"problems_count": 2, "encoding": detected("UTF-8", "default"),
		"dialect": m{"delimiter": ";", "quote": `"`, "escape": "", "comment": "", "line_ending": "lf"}, "header": true,
		"schema": schema, "table": m{"columns": header, "rows": [][]any{
			// 2024-03-31 02:30 does not exist in Madrid (clocks go from 02:00 to 03:00): the offset before, +01:00.
			{"1", "1234.50", "2024-02-29", "2024-03-31T01:30:00.000Z", nil},
			{"2", "-0.05", nil, "2024-10-27T00:30:00.000Z", "false"},
			{nil, "12.00", "2024-01-01", "2024-01-01T00:00:00.500Z", "true"},
		}}, "records": 3, "more": false}}
}

// windowCases read a page of rows and the next from where the first stopped.
func windowCases() []m {
	var b strings.Builder
	b.WriteString("id,name\n")
	rows := [][]any{}
	offsets := []int{}
	for i := 1; i <= 10; i++ {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d,item %d\n", i, i)
		rows = append(rows, []any{strconv.Itoa(i), fmt.Sprintf("item %d", i)})
	}
	in := b64([]byte(b.String()))
	page := func(note string, params m, from, to int, next bool) m {
		c := m{"note": note, "params": params, "file": in, "valid": true, "problems": []m{}, "problems_count": 0,
			"encoding": detected("UTF-8", "default"), "dialect": commaQuote, "header": true,
			"schema": stringSchema([]string{"id", "name"}), "table": m{"columns": []string{"id", "name"}, "rows": rows[from-1 : to]},
			"records": to, "more": next}
		if next {
			c["next"] = m{"record": to + 2, "line": to + 2, "offset": offsets[to]}
		}
		return c
	}
	return []m{
		page("rows 3 to 5 of 10", given(m{"header": true, "rows": m{"first": 3, "count": 3}}), 3, 5, true),
		page("rows 6 to 10 from where the last page stopped", given(m{"header": true, "rows": m{"first": 6, "count": 5},
			"start": m{"record": 7, "line": 7, "offset": offsets[5]}}), 6, 10, false),
	}
}

func writeCases() []m {
	table := m{"columns": []string{"id", "note", "formula"}, "rows": [][]any{
		{"1", "plain", "=1+1"},
		{"2", "with, comma", "@SUM(A1)"},
		{"3", "say \"hi\"", nil},
		{"4", "two\nlines", "-2"},
	}}
	rfcOut := "id,note,formula\r\n1,plain,=1+1\r\n2,\"with, comma\",@SUM(A1)\r\n3,\"say \"\"hi\"\"\",\r\n4,\"two\nlines\",-2\r\n"
	guarded := "\"id\";\"note\";\"formula\"\n\"1\";\"plain\";\"'=1+1\"\n\"2\";\"with, comma\";\"'@SUM(A1)\"\n\"3\";\"say \"\"hi\"\"\";\"NULL\"\n\"4\";\"two\nlines\";\"'-2\"\n"
	out := []m{
		{"note": "RFC 4180: quotes only where needed, CRLF, doubled quotes", "source": "https://www.rfc-editor.org/rfc/rfc4180#section-2",
			"request": m{"table": table},
			"valid": true, "problems": []m{}, "file": b64([]byte(rfcOut)), "bytes": len(rfcOut)},
		{"note": "formula guard (OWASP CSV injection), semicolons, LF, every field quoted, NULL text",
			"source": "https://owasp.org/www-community/attacks/CSV_Injection",
			"request": m{"table": table, "formula_guard": true, "quoting": "all", "null_text": "NULL",
				"dialect": m{"delimiter": ";", "quote": `"`, "line_ending": "lf"}},
			"valid": true, "problems": []m{}, "file": b64([]byte(guarded)), "bytes": len(guarded)},
	}
	gbk := encode("gbk", "姓名,城市\r\n张伟,北京\r\n")
	out = append(out, m{"note": "GBK, whose byte order mark is none",
		"request": m{"table": m{"columns": []string{"姓名", "城市"}, "rows": [][]any{{"张伟", "北京"}}}, "encoding": "gbk", "bom": true},
		"valid": true, "problems": []m{}, "file": b64(gbk), "bytes": len(gbk)})
	bom := append([]byte("\xEF\xBB\xBF"), "a\r\nä\r\n"...)
	out = append(out, m{"note": "UTF-8 with its byte order mark for spreadsheet programs",
		"request": m{"table": m{"columns": []string{"a"}, "rows": [][]any{{"ä"}}}, "bom": true},
		"valid": true, "problems": []m{}, "file": b64(bom), "bytes": len(bom)})
	out = append(out, m{"note": "a character the charset cannot write",
		"request": m{"table": m{"columns": []string{"a"}, "rows": [][]any{{"ok"}, {"日本"}}}, "encoding": "windows-1252"},
		"valid": false, "problems": []m{{"code": "unencodable", "row": 2}}})
	out = append(out, m{"note": "quoting none and a field that needs quotes",
		"request": m{"table": m{"columns": []string{"a"}, "rows": [][]any{{"x,y"}}}, "quoting": "none"},
		"valid": false, "problems": []m{{"code": "quoting", "row": 1, "column": 1}}})
	return out
}
