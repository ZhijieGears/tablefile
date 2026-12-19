// Command make writes tests/cases/*.json: go run ./tests/make <dir> writes cases/<file> under dir (go run
// ./tests/make tests from the repository root to update them).
//
// Every CSV input is written here from the cells each case expects, in a dialect and a charset chosen here, so the
// expected results come from what was written into the input, never from a reader (launchpad gears/README.md
// section 2.4): those cases are source reference. Charsets are encoded with golang.org/x/text v0.45.0. The cases of
// the RFC 4180 examples and of the Parquet, Arrow and Avro files name their outside source.
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"strings"
)

type m = map[string]any

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./tests/make <dir>")
		os.Exit(2)
	}
	root, err := os.OpenRoot(os.Args[1])
	if err == nil {
		err = root.MkdirAll("cases", 0o750)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	tables, err := tableCases()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for name, f := range map[string]m{
		"detect-csv.json":  file("detectCsv", detectCases(), "encoding.confidence", "encoding.alternatives", "confidence"),
		"read-csv.json":    file("readCsv", readCases(), "encoding.confidence", "encoding.alternatives"),
		"write-csv.json":   file("writeCsv", writeCases()),
		"read-table.json":  file("readTable", tables, "metadata", "codec", "created_by", "row_groups"),
		"write-table.json": file("writeTable", writeTableCases(), "file", "bytes"),
	} {
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		e.SetIndent("", " ")
		if err := e.Encode(f); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := root.WriteFile(path.Join("cases", name), b.Bytes(), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

// file makes a case file. A problem's detail is this Gear's own wording, so it is an echoed field (launchpad
// gears/README.md section 2.4), not compared: implementations are held to the codes and positions.
func file(operation string, cases []m, echo ...string) m {
	for _, c := range cases {
		if c["source"] == nil {
			c["source"] = "reference"
		}
	}
	return m{"operation": operation, "echo": append([]string{"problems.detail"}, echo...), "cases": cases}
}

// csvDialect writes CSV: fields holding the delimiter, the quote, CR or LF are quoted, quotes doubled
// ([RFC 4180] section 2, rules 5 to 7).
type csvDialect struct {
	delim, quote, eol string
}

func (d csvDialect) write(rows [][]string) string {
	var b strings.Builder
	for _, r := range rows {
		for i, f := range r {
			if i > 0 {
				b.WriteString(d.delim)
			}
			if d.quote != "" && strings.ContainsAny(f, d.delim+d.quote+"\r\n") {
				b.WriteString(d.quote + strings.ReplaceAll(f, d.quote, d.quote+d.quote) + d.quote)
				continue
			}
			b.WriteString(f)
		}
		b.WriteString(d.eol)
	}
	return b.String()
}

func (d csvDialect) needsQuotes(rows [][]string) bool {
	for _, r := range rows {
		for _, f := range r {
			if d.quote != "" && strings.ContainsAny(f, d.delim+d.quote+"\r\n") {
				return true
			}
		}
	}
	return false
}

func lineEnding(eol string) string {
	switch eol {
	case "\r\n":
		return "crlf"
	case "\n":
		return "lf"
	}
	return "cr"
}

// dialectResult is the Dialect a reader reports: the quote it found, or " when no field is quoted.
func dialectResult(d csvDialect, rows [][]string) m {
	q := d.quote
	if q == "" || !d.needsQuotes(rows) {
		q = `"`
	}
	return m{"delimiter": d.delim, "quote": q, "escape": "", "comment": "", "line_ending": lineEnding(d.eol)}
}
