package sparql

import "testing"

// benchmarkRowIndex runs q over joinBenchGraph with the rows of a side
// evaluated once bucketed (rowIndex) and compared with every left row.
func benchmarkRowIndex(b *testing.B, q string, rows int) {
	g := joinBenchGraph(b)
	defer func() { offRowIndex = false }()
	for _, off := range []bool{false, true} {
		name := "on"
		if off {
			name = "off"
		}
		b.Run(name, func(b *testing.B) {
			offRowIndex = off
			for range b.N {
				res, err := Query(g, "PREFIX ex: <http://example.org/>\n"+q)
				if err != nil {
					b.Fatal(err)
				}
				if len(res.Bindings) != rows {
					b.Fatalf("%d rows, want %d", len(res.Bindings), rows)
				}
			}
		})
	}
}

// The OPTIONAL's right side is itself an OPTIONAL, so it is evaluated once,
// and each of the 2,000 operations looks its field up among the 1,000 rows.
func BenchmarkRowIndexNestedOptional(b *testing.B) {
	benchmarkRowIndex(b, `SELECT ?op ?subgraph ?system WHERE {
  ?op ex:selects ?field .
  OPTIONAL { ?field ex:fromSubgraph ?subgraph OPTIONAL { ?subgraph ex:partOf ?system } }
}`, 2000)
}

// A UNION with a BIND on the right is evaluated once.
func BenchmarkRowIndexUnionWithBind(b *testing.B) {
	benchmarkRowIndex(b, `SELECT ?op ?owner WHERE {
  ?op ex:selects ?field .
  { ?field ex:fromSubgraph ?owner } UNION { ?field ex:inSchema ?schema BIND(?schema AS ?owner) }
}`, 3000)
}

// MINUS compares each of the 2,000 operations' fields with the 1,000 fields
// that come from a subgraph.
func BenchmarkRowIndexMinus(b *testing.B) {
	benchmarkRowIndex(b, `SELECT ?op WHERE {
  ?op ex:selects ?field .
  MINUS { ?field ex:fromSubgraph ?subgraph }
}`, 1000)
}
