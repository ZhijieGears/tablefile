package compare

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/ZhijieGears/tablefile/internal/casejson"
)

func TestPreparationOutsideTheTimedCalls(t *testing.T) {
	prepared := 0
	var ran []any
	p := Part{Name: "p", Candidates: []Candidate{{
		Name: "untimed",
		Run:  func(in any) any { return in },
	}, {
		Name:      "c",
		Footprint: "c",
		Prepare:   func(k map[string]any) any { prepared++; return k["x"] },
		Run:       func(in any) any { ran = append(ran, in); return nil },
	}, {
		Name: "plain",
		Run:  func(in any) any { return in },
	}}}
	cases := []map[string]any{{"x": 1}, {"x": 2}, {"x": 3}}
	cands := p.BenchCandidates(cases)
	if len(cands) != 1 || cands[0].Index != 1 {
		t.Fatalf("timed candidates %+v: want only c, at its index in the part (a candidate without a footprint is not timed)", cands)
	}
	if prepared != len(cases) {
		t.Fatalf("prepared %d times for %d cases", prepared, len(cases))
	}
	ran = nil
	for j := range cases {
		cands[0].Calls[j]()
		cands[0].Calls[j]()
	}
	if prepared != len(cases) || !reflect.DeepEqual(ran, []any{1, 1, 2, 2, 3, 3}) {
		t.Errorf("timed calls prepared again (%d) or ran on %v", prepared, ran)
	}
	if got := p.Candidates[2].Input(cases[1]); !reflect.DeepEqual(got, cases[1]) {
		t.Errorf("a candidate without Prepare gets %v, want the case itself", got)
	}
}

func TestPassesComparesNumbersByValue(t *testing.T) {
	var k map[string]any
	if err := casejson.Decode([]byte(`{"x": 3, "sum": 1.10, "big": 9007199254740993, "params": {}, "note": "n"}`), &k); err != nil {
		t.Fatal(err)
	}
	p := Part{Name: "p", Input: []string{"x"}}
	for _, c := range []struct {
		name string
		out  any
		want bool
	}{
		{"same value, other text", map[string]any{"sum": 1.1, "big": json.Number("9007199254740993")}, true},
		{"same text", map[string]any{"sum": json.Number("1.10"), "big": json.Number("9007199254740993")}, true},
		{"other value", map[string]any{"sum": 1.11, "big": json.Number("9007199254740993")}, false},
		{"beyond float64", map[string]any{"sum": 1.1, "big": json.Number("9007199254740992")}, false},
		{"missing field", map[string]any{"sum": 1.1}, false},
	} {
		cand := Candidate{Name: c.name, Run: func(any) any { return c.out }}
		if got := p.Passes(cand, cand.Input(k), k, nil); got != c.want {
			t.Errorf("%s: Passes = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPassesLeavesOutSourceAndEcho(t *testing.T) {
	var k map[string]any
	if err := casejson.Decode([]byte(`{"x": 3, "sum": 2, "at": "t0", "source": "reference"}`), &k); err != nil {
		t.Fatal(err)
	}
	p := Part{Name: "p", Input: []string{"x"}}
	cand := Candidate{Name: "c", Run: func(any) any { return map[string]any{"sum": 2, "at": "t1"} }}
	if !p.Passes(cand, cand.Input(k), k, []string{"at"}) {
		t.Error("Passes = false for a candidate giving the result fields")
	}
}
