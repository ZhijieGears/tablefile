package ops

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/twmb/avro"
	"github.com/twmb/avro/ocf"

	"github.com/ZhijieGears/tablefile/gen"
)

// Avro object container files (Apache Avro 1.12 specification, https://avro.apache.org/docs/1.12.0/specification/)
// through twmb/avro v1.11.0.

const avroMagic = "Obj\x01"

// anode is an Avro schema node with the field it maps to.
type anode struct {
	node     *avro.SchemaNode
	field    gen.Field
	nullable int // the index of the null branch of a ["null", T] union, -1 otherwise
	inner    *anode
	children []*anode // record fields, union branches; the items of an array, the values of a map
	names    []string // a union's branch names as twmb/avro tags them
}

// avroField maps an Avro schema to a field.
func avroField(n *avro.SchemaNode, name string, depth int, l Limits) (*anode, error) {
	if depth > l.Depth {
		return nil, fmt.Errorf("nested deeper than the depth limit (%d)", l.Depth)
	}
	a := &anode{node: n, nullable: -1, field: gen.Field{Name: name}}
	f := &a.field
	child := func(c *avro.SchemaNode, name string) (*anode, error) { return avroField(c, name, depth+1, l) }
	var err error
	switch n.Type {
	case "union":
		if len(n.Branches) == 2 && (n.Branches[0].Type == "null") != (n.Branches[1].Type == "null") {
			k := 0
			if n.Branches[0].Type == "null" {
				k = 1
			}
			in, err := avroField(&n.Branches[k], name, depth, l)
			if err != nil {
				return nil, err
			}
			in.field.Nullable = true
			a.inner, a.nullable, a.field = in, 1-k, in.field
			return a, nil
		}
		f.Type = TypeUnion
		for i := range n.Branches {
			b := &n.Branches[i]
			bn := branchName(b)
			c, err := child(b, bn)
			if err != nil {
				return nil, err
			}
			if b.Type == "null" {
				f.Nullable = true
			}
			a.children = append(a.children, c)
			a.names = append(a.names, bn)
			f.Fields = append(f.Fields, c.field)
		}
	case "null":
		f.Type, f.Nullable = TypeNull, true
	case "boolean":
		f.Type = TypeBoolean
	case "int":
		switch n.LogicalType {
		case "date":
			f.Type = TypeDate
		case "time-millis":
			f.Type, f.Unit = TypeTime, gen.NewOptTimeUnit("ms")
		default:
			f.Type = TypeInt32
		}
	case "long":
		switch n.LogicalType {
		case "time-micros":
			f.Type, f.Unit = TypeTime, gen.NewOptTimeUnit("us")
		case "timestamp-millis", "timestamp-micros", "timestamp-nanos":
			f.Type, f.Timezone = TypeTimestamp, gen.NewOptString("UTC")
			f.Unit = gen.NewOptTimeUnit(gen.TimeUnit(logicalUnit(n.LogicalType)))
		case "local-timestamp-millis", "local-timestamp-micros", "local-timestamp-nanos":
			f.Type = TypeTimestamp
			f.Unit = gen.NewOptTimeUnit(gen.TimeUnit(logicalUnit(n.LogicalType)))
		default:
			f.Type = TypeInt64
		}
	case "float":
		f.Type = TypeFloat32
	case "double":
		f.Type = TypeFloat64
	case "bytes", "fixed":
		switch {
		case n.LogicalType == "decimal" && n.Precision > 0:
			f.Type = TypeDecimal
			f.Precision, f.Scale = gen.NewOptInt(n.Precision), gen.NewOptInt(n.Scale)
		case n.Type == "fixed" && n.LogicalType == "duration" && n.Size == 12:
			f.Type, f.Unit = TypeInterval, gen.NewOptTimeUnit("ms")
		case n.Type == "fixed" && n.LogicalType == "uuid" && n.Size == 16:
			f.Type = TypeUUID
		case n.Type == "fixed":
			f.Type, f.Width = TypeFixedBinary, gen.NewOptInt(n.Size)
		default:
			f.Type = TypeBinary
		}
	case "string":
		f.Type = TypeString
		if n.LogicalType == "uuid" {
			f.Type = TypeUUID
		}
	case "enum":
		f.Type, f.Symbols = TypeEnum, n.Symbols
	case "array":
		f.Type = TypeList
		c, err := child(n.Items, "item")
		if err != nil {
			return nil, err
		}
		a.children = []*anode{c}
		f.Item = &c.field
	case "map":
		f.Type = TypeMap
		c, err := child(n.Values, "value")
		if err != nil {
			return nil, err
		}
		a.children = []*anode{c}
		f.Key = &gen.Field{Name: "key", Type: TypeString}
		f.Value = &c.field
	case "record":
		f.Type = TypeStruct
		for i := range n.Fields {
			c, err := child(&n.Fields[i].Type, n.Fields[i].Name)
			if err != nil {
				return nil, err
			}
			a.children = append(a.children, c)
			f.Fields = append(f.Fields, c.field)
		}
	default:
		err = fmt.Errorf("the Avro type %q", n.Type)
	}
	return a, err
}

func logicalUnit(lt string) string {
	switch {
	case strings.HasSuffix(lt, "millis"):
		return "ms"
	case strings.HasSuffix(lt, "nanos"):
		return "ns"
	}
	return "us"
}

// branchName is the name twmb/avro tags a union branch with: the full name of a named type, else the type.
func branchName(b *avro.SchemaNode) string {
	switch b.Type {
	case "record", "enum", "fixed":
		if b.Namespace != "" && !strings.Contains(b.Name, ".") {
			return b.Namespace + "." + b.Name
		}
		return b.Name
	}
	return b.Type
}

// value converts what twmb/avro decodes into an any (with TaggedUnions) into the cell value of the node.
func (a *anode) value(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	if a.inner != nil {
		// TaggedUnions tags the value of a ["null", T] union too.
		if m, ok := v.(map[string]any); ok && len(m) == 1 {
			if x, ok := m[branchName(&a.node.Branches[1-a.nullable])]; ok {
				v = x
			}
		}
		return a.inner.value(v)
	}
	f := &a.field
	switch f.Type {
	case TypeUnion:
		m, ok := v.(map[string]any)
		if !ok || len(m) != 1 {
			return nil, errShape
		}
		for k, x := range m {
			for i, n := range a.names {
				if n == k {
					c, err := a.children[i].value(x)
					return unionVal{variant: i, v: c}, err
				}
			}
		}
		return nil, errShape
	case TypeStruct:
		m, ok := v.(map[string]any)
		if !ok {
			return nil, errShape
		}
		out := make(structVal, len(a.children))
		for i, c := range a.children {
			x, err := c.value(m[f.Fields[i].Name])
			if err != nil {
				return nil, err
			}
			out[i] = x
		}
		return out, nil
	case TypeList:
		items, ok := v.([]any)
		if !ok {
			return nil, errShape
		}
		out := make([]any, len(items))
		for i, it := range items {
			x, err := a.children[0].value(it)
			if err != nil {
				return nil, err
			}
			out[i] = x
		}
		return out, nil
	case TypeMap:
		m, ok := v.(map[string]any)
		if !ok {
			return nil, errShape
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]any, len(keys))
		for i, k := range keys {
			x, err := a.children[0].value(m[k])
			if err != nil {
				return nil, err
			}
			out[i] = [2]any{k, x}
		}
		return out, nil
	}
	return avroScalar(f, v)
}

func avroScalar(f *gen.Field, v any) (any, error) {
	switch x := v.(type) {
	case bool:
		return strconv.FormatBool(x), nil
	case int:
		return strconv.Itoa(x), nil
	case int32:
		return strconv.FormatInt(int64(x), 10), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case float32:
		return formatFloat(float64(x), 32), nil
	case float64:
		return formatFloat(x, 64), nil
	case string:
		return x, nil
	case []byte:
		if f.Type == TypeUUID {
			return formatUUID(x), nil
		}
		return base64.StdEncoding.EncodeToString(x), nil
	case *big.Rat:
		scale := f.Scale.Or(0)
		r := new(big.Rat).Mul(x, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)))
		if !r.IsInt() {
			return nil, errShape
		}
		return formatDecimal(r.Num(), scale), nil
	case time.Time:
		if f.Type == TypeDate {
			d, _ := floorDiv(x.Unix(), 86400)
			return formatDate(d), nil
		}
		var n int64
		switch fieldUnit(f) {
		case "ms":
			n = x.UnixMilli()
		case "ns":
			n = x.UnixNano()
		default:
			n = x.UnixMicro()
		}
		return formatTimestamp(n, fieldUnit(f), f.Timezone.Set), nil
	case time.Duration:
		return formatTime(int64(x)/(1e9/unitPerSecond(fieldUnit(f))), fieldUnit(f)), nil
	case avro.Duration:
		return formatInterval(int64(x.Months), int64(x.Days), int64(x.Milliseconds), "ms"), nil
	}
	return nil, fmt.Errorf("an Avro value of %T", v)
}

// avroSchema writes the Avro schema of the fields, as a record named row; nested records, enums and fixed types get
// names from their path so that they are unique.
type avroNamer struct{ used map[string]bool }

func (n *avroNamer) name(base string) string {
	name := avroName(base)
	for k := 2; n.used[name]; k++ {
		name = avroName(base) + "_" + strconv.Itoa(k)
	}
	n.used[name] = true
	return name
}

// avroName makes a name of the specification's form [A-Za-z_][A-Za-z0-9_]* (section "Names").
func avroName(s string) string {
	var b strings.Builder
	for i, r := range s {
		ok := r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9'
		if ok {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "_"
	}
	return b.String()
}

func (n *avroNamer) typeOf(f *gen.Field, path string) (any, error) {
	t, err := n.plain(f, path)
	if err != nil {
		return nil, err
	}
	if f.Nullable && f.Type != TypeNull && f.Type != TypeUnion {
		return []any{"null", t}, nil
	}
	return t, nil
}

func (n *avroNamer) plain(f *gen.Field, path string) (any, error) {
	logical := func(base, lt string) map[string]any { return map[string]any{"type": base, "logicalType": lt} }
	switch f.Type {
	case TypeNull:
		return "null", nil
	case TypeBoolean:
		return "boolean", nil
	case TypeInt8, TypeInt16, TypeInt32, TypeUint8, TypeUint16:
		return "int", nil
	case TypeInt64, TypeUint32:
		return "long", nil
	case TypeFloat32:
		return "float", nil
	case TypeFloat64:
		return "double", nil
	case TypeDecimal:
		return map[string]any{"type": "bytes", "logicalType": "decimal", "precision": f.Precision.Or(38), "scale": f.Scale.Or(0)}, nil
	case TypeString:
		return "string", nil
	case TypeUUID:
		return logical("string", "uuid"), nil
	case TypeBinary:
		return "bytes", nil
	case TypeFixedBinary:
		return map[string]any{"type": "fixed", "name": n.name(path), "size": f.Width.Or(1)}, nil
	case TypeEnum:
		return map[string]any{"type": "enum", "name": n.name(path), "symbols": f.Symbols}, nil
	case TypeDate:
		return logical("int", "date"), nil
	case TypeTime:
		switch fieldUnit(f) {
		case "s", "ms":
			return logical("int", "time-millis"), nil
		case "us":
			return logical("long", "time-micros"), nil
		}
	case TypeTimestamp:
		unit := map[string]string{"s": "millis", "ms": "millis", "us": "micros", "ns": "nanos"}[fieldUnit(f)]
		if f.Timezone.Set {
			return logical("long", "timestamp-"+unit), nil
		}
		return logical("long", "local-timestamp-"+unit), nil
	case TypeInterval:
		if fieldUnit(f) == "s" || fieldUnit(f) == "ms" {
			return map[string]any{"type": "fixed", "name": n.name(path), "size": 12, "logicalType": "duration"}, nil
		}
	case TypeList:
		it, err := n.typeOf(f.Item, path+"_item")
		return map[string]any{"type": "array", "items": it}, err
	case TypeMap:
		if f.Key.Type != TypeString {
			return nil, badRequest("schema: %q: Avro map keys are strings", f.Name)
		}
		v, err := n.typeOf(f.Value, path+"_value")
		return map[string]any{"type": "map", "values": v}, err
	case TypeStruct:
		var fields []any
		for i := range f.Fields {
			t, err := n.typeOf(&f.Fields[i], path+"_"+f.Fields[i].Name)
			if err != nil {
				return nil, err
			}
			fields = append(fields, map[string]any{"name": avroName(f.Fields[i].Name), "type": t})
		}
		return map[string]any{"type": "record", "name": n.name(path), "fields": fields}, nil
	case TypeUnion:
		var bs []any
		for i := range f.Fields {
			t, err := n.plain(&f.Fields[i], path+"_"+f.Fields[i].Name)
			if err != nil {
				return nil, err
			}
			bs = append(bs, t)
		}
		return bs, nil
	}
	return nil, badRequest("schema: %q: Avro has no %s of unit %s", f.Name, f.Type, fieldUnit(f))
}

// avroGo gives the Go value twmb/avro encodes for a cell value of the field.
func avroGo(f *gen.Field, v any, a *anode) (any, error) {
	if v == nil {
		return nil, nil
	}
	if a != nil && a.inner != nil {
		a = a.inner
	}
	switch f.Type {
	case TypeStruct:
		fs, _ := v.(structVal)
		out := make(avro.ArrayRecord, len(fs))
		for i := range fs {
			x, err := avroGo(&f.Fields[i], fs[i], a.children[i])
			if err != nil {
				return nil, err
			}
			out[i] = x
		}
		return out, nil
	case TypeList:
		items, _ := v.([]any)
		out := make([]any, len(items))
		for i, it := range items {
			x, err := avroGo(f.Item, it, a.children[0])
			if err != nil {
				return nil, err
			}
			out[i] = x
		}
		return out, nil
	case TypeMap:
		items, _ := v.([]any)
		out := make(map[string]any, len(items))
		for _, it := range items {
			kv, _ := it.([2]any)
			k, _ := kv[0].(string)
			x, err := avroGo(f.Value, kv[1], a.children[0])
			if err != nil {
				return nil, err
			}
			out[k] = x
		}
		return out, nil
	case TypeUnion:
		u, _ := v.(unionVal)
		x, err := avroGo(&f.Fields[u.variant], u.v, a.children[u.variant])
		return map[string]any{a.names[u.variant]: x}, err
	}
	s, _ := v.(string)
	switch f.Type {
	case TypeBoolean:
		return parseBool(s)
	case TypeInt8, TypeInt16, TypeInt32:
		n, err := parseIntText(s, intBits(f.Type))
		return int32(n), err //nolint:gosec // parsed within the type's bits
	case TypeUint8, TypeUint16:
		n, err := parseUintText(s, intBits(f.Type))
		return int32(n), err //nolint:gosec // parsed within 16 bits
	case TypeInt64:
		return parseIntText(s, 64)
	case TypeUint32:
		n, err := parseUintText(s, 32)
		return int64(n), err //nolint:gosec // parsed within 32 bits
	case TypeFloat32:
		x, err := parseFloatText(s, 32)
		return float32(x), err
	case TypeFloat64:
		return parseFloatText(s, 64)
	case TypeDecimal:
		u, err := parseDecimalText(f, s)
		if err != nil {
			return nil, err
		}
		return new(big.Rat).SetFrac(u, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(f.Scale.Or(0))), nil)), nil
	case TypeString, TypeEnum, TypeUUID:
		return s, nil
	case TypeBinary:
		return parseBinaryText(s)
	case TypeFixedBinary:
		return parseFixedText(f, s)
	case TypeDate:
		d, err := parseDateText(s)
		return time.Unix(int64(d)*86400, 0).UTC(), err
	case TypeTime:
		t, err := parseTimeText(f, s)
		return time.Duration(t * (1e9 / unitPerSecond(fieldUnit(f)))), err
	case TypeTimestamp:
		t, err := parseTimestampText(f, s)
		per := unitPerSecond(fieldUnit(f))
		sec, frac := floorDiv(t, per)
		return time.Unix(sec, frac*(1e9/per)).UTC(), err
	case TypeInterval:
		m, d, t, ok := parseInterval(s, fieldUnit(f))
		if !ok || m < 0 || d < 0 || t < 0 || m > 1<<32-1 || d > 1<<32-1 {
			return nil, errText
		}
		ms := t * 1000 / unitPerSecond(fieldUnit(f))
		if ms > 1<<32-1 {
			return nil, errText
		}
		return avro.Duration{Months: uint32(m), Days: uint32(d), Milliseconds: uint32(ms)}, nil //nolint:gosec // checked against 2^32 above
	}
	return nil, errText
}

// avroCodec gives the OCF codec of a request.
func avroCodec(c gen.WriteTableRequestCodec) (ocf.Codec, error) {
	switch c {
	case gen.WriteTableRequestCodecNone:
		return nil, nil
	case gen.WriteTableRequestCodecDeflate:
		return ocf.DeflateCodec(6), nil
	case gen.WriteTableRequestCodecSnappy:
		return ocf.SnappyCodec(), nil
	case gen.WriteTableRequestCodecZstd:
		return ocf.ZstdCodec(nil, nil)
	}
	return nil, badRequest("codec: Avro writes none, deflate, snappy or zstd")
}

func avroSchemaJSON(fs []gen.Field) (string, error) {
	n := &avroNamer{used: map[string]bool{}}
	st := gen.Field{Name: "row", Type: TypeStruct, Fields: fs}
	t, err := n.plain(&st, "row")
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(t); err != nil {
		return "", err
	}
	return b.String(), nil
}
