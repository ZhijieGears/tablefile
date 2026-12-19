package ops

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"reflect"
	"strconv"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/snappy"
	"github.com/klauspost/compress/zstd"
	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/compress"
	pqgzip "github.com/parquet-go/parquet-go/compress/gzip"
	"github.com/parquet-go/parquet-go/deprecated"
	pqencoding "github.com/parquet-go/parquet-go/encoding"
	"github.com/parquet-go/parquet-go/encoding/thrift"
	"github.com/parquet-go/parquet-go/format"

	"github.com/ZhijieGears/tablefile/gen"
)

// Parquet (https://parquet.apache.org/docs/file-format/, the Thrift definitions of parquet-format 2.12) through
// parquet-go/parquet-go v0.34.0: pages are read with it; the schema, the record assembly from repetition and
// definition levels (Melnik et al., "Dremel" (2010), section 4.3) and the limits are here.

// pnode is a node of a Parquet schema as the contract's fields: its levels, its leaves and how to assemble it.
type pnode struct {
	field    gen.Field
	kind     pkind
	optional bool
	def, rep int // the levels at this node
	// For lists and maps: the levels of the repeated node.
	rdef, rrep int
	leaf       int // the column of a leaf
	leaves     []int
	children   []*pnode // struct fields; the element of a list; the key and value of a map
	format     func(parquet.Value) string
}

type pkind uint8

const (
	pLeaf pkind = iota
	pStruct
	pList
	pMap
)

var errParquet = errors.New("malformed Parquet schema")

// schemaReader walks the flattened schema of the file metadata (depth-first, NumChildren per group).
type schemaReader struct {
	els   []format.SchemaElement
	i     int
	leafs int
	l     Limits
}

func (s *schemaReader) next() (*format.SchemaElement, error) {
	if s.i >= len(s.els) {
		return nil, errParquet
	}
	e := &s.els[s.i]
	s.i++
	return e, nil
}

// node reads the element at s.i and its children.
func (s *schemaReader) node(def, rep, depth int) (*pnode, error) {
	if depth > s.l.Depth {
		return nil, fmt.Errorf("nested deeper than the depth limit (%d)", s.l.Depth)
	}
	e, err := s.next()
	if err != nil {
		return nil, err
	}
	return s.element(e, def, rep, depth)
}

func repetition(e *format.SchemaElement) format.FieldRepetitionType {
	r, _ := e.RepetitionType.Get()
	return r
}

func (s *schemaReader) children(e *format.SchemaElement, def, rep, depth int) ([]*pnode, error) {
	n, _ := e.NumChildren.Get()
	if n < 0 || int(n) > len(s.els) {
		return nil, errParquet
	}
	out := make([]*pnode, 0, n)
	for range n {
		c, err := s.node(def, rep, depth+1)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func (s *schemaReader) element(e *format.SchemaElement, def, rep, depth int) (*pnode, error) {
	r := repetition(e)
	if r == format.Repeated {
		// A repeated field outside a LIST or MAP annotation is a list of required elements (LogicalTypes.md,
		// "Backward-compatibility rules").
		p := &pnode{field: gen.Field{Name: e.Name, Type: TypeList}, kind: pList, def: def, rep: rep, rdef: def + 1, rrep: rep + 1}
		el, err := s.plain(e, def+1, rep+1, depth, false)
		if err != nil {
			return nil, err
		}
		// The element keeps the field's name, as Apache Arrow's reader names it (parquet/arrow/schema.cc of
		// Apache Arrow 26).
		p.children = []*pnode{el}
		p.field.Item = &el.field
		p.leaves = el.leaves
		return p, nil
	}
	if r == format.Optional {
		def++
	}
	return s.plain(e, def, rep, depth, r == format.Optional)
}

// plain reads an element whose own repetition is already counted in def and rep.
func (s *schemaReader) plain(e *format.SchemaElement, def, rep, depth int, optional bool) (*pnode, error) {
	p := &pnode{field: gen.Field{Name: e.Name, Nullable: optional}, optional: optional, def: def, rep: rep}
	n, isGroup := e.NumChildren.Get()
	if !isGroup || n == 0 && !e.Type.Valid {
		if !e.Type.Valid {
			return nil, errParquet
		}
		p.kind, p.leaf = pLeaf, s.leafs
		p.leaves = []int{s.leafs}
		s.leafs++
		if s.leafs > s.l.Fields {
			return nil, fmt.Errorf("more columns than the fields limit (%d)", s.l.Fields)
		}
		return p, leafType(e, p)
	}
	ct, _ := e.ConvertedType.Get()
	lt := e.LogicalType.Value
	_, isList := lt.(*format.ListType)
	_, isMap := lt.(*format.MapType)
	isList = isList || ct == deprecated.List && e.ConvertedType.Valid
	isMap = isMap || (ct == deprecated.Map || ct == deprecated.MapKeyValue) && e.ConvertedType.Valid
	if (isList || isMap) && n == 1 {
		inner, err := s.next()
		if err != nil {
			return nil, err
		}
		if repetition(inner) != format.Repeated {
			return nil, errParquet
		}
		p.rdef, p.rrep = def+1, rep+1
		if isMap {
			p.kind, p.field.Type = pMap, TypeMap
			kv, err := s.children(inner, p.rdef, p.rrep, depth+1)
			if err != nil {
				return nil, err
			}
			if len(kv) != 2 {
				return nil, errParquet
			}
			p.children = kv
			p.field.Key, p.field.Value = &kv[0].field, &kv[1].field
			p.leaves = append(append([]int{}, kv[0].leaves...), kv[1].leaves...)
			return p, nil
		}
		p.kind, p.field.Type = pList, TypeList
		var el *pnode
		in, _ := inner.NumChildren.Get()
		if inner.NumChildren.Valid && in == 1 && inner.Name != "array" && inner.Name != e.Name+"_tuple" {
			el, err = s.node(p.rdef, p.rrep, depth+1)
		} else {
			// The repeated node is itself the element (two-level lists).
			el, err = s.plain(inner, p.rdef, p.rrep, depth+1, false)
		}
		if err != nil {
			return nil, err
		}
		p.children = []*pnode{el}
		p.field.Item = &el.field
		p.leaves = el.leaves
		return p, nil
	}
	p.kind, p.field.Type = pStruct, TypeStruct
	cs, err := s.children(e, def, rep, depth)
	if err != nil {
		return nil, err
	}
	p.children = cs
	for _, c := range cs {
		p.field.Fields = append(p.field.Fields, c.field)
		p.leaves = append(p.leaves, c.leaves...)
	}
	return p, nil
}

// leafType sets a leaf's field type and formatter from its physical, logical and converted types (LogicalTypes.md of
// parquet-format).
func leafType(e *format.SchemaElement, p *pnode) error {
	phys, _ := e.Type.Get()
	ct, hasCT := e.ConvertedType.Get()
	width, _ := e.TypeLength.Get()
	f := &p.field
	b64 := func(v parquet.Value) string { return base64.StdEncoding.EncodeToString(v.ByteArray()) }
	decimal := func(precision, scale int32) {
		f.Type = TypeDecimal
		f.Precision, f.Scale = gen.NewOptInt(int(precision)), gen.NewOptInt(int(scale))
		sc := int(scale)
		switch phys {
		case format.Int32:
			p.format = func(v parquet.Value) string { return formatDecimal(big.NewInt(int64(v.Int32())), sc) }
		case format.Int64:
			p.format = func(v parquet.Value) string { return formatDecimal(big.NewInt(v.Int64()), sc) }
		default:
			p.format = func(v parquet.Value) string { return formatDecimal(twosComplement(v.ByteArray()), sc) }
		}
	}
	timeOf := func(unit string, adjusted bool, stamp bool) {
		f.Unit = gen.NewOptTimeUnit(gen.TimeUnit(unit))
		if stamp {
			f.Type = TypeTimestamp
			if adjusted {
				f.Timezone = gen.NewOptString("UTC")
			}
			p.format = func(v parquet.Value) string { return formatTimestamp(v.Int64(), unit, adjusted) }
			return
		}
		f.Type = TypeTime
		if phys == format.Int32 {
			p.format = func(v parquet.Value) string { return formatTime(int64(v.Int32()), unit) }
		} else {
			p.format = func(v parquet.Value) string { return formatTime(v.Int64(), unit) }
		}
	}
	switch lt := e.LogicalType.Value.(type) {
	case *format.StringType, *format.JsonType, *format.EnumType:
		f.Type = TypeString
		p.format = func(v parquet.Value) string { return string(v.ByteArray()) }
		return nil
	case *format.UUIDType:
		f.Type = TypeUUID
		p.format = func(v parquet.Value) string { return formatUUID(v.ByteArray()) }
		return nil
	case *format.DecimalType:
		decimal(lt.Precision, lt.Scale)
		return nil
	case *format.DateType:
		f.Type = TypeDate
		p.format = func(v parquet.Value) string { return formatDate(int64(v.Int32())) }
		return nil
	case *format.TimeType:
		timeOf(parquetUnit(lt.Unit), lt.IsAdjustedToUTC, false)
		return nil
	case *format.TimestampType:
		timeOf(parquetUnit(lt.Unit), lt.IsAdjustedToUTC, true)
		return nil
	case *format.IntType:
		intLeaf(f, p, lt.BitWidth, lt.IsSigned, phys)
		return nil
	case *format.Float16Type:
		f.Type = TypeFloat16
		p.format = func(v parquet.Value) string {
			b := v.ByteArray()
			if len(b) != 2 {
				return "NaN"
			}
			return formatFloat(float64(float16To32(binary.LittleEndian.Uint16(b))), 32)
		}
		return nil
	case *format.NullType:
		f.Type = TypeNull
		p.format = func(parquet.Value) string { return "" }
		return nil
	}
	if hasCT && e.ConvertedType.Valid {
		switch ct {
		case deprecated.UTF8, deprecated.Enum, deprecated.Json:
			f.Type = TypeString
			p.format = func(v parquet.Value) string { return string(v.ByteArray()) }
			return nil
		case deprecated.Decimal:
			pr, _ := e.Precision.Get()
			sc, _ := e.Scale.Get()
			decimal(pr, sc)
			return nil
		case deprecated.Date:
			f.Type = TypeDate
			p.format = func(v parquet.Value) string { return formatDate(int64(v.Int32())) }
			return nil
		case deprecated.TimeMillis:
			timeOf("ms", true, false)
			return nil
		case deprecated.TimeMicros:
			timeOf("us", true, false)
			return nil
		case deprecated.TimestampMillis:
			timeOf("ms", true, true)
			return nil
		case deprecated.TimestampMicros:
			timeOf("us", true, true)
			return nil
		case deprecated.Int8, deprecated.Int16, deprecated.Int32, deprecated.Int64:
			intLeaf(f, p, int8(8<<(ct-deprecated.Int8)), true, phys)
			return nil
		case deprecated.Uint8, deprecated.Uint16, deprecated.Uint32, deprecated.Uint64:
			intLeaf(f, p, int8(8<<(ct-deprecated.Uint8)), false, phys)
			return nil
		case deprecated.Interval:
			f.Type, f.Unit = TypeInterval, gen.NewOptTimeUnit("ms")
			p.format = func(v parquet.Value) string {
				b := v.ByteArray()
				if len(b) != 12 {
					return ""
				}
				return formatInterval(int64(binary.LittleEndian.Uint32(b)), int64(binary.LittleEndian.Uint32(b[4:])),
					int64(binary.LittleEndian.Uint32(b[8:])), "ms")
			}
			return nil
		}
	}
	switch phys {
	case format.Boolean:
		f.Type = TypeBoolean
		p.format = func(v parquet.Value) string { return strconv.FormatBool(v.Boolean()) }
	case format.Int32:
		f.Type = TypeInt32
		p.format = func(v parquet.Value) string { return strconv.FormatInt(int64(v.Int32()), 10) }
	case format.Int64:
		f.Type = TypeInt64
		p.format = func(v parquet.Value) string { return strconv.FormatInt(v.Int64(), 10) }
	case format.Int96:
		// Nanoseconds of the day and the Julian day, the legacy timestamps of Impala and Spark; whether they are UTC
		// instants depends on the writer, so they read as local timestamps, as Apache Arrow's reader gives them
		// (parquet/arrow/schema.cc of Apache Arrow 26, pyarrow 26.0.1).
		f.Type, f.Unit = TypeTimestamp, gen.NewOptTimeUnit("ns")
		p.format = func(v parquet.Value) string {
			i := v.Int96()
			nanos := int64(i[1])<<32 | int64(i[0])
			days := int64(int32(i[2])) - 2440588
			return formatTimestamp(days*86400*1e9+nanos, "ns", false)
		}
	case format.Float:
		f.Type = TypeFloat32
		p.format = func(v parquet.Value) string { return formatFloat(float64(v.Float()), 32) }
	case format.Double:
		f.Type = TypeFloat64
		p.format = func(v parquet.Value) string { return formatFloat(v.Double(), 64) }
	case format.ByteArray:
		f.Type = TypeBinary
		p.format = b64
	case format.FixedLenByteArray:
		f.Type = TypeFixedBinary
		f.Width = gen.NewOptInt(int(width))
		p.format = b64
	default:
		return errParquet
	}
	return nil
}

func intLeaf(f *gen.Field, p *pnode, bits int8, signed bool, phys format.Type) {
	types := map[bool][4]gen.FieldType{true: {TypeInt8, TypeInt16, TypeInt32, TypeInt64}, false: {TypeUint8, TypeUint16, TypeUint32, TypeUint64}}
	k := 3
	switch bits {
	case 8:
		k = 0
	case 16:
		k = 1
	case 32:
		k = 2
	}
	f.Type = types[signed][k]
	switch {
	case signed && phys == format.Int32:
		p.format = func(v parquet.Value) string { return strconv.FormatInt(int64(v.Int32()), 10) }
	case signed:
		p.format = func(v parquet.Value) string { return strconv.FormatInt(v.Int64(), 10) }
	case phys == format.Int32:
		p.format = func(v parquet.Value) string { return strconv.FormatUint(uint64(v.Uint32()), 10) }
	default:
		p.format = func(v parquet.Value) string { return strconv.FormatUint(v.Uint64(), 10) }
	}
}

func parquetUnit(u format.TimeUnit) string {
	switch u.Value.(type) {
	case *format.MilliSeconds:
		return "ms"
	case *format.NanoSeconds:
		return "ns"
	}
	return "us"
}

// twosComplement reads a big-endian two's complement integer (the decimal of BYTE_ARRAY and FIXED_LEN_BYTE_ARRAY).
func twosComplement(b []byte) *big.Int {
	v := new(big.Int).SetBytes(b)
	if len(b) > 0 && b[0]&0x80 != 0 {
		v.Sub(v, new(big.Int).Lsh(big.NewInt(1), uint(len(b))*8))
	}
	return v
}

// assemble builds the value of a node from the values of its leaves in one row (or one instance of an enclosing
// repeated node): vals[c] are column c's values with their levels.
func (p *pnode) assemble(vals [][]parquet.Value) any {
	first := vals[p.leaves[0]]
	if len(first) == 0 {
		return nil
	}
	def := first[0].DefinitionLevel()
	if p.optional && def < p.def {
		return nil
	}
	switch p.kind {
	case pLeaf:
		v := first[0]
		if v.IsNull() {
			return nil
		}
		return p.format(v)
	case pStruct:
		out := make(structVal, len(p.children))
		for i, c := range p.children {
			out[i] = c.assemble(vals)
		}
		return out
	}
	if def < p.rdef {
		return []any{}
	}
	// Split each leaf's values into the instances of the repeated node: a new one starts at repetition level rrep.
	var bounds []int
	for i, v := range first {
		if i == 0 || v.RepetitionLevel() == p.rrep {
			bounds = append(bounds, i)
		}
	}
	n := len(bounds)
	starts := make(map[int][]int, len(p.leaves))
	for _, c := range p.leaves {
		var s []int
		for i, v := range vals[c] {
			if i == 0 || v.RepetitionLevel() == p.rrep {
				s = append(s, i)
			}
		}
		if len(s) != n {
			return nil
		}
		starts[c] = s
	}
	out := make([]any, n)
	sub := make([][]parquet.Value, len(vals))
	for k := range n {
		for _, c := range p.leaves {
			s := starts[c]
			end := len(vals[c])
			if k+1 < n {
				end = s[k+1]
			}
			sub[c] = vals[c][s[k]:end]
		}
		if p.kind == pMap {
			out[k] = [2]any{p.children[0].assemble(sub), p.children[1].assemble(sub)}
		} else {
			out[k] = p.children[0].assemble(sub)
		}
	}
	return out
}

// columnRows reads one leaf column of a row group row by row.
type columnRows struct {
	pages parquet.Pages
	vr    parquet.ValueReader
	buf   []parquet.Value
	i, n  int
	row   []parquet.Value
	eof   bool
}

func (c *columnRows) fill() error {
	for c.i >= c.n && !c.eof {
		if c.vr == nil {
			p, err := c.pages.ReadPage()
			if errors.Is(err, io.EOF) {
				c.eof = true
				return nil
			}
			if err != nil {
				return err
			}
			c.vr = p.Values()
		}
		n, err := c.vr.ReadValues(c.buf)
		c.i, c.n = 0, n
		if errors.Is(err, io.EOF) {
			c.vr = nil
		} else if err != nil {
			return err
		}
	}
	return nil
}

// next gives the values of the next row: the first has repetition level 0, the rest more.
func (c *columnRows) next() ([]parquet.Value, error) {
	c.row = c.row[:0]
	for {
		if err := c.fill(); err != nil {
			return nil, err
		}
		if c.i >= c.n {
			return c.row, nil
		}
		v := c.buf[c.i]
		if len(c.row) > 0 && v.RepetitionLevel() == 0 {
			return c.row, nil
		}
		c.row = append(c.row, v)
		c.i++
	}
}

// boundedCodec decodes a page into at most the size its header declares (the length of dst parquet-go passes),
// so that a page whose data expands further (a decompression bomb) is an error, not an allocation.
type boundedCodec struct {
	compress.Codec
}

var errExpands = errors.New("a page decompresses to more than its header declares")

func (c boundedCodec) Decode(dst, src []byte) ([]byte, error) {
	limit := len(dst)
	switch c.CompressionCodec() {
	case format.Snappy:
		n, err := snappy.DecodedLen(src)
		if err != nil {
			return nil, err
		}
		if n > limit {
			return nil, errExpands
		}
		return c.Codec.Decode(dst, src)
	case format.Gzip:
		r, err := gzip.NewReader(bytes.NewReader(src))
		if err != nil {
			return nil, err
		}
		return readBounded(dst, r, limit)
	case format.Zstd:
		// The window a frame may ask for: the page, or the 8 MiB writers use for small frames (zstd's default
		// window log 23, RFC 8878 section 3.1.1.1.2), not the 512 MiB klauspost/compress v1.21.0 allows by default.
		r, err := zstd.NewReader(bytes.NewReader(src), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(uint64(max(limit, 8<<20)))) //nolint:gosec // limit is a page size, at most 2^31-1 (format.PageHeader)
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return readBounded(dst, r, limit)
	case format.Brotli:
		return readBounded(dst, brotli.NewReader(bytes.NewReader(src)), limit)
	case format.Uncompressed:
		if len(src) > limit {
			return nil, errExpands
		}
		return append(dst[:0], src...), nil
	}
	// LZ4_RAW blocks decode into dst and stop at its end; the deprecated Hadoop LZ4 frames carry their sizes.
	out, err := c.Codec.Decode(dst, src)
	if len(out) > limit {
		return nil, errExpands
	}
	return out, err
}

func readBounded(dst []byte, r io.Reader, limit int) ([]byte, error) {
	out := dst[:0]
	n, err := io.ReadFull(r, dst[:limit])
	out = dst[:n]
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	var one [1]byte
	if k, _ := r.Read(one[:]); k > 0 {
		return nil, errExpands
	}
	return out, nil
}

func boundedCodecs() []compress.Codec {
	var out []compress.Codec
	for _, c := range []format.CompressionCodec{format.Uncompressed, format.Snappy, format.Gzip, format.Brotli, format.Zstd, format.Lz4, format.Lz4Raw} {
		out = append(out, boundedCodec{parquet.LookupCompressionCodec(c)})
	}
	return out
}

// checkPages reads the header of every page of a column chunk (without decoding them) and charges the sizes they
// declare against the decoded_bytes budget before parquet-go allocates for them.
func checkPages(b []byte, md *format.ColumnMetaData, budget *int64) error {
	start := md.DataPageOffset
	if md.DictionaryPageOffset > 0 && md.DictionaryPageOffset < start {
		start = md.DictionaryPageOffset
	}
	end := start + md.TotalCompressedSize
	if start < 4 || md.TotalCompressedSize < 0 || end > int64(len(b)) || end < start {
		return errors.New("a column chunk outside the file")
	}
	if md.TotalUncompressedSize < 0 || md.TotalUncompressedSize > *budget {
		return errBudget
	}
	pos := start
	for pos < end {
		r := bytes.NewReader(b[pos:end])
		var h format.PageHeader
		if err := thrift.NewDecoder(new(thrift.CompactProtocol).NewReader(r)).Decode(&h); err != nil {
			return fmt.Errorf("page header: %w", err)
		}
		if h.UncompressedPageSize < 0 || h.CompressedPageSize < 0 {
			return errors.New("a page of negative size")
		}
		*budget -= int64(h.UncompressedPageSize)
		if *budget < 0 {
			return errBudget
		}
		pos = end - int64(r.Len()) + int64(h.CompressedPageSize)
	}
	return nil
}

var errBudget = errors.New("decoded_bytes")

// parquetNode maps a Field to a Parquet node (LogicalTypes.md); nil for the types Parquet cannot hold.
func parquetNode(f *gen.Field) (parquet.Node, error) {
	var n parquet.Node
	switch f.Type {
	case TypeBoolean:
		n = parquet.Leaf(parquet.BooleanType)
	case TypeInt8, TypeInt16, TypeInt32, TypeInt64:
		n = parquet.Int(intBits(f.Type))
	case TypeUint8, TypeUint16, TypeUint32, TypeUint64:
		n = parquet.Uint(intBits(f.Type))
	case TypeFloat32:
		n = parquet.Leaf(parquet.FloatType)
	case TypeFloat64:
		n = parquet.Leaf(parquet.DoubleType)
	case TypeDecimal:
		p := f.Precision.Or(38)
		switch {
		case p <= 9:
			n = parquet.Decimal(f.Scale.Or(0), p, parquet.Int32Type)
		case p <= 18:
			n = parquet.Decimal(f.Scale.Or(0), p, parquet.Int64Type)
		default:
			n = parquet.Decimal(f.Scale.Or(0), p, parquet.FixedLenByteArrayType(decimalBytes(p)))
		}
	case TypeString:
		n = parquet.String()
	case TypeEnum:
		n = parquet.Enum()
	case TypeBinary:
		n = parquet.Leaf(parquet.ByteArrayType)
	case TypeFixedBinary:
		n = parquet.Leaf(parquet.FixedLenByteArrayType(f.Width.Or(1)))
	case TypeUUID:
		n = parquet.UUID()
	case TypeDate:
		n = parquet.Date()
	case TypeTime:
		n = parquet.TimeAdjusted(pqUnit(fieldUnit(f)), true)
	case TypeTimestamp:
		if fieldUnit(f) == "s" {
			return nil, badRequest("schema: %q: Parquet timestamps are in ms, us or ns", f.Name)
		}
		n = parquet.TimestampAdjusted(pqUnit(fieldUnit(f)), f.Timezone.Set)
	case TypeList:
		el, err := parquetNode(f.Item)
		if err != nil {
			return nil, err
		}
		n = parquet.List(el)
	case TypeMap:
		k, err := parquetNode(f.Key)
		if err != nil {
			return nil, err
		}
		v, err := parquetNode(f.Value)
		if err != nil {
			return nil, err
		}
		n = parquet.Map(k, v)
	case TypeStruct:
		g := orderedGroup{}
		for i := range f.Fields {
			c, err := parquetNode(&f.Fields[i])
			if err != nil {
				return nil, err
			}
			g.names = append(g.names, f.Fields[i].Name)
			g.nodes = append(g.nodes, c)
		}
		n = g
	default:
		return nil, badRequest("schema: %q: Parquet has no %s type", f.Name, f.Type)
	}
	if f.Type == TypeTime && fieldUnit(f) == "s" {
		return nil, badRequest("schema: %q: Parquet times are in ms, us or ns", f.Name)
	}
	if f.Nullable {
		return parquet.Optional(n), nil
	}
	return parquet.Required(n), nil
}

func pqUnit(u string) parquet.TimeUnit {
	switch u {
	case "ms":
		return parquet.Millisecond
	case "ns":
		return parquet.Nanosecond
	}
	return parquet.Microsecond
}

// decimalBytes is the fixed length a decimal of the precision takes (LogicalTypes.md, DECIMAL).
func decimalBytes(precision int) int {
	n := 1
	for {
		max := new(big.Int).Lsh(big.NewInt(1), uint(8*n-1))
		if new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(precision)), nil).Cmp(max) <= 0 {
			return n
		}
		n++
	}
}

// orderedGroup is a group whose fields keep their order (parquet.Group sorts them by name).
type orderedGroup struct {
	names []string
	nodes []parquet.Node
}

type orderedField struct {
	parquet.Node
	name string
}

func (f orderedField) Name() string                           { return f.name }
func (f orderedField) Value(base reflect.Value) reflect.Value { return base }

func (g orderedGroup) ID() int                       { return 0 }
func (g orderedGroup) String() string                { return "group" }
func (g orderedGroup) Type() parquet.Type            { return parquet.Group{}.Type() }
func (g orderedGroup) Optional() bool                { return false }
func (g orderedGroup) Repeated() bool                { return false }
func (g orderedGroup) Required() bool                { return true }
func (g orderedGroup) Leaf() bool                    { return false }
func (g orderedGroup) Encoding() pqencoding.Encoding { return nil }
func (g orderedGroup) Compression() compress.Codec   { return nil }
func (g orderedGroup) GoType() reflect.Type          { return reflect.TypeFor[map[string]any]() }
func (g orderedGroup) Fields() []parquet.Field {
	out := make([]parquet.Field, len(g.nodes))
	for i := range g.nodes {
		out[i] = orderedField{Node: g.nodes[i], name: g.names[i]}
	}
	return out
}

// shred writes a value of a node as the values of its leaves with their levels ("Dremel" (2010), section 4.2):
// cols[c] gets column c's values.
type shredder struct {
	cols [][]parquet.Value
}

// plan is a node of the written schema as shred walks it, with the levels as the reader counts them.
type plan struct {
	f        *gen.Field
	def, rep int // after this node's own optional
	leaf     int
	children []*plan
	leaves   int // the first leaf column under it
	nleaves  int
}

func newPlan(f *gen.Field, def, rep int, next *int) *plan {
	p := &plan{f: f, def: def, rep: rep, leaves: *next}
	if f.Nullable {
		p.def++
	}
	switch f.Type {
	case TypeList:
		// optional/required group (LIST) > repeated group list > element.
		p.children = []*plan{newPlan(f.Item, p.def+1, rep+1, next)}
	case TypeMap:
		p.children = []*plan{newPlan(f.Key, p.def+1, rep+1, next), newPlan(f.Value, p.def+1, rep+1, next)}
	case TypeStruct:
		for i := range f.Fields {
			p.children = append(p.children, newPlan(&f.Fields[i], p.def, rep, next))
		}
	default:
		p.leaf = *next
		*next++
	}
	p.nleaves = *next - p.leaves
	return p
}

// nulls writes a null at every leaf under p at definition level def.
func (s *shredder) nulls(p *plan, rep, def int) {
	for c := p.leaves; c < p.leaves+p.nleaves; c++ {
		s.cols[c] = append(s.cols[c], parquet.NullValue().Level(rep, def, c))
	}
}

func (s *shredder) value(p *plan, v any, rep int) error {
	if v == nil {
		s.nulls(p, rep, p.def-1)
		return nil
	}
	switch p.f.Type {
	case TypeList, TypeMap:
		items, _ := v.([]any)
		if len(items) == 0 {
			s.nulls(p, rep, p.def)
			return nil
		}
		for i, it := range items {
			r := rep
			if i > 0 {
				r = p.children[0].rep
			}
			if p.f.Type == TypeMap {
				kv, _ := it.([2]any)
				if err := s.value(p.children[0], kv[0], r); err != nil {
					return err
				}
				if err := s.value(p.children[1], kv[1], r); err != nil {
					return err
				}
				continue
			}
			if err := s.value(p.children[0], it, r); err != nil {
				return err
			}
		}
		return nil
	case TypeStruct:
		fs, _ := v.(structVal)
		for i, c := range p.children {
			if err := s.value(c, fs[i], rep); err != nil {
				return err
			}
		}
		return nil
	}
	pv, err := parquetLeaf(p.f, v.(string))
	if err != nil {
		return err
	}
	s.cols[p.leaf] = append(s.cols[p.leaf], pv.Level(rep, p.def, p.leaf))
	return nil
}

// parquetLeaf gives the Parquet value of a scalar's canonical text.
func parquetLeaf(f *gen.Field, s string) (parquet.Value, error) {
	switch f.Type {
	case TypeBoolean:
		b, err := parseBool(s)
		return parquet.BooleanValue(b), err
	case TypeInt8, TypeInt16, TypeInt32:
		n, err := parseIntText(s, intBits(f.Type))
		return parquet.Int32Value(int32(n)), err //nolint:gosec // parsed within the type's bits
	case TypeInt64:
		n, err := parseIntText(s, 64)
		return parquet.Int64Value(n), err
	case TypeUint8, TypeUint16, TypeUint32:
		n, err := parseUintText(s, intBits(f.Type))
		return parquet.Int32Value(int32(uint32(n))), err //nolint:gosec // parsed within the type's bits; stored as the same 32 bits (LogicalTypes.md, INT)
	case TypeUint64:
		n, err := parseUintText(s, 64)
		return parquet.Int64Value(int64(n)), err //nolint:gosec // stored as the same 64 bits (LogicalTypes.md, INT)
	case TypeFloat32:
		x, err := parseFloatText(s, 32)
		return parquet.FloatValue(float32(x)), err
	case TypeFloat64:
		x, err := parseFloatText(s, 64)
		return parquet.DoubleValue(x), err
	case TypeDecimal:
		u, err := parseDecimalText(f, s)
		if err != nil {
			return parquet.Value{}, err
		}
		switch p := f.Precision.Or(38); {
		case p <= 9:
			return parquet.Int32Value(int32(u.Int64())), nil //nolint:gosec // at most 9 digits
		case p <= 18:
			return parquet.Int64Value(u.Int64()), nil
		default:
			return parquet.FixedLenByteArrayValue(twosBytes(u, decimalBytes(p))), nil
		}
	case TypeString:
		return parquet.ByteArrayValue([]byte(s)), nil
	case TypeEnum:
		if _, err := parseEnumText(f, s); err != nil {
			return parquet.Value{}, err
		}
		return parquet.ByteArrayValue([]byte(s)), nil
	case TypeBinary:
		b, err := parseBinaryText(s)
		return parquet.ByteArrayValue(b), err
	case TypeFixedBinary:
		b, err := parseFixedText(f, s)
		return parquet.FixedLenByteArrayValue(b), err
	case TypeUUID:
		b, err := parseUUIDText(s)
		return parquet.FixedLenByteArrayValue(b), err
	case TypeDate:
		d, err := parseDateText(s)
		return parquet.Int32Value(d), err
	case TypeTime:
		t, err := parseTimeText(f, s)
		if fieldUnit(f) == "ms" {
			return parquet.Int32Value(int32(t)), err //nolint:gosec // a time of day in ms fits 32 bits
		}
		return parquet.Int64Value(t), err
	case TypeTimestamp:
		t, err := parseTimestampText(f, s)
		return parquet.Int64Value(t), err
	}
	return parquet.Value{}, errText
}

// twosBytes writes u as a big-endian two's complement integer of n bytes.
func twosBytes(u *big.Int, n int) []byte {
	v := new(big.Int).Set(u)
	if v.Sign() < 0 {
		v.Add(v, new(big.Int).Lsh(big.NewInt(1), uint(n)*8)) //nolint:gosec // n is at most 32 (decimalBytes of precision 76)
	}
	b := v.Bytes()
	out := make([]byte, n)
	copy(out[n-len(b):], b)
	return out
}

func parquetCodec(c gen.WriteTableRequestCodec) (compress.Codec, error) {
	switch c {
	case gen.WriteTableRequestCodecNone:
		return &parquet.Uncompressed, nil
	case gen.WriteTableRequestCodecSnappy:
		return &parquet.Snappy, nil
	case gen.WriteTableRequestCodecGzip:
		return &pqgzip.Codec{Level: pqgzip.DefaultCompression}, nil
	case gen.WriteTableRequestCodecBrotli:
		return &parquet.Brotli, nil
	case gen.WriteTableRequestCodecLz4Raw:
		return &parquet.Lz4Raw, nil
	case gen.WriteTableRequestCodecZstd:
		return &parquet.Zstd, nil
	}
	return nil, badRequest("codec: Parquet writes none, snappy, gzip, brotli, lz4_raw or zstd")
}
