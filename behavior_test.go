package tablefile

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	gearkit "github.com/ZhijieGears/gearkit/go"
	"github.com/ZhijieGears/gearkit/go/charset"
	"go.yaml.in/yaml/v4"
	"golang.org/x/text/transform"

	"github.com/ZhijieGears/tablefile/gen"
	"github.com/ZhijieGears/tablefile/internal/casejson"
	"github.com/ZhijieGears/tablefile/ops"
)

func newGear(t *testing.T, raw string) *Gear {
	t.Helper()
	g, _, err := New("", gearkit.Config{Raw: json.RawMessage(raw)})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func file(b []byte) gen.File { return gen.File(base64.StdEncoding.EncodeToString(b)) }

// The x-extensible-enum codes the Gear defines in ops are the contract's (launchpad gears/README.md section 2.2).
func TestExtensibleEnumsMatchTheContract(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("contract", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Enum []string `yaml:"x-extensible-enum"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	var codes, types []string
	for _, c := range ops.IssueCodes {
		codes = append(codes, string(c))
	}
	for _, c := range ops.FieldTypes {
		types = append(types, string(c))
	}
	if want := doc.Components.Schemas["IssueCode"].Enum; !slices.Equal(codes, want) {
		t.Errorf("issue codes %v, contract %v", codes, want)
	}
	if want := doc.Components.Schemas["FieldType"].Enum; !slices.Equal(types, want) {
		t.Errorf("field types %v, contract %v", types, want)
	}
}

func writtenFiles(t *testing.T) map[string][]byte {
	t.Helper()
	g := newGear(t, "")
	f := readCases(t, filepath.Join("tests", "cases", "write-table.json"))
	out := map[string][]byte{}
	for _, c := range f.Cases {
		if c["valid"] != true {
			continue
		}
		raw, _ := json.Marshal(c["request"])
		var req gen.WriteTableRequest
		if err := req.UnmarshalJSON(raw); err != nil {
			t.Fatal(err)
		}
		res, err := g.WriteTable(context.Background(), &req)
		if err != nil || !res.Valid {
			t.Fatalf("%v: %v %v", c["note"], res.Problems, err)
		}
		b, _ := base64.StdEncoding.DecodeString(res.File.Value)
		s := sha256.Sum256(b)
		out[hex.EncodeToString(s[:])+"."+string(req.Format)] = b
	}
	return out
}

// Every file the writer makes reads back, with pyarrow 26.0.1 and fastavro 1.14.0, as the table it was given
// (tests/sources/reference.py stores what they read; TABLEFILE_WRITTEN=<dir> writes the files there for it).
func TestReferenceReadsWrittenFiles(t *testing.T) {
	files := writtenFiles(t)
	if dir := os.Getenv("TABLEFILE_WRITTEN"); dir != "" {
		for name, b := range files {
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	raw, err := os.ReadFile(filepath.Join("tests", "sources", "written.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ref struct {
		Files map[string]struct {
			Rows [][]*string `json:"rows"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &ref); err != nil {
		t.Fatal(err)
	}
	f := readCases(t, filepath.Join("tests", "cases", "write-table.json"))
	req, _ := f.Cases[0]["request"].(map[string]any)
	table, _ := req["table"].(map[string]any)
	want, _ := table["rows"].([]any)
	for name := range files {
		got, ok := ref.Files[name]
		if !ok {
			t.Errorf("%s: written.json has no reading of it: the writer's output changed; write the files with "+
				"TABLEFILE_WRITTEN=<dir> and run tests/sources/reference.sh <dir>", name)
			continue
		}
		var rows []any
		for _, r := range got.Rows {
			var row []any
			for _, c := range r {
				if c == nil {
					row = append(row, nil)
				} else {
					row = append(row, *c)
				}
			}
			rows = append(rows, row)
		}
		if !casejson.Same(rows, want) {
			t.Errorf("%s: the reference reads\n %v\nfor\n %v", name, rows, want)
		}
	}
	for name := range ref.Files {
		if _, ok := files[name]; !ok {
			t.Errorf("written.json holds %s, which no case writes any more", name)
		}
	}
}

func TestRoundTrip(t *testing.T) {
	g := newGear(t, "")
	f := readCases(t, filepath.Join("tests", "cases", "write-table.json"))
	for _, c := range f.Cases {
		if c["valid"] != true {
			continue
		}
		raw, _ := json.Marshal(c["request"])
		var req gen.WriteTableRequest
		if err := req.UnmarshalJSON(raw); err != nil {
			t.Fatal(err)
		}
		res, err := g.WriteTable(context.Background(), &req)
		if err != nil || !res.Valid {
			t.Fatalf("%v: %v %v", c["note"], res.Problems, err)
		}
		back, err := g.ReadTable(context.Background(), &gen.ReadTableRequest{Files: gen.Files{gen.File(res.File.Value)}})
		if err != nil {
			t.Fatal(err)
		}
		r := back.Results[0]
		if !r.Valid || !slices.EqualFunc(r.Table.Value.Rows, req.Table.Rows, slices.Equal) {
			t.Errorf("%v: read back %v %v", c["note"], r.Problems, r.Table.Value.Rows)
		}
	}
}

func TestLimits(t *testing.T) {
	ctx := context.Background()
	g := newGear(t, `{"limits": {"file_bytes": 1000, "field_bytes": 8, "fields": 3, "cells": 6, "decoded_bytes": 100}}`)
	big := strings.Repeat("a,b\n", 300)
	res, err := g.ReadCsv(ctx, &gen.ReadCsvRequest{Files: gen.Files{file([]byte(big))}})
	if err != nil || res.Results[0].Valid || res.Results[0].Problems[0].Code != ops.IssueTooLarge {
		t.Errorf("file_bytes: %v %v", res, err)
	}
	in := "a,b,c,d\n1,123456789,3,4\n5,6,7,8\n9,10,11,12\n"
	res, err = g.ReadCsv(ctx, &gen.ReadCsvRequest{Files: gen.Files{file([]byte(in))}, Header: gen.NewOptBool(true)})
	if err != nil {
		t.Fatal(err)
	}
	r := res.Results[0]
	var codes []gen.IssueCode
	for _, p := range r.Problems {
		codes = append(codes, p.Code)
	}
	if !slices.Contains(codes, ops.IssueFieldTooLarge) || !slices.Contains(codes, ops.IssueLimit) || !r.More.Value ||
		len(r.Table.Value.Rows) != 2 || r.Table.Value.Rows[0][1].Null != true || len(r.Table.Value.Columns) != 3 {
		t.Errorf("field_bytes, fields and cells: %v %v", codes, r.Table.Value)
	}
	pq, err := os.ReadFile(filepath.Join("tests", "data", "alltypes_plain.parquet"))
	if err != nil {
		t.Fatal(err)
	}
	g = newGear(t, `{"limits": {"decoded_bytes": 100}}`)
	tr, err := g.ReadTable(ctx, &gen.ReadTableRequest{Files: gen.Files{file(pq)}})
	if err != nil || tr.Results[0].Valid || tr.Results[0].Problems[0].Code != ops.IssueLimit {
		t.Errorf("decoded_bytes: %v %v", tr, err)
	}
	g = newGear(t, `{"limits": {"depth": 2}}`)
	nested, err := os.ReadFile(filepath.Join("tests", "data", "nested_lists.snappy.parquet"))
	if err != nil {
		t.Fatal(err)
	}
	tr, err = g.ReadTable(ctx, &gen.ReadTableRequest{Files: gen.Files{file(nested)}})
	if err != nil || tr.Results[0].Valid || tr.Results[0].Problems[0].Code != ops.IssueUnsupported {
		t.Errorf("depth: %v %v", tr, err)
	}
}

func TestDeadline(t *testing.T) {
	s := serverWith(t, dataDir(t), gearkit.Config{})
	big := []byte(strings.Repeat("1,2,3,4,5,6,7,8,9,10\n", 2_000_000))
	body, _ := json.Marshal(map[string]any{"files": []string{base64.StdEncoding.EncodeToString(big)}, "dialect": map[string]any{"delimiter": ",", "quote": `"`}, "header": false})
	req, _ := http.NewRequest(http.MethodPost, s.URL+"/csv/read", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Gear-Timeout", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusGatewayTimeout || !strings.Contains(string(b), gearkit.CodeTimeout) {
		t.Errorf("%d %s", resp.StatusCode, b)
	}
}

type endless struct {
	n, i int
	rest []byte
}

func (e *endless) Read(p []byte) (int, error) {
	k := 0
	for k < len(p) {
		if len(e.rest) == 0 {
			if e.i == e.n {
				if k == 0 {
					return 0, io.EOF
				}
				return k, nil
			}
			e.i++
			e.rest = fmt.Appendf(nil, "%d,\"name %d, with a comma\",%d.50,2024-01-%02d\r\n", e.i, e.i, e.i, e.i%28+1)
		}
		c := copy(p[k:], e.rest)
		e.rest, k = e.rest[c:], k+c
	}
	return k, nil
}

// Reading a stream of 4 million records (about 190 MB) through the scanner keeps the heap to the chunk and one
// record: the core reads from an io.Reader, whatever the size behind it.
func TestStreamingKeepsMemoryBounded(t *testing.T) {
	if testing.Short() {
		t.Skip("reads 190 MB")
	}
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	peak := uint64(0)
	n, err := ops.CountRecords(&endless{n: 4_000_000}, func() {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		peak = max(peak, m.HeapInuse)
	})
	if err != nil || n != 4_000_000 {
		t.Fatalf("%d records, %v", n, err)
	}
	if grew := int64(peak) - int64(before.HeapInuse); grew > 16<<20 {
		t.Errorf("the heap grew by %d bytes reading the stream", grew)
	}
}

// ops/han.go is what internal/genhan writes from internal/genhan/unihan.txt.
func TestHanTableIsCurrent(t *testing.T) {
	out := filepath.Join(t.TempDir(), "han.go")
	if b, err := exec.Command("go", "run", "./internal/genhan", filepath.Join("internal", "genhan", "unihan.txt"), out).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("ops", "han.go"))
	if err != nil || string(got) != string(want) {
		t.Error("ops/han.go is not what internal/genhan writes: go run ./internal/genhan internal/genhan/unihan.txt ops/han.go")
	}
}

// The untrusted-input corpora of tests/data/hostile (sources.json: parquet-testing bad_data and the clusterfuzz
// cases of arrow-testing) read to a result, none to an error, a panic or past a 10 s deadline; the files of
// parquet-testing bad_data that pyarrow 26.0.1 refuses are not valid (it reads ARROW-GH-43605.parquet, a dictionary
// page of bit width 0 over a one-entry dictionary, and so does this Gear).
func TestHostileFiles(t *testing.T) {
	g := newGear(t, "")
	for _, dir := range []string{"parquet-bad", "parquet-fuzz", "ipc-fuzz", "csv-fuzz", "avro"} {
		files, err := filepath.Glob(filepath.Join("tests", "data", "hostile", dir, "*"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: %v", dir, err)
		}
		for _, path := range files {
			if strings.HasSuffix(path, ".json") {
				continue
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			var valid bool
			if dir == "csv-fuzz" {
				r, err := g.ReadCsv(ctx, &gen.ReadCsvRequest{Files: gen.Files{file(b)}})
				if err != nil {
					t.Errorf("%s: %v", path, err)
				} else {
					valid = r.Results[0].Valid
				}
			} else {
				r, err := g.ReadTable(ctx, &gen.ReadTableRequest{Files: gen.Files{file(b)}})
				if err != nil {
					t.Errorf("%s: %v", path, err)
				} else {
					valid = r.Results[0].Valid
				}
			}
			cancel()
			if dir == "parquet-bad" && valid && filepath.Base(path) != "ARROW-GH-43605.parquet" {
				t.Errorf("%s: read as valid", path)
			}
		}
	}
}

// The charsets detection gives decode every case's file as chardetng 1.0.0 does (tests/sources/chardetng-detect.json),
// but for UTF-16 without a byte order mark, which chardetng 1.0.0 does not detect (its README: it only detects
// legacy charsets and UTF-8) and the case's expected value, written as UTF-16LE, holds.
func TestCharsetAgainstChardetng(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("tests", "sources", "chardetng-detect.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ref struct {
		Entries []struct{ Note, Encoding string } `json:"entries"`
	}
	if err := json.Unmarshal(raw, &ref); err != nil {
		t.Fatal(err)
	}
	f := readCases(t, filepath.Join("tests", "cases", "detect-csv.json"))
	if len(ref.Entries) != len(f.Cases) {
		t.Fatalf("%d entries for %d cases", len(ref.Entries), len(f.Cases))
	}
	decode := func(b []byte, name string) string {
		e := charset.Lookup(name)
		if s, n := charset.Sniff(b); s != 0 {
			e, b = s, b[n:]
		}
		out, _, _ := transform.Bytes(e.NewDecoder(), b)
		return string(out)
	}
	var differ []string
	for i, c := range f.Cases {
		s, _ := c["file"].(string)
		b, _ := base64.StdEncoding.DecodeString(s)
		got := ops.DetectCharset(b, ops.DefaultLimits())
		if decode(b, got) != decode(b, ref.Entries[i].Encoding) {
			differ = append(differ, fmt.Sprintf("%v: %s, chardetng %s", c["note"], got, ref.Entries[i].Encoding))
		}
	}
	want := []string{"UTF-16LE without a byte order mark: UTF-16LE, chardetng UTF-8"}
	if !slices.Equal(differ, want) {
		t.Errorf("differences from chardetng:\n got  %v\n want %v", differ, want)
	}
}
