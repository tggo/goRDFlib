package sparql

import (
	"testing"
	"time"

	"github.com/tggo/goRDFlib/graph"
)

// NOW() is one value for the whole query execution (§17.4.5.1), sub-SELECTs
// included: a sub-SELECT has a prologue of its own and used to take the time
// again. The clock here moves on a second at every reading, so any second
// reading of it shows.
func TestNowIsSharedWithSubquery(t *testing.T) {
	base := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	reads := 0
	saved := startClock
	startClock = func() time.Time { reads++; return base.Add(time.Duration(reads) * time.Second) }
	t.Cleanup(func() { startClock = saved })

	res, err := Query(graph.NewGraph(), `SELECT ?outer ?inner WHERE { BIND(NOW() AS ?outer) { SELECT (NOW() AS ?inner) WHERE {} } }`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Bindings) != 1 {
		t.Fatalf("bindings = %v", res.Bindings)
	}
	row := res.Bindings[0]
	if row["outer"] == nil || row["inner"] == nil || row["outer"].String() != row["inner"].String() {
		t.Errorf("NOW() is %v outside and %v inside the sub-SELECT", row["outer"], row["inner"])
	}
}
