package ops

import (
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	// Zones from Go's embedded copy of the IANA database when the system has none (deployments in containers).
	_ "time/tzdata"
)

// The canonical texts of cells (contract/openapi.yaml, info.description): formatting from the values the formats
// store, and reading them back for writing.

// unitDigits are the fraction digits of a time unit.
func unitDigits(unit string) int {
	switch unit {
	case "ms":
		return 3
	case "us":
		return 6
	case "ns":
		return 9
	}
	return 0
}

// unitPerSecond is how many of a unit make a second.
func unitPerSecond(unit string) int64 {
	switch unit {
	case "ms":
		return 1e3
	case "us":
		return 1e6
	case "ns":
		return 1e9
	}
	return 1
}

// civil gives the proleptic Gregorian date of a day count from 1970-01-01 (Howard Hinnant's civil_from_days,
// https://howardhinnant.github.io/date_algorithms.html#civil_from_days).
func civil(days int64) (y int64, m, d int) {
	z := days + 719468
	era := z / 146097
	if z < 0 && z%146097 != 0 {
		era--
	}
	doe := z - era*146097
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	y = yoe + era*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d = int(doy - (153*mp+2)/5 + 1)
	m = int(mp + 3)
	if m > 12 {
		m -= 12
	}
	if m <= 2 {
		y++
	}
	return y, m, d
}

// daysFrom is the inverse of civil (days_from_civil of the same page).
func daysFrom(y int64, m, d int) int64 {
	if m <= 2 {
		y--
	}
	era := y / 400
	if y < 0 && y%400 != 0 {
		era--
	}
	yoe := y - era*400
	mm := int64(m)
	if mm > 2 {
		mm -= 3
	} else {
		mm += 9
	}
	doy := (153*mm+2)/5 + int64(d) - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468
}

func pad(b []byte, v int64, width int) []byte {
	s := strconv.FormatInt(v, 10)
	for i := len(s); i < width; i++ {
		b = append(b, '0')
	}
	return append(b, s...)
}

// appendDate writes YYYY-MM-DD; years past 9999 or before 0 get a sign and at least four digits (ISO 8601-1
// expanded representation, section 4.3.3).
func appendDate(b []byte, days int64) []byte {
	y, m, d := civil(days)
	switch {
	case y < 0:
		b = pad(append(b, '-'), -y, 4)
	case y > 9999:
		b = pad(append(b, '+'), y, 4)
	default:
		b = pad(b, y, 4)
	}
	b = pad(append(b, '-'), int64(m), 2)
	return pad(append(b, '-'), int64(d), 2)
}

// appendTime writes hh:mm:ss and the unit's fraction digits for a count of units since midnight.
func appendTime(b []byte, v int64, unit string) []byte {
	per := unitPerSecond(unit)
	sec, frac := v/per, v%per
	b = pad(b, sec/3600, 2)
	b = pad(append(b, ':'), sec/60%60, 2)
	b = pad(append(b, ':'), sec%60, 2)
	if n := unitDigits(unit); n > 0 {
		b = pad(append(b, '.'), frac, n)
	}
	return b
}

func floorDiv(a, b int64) (int64, int64) {
	q, r := a/b, a%b
	if r < 0 {
		q--
		r += b
	}
	return q, r
}

// formatTimestamp writes a count of units since the epoch: the UTC instant with Z when zoned, else the local date
// and time.
func formatTimestamp(v int64, unit string, zoned bool) string {
	per := unitPerSecond(unit)
	sec, frac := floorDiv(v, per)
	days, s := floorDiv(sec, 86400)
	b := make([]byte, 0, 32)
	b = appendDate(b, days)
	b = append(b, 'T')
	b = appendTime(b, s*per+frac, unit)
	if zoned {
		b = append(b, 'Z')
	}
	return string(b)
}

func formatDate(days int64) string { return string(appendDate(nil, days)) }

func formatTime(v int64, unit string) string { return string(appendTime(nil, v, unit)) }

// formatFloat writes f as ECMAScript's Number::toString does (ECMA-262 section 6.1.6.1.20) from the shortest digits
// that read back to the same float of bits (strconv): plain notation for exponents from -7 to 20, else d.ddde±x;
// -0, NaN, Infinity and -Infinity as such.
func formatFloat(f float64, bits int) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		if math.Signbit(f) {
			return "-0"
		}
		return "0"
	}
	e := strconv.FormatFloat(f, 'e', -1, bits)
	sign := ""
	if e[0] == '-' {
		sign, e = "-", e[1:]
	}
	mant, exp, _ := strings.Cut(e, "e")
	digits := strings.Replace(mant, ".", "", 1)
	x, _ := strconv.Atoi(exp)
	k, n := len(digits), x+1
	switch {
	case k <= n && n <= 21:
		return sign + digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		return sign + digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		return sign + "0." + strings.Repeat("0", -n) + digits
	}
	out := sign + digits[:1]
	if k > 1 {
		out += "." + digits[1:]
	}
	if n-1 >= 0 {
		return out + "e+" + strconv.Itoa(n-1)
	}
	return out + "e-" + strconv.Itoa(1-n)
}

// formatDecimal writes an unscaled integer with scale fraction digits; a negative scale multiplies.
func formatDecimal(unscaled *big.Int, scale int) string {
	s := unscaled.String()
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	if scale < 0 {
		if s != "0" {
			s += strings.Repeat("0", -scale)
		}
	} else if scale > 0 {
		if len(s) <= scale {
			s = strings.Repeat("0", scale-len(s)+1) + s
		}
		s = s[:len(s)-scale] + "." + s[len(s)-scale:]
	}
	if neg {
		return "-" + s
	}
	return s
}

// formatInterval writes months, days and a time in a unit as an ISO 8601 duration PnMnDTn.nS.
func formatInterval(months, days int64, t int64, unit string) string {
	b := []byte{'P'}
	b = strconv.AppendInt(b, months, 10)
	b = append(b, 'M')
	b = strconv.AppendInt(b, days, 10)
	b = append(b, 'D', 'T')
	per := unitPerSecond(unit)
	if t < 0 {
		b = append(b, '-')
		t = -t
	}
	b = strconv.AppendInt(b, t/per, 10)
	if n := unitDigits(unit); n > 0 {
		b = pad(append(b, '.'), t%per, n)
	}
	return string(append(b, 'S'))
}

// parseInterval reads formatInterval's text: months, days and the time in the unit.
func parseInterval(s, unit string) (months, days, t int64, ok bool) {
	rest, ok := strings.CutPrefix(s, "P")
	if !ok {
		return 0, 0, 0, false
	}
	ms, rest, ok1 := strings.Cut(rest, "M")
	ds, rest, ok2 := strings.Cut(rest, "DT")
	ts, rest, ok3 := strings.Cut(rest, "S")
	if !ok1 || !ok2 || !ok3 || rest != "" {
		return 0, 0, 0, false
	}
	var err1, err2 error
	months, err1 = strconv.ParseInt(ms, 10, 64)
	days, err2 = strconv.ParseInt(ds, 10, 64)
	if err1 != nil || err2 != nil {
		return 0, 0, 0, false
	}
	neg := strings.HasPrefix(ts, "-")
	ts = strings.TrimPrefix(ts, "-")
	whole, frac, _ := strings.Cut(ts, ".")
	sec, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || len(frac) > unitDigits(unit) {
		return 0, 0, 0, false
	}
	f, ok := fraction(frac, unitDigits(unit))
	if !ok {
		return 0, 0, 0, false
	}
	t = sec*unitPerSecond(unit) + f
	if neg {
		t = -t
	}
	return months, days, t, true
}

// fraction reads fraction digits as a count of units with digits places.
func fraction(frac string, digits int) (int64, bool) {
	if len(frac) > digits {
		return 0, false
	}
	var v int64
	for i := range digits {
		v *= 10
		if i < len(frac) {
			c := frac[i]
			if c < '0' || c > '9' {
				return 0, false
			}
			v += int64(c - '0')
		}
	}
	return v, true
}

func digitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseDate reads YYYY-MM-DD (with the expanded years appendDate writes) as days since the epoch.
func parseDate(s string) (int64, bool) {
	sign := int64(1)
	if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
		if s[0] == '-' {
			sign = -1
		}
		s = s[1:]
	}
	parts := strings.Split(s, "-")
	if len(parts) != 3 || len(parts[0]) < 4 || len(parts[1]) != 2 || len(parts[2]) != 2 ||
		!digitsOnly(parts[0]) || !digitsOnly(parts[1]) || !digitsOnly(parts[2]) {
		return 0, false
	}
	y, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || y > 1_000_000 {
		return 0, false
	}
	y *= sign
	m, _ := strconv.Atoi(parts[1])
	d, _ := strconv.Atoi(parts[2])
	if m < 1 || m > 12 || d < 1 || d > daysIn(y, m) {
		return 0, false
	}
	return daysFrom(y, m, d), true
}

func daysIn(y int64, m int) int {
	switch m {
	case 2:
		if y%4 == 0 && (y%100 != 0 || y%400 == 0) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}

// parseTime reads hh:mm[:ss[.f]] (ISO 8601-1 section 5.3) as units since midnight; a fraction finer than the unit
// is not read.
func parseTime(s, unit string) (int64, bool) {
	whole, frac, hasFrac := strings.Cut(s, ".")
	parts := strings.Split(whole, ":")
	if len(parts) < 2 || len(parts) > 3 || hasFrac && len(parts) != 3 {
		return 0, false
	}
	var hms [3]int64
	for i, p := range parts {
		if len(p) != 2 || !digitsOnly(p) {
			return 0, false
		}
		hms[i] = int64(p[0]-'0')*10 + int64(p[1]-'0')
	}
	if hms[0] > 23 || hms[1] > 59 || hms[2] > 59 {
		return 0, false
	}
	f, ok := fraction(frac, unitDigits(unit))
	if !ok || hasFrac && frac == "" {
		return 0, false
	}
	return (hms[0]*3600+hms[1]*60+hms[2])*unitPerSecond(unit) + f, true
}

// parseTimestamp reads a date, T or a space, a time and an optional Z or offset (ISO 8601-1 section 5.4, RFC 3339
// section 5.6): units since the epoch of the local date and time, and the offset in seconds when one is written.
func parseTimestamp(s, unit string) (v int64, offset int64, hasOffset, ok bool) {
	i := strings.IndexAny(s, "T ")
	if i < 0 {
		return 0, 0, false, false
	}
	days, ok := parseDate(s[:i])
	if !ok {
		return 0, 0, false, false
	}
	t := s[i+1:]
	switch {
	case strings.HasSuffix(t, "Z") || strings.HasSuffix(t, "z"):
		t, hasOffset = t[:len(t)-1], true
	default:
		if j := strings.LastIndexAny(t, "+-"); j > 0 {
			o := t[j+1:]
			oh, om := "", "00"
			switch {
			case len(o) == 5 && o[2] == ':':
				oh, om = o[:2], o[3:]
			case len(o) == 4:
				oh, om = o[:2], o[2:]
			case len(o) == 2:
				oh = o
			default:
				return 0, 0, false, false
			}
			if !digitsOnly(oh) || !digitsOnly(om) {
				return 0, 0, false, false
			}
			h, _ := strconv.Atoi(oh)
			m, _ := strconv.Atoi(om)
			if h > 23 || m > 59 {
				return 0, 0, false, false
			}
			offset = int64(h*3600 + m*60)
			if t[j] == '-' {
				offset = -offset
			}
			t, hasOffset = t[:j], true
		}
	}
	tod, ok := parseTime(t, unit)
	if !ok {
		return 0, 0, false, false
	}
	per := unitPerSecond(unit)
	if days > math.MaxInt64/86400/per || days < math.MinInt64/86400/per {
		return 0, 0, false, false
	}
	return days*86400*per + tod, offset, hasOffset, true
}

// zoneOffset is the offset in seconds of a zone (an IANA name, UTC, or +hh:mm) at a local time given as seconds
// since the epoch read as UTC; a local time skipped by a change of offset takes the offset before it.
func zoneOffset(zone string, local int64) (int64, bool) {
	if zone == "UTC" || zone == "Z" || zone == "Etc/UTC" {
		return 0, true
	}
	if len(zone) == 6 && (zone[0] == '+' || zone[0] == '-') && zone[3] == ':' && digitsOnly(zone[1:3]) && digitsOnly(zone[4:]) {
		h, _ := strconv.Atoi(zone[1:3])
		m, _ := strconv.Atoi(zone[4:])
		o := int64(h*3600 + m*60)
		if zone[0] == '-' {
			o = -o
		}
		return o, true
	}
	loc, err := loadZone(zone)
	if err != nil {
		return 0, false
	}
	at := func(instant int64) int64 {
		_, off := time.Unix(instant, 0).In(loc).Zone()
		return int64(off)
	}
	// The offsets a day before and after: a change of offset in between makes a local time skipped (a gap) or
	// repeated (an overlap). Either way the offset in effect before the change is taken, as RFC 9557 section 3's
	// "compatible" disambiguation does for repeated times; for skipped ones it is the offset before as well.
	before, after := at(local-86400), at(local+86400)
	if local-before >= local-after && at(local-before) == before {
		return before, true
	}
	for _, o := range []int64{before, after} {
		if at(local-o) == o {
			return o, true
		}
	}
	return before, true
}

// loadZone reads an IANA zone from the system's database or Go's embedded copy.
func loadZone(name string) (*time.Location, error) {
	return time.LoadLocation(name)
}

// validZone says a field's timezone is one zoneOffset reads.
func validZone(zone string) bool {
	_, ok := zoneOffset(zone, 0)
	return ok
}

// parseDecimal reads a decimal text (sign, digits, an optional point and digits, or an exponent) as its unscaled
// integer at scale: false when it has more fraction digits than the scale, other than zeros, or more digits than the
// precision.
func parseDecimal(s string, precision, scale int) (*big.Int, bool) {
	if !numberText(s) {
		return nil, false
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, false
	}
	m := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(abs(scale))), nil)
	if scale >= 0 {
		r.Mul(r, new(big.Rat).SetInt(m))
	} else {
		r.Quo(r, new(big.Rat).SetInt(m))
	}
	if !r.IsInt() {
		return nil, false
	}
	u := new(big.Int).Set(r.Num())
	if precision > 0 && len(new(big.Int).Abs(u).String()) > precision && u.Sign() != 0 {
		return nil, false
	}
	return u, true
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// numberText says s is a decimal number: an optional sign, digits with an optional point (digits on at least one
// side) and an optional exponent, as JSON numbers are written but for the sign + and leading zeros (RFC 8259
// section 6).
func numberText(s string) bool {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digits := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
		digits++
	}
	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
			digits++
		}
	}
	if digits == 0 {
		return false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		e := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == e || i-e > 4 {
			return false
		}
	}
	return i == len(s)
}
