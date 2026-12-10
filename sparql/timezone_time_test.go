package sparql

import "testing"

// TIMEZONE and TZ accept xsd:dateTime, xsd:date and xsd:time (SPARQL 1.1
// section 17.4.5.8-9; XPath fn:timezone-from-dateTime/-date/-time). A value
// without a timezone is an error for TIMEZONE and "" for TZ.
func TestTimezoneAndTZOnDateAndTime(t *testing.T) {
	for _, tc := range []struct{ expr, want string }{
		{`TIMEZONE("10:30:00Z"^^xsd:time)`, `"PT0S"` + xsdT},
		{`TIMEZONE("10:30:00+00:00"^^xsd:time)`, `"PT0S"` + xsdT},
		{`TIMEZONE("10:30:00-05:00"^^xsd:time)`, `"-PT5H"` + xsdT},
		{`TIMEZONE("10:30:00.5+05:30"^^xsd:time)`, `"PT5H30M"` + xsdT},
		{`TIMEZONE("10:30:00-00:30"^^xsd:time)`, `"-PT30M"` + xsdT},
		{`TIMEZONE("10:30:00"^^xsd:time)`, `<error>`},
		{`TZ("10:30:00Z"^^xsd:time)`, `"Z"`},
		{`TZ("10:30:00-05:00"^^xsd:time)`, `"-05:00"`},
		{`TZ("10:30:00"^^xsd:time)`, `""`},
		{`TIMEZONE("2020-01-01Z"^^xsd:date)`, `"PT0S"` + xsdT},
		{`TIMEZONE("2020-01-01-08:00"^^xsd:date)`, `"-PT8H"` + xsdT},
		{`TIMEZONE("2020-01-01+14:00"^^xsd:date)`, `"PT14H"` + xsdT},
		{`TIMEZONE("2020-01-01"^^xsd:date)`, `<error>`},
		{`TZ("2020-01-01+02:00"^^xsd:date)`, `"+02:00"`},
		{`TZ("2020-01-01"^^xsd:date)`, `""`},
		{`TIMEZONE("2020-01-01T10:30:00"^^xsd:dateTime)`, `<error>`},
		{`TZ("2020-01-01T10:30:00"^^xsd:dateTime)`, `""`},
		{`TIMEZONE("10:30:00Z")`, `<error>`},
		{`TZ(1)`, `<error>`},
	} {
		if got := castEdgeValue(t, tc.expr); got != tc.want {
			t.Errorf("%s = %s, want %s", tc.expr, got, tc.want)
		}
	}
}
