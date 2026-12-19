package ops

import (
	"bytes"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ZhijieGears/gearkit/go/charset"
	"golang.org/x/text/transform"
)

type script uint8

const (
	scriptLatin script = iota
	scriptCyrillic
	scriptGreek
	scriptHebrew
	scriptArabic
	scriptThai
	scriptHans
	scriptHant
	scriptJapanese
	scriptKorean
)

// legacy is a legacy charset detection tries, the letters its languages use most (each scores a bonus), in the
// order ties are broken: the charsets the WHATWG Encoding Standard's labels (https://encoding.spec.whatwg.org/)
// and chardetng 1.0 (https://github.com/hsivonen/chardetng) consider for legacy content of each script.
type legacy struct {
	enc     charset.Encoding
	script  script
	typical string
}

const (
	western  = "éèàçüöäñóáíúâêôîûëïåøæßãõœÉÈÀÇÜÖÄÑÓÁÍÚÂÊÔÎÛÅØÆ"
	central  = "ąęłśżźćńóčřěšžůýáéíőűťďňľĺŕăâîșțşţĄĘŁŚŻŹĆŃČŘĚŠŽŮÝÁÉÍŐŰŤĎŇĽ"
	baltic   = "ąčęėįšųūžāēģīķļņōŗõäöüĄČĘĖĮŠŲŪŽĀĒĢĪĶĻŅŌŖÕÄÖÜ"
	turkish  = "çğıöşüâîİÇĞÖŞÜ"
	cyrillic = "оеаинтсрвлкмдпуяыьгзбчйхжшюцщэфъёієїґОЕАИНТСРВЛКМДПУЯЫЬГЗБЧЙХЖШЮЦЩЭФЪЁІЄЇҐђјљњћџЂЈЉЊЋЏ"
	greek    = "αεοιντσρπκμλυηωάέίόύήώςγδθξφχψζβΑΕΟΙΝΤΣΡΠΚΜΛΥΗΩΆΈΊΌΎΉΏ"
	viet     = "ăâđêôơưĂÂĐÊÔƠƯ"
)

var legacies = [...]legacy{
	{charset.Windows1252, scriptLatin, western},
	{charset.GBK, scriptHans, ""},
	{charset.ShiftJIS, scriptJapanese, ""},
	{charset.Big5, scriptHant, ""},
	{charset.EUCKR, scriptKorean, ""},
	{charset.Windows1251, scriptCyrillic, cyrillic},
	{charset.Windows1250, scriptLatin, central},
	{charset.EUCJP, scriptJapanese, ""},
	{charset.KOI8U, scriptCyrillic, cyrillic},
	{charset.IBM866, scriptCyrillic, cyrillic},
	{charset.ISO8859_5, scriptCyrillic, cyrillic},
	{charset.XMacCyrillic, scriptCyrillic, cyrillic},
	{charset.ISO8859_2, scriptLatin, central},
	{charset.Windows1254, scriptLatin, turkish},
	{charset.Windows1257, scriptLatin, baltic},
	{charset.ISO8859_13, scriptLatin, baltic},
	{charset.ISO8859_4, scriptLatin, baltic},
	{charset.Windows1253, scriptGreek, greek},
	{charset.ISO8859_7, scriptGreek, greek},
	{charset.Windows1255, scriptHebrew, ""},
	{charset.ISO8859_8, scriptHebrew, ""},
	{charset.Windows1256, scriptArabic, ""},
	{charset.ISO8859_6, scriptArabic, ""},
	{charset.Windows874, scriptThai, ""},
	{charset.Windows1258, scriptLatin, viet},
	{charset.Macintosh, scriptLatin, western},
}

const scoreBytes = 64 << 10

// detectCharset finds the charset of bytes without a byte order mark (contract/openapi.yaml, detectCsv).
func detectCharset(s []byte, complete bool) fileCharset {
	if e, ok := wideUnicode(s); ok {
		return fileCharset{enc: e, source: "detected", confidence: 1}
	}
	if asciiOnly(s) {
		if bytes.Contains(s, []byte("\x1b$B")) || bytes.Contains(s, []byte("\x1b$@")) {
			return fileCharset{enc: charset.ISO2022JP, source: "detected", confidence: 1}
		}
		return fileCharset{enc: charset.UTF8, source: "default"}
	}
	t := s
	if !complete {
		t = trimPartialUTF8(s)
	}
	if utf8.Valid(t) {
		return fileCharset{enc: charset.UTF8, source: "detected", confidence: 1}
	}
	type scored struct {
		enc   charset.Encoding
		score float64
	}
	var best, second scored
	best.score, second.score = math.Inf(-1), math.Inf(-1)
	var alternatives []scored
	// The legacy charsets are scored on the first scoreBytes of the sample: enough text to tell them apart, while
	// the 26 decodings of a whole 1 MiB sample would cost tens of milliseconds.
	if len(s) > scoreBytes {
		s, complete = s[:scoreBytes], false
	}
	buf := make([]byte, 0, 3*len(s)+16)
	for _, c := range legacies {
		sc := scoreDecoding(s, c, complete, &buf)
		alternatives = append(alternatives, scored{c.enc, sc})
		if sc > best.score {
			best, second = scored{c.enc, sc}, best
		} else if sc > second.score {
			second = scored{c.enc, sc}
		}
	}
	out := fileCharset{enc: best.enc, source: "detected"}
	if best.enc == charset.GBK && hasFourByteGB(s) {
		out.enc = charset.GB18030
	}
	switch {
	case math.IsInf(second.score, -1) || best.score <= 0 && second.score < best.score:
		out.confidence = 1
	case best.score > 0:
		out.confidence = math.Min(1, (best.score-second.score)/best.score)
	}
	for range 3 {
		k, top := -1, math.Inf(-1)
		for i, a := range alternatives {
			if a.enc != best.enc && a.score > top && !containsName(out.alternatives, a.enc.Name()) {
				k, top = i, a.score
			}
		}
		if k < 0 {
			break
		}
		out.alternatives = append(out.alternatives, alternatives[k].enc.Name())
		alternatives[k].score = math.Inf(-1)
	}
	return out
}

func containsName(list []string, n string) bool {
	for _, s := range list {
		if s == n {
			return true
		}
	}
	return false
}

func trimPartialUTF8(b []byte) []byte {
	for i := 1; i <= 3 && i <= len(b); i++ {
		if c := b[len(b)-i]; c >= 0xC0 {
			if !utf8.FullRune(b[len(b)-i:]) {
				return b[:len(b)-i]
			}
			return b
		} else if c < 0x80 {
			return b
		}
	}
	return b
}

// wideUnicode recognises UTF-16 and UTF-32 without a byte order mark by the zero bytes of their ASCII characters
// (RFC 2781 section 4.3 leaves BOM-less UTF-16 to heuristics): zeros on one side of the code units, none on the other.
func wideUnicode(s []byte) (charset.Encoding, bool) {
	n := min(len(s), 4096) &^ 3
	if n < 8 {
		return 0, false
	}
	var zeros [4]int
	for i := range n {
		if s[i] == 0 {
			zeros[i&3]++
		}
	}
	q := n / 4
	switch {
	case zeros[1]+zeros[2]+zeros[3] > 3*q*9/10 && zeros[0] < q/10:
		return charset.UTF32LE, true
	case zeros[0]+zeros[1]+zeros[2] > 3*q*9/10 && zeros[3] < q/10:
		return charset.UTF32BE, true
	case zeros[1]+zeros[3] > 2*q*4/10 && zeros[0]+zeros[2] < 2*q/20:
		return charset.UTF16LE, true
	case zeros[0]+zeros[2] > 2*q*4/10 && zeros[1]+zeros[3] < 2*q/20:
		return charset.UTF16BE, true
	}
	return 0, false
}

// hasFourByteGB says the bytes hold a four-byte gb18030 sequence (GB 18030-2022 section 6), which GBK has not.
func hasFourByteGB(s []byte) bool {
	for i := 0; i+3 < len(s); i++ {
		c := s[i]
		if c < 0x80 {
			continue
		}
		if c >= 0x81 && c <= 0xFE && s[i+1] >= 0x30 && s[i+1] <= 0x39 && s[i+2] >= 0x81 && s[i+2] <= 0xFE &&
			s[i+3] >= 0x30 && s[i+3] <= 0x39 {
			return true
		}
		i++
	}
	return false
}

const neutral = "€«»‘’‚“”„–—…•°·\u00a0§¿¡ºª×÷‹›†‡™"

func scoreDecoding(s []byte, c legacy, complete bool, buf *[]byte) float64 {
	high := 0
	for _, b := range s {
		if b >= 0x80 {
			high++
		}
	}
	if high == 0 {
		return 0
	}
	sc := scorer{c: c}
	if multiByte(c.enc) == 0 {
		var table [128]rune
		var high128 [128]byte
		for i := range high128 {
			high128[i] = byte(0x80 + i)
		}
		out := (*buf)[:0]
		out, _, err := transform.Append(c.enc.NewDecoder(), out, high128[:])
		if err != nil {
			return math.Inf(-1)
		}
		*buf = out
		k := 0
		for _, r := range string(out) {
			if k < 128 {
				table[k] = r
			}
			k++
		}
		var infos [128]runeInfo
		var known [128]bool
		for _, b := range s {
			if b < 0x80 {
				sc.ascii(rune(b))
				continue
			}
			i := b - 0x80
			if !known[i] {
				infos[i], known[i] = classify(table[i], c), true
			}
			sc.other(infos[i])
		}
		return sc.finish(high)
	}
	out := (*buf)[:0]
	out, _, err := transform.Append(c.enc.NewDecoder(), out, s)
	if err != nil {
		return math.Inf(-1)
	}
	*buf = out
	if !complete && len(out) >= 3 && string(out[len(out)-3:]) == "\uFFFD" {
		out = out[:len(out)-3]
	}
	for i := 0; i < len(out); {
		r, n := rune(out[i]), 1
		if r >= utf8.RuneSelf {
			r, n = utf8.DecodeRune(out[i:])
		}
		i += n
		if r < 0x80 {
			sc.ascii(r)
			continue
		}
		sc.other(classify(r, c))
	}
	return sc.finish(high)
}

type runeInfo struct {
	score                       float64
	cjk, letter, upper, foreign bool
	cyrillic, vowel             bool
}

func classify(r rune, c legacy) runeInfo {
	cjk := isCJK(r)
	in := runeInfo{score: scoreRune(r, c), cjk: cjk, letter: !cjk && unicode.IsLetter(r)}
	if in.letter {
		in.upper = unicode.IsUpper(r)
		in.foreign = !unicode.Is(unicode.Latin, r)
		in.cyrillic = unicode.Is(unicode.Cyrillic, r)
		in.vowel = in.cyrillic && strings.ContainsRune("аеёиоуыэюяіїєАЕЁИОУЫЭЮЯІЇЄ", r)
	}
	return in
}

// scorer adds up the scores of one decoding and the word and run patterns of ./README.md section 字符集's detection.
type scorer struct {
	c                                                 legacy
	score                                             float64
	prevLetter                                        bool
	wordASCII, wordOther, wordInnerUpper, wordForeign int
	vowels, letters                                   int
	cjkRun, cjkRuns, spacedCJK                        int
}

func (s *scorer) endWord() {
	if s.wordOther >= 2 && s.wordOther > 2*s.wordASCII && s.c.script == scriptLatin {
		s.score -= 1.5 * float64(s.wordOther)
	}
	if s.wordASCII > 0 && s.wordForeign > 0 {
		s.score -= 3 * float64(s.wordForeign)
	}
	s.score -= 2 * float64(s.wordInnerUpper)
	s.wordASCII, s.wordOther, s.wordInnerUpper, s.wordForeign = 0, 0, 0, 0
}

func (s *scorer) ascii(r rune) {
	letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
	if letter {
		s.wordASCII++
	} else {
		s.endWord()
	}
	if r == ' ' && s.cjkRun > 0 {
		s.spacedCJK++
	}
	if s.cjkRun > 0 && r != ' ' {
		s.cjkRuns++
		s.cjkRun = 0
	}
	s.prevLetter = letter
}

func (s *scorer) other(in runeInfo) {
	s.score += in.score
	if in.cjk {
		s.cjkRun++
	} else if s.cjkRun > 0 {
		s.cjkRuns++
		s.cjkRun = 0
	}
	if in.letter {
		if in.upper && s.prevLetter {
			s.wordInnerUpper++
		}
		s.wordOther++
		if in.foreign {
			s.wordForeign++
		}
		if in.cyrillic {
			s.letters++
			if in.vowel {
				s.vowels++
			}
		}
	} else {
		s.endWord()
	}
	s.prevLetter = in.letter
}

func (s *scorer) finish(high int) float64 {
	s.endWord()
	// About two letters in five of Russian, Ukrainian and Bulgarian text are vowels (Wikipedia, "Russian
	// alphabet", letter frequencies); a decoding in another Cyrillic charset mixes them at random, with far fewer.
	if s.c.script == scriptCyrillic && s.letters >= 8 && float64(s.vowels) < 0.25*float64(s.letters) {
		s.score -= 1.5 * float64(s.letters)
	}
	if s.cjkRun > 0 {
		s.cjkRuns++
	}
	// Chinese and Japanese are written without spaces between words, Korean with them (Wikipedia, "Word
	// divider"): many CJK runs parted by spaces speak against the first two, long unspaced runs against Korean.
	if s.cjkRuns > 4 {
		ratio := float64(s.spacedCJK) / float64(s.cjkRuns)
		switch s.c.script { //nolint:exhaustive // only the CJK scripts have runs
		case scriptHans, scriptHant, scriptJapanese:
			if ratio > 0.3 {
				s.score -= ratio * float64(high) / 2
			}
		case scriptKorean:
			if ratio < 0.1 {
				s.score -= float64(high) / 4
			}
		}
	}
	return s.score / float64(high)
}

func isCJK(r rune) bool {
	if r >= 0x4E00 && r <= 0x9FFF || r >= 0xAC00 && r <= 0xD7A3 || r >= 0x3041 && r <= 0x3096 || r >= 0x30A1 && r <= 0x30FA {
		// The common blocks (CJK Unified Ideographs, Hangul Syllables, Hiragana, Katakana; Unicode 16.0 chapter
		// 18) before the full tables.
		return true
	}
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hangul, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r)
}

// hanTiers gives a Han character's tiers from internal/genhan/unihan.txt: simplified, traditional, Jōyō.
func hanTiers(r rune) (int, int, bool) {
	lo, hi := 0, len(hanTable)/4-1
	for lo <= hi {
		mid := (lo + hi) / 2
		i := mid * 4
		cp := rune(hanTable[i])<<16 | rune(hanTable[i+1])<<8 | rune(hanTable[i+2])
		switch {
		case cp == r:
			p := hanTable[i+3]
			return int(p & 3), int(p >> 2 & 3), p&16 != 0
		case cp < r:
			lo = mid + 1
		default:
			hi = mid - 1
		}
	}
	return 0, 0, false
}

func scoreRune(r rune, c legacy) float64 {
	switch {
	case r == utf8.RuneError:
		return -10
	case r < 0xA0:
		return -5
	case r < 0x2200 && strings.ContainsRune(neutral, r):
		return 0
	case r >= 0x4E00 && r <= 0x9FFF || r >= 0x2E80 && unicode.Is(unicode.Han, r):
		hans, hant, joyo := hanTiers(r)
		switch c.script { //nolint:exhaustive // the alphabets score kana below
		case scriptHans:
			return hanScore(hans)
		case scriptHant:
			return hanScore(hant)
		case scriptJapanese:
			if joyo {
				return 3
			}
			return -1
		case scriptKorean:
			return -1
		}
		return -3
	case r >= 0xFF61 && r <= 0xFF9F:
		// Half-width katakana (JIS X 0201): legacy Japanese systems write them, but every byte 0xA1 to 0xDF is one
		// in Shift_JIS, so they count little.
		if c.script == scriptJapanese {
			return 0.5
		}
		return -1
	case unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
		switch c.script { //nolint:exhaustive // CJK punctuation counts against the alphabets below
		case scriptJapanese:
			return 4
		case scriptHans, scriptHant, scriptKorean:
			return -1
		}
		return -3
	case unicode.Is(unicode.Hangul, r):
		if c.script == scriptKorean {
			return 3
		}
		return -3
	case r >= 0x3000 && r <= 0x303F || r >= 0xFF00 && r <= 0xFFEF:
		if c.script >= scriptHans {
			return 0.5
		}
		return -2
	case unicode.IsLetter(r) || unicode.Is(unicode.Mn, r):
		if !inScript(r, c.script) {
			return -2
		}
		if strings.ContainsRune(c.typical, r) || c.script == scriptHebrew || c.script == scriptArabic || c.script == scriptThai {
			return 1.5
		}
		return 1
	}
	return -1
}

// hanScore scores a Han character by its tier (internal/genhan/unihan.txt): a decoding that is not the text's charset gives the
// most frequent characters rarely and characters outside the lists often.
func hanScore(tier int) float64 {
	switch tier {
	case 3:
		return 6
	case 2:
		return 4
	case 1:
		return 2
	}
	return -1
}

func inScript(r rune, s script) bool {
	switch s { //nolint:exhaustive // the CJK scripts have no alphabet letters
	case scriptLatin:
		return unicode.Is(unicode.Latin, r) || unicode.Is(unicode.Mn, r)
	case scriptCyrillic:
		return unicode.Is(unicode.Cyrillic, r)
	case scriptGreek:
		return unicode.Is(unicode.Greek, r)
	case scriptHebrew:
		return unicode.Is(unicode.Hebrew, r)
	case scriptArabic:
		return unicode.Is(unicode.Arabic, r)
	case scriptThai:
		return unicode.Is(unicode.Thai, r)
	}
	return false
}
