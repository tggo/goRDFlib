package sparql

import (
	"fmt"

	"github.com/tggo/goRDFlib/internal/iri"
)

// Parse parses a SPARQL query string.
// Ported from: rdflib.plugins.sparql.parser.parseQuery
func Parse(input string) (*ParsedQuery, error) {
	p := &sparqlParser{
		input:    input,
		pos:      0,
		prefixes: make(map[string]string),
	}
	q, err := p.parse()
	if p.tooDeep != nil {
		return nil, p.tooDeep
	}
	if err == nil {
		// Anything left is not part of the query. A solution modifier the
		// parser stopped at (ORDER BY (?a)*2 LIMIT 1) used to be dropped,
		// with every modifier after it.
		if p.skipWS(); p.pos < len(p.input) {
			err = p.errorf("unexpected %q after the query", snippet(p.input[p.pos:]))
		}
	}
	if p.undeclaredPrefix != nil { // the likelier cause of any later error
		return nil, p.undeclaredPrefix
	}
	if err == nil && p.badSyntax != nil {
		return nil, p.badSyntax
	}
	if err == nil {
		blankLabelsInQuery(q)
	}
	return q, err
}

// ParseUpdate parses a SPARQL Update request string.
func ParseUpdate(input string) (*ParsedUpdate, error) {
	p := &sparqlParser{
		input:    input,
		pos:      0,
		prefixes: make(map[string]string),
	}
	u, err := p.parseUpdate()
	if p.tooDeep != nil {
		return nil, p.tooDeep
	}
	if p.undeclaredPrefix != nil { // the likelier cause of any later error
		return nil, p.undeclaredPrefix
	}
	if err == nil && p.badSyntax != nil {
		return nil, p.badSyntax
	}
	if err == nil {
		for _, op := range u.Operations {
			if m, ok := op.(*ModifyOp); ok {
				blankLabelsToVars(m.Where)
			}
		}
	}
	return u, err
}

type sparqlParser struct {
	input string
	pos   int
	// depth is the current nesting of groups, expressions, paths, blank
	// node lists, collections and triple terms (enter/leave); tooDeep is
	// set once it exceeds maxParseDepth.
	depth    int
	tooDeep  error
	prefixes map[string]string
	// base is the prologue's BASE, inherited by every sub-SELECT (issue #74).
	base            string
	bnodeCount      int
	dotAfterTriples bool           // the last triples block ended with '.'
	bgpSeq          int            // last basic graph pattern id (nextBGP)
	bgpLabels       map[string]int // blank-node label -> the BGP that used it
	reifierTriples  []Triple       // pending rdf:reifies triples from reified triple syntax
	tripleTermError error          // deferred error from triple term validation
	// undeclaredPrefix is the first prefixed name whose prefix the prologue
	// did not declare (SPARQL 1.1 §4.1.1: a query error). It is deferred
	// because the term readers return strings, not errors; Parse and
	// ParseUpdate report it once parsing has otherwise succeeded.
	undeclaredPrefix error
	// badSyntax is the first lexical error the term readers cannot return (a
	// ? or $ with no name, a variable position holding something else, a bare
	// word where a term belongs); deferred like undeclaredPrefix, reported
	// when parsing has otherwise succeeded.
	badSyntax error
}

func (p *sparqlParser) parse() (*ParsedQuery, error) {
	q := &ParsedQuery{
		Limit:    -1,
		Prefixes: p.prefixes,
	}

	// Prologue: PREFIX, BASE, VERSION
	for {
		p.skipWS()
		if p.matchKeywordCI("PREFIX") {
			p.pos += 6
			p.skipWS()
			prefix := p.readUntil(':')
			// Validate prefix: must start with letter or be empty
			if prefix != "" && !((prefix[0] >= 'a' && prefix[0] <= 'z') || (prefix[0] >= 'A' && prefix[0] <= 'Z') || (prefix[0] >= 0x80 && validPNRunes(prefix))) {
				return nil, p.errorf("invalid prefix name: %q", prefix)
			}
			p.pos++ // skip ':'
			p.skipWS()
			p.prefixes[prefix] = resolveNamespace(q.BaseURI, p.readIRIRef())
			continue
		}
		if p.matchKeywordCI("BASE") {
			p.pos += 4
			p.skipWS()
			q.BaseURI = p.readIRIRef()
			p.base = q.BaseURI
			continue
		}
		if p.matchKeywordCI("VERSION") {
			if err := p.parseVersion(); err != nil {
				return nil, err
			}
			continue
		}
		break
	}

	p.skipWS()

	// Query form
	if p.matchKeywordCI("SELECT") {
		p.pos += 6
		q.Type = "SELECT"
		if err := p.parseSelect(q); err != nil {
			return nil, err
		}
	} else if p.matchKeywordCI("ASK") {
		p.pos += 3
		q.Type = "ASK"
	} else if p.matchKeywordCI("CONSTRUCT") {
		p.pos += 9
		q.Type = "CONSTRUCT"
		p.skipWS()
		// CONSTRUCT WHERE or CONSTRUCT FROM ... WHERE shorthand
		if !p.matchKeywordCI("WHERE") && !p.matchKeywordCI("FROM") {
			if err := p.parseConstruct(q); err != nil {
				return nil, err
			}
		}
	} else if p.matchKeywordCI("DESCRIBE") {
		p.pos += 8
		q.Type = "DESCRIBE"
		if err := p.parseDescribeTargets(q); err != nil {
			return nil, err
		}
	} else {
		return nil, p.errorf("expected SELECT, ASK, CONSTRUCT, or DESCRIBE")
	}

	// FROM / FROM NAMED dataset clauses
	for {
		p.skipWS()
		if !p.matchKeywordCI("FROM") {
			break
		}
		p.pos += 4
		p.skipWS()
		named := false
		if p.matchKeywordCI("NAMED") {
			p.pos += 5
			named = true
			p.skipWS()
		}
		iriTerm := p.readTermOrVar()
		q.DatasetClause = append(q.DatasetClause, DatasetClause{
			IRI:   p.datasetIRI(iriTerm, q.BaseURI),
			Named: named,
		})
	}

	// WHERE clause (optional for DESCRIBE: DescribeQuery ::= ... WhereClause?)
	p.skipWS()
	if q.Type == "DESCRIBE" && !p.matchKeywordCI("WHERE") && (p.pos >= len(p.input) || p.input[p.pos] != '{') {
		q.Where = &BGP{}
		if err := p.parseSolutionModifiers(q); err != nil {
			return nil, err
		}
		havingAsFilter(q)
		return q, nil
	}
	if p.matchKeywordCI("WHERE") {
		p.pos += 5
	}
	p.skipWS()

	pattern, err := p.parseGroupGraphPattern()
	if err != nil {
		return nil, err
	}
	q.Where = pattern

	// Solution modifiers
	if err := p.parseSolutionModifiers(q); err != nil {
		return nil, err
	}

	// Validate BIND scope
	if err := validateBindScope(q.Where); err != nil {
		return nil, err
	}

	// Validate CONSTRUCT WHERE shorthand: only simple BGPs allowed
	if q.Type == "CONSTRUCT" && len(q.Construct) == 0 {
		if err := validateConstructWhere(q.Where); err != nil {
			return nil, err
		}
	}

	// Post-query VALUES/BINDINGS clause. It is read before validation: the
	// variables it binds are in scope for the SELECT expressions.
	if err := p.parseTrailingValues(q); err != nil {
		return nil, err
	}

	// Semantic validation
	if err := p.validate(q); err != nil {
		return nil, err
	}

	return q, nil
}

// resolveNamespace resolves the IRI of a PREFIX declaration against the BASE
// declared before it (SPARQL 1.1 section 4.1.1.1: relative IRIs in a query are
// resolved against the base IRI, which includes the IRI of a PREFIX). Without
// a BASE the namespace stays as written, for the caller to resolve.
func resolveNamespace(base, ns string) string {
	if base == "" || iri.IsAbsolute(ns) {
		return ns
	}
	return iri.Resolve(base, ns)
}

// havingAsFilter makes the HAVING of a query without groups a filter of its
// WHERE pattern, which is what it is there (SPARQL 1.1 §18.2.4.2), whatever
// the query form. A HAVING with an aggregate needs a group, so it stays.
func havingAsFilter(q *ParsedQuery) {
	if q.Having == nil || q.Where == nil || len(q.GroupBy) > 0 || hasAggregates(q) {
		return
	}
	if q.Type == "CONSTRUCT" && len(q.Construct) == 0 {
		// CONSTRUCT WHERE: the template is the pattern without the filter.
		// Its blank-node labels are variables there, as everywhere in WHERE,
		// so that the template has the nodes they match. Parse does the same
		// later, for the pattern.
		q.Construct = extractTemplateFromPattern(blankLabelsToVars(q.Where))
	}
	q.Where = &FilterPattern{Pattern: q.Where, Expr: q.Having}
	q.Having = nil
}

// parseTrailingValues reads the optional VALUES (or legacy BINDINGS) clause
// after the solution modifiers of a SELECT. A query that groups keeps it in
// q.TrailingValues, to be joined with the grouped solutions (SPARQL 1.2
// §18.2.4.1); any other query joins it into the WHERE pattern, which is
// equivalent there and lets LIMIT and OFFSET apply to the joined solutions.
//
// Either way the clause comes after HAVING (§18.2.4), so a HAVING without
// groups is moved into the WHERE pattern first.
func (p *sparqlParser) parseTrailingValues(q *ParsedQuery) error {
	havingAsFilter(q)
	p.skipWS()
	switch {
	case p.matchKeywordCI("BINDINGS"):
		p.pos += 8
	case p.matchKeywordCI("VALUES"):
		p.pos += 6
	default:
		return nil
	}
	vp, err := p.parseValues()
	if err != nil {
		return err
	}
	if q.Type == "SELECT" && (len(q.GroupBy) > 0 || hasAggregates(q)) {
		q.TrailingValues = vp
	} else if q.Where == nil {
		q.Where = vp
	} else {
		q.Where = &JoinPattern{Left: q.Where, Right: vp}
	}
	return nil
}

// snippet is the start of s, for an error message.
func snippet(s string) string {
	if len(s) > 20 {
		return s[:20] + "..."
	}
	return s
}

// maxParseDepth bounds the nesting the recursive-descent parser follows. A
// Go stack overflow is fatal and cannot be recovered, and a query is often
// untrusted input (an endpoint), so FILTER((((...)))) three million deep
// must be an error, not a crash. No real query comes near it.
const maxParseDepth = 1000

// enter is called on entering a recursive production. Past maxParseDepth it
// records ErrQueryTooDeep, moves to the end of the input so every loop
// above ends, and reports false; the caller returns at once.
func (p *sparqlParser) enter() bool {
	if p.depth >= maxParseDepth {
		if p.tooDeep == nil {
			p.tooDeep = fmt.Errorf("%w: more than %d levels at pos %d", ErrQueryTooDeep, maxParseDepth, p.pos)
		}
		p.pos = len(p.input)
		return false
	}
	p.depth++
	return true
}

// leave ends a production enter admitted.
func (p *sparqlParser) leave() { p.depth-- }
