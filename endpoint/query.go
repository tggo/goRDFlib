package endpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/sparql"
	"github.com/tggo/goRDFlib/sparql/results"
	"github.com/tggo/goRDFlib/store"
)

// updateKeywords start an update operation. A query request that starts with
// one is answered with a hint instead of a bare syntax error.
var updateKeywords = map[string]bool{
	"INSERT": true, "DELETE": true, "LOAD": true, "CLEAR": true, "DROP": true,
	"CREATE": true, "ADD": true, "MOVE": true, "COPY": true, "WITH": true,
}

// query evaluates a query request and writes its result.
func (x *exchange) query(req *protocolRequest) error {
	h := x.h
	base := h.baseIRI(x.r)
	form := scanForm(req.text)
	switch {
	case updateKeywords[form]:
		return httpErrf(http.StatusBadRequest,
			"%s is an update operation: send it with POST as update= or as %s", form, mtUpdate)
	}

	parsed, err := sparql.Parse(req.text)
	if err != nil {
		return httpErrf(http.StatusBadRequest, "%s", withLineColumn(err.Error(), req.text))
	}

	// Negotiate before evaluating, so that a request nobody can read is not
	// evaluated at all.
	accept := x.r.Header.Get("Accept")
	x.w.Header().Add("Vary", "Accept")
	var resultFormat results.Format
	var rdfFmt *rdfFormat
	switch parsed.Type {
	case "SELECT":
		f, ok := results.NegotiateAmong(accept, h.cfg.resultFormats...)
		if !ok {
			return notAcceptable(accept, mediaTypesOf(h.cfg.resultFormats))
		}
		resultFormat = f
	case "ASK":
		var offers []results.Format
		for _, f := range h.cfg.resultFormats {
			if f.SupportsBoolean() {
				offers = append(offers, f)
			}
		}
		f, ok := results.NegotiateAmong(accept, offers...)
		if !ok {
			return notAcceptable(accept, mediaTypesOf(offers))
		}
		resultFormat = f
	case "CONSTRUCT", "DESCRIBE":
		if rdfFmt = negotiateRDF(accept); rdfFmt == nil {
			return notAcceptable(accept, rdfMediaTypes())
		}
	default:
		return httpErrf(http.StatusNotImplemented, "%s queries are not supported", parsed.Type)
	}

	q := *parsed
	if q.BaseURI == "" {
		q.BaseURI = base
	}
	inheritBaseQuery(&q, q.BaseURI)
	maxRows := h.cfg.maxResultRows
	if maxRows > 0 && q.Type == "SELECT" && (q.Limit < 0 || q.Limit > maxRows) {
		// One more than allowed tells an over-limit result from one that is
		// exactly at the limit. Only a SELECT has a row per solution: the
		// LIMIT of a CONSTRUCT or DESCRIBE cuts the solutions its graph is
		// built from, many of which can give the same triple, so pushing it
		// there would cut the graph short. Those are bounded by
		// WithMaxSolutions while they are built and by their triple count
		// before they are sent.
		q.Limit = maxRows + 1
	}

	ctx, cancel := h.cfg.evalContext(x.r.Context(), h.cfg.queryTimeout)
	defer cancel()
	graphBudget := 0
	if (q.Type == "CONSTRUCT" || q.Type == "DESCRIBE") && maxRows > 0 && h.cfg.maxSolutions <= 0 {
		// Without a LIMIT pushed down, a CONSTRUCT or DESCRIBE would build
		// its whole graph before the triple count could refuse it, so
		// WithMaxResultRows alone would bound the response but not the
		// memory spent on it. This budget keeps that bound; an explicit
		// WithMaxSolutions replaces it.
		graphBudget = graphSolutionBudget(maxRows)
		ctx = sparql.WithMaxSolutions(ctx, graphBudget)
	}
	res, err := x.evaluate(ctx, &q, req, base)
	if err != nil {
		if graphBudget > 0 && errors.Is(err, sparql.ErrTooManySolutions) {
			return httpErr(http.StatusUnprocessableEntity,
				fmt.Errorf("%w: building this graph took more than %d solutions, the budget WithMaxResultRows(%d) allows a CONSTRUCT or DESCRIBE; narrow the query, or set WithMaxSolutions to choose the budget",
					ErrTooManyRows, graphBudget, maxRows))
		}
		return err
	}

	switch res.Type {
	case "CONSTRUCT", "DESCRIBE":
		n := 0
		if res.Graph != nil {
			var err error
			if n, err = res.Graph.Len(ctx); err != nil {
				return httpErrf(http.StatusInternalServerError, "query result cannot be read: %v", err)
			}
		}
		x.rows = n
		if maxRows > 0 && n > maxRows {
			return tooManyRows(maxRows, "triples")
		}
		g := res.Graph
		if g == nil {
			g = graph.NewGraph()
		}
		return x.writeGraph(ctx, g, rdfFmt)
	case "ASK":
		x.rows = 1
	default:
		x.rows = len(res.Bindings)
		if maxRows > 0 && x.rows > maxRows {
			return tooManyRows(maxRows, "solutions")
		}
	}
	return x.writeResult(res, resultFormat)
}

// evaluate runs q against the dataset the request selects, under the read
// lock.
func (x *exchange) evaluate(ctx context.Context, q *sparql.ParsedQuery, req *protocolRequest, base string) (*sparql.Result, error) {
	h := x.h
	if err := h.lock.rlock(ctx); err != nil {
		return nil, evalError(ctx, err)
	}
	defer h.lock.runlock()

	def, named, err := h.backend.view(ctx)
	if err != nil {
		return nil, storeError(ctx, err)
	}
	defaults, nameds := req.defaultGraphs, req.namedGraphs
	if len(defaults) == 0 && len(nameds) == 0 {
		// SPARQL 1.1 Protocol §2.1.4: without protocol parameters the dataset
		// of the query applies, and it is built out of the service's graphs.
		defaults, nameds = datasetClauses(q, base)
	}
	if len(defaults) > 0 || len(nameds) > 0 {
		def, named, err = datasetFor(ctx, def, named, defaults, nameds)
		if err != nil {
			return nil, storeError(ctx, err)
		}
		// The graph the engine gets is now the merge of the listed graphs, not
		// the service's default graph, so the default graph's IRI names a
		// graph only if the dataset lists it (datasetFor).
		ctx = sparql.WithoutDefaultGraphName(ctx)
	}
	q.NamedGraphs = named
	// The dataset is this layer's to build, not the engine's: protocol
	// parameters outrank the query's own clause (§2.1.4), and the service's
	// own default graph is addressable here as store.DefaultGraphIRI, which
	// the engine knows nothing about. Clearing the clause is what keeps the
	// engine from building the dataset a second time, out of the graphs this
	// one just replaced.
	q.DatasetClause = nil

	res, err := sparql.EvalQueryContext(ctx, def, q, nil)
	if err != nil {
		if errors.Is(err, sparql.ErrQueryCancelled) {
			return nil, evalError(ctx, err)
		}
		if errors.Is(err, sparql.ErrTooManySolutions) {
			return nil, tooManySolutions(err)
		}
		if serr := serviceError(err); serr != nil {
			return nil, serr
		}
		return nil, httpErrf(http.StatusInternalServerError, "query evaluation failed: %v", err)
	}
	if res == nil {
		return nil, httpErrf(http.StatusInternalServerError, "query evaluation returned no result")
	}
	return res, nil
}

// datasetClauses splits a query's FROM and FROM NAMED IRIs, resolving a
// relative one the query's own BASE did not resolve against the service base.
func datasetClauses(q *sparql.ParsedQuery, base string) (defaults, nameds []string) {
	for _, dc := range q.DatasetClause {
		ref := resolveRef(base, dc.IRI)
		if dc.Named {
			nameds = append(nameds, ref)
		} else {
			defaults = append(defaults, ref)
		}
	}
	return defaults, nameds
}

// datasetFor builds the RDF dataset named by protocol parameters or FROM
// clauses out of the service's graphs: the default graph is the union of the
// listed graphs, the named graphs are the listed ones. Graphs are never
// fetched from the Web; an IRI the service has no graph for contributes an
// empty graph. store.DefaultGraphIRI names the service's default graph.
func datasetFor(ctx context.Context, def *graph.Graph, named map[string]*graph.Graph, defaults, nameds []string) (*graph.Graph, map[string]*graph.Graph, error) {
	lookup := func(iri string) *graph.Graph {
		if iri == store.DefaultGraphIRI {
			return def
		}
		return named[iri]
	}

	var outDef *graph.Graph
	switch len(defaults) {
	case 0:
		outDef = graph.NewGraph()
	case 1:
		if outDef = lookup(defaults[0]); outDef == nil {
			outDef = graph.NewGraph()
		}
	default:
		outDef = graph.NewGraph()
		seen := make(map[string]bool, len(defaults))
		n := 0
		for _, iri := range defaults {
			g := lookup(iri)
			if g == nil || seen[iri] {
				continue
			}
			seen[iri] = true
			for t, err := range g.Triples(ctx, nil, nil, nil) {
				if err != nil {
					return nil, nil, err
				}
				if n++; n%1024 == 0 && ctx.Err() != nil {
					return nil, nil, ctx.Err()
				}
				if err := outDef.Add(ctx, t.Subject, t.Predicate, t.Object); err != nil {
					return nil, nil, err
				}
			}
		}
	}

	outNamed := make(map[string]*graph.Graph, len(nameds))
	for _, iri := range nameds {
		if g := lookup(iri); g != nil {
			outNamed[iri] = g
		}
	}
	return outDef, outNamed, nil
}

// writeResult writes a SELECT or ASK result. results.Write checks every value
// before writing the first byte, so an encoding failure is still reported
// with a proper status; after that only the connection can fail.
func (x *exchange) writeResult(res *sparql.Result, f results.Format) error {
	hdr := x.w.Header()
	hdr.Set("Content-Type", f.ContentType())
	if x.r.Method == http.MethodHead {
		x.w.WriteHeader(http.StatusOK)
		return nil
	}
	err := results.Write(x.w, f, res)
	if err == nil {
		return nil
	}
	if !x.w.wroteHeader {
		hdr.Del("Content-Type")
		return httpErrf(http.StatusInternalServerError,
			"the result cannot be written as %s: %v (request another format with the Accept header)", f.MediaType(), err)
	}
	// Written partly: the client is gone or the connection broke.
	return err
}

// writeGraph serializes g in full before sending anything, so a serializer
// error is reported with a proper status and the response has a
// Content-Length.
func (x *exchange) writeGraph(ctx context.Context, g *graph.Graph, f *rdfFormat) error {
	var buf bytes.Buffer
	if err := f.serialize(ctx, g, &buf); err != nil {
		if ctx.Err() != nil {
			return evalError(ctx, err)
		}
		return httpErrf(http.StatusInternalServerError,
			"the graph cannot be written as %s: %v (request another format with the Accept header)", f.mediaType, err)
	}
	hdr := x.w.Header()
	hdr.Set("Content-Type", f.contentType)
	hdr.Set("Content-Length", strconv.Itoa(buf.Len()))
	x.w.WriteHeader(http.StatusOK)
	if x.r.Method == http.MethodHead {
		return nil
	}
	_, err := x.w.Write(buf.Bytes())
	return err
}

func notAcceptable(accept string, offered []string) error {
	return httpErrf(http.StatusNotAcceptable, "none of the media types in Accept: %q can carry this result; available: %s",
		accept, strings.Join(offered, ", "))
}

func tooManyRows(limit int, what string) error {
	return httpErr(http.StatusUnprocessableEntity,
		fmt.Errorf("%w: the result has more than %d %s; add a LIMIT or narrow the query (the limit is set with WithMaxResultRows)",
			ErrTooManyRows, limit, what))
}

// serviceError maps the errors of a SERVICE clause to a status, or returns nil
// for any other error. A query that uses SERVICE on an endpoint without a
// handler is a request this server does not implement (501, naming the
// option); an endpoint variable that is unbound is the client's mistake (400);
// a handler that fails is a bad gateway (502).
func serviceError(err error) error {
	switch {
	case errors.Is(err, sparql.ErrServiceUnsupported):
		return httpErr(http.StatusNotImplemented,
			fmt.Errorf("SERVICE is disabled on this endpoint (the server enables it with WithServiceHandler); use SERVICE SILENT or remove the clause: %w", err))
	case errors.Is(err, sparql.ErrServiceEndpoint):
		return httpErr(http.StatusBadRequest, err)
	case errors.Is(err, sparql.ErrServiceFailed):
		return httpErr(http.StatusBadGateway, err)
	}
	return nil
}

// graphSolutionsPerTriple is how many solutions a CONSTRUCT or DESCRIBE may
// build per triple WithMaxResultRows allows, when WithMaxSolutions is not
// set. Solutions often repeat triples (every ?x of a team gives the team's
// one triple), so the factor is generous; going over it is a 422, never a
// truncated graph.
const graphSolutionsPerTriple = 64

// graphSolutionBudget is the WithMaxSolutions budget a CONSTRUCT or DESCRIBE
// gets from WithMaxResultRows(maxRows) alone.
func graphSolutionBudget(maxRows int) int {
	if maxRows > math.MaxInt/graphSolutionsPerTriple {
		return math.MaxInt
	}
	return maxRows * graphSolutionsPerTriple
}

func tooManySolutions(err error) error {
	return httpErr(http.StatusUnprocessableEntity,
		fmt.Errorf("%w; narrow the query (the limit is set with WithMaxSolutions)", err))
}

func mediaTypesOf(fs []results.Format) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.MediaType()
	}
	return out
}

func rdfMediaTypes() []string {
	out := make([]string, len(rdfFormats))
	for i, f := range rdfFormats {
		out[i] = f.mediaType
	}
	return out
}

// storeError maps an error from reading the backing store to an HTTP error:
// a deadline or cancellation as evalError does, anything else a 500 that
// carries the store's message.
func storeError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return evalError(ctx, err)
	}
	var he *HTTPError
	if errors.As(err, &he) {
		return err
	}
	return httpErrf(http.StatusInternalServerError, "the store failed: %v", err)
}
