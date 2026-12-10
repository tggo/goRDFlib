package sparql

import (
	"math"
	"math/big"
	"strconv"
	"strings"

	rdflibgo "github.com/tggo/goRDFlib"
)

func castXSD(name string, val rdflibgo.Term) rdflibgo.Term {
	lit, isLit := val.(rdflibgo.Literal)
	_, isURI := val.(rdflibgo.URIRef)

	switch name {
	case "XSD:BOOLEAN":
		if isURI || !isLit {
			return nil // can't cast an IRI or a triple term to boolean
		}
		s := lit.Lexical()
		dt := lit.Datatype()
		if dt == rdflibgo.XSDBoolean {
			// An ill-typed xsd:boolean has no value to cast (F&O 17.1: the
			// lexical space is true, false, 1, 0).
			if !isBooleanLexical(s) {
				return nil
			}
			return boolTerm(booleanValue(lit))
		}
		if isNumericDatatype(dt) {
			// F&O 19.1.2.2: zero and NaN are false, any other number true.
			f, ok := parseDoubleLexical(strings.TrimSpace(s))
			if !ok {
				return nil
			}
			return boolTerm(f != 0 && !math.IsNaN(f))
		}
		if !isSimpleOrXSDString(lit) {
			return nil // a language-tagged string or another datatype
		}
		switch strings.TrimSpace(s) {
		case "true", "1":
			return boolTerm(true)
		case "false", "0":
			return boolTerm(false)
		default:
			return nil // can't cast arbitrary string to boolean
		}

	case "XSD:INTEGER":
		if !isLit {
			return nil
		}
		s := strings.TrimSpace(lit.Lexical())
		dt := lit.Datatype()
		switch {
		case dt == rdflibgo.XSDBoolean:
			if !isBooleanLexical(lit.Lexical()) {
				return nil
			}
			if booleanValue(lit) {
				return rdflibgo.NewLiteral("1", rdflibgo.WithDatatype(rdflibgo.XSDInteger))
			}
			return rdflibgo.NewLiteral("0", rdflibgo.WithDatatype(rdflibgo.XSDInteger))
		case isNumericDatatype(dt) && !isIntegral(val):
			// A decimal, float or double truncates toward zero, exactly: the
			// value of 1234567890123456789.7 or 1e20 does not fit a float64
			// or an int64 (F&O 19.1.2.2).
			i, ok := truncatedInteger(s, dt)
			if !ok {
				return nil
			}
			return rdflibgo.NewLiteral(i.String(), rdflibgo.WithDatatype(rdflibgo.XSDInteger))
		case !isNumericDatatype(dt) && !isSimpleOrXSDString(lit):
			return nil // a language-tagged string or another datatype
		}
		// An integer or a string: the lexical form must be in the integer
		// lexical space ("+++5" is not), and the value is exact.
		if !isIntegerLexical(s) {
			return nil
		}
		i, ok := new(big.Int).SetString(strings.TrimPrefix(s, "+"), 10)
		if !ok {
			return nil
		}
		return rdflibgo.NewLiteral(i.String(), rdflibgo.WithDatatype(rdflibgo.XSDInteger))

	case "XSD:FLOAT", "XSD:DOUBLE":
		if !isLit {
			return nil
		}
		bits, dtype := 64, rdflibgo.XSDDouble
		if name == "XSD:FLOAT" {
			bits, dtype = 32, rdflibgo.XSDFloat
		}
		s := strings.TrimSpace(lit.Lexical())
		dt := lit.Datatype()
		switch {
		case dt == rdflibgo.XSDBoolean:
			if !isBooleanLexical(lit.Lexical()) {
				return nil
			}
			s = "0"
			if booleanValue(lit) {
				s = "1"
			}
		case !isNumericDatatype(dt) && !isSimpleOrXSDString(lit):
			return nil // a language-tagged string or another datatype
		}
		// The XSD lexical space only: ParseFloat alone takes "inf",
		// "Infinity", "0x10" and "1_0".
		f, ok := parseDoubleLexical(s)
		if !ok {
			return nil
		}
		if bits == 32 {
			f = float64(float32(f))
		}
		return rdflibgo.NewLiteral(formatCastFloat(f, bits), rdflibgo.WithDatatype(dtype))

	case "XSD:DECIMAL":
		if !isLit {
			return nil
		}
		s := lit.Lexical()
		dt := lit.Datatype()
		if dt == rdflibgo.XSDBoolean {
			if effectiveBooleanValue(val) {
				return rdflibgo.NewLiteral("1", rdflibgo.WithDatatype(rdflibgo.XSDDecimal))
			}
			return rdflibgo.NewLiteral("0", rdflibgo.WithDatatype(rdflibgo.XSDDecimal))
		}
		if !isNumericDatatype(dt) && !isSimpleOrXSDString(lit) {
			return nil // a language-tagged string or another datatype
		}
		// Reject scientific notation strings (not valid xsd:decimal)
		if !isNumericDatatype(dt) && strings.ContainsAny(s, "eE") {
			return nil
		}
		// An integer, decimal or decimal-shaped string converts exactly; a
		// float or double through its shortest representation.
		if (!isNumericDatatype(dt) || dt == rdflibgo.XSDDecimal || isIntegral(val)) && isDecimalLexical(strings.TrimSpace(s)) {
			if r, ok := new(big.Rat).SetString(decimalForRat(strings.TrimSpace(s))); ok {
				return rdflibgo.NewLiteral(formatRat(r), rdflibgo.WithDatatype(rdflibgo.XSDDecimal))
			}
		}
		// A float or double converts through its shortest representation;
		// NaN and INF have no decimal value (XPath casting: FOCA0002). A
		// string must be in the decimal lexical space, which ParseFloat's
		// "1_0", "0x10" and "Inf" are not.
		if dt == rdflibgo.XSDDouble || dt == rdflibgo.XSDFloat {
			if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return rdflibgo.NewLiteral(formatDecimal(f), rdflibgo.WithDatatype(rdflibgo.XSDDecimal))
			}
		}
		return nil

	case "XSD:DATETIME":
		// SPARQL 1.0 section 11.2 / 1.1 section 17.5, casting table: an
		// xsd:dateTime stays itself, a simple literal or xsd:string becomes
		// one when its lexical form is valid, anything else is an error.
		if !isLit {
			return nil
		}
		if lit.Datatype() == rdflibgo.XSDDateTime {
			if _, ok := parseDateTime(lit.Lexical(), rdflibgo.XSDDateTime); !ok {
				return nil
			}
			return lit
		}
		if !isSimpleOrXSDString(lit) {
			return nil
		}
		if _, ok := parseDateTime(lit.Lexical(), rdflibgo.XSDDateTime); !ok {
			return nil
		}
		return rdflibgo.NewLiteral(lit.Lexical(), rdflibgo.WithDatatype(rdflibgo.XSDDateTime))

	case "XSD:STRING":
		if isURI {
			u := val.(rdflibgo.URIRef)
			return rdflibgo.NewLiteral(u.Value(), rdflibgo.WithDatatype(rdflibgo.XSDString))
		}
		if !isLit {
			return nil
		}
		// Canonical string representation per datatype
		dt := lit.Datatype()
		s := lit.Lexical()
		if dt == rdflibgo.XSDBoolean {
			if effectiveBooleanValue(val) {
				s = "true"
			} else {
				s = "false"
			}
		} else if isIntegral(val) || dt == rdflibgo.XSDDecimal {
			// The canonical form of the exact value (XPath casting to
			// xs:string), which is also what STR() of a computed one is.
			if n, ok := numericOf(val); ok {
				if n.kind == numInteger {
					s = n.i.String()
				} else {
					s = formatRat(n.exact())
				}
			}
		} else if dt == rdflibgo.XSDDouble || dt == rdflibgo.XSDFloat {
			if f, ok := parseDoubleLexical(strings.TrimSpace(s)); ok {
				switch {
				case math.IsNaN(f) || math.IsInf(f, 0):
					// The XSD spellings, not Go's "+Inf" (F&O 19.1.2.2).
					s = formatFloatLexical(f, 64)
				case f == 0:
					s = "0"
				case math.Abs(f) < 1<<62 && f == math.Trunc(f):
					s = strconv.FormatInt(int64(f), 10)
				default:
					s = strconv.FormatFloat(f, 'f', -1, 64)
				}
			}
		}
		return rdflibgo.NewLiteral(s, rdflibgo.WithDatatype(rdflibgo.XSDString))
	}
	return nil
}

// formatCastFloat writes the lexical form of a double or float produced by a
// cast: the XSD spellings INF, -INF and NaN, and the 'E' form otherwise.
func formatCastFloat(f float64, bits int) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return formatFloatLexical(f, bits)
	}
	return strconv.FormatFloat(f, 'E', -1, bits)
}

// truncatedInteger is the integer part of a decimal, float or double lexical
// form, truncated toward zero. It is exact for any size, and not ok for NaN,
// INF and an ill-formed lexical form (XPath casting: FOCA0002).
func truncatedInteger(lex string, dt rdflibgo.URIRef) (*big.Int, bool) {
	if dt == rdflibgo.XSDDecimal {
		if !isDecimalLexical(lex) {
			return nil, false
		}
		r, ok := new(big.Rat).SetString(decimalForRat(lex))
		if !ok {
			return nil, false
		}
		return new(big.Int).Quo(r.Num(), r.Denom()), true
	}
	f, ok := parseDoubleLexical(lex)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, false
	}
	i, _ := new(big.Float).SetFloat64(f).Int(nil)
	return i, true
}
