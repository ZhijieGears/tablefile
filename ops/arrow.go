package ops

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"math/big"
	"strconv"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/decimal256"
	"github.com/apache/arrow-go/v18/arrow/float16"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"

	"github.com/ZhijieGears/tablefile/gen"
)

// The Arrow IPC formats (https://arrow.apache.org/docs/format/Columnar.html#serialization-and-interprocess-communication-ipc)
// through apache/arrow-go v18.9.0.

const arrowMagic = "ARROW1"

// extensionName is the field metadata key of an Arrow extension type; arrow.uuid is the canonical UUID extension
// (https://arrow.apache.org/docs/format/CanonicalExtensions.html#uuid).
const extensionName = "ARROW:extension:name"

type budgetAllocator struct {
	left int64
}

type budgetError struct{}

func (budgetError) Error() string { return "decoded_bytes" }

func (a *budgetAllocator) Allocate(size int) []byte {
	a.left -= int64(size)
	if a.left < 0 || size < 0 {
		panic(budgetError{})
	}
	return make([]byte, size)
}

func (a *budgetAllocator) Reallocate(size int, b []byte) []byte {
	if size <= cap(b) {
		return b[:size]
	}
	out := a.Allocate(size)
	copy(out, b)
	return out
}

func (a *budgetAllocator) Free([]byte) {}

func arrowField(f arrow.Field, depth int, l Limits) (gen.Field, error) {
	if depth > l.Depth {
		return gen.Field{}, fmt.Errorf("nested deeper than the depth limit (%d)", l.Depth)
	}
	out := gen.Field{Name: f.Name, Nullable: f.Nullable}
	if name, ok := f.Metadata.GetValue(extensionName); ok && name == "arrow.uuid" {
		if fb, ok := f.Type.(*arrow.FixedSizeBinaryType); ok && fb.ByteWidth == 16 {
			out.Type = TypeUUID
			return out, nil
		}
	}
	t := f.Type
	for {
		switch x := t.(type) {
		case *arrow.DictionaryType:
			t = x.ValueType
			continue
		case *arrow.RunEndEncodedType:
			t = x.Encoded()
			continue
		case arrow.ExtensionType:
			t = x.StorageType()
			continue
		}
		break
	}
	child := func(c arrow.Field) (*gen.Field, error) {
		g, err := arrowField(c, depth+1, l)
		return &g, err
	}
	var err error
	switch x := t.(type) {
	case *arrow.NullType:
		out.Type = TypeNull
	case *arrow.BooleanType:
		out.Type = TypeBoolean
	case *arrow.Int8Type:
		out.Type = TypeInt8
	case *arrow.Int16Type:
		out.Type = TypeInt16
	case *arrow.Int32Type:
		out.Type = TypeInt32
	case *arrow.Int64Type:
		out.Type = TypeInt64
	case *arrow.Uint8Type:
		out.Type = TypeUint8
	case *arrow.Uint16Type:
		out.Type = TypeUint16
	case *arrow.Uint32Type:
		out.Type = TypeUint32
	case *arrow.Uint64Type:
		out.Type = TypeUint64
	case *arrow.Float16Type:
		out.Type = TypeFloat16
	case *arrow.Float32Type:
		out.Type = TypeFloat32
	case *arrow.Float64Type:
		out.Type = TypeFloat64
	case arrow.DecimalType:
		out.Type = TypeDecimal
		out.Precision = gen.NewOptInt(int(x.GetPrecision()))
		out.Scale = gen.NewOptInt(int(x.GetScale()))
	case *arrow.StringType, *arrow.LargeStringType, *arrow.StringViewType:
		out.Type = TypeString
	case *arrow.BinaryType, *arrow.LargeBinaryType, *arrow.BinaryViewType:
		out.Type = TypeBinary
	case *arrow.FixedSizeBinaryType:
		out.Type = TypeFixedBinary
		out.Width = gen.NewOptInt(x.ByteWidth)
	case *arrow.Date32Type, *arrow.Date64Type:
		out.Type = TypeDate
	case *arrow.Time32Type:
		out.Type = TypeTime
		out.Unit = gen.NewOptTimeUnit(arrowUnit(x.Unit))
	case *arrow.Time64Type:
		out.Type = TypeTime
		out.Unit = gen.NewOptTimeUnit(arrowUnit(x.Unit))
	case *arrow.TimestampType:
		out.Type = TypeTimestamp
		out.Unit = gen.NewOptTimeUnit(arrowUnit(x.Unit))
		if x.TimeZone != "" {
			out.Timezone = gen.NewOptString(x.TimeZone)
		}
	case *arrow.DurationType:
		out.Type = TypeDuration
		out.Unit = gen.NewOptTimeUnit(arrowUnit(x.Unit))
	case *arrow.MonthIntervalType:
		out.Type = TypeInterval
		out.Unit = gen.NewOptTimeUnit("ms")
	case *arrow.DayTimeIntervalType:
		out.Type = TypeInterval
		out.Unit = gen.NewOptTimeUnit("ms")
	case *arrow.MonthDayNanoIntervalType:
		out.Type = TypeInterval
		out.Unit = gen.NewOptTimeUnit("ns")
	case *arrow.MapType:
		out.Type = TypeMap
		if out.Key, err = child(x.KeyField()); err != nil {
			return out, err
		}
		out.Value, err = child(x.ItemField())
	case arrow.ListLikeType:
		out.Type = TypeList
		out.Item, err = child(x.ElemField())
	case *arrow.StructType:
		out.Type = TypeStruct
		out.Fields = make([]gen.Field, 0, x.NumFields())
		for _, c := range x.Fields() {
			g, err := arrowField(c, depth+1, l)
			if err != nil {
				return out, err
			}
			out.Fields = append(out.Fields, g)
		}
	case arrow.UnionType:
		out.Type = TypeUnion
		for _, c := range x.Fields() {
			g, err := arrowField(c, depth+1, l)
			if err != nil {
				return out, err
			}
			out.Fields = append(out.Fields, g)
		}
	default:
		return out, fmt.Errorf("the Arrow type %s", t)
	}
	return out, err
}

func arrowUnit(u arrow.TimeUnit) gen.TimeUnit {
	switch u { //nolint:exhaustive // the default is seconds (Arrow Schema.fbs TimeUnit)
	case arrow.Millisecond:
		return "ms"
	case arrow.Microsecond:
		return "us"
	case arrow.Nanosecond:
		return "ns"
	}
	return "s"
}

func arrowValue(a arrow.Array, i int, f *gen.Field) any {
	if a.IsNull(i) {
		return nil
	}
	switch x := a.(type) {
	case *array.Dictionary:
		return arrowValue(x.Dictionary(), x.GetValueIndex(i), f)
	case *array.RunEndEncoded:
		return arrowValue(x.Values(), x.GetPhysicalIndex(i), f)
	case array.ExtensionArray:
		return arrowValue(x.Storage(), i, f)
	case *array.Boolean:
		return strconv.FormatBool(x.Value(i))
	case *array.Int8:
		return strconv.FormatInt(int64(x.Value(i)), 10)
	case *array.Int16:
		return strconv.FormatInt(int64(x.Value(i)), 10)
	case *array.Int32:
		return strconv.FormatInt(int64(x.Value(i)), 10)
	case *array.Int64:
		return strconv.FormatInt(x.Value(i), 10)
	case *array.Uint8:
		return strconv.FormatUint(uint64(x.Value(i)), 10)
	case *array.Uint16:
		return strconv.FormatUint(uint64(x.Value(i)), 10)
	case *array.Uint32:
		return strconv.FormatUint(uint64(x.Value(i)), 10)
	case *array.Uint64:
		return strconv.FormatUint(x.Value(i), 10)
	case *array.Float16:
		return formatFloat(float64(x.Value(i).Float32()), 32)
	case *array.Float32:
		return formatFloat(float64(x.Value(i)), 32)
	case *array.Float64:
		return formatFloat(x.Value(i), 64)
	case *array.Decimal32:
		return formatDecimal(big.NewInt(int64(x.Value(i))), f.Scale.Or(0))
	case *array.Decimal64:
		return formatDecimal(big.NewInt(int64(x.Value(i))), f.Scale.Or(0))
	case *array.Decimal128:
		return formatDecimal(x.Value(i).BigInt(), f.Scale.Or(0))
	case *array.Decimal256:
		return formatDecimal(x.Value(i).BigInt(), f.Scale.Or(0))
	case *array.String:
		return x.Value(i)
	case *array.LargeString:
		return x.Value(i)
	case *array.StringView:
		return x.Value(i)
	case *array.Binary:
		return base64.StdEncoding.EncodeToString(x.Value(i))
	case *array.LargeBinary:
		return base64.StdEncoding.EncodeToString(x.Value(i))
	case *array.BinaryView:
		return base64.StdEncoding.EncodeToString(x.Value(i))
	case *array.FixedSizeBinary:
		if f.Type == TypeUUID {
			return formatUUID(x.Value(i))
		}
		return base64.StdEncoding.EncodeToString(x.Value(i))
	case *array.Date32:
		return formatDate(int64(x.Value(i)))
	case *array.Date64:
		d, _ := floorDiv(int64(x.Value(i)), 86400000)
		return formatDate(d)
	case *array.Time32:
		return formatTime(int64(x.Value(i)), fieldUnit(f))
	case *array.Time64:
		return formatTime(int64(x.Value(i)), fieldUnit(f))
	case *array.Timestamp:
		return formatTimestamp(int64(x.Value(i)), fieldUnit(f), f.Timezone.Set)
	case *array.Duration:
		return strconv.FormatInt(int64(x.Value(i)), 10)
	case *array.MonthInterval:
		return formatInterval(int64(x.Value(i)), 0, 0, "ms")
	case *array.DayTimeInterval:
		v := x.Value(i)
		return formatInterval(0, int64(v.Days), int64(v.Milliseconds), "ms")
	case *array.MonthDayNanoInterval:
		v := x.Value(i)
		return formatInterval(int64(v.Months), int64(v.Days), v.Nanoseconds, "ns")
	case *array.Map:
		start, end := x.ValueOffsets(i)
		keys, items := x.Keys(), x.Items()
		out := make([]any, 0, end-start)
		for k := start; k < end; k++ {
			out = append(out, [2]any{arrowValue(keys, int(k), f.Key), arrowValue(items, int(k), f.Value)})
		}
		return out
	case array.ListLike:
		start, end := x.ValueOffsets(i)
		vals := x.ListValues()
		out := make([]any, 0, end-start)
		for k := start; k < end; k++ {
			out = append(out, arrowValue(vals, int(k), f.Item))
		}
		return out
	case *array.Struct:
		out := make(structVal, x.NumField())
		for c := range out {
			out[c] = arrowValue(x.Field(c), i, &f.Fields[c])
		}
		return out
	case *array.SparseUnion:
		c := x.ChildID(i)
		return unionVal{variant: c, v: arrowValue(x.Field(c), i, &f.Fields[c])}
	case *array.DenseUnion:
		c := x.ChildID(i)
		return unionVal{variant: c, v: arrowValue(x.Field(c), int(x.ValueOffset(i)), &f.Fields[c])}
	}
	return nil
}

type arrowSource struct {
	schema *arrow.Schema
	next   func() (arrow.RecordBatch, error)
	count  int64
	close  func()
}

func openArrow(b []byte, mem memory.Allocator) (arrowSource, gen.TableFormat, error) {
	if len(b) >= 12 && string(b[:6]) == arrowMagic && string(b[len(b)-6:]) == arrowMagic {
		r, err := ipc.NewFileReader(bytes.NewReader(b), ipc.WithAllocator(mem))
		if err != nil {
			return arrowSource{}, gen.TableFormatArrow, err
		}
		k := 0
		src := arrowSource{schema: r.Schema(), count: -1, close: func() { _ = r.Close() }}
		src.next = func() (arrow.RecordBatch, error) {
			if k >= r.NumRecords() {
				return nil, nil
			}
			rec, err := r.RecordBatch(k)
			k++
			return rec, err
		}
		return src, gen.TableFormatArrow, nil
	}
	r, err := ipc.NewReader(bytes.NewReader(b), ipc.WithAllocator(mem))
	if err != nil {
		return arrowSource{}, gen.TableFormatArrowStream, err
	}
	src := arrowSource{schema: r.Schema(), count: -1, close: r.Release}
	src.next = func() (arrow.RecordBatch, error) {
		if !r.Next() {
			return nil, r.Err()
		}
		rec := r.RecordBatch()
		rec.Retain()
		return rec, nil
	}
	return src, gen.TableFormatArrowStream, nil
}

func arrowType(f *gen.Field) (arrow.DataType, arrow.Metadata) {
	var md arrow.Metadata
	switch f.Type {
	case TypeNull:
		return arrow.Null, md
	case TypeBoolean:
		return arrow.FixedWidthTypes.Boolean, md
	case TypeInt8:
		return arrow.PrimitiveTypes.Int8, md
	case TypeInt16:
		return arrow.PrimitiveTypes.Int16, md
	case TypeInt32:
		return arrow.PrimitiveTypes.Int32, md
	case TypeInt64:
		return arrow.PrimitiveTypes.Int64, md
	case TypeUint8:
		return arrow.PrimitiveTypes.Uint8, md
	case TypeUint16:
		return arrow.PrimitiveTypes.Uint16, md
	case TypeUint32:
		return arrow.PrimitiveTypes.Uint32, md
	case TypeUint64:
		return arrow.PrimitiveTypes.Uint64, md
	case TypeFloat16:
		return arrow.FixedWidthTypes.Float16, md
	case TypeFloat32:
		return arrow.PrimitiveTypes.Float32, md
	case TypeFloat64:
		return arrow.PrimitiveTypes.Float64, md
	case TypeDecimal:
		p, s := int32(f.Precision.Or(38)), int32(f.Scale.Or(0)) //nolint:gosec // precision and scale are at most 76 (contract/openapi.yaml)
		if p <= 38 {
			return &arrow.Decimal128Type{Precision: p, Scale: s}, md
		}
		return &arrow.Decimal256Type{Precision: p, Scale: s}, md
	case TypeString, TypeEnum:
		return arrow.BinaryTypes.String, md
	case TypeBinary:
		return arrow.BinaryTypes.Binary, md
	case TypeFixedBinary:
		return &arrow.FixedSizeBinaryType{ByteWidth: f.Width.Or(1)}, md
	case TypeUUID:
		return &arrow.FixedSizeBinaryType{ByteWidth: 16}, arrow.NewMetadata([]string{extensionName, "ARROW:extension:metadata"}, []string{"arrow.uuid", ""})
	case TypeDate:
		return arrow.FixedWidthTypes.Date32, md
	case TypeTime:
		switch fieldUnit(f) {
		case "s":
			return arrow.FixedWidthTypes.Time32s, md
		case "ms":
			return arrow.FixedWidthTypes.Time32ms, md
		case "us":
			return arrow.FixedWidthTypes.Time64us, md
		}
		return arrow.FixedWidthTypes.Time64ns, md
	case TypeTimestamp:
		return &arrow.TimestampType{Unit: timeUnit(fieldUnit(f)), TimeZone: f.Timezone.Or("")}, md
	case TypeDuration:
		return &arrow.DurationType{Unit: timeUnit(fieldUnit(f))}, md
	case TypeInterval:
		return arrow.FixedWidthTypes.MonthDayNanoInterval, md
	case TypeList:
		t, m := arrowType(f.Item)
		return arrow.ListOfField(arrow.Field{Name: f.Item.Name, Type: t, Nullable: f.Item.Nullable, Metadata: m}), md
	case TypeMap:
		kt, _ := arrowType(f.Key)
		vt, vm := arrowType(f.Value)
		m := arrow.MapOfWithMetadata(kt, arrow.Metadata{}, vt, vm)
		m.SetItemNullable(f.Value.Nullable)
		return m, md
	case TypeStruct:
		return arrow.StructOf(arrowFields(f.Fields)...), md
	case TypeUnion:
		codes := make([]arrow.UnionTypeCode, len(f.Fields))
		for i := range codes {
			codes[i] = arrow.UnionTypeCode(i)
		}
		return arrow.DenseUnionOf(arrowFields(f.Fields), codes), md
	}
	return arrow.Null, md
}

func timeUnit(u string) arrow.TimeUnit {
	switch u {
	case "s":
		return arrow.Second
	case "ms":
		return arrow.Millisecond
	case "us":
		return arrow.Microsecond
	}
	return arrow.Nanosecond
}

func arrowFields(fs []gen.Field) []arrow.Field {
	out := make([]arrow.Field, len(fs))
	for i := range fs {
		t, m := arrowType(&fs[i])
		out[i] = arrow.Field{Name: fs[i].Name, Type: t, Nullable: fs[i].Nullable, Metadata: m}
	}
	return out
}

func appendArrow(b array.Builder, f *gen.Field, v any) error {
	if v == nil {
		if !f.Nullable && f.Type != TypeNull {
			return errNotNullable
		}
		b.AppendNull()
		return nil
	}
	s, _ := v.(string)
	var err error
	switch x := b.(type) {
	case *array.NullBuilder:
		return errText
	case *array.BooleanBuilder:
		var t bool
		if t, err = parseBool(s); err == nil {
			x.Append(t)
		}
	case *array.Int8Builder:
		var n int64
		if n, err = parseIntText(s, 8); err == nil {
			x.Append(int8(n)) //nolint:gosec // parsed within the type's bits (strconv.ParseInt, ParseUint)
		}
	case *array.Int16Builder:
		var n int64
		if n, err = parseIntText(s, 16); err == nil {
			x.Append(int16(n)) //nolint:gosec // parsed within the type's bits (strconv.ParseInt, ParseUint)
		}
	case *array.Int32Builder:
		var n int64
		if n, err = parseIntText(s, 32); err == nil {
			x.Append(int32(n)) //nolint:gosec // parsed within the type's bits (strconv.ParseInt, ParseUint)
		}
	case *array.Int64Builder:
		var n int64
		if n, err = parseIntText(s, 64); err == nil {
			x.Append(n)
		}
	case *array.Uint8Builder:
		var n uint64
		if n, err = parseUintText(s, 8); err == nil {
			x.Append(uint8(n)) //nolint:gosec // parsed within the type's bits (strconv.ParseInt, ParseUint)
		}
	case *array.Uint16Builder:
		var n uint64
		if n, err = parseUintText(s, 16); err == nil {
			x.Append(uint16(n)) //nolint:gosec // parsed within the type's bits (strconv.ParseInt, ParseUint)
		}
	case *array.Uint32Builder:
		var n uint64
		if n, err = parseUintText(s, 32); err == nil {
			x.Append(uint32(n)) //nolint:gosec // parsed within the type's bits (strconv.ParseInt, ParseUint)
		}
	case *array.Uint64Builder:
		var n uint64
		if n, err = parseUintText(s, 64); err == nil {
			x.Append(n)
		}
	case *array.Float16Builder:
		var h uint16
		if h, err = parseFloat16Text(s); err == nil {
			x.Append(float16.FromBits(h))
		}
	case *array.Float32Builder:
		var n float64
		if n, err = parseFloatText(s, 32); err == nil {
			x.Append(float32(n))
		}
	case *array.Float64Builder:
		var n float64
		if n, err = parseFloatText(s, 64); err == nil {
			x.Append(n)
		}
	case *array.Decimal128Builder:
		var u *big.Int
		if u, err = parseDecimalText(f, s); err == nil {
			x.Append(decimal128.FromBigInt(u))
		}
	case *array.Decimal256Builder:
		var u *big.Int
		if u, err = parseDecimalText(f, s); err == nil {
			x.Append(decimal256.FromBigInt(u))
		}
	case *array.StringBuilder:
		if f.Type == TypeEnum {
			_, err = parseEnumText(f, s)
		}
		if err == nil {
			x.Append(s)
		}
	case *array.BinaryBuilder:
		var bin []byte
		if bin, err = parseBinaryText(s); err == nil {
			x.Append(bin)
		}
	case *array.FixedSizeBinaryBuilder:
		var bin []byte
		if f.Type == TypeUUID {
			bin, err = parseUUIDText(s)
		} else {
			bin, err = parseFixedText(f, s)
		}
		if err == nil {
			x.Append(bin)
		}
	case *array.Date32Builder:
		var d int32
		if d, err = parseDateText(s); err == nil {
			x.Append(arrow.Date32(d))
		}
	case *array.Time32Builder:
		var t int64
		if t, err = parseTimeText(f, s); err == nil {
			x.Append(arrow.Time32(t)) //nolint:gosec // a time of day in s or ms fits 32 bits (Arrow Schema.fbs Time)
		}
	case *array.Time64Builder:
		var t int64
		if t, err = parseTimeText(f, s); err == nil {
			x.Append(arrow.Time64(t))
		}
	case *array.TimestampBuilder:
		var t int64
		if t, err = parseTimestampText(f, s); err == nil {
			x.Append(arrow.Timestamp(t))
		}
	case *array.DurationBuilder:
		var t int64
		if t, err = parseIntText(s, 64); err == nil {
			x.Append(arrow.Duration(t))
		}
	case *array.MonthDayNanoIntervalBuilder:
		m, d, t, ok := parseInterval(s, fieldUnit(f))
		if !ok || m > 1<<31-1 || m < -1<<31 || d > 1<<31-1 || d < -1<<31 {
			return errText
		}
		x.Append(arrow.MonthDayNanoInterval{Months: int32(m), Days: int32(d), Nanoseconds: t * (1e9 / unitPerSecond(fieldUnit(f)))})
	case *array.ListBuilder:
		items, ok := v.([]any)
		if !ok {
			return errShape
		}
		x.Append(true)
		for _, it := range items {
			if err := appendArrow(x.ValueBuilder(), f.Item, it); err != nil {
				return err
			}
		}
	case *array.MapBuilder:
		items, ok := v.([]any)
		if !ok {
			return errShape
		}
		x.Append(true)
		for _, it := range items {
			kv, _ := it.([2]any)
			if kv[0] == nil {
				return errNotNullable
			}
			if err := appendArrow(x.KeyBuilder(), f.Key, kv[0]); err != nil {
				return err
			}
			if err := appendArrow(x.ItemBuilder(), f.Value, kv[1]); err != nil {
				return err
			}
		}
	case *array.StructBuilder:
		fs, ok := v.(structVal)
		if !ok {
			return errShape
		}
		x.Append(true)
		for c := range fs {
			if err := appendArrow(x.FieldBuilder(c), &f.Fields[c], fs[c]); err != nil {
				return err
			}
		}
	case *array.DenseUnionBuilder:
		u, ok := v.(unionVal)
		if !ok {
			return errShape
		}
		x.Append(arrow.UnionTypeCode(u.variant)) //nolint:gosec // at most 127 variants (checked by writeArrow)
		return appendArrow(x.Child(u.variant), &f.Fields[u.variant], u.v)
	default:
		return fmt.Errorf("no builder for %s", f.Type)
	}
	return err
}

func ArrowTableFile(t arrow.Table) ([]byte, error) {
	var buf bytes.Buffer
	w, err := ipc.NewFileWriter(&buf, ipc.WithSchema(t.Schema()))
	if err != nil {
		return nil, err
	}
	r := array.NewTableReader(t, 4096)
	defer r.Release()
	for r.Next() {
		if err := w.Write(r.RecordBatch()); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
