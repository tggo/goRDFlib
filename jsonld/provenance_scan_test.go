package jsonld

import "testing"

// scanIDPositions keeps its state per container: a string inside an array is
// never a key, and an "@id" written inside an @context (a term definition) is
// not a node's identifier.
func TestScanIDPositionsContainers(t *testing.T) {
	for _, c := range []struct {
		name string
		src  string
		want map[string]int
	}{
		{"array of strings does not turn a value into a key",
			"{\n\"@id\":\"http://example.org/a\",\n\"http://example.org/p\":[\"x\",\"@id\",\"http://example.org/b\"]\n}",
			map[string]int{"http://example.org/a": 1}},
		{"array of numbers",
			"{\n\"@id\":\"http://example.org/a\",\n\"http://example.org/p\":[1,\"@id\",\"http://example.org/b\"]\n}",
			map[string]int{"http://example.org/a": 1}},
		{"@id inside @context is a definition",
			"{\n\"@context\":{\"ex\":{\"@id\":\"http://example.org/ns/\"},\"id\":\"@id\"},\n\"@id\":\"http://example.org/a\"}",
			map[string]int{"http://example.org/a": 1}},
		{"nested node after an array keeps its own line",
			"{\n\"@id\":\"http://example.org/a\",\n\"http://example.org/p\":[\"x\",\n{\"@id\":\"http://example.org/b\"}]}",
			map[string]int{"http://example.org/a": 1, "http://example.org/b": 4}},
		{"context scoped in a term definition",
			"[{\n\"@id\":\"http://example.org/a\",\n\"@context\":[{\"id\":\"@id\"},{\"t\":{\"@id\":\"http://example.org/t\",\"@context\":{\"@id\":\"http://example.org/ns\"}}}]},\n{\"@id\":\"http://example.org/c\"}]",
			map[string]int{"http://example.org/a": 1, "http://example.org/c": 4}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := scanIDPositions([]byte(c.src), nil)
			if len(got) != len(c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
			for k, v := range c.want {
				if got[k] != v {
					t.Errorf("%s: line %d, want %d (all: %v)", k, got[k], v, got)
				}
			}
		})
	}
}
