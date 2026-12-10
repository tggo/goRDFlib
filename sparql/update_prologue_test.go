package sparql

import (
	"context"
	"sync"
	"testing"

	"github.com/tggo/goRDFlib/graph"
)

const twoPrologues = `BASE <http://example.org/a/> PREFIX ex: <http://example.org/ns1/> INSERT DATA {<x> ex:p 1} ;
BASE <http://example.org/b/> PREFIX ex: <http://example.org/ns2/> INSERT DATA {<y> ex:p 2}`

// Each operation of a request evaluates with the BASE and PREFIX declared
// before it, not the last ones of the request.
func TestUpdateOperationsKeepTheirOwnPrologue(t *testing.T) {
	u, err := ParseUpdate(twoPrologues)
	if err != nil {
		t.Fatal(err)
	}
	g := graph.NewGraph()
	if err := EvalUpdateContext(context.Background(), &Dataset{Default: g}, u); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`ASK { <http://example.org/a/x> <http://example.org/ns1/p> 1 }`,
		`ASK { <http://example.org/b/y> <http://example.org/ns2/p> 2 }`,
	} {
		r, err := Query(g, q)
		if err != nil || !r.AskResult {
			t.Errorf("%s: got %v, %v", q, r, err)
		}
	}
}

// One ParsedUpdate evaluated from many goroutines must not be written to
// (run with -race).
func TestParsedUpdateSharedAcrossGoroutines(t *testing.T) {
	u, err := ParseUpdate(twoPrologues)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g := graph.NewGraph()
			if err := EvalUpdateContext(context.Background(), &Dataset{Default: g}, u); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}

// A request without BASE takes the BaseURI a caller sets after parsing; a
// BASE declared before an operation still wins over it.
func TestUpdateCallerBaseURIIsFallback(t *testing.T) {
	u, err := ParseUpdate(`INSERT DATA {<x> <http://example.org/p> 1} ; BASE <http://example.org/b/> INSERT DATA {<y> <http://example.org/p> 2}`)
	if err != nil {
		t.Fatal(err)
	}
	u.BaseURI = "http://example.org/service/"
	g := graph.NewGraph()
	if err := EvalUpdateContext(context.Background(), &Dataset{Default: g}, u); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`ASK { <http://example.org/service/x> <http://example.org/p> 1 }`,
		`ASK { <http://example.org/b/y> <http://example.org/p> 2 }`,
	} {
		r, err := Query(g, q)
		if err != nil || !r.AskResult {
			t.Errorf("%s: got %v, %v", q, r, err)
		}
	}
}
