package ops

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/ZhijieGears/tablefile/gen"
)

// Reading a scalar cell's canonical text (contract/openapi.yaml, info.description) as the value a format stores.

var errText = errors.New("not the type's text")

func parseBool(s string) (bool, error) {
	switch s {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, errText
}

func parseIntText(s string, bits int) (int64, error) {
	if !digitsOnly(strings.TrimPrefix(s, "-")) {
		return 0, errText
	}
	return strconv.ParseInt(s, 10, bits)
}

func parseUintText(s string, bits int) (uint64, error) {
	if !digitsOnly(s) {
		return 0, errText
	}
	return strconv.ParseUint(s, 10, bits)
}

func parseFloatText(s string, bits int) (float64, error) {
	switch s {
	case "NaN":
		return math.NaN(), nil
	case "Infinity":
		return math.Inf(1), nil
	case "-Infinity":
		return math.Inf(-1), nil
	}
	if !numberText(s) {
		return 0, errText
	}
	return strconv.ParseFloat(s, bits)
}

func parseDecimalText(f *gen.Field, s string) (*big.Int, error) {
	u, ok := parseDecimal(s, f.Precision.Or(38), f.Scale.Or(0))
	if !ok {
		return nil, errText
	}
	return u, nil
}

func parseBinaryText(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}

func parseFixedText(f *gen.Field, s string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != f.Width.Or(0) {
		return nil, errText
	}
	return b, nil
}

func parseDateText(s string) (int32, error) {
	d, ok := parseDate(s)
	if !ok || d > math.MaxInt32 || d < math.MinInt32 {
		return 0, errText
	}
	return int32(d), nil
}

func fieldUnit(f *gen.Field) string { return string(f.Unit.Or("us")) }

func parseTimeText(f *gen.Field, s string) (int64, error) {
	t, ok := parseTime(s, fieldUnit(f))
	if !ok {
		return 0, errText
	}
	return t, nil
}

func parseTimestampText(f *gen.Field, s string) (int64, error) {
	v, ok := readTimestamp(s, fieldUnit(f), f.Timezone.Or(""))
	if !ok {
		return 0, errText
	}
	return v, nil
}

func parseUUIDText(s string) ([]byte, error) {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return nil, errText
	}
	b, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	if err != nil || strings.ToLower(s) != s {
		return nil, errText
	}
	return b, nil
}

func formatUUID(b []byte) string {
	h := hex.EncodeToString(b)
	if len(h) != 32 {
		return h
	}
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func parseEnumText(f *gen.Field, s string) (int, error) {
	for i, sym := range f.Symbols {
		if sym == s {
			return i, nil
		}
	}
	return 0, errText
}

// float16 converts IEEE 754 binary16 bits to a float32 and back, rounding to nearest even
// (IEEE 754-2019 section 3.6).
func float16To32(h uint16) float32 {
	sign := uint32(h>>15) << 31
	exp := int(h >> 10 & 0x1F)
	frac := uint32(h & 0x3FF)
	switch exp {
	case 0x1F:
		return math.Float32frombits(sign | 0x7F800000 | frac<<13)
	case 0:
		if frac == 0 {
			return math.Float32frombits(sign)
		}
		f := float32(frac) / 1024 / 16384
		if sign != 0 {
			return -f
		}
		return f
	}
	return math.Float32frombits(sign | uint32(exp-15+127)<<23 | frac<<13)
}

func float32To16(f float32) uint16 {
	b := math.Float32bits(f)
	sign := uint16(b>>16) & 0x8000
	exp := int(b>>23&0xFF) - 127 + 15
	frac := b & 0x7FFFFF
	switch {
	case b&0x7FFFFFFF > 0x7F800000:
		return sign | 0x7E00
	case exp >= 0x1F:
		return sign | 0x7C00
	case exp <= 0:
		if exp < -10 {
			return sign
		}
		frac |= 0x800000
		shift := uint(14 - exp)
		half := frac >> shift
		rem := frac & (1<<shift - 1)
		mid := uint32(1) << (shift - 1)
		if rem > mid || rem == mid && half&1 == 1 {
			half++
		}
		return sign | uint16(half) //nolint:gosec // half is below 0x400 plus a carry into the exponent (IEEE 754-2019 section 3.4)
	}
	half := uint32(exp)<<10 | frac>>13
	rem := frac & 0x1FFF
	if rem > 0x1000 || rem == 0x1000 && half&1 == 1 {
		half++
	}
	return sign | uint16(half) //nolint:gosec // exp < 0x1F, so half fits 15 bits but for a carry to infinity (IEEE 754-2019 section 3.4)
}

func parseFloat16Text(s string) (uint16, error) {
	f, err := parseFloatText(s, 32)
	if err != nil {
		return 0, err
	}
	h := float32To16(float32(f))
	if formatFloat(float64(float16To32(h)), 32) != formatFloat(float64(float32(f)), 32) && !math.IsNaN(f) {
		return 0, errText
	}
	return h, nil
}

func scalarText(f *gen.Field, s string) (string, error) {
	switch f.Type {
	case TypeNull:
		return "", errText
	case TypeBoolean:
		_, err := parseBool(s)
		return s, err
	case TypeInt8, TypeInt16, TypeInt32, TypeInt64:
		v, err := parseIntText(s, intBits(f.Type))
		return strconv.FormatInt(v, 10), err
	case TypeUint8, TypeUint16, TypeUint32, TypeUint64:
		v, err := parseUintText(s, intBits(f.Type))
		return strconv.FormatUint(v, 10), err
	case TypeFloat16:
		h, err := parseFloat16Text(s)
		return formatFloat(float64(float16To32(h)), 32), err
	case TypeFloat32, TypeFloat64:
		v, err := parseFloatText(s, intBits(f.Type))
		return formatFloat(v, intBits(f.Type)), err
	case TypeDecimal:
		u, err := parseDecimalText(f, s)
		if err != nil {
			return "", err
		}
		return formatDecimal(u, f.Scale.Or(0)), nil
	case TypeString:
		return s, nil
	case TypeBinary:
		_, err := parseBinaryText(s)
		return s, err
	case TypeFixedBinary:
		_, err := parseFixedText(f, s)
		return s, err
	case TypeDate:
		d, err := parseDateText(s)
		return formatDate(int64(d)), err
	case TypeTime:
		t, err := parseTimeText(f, s)
		return formatTime(t, fieldUnit(f)), err
	case TypeTimestamp:
		v, err := parseTimestampText(f, s)
		return formatTimestamp(v, fieldUnit(f), f.Timezone.Set), err
	case TypeDuration:
		v, err := parseIntText(s, 64)
		return strconv.FormatInt(v, 10), err
	case TypeInterval:
		m, d, t, ok := parseInterval(s, fieldUnit(f))
		if !ok {
			return "", errText
		}
		return formatInterval(m, d, t, fieldUnit(f)), nil
	case TypeUUID:
		_, err := parseUUIDText(s)
		return s, err
	case TypeEnum:
		_, err := parseEnumText(f, s)
		return s, err
	}
	return "", errText
}

// The canonical texts of contract/openapi.yaml (info.description) for the adapters of other implementations in
// bench/adapt, so that every candidate's cells are written the same way.

func FormatFloat(f float64, bits int) string { return formatFloat(f, bits) }

func FormatDecimal(u *big.Int, scale int) string { return formatDecimal(u, scale) }

func FormatTimestamp(v int64, unit string, zoned bool) string { return formatTimestamp(v, unit, zoned) }

func FormatDate(days int64) string { return formatDate(days) }

func ParseDecimal(f *gen.Field, s string) (*big.Int, error) { return parseDecimalText(f, s) }

func ParseTimestamp(f *gen.Field, s string) (int64, error) { return parseTimestampText(f, s) }

func ParseDate(s string) (int32, error) { return parseDateText(s) }

func ValueOf(f *gen.Field, c gen.NilString) (any, error) {
	v, err := valueOf(f, c)
	if s, ok := v.(structVal); ok {
		return []any(s), err
	}
	return v, err
}

func CellOf(f *gen.Field, v any) gen.NilString { return cellOf(f, toStruct(f, v)) }

func toStruct(f *gen.Field, v any) any {
	switch f.Type {
	case TypeStruct:
		fs, ok := v.([]any)
		if !ok {
			return v
		}
		out := make(structVal, len(fs))
		for i := range fs {
			out[i] = toStruct(&f.Fields[i], fs[i])
		}
		return out
	case TypeList:
		items, ok := v.([]any)
		if !ok {
			return v
		}
		out := make([]any, len(items))
		for i := range items {
			out[i] = toStruct(f.Item, items[i])
		}
		return out
	}
	return v
}
