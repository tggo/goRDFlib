package shacl

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/tggo/goRDFlib/graph"
	"github.com/tggo/goRDFlib/sparql"
	"github.com/tggo/goRDFlib/term"
)

// wellKnownPrefixes are automatically available in SHACL SPARQL queries.
var wellKnownPrefixes = []struct{ prefix, ns string }{
	{"rdf", RDF},
	{"rdfs", RDFS},
	{"xsd", XSD},
	{"owl", OWL},
	{"sh", SH},
}

// addWellKnownPrefixes prepends missing well-known PREFIX declarations to a query.
func addWellKnownPrefixes(query string) string {
	upper := strings.ToUpper(query)
	var sb strings.Builder
	for _, wk := range wellKnownPrefixes {
		// Check if PREFIX <name>: is already declared (case-insensitive)
		needle := "PREFIX " + strings.ToUpper(wk.prefix) + ":"
		if !strings.Contains(upper, needle) {
			// Only add if the prefix is actually used in the query
			if strings.Contains(query, wk.prefix+":") {
				sb.WriteString("PREFIX ")
				sb.WriteString(wk.prefix)
				sb.WriteString(": <")
				sb.WriteString(wk.ns)
				sb.WriteString(">\n")
			}
		}
	}
	if sb.Len() == 0 {
		return query
	}
	sb.WriteString(query)
	return sb.String()
}

// parsedQueries caches the parsed form of the SPARQL queries of the shapes
// graphs (the sh:select, sh:ask and sh:construct of constraints, constraint
// components, targets and rules, and the query of a SHACL-AF function when it is
// checked on loading), keyed by their text. A constraint's query text is the same for every focus
// node, since every pre-bound variable is an initial binding rather than text
// (see preBindTerm), so without the cache the same query was parsed once per
// focus node. A stored query is never modified: each use gets a shallow copy
// whose top-level fields (NamedGraphs) it may set. Queries that bind SHACL
// functions are not cached, because BindContextFunctions writes into the
// expression tree. The cache is bounded: once full it is emptied.
var parsedQueries = struct {
	sync.RWMutex
	m map[string]*sparql.ParsedQuery
}{m: map[string]*sparql.ParsedQuery{}}

const maxParsedQueries = 4096

// parseShapesQuery is sparql.Parse with the SHACL fix-ups (well-known
// prefixes, syntax fixes, pre-binding into subqueries, the data graph as the
// dataset), cached unless cacheable is false.
func parseShapesQuery(query string, cacheable bool) (*sparql.ParsedQuery, error) {
	if cacheable {
		parsedQueries.RLock()
		pq, ok := parsedQueries.m[query]
		parsedQueries.RUnlock()
		if ok {
			cp := *pq
			return &cp, nil
		}
	}
	pq, err := sparql.Parse(fixSPARQLSyntax(addWellKnownPrefixes(query)))
	if err != nil {
		return nil, err
	}
	pq.PreBindSubqueries = true // SHACL pre-binding substitutes into subqueries
	useDataGraphAsDataset(pq)
	if !cacheable {
		return pq, nil
	}
	parsedQueries.Lock()
	if len(parsedQueries.m) >= maxParsedQueries {
		parsedQueries.m = map[string]*sparql.ParsedQuery{}
	}
	parsedQueries.m[query] = pq
	parsedQueries.Unlock()
	cp := *pq
	return &cp, nil
}

// executeSPARQL runs a SPARQL SELECT query against the underlying graph.Graph
// with ctx, which reaches its store and stops the query (see cancel.go),
// returning result bindings converted to shacl Terms.
// funcs binds SHACL functions declared by the shapes graph for the duration of
// this query; it is nil unless SHACL-AF is enabled.
func executeSPARQL(ctx context.Context, g *Graph, query string, initBindings map[string]term.Term, namedGraphs map[string]*graph.Graph, funcs map[string]sparql.ContextFunction) ([]map[string]Term, error) {
	rows, _, err := executeSPARQLVars(ctx, g, query, initBindings, namedGraphs, funcs)
	return rows, err
}

// executeSPARQLVars is executeSPARQL that also returns the projected variables
// in query order. A row is a Go map, so which column a caller means must come
// from here, never from ranging over the row.
func executeSPARQLVars(ctx context.Context, g *Graph, query string, initBindings map[string]term.Term, namedGraphs map[string]*graph.Graph, funcs map[string]sparql.ContextFunction) ([]map[string]Term, []string, error) {
	pq, err := parseShapesQuery(query, len(funcs) == 0)
	if err != nil {
		return nil, nil, err
	}
	if namedGraphs != nil {
		pq.NamedGraphs = namedGraphs
	}
	pq.BindContextFunctions(funcs)
	rg, err := rdfOf(ctx, g)
	if err != nil {
		return nil, nil, err
	}
	result, err := sparql.EvalQueryContext(ctx, rg, pq, initBindings)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrQueryFailed, err)
	}
	rows := make([]map[string]Term, 0, len(result.Bindings))
	for _, row := range result.Bindings {
		converted := make(map[string]Term, len(row))
		for k, v := range row {
			converted[k] = fromRDFLib(v)
		}
		rows = append(rows, converted)
	}
	return rows, result.Vars, nil
}

// fixSPARQLSyntax applies minor syntax fixes to SPARQL queries from SHACL constraints.
// Some SHACL test queries use syntax (like trailing . after BIND) that our parser
// doesn't accept but is technically valid per the SPARQL grammar.
func fixSPARQLSyntax(query string) string {
	// Remove trailing . after ) before } or another non-triple pattern
	// Pattern: ")" whitespace "." whitespace "}"
	var sb strings.Builder
	sb.Grow(len(query))
	for i := 0; i < len(query); i++ {
		if query[i] == '.' {
			// Check if this dot follows a ) (with optional whitespace) and precedes } (with optional whitespace)
			// Look back for )
			j := i - 1
			for j >= 0 && (query[j] == ' ' || query[j] == '\t' || query[j] == '\n' || query[j] == '\r') {
				j--
			}
			if j >= 0 && query[j] == ')' {
				// Look forward for }
				k := i + 1
				for k < len(query) && (query[k] == ' ' || query[k] == '\t' || query[k] == '\n' || query[k] == '\r') {
					k++
				}
				if k < len(query) && query[k] == '}' {
					continue // skip this dot
				}
			}
		}
		sb.WriteByte(query[i])
	}
	return sb.String()
}

// useDataGraphAsDataset pins the dataset of a query that came out of a shapes
// graph. SHACL evaluates sh:select, sh:ask and sh:construct against the data
// graph; the shapes graph has no way to supply the graphs a FROM or FROM NAMED
// clause would name, so the engine would reject such a query with
// ErrUnknownGraph. Every release before the engine honored the clause ignored
// it here, and that is still the right answer for a shapes query.
func useDataGraphAsDataset(pq *sparql.ParsedQuery) {
	pq.DatasetClause = nil
}

// executeSPARQLAsk runs a SPARQL ASK query against the underlying graph.Graph.
// funcs carries SHACL functions as in executeSPARQL.
func executeSPARQLAsk(ctx context.Context, g *Graph, query string, initBindings map[string]term.Term, namedGraphs map[string]*graph.Graph, funcs map[string]sparql.ContextFunction) (bool, error) {
	pq, err := parseShapesQuery(query, len(funcs) == 0)
	if err != nil {
		return false, err
	}
	if namedGraphs != nil {
		pq.NamedGraphs = namedGraphs
	}
	pq.BindContextFunctions(funcs)
	rg, err := rdfOf(ctx, g)
	if err != nil {
		return false, err
	}
	result, err := sparql.EvalQueryContext(ctx, rg, pq, initBindings)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrQueryFailed, err)
	}
	return result.AskResult, nil
}

// executeSPARQLConstruct runs a SPARQL CONSTRUCT query and returns the triples
// it builds. funcs carries SHACL functions as in executeSPARQL.
//
// It is used for SHACL-AF's sh:construct rules, where the constructed triples
// are added to the data graph rather than returned to a caller.
func executeSPARQLConstruct(ctx context.Context, g *Graph, query string, initBindings map[string]term.Term, funcs map[string]sparql.ContextFunction) ([]Triple, error) {
	pq, err := parseShapesQuery(query, len(funcs) == 0)
	if err != nil {
		return nil, err
	}
	pq.BindContextFunctions(funcs)
	rg, err := rdfOf(ctx, g)
	if err != nil {
		return nil, err
	}
	result, err := sparql.EvalQueryContext(ctx, rg, pq, initBindings)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrQueryFailed, err)
	}
	if result.Graph == nil {
		return nil, nil
	}
	var out []Triple
	for t, err := range result.Graph.Triples(ctx, nil, nil, nil) {
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrQueryFailed, err)
		}
		out = append(out, Triple{
			Subject:   fromRDFLib(t.Subject),
			Predicate: fromRDFLib(t.Predicate),
			Object:    fromRDFLib(t.Object),
		})
	}
	return out, nil
}

// resolvePrefixes builds the SPARQL PREFIX preamble of the query that node
// carries. It reads the sh:prefixes of node itself and walks
// sh:prefixes → sh:declare → sh:prefix/sh:namespace from each of its values
// (SHACL §5.2.1).
//
// The prefixes the shapes file itself declares are emitted first, as a
// fallback. A shapes graph commonly writes sh:prefixes pointing at its own
// ontology node and relies on the file's @prefix directives for the rest — the
// DASH suite does exactly that — and without the fallback those prefixed names
// do not resolve. Explicit sh:declare values come last so they win, SPARQL
// taking the last declaration of a repeated prefix label.
// When node has no sh:prefixes, collectDefaultPrefixes is used instead.
func resolvePrefixes(g *Graph, node Term) string {
	var sb strings.Builder
	writeGraphPrefixes(g, &sb)
	seen := make(map[string]bool)
	values := g.Objects(node, IRI(SH+"prefixes"))
	if len(values) == 0 {
		collectDefaultPrefixes(g, &sb, seen)
	}
	visited := make(map[string]bool)
	for _, v := range values {
		collectPrefixes(g, v, &sb, seen, visited)
	}
	return sb.String()
}

// writeGraphPrefixes emits the prefix bindings the graph's source document
// declared, in a stable order.
func writeGraphPrefixes(g *Graph, sb *strings.Builder) {
	if g == nil {
		return
	}
	type binding struct{ prefix, ns string }
	var bindings []binding
	for _, nb := range g.namespaces() {
		prefix, ns := nb.Prefix, nb.Namespace
		if prefix == "" {
			// The empty prefix is legal in SPARQL, but a shapes file that
			// declares one rarely uses it in a query; emitting it risks
			// shadowing nothing useful, so it is skipped.
			continue
		}
		bindings = append(bindings, binding{prefix, ns.Value()})
	}
	sort.Slice(bindings, func(i, j int) bool { return bindings[i].prefix < bindings[j].prefix })
	for _, b := range bindings {
		sb.WriteString("PREFIX ")
		sb.WriteString(b.prefix)
		sb.WriteString(": <")
		sb.WriteString(b.ns)
		sb.WriteString(">\n")
	}
}

func collectPrefixes(g *Graph, node Term, sb *strings.Builder, seen, visited map[string]bool) {
	key := node.TermKey()
	if visited[key] {
		return
	}
	visited[key] = true

	// sh:prefixes/(^owl:versionIRI)?/(owl:imports/(^owl:versionIRI)?)*/sh:declare
	// (SHACL-SPARQL 1.2, prefix declarations): a graph may be named by its
	// owl:versionIRI, both directly and as an import. The version IRI is
	// followed back to the graph IRI before declarations are read.
	for _, ontology := range g.Subjects(IRI("http://www.w3.org/2002/07/owl#versionIRI"), node) {
		collectPrefixes(g, ontology, sb, seen, visited)
	}
	writeDeclared(g, node, sb, seen)

	// Follow owl:imports
	owlImports := IRI("http://www.w3.org/2002/07/owl#imports")
	for _, imp := range g.Objects(node, owlImports) {
		collectPrefixes(g, imp, sb, seen, visited)
	}
}

// collectDefaultPrefixes emits the declarations of a query that has no
// sh:prefixes: the sh:declare values of the SHACL instances of owl:Ontology,
// sh:DataGraph, sh:ShapesGraph and sh:RulesGraph in the shapes graph.
// A declaration hanging off any other node is not used.
func collectDefaultPrefixes(g *Graph, sb *strings.Builder, seen map[string]bool) {
	typePred := IRI(RDFType)
	var holders []Term
	have := make(map[string]bool)
	for _, class := range []string{
		"http://www.w3.org/2002/07/owl#Ontology",
		SH + "DataGraph", SH + "ShapesGraph", SH + "RulesGraph",
	} {
		for _, n := range g.Subjects(typePred, IRI(class)) {
			if k := n.TermKey(); !have[k] {
				have[k] = true
				holders = append(holders, n)
			}
		}
	}
	sort.Slice(holders, func(i, j int) bool { return holders[i].TermKey() < holders[j].TermKey() })
	for _, h := range holders {
		writeDeclared(g, h, sb, seen)
	}
}

// writeDeclared writes a PREFIX line for each sh:declare of node whose prefix
// is not written yet.
func writeDeclared(g *Graph, node Term, sb *strings.Builder, seen map[string]bool) {
	declarePred := IRI(SH + "declare")
	prefixPred := IRI(SH + "prefix")
	namespacePred := IRI(SH + "namespace")

	for _, decl := range g.Objects(node, declarePred) {
		prefixes := g.Objects(decl, prefixPred)
		namespaces := g.Objects(decl, namespacePred)
		if len(prefixes) > 0 && len(namespaces) > 0 {
			prefix := prefixes[0].Value()
			ns := namespaces[0].Value()
			if !seen[prefix] {
				seen[prefix] = true
				sb.WriteString("PREFIX ")
				sb.WriteString(prefix)
				sb.WriteString(": <")
				sb.WriteString(ns)
				sb.WriteString(">\n")
			}
		}
	}
}

// normalizeDollarVars replaces $varName with ?varName in a SPARQL query,
// since $ and ? are interchangeable in SPARQL but our parser only supports ?.
//
// It leaves alone what is not a variable: IRI references (<http://x/$a>),
// string literals in all four quote forms (an escaped quote or backslash does
// not end one), and comments.
func normalizeDollarVars(query string) string {
	var sb strings.Builder
	sb.Grow(len(query))
	for i := 0; i < len(query); i++ {
		c := query[i]
		switch {
		case c == '"' || c == '\'':
			end := stringLiteralEnd(query, i)
			sb.WriteString(query[i:end])
			i = end - 1
		case c == '<':
			if end := iriRefEnd(query, i); end > 0 {
				sb.WriteString(query[i:end])
				i = end - 1
			} else {
				sb.WriteByte(c)
			}
		case c == '#':
			end := strings.IndexByte(query[i:], '\n')
			if end < 0 {
				end = len(query) - i
			}
			sb.WriteString(query[i : i+end])
			i += end - 1
		case c == '$' && i+1 < len(query) && isVarStartChar(query[i+1]):
			sb.WriteByte('?')
		default:
			sb.WriteByte(c)
		}
	}
	return sb.String()
}

// stringLiteralEnd returns the index just past the string literal that opens at
// query[start] (single or triple quoted, with either quote), or len(query) if it
// is not closed.
func stringLiteralEnd(query string, start int) int {
	q := query[start]
	long := strings.HasPrefix(query[start:], string([]byte{q, q, q}))
	i := start + 1
	if long {
		i = start + 3
	}
	for i < len(query) {
		switch {
		case query[i] == '\\':
			i += 2
		case long && query[i] == q && strings.HasPrefix(query[i:], string([]byte{q, q, q})):
			return i + 3
		case !long && query[i] == q:
			return i + 1
		default:
			i++
		}
	}
	return len(query)
}

// iriRefEnd returns the index just past the IRIREF that opens at query[start],
// or 0 if what follows '<' is not one (then '<' is the less-than operator). An
// IRIREF holds no whitespace and none of < " { } | ^ ` \ (SPARQL grammar [139]).
func iriRefEnd(query string, start int) int {
	for i := start + 1; i < len(query); i++ {
		switch query[i] {
		case '>':
			return i + 1
		case '<', '"', '{', '}', '|', '^', '`', '\\', ' ', '\t', '\n', '\r':
			return 0
		}
	}
	return 0
}

func isVarStartChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isVarChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

// preBindTerm registers a pre-bound SHACL variable, choosing the correct
// mechanism for its term kind. IRI and literal values go into textual
// bindings (spliced into the query text). Blank-node values go into initial
// bindings (real solution pre-binding) because a blank node label in SPARQL
// query text is a fresh, query-scoped node rather than a reference to a
// specific data-graph node (SPARQL 1.1 §4.1.4); textual substitution of a
// blank node therefore cannot scope a triple pattern to that focus node.
//
// Every kind is bound that way, not only blank nodes: an IRI or literal
// written into the text of a sub-SELECT's projection or GROUP BY is not
// SPARQL, which made the whole constraint fail to parse (#55).
func preBindTerm(_ map[string]string, initial map[string]term.Term, name string, t Term) {
	initial[name] = toTerm(t)
}

// termToSPARQL converts a shacl Term to a SPARQL term string suitable for
// textual substitution into a query (e.g. <http://example.org/> or "hello"@en).
func termToSPARQL(t Term) string {
	switch t.Kind() {
	case TermIRI:
		return "<" + t.Value() + ">"
	case TermLiteral:
		escaped := strings.ReplaceAll(t.Value(), `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		s := `"` + escaped + `"`
		if t.Language() != "" {
			s += "@" + t.Language()
		} else if t.Datatype() != "" && t.Datatype() != XSD+"string" {
			s += "^^<" + t.Datatype() + ">"
		}
		return s
	case TermBlankNode:
		return "_:" + t.Value()
	}
	return `""`
}

// preBindQuery substitutes ?varName occurrences in a SPARQL query with the
// given SPARQL term representation. In the SELECT clause, bound variables are
// simply removed (since their values are known). In the rest of the query,
// they are replaced with the actual term value.
func preBindQuery(query string, bindings map[string]string) string {
	// Replace bound(?var) with true for all pre-bound variables, since they
	// are always bound. After textual substitution, bound(<iri>) would
	// incorrectly evaluate to false.
	for varName := range bindings {
		query = replaceBoundCheck(query, "?"+varName)
		query = replaceBoundCheck(query, "$"+varName)
	}

	// SHACL uses $var syntax as well as ?var; normalize $var to ?var first
	for varName := range bindings {
		query = replaceVar(query, "$"+varName, "?"+varName)
	}

	// Find the WHERE keyword to split SELECT clause from body
	upper := strings.ToUpper(query)
	whereIdx := -1
	for i := 0; i < len(upper)-5; i++ {
		if upper[i:i+5] == "WHERE" && (i == 0 || !isVarChar(upper[i-1])) && (i+5 >= len(upper) || !isVarChar(upper[i+5])) {
			whereIdx = i
			break
		}
	}

	if whereIdx == -1 {
		// No WHERE found, substitute everywhere
		for varName, value := range bindings {
			query = replaceVar(query, "?"+varName, value)
		}
		return query
	}

	selectPart := query[:whereIdx]
	bodyPart := query[whereIdx:]

	// In SELECT clause: remove bound variables (they'd become IRIs which break parsing)
	for varName := range bindings {
		selectPart = removeVarFromSelect(selectPart, "?"+varName)
	}

	// If SELECT clause has no remaining variables, use SELECT *
	selectUpper := strings.ToUpper(strings.TrimSpace(selectPart))
	if strings.HasSuffix(selectUpper, "SELECT") || strings.HasSuffix(selectUpper, "SELECT DISTINCT") {
		if strings.HasSuffix(selectUpper, "DISTINCT") {
			selectPart = strings.TrimSpace(selectPart) + " * "
		} else {
			selectPart = strings.TrimSpace(selectPart) + " * "
		}
	}

	// In body: substitute with actual values
	for varName, value := range bindings {
		bodyPart = replaceVar(bodyPart, "?"+varName, value)
	}

	return selectPart + bodyPart
}

// removeVarFromSelect removes a variable token from a SELECT clause.
func removeVarFromSelect(selectClause, varToken string) string {
	var sb strings.Builder
	sb.Grow(len(selectClause))
	for i := 0; i < len(selectClause); {
		if i+len(varToken) <= len(selectClause) && selectClause[i:i+len(varToken)] == varToken {
			end := i + len(varToken)
			if end >= len(selectClause) || !isVarChar(selectClause[end]) {
				// Skip the variable and any trailing whitespace
				i = end
				for i < len(selectClause) && (selectClause[i] == ' ' || selectClause[i] == '\t') {
					i++
				}
				continue
			}
		}
		sb.WriteByte(selectClause[i])
		i++
	}
	return sb.String()
}

// replaceVar replaces occurrences of a variable (like ?this) in a SPARQL query,
// being careful to only replace when followed by a non-alphanumeric character.
func replaceVar(query, varToken, replacement string) string {
	var sb strings.Builder
	sb.Grow(len(query))
	for i := 0; i < len(query); {
		if i+len(varToken) <= len(query) && query[i:i+len(varToken)] == varToken {
			end := i + len(varToken)
			if end >= len(query) || !isVarChar(query[end]) {
				sb.WriteString(replacement)
				i = end
				continue
			}
		}
		sb.WriteByte(query[i])
		i++
	}
	return sb.String()
}

// replaceBoundCheck replaces "bound(?var)" with "true" in a SPARQL query,
// handling optional whitespace inside the parentheses. This is needed because
// after textual substitution of pre-bound variables, bound(<iri>) would
// incorrectly evaluate to false.
func replaceBoundCheck(query, varToken string) string {
	var sb strings.Builder
	sb.Grow(len(query))
	lower := strings.ToLower(query)
	for i := 0; i < len(query); {
		// Look for "bound" keyword (case-insensitive)
		if i+5 <= len(query) && lower[i:i+5] == "bound" {
			// Check it's not part of a longer identifier
			if i > 0 && isVarChar(query[i-1]) {
				sb.WriteByte(query[i])
				i++
				continue
			}
			// Skip whitespace after "bound"
			j := i + 5
			for j < len(query) && (query[j] == ' ' || query[j] == '\t') {
				j++
			}
			if j < len(query) && query[j] == '(' {
				// Skip whitespace after '('
				k := j + 1
				for k < len(query) && (query[k] == ' ' || query[k] == '\t') {
					k++
				}
				// Check if varToken follows
				if k+len(varToken) <= len(query) && query[k:k+len(varToken)] == varToken {
					end := k + len(varToken)
					// Must not be followed by a var char (to avoid partial match)
					if end >= len(query) || !isVarChar(query[end]) {
						// Skip whitespace before ')'
						for end < len(query) && (query[end] == ' ' || query[end] == '\t') {
							end++
						}
						if end < len(query) && query[end] == ')' {
							// Replace entire bound(?var) with true
							sb.WriteString("true")
							i = end + 1
							continue
						}
					}
				}
			}
		}
		sb.WriteByte(query[i])
		i++
	}
	return sb.String()
}

// localName extracts the local name from an IRI (after last # or /).
func localName(iri string) string {
	for i := len(iri) - 1; i >= 0; i-- {
		if iri[i] == '#' || iri[i] == '/' {
			return iri[i+1:]
		}
	}
	return iri
}
