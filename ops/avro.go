package ops

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/twmb/avro"

	"github.com/ZhijieGears/tablefile/gen"
)

// Avro object container files (Apache Avro 1.12 specification, https://avro.apache.org/docs/1.12.0/specification/):
// schemas are parsed with twmb/avro v1.11.0 (names, namespaces, validation); the container and the binary encoding
// are read and written in avrocodec.go.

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
