package tablefile

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	gearkit "github.com/ZhijieGears/gearkit/go"

	"github.com/ZhijieGears/tablefile/gen"
	"github.com/ZhijieGears/tablefile/ops"
)

//go:embed gear.yaml
var Manifest []byte

type Gear struct {
	limits ops.Limits
}

var _ gen.Handler = (*Gear)(nil)

// New builds the Gear on the data installed in dataDir. Everything it builds from code or data is a load unit
// registered in the returned Units (launchpad gears/README.md section 2.5); this Gear has none.
func New(dataDir string, c gearkit.Config) (*Gear, *gearkit.Units, error) {
	units := gearkit.NewUnits(c)
	if _, err := units.Data(dataDir, Manifest); err != nil {
		return nil, nil, err
	}
	l, err := limitsOf(c)
	if err != nil {
		return nil, nil, err
	}
	g := &Gear{limits: l}
	if err := units.Start(); err != nil {
		return nil, nil, err
	}
	return g, units, nil
}

func limitsOf(c gearkit.Config) (ops.Limits, error) {
	l := ops.DefaultLimits()
	if len(c.Raw) == 0 {
		return l, nil
	}
	var raw struct {
		Limits *ops.Limits `json:"limits"`
	}
	raw.Limits = &l
	if err := json.Unmarshal(c.Raw, &raw); err != nil {
		return l, fmt.Errorf("config: %w", err)
	}
	if err := l.Check(); err != nil {
		return l, fmt.Errorf("config: %w", err)
	}
	return l, nil
}

func Open(dataDir string, c gearkit.Config) (http.Handler, error) {
	g, _, err := New(dataDir, c)
	if err != nil {
		return nil, err
	}
	return Handler(g)
}

func Handler(g *Gear) (http.Handler, error) {
	return gen.NewServer(g,
		gen.WithErrorHandler(gearkit.ErrorHandler),
		gen.WithNotFound(gearkit.NotFound),
		gen.WithMethodNotAllowed(gearkit.MethodNotAllowed),
	)
}

func (g *Gear) DetectCsv(_ context.Context, req *gen.DetectRequest) (*gen.DetectCsvOK, error) {
	out := make([]gen.DetectResult, len(req.Files))
	for i, f := range req.Files {
		r, err := ops.DetectCSV(f, req, g.limits)
		if err != nil {
			return nil, err
		}
		out[i] = r
	}
	return &gen.DetectCsvOK{Results: out}, nil
}

func (g *Gear) ReadCsv(ctx context.Context, req *gen.ReadCsvRequest) (*gen.ReadCsvOK, error) {
	out := make([]gen.ReadCsvResult, len(req.Files))
	for i, f := range req.Files {
		r, err := ops.ReadCSV(ctx, f, req, g.limits)
		if err != nil {
			return nil, err
		}
		out[i] = r
	}
	return &gen.ReadCsvOK{Results: out}, nil
}

func (g *Gear) WriteCsv(ctx context.Context, req *gen.WriteCsvRequest) (*gen.WriteResult, error) {
	r, err := ops.WriteCSV(ctx, req, g.limits)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (g *Gear) ReadTable(ctx context.Context, req *gen.ReadTableRequest) (*gen.ReadTableOK, error) {
	out := make([]gen.ReadTableResult, len(req.Files))
	for i, f := range req.Files {
		r, err := ops.ReadTable(ctx, f, req, g.limits)
		if err != nil {
			return nil, err
		}
		out[i] = r
	}
	return &gen.ReadTableOK{Results: out}, nil
}

func (g *Gear) WriteTable(ctx context.Context, req *gen.WriteTableRequest) (*gen.WriteResult, error) {
	r, err := ops.WriteTable(ctx, req, g.limits)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (g *Gear) NewError(ctx context.Context, err error) *gen.ProblemStatusCode {
	var p gearkit.Problem
	if re := (*ops.RequestError)(nil); errors.As(err, &re) {
		p = gearkit.Problem{Status: http.StatusBadRequest, Code: gearkit.CodeInvalidRequest, Detail: re.Detail}
	} else {
		p = gearkit.ProblemFor(ctx, err)
	}
	return &gen.ProblemStatusCode{StatusCode: p.Status, Response: gen.Problem{
		Type: "about:blank", Status: p.Status, Code: p.Code, Retryable: p.Retryable,
		Detail: gen.NewOptString(p.Detail),
	}}
}
