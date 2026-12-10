package term

import (
	"errors"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

// termTypeOrder defines ordering between term types.
func termTypeOrder(t Term) int {
	switch t.(type) {
	case BNode:
		return 0
	case URIRef:
		return 1
	case Literal:
		return 2
	case TripleTerm:
		return 3
	case Variable:
		return 4
	default:
		return 5
	}
}

// CompareTerm compares two terms for deterministic ordering.
// Returns -1, 0, or 1.
// For Literals, uses type-aware comparison (numeric values compared numerically).
func CompareTerm(a, b Term) int {
	ta, tb := termTypeOrder(a), termTypeOrder(b)
	if ta != tb {
		if ta < tb {
			return -1
		}
		return 1
	}
	// Same type — compare within type.
	if la, ok := a.(Literal); ok {
		lb := b.(Literal)
		return compareLiterals(la, lb)
	}
	return strings.Compare(a.N3(), b.N3())
}

// compareLiterals orders literals. Literals of a numeric datatype come first,
// grouped by datatype and ordered by value; every other literal follows,
// ordered by N3. Comparing by value only when both sides share a numeric
// datatype and falling back to N3 otherwise made the relation cyclic
// (1e400 < 2e0 < 10e0 < 1e400): a numeric literal has to sit in one place
// relative to every other literal, whatever the other one is.
//
// Inside a datatype: an unparseable lexical form sorts after every parseable
// one, NaN sorts before -INF, equal values (1.0 and 1.00) are ordered by N3,
// so two distinct terms never compare equal.
func compareLiterals(a, b Literal) int {
	na, nb := isNumericDatatype(a.datatype), isNumericDatatype(b.datatype)
	switch {
	case na && !nb:
		return -1
	case !na && nb:
		return 1
	case na && nb:
		if c := strings.Compare(a.datatype.Value(), b.datatype.Value()); c != 0 {
			return c
		}
		if c := compareNumericLexical(a, b); c != 0 {
			return c
		}
	}
	return strings.Compare(a.N3(), b.N3())
}

func isNumericDatatype(dt URIRef) bool {
	switch dt {
	case XSDInteger, XSDInt, XSDLong, XSDFloat, XSDDouble, XSDDecimal:
		return true
	}
	return false
}

// compareNumericLexical compares by value two literals of one numeric
// datatype; 0 means equal values (or both unparseable).
func compareNumericLexical(a, b Literal) int {
	switch a.datatype {
	case XSDInteger, XSDInt, XSDLong:
		// big.Int: int64 parsing failed on large values and fell back to text order.
		ai, aok := new(big.Int).SetString(a.lexical, 10)
		bi, bok := new(big.Int).SetString(b.lexical, 10)
		switch {
		case aok && bok:
			return ai.Cmp(bi)
		case aok:
			return -1
		case bok:
			return 1
		}
		return 0
	}
	af, aok := parseFloatLexical(a.lexical)
	bf, bok := parseFloatLexical(b.lexical)
	switch {
	case !aok && !bok:
		return 0
	case !aok:
		return 1
	case !bok:
		return -1
	}
	an, bn := math.IsNaN(af), math.IsNaN(bf)
	switch {
	case an && bn:
		return 0
	case an:
		return -1
	case bn:
		return 1
	case af < bf:
		return -1
	case af > bf:
		return 1
	}
	return 0
}

// parseFloatLexical parses a float lexical form; an out-of-range value
// (1e400) is +-INF, which ParseFloat returns together with ErrRange.
func parseFloatLexical(s string) (float64, bool) {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}
	return f, true
}

// TermSlice attaches sort.Interface to a []Term using CompareTerm ordering.
type TermSlice []Term

func (s TermSlice) Len() int           { return len(s) }
func (s TermSlice) Less(i, j int) bool { return CompareTerm(s[i], s[j]) < 0 }
func (s TermSlice) Swap(i, j int)      { s[i], s[j] = s[j], s[i] }

// SortTerms sorts a slice of Terms in-place using CompareTerm ordering.
func SortTerms(terms []Term) {
	sort.Sort(TermSlice(terms))
}
