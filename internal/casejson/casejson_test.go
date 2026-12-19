package casejson

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestDecodeKeepsNumberText(t *testing.T) {
	var got map[string]any
	if err := Decode([]byte(`{"a": 1.10, "b": "1.10", "c": [2.50]}`), &got); err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"a": json.Number("1.10"), "b": "1.10", "c": []any{json.Number("2.50")}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v", got)
	}
}

func TestSameComparesNumbersByValue(t *testing.T) {
	want := map[string]any{"sum": json.Number("1.10"), "big": json.Number("9007199254740993"), "list": []any{json.Number("2"), "x"}}
	for _, c := range []struct {
		name string
		got  string
		same bool
	}{
		{"same value, other text", `{"sum": 1.1, "big": 9007199254740993, "list": [2.0, "x"]}`, true},
		{"other value", `{"sum": 1.11, "big": 9007199254740993, "list": [2, "x"]}`, false},
		{"beyond float64", `{"sum": 1.10, "big": 9007199254740992, "list": [2, "x"]}`, false},
		{"string, not number", `{"sum": "1.10", "big": 9007199254740993, "list": [2, "x"]}`, false},
		{"extra field", `{"sum": 1.10, "big": 9007199254740993, "list": [2, "x"], "more": 1}`, false},
	} {
		var got map[string]any
		if err := Decode([]byte(c.got), &got); err != nil {
			t.Fatal(err)
		}
		if Same(got, want) != c.same {
			t.Errorf("%s: Same = %v, want %v", c.name, !c.same, c.same)
		}
	}
}

func TestMatchesGoValuesAsJSON(t *testing.T) {
	for _, c := range []struct {
		name  string
		got   any
		want  map[string]any
		match bool
	}{
		{"float and number text", map[string]any{"sum": 1.1}, map[string]any{"sum": json.Number("1.10")}, true},
		{"int64 beyond float64", map[string]any{"big": int64(9007199254740993)}, map[string]any{"big": json.Number("9007199254740992")}, false},
		{"struct and map", struct {
			Sum float64 `json:"sum"`
		}{1.1}, map[string]any{"sum": json.Number("1.1")}, true},
	} {
		if got := Matches(c.got, c.want, nil, nil); got != c.match {
			t.Errorf("%s: Matches = %v, want %v", c.name, got, c.match)
		}
	}
}

func TestMatchesLeavesOutWhatIsNotCompared(t *testing.T) {
	var c map[string]any
	if err := Decode([]byte(`{"request": {"x": 1}, "params": {}, "note": "n", "source": "https://example.org", "x": 1, "at": "t0", "sum": 1.10}`), &c); err != nil {
		t.Fatal(err)
	}
	inputs, echo := []string{"x:id"}, []string{"at"}
	for _, k := range []struct {
		name string
		got  any
		want bool
	}{
		{"result fields, echo differs", map[string]any{"sum": 1.1, "at": "t9"}, true},
		{"result fields, no echo", map[string]any{"sum": 1.1}, true},
		{"other value", map[string]any{"sum": 1.11, "at": "t0"}, false},
		{"extra field", map[string]any{"sum": 1.1, "more": 1}, false},
		{"a struct", struct {
			Sum json.Number `json:"sum"`
		}{"1.10"}, true},
	} {
		if Matches(k.got, c, inputs, echo) != k.want {
			t.Errorf("%s: Matches = %v, want %v", k.name, !k.want, k.want)
		}
	}
	if want := map[string]any{"sum": json.Number("1.10")}; !reflect.DeepEqual(Expected(c, inputs, echo), want) {
		t.Errorf("Expected = %v, want %v", Expected(c, inputs, echo), want)
	}
}

func TestNestedEchoPaths(t *testing.T) {
	var c map[string]any
	if err := Decode([]byte(`{"x": 1, "symbols": [{"text": "A1", "position": [1, 2]}, {"text": "B2", "position": [3, 4]}], "meta": {"reader": "r1", "count": 2}}`), &c); err != nil {
		t.Fatal(err)
	}
	inputs, echo := []string{"x"}, []string{"symbols.position", "meta.reader"}
	for _, k := range []struct {
		name string
		got  any
		want bool
	}{
		{"echoed fields differ inside lists and objects", map[string]any{"symbols": []any{map[string]any{"text": "A1", "position": []int{9, 9}}, map[string]any{"text": "B2"}}, "meta": map[string]any{"reader": "r2", "count": 2}}, true},
		{"a compared field inside differs", map[string]any{"symbols": []any{map[string]any{"text": "A1"}, map[string]any{"text": "B3"}}, "meta": map[string]any{"count": 2}}, false},
		{"a compared field next to the echoed one differs", map[string]any{"symbols": []any{map[string]any{"text": "A1"}, map[string]any{"text": "B2"}}, "meta": map[string]any{"reader": "r1", "count": 3}}, false},
	} {
		if Matches(k.got, c, inputs, echo) != k.want {
			t.Errorf("%s: Matches = %v, want %v", k.name, !k.want, k.want)
		}
	}
}

func TestForBuildTakesTheExpectedValuesWithoutAnOptionalPart(t *testing.T) {
	var c map[string]any
	if err := Decode([]byte(`{"value": "AAAA", "note": "n", "images": [1], "width": 64, "without": {"heic": {"images": [], "problems": ["unsupported"], "width": null}}}`), &c); err != nil {
		t.Fatal(err)
	}
	defer func() { delete(Built, "heic") }()
	without := ForBuild(c)
	if want := map[string]any{"value": "AAAA", "note": "n", "images": []any{}, "problems": []any{"unsupported"}}; !reflect.DeepEqual(without, want) {
		t.Errorf("without heic built: %v, want %v", without, want)
	}
	Built["heic"] = true
	with := ForBuild(c)
	if want := map[string]any{"value": "AAAA", "note": "n", "images": []any{json.Number("1")}, "width": json.Number("64")}; !reflect.DeepEqual(with, want) {
		t.Errorf("with heic built: %v, want %v", with, want)
	}
}

func TestToleranceComparesNumbersOfItsObjectWithin(t *testing.T) {
	want := map[string]any{
		"tolerance": json.Number("1e-7"), "type": "number", "value": "0.1",
		"inner": map[string]any{"x": json.Number("1")}, "n": json.Number("100"),
	}
	for _, c := range []struct {
		name string
		got  string
		same bool
	}{
		{"exact", `{"type": "number", "value": "0.1", "inner": {"x": 1}, "n": 100}`, true},
		{"text number within", `{"type": "number", "value": "0.100000009", "inner": {"x": 1}, "n": 100}`, true},
		{"text number beyond", `{"type": "number", "value": "0.10000002", "inner": {"x": 1}, "n": 100}`, false},
		{"number within", `{"type": "number", "value": "0.1", "inner": {"x": 1}, "n": 100.000001}`, true},
		{"text that is not a number", `{"type": "numbes", "value": "0.1", "inner": {"x": 1}, "n": 100}`, false},
		{"nested objects compare exactly", `{"type": "number", "value": "0.1", "inner": {"x": 1.00000001}, "n": 100}`, false},
		{"number against text", `{"type": "number", "value": 0.1, "inner": {"x": 1}, "n": 100}`, false},
		{"the result has no tolerance member", `{"type": "number", "value": "0.1", "inner": {"x": 1}, "n": 100, "tolerance": 1e-7}`, false},
	} {
		var got map[string]any
		if err := Decode([]byte(c.got), &got); err != nil {
			t.Fatal(err)
		}
		if Same(got, want) != c.same {
			t.Errorf("%s: Same = %v, want %v", c.name, !c.same, c.same)
		}
	}
}
