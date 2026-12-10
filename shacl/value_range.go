package shacl

import (
	"math/big"
	"regexp"
	"strings"
	"time"
)

// MinExclusiveConstraint implements sh:minExclusive.
type MinExclusiveConstraint struct{ Value Term }

// MinInclusiveConstraint implements sh:minInclusive.
type MinInclusiveConstraint struct{ Value Term }

// MaxExclusiveConstraint implements sh:maxExclusive.
type MaxExclusiveConstraint struct{ Value Term }

// MaxInclusiveConstraint implements sh:maxInclusive.
type MaxInclusiveConstraint struct{ Value Term }

func (c *MinExclusiveConstraint) ComponentIRI() string {
	return SH + "MinExclusiveConstraintComponent"
}
func (c *MinInclusiveConstraint) ComponentIRI() string {
	return SH + "MinInclusiveConstraintComponent"
}
func (c *MaxExclusiveConstraint) ComponentIRI() string {
	return SH + "MaxExclusiveConstraintComponent"
}
func (c *MaxInclusiveConstraint) ComponentIRI() string {
	return SH + "MaxInclusiveConstraintComponent"
}

func (c *MinExclusiveConstraint) Evaluate(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term) []ValidationResult {
	return compareAll(shape, focusNode, valueNodes, c.Value, c.ComponentIRI(), func(cmp int) bool { return cmp > 0 })
}
func (c *MinInclusiveConstraint) Evaluate(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term) []ValidationResult {
	return compareAll(shape, focusNode, valueNodes, c.Value, c.ComponentIRI(), func(cmp int) bool { return cmp >= 0 })
}
func (c *MaxExclusiveConstraint) Evaluate(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term) []ValidationResult {
	return compareAll(shape, focusNode, valueNodes, c.Value, c.ComponentIRI(), func(cmp int) bool { return cmp < 0 })
}
func (c *MaxInclusiveConstraint) Evaluate(ctx *evalContext, shape *Shape, focusNode Term, valueNodes []Term) []ValidationResult {
	return compareAll(shape, focusNode, valueNodes, c.Value, c.ComponentIRI(), func(cmp int) bool { return cmp <= 0 })
}

func compareAll(shape *Shape, focusNode Term, valueNodes []Term, threshold Term, component string, valid func(int) bool) []ValidationResult {
	var results []ValidationResult
	for _, vn := range valueNodes {
		cmp, ok := compareLiterals(vn, threshold)
		if !ok || !valid(cmp) {
			results = append(results, makeResult(shape, focusNode, vn, component))
		}
	}
	return results
}

// compareLiterals compares two literal terms. Returns (cmp, ok) where cmp < 0 means a < b.
func compareLiterals(a, b Term) (int, bool) {
	if !a.IsLiteral() || !b.IsLiteral() {
		return 0, false
	}
	aDt := a.Datatype()
	bDt := b.Datatype()

	if isNumericType(aDt) && isNumericType(bDt) {
		return compareNumeric(a.Value(), b.Value())
	}

	if isDateType(aDt) && isDateType(bDt) {
		return compareDates(a.Value(), b.Value())
	}

	if aDt == XSD+"boolean" && bDt == XSD+"boolean" {
		return compareBooleans(a.Value(), b.Value())
	}

	// Strings are ordered only when neither has a language tag: two
	// language-tagged strings are not comparable in SPARQL (and so in SHACL),
	// whatever their tags, and the order of tags would be arbitrary anyway.
	if isPlainString(a) && isPlainString(b) {
		return strings.Compare(a.Value(), b.Value()), true
	}

	return 0, false
}

func isPlainString(t Term) bool {
	return t.Language() == "" && (t.Datatype() == XSD+"string" || t.Datatype() == "")
}

func isNumericType(dt string) bool {
	switch dt {
	case XSD + "integer", XSD + "decimal", XSD + "float", XSD + "double",
		XSD + "int", XSD + "long", XSD + "short", XSD + "byte",
		XSD + "nonNegativeInteger", XSD + "positiveInteger",
		XSD + "nonPositiveInteger", XSD + "negativeInteger",
		XSD + "unsignedInt", XSD + "unsignedLong", XSD + "unsignedShort", XSD + "unsignedByte":
		return true
	}
	return false
}

func isDateType(dt string) bool {
	return dt == XSD+"date" || dt == XSD+"dateTime" || dt == XSD+"dateTimeStamp"
}

// parseNumber reads an XSD numeric lexical form. inf is -1 or +1 for -INF and
// INF (xsd:float/double only); nan reports NaN. A form outside the XSD
// grammar ("1/2", "0x10", "1_0", which big.Rat would accept) is not ok.
func parseNumber(s string) (r *big.Rat, inf int, nan, ok bool) {
	if !xsdFloatRe.MatchString(s) {
		return nil, 0, false, false
	}
	switch s {
	case "NaN":
		return nil, 0, true, true
	case "INF", "+INF":
		return nil, 1, false, true
	case "-INF":
		return nil, -1, false, true
	}
	r, ok = new(big.Rat).SetString(s)
	return r, 0, false, ok
}

// compareNumeric orders two numeric lexical forms. NaN is unordered with
// everything (XPath op:numeric-less-than is false both ways), so it is not ok
// and the constraint reports a violation. INF compares above every finite value.
func compareNumeric(a, b string) (int, bool) {
	ra, ia, na, ok1 := parseNumber(a)
	rb, ib, nb, ok2 := parseNumber(b)
	if !ok1 || !ok2 || na || nb {
		return 0, false
	}
	if ia != 0 || ib != 0 {
		return cmpInt(ia, ib), true
	}
	return ra.Cmp(rb), true
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// compareBooleans orders false < true (XPath op:boolean-less-than). "0" and
// "1" are the other lexical forms; anything else is ill-typed and unordered.
func compareBooleans(a, b string) (int, bool) {
	va, ok1 := booleanValue(a)
	vb, ok2 := booleanValue(b)
	if !ok1 || !ok2 {
		return 0, false
	}
	return cmpInt(va, vb), true
}

func booleanValue(s string) (int, bool) {
	switch s {
	case "true", "1":
		return 1, true
	case "false", "0":
		return 0, true
	}
	return 0, false
}

func compareDates(a, b string) (int, bool) {
	// Per XSD spec, dateTimes with and without timezone are incomparable
	if hasTimezone(a) != hasTimezone(b) {
		return 0, false
	}

	formats := []string{
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02T15:04:05",
		"2006-01-02Z07:00",
		"2006-01-02",
	}
	ta, ok1 := parseTime(a, formats)
	tb, ok2 := parseTime(b, formats)
	if !ok1 || !ok2 {
		return 0, false
	}
	if ta.Before(tb) {
		return -1, true
	}
	if ta.After(tb) {
		return 1, true
	}
	return 0, true
}

func parseTime(s string, formats []string) (time.Time, bool) {
	for _, f := range formats {
		t, err := time.Parse(f, s)
		if err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

var timezoneSuffixRe = regexp.MustCompile(`(?:Z|[+-]\d\d:\d\d)$`)

// hasTimezone reports an explicit timezone: "Z" or "+hh:mm" / "-hh:mm" at the
// end. A date's own "-dd" is not one ("2020-01-01" has no timezone).
func hasTimezone(s string) bool {
	return timezoneSuffixRe.MatchString(s)
}
