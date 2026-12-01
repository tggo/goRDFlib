package shacl

import "testing"

// A SHACL-SPARQL constraint can follow a path in the data graph and one in
// GRAPH $shapesGraph. The second was answered from the data of the first, so
// a constraint could report a violation that is not there, or miss one.
func TestSPARQLConstraint_PathsInDataAndShapesGraph(t *testing.T) {
	const prefixes = `
@prefix ex: <http://example.org/> .
@prefix sh: <http://www.w3.org/ns/shacl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
`
	const data = prefixes + `
ex:item a ex:C .
ex:C rdfs:subClassOf ex:InData .
`
	for _, tc := range []struct {
		name, exists, mod string
		conforms          bool
	}{
		{"one or more, no violation", "NOT EXISTS", "+", true},
		{"one or more, a violation", "EXISTS", "+", false},
		{"zero or more, no violation", "NOT EXISTS", "*", true},
		{"zero or more, a violation", "EXISTS", "*", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shapes := prefixes + `
ex:C rdfs:subClassOf ex:InShapes .
ex:S a sh:NodeShape ; sh:targetNode ex:item ;
  sh:sparql [ sh:select """
    PREFIX ex: <http://example.org/>
    PREFIX rdfs: <http://www.w3.org/2000/01/rdf-schema#>
    SELECT $this WHERE {
      $this a ?c .
      ?c rdfs:subClassOf` + tc.mod + ` ex:InData .
      FILTER ` + tc.exists + ` { GRAPH $shapesGraph { ?c rdfs:subClassOf` + tc.mod + ` ex:InShapes } }
    }""" ] .
`
			dg, err := LoadTurtleString(data, "http://example.org/data")
			if err != nil {
				t.Fatal(err)
			}
			sg, err := LoadTurtleString(shapes, "http://example.org/shapes")
			if err != nil {
				t.Fatal(err)
			}
			report := Validate(dg, sg)
			want := 1
			if tc.conforms {
				want = 0
			}
			if report.Conforms != tc.conforms || len(report.Results) != want {
				t.Errorf("conforms = %v with %d results, want %v with %d", report.Conforms, len(report.Results), tc.conforms, want)
			}
		})
	}
}
