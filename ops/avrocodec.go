package ops

import (
	"bytes"
	"compress/bzip2"
	"compress/flate"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"math/big"
	"strconv"

	"github.com/klauspost/compress/snappy"
	"github.com/klauspost/compress/zstd"
	"github.com/twmb/avro"

	"github.com/ZhijieGears/tablefile/gen"
)

// The binary encoding and the object container file of the Avro 1.12 specification
// (https://avro.apache.org/docs/1.12.0/specification/, sections "Binary Encoding" and "Object Container Files").
// Values go straight between the bytes and the cells' canonical texts, so maps keep their order and files written
// from the same table are the same bytes.

var errAvro = errors.New("malformed Avro data")

// avroReader reads binary-encoded values from a block.
type avroReader struct {
	b     []byte
	i     int
	limit int // the most bytes one string, bytes or count may claim
}

func (r *avroReader) long() (int64, error) {
	v, n := binary.Uvarint(r.b[r.i:])
	if n <= 0 {
		return 0, errAvro
	}
	r.i += n
	return int64(v>>1) ^ -int64(v&1), nil //nolint:gosec // zig-zag decoding of a 64-bit value (section "Primitive Types")
}

func (r *avroReader) bytes() ([]byte, error) {
	n, err := r.long()
	if err != nil || n < 0 || n > int64(len(r.b)-r.i) || n > int64(r.limit) {
		return nil, errAvro
	}
	out := r.b[r.i : r.i+int(n)]
	r.i += int(n)
	return out, nil
}

func (r *avroReader) fixed(n int) ([]byte, error) {
	if n < 0 || n > len(r.b)-r.i {
		return nil, errAvro
	}
	out := r.b[r.i : r.i+n]
	r.i += n
	return out, nil
}

// blocks calls each for every item of an array or map: blocks of a count (negative: followed by a byte size), until
// a count of 0.
func (r *avroReader) blocks(each func() error) error {
	for {
		n, err := r.long()
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		if n < 0 {
			n = -n
			if _, err := r.long(); err != nil {
				return err
			}
		}
		if n > int64(len(r.b)-r.i) {
			// Every item takes at least a byte but for nulls; more items than bytes left is a lie.
			return errAvro
		}
		for range n {
			if err := each(); err != nil {
				return err
			}
		}
	}
}

// decode reads a value of the node as a cell value.
func (a *anode) decode(r *avroReader) (any, error) {
	if a.inner != nil {
		k, err := r.long()
		if err != nil || k != 0 && k != 1 {
			return nil, errAvro
		}
		if int(k) == a.nullable {
			return nil, nil
		}
		return a.inner.decode(r)
	}
	n, f := a.node, &a.field
	switch n.Type {
	case "union":
		k, err := r.long()
		if err != nil || k < 0 || k >= int64(len(a.children)) {
			return nil, errAvro
		}
		v, err := a.children[k].decode(r)
		if err != nil || n.Branches[k].Type == "null" {
			return nil, err
		}
		return unionVal{variant: int(k), v: v}, nil
	case "null":
		return nil, nil
	case "boolean":
		b, err := r.fixed(1)
		if err != nil || b[0] > 1 {
			return nil, errAvro
		}
		return strconv.FormatBool(b[0] == 1), nil
	case "int", "long":
		v, err := r.long()
		if err != nil || n.Type == "int" && (v > math.MaxInt32 || v < math.MinInt32) {
			return nil, errAvro
		}
		switch f.Type {
		case TypeDate:
			return formatDate(v), nil
		case TypeTime:
			return formatTime(v, fieldUnit(f)), nil
		case TypeTimestamp:
			return formatTimestamp(v, fieldUnit(f), f.Timezone.Set), nil
		}
		return strconv.FormatInt(v, 10), nil
	case "float":
		b, err := r.fixed(4)
		if err != nil {
			return nil, err
		}
		return formatFloat(float64(math.Float32frombits(binary.LittleEndian.Uint32(b))), 32), nil
	case "double":
		b, err := r.fixed(8)
		if err != nil {
			return nil, err
		}
		return formatFloat(math.Float64frombits(binary.LittleEndian.Uint64(b)), 64), nil
	case "bytes", "string", "fixed":
		var b []byte
		var err error
		if n.Type == "fixed" {
			b, err = r.fixed(n.Size)
		} else {
			b, err = r.bytes()
		}
		if err != nil {
			return nil, err
		}
		switch f.Type {
		case TypeDecimal:
			return formatDecimal(twosComplement(b), f.Scale.Or(0)), nil
		case TypeInterval:
			return formatInterval(int64(binary.LittleEndian.Uint32(b)), int64(binary.LittleEndian.Uint32(b[4:])),
				int64(binary.LittleEndian.Uint32(b[8:])), "ms"), nil
		case TypeUUID:
			if n.Type == "fixed" {
				return formatUUID(b), nil
			}
			return string(b), nil
		case TypeString:
			return string(b), nil
		}
		return base64.StdEncoding.EncodeToString(b), nil
	case "enum":
		k, err := r.long()
		if err != nil || k < 0 || k >= int64(len(n.Symbols)) {
			return nil, errAvro
		}
		return n.Symbols[k], nil
	case "array":
		out := []any{}
		err := r.blocks(func() error {
			v, err := a.children[0].decode(r)
			out = append(out, v)
			return err
		})
		return out, err
	case "map":
		out := []any{}
		err := r.blocks(func() error {
			k, err := r.bytes()
			if err != nil {
				return err
			}
			v, err := a.children[0].decode(r)
			out = append(out, [2]any{string(k), v})
			return err
		})
		return out, err
	case "record":
		out := make(structVal, len(a.children))
		for i, c := range a.children {
			v, err := c.decode(r)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	}
	return nil, errAvro
}

// encode appends a cell value of the node in the binary encoding; the value has passed checkValue.
func (a *anode) encode(b []byte, v any) ([]byte, error) {
	if a.inner != nil {
		if v == nil {
			return appendLong(b, int64(a.nullable)), nil
		}
		return a.inner.encode(appendLong(b, int64(1-a.nullable)), v)
	}
	n, f := a.node, &a.field
	switch n.Type {
	case "union":
		if v == nil {
			for i := range n.Branches {
				if n.Branches[i].Type == "null" {
					return appendLong(b, int64(i)), nil
				}
			}
			return nil, errNotNullable
		}
		u, _ := v.(unionVal)
		return a.children[u.variant].encode(appendLong(b, int64(u.variant)), u.v)
	case "null":
		return b, nil
	case "array":
		items, _ := v.([]any)
		if len(items) > 0 {
			b = appendLong(b, int64(len(items)))
		}
		for _, it := range items {
			var err error
			if b, err = a.children[0].encode(b, it); err != nil {
				return nil, err
			}
		}
		return append(b, 0), nil
	case "map":
		items, _ := v.([]any)
		if len(items) > 0 {
			b = appendLong(b, int64(len(items)))
		}
		for _, it := range items {
			kv, _ := it.([2]any)
			k, _ := kv[0].(string)
			b = appendBytes(b, []byte(k))
			var err error
			if b, err = a.children[0].encode(b, kv[1]); err != nil {
				return nil, err
			}
		}
		return append(b, 0), nil
	case "record":
		fs, _ := v.(structVal)
		for i, c := range a.children {
			var err error
			if b, err = c.encode(b, fs[i]); err != nil {
				return nil, err
			}
		}
		return b, nil
	}
	s, _ := v.(string)
	switch n.Type {
	case "boolean":
		t, err := parseBool(s)
		if t {
			return append(b, 1), err
		}
		return append(b, 0), err
	case "int", "long":
		var x int64
		var err error
		switch f.Type {
		case TypeDate:
			var d int32
			d, err = parseDateText(s)
			x = int64(d)
		case TypeTime:
			x, err = parseTimeText(f, s)
		case TypeTimestamp:
			x, err = parseTimestampText(f, s)
		default:
			x, err = parseIntText(s, 64)
		}
		return appendLong(b, x), err
	case "float":
		x, err := parseFloatText(s, 32)
		return binary.LittleEndian.AppendUint32(b, math.Float32bits(float32(x))), err
	case "double":
		x, err := parseFloatText(s, 64)
		return binary.LittleEndian.AppendUint64(b, math.Float64bits(x)), err
	case "enum":
		k, err := parseEnumText(f, s)
		return appendLong(b, int64(k)), err
	case "string":
		return appendBytes(b, []byte(s)), nil
	case "bytes", "fixed":
		var raw []byte
		var err error
		switch f.Type {
		case TypeDecimal:
			var u *big.Int
			if u, err = parseDecimalText(f, s); err == nil {
				if n.Type == "fixed" {
					raw = twosBytes(u, n.Size)
				} else {
					raw = minimalTwos(u)
				}
			}
		case TypeInterval:
			m, d, t, ok := parseInterval(s, fieldUnit(f))
			ms := t * 1000 / unitPerSecond(fieldUnit(f))
			if !ok || m < 0 || d < 0 || ms < 0 || m > math.MaxUint32 || d > math.MaxUint32 || ms > math.MaxUint32 {
				return nil, errText
			}
			raw = binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil,
				uint32(m)), uint32(d)), uint32(ms)) //nolint:gosec // checked against 2^32 above
		case TypeUUID:
			raw, err = parseUUIDText(s)
		case TypeFixedBinary:
			raw, err = parseFixedText(f, s)
		default:
			raw, err = parseBinaryText(s)
		}
		if err != nil {
			return nil, err
		}
		if n.Type == "fixed" {
			return append(b, raw...), nil
		}
		return appendBytes(b, raw), nil
	}
	return nil, errText
}

// minimalTwos writes u in as few big-endian two's complement bytes as hold it (the decimal of bytes).
func minimalTwos(u *big.Int) []byte {
	n := 1
	for {
		lim := new(big.Int).Lsh(big.NewInt(1), uint(8*n-1)) //nolint:gosec // n stays small: the bytes of a decimal
		if u.Cmp(lim) < 0 && u.Cmp(new(big.Int).Neg(lim)) >= 0 {
			return twosBytes(u, n)
		}
		n++
	}
}

func appendLong(b []byte, v int64) []byte {
	return binary.AppendUvarint(b, uint64(v<<1^v>>63)) //nolint:gosec // zig-zag encoding (section "Primitive Types")
}

func appendBytes(b, v []byte) []byte {
	return append(appendLong(b, int64(len(v))), v...)
}

// ocfFile is an object container file being read: its metadata, schema and blocks.
type ocfFile struct {
	r     avroReader
	meta  map[string][]byte
	keys  []string // the metadata keys in file order
	sync  []byte
	codec string
	root  *anode
	block avroReader
	left  int64 // the values left in the current block
	l     Limits
	zr    *zstd.Decoder
	blocks int
}

func openOCF(b []byte, l Limits) (*ocfFile, error) {
	if len(b) < 4 || string(b[:4]) != avroMagic {
		return nil, errAvro
	}
	f := &ocfFile{r: avroReader{b: b, i: 4, limit: len(b)}, meta: map[string][]byte{}, l: l}
	err := f.r.blocks(func() error {
		k, err := f.r.bytes()
		if err != nil {
			return err
		}
		v, err := f.r.bytes()
		if _, seen := f.meta[string(k)]; !seen {
			f.keys = append(f.keys, string(k))
		}
		f.meta[string(k)] = v
		return err
	})
	if err != nil {
		return nil, err
	}
	if f.sync, err = f.r.fixed(16); err != nil {
		return nil, err
	}
	f.codec = string(f.meta["avro.codec"])
	switch f.codec {
	case "", "null", "deflate", "snappy", "zstandard", "bzip2":
	default:
		return nil, unsupported{fmt.Errorf("the Avro codec %q", f.codec)}
	}
	s, err := avro.Parse(string(f.meta["avro.schema"]))
	if err != nil {
		return nil, fmt.Errorf("the Avro schema: %w", err)
	}
	if f.root, err = avroField(s.Root(), "value", 0, l); err != nil {
		return nil, unsupported{err}
	}
	return f, nil
}

// next gives the next value, nil at the end of the file.
func (f *ocfFile) next(budget *int64) (any, bool, error) {
	for f.left == 0 {
		if f.r.i == len(f.r.b) {
			return nil, false, nil
		}
		count, err := f.r.long()
		if err != nil || count < 0 {
			return nil, false, errAvro
		}
		data, err := f.r.bytes()
		if err != nil {
			return nil, false, err
		}
		sync, err := f.r.fixed(16)
		if err != nil || !bytes.Equal(sync, f.sync) {
			return nil, false, errors.New("an Avro block's sync marker differs from the header's")
		}
		if data, err = f.decompress(data, budget); err != nil {
			return nil, false, err
		}
		f.block, f.left = avroReader{b: data, limit: len(data)}, count
		f.blocks++
	}
	v, err := f.root.decode(&f.block)
	f.left--
	if f.left == 0 && err == nil && f.block.i != len(f.block.b) {
		err = errors.New("an Avro block holds more bytes than its values")
	}
	return v, true, err
}

// decompress inflates a block within the decoded_bytes budget: a block that would exceed it is not inflated further.
func (f *ocfFile) decompress(data []byte, budget *int64) ([]byte, error) {
	var r io.Reader
	switch f.codec {
	case "", "null":
		*budget -= int64(len(data))
		if *budget < 0 {
			return nil, errBudget
		}
		return data, nil
	case "deflate":
		r = flate.NewReader(bytes.NewReader(data))
	case "bzip2":
		r = bzip2.NewReader(bytes.NewReader(data))
	case "snappy":
		// The snappy block and the CRC-32 (big-endian) of the uncompressed data (section "Required Codecs").
		if len(data) < 4 {
			return nil, errAvro
		}
		n, err := snappy.DecodedLen(data[:len(data)-4])
		if err != nil || int64(n) > *budget {
			return nil, errBudget
		}
		out, err := snappy.Decode(nil, data[:len(data)-4])
		if err != nil {
			return nil, err
		}
		if crc32.ChecksumIEEE(out) != binary.BigEndian.Uint32(data[len(data)-4:]) {
			return nil, errors.New("an Avro snappy block's CRC-32 differs")
		}
		*budget -= int64(len(out))
		return out, nil
	case "zstandard":
		if f.zr == nil {
			var err error
			if f.zr, err = zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(64<<20)); err != nil {
				return nil, err
			}
		}
		if err := f.zr.Reset(bytes.NewReader(data)); err != nil {
			return nil, err
		}
		r = f.zr
	}
	out, err := io.ReadAll(io.LimitReader(r, *budget+1))
	if err != nil {
		return nil, err
	}
	*budget -= int64(len(out))
	if *budget < 0 {
		return nil, errBudget
	}
	return out, nil
}

func (f *ocfFile) close() {
	if f.zr != nil {
		f.zr.Close()
	}
}

// writeOCF writes an object container file: rows of cell values, n values a block.
func writeOCF(w io.Writer, fs []gen.Field, rows [][]any, codec gen.WriteTableRequestCodec, n int64, meta []gen.KeyValue) error {
	js, err := avroSchemaJSON(fs)
	if err != nil {
		return err
	}
	s, err := avro.Parse(js)
	if err != nil {
		return fmt.Errorf("the Avro schema: %w", err)
	}
	root, err := avroField(s.Root(), "row", 0, Limits{Depth: 1 << 20, Fields: 1 << 30})
	if err != nil {
		return err
	}
	name := map[gen.WriteTableRequestCodec]string{gen.WriteTableRequestCodecNone: "null", gen.WriteTableRequestCodecDeflate: "deflate",
		gen.WriteTableRequestCodecSnappy: "snappy", gen.WriteTableRequestCodecZstd: "zstandard"}[codec]
	if name == "" {
		return badRequest("codec: Avro writes none, deflate, snappy or zstd")
	}
	// The sync marker is a hash of the schema, not random, so that the same table makes the same file.
	sum := sha256.Sum256([]byte(js))
	sync := sum[:16]
	h := []byte(avroMagic)
	pairs := [][2]string{{"avro.schema", js}, {"avro.codec", name}}
	for _, kv := range meta {
		if kv.Key == "avro.schema" || kv.Key == "avro.codec" {
			return badRequest("metadata: %s is the container's own", kv.Key)
		}
		pairs = append(pairs, [2]string{kv.Key, kv.Value})
	}
	h = appendLong(h, int64(len(pairs)))
	for _, p := range pairs {
		h = appendBytes(appendBytes(h, []byte(p[0])), []byte(p[1]))
	}
	h = append(append(h, 0), sync...)
	if _, err := w.Write(h); err != nil {
		return err
	}
	var zw *zstd.Encoder
	if codec == gen.WriteTableRequestCodecZstd {
		if zw, err = zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1)); err != nil {
			return err
		}
		defer func() { _ = zw.Close() }()
	}
	flush := func(block []byte, count int64) error {
		data := block
		switch codec {
		case gen.WriteTableRequestCodecDeflate:
			var buf bytes.Buffer
			fw, _ := flate.NewWriter(&buf, flate.DefaultCompression)
			_, _ = fw.Write(block)
			_ = fw.Close()
			data = buf.Bytes()
		case gen.WriteTableRequestCodecSnappy:
			data = binary.BigEndian.AppendUint32(snappy.Encode(nil, block), crc32.ChecksumIEEE(block))
		case gen.WriteTableRequestCodecZstd:
			data = zw.EncodeAll(block, nil)
		}
		out := appendBytes(appendLong(nil, count), data)
		_, err := w.Write(append(out, sync...))
		return err
	}
	var block []byte
	var count int64
	for _, r := range rows {
		for c, v := range r {
			if block, err = root.children[c].encode(block, v); err != nil {
				return err
			}
		}
		if count++; count == n {
			if err := flush(block, count); err != nil {
				return err
			}
			block, count = block[:0], 0
		}
	}
	if count > 0 {
		return flush(block, count)
	}
	return nil
}
