package compare

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ZhijieGears/devkit/go/bench"
	"github.com/ZhijieGears/gearkit/go/charset"
	"golang.org/x/text/transform"

	"github.com/ZhijieGears/tablefile/bench/adapt/avrolibs"
	"github.com/ZhijieGears/tablefile/bench/adapt/chardetgo"
	"github.com/ZhijieGears/tablefile/bench/adapt/own"
	"github.com/ZhijieGears/tablefile/bench/adapt/pqarrow"
	"github.com/ZhijieGears/tablefile/bench/adapt/stdcsv"
	"github.com/ZhijieGears/tablefile/bench/adapt/wildcsv"
	"github.com/ZhijieGears/tablefile/bench/cases"
	"github.com/ZhijieGears/tablefile/gen"
	"github.com/ZhijieGears/tablefile/internal/casejson"
)

const Own = "自己写"

type Candidate struct {
	Name      string
	Footprint string
	Prepare   func(c map[string]any) any
	Run       func(in any) any
}

func (c Candidate) Input(k map[string]any) any {
	if c.Prepare == nil {
		return k
	}
	return c.Prepare(k)
}

type Part struct {
	Name       string
	Input      []string
	Candidates []Candidate
	Check      func(got any, k map[string]any) bool
}

// Parts are the parts with candidates that run in Go; the others are in bench/native.yaml. Only the parts where two
// candidates or more pass are timed (launchpad gears/README.md section 2.3); the rest only count cases.
var Parts = []Part{
	{Name: "字符集探测", Check: sameText, Candidates: []Candidate{
		{Name: Own, Footprint: "own-charset", Prepare: own.PrepareBytes, Run: own.Charset},
		{Name: "saintfish/chardet", Prepare: own.PrepareBytes, Run: chardetgo.Saintfish},
		{Name: "wlynxg/chardet", Footprint: "wlynxg-charset", Prepare: own.PrepareBytes, Run: chardetgo.Wlynxg},
	}},
	{Name: "CSV 方言探测", Check: sameDialect, Candidates: []Candidate{
		{Name: Own, Footprint: "own-dialect", Prepare: own.Text, Run: own.DetectDialect},
		{Name: "wildcsv", Footprint: "wildcsv-dialect", Prepare: own.Text, Run: wildcsv.DetectDialect},
	}},
	{Name: "CSV 流式读", Check: sameTable, Candidates: []Candidate{
		{Name: Own, Prepare: own.PrepareReadCSV, Run: own.ReadCSV},
		{Name: "encoding/csv", Prepare: stdcsv.PrepareRead, Run: stdcsv.Read},
		{Name: "wildcsv", Prepare: wildcsv.PrepareRead, Run: wildcsv.Read},
	}},
	{Name: "CSV 流式写", Check: sameFile, Candidates: []Candidate{
		{Name: Own, Prepare: own.PrepareWriteCSV, Run: own.WriteCSV},
		{Name: "encoding/csv", Prepare: stdcsv.PrepareWrite, Run: stdcsv.Write},
	}},
	{Name: "Parquet 读", Check: sameTable, Candidates: []Candidate{
		{Name: Own, Prepare: own.PrepareReadTable, Run: own.ReadTable},
		{Name: "apache/arrow-go", Prepare: pqarrow.Prepare, Run: pqarrow.Read},
	}},
	{Name: "Parquet 写", Check: sameRows, Candidates: []Candidate{
		{Name: Own, Prepare: own.PrepareWriteTable, Run: own.RoundTrip},
	}},
	{Name: "Arrow IPC 读写", Check: sameTable, Candidates: []Candidate{
		{Name: Own, Prepare: own.PrepareReadTable, Run: own.ReadTable},
	}},
	{Name: "Avro 读写", Check: sameRows, Candidates: []Candidate{
		{Name: Own, Prepare: own.PrepareWriteTable, Run: own.RoundTrip},
		{Name: "twmb/avro", Prepare: avrolibs.Prepare, Run: avrolibs.Twmb},
		{Name: "linkedin/goavro", Prepare: avrolibs.Prepare, Run: avrolibs.Goavro},
	}},
}

func decodeAs(b []byte, name string) string {
	e := charset.Lookup(name)
	if e == 0 {
		return ""
	}
	if s, n := charset.Sniff(b); s != 0 && s == e {
		b = b[n:]
	}
	out, _, err := transform.Bytes(e.NewDecoder(), b)
	if err != nil {
		return ""
	}
	return string(out)
}

// sameText passes a detected charset that decodes the file to the text the expected one does: GBK for gb18030 text
// without four-byte sequences, KOI8-U for KOI8-R text, ISO-8859-1 for windows-1252 text without bytes 0x80-0x9F.
func sameText(got any, k map[string]any) bool {
	name, _ := got.(string)
	enc, _ := k["encoding"].(map[string]any)
	want, _ := enc["name"].(string)
	b := own.File(k)
	if s, n := charset.Sniff(b); s != 0 {
		return charset.Lookup(name) == s || decodeAs(b[n:], name) == decodeAs(b[n:], want)
	}
	return name != "" && decodeAs(b, name) == decodeAs(b, want)
}

func sameDialect(got any, k map[string]any) bool {
	d, _ := got.(own.Dialect)
	want, _ := k["dialect"].(map[string]any)
	header, _ := k["header"].(bool)
	if d.Delimiter != want["delimiter"] || d.Header != header {
		return false
	}
	text, _ := own.Text(k).(string)
	q, _ := want["quote"].(string)
	return !strings.Contains(text, q+string(d.Delimiter)) || d.Quote == q
}

func asTable(got any) (gen.Table, bool) {
	switch x := got.(type) {
	case gen.Table:
		return x, true
	case gen.ReadCsvResult:
		return x.Table.Value, x.Valid
	case gen.ReadTableResult:
		return x.Table.Value, x.Valid
	}
	return gen.Table{}, false
}

func sameTable(got any, k map[string]any) bool {
	t, ok := asTable(got)
	if !ok {
		return k["valid"] == false
	}
	b, err := json.Marshal(t)
	if err != nil {
		return false
	}
	var g any
	if err := casejson.Decode(b, &g); err != nil {
		return false
	}
	return casejson.Same(g, k["table"])
}

func sameFile(got any, k map[string]any) bool {
	switch x := got.(type) {
	case gen.WriteResult:
		return x.Valid == (k["valid"] == true) && (!x.Valid || x.File.Value == k["file"])
	case string:
		return x == k["file"]
	}
	return false
}

func sameRows(got any, k map[string]any) bool {
	rows, ok := got.(gen.Rows)
	if !ok {
		return false
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return false
	}
	var g any
	if err := casejson.Decode(b, &g); err != nil {
		return false
	}
	r, _ := k["request"].(map[string]any)
	t, _ := r["table"].(map[string]any)
	return casejson.Same(g, t["rows"])
}

func Find(names []string) ([]Part, error) {
	if len(names) == 0 {
		return Parts, nil
	}
	var out []Part
	for _, n := range names {
		i := slices.IndexFunc(Parts, func(p Part) bool { return p.Name == n })
		if i < 0 {
			return nil, fmt.Errorf("no part named %q", n)
		}
		out = append(out, Parts[i])
	}
	return out, nil
}

func (p Part) Cases(root string) ([]map[string]any, []string, error) {
	src, err := cases.Of(p.Name)
	if err != nil {
		return nil, nil, err
	}
	return src.Read(p.Name, root)
}

func (p Part) BenchCandidates(cs []map[string]any) []bench.Candidate {
	var out []bench.Candidate
	for i, c := range p.Candidates {
		if c.Footprint == "" {
			continue
		}
		b := bench.Candidate{Index: i, Calls: make([]func(), len(cs))}
		for j, k := range cs {
			in := c.Input(k)
			b.Calls[j] = func() { c.Run(in) }
		}
		out = append(out, b)
	}
	return out
}

func (p Part) Passes(c Candidate, in any, k map[string]any, echo []string) (pass bool) {
	defer func() {
		if recover() != nil {
			pass = false
		}
	}()
	if p.Check != nil {
		return p.Check(c.Run(in), k)
	}
	return casejson.Matches(c.Run(in), k, p.Input, echo)
}
