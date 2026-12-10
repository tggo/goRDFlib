package shacl

import "testing"

func TestSelfNestedPropertyShapesTerminate(t *testing.T) {
	cases := map[string][2]string{
		"selfprop-cyclicdata": {`ex:a ex:p ex:b . ex:b ex:p ex:a .`, `ex:S a sh:NodeShape ; sh:targetNode ex:a ; sh:property ex:P . ex:P sh:path ex:p ; sh:property ex:P ; sh:minCount 1 .`},
		"selfprop-selfloop":   {`ex:a ex:p ex:a .`, `ex:S a sh:NodeShape ; sh:targetNode ex:a ; sh:property ex:P . ex:P sh:path ex:p ; sh:property ex:P ; sh:minCount 1 .`},
		"inline-prop-in-prop": {`ex:a ex:p ex:a .`, `ex:S a sh:NodeShape ; sh:targetNode ex:a ; sh:property ex:P . ex:P sh:path ex:p ; sh:property ex:Q . ex:Q sh:path ex:p ; sh:property ex:P .`},
	}
	for n, c := range cases {
		t.Run(n, func(t *testing.T) {
			runHostile(t, n, func() {
				Validate(rbGraph(t, c[0]), rbGraph(t, c[1]))
			})
		})
	}
}
