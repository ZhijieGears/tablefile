// Package ops reads and writes table files for the operations of contract/openapi.yaml.
package ops

import (
	"context"
	"encoding/base64"
	"fmt"

	"github.com/ZhijieGears/tablefile/gen"
)

// Limits are the limits of contract/openapi.yaml (info.description), from gear.yaml config limits.
type Limits struct {
	FileBytes    int64 `json:"file_bytes"`
	FieldBytes   int   `json:"field_bytes"`
	Fields       int   `json:"fields"`
	Depth        int   `json:"depth"`
	Cells        int64 `json:"cells"`
	Problems     int   `json:"problems"`
	DecodedBytes int64 `json:"decoded_bytes"`
	SampleBytes  int   `json:"sample_bytes"`
}

// DefaultLimits are the defaults gear.yaml declares.
func DefaultLimits() Limits {
	return Limits{
		FileBytes: 64 << 20, FieldBytes: 1 << 20, Fields: 16384, Depth: 32, Cells: 4_000_000, Problems: 1000,
		DecodedBytes: 1 << 30, SampleBytes: 1 << 20,
	}
}

// Check gives the first limit out of the range gear.yaml allows.
func (l Limits) Check() error {
	switch {
	case l.FileBytes < 1 || l.FileBytes > 1<<30:
		return fmt.Errorf("limits.file_bytes must be 1 to %d", 1<<30)
	case l.FieldBytes < 1 || l.FieldBytes > 1<<30:
		return fmt.Errorf("limits.field_bytes must be 1 to %d", 1<<30)
	case l.Fields < 1 || l.Fields > 100000:
		return fmt.Errorf("limits.fields must be 1 to 100000")
	case l.Depth < 1 || l.Depth > 1000:
		return fmt.Errorf("limits.depth must be 1 to 1000")
	case l.Cells < 1 || l.Cells > 1_000_000_000:
		return fmt.Errorf("limits.cells must be 1 to 1000000000")
	case l.Problems < 1 || l.Problems > 1_000_000:
		return fmt.Errorf("limits.problems must be 1 to 1000000")
	case l.DecodedBytes < 1 || l.DecodedBytes > 1<<40:
		return fmt.Errorf("limits.decoded_bytes must be 1 to %d", int64(1)<<40)
	case l.SampleBytes < 1024 || l.SampleBytes > 1<<30:
		return fmt.Errorf("limits.sample_bytes must be 1024 to %d", 1<<30)
	}
	return nil
}

// RequestError is a request the Gear cannot process: gear.invalid_request.
type RequestError struct{ Detail string }

func (e *RequestError) Error() string { return e.Detail }

func badRequest(format string, a ...any) error {
	return &RequestError{Detail: fmt.Sprintf(format, a...)}
}

// The issue codes of contract/openapi.yaml (IssueCode, an x-extensible-enum, so not generated).
const (
	IssueNotBase64          gen.IssueCode = "not_base64"
	IssueTooLarge           gen.IssueCode = "too_large"
	IssueLimit              gen.IssueCode = "limit"
	IssueNotTable           gen.IssueCode = "not_table"
	IssueMalformed          gen.IssueCode = "malformed"
	IssueUnsupported        gen.IssueCode = "unsupported"
	IssueEncodingUnknown    gen.IssueCode = "encoding_unknown"
	IssueEncodingInvalid    gen.IssueCode = "encoding_invalid"
	IssueEncodingMislabeled gen.IssueCode = "encoding_mislabeled"
	IssueUnterminatedQuote  gen.IssueCode = "unterminated_quote"
	IssueStrayQuote         gen.IssueCode = "stray_quote"
	IssueFieldCount         gen.IssueCode = "field_count"
	IssueFieldTooLarge      gen.IssueCode = "field_too_large"
	IssueType               gen.IssueCode = "type"
	IssueNotNullable        gen.IssueCode = "not_nullable"
	IssueUnencodable        gen.IssueCode = "unencodable"
	IssueUnknownColumn      gen.IssueCode = "unknown_column"
	IssueColumnRenamed      gen.IssueCode = "column_renamed"
	IssueQuoting            gen.IssueCode = "quoting"
)

// IssueCodes are every code above, for the test that holds them to the contract.
var IssueCodes = [...]gen.IssueCode{
	IssueNotBase64, IssueTooLarge, IssueLimit, IssueNotTable, IssueMalformed, IssueUnsupported, IssueEncodingUnknown,
	IssueEncodingInvalid, IssueEncodingMislabeled, IssueUnterminatedQuote, IssueStrayQuote, IssueFieldCount,
	IssueFieldTooLarge, IssueType, IssueNotNullable, IssueUnencodable, IssueUnknownColumn, IssueColumnRenamed,
	IssueQuoting,
}

// issues collects a file's problems up to the problems limit and counts them all.
type issues struct {
	list  []gen.Issue
	count int64
	max   int
	// seen keeps codes that are listed once per file (one encoding_invalid stands for every malformed sequence).
	seen map[gen.IssueCode]bool
}

func newIssues(max int) *issues { return &issues{list: []gen.Issue{}, max: max} }

func (s *issues) add(i gen.Issue) {
	s.count++
	if len(s.list) < s.max {
		s.list = append(s.list, i)
	}
}

func (s *issues) once(i gen.Issue) {
	if s.seen == nil {
		s.seen = map[gen.IssueCode]bool{}
	}
	if s.seen[i.Code] {
		return
	}
	s.seen[i.Code] = true
	s.add(i)
}

func issue(code gen.IssueCode, detail string) gen.Issue {
	i := gen.Issue{Code: code}
	if detail != "" {
		i.Detail = gen.NewOptString(detail)
	}
	return i
}

// fileBytes decodes a request's base64 file: nil and the problem when it is not base64 or over the limit. The size
// is checked on the base64 text first, so an oversized file is never decoded.
func fileBytes(f gen.File, l Limits) ([]byte, *gen.Issue) {
	if int64(base64.StdEncoding.DecodedLen(len(f))) > l.FileBytes+2 {
		i := issue(IssueTooLarge, fmt.Sprintf("over file_bytes (%d)", l.FileBytes))
		return nil, &i
	}
	b, err := base64.StdEncoding.DecodeString(string(f))
	if err != nil {
		i := issue(IssueNotBase64, err.Error())
		return nil, &i
	}
	if int64(len(b)) > l.FileBytes {
		i := issue(IssueTooLarge, fmt.Sprintf("over file_bytes (%d)", l.FileBytes))
		return nil, &i
	}
	return b, nil
}

// alive is checked between records: the request's deadline (gearkit's Gear-Timeout) stops the reading with the
// context's error, which gearkit.ProblemFor answers as gear.timeout.
type alive struct {
	ctx context.Context
	n   int
}

func (a *alive) err() error {
	a.n++
	if a.n&1023 != 0 {
		return nil
	}
	return a.ctx.Err()
}
