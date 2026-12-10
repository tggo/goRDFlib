package sparql

import (
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"strings"

	rdflibgo "github.com/tggo/goRDFlib"
)

// numKind is the position of a numeric type in the SPARQL 1.1 §17.3 type
// promotion order: integer → decimal → float → double.
type numKind int

const (
	numInteger numKind = iota
	numDecimal
	numFloat
	numDouble
)

// integerRange is the value range of a type derived from xsd:integer; a nil
// bound is unbounded.
type integerRange struct{ min, max *big.Int }

func bigPow2(n uint) *big.Int { return new(big.Int).Lsh(big.NewInt(1), n) }

func signedRange(bits uint) integerRange {
	max := new(big.Int).Sub(bigPow2(bits-1), big.NewInt(1))
	return integerRange{min: new(big.Int).Neg(bigPow2(bits - 1)), max: max}
}

func unsignedRange(bits uint) integerRange {
	return integerRange{min: big.NewInt(0), max: new(big.Int).Sub(bigPow2(bits), big.NewInt(1))}
}

// integerTypes lists xsd:integer and the types derived from it that SPARQL 1.1
// §17.1 names as numeric, with their XSD value ranges. A literal outside its
// type's range ("1200"^^xsd:byte) is ill-typed.
var integerTypes = map[rdflibgo.URIRef]integerRange{
	rdflibgo.XSDInteger:       {},
	xsd("nonPositiveInteger"): {max: big.NewInt(0)},
	xsd("negativeInteger"):    {max: big.NewInt(-1)},
	rdflibgo.XSDLong:          signedRange(64),
	rdflibgo.XSDInt:           signedRange(32),
	xsd("short"):              signedRange(16),
	xsd("byte"):               signedRange(8),
	xsd("nonNegativeInteger"): {min: big.NewInt(0)},
	xsd("unsignedLong"):       unsignedRange(64),
	xsd("unsignedInt"):        unsignedRange(32),
	xsd("unsignedShort"):      unsignedRange(16),
	xsd("unsignedByte"):       unsignedRange(8),
	xsd("positiveInteger"):    {min: big.NewInt(1)},
}

func xsd(local string) rdflibgo.URIRef {
	return rdflibgo.NewURIRefUnsafe(rdflibgo.XSDNamespace + local)
}

// numericKind returns the promotion kind of a numeric datatype, and false for
// a datatype that is not numeric. Every type derived from xsd:integer promotes
// to xsd:integer (§17.3, XPath 2.0 §B.1 type promotion).
func numericKind(dt rdflibgo.URIRef) (numKind, bool) {
	if _, ok := integerTypes[dt]; ok {
		return numInteger, true
	}
	switch dt {
	case rdflibgo.XSDDecimal:
		return numDecimal, true
	case rdflibgo.XSDFloat:
		return numFloat, true
	case rdflibgo.XSDDouble:
		return numDouble, true
	}
	return 0, false
}

func isNumericDatatype(dt rdflibgo.URIRef) bool {
	_, ok := numericKind(dt)
	return ok
}

// numeric is the value of a well-formed numeric literal.
type numeric struct {
	kind numKind
	f    float64  // the value, for every kind
	i    *big.Int // the exact value when kind == numInteger
	r    *big.Rat // the exact value of a computed decimal
	lex  string   // the lexical form of a decimal literal, parsed on demand
	// fexact is set when f represents the value exactly enough to compare: an
	// integer within ±2^53, or a decimal of at most 15 significant digits
	// (which float64 round-trips, so distinct values stay distinct and in
	// order). Comparisons of two such values skip big arithmetic, which made
	// a decimal FILTER three times slower.
	fexact bool
}

// exact returns the exact value of an integer or decimal. xsd:decimal is
// arbitrary precision (XSD 1.1 §3.3.3); float64 kept 16 significant digits,
// so 12345678901234567.5 + 1 came out as ...68.0.
func (n numeric) exact() *big.Rat {
	switch {
	case n.r != nil:
		return n.r
	case n.i != nil:
		return new(big.Rat).SetInt(n.i)
	case n.lex != "":
		if r, ok := new(big.Rat).SetString(decimalForRat(n.lex)); ok {
			return r
		}
	}
	r, _ := new(big.Rat).SetString(strconv.FormatFloat(n.f, 'f', -1, 64))
	return r
}

// compareNumbers orders two numeric values of kind integer or decimal
// exactly, and any other pair by float64 (SPARQL 1.1 §17.3 promotes them to
// float or double). NaN is the caller's to handle.
func compareNumbers(a, b numeric) int {
	switch {
	case a.kind == numInteger && b.kind == numInteger:
		return a.i.Cmp(b.i)
	case a.kind <= numDecimal && b.kind <= numDecimal && !(a.fexact && b.fexact):
		return a.exact().Cmp(b.exact())
	}
	return cmpFloat(a.f, b.f)
}

// maxDecimalBits bounds the numerator and denominator of a computed
// decimal. Exact arithmetic grows without limit — fourteen nested
// ?v * ?v took 20 s and a 148 KB result — so a larger result is an error,
// as an overflow is in implementations with fixed-size decimals. 4096 bits
// is about 1200 significant digits.
const maxDecimalBits = 4096

// maxIntegerBits bounds a computed xsd:integer (about 19,700 digits) unless an
// operand is already larger; the result is then an error, as for decimals.
const maxIntegerBits = 1 << 16

// minNormalFloat64 is the smallest positive normal float64, 2^-1022.
const minNormalFloat64 = 2.2250738585072014e-308

// significantDigits counts the digits of a decimal lexical form, ignoring
// sign, point and leading zeros (trailing fractional zeros count; that only
// makes the estimate conservative).
func significantDigits(lex string) int {
	n, leading := 0, true
	for i := 0; i < len(lex); i++ {
		c := lex[i]
		if c < '0' || c > '9' {
			continue
		}
		if leading && c == '0' {
			continue
		}
		leading = false
		n++
	}
	return n
}

// numericOf returns the value of a numeric literal. It returns false when t is
// not a literal with a numeric datatype, or when its lexical form is not in the
// lexical space of that datatype ("abc"^^xsd:integer). Such a literal is
// ill-typed: SPARQL 1.1 §17.3 has no operator mapping for it, so every caller
// must treat false as a type error rather than read the value as 0.
func numericOf(t rdflibgo.Term) (numeric, bool) {
	l, ok := t.(rdflibgo.Literal)
	if !ok {
		return numeric{}, false
	}
	kind, ok := numericKind(l.Datatype())
	if !ok {
		return numeric{}, false
	}
	lex := l.Lexical()
	switch kind {
	case numInteger:
		if !isIntegerLexical(lex) {
			return numeric{}, false
		}
		i, ok := new(big.Int).SetString(strings.TrimPrefix(lex, "+"), 10)
		if !ok {
			return numeric{}, false
		}
		r := integerTypes[l.Datatype()]
		if (r.min != nil && i.Cmp(r.min) < 0) || (r.max != nil && i.Cmp(r.max) > 0) {
			return numeric{}, false
		}
		f, _ := new(big.Float).SetInt(i).Float64()
		return numeric{kind: numInteger, f: f, i: i, fexact: i.BitLen() <= 53}, true
	case numDecimal:
		if !isDecimalLexical(lex) {
			return numeric{}, false
		}
		f, err := strconv.ParseFloat(lex, 64)
		if err != nil && !isRangeErr(err) {
			return numeric{}, false
		}
		// float64 round-trips 15 significant digits only within its normal
		// range: below it (0.000…01, 400 zeros) the value underflows to 0 or
		// a denormal, and two distinct decimals would compare equal.
		sig := significantDigits(lex)
		fexact := sig == 0 || (sig <= 15 && math.Abs(f) >= minNormalFloat64)
		return numeric{kind: numDecimal, f: f, lex: lex, fexact: fexact}, true
	default:
		f, ok := parseDoubleLexical(lex)
		if !ok {
			return numeric{}, false
		}
		return numeric{kind: kind, f: f}, true
	}
}

func isRangeErr(err error) bool {
	ne, ok := err.(*strconv.NumError)
	return ok && ne.Err == strconv.ErrRange
}

func isDigits(s string) bool {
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

func trimSign(s string) string {
	if s != "" && (s[0] == '+' || s[0] == '-') {
		return s[1:]
	}
	return s
}

// isIntegerLexical matches the xsd:integer lexical space: [\-+]?[0-9]+.
func isIntegerLexical(s string) bool {
	return isDigits(trimSign(s))
}

// isDecimalLexical matches the xsd:decimal lexical space:
// [\-+]?([0-9]+(\.[0-9]*)?|\.[0-9]+).
func isDecimalLexical(s string) bool {
	s = trimSign(s)
	intPart, frac, hasDot := strings.Cut(s, ".")
	if !hasDot {
		return isDigits(intPart)
	}
	if intPart == "" {
		return isDigits(frac)
	}
	return isDigits(intPart) && (frac == "" || isDigits(frac))
}

// parseDoubleLexical parses the xsd:float / xsd:double lexical space:
// a decimal mantissa with an optional exponent, or INF, +INF, -INF, NaN.
// strconv.ParseFloat alone is too lenient: it accepts "inf", "Infinity",
// hexadecimal mantissas and underscores.
func parseDoubleLexical(s string) (float64, bool) {
	switch s {
	case "INF", "+INF":
		return math.Inf(1), true
	case "-INF":
		return math.Inf(-1), true
	case "NaN":
		return math.NaN(), true
	}
	mantissa, exp, hasExp := strings.Cut(strings.Replace(s, "E", "e", 1), "e")
	if !isDecimalLexical(mantissa) || (hasExp && !isIntegerLexical(exp)) {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil && !isRangeErr(err) {
		return 0, false
	}
	return f, true
}

// numericLiteral builds the result of a numeric operation of the given kind.
// It returns nil (an error) for a decimal that is not finite, which XPath
// op:numeric-divide raises for division by zero.
func numericLiteral(n numeric) rdflibgo.Term {
	switch n.kind {
	case numInteger:
		return rdflibgo.NewLiteral(n.i.String(), rdflibgo.WithDatatype(rdflibgo.XSDInteger))
	case numDecimal:
		if n.r == nil && (math.IsNaN(n.f) || math.IsInf(n.f, 0)) {
			return nil
		}
		return rdflibgo.NewLiteral(formatRat(n.exact()), rdflibgo.WithDatatype(rdflibgo.XSDDecimal))
	case numFloat:
		return rdflibgo.NewLiteral(formatFloatLexical(float64(float32(n.f)), 32), rdflibgo.WithDatatype(rdflibgo.XSDFloat))
	default:
		return rdflibgo.NewLiteral(formatFloatLexical(n.f, 64), rdflibgo.WithDatatype(rdflibgo.XSDDouble))
	}
}

// formatFloatLexical writes an xsd:float / xsd:double lexical form. Go's own
// "+Inf" and "NaN" spellings are replaced by the XSD ones.
func formatFloatLexical(f float64, bits int) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "INF"
	case math.IsInf(f, -1):
		return "-INF"
	}
	return strconv.FormatFloat(f, 'g', -1, bits)
}

// numericArithmetic applies +, -, * or / after type promotion (§17.3): the
// result has the kind of the wider operand, integer / integer is a decimal,
// and division by zero is an error for integers and decimals but INF or NaN
// for floats and doubles (XPath op:numeric-divide).
func numericArithmetic(op string, a, b numeric) rdflibgo.Term {
	kind := max(a.kind, b.kind)
	if op == "/" && kind == numInteger {
		kind = numDecimal
	}
	if kind == numInteger {
		r := new(big.Int)
		switch op {
		case "+":
			r.Add(a.i, b.i)
		case "-":
			r.Sub(a.i, b.i)
		case "*":
			r.Mul(a.i, b.i)
		}
		// A chain of ?v*?v doubles the size at every step; bound what is
		// computed, as decimals are. Operands that are already larger (data)
		// keep working with a small multiplier.
		if r.BitLen() > max(maxIntegerBits, max(a.i.BitLen(), b.i.BitLen())+64) {
			return nil
		}
		return numericLiteral(numeric{kind: numInteger, i: r})
	}
	if kind == numDecimal && op != "/" {
		if s, ok := scaledArithmetic(op, a, b); ok {
			return rdflibgo.NewLiteral(s, rdflibgo.WithDatatype(rdflibgo.XSDDecimal))
		}
	}
	if kind == numDecimal {
		x, y := a.exact(), b.exact()
		r := new(big.Rat)
		switch op {
		case "+":
			r.Add(x, y)
		case "-":
			r.Sub(x, y)
		case "*":
			r.Mul(x, y)
		case "/":
			if y.Sign() == 0 {
				return nil
			}
			r.Quo(x, y)
			if r.Num().BitLen() > maxDecimalBits || r.Denom().BitLen() > maxDecimalBits {
				return nil
			}
			if finiteDigits(r.Denom()) < 0 {
				// No finite expansion: keep what formatRat would write, so
				// the denominator does not compound in a chain of divisions.
				r.SetString(r.FloatString(decimalDigits))
			}
		}
		if r.Num().BitLen() > maxDecimalBits || r.Denom().BitLen() > maxDecimalBits {
			return nil
		}
		return numericLiteral(numeric{kind: numDecimal, r: r})
	}
	var r float64
	switch op {
	case "+":
		r = a.f + b.f
	case "-":
		r = a.f - b.f
	case "*":
		r = a.f * b.f
	case "/":
		r = a.f / b.f
	}
	return numericLiteral(numeric{kind: kind, f: r})
}

// decimalDigits is how many fractional digits a decimal that has no finite
// expansion (1/3) is written with. XSD leaves it to the implementation (at
// least 18 digits of the value must be supported); Oxigraph writes 18.
const decimalDigits = 18

// decimalForRat adapts an xsd:decimal lexical form for big.Rat.SetString,
// which rejects a leading '+' and a trailing '.' ("1." is a valid decimal).
func decimalForRat(lex string) string {
	lex = strings.TrimPrefix(lex, "+")
	if strings.HasSuffix(lex, ".") {
		lex += "0"
	}
	return lex
}

// formatRat writes r in the canonical xsd:decimal form of XSD 1.1
// (§3.3.3.2): no leading '+', no leading or trailing zeros, and no decimal
// point for an integral value ("178", not "178.0"). A value with no finite
// decimal expansion is rounded to decimalDigits fractional digits.
func formatRat(r *big.Rat) string {
	digits := decimalDigits
	if d := finiteDigits(r.Denom()); d >= 0 {
		digits = d
	}
	s := r.FloatString(digits)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		s = "0"
	}
	return s
}

// finiteDigits returns the number of fractional digits of a fraction with
// denominator d, or -1 when it has no finite decimal expansion (d has a
// prime factor other than 2 and 5).
//
// d = 2^a · 5^b. a is the trailing zero bits; b is computed from the bit
// length of 5^b and checked with one exponentiation, never by dividing out
// the 5s one by one (that was quadratic: 3 s on a 200,000-digit literal).
func finiteDigits(d *big.Int) int {
	twos := d.TrailingZeroBits()
	n := new(big.Int).Rsh(d, twos)
	if n.BitLen() <= 1 {
		return int(twos)
	}
	// 5^b has bit length floor(b·log2 5) + 1, so b is within one of this.
	guess := int(float64(n.BitLen()-1) / math.Log2(5))
	p := new(big.Int)
	for _, b := range []int{guess, guess + 1, guess - 1} {
		if b < 1 {
			continue
		}
		p.Exp(big.NewInt(5), big.NewInt(int64(b)), nil)
		if p.Cmp(n) == 0 {
			return max(int(twos), b)
		}
	}
	return -1
}

// scaled is a decimal as an int64 mantissa and a count of fractional digits:
// m / 10^scale. It is the fast path for the decimals queries mostly hold —
// big.Rat made SUM(?v * 1.5 + 0.25) four times slower — and is used only
// when every step provably fits in an int64.
type scaled struct {
	m     int64
	scale int
}

// maxScaledDigits keeps |m| < 10^17, so aligning two operands (at most 17
// more digits of scale, see scaledArithmetic) and adding stays in range.
const maxScaledDigits = 17

var pow10 = func() (p [19]int64) {
	p[0] = 1
	for i := 1; i < len(p); i++ {
		p[i] = p[i-1] * 10
	}
	return
}()

// scaledOf returns n as a scaled decimal when it is an integer or a decimal
// literal of at most maxScaledDigits digits.
func scaledOf(n numeric) (scaled, bool) {
	switch {
	case n.kind == numInteger:
		if n.i.IsInt64() {
			if v := n.i.Int64(); v > -pow10[maxScaledDigits] && v < pow10[maxScaledDigits] {
				return scaled{m: v}, true
			}
		}
	case n.kind == numDecimal && n.r == nil && n.lex != "":
		lex := strings.TrimPrefix(n.lex, "+")
		neg := strings.HasPrefix(lex, "-")
		lex = strings.TrimPrefix(lex, "-")
		intPart, frac, _ := strings.Cut(lex, ".")
		if len(intPart)+len(frac) > maxScaledDigits {
			return scaled{}, false
		}
		var m int64
		for _, c := range intPart + frac {
			m = m*10 + int64(c-'0')
		}
		if neg {
			m = -m
		}
		return scaled{m: m, scale: len(frac)}, true
	}
	return scaled{}, false
}

// scaledArithmetic computes a + b, a - b or a * b on scaled decimals and
// returns the canonical lexical form, or false when an operand is not small
// or the result could overflow; the caller then uses big.Rat.
func scaledArithmetic(op string, a, b numeric) (string, bool) {
	x, ok := scaledOf(a)
	if !ok {
		return "", false
	}
	y, ok := scaledOf(b)
	if !ok {
		return "", false
	}
	var r scaled
	switch op {
	case "*":
		hi, lo := bits.Mul64(uint64(abs64(x.m)), uint64(abs64(y.m)))
		if hi != 0 || lo > math.MaxInt64 || x.scale+y.scale > len(pow10)-1 {
			return "", false
		}
		r = scaled{m: int64(lo), scale: x.scale + y.scale}
		if (x.m < 0) != (y.m < 0) {
			r.m = -r.m
		}
	default:
		for x.scale < y.scale {
			if abs64(x.m) >= pow10[maxScaledDigits] {
				return "", false
			}
			x.m *= 10
			x.scale++
		}
		for y.scale < x.scale {
			if abs64(y.m) >= pow10[maxScaledDigits] {
				return "", false
			}
			y.m *= 10
			y.scale++
		}
		if op == "-" {
			y.m = -y.m
		}
		r = scaled{m: x.m + y.m, scale: x.scale}
	}
	return r.String(), true
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// String writes s in the canonical xsd:decimal form, as formatRat does.
func (s scaled) String() string {
	neg := s.m < 0
	digits := strconv.FormatUint(uint64(abs64(s.m)), 10)
	if s.scale > 0 {
		if len(digits) <= s.scale {
			digits = strings.Repeat("0", s.scale-len(digits)+1) + digits
		}
		cut := len(digits) - s.scale
		intPart, frac := digits[:cut], strings.TrimRight(digits[cut:], "0")
		digits = intPart
		if frac != "" {
			digits += "." + frac
		}
	}
	if neg && digits != "0" {
		digits = "-" + digits
	}
	return digits
}
