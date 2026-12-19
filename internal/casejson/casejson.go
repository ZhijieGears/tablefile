package casejson

import (
	"bytes"
	"encoding/json"
	"maps"
	"math/big"
	"reflect"
	"slices"
	"strings"
)

// NotCompared are the case fields that describe a case, not its result: the request, the batch parameters, the
// note and where the expected values come from (launchpad gears/README.md section 2.4).
var NotCompared = []string{"request", "params", "note", "source"}

func Expected(c map[string]any, inputs, echo []string) map[string]any {
	r := map[string]any{}
	for k, v := range c {
		if !slices.Contains(NotCompared, k) && !slices.Contains(echo, k) &&
			!slices.ContainsFunc(inputs, func(in string) bool { return strings.Split(in, ":")[0] == k }) {
			r[k] = v
		}
	}
	return r
}

func Matches(got any, c map[string]any, inputs, echo []string) bool {
	g, err := asJSON(got)
	if err != nil {
		return false
	}
	w, err := asJSON(Expected(c, inputs, echo))
	if err != nil {
		return false
	}
	for _, e := range echo {
		path := strings.Split(e, ".")
		g, w = without(g, path), without(w, path)
	}
	return Same(g, w)
}

func without(v any, path []string) any {
	switch x := v.(type) {
	case map[string]any:
		m := maps.Clone(x)
		if len(path) == 1 {
			delete(m, path[0])
		} else if inner, ok := m[path[0]]; ok {
			m[path[0]] = without(inner, path[1:])
		}
		return m
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = without(e, path)
		}
		return out
	}
	return v
}

func Decode(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return d.Decode(v)
}

const Tolerance = "tolerance"

func Same(got, want any) bool {
	a, b := got, want
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		rx, okx := new(big.Rat).SetString(string(x))
		ry, oky := new(big.Rat).SetString(string(y))
		return okx && oky && rx.Cmp(ry) == 0
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok {
			return false
		}
		tol, hasTol := y[Tolerance].(json.Number)
		n := len(y)
		if hasTol {
			n--
		}
		if len(x) != n {
			return false
		}
		for k, v := range x {
			w, ok := y[k]
			if !ok || (hasTol && k == Tolerance) {
				return false
			}
			if hasTol && near(v, w, tol) {
				continue
			}
			if !Same(v, w) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !Same(x[i], y[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(a, b)
}

func near(got, want any, tol json.Number) bool {
	var g, w string
	switch x := got.(type) {
	case json.Number:
		y, ok := want.(json.Number)
		if !ok {
			return false
		}
		g, w = string(x), string(y)
	case string:
		y, ok := want.(string)
		if !ok {
			return false
		}
		g, w = x, y
	default:
		return false
	}
	rg, okg := new(big.Rat).SetString(g)
	rw, okw := new(big.Rat).SetString(w)
	rt, okt := new(big.Rat).SetString(string(tol))
	if !okg || !okw || !okt {
		return false
	}
	d := new(big.Rat).Sub(rg, rw)
	limit := new(big.Rat).Mul(rt, new(big.Rat).Abs(rw))
	return d.Abs(d).Cmp(limit) <= 0
}

func asJSON(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	return out, Decode(b, &out)
}

var Built = map[string]bool{}

func ForBuild(c map[string]any) map[string]any {
	out := maps.Clone(c)
	delete(out, "without")
	alts, _ := c["without"].(map[string]any)
	for _, tag := range slices.Sorted(maps.Keys(alts)) {
		if Built[tag] {
			continue
		}
		alt, _ := alts[tag].(map[string]any)
		for k, v := range alt {
			if v == nil {
				delete(out, k)
			} else {
				out[k] = v
			}
		}
	}
	return out
}
