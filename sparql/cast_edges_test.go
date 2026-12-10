package sparql

import (
	"testing"

	"github.com/tggo/goRDFlib/graph"
)

// castEdgeValue evaluates one expression and returns the N3 of ?x, or
// "<error>" when the expression is an error (?x unbound).
func castEdgeValue(t *testing.T, expr string) string {
	t.Helper()
	res, err := Query(graph.NewGraph(), "PREFIX xsd: <http://www.w3.org/2001/XMLSchema#>\nSELECT ("+expr+" AS ?x) {}")
	if err != nil {
		t.Fatalf("%s: %v", expr, err)
	}
	if x := res.Bindings[0]["x"]; x != nil {
		return x.N3()
	}
	return "<error>"
}

const (
	xsdI = "^^<http://www.w3.org/2001/XMLSchema#integer>"
	xsdD = "^^<http://www.w3.org/2001/XMLSchema#double>"
	xsdF = "^^<http://www.w3.org/2001/XMLSchema#float>"
	xsdT = "^^<http://www.w3.org/2001/XMLSchema#dayTimeDuration>"
)

// F&O 19.1.2.2 casting, XSD 1.1 lexical spaces.
func TestCastEdges(t *testing.T) {
	for _, tc := range []struct{ expr, want string }{
		// INF, -INF and NaN keep their XSD spellings through a cast.
		{`xsd:string("INF"^^xsd:double)`, `"INF"`},
		{`xsd:string("-INF"^^xsd:double)`, `"-INF"`},
		{`xsd:string("NaN"^^xsd:double)`, `"NaN"`},
		{`xsd:double("INF")`, `"INF"` + xsdD},
		{`xsd:float("-INF")`, `"-INF"` + xsdF},
		{`ISNUMERIC(xsd:double("INF"))`, `true`},
		// Go's ParseFloat spellings are not in the double lexical space.
		{`xsd:double("inf")`, `<error>`},
		{`xsd:double("Infinity")`, `<error>`},
		{`xsd:double("0x10")`, `<error>`},
		{`xsd:double("1_0")`, `<error>`},
		// Boolean: zero and NaN are false; an ill-typed boolean has no value.
		{`xsd:boolean("NaN"^^xsd:double)`, `false`},
		{`xsd:boolean("0.0"^^xsd:double)`, `false`},
		{`xsd:boolean("2"^^xsd:integer)`, `true`},
		{`xsd:boolean("invalid"^^xsd:boolean)`, `<error>`},
		{`xsd:boolean("true"@en)`, `<error>`},
		// Integer: exact, any size, truncating toward zero.
		{`xsd:integer("9223372036854775808.0"^^xsd:double)`, `"9223372036854775808"` + xsdI},
		{`xsd:integer("1e20"^^xsd:double)`, `"100000000000000000000"` + xsdI},
		{`xsd:integer("-1.9"^^xsd:decimal)`, `-1`},
		{`xsd:integer("1234567890123456789"^^xsd:integer)`, `1234567890123456789`},
		{`xsd:integer("1234567890123456789.7"^^xsd:decimal)`, `1234567890123456789`},
		{`xsd:integer("NaN"^^xsd:double)`, `<error>`},
		{`xsd:integer("INF"^^xsd:double)`, `<error>`},
		{`xsd:integer("+++5")`, `<error>`},
		{`xsd:integer("+5")`, `5`},
		{`xsd:integer("1"@en)`, `<error>`},
		{`xsd:double("1"@en)`, `<error>`},
		{`xsd:decimal("1"@en)`, `<error>`},
		// SECONDS is a plain decimal, TIMEZONE a signed duration.
		{`SECONDS("2020-01-01T00:00:00.00001Z"^^xsd:dateTime)`, `0.00001`},
		{`SECONDS("2020-01-01T00:00:05.5Z"^^xsd:dateTime)`, `5.5`},
		{`TIMEZONE("2020-01-01T00:00:00-00:30"^^xsd:dateTime)`, `"-PT30M"` + xsdT},
		{`TIMEZONE("2020-01-01T00:00:00+00:30"^^xsd:dateTime)`, `"PT30M"` + xsdT},
		{`TIMEZONE("2020-01-01T00:00:00-08:30"^^xsd:dateTime)`, `"-PT8H30M"` + xsdT},
		{`TIMEZONE("2020-01-01T00:00:00+05:30"^^xsd:dateTime)`, `"PT5H30M"` + xsdT},
		{`TIMEZONE("2020-01-01T00:00:00-08:00"^^xsd:dateTime)`, `"-PT8H"` + xsdT},
		// A language tag that is not one is an error, not a plain string.
		{`STRLANG("a", "e n")`, `<error>`},
		{`STRLANG("a", "en-")`, `<error>`},
		{`STRLANG("a", "en--ltr")`, `<error>`},
		{`STRLANGDIR("a", "e n", "ltr")`, `<error>`},
		{`STRLANGDIR("a", "en", "up")`, `<error>`},
		{`STRLANG("a", "es-419")`, `"a"@es-419`},
		{`STRLANGDIR("a", "en", "rtl")`, `"a"@en--rtl`},
		// A base direction survives a string function and takes part in
		// argument compatibility (SPARQL 1.2 §17.4.3.1.1).
		{`UCASE("abc"@en--ltr)`, `"ABC"@en--ltr`},
		{`LCASE("ABC"@en--rtl)`, `"abc"@en--rtl`},
		{`SUBSTR("abc"@en--ltr, 2)`, `"bc"@en--ltr`},
		{`REPLACE("abc"@en--ltr, "b", "x")`, `"axc"@en--ltr`},
		{`STRAFTER("abc"@en--ltr, "b")`, `"c"@en--ltr`},
		{`CONTAINS("abc"@en--ltr, "b"@en--rtl)`, `<error>`},
		{`CONTAINS("abc"@en--ltr, "b"@en)`, `<error>`},
		{`CONTAINS("abc"@en, "b"@en--ltr)`, `<error>`},
		{`CONTAINS("abc"@en--ltr, "b"@en--ltr)`, `true`},
		{`CONTAINS("abc"@en--ltr, "b")`, `true`},
	} {
		if got := castEdgeValue(t, tc.expr); got != tc.want {
			t.Errorf("%s = %s, want %s", tc.expr, got, tc.want)
		}
	}
}
