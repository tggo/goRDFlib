package shacl

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// runHostile runs fn in a child copy of the test binary: a stack overflow is
// fatal and cannot be recovered, so a crash must fail one test, not the run.
func runHostile(t *testing.T, name string, fn func()) {
	t.Helper()
	if os.Getenv("SHACL_HOSTILE_CHILD") == name {
		fn()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1")
	cmd.Env = append(os.Environ(), "SHACL_HOSTILE_CHILD="+name)
	out, err := cmd.CombinedOutput()
	if err != nil {
		s := string(out)
		if len(s) > 400 {
			s = s[:400]
		}
		t.Fatalf("child crashed or failed: %v\n%s", err, s)
	}
}

// RDFLIB-4: a path that cycles through an IRI-headed RDF list overflowed the
// stack in parsePathAt.
func TestIRIListCycleInPathIsIllFormed(t *testing.T) {
	cases := map[string]string{
		"alternative": `ex:S a sh:NodeShape ; sh:targetNode ex:n ; sh:property [ sh:path [ sh:alternativePath ex:l ] ] .
ex:l rdf:first [ sh:alternativePath ex:l ] ; rdf:rest rdf:nil .`,
		"alternative inside inverse": `ex:S a sh:NodeShape ; sh:targetNode ex:n ; sh:property [ sh:path [ sh:inversePath _:q ] ] .
_:q sh:alternativePath ex:l .
ex:l rdf:first _:q ; rdf:rest rdf:nil .`,
	}
	for name, ttl := range cases {
		t.Run(name, func(t *testing.T) {
			runHostile(t, name, func() {
				data := rbGraph(t, `ex:n ex:p ex:b .`)
				shapes := rbGraph(t, ttl)
				var got []error
				Validate(data, shapes, WithErrorHandler(func(err error) { got = append(got, err) }))
				for _, err := range got {
					if errors.Is(err, ErrIllFormedShape) {
						return
					}
				}
				t.Fatalf("no ErrIllFormedShape reported, got %v", got)
			})
		})
	}
}

// RDFLIB-4: nested triple terms in SRL text recursed without a bound.
func TestSRLTripleTermNestingIsBounded(t *testing.T) {
	runHostile(t, "srl", func() {
		n := 200000
		var b strings.Builder
		b.WriteString("PREFIX ex: <http://example.org/>\nRULE { ?s ex:p ")
		b.WriteString(strings.Repeat("<<( ex:a ex:b ", n))
		b.WriteString("ex:c")
		b.WriteString(strings.Repeat(")>>", n))
		b.WriteString(" } WHERE { ?s ex:q ?o }")
		_, err := ParseSRL(b.String())
		if err == nil || !strings.Contains(err.Error(), "maxSRLDepth") {
			t.Fatalf("want depth error, got %v", err)
		}
	})
}

// Annotations recurse through the property list: {| p {| p {| ... |} |} |}.
func TestSRLAnnotationNestingIsBounded(t *testing.T) {
	runHostile(t, "srl-annotation", func() {
		n := 20000
		var b strings.Builder
		b.WriteString("PREFIX ex: <http://example.org/>\nDATA { ex:s ex:p ex:o ")
		b.WriteString(strings.Repeat("{| ex:p ex:o ", n))
		b.WriteString(strings.Repeat("|} ", n))
		b.WriteString(". }")
		_, err := ParseSRL(b.String())
		if err == nil || !strings.Contains(err.Error(), "maxSRLDepth") {
			t.Fatalf("want depth error, got %v", err)
		}
	})
}
