package ops

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/ZhijieGears/tablefile/gen"
)

// A cell's value between a file and its text (contract/openapi.yaml, info.description): nil (null), a string (the
// canonical text of a scalar), []any (a list's items, or a map's entries as [2]any), structVal (a struct's fields in
// the schema's order) or unionVal.
type structVal []any

type unionVal struct {
	variant int
	v       any
}

// cellOf writes a value as a cell: the text of a scalar, JSON text for the nested types.
func cellOf(f *gen.Field, v any) gen.NilString {
	switch x := v.(type) {
	case nil:
		return gen.NilString{Null: true}
	case string:
		return gen.NilString{Value: x}
	}
	return gen.NilString{Value: string(appendJSON(nil, f, v))}
}

func appendJSON(b []byte, f *gen.Field, v any) []byte {
	switch x := v.(type) {
	case nil:
		return append(b, "null"...)
	case string:
		return appendString(b, x)
	case unionVal:
		b = append(b, '{')
		b = appendString(b, f.Fields[x.variant].Name)
		b = append(b, ':')
		b = appendJSON(b, &f.Fields[x.variant], x.v)
		return append(b, '}')
	case structVal:
		b = append(b, '{')
		for i, c := range x {
			if i > 0 {
				b = append(b, ',')
			}
			b = appendString(b, f.Fields[i].Name)
			b = append(b, ':')
			b = appendJSON(b, &f.Fields[i], c)
		}
		return append(b, '}')
	case []any:
		b = append(b, '[')
		for i, item := range x {
			if i > 0 {
				b = append(b, ',')
			}
			if f.Type == TypeMap {
				kv, _ := item.([2]any)
				b = append(b, '[')
				b = appendJSON(b, f.Key, kv[0])
				b = append(b, ',')
				b = appendJSON(b, f.Value, kv[1])
				b = append(b, ']')
				continue
			}
			b = appendJSON(b, f.Item, item)
		}
		return append(b, ']')
	}
	return append(b, "null"...)
}

// appendString writes a JSON string (RFC 8259 section 7): the quote, the backslash and the control characters
// escaped (the short escapes where there are, else \u00xx in lower-case hex, as Python's json module writes them),
// everything else as it is.
func appendString(b []byte, s string) []byte {
	const hex = "0123456789abcdef"
	b = append(b, '"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\\':
			b = append(b, '\\', c)
		case c == '\n':
			b = append(b, '\\', 'n')
		case c == '\r':
			b = append(b, '\\', 'r')
		case c == '\t':
			b = append(b, '\\', 't')
		case c == '\b':
			b = append(b, '\\', 'b')
		case c == '\f':
			b = append(b, '\\', 'f')
		case c < 0x20:
			b = append(b, '\\', 'u', '0', '0', hex[c>>4], hex[c&15])
		default:
			b = append(b, c)
		}
	}
	return append(b, '"')
}

// nested says a type's cells are JSON text.
func nested(t gen.FieldType) bool {
	return t == TypeList || t == TypeStruct || t == TypeMap || t == TypeUnion
}

var errShape = errors.New("the JSON does not have the field's shape")

// valueOf reads a cell as a value of the field: the text itself for a scalar, parsed JSON for the nested types.
func valueOf(f *gen.Field, c gen.NilString) (any, error) {
	if c.Null {
		return nil, nil
	}
	if !nested(f.Type) {
		return c.Value, nil
	}
	d := json.NewDecoder(bytes.NewReader([]byte(c.Value)))
	d.UseNumber()
	var raw any
	if err := d.Decode(&raw); err != nil {
		return nil, err
	}
	if d.More() {
		return nil, errShape
	}
	return fromJSON(f, raw, 0)
}

// fromJSON shapes parsed JSON as the field; scalars may be JSON strings or numbers or booleans (taken as their text).
func fromJSON(f *gen.Field, raw any, depth int) (any, error) {
	if depth > 1000 {
		return nil, errShape
	}
	if raw == nil {
		return nil, nil
	}
	switch f.Type {
	case TypeList:
		items, ok := raw.([]any)
		if !ok || f.Item == nil {
			return nil, errShape
		}
		out := make([]any, len(items))
		for i, it := range items {
			v, err := fromJSON(f.Item, it, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	case TypeMap:
		items, ok := raw.([]any)
		if !ok || f.Key == nil || f.Value == nil {
			return nil, errShape
		}
		out := make([]any, len(items))
		for i, it := range items {
			kv, ok := it.([]any)
			if !ok || len(kv) != 2 {
				return nil, errShape
			}
			k, err := fromJSON(f.Key, kv[0], depth+1)
			if err != nil {
				return nil, err
			}
			v, err := fromJSON(f.Value, kv[1], depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = [2]any{k, v}
		}
		return out, nil
	case TypeStruct:
		obj, ok := raw.(map[string]any)
		if !ok {
			return nil, errShape
		}
		out := make(structVal, len(f.Fields))
		for name := range obj {
			if fieldIndex(f.Fields, name) < 0 {
				return nil, fmt.Errorf("no field %q", name)
			}
		}
		for i := range f.Fields {
			v, err := fromJSON(&f.Fields[i], obj[f.Fields[i].Name], depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	case TypeUnion:
		obj, ok := raw.(map[string]any)
		if !ok || len(obj) != 1 {
			return nil, errShape
		}
		for name, v := range obj {
			i := fieldIndex(f.Fields, name)
			if i < 0 {
				return nil, fmt.Errorf("no variant %q", name)
			}
			x, err := fromJSON(&f.Fields[i], v, depth+1)
			if err != nil {
				return nil, err
			}
			return unionVal{variant: i, v: x}, nil
		}
	}
	switch x := raw.(type) {
	case string:
		return x, nil
	case json.Number:
		return x.String(), nil
	case bool:
		return strconv.FormatBool(x), nil
	}
	return nil, errShape
}

func fieldIndex(fs []gen.Field, name string) int {
	for i := range fs {
		if fs[i].Name == name {
			return i
		}
	}
	return -1
}

// checkSchema checks a schema given for writing: the attributes each type needs, distinct names, depth.
func checkSchema(fs []gen.Field, depth int, l Limits) error {
	if depth > l.Depth {
		return badRequest("schema: nested deeper than the depth limit (%d)", l.Depth)
	}
	if len(fs) > l.Fields {
		return badRequest("schema: more fields than the fields limit (%d)", l.Fields)
	}
	seen := map[string]bool{}
	for i := range fs {
		f := &fs[i]
		if seen[f.Name] {
			return badRequest("schema: %q is there twice", f.Name)
		}
		seen[f.Name] = true
		var children []gen.Field
		switch f.Type {
		case TypeDecimal:
			p, s := f.Precision.Or(0), f.Scale.Or(0)
			if p < 1 || s < 0 || s > p {
				return badRequest("schema: decimal %q needs a precision and a scale 0 to the precision", f.Name)
			}
		case TypeFixedBinary:
			if f.Width.Or(0) < 1 {
				return badRequest("schema: fixed_binary %q needs a width", f.Name)
			}
		case TypeTimestamp:
			if z, ok := f.Timezone.Get(); ok && !validZone(z) {
				return badRequest("schema: %q: timezone %q is no IANA zone or offset", f.Name, z)
			}
		case TypeEnum:
			if len(f.Symbols) == 0 {
				return badRequest("schema: enum %q needs symbols", f.Name)
			}
		case TypeList:
			if f.Item == nil {
				return badRequest("schema: list %q needs an item", f.Name)
			}
			children = []gen.Field{*f.Item}
		case TypeMap:
			if f.Key == nil || f.Value == nil {
				return badRequest("schema: map %q needs a key and a value", f.Name)
			}
			children = []gen.Field{*f.Key, *f.Value}
		case TypeStruct, TypeUnion:
			if len(f.Fields) == 0 {
				return badRequest("schema: %s %q needs fields", f.Type, f.Name)
			}
			children = f.Fields
		case TypeNull, TypeBoolean, TypeInt8, TypeInt16, TypeInt32, TypeInt64, TypeUint8, TypeUint16, TypeUint32,
			TypeUint64, TypeFloat16, TypeFloat32, TypeFloat64, TypeString, TypeBinary, TypeDate, TypeTime,
			TypeDuration, TypeInterval, TypeUUID:
		default:
			return badRequest("schema: %q has the type %q, which the Gear does not write", f.Name, f.Type)
		}
		if f.Type == TypeMap && f.Key.Nullable {
			return badRequest("schema: the key of map %q cannot be nullable", f.Name)
		}
		if f.Type == TypeList || f.Type == TypeMap {
			// An item, a key and a value are checked one by one: their names need not differ.
			for _, c := range children {
				if err := checkSchema([]gen.Field{c}, depth+1, l); err != nil {
					return err
				}
			}
		} else if children != nil {
			if err := checkSchema(children, depth+1, l); err != nil {
				return err
			}
		}
	}
	return nil
}

// schemaDepth is how deep the fields nest.
func schemaDepth(fs []gen.Field) int {
	d := 0
	for i := range fs {
		f := &fs[i]
		c := 0
		if f.Item != nil {
			c = max(c, schemaDepth([]gen.Field{*f.Item}))
		}
		if f.Key != nil {
			c = max(c, schemaDepth([]gen.Field{*f.Key}))
		}
		if f.Value != nil {
			c = max(c, schemaDepth([]gen.Field{*f.Value}))
		}
		c = max(c, schemaDepth(f.Fields))
		d = max(d, c+1)
	}
	return d
}
