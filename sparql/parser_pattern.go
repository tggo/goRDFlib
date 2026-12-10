package sparql

import (
	"fmt"

	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/paths"
)

func (p *sparqlParser) parseGroupGraphPattern() (Pattern, error) {
	if !p.enter() {
		return nil, p.tooDeep
	}
	defer p.leave()
	p.skipWS()
	if p.pos >= len(p.input) || p.input[p.pos] != '{' {
		return nil, p.errorf("expected '{'")
	}
	p.pos++

	var result Pattern
	var currentTriples []Triple
	var deferredFilters []Expr // FILTER has whole-group scope, applied at end
	// scope identifies the basic graph pattern the next triples belong to.
	// FILTER does not end one (it is lifted out of the group); every other
	// non-triples element does, and so does a nested group.
	scope := p.nextBGP()
	// undotted is set when a triples block ended without its '.', which a
	// further triples block may not follow directly: TriplesBlock ::=
	// TriplesSameSubjectPath ( '.' TriplesBlock? )? (SPARQL 1.1 grammar [55]).
	// Any other element between them (FILTER, OPTIONAL, a group, ...) clears it.
	undotted := false

	flushTriples := func() {
		if len(currentTriples) > 0 {
			p.claimBlankLabels(currentTriples, scope)
			bgp := &BGP{Triples: currentTriples}
			currentTriples = nil
			if result == nil {
				result = bgp
			} else {
				result = &JoinPattern{Left: result, Right: bgp}
			}
		}
	}

	for {
		p.skipWS()
		if p.pos >= len(p.input) {
			return nil, p.errorf("unterminated group graph pattern")
		}
		if p.input[p.pos] == '}' {
			p.pos++
			flushTriples()
			if result == nil {
				result = &BGP{}
			}
			// Apply deferred FILTERs (whole-group scope)
			for _, fexpr := range deferredFilters {
				result = &FilterPattern{Pattern: result, Expr: fexpr}
			}
			return result, nil
		}

		// Subquery: SELECT inside group graph pattern
		if p.matchKeywordCI("SELECT") {
			flushTriples()
			scope = p.nextBGP()
			// Check for invalid empty group before subquery: { {} SELECT ... }
			if result != nil {
				if bgp, ok := result.(*BGP); ok && len(bgp.Triples) == 0 {
					return nil, p.errorf("empty group pattern before subquery is not allowed")
				}
			}
			subQ, err := p.parseSubQuery()
			if err != nil {
				return nil, err
			}
			pat := &SubqueryPattern{Query: subQ}
			if result == nil {
				result = pat
			} else {
				result = &JoinPattern{Left: result, Right: pat}
			}
			undotted = false
			continue
		}

		// OPTIONAL
		if p.matchKeywordCI("OPTIONAL") {
			p.pos += 8
			flushTriples()
			scope = p.nextBGP()
			opt, err := p.parseGroupGraphPattern()
			if err != nil {
				return nil, err
			}
			if result == nil {
				result = &BGP{}
			}
			result = &OptionalPattern{Main: result, Optional: opt}
			undotted = false
			p.skipOptionalDot()
			continue
		}

		// MINUS
		if p.matchKeywordCI("MINUS") {
			p.pos += 5
			flushTriples()
			scope = p.nextBGP()
			right, err := p.parseGroupGraphPattern()
			if err != nil {
				return nil, err
			}
			if result == nil {
				result = &BGP{}
			}
			result = &MinusPattern{Left: result, Right: right}
			undotted = false
			p.skipOptionalDot()
			continue
		}

		// UNION — look ahead after block
		if p.input[p.pos] == '{' {
			flushTriples()
			scope = p.nextBGP()
			left, err := p.parseGroupGraphPattern()
			if err != nil {
				return nil, err
			}
			p.skipWS()
			// Chain multiple UNIONs: { A } UNION { B } UNION { C } → UNION(UNION(A, B), C)
			for p.matchKeywordCI("UNION") {
				p.pos += 5
				p.skipWS()
				right, err := p.parseGroupGraphPattern()
				if err != nil {
					return nil, err
				}
				left = &UnionPattern{Left: left, Right: right}
				p.skipWS()
			}
			switch {
			case result != nil:
				result = &JoinPattern{Left: result, Right: left}
			case isFilter(left):
				// { { … FILTER … } }: the inner group's FILTER is local to
				// it. Returned bare it would be this group's outermost
				// FilterPattern, which reads as this group's own FILTER — and
				// an OPTIONAL lifts its group's own FILTERs into the LeftJoin
				// (optionalMatches). Joining it to the empty group keeps it
				// nested; the join with {} changes no solution.
				result = &JoinPattern{Left: &BGP{}, Right: left}
			default:
				result = left
			}
			undotted = false
			p.skipOptionalDot()
			continue
		}

		// FILTER (deferred — SPARQL FILTER has whole-group scope)
		if p.matchKeywordCI("FILTER") {
			p.pos += 6
			flushTriples()
			p.skipWS()
			expr, err := p.parseConstraint()
			if err != nil {
				return nil, err
			}
			deferredFilters = append(deferredFilters, expr)
			// Skip optional '.' after FILTER (per SPARQL grammar: GraphPatternNotTriples '.'?)
			undotted = false
			p.skipOptionalDot()
			continue
		}

		// BIND
		if p.matchKeywordCI("BIND") {
			bindPos := p.pos
			p.pos += 4
			flushTriples()
			scope = p.nextBGP()
			p.skipWS()
			if !p.expect('(') {
				return nil, p.errorf("expected '(' after BIND")
			}
			p.skipWS()
			expr, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			p.skipWS()
			if !p.matchKeywordCI("AS") {
				return nil, p.errorf("expected AS in BIND")
			}
			p.pos += 2
			p.skipWS()
			v := p.readVar()
			p.skipWS()
			p.expect(')')
			if result == nil {
				result = &BGP{}
			}
			result = &BindPattern{Pattern: result, Expr: expr, Var: v, pos: bindPos}
			undotted = false
			p.skipOptionalDot()
			continue
		}

		// VALUES
		if p.matchKeywordCI("VALUES") {
			p.pos += 6
			flushTriples()
			scope = p.nextBGP()
			vp, err := p.parseValues()
			if err != nil {
				return nil, err
			}
			if result == nil {
				result = vp
			} else {
				result = &JoinPattern{Left: result, Right: vp}
			}
			undotted = false
			p.skipOptionalDot()
			continue
		}

		// GRAPH clause
		if p.matchKeywordCI("GRAPH") {
			p.pos += 5
			flushTriples()
			scope = p.nextBGP()
			p.skipWS()
			graphName, err := p.readVarOrIRI("a graph name after GRAPH")
			if err != nil {
				return nil, err
			}
			p.skipWS()
			sub, err := p.parseGroupGraphPattern()
			if err != nil {
				return nil, err
			}
			gp := &GraphPattern{Name: graphName, Pattern: sub}
			if result == nil {
				result = gp
			} else {
				result = &JoinPattern{Left: result, Right: gp}
			}
			undotted = false
			p.skipOptionalDot()
			continue
		}

		// SERVICE [SILENT] VarOrIri GroupGraphPattern
		if p.matchKeywordCI("SERVICE") {
			p.pos += 7
			flushTriples()
			scope = p.nextBGP()
			p.skipWS()
			silent := false
			if p.matchKeywordCI("SILENT") {
				p.pos += 6
				silent = true
				p.skipWS()
			}
			endpoint, err := p.readVarOrIRI("a service endpoint after SERVICE")
			if err != nil {
				return nil, err
			}
			p.skipWS()
			start := p.pos
			sub, err := p.parseGroupGraphPattern()
			if err != nil {
				return nil, err
			}
			sp := &ServicePattern{Endpoint: endpoint, Silent: silent, Pattern: sub, Text: p.input[start:p.pos]}
			if result == nil {
				result = sp
			} else {
				result = &JoinPattern{Left: result, Right: sp}
			}
			undotted = false
			p.skipOptionalDot()
			continue
		}

		// Triple pattern (may include property paths in predicate)
		if undotted {
			return nil, p.errorf("expected '.' between triples blocks")
		}
		triples, err := p.parseTriplePatterns()
		if err != nil {
			return nil, err
		}
		if len(triples) == 0 {
			return nil, p.errorf("unexpected token in group graph pattern")
		}
		undotted = !p.dotAfterTriples
		currentTriples = append(currentTriples, triples...)
	}
}

func (p *sparqlParser) parseTriplePatterns() ([]Triple, error) {
	var triples []Triple
	p.skipWS()

	// Flush any pending reifier triples from readTermOrVar
	flushReifiers := func() error {
		if p.tripleTermError != nil {
			err := p.tripleTermError
			p.tripleTermError = nil
			return err
		}
		if len(p.reifierTriples) > 0 {
			triples = append(triples, p.reifierTriples...)
			p.reifierTriples = nil
		}
		return nil
	}

	// Handle [ pred obj ; ... ] or ( term1 term2 ... ) as subject
	var subj string
	if p.pos < len(p.input) && p.input[p.pos] == '[' {
		bnode, extraTriples, err := p.parseBnodePropertyListTriples()
		if err != nil {
			return nil, err
		}
		subj = bnode
		triples = append(triples, extraTriples...)
	} else if p.pos < len(p.input) && p.input[p.pos] == '(' {
		head, extraTriples, err := p.parseCollectionTriples()
		if err != nil {
			return nil, err
		}
		subj = head
		triples = append(triples, extraTriples...)
	} else {
		subj = p.readTermOrVar()
		if err := flushReifiers(); err != nil {
			return nil, err
		}
	}
	p.skipWS()

	for {
		// Try to parse predicate as property path
		pred, predPath, err := p.parsePredicateOrPath()
		if err != nil {
			return nil, err
		}
		if pred == "" && predPath == nil {
			break
		}
		p.skipWS()

		// Object list
		for {
			p.skipWS()
			var obj string
			if p.pos < len(p.input) && p.input[p.pos] == '[' {
				bnode, extraTriples, err := p.parseBnodePropertyListTriples()
				if err != nil {
					return nil, err
				}
				obj = bnode
				triples = append(triples, extraTriples...)
			} else if p.pos < len(p.input) && p.input[p.pos] == '(' {
				head, extraTriples, err := p.parseCollectionTriples()
				if err != nil {
					return nil, err
				}
				obj = head
				triples = append(triples, extraTriples...)
			} else {
				obj = p.readTermOrVar()
				if err := flushReifiers(); err != nil {
					return nil, err
				}
			}
			if obj == "" {
				return nil, p.errorf("expected object")
			}
			t := Triple{Subject: subj, Predicate: pred, Object: obj}
			if predPath != nil {
				t.PredicatePath = predPath
			}
			triples = append(triples, t)

			// Check for annotation and reifier syntax after object
			p.skipWS()
			annTriples, annErr := p.parseAnnotationsAndReifiers(subj, pred, obj, predPath)
			if annErr != nil {
				return nil, annErr
			}
			triples = append(triples, annTriples...)

			p.skipWS()
			if p.pos < len(p.input) && p.input[p.pos] == ',' {
				p.pos++
				p.skipWS()
				continue
			}
			break
		}

		p.skipWS()
		if p.pos < len(p.input) && p.input[p.pos] == ';' {
			// PropertyListNotEmpty ::= Verb ObjectList ( ';' ( Verb ObjectList )? )*
			// so ';' may repeat and may end the list, before '.', '}' or the
			// next GraphPatternNotTriples.
			for p.pos < len(p.input) && p.input[p.pos] == ';' {
				p.pos++
				p.skipWS()
			}
			if p.pos < len(p.input) && (p.input[p.pos] == '.' || p.input[p.pos] == '}' || p.input[p.pos] == '{' || p.atGroupKeyword()) {
				break
			}
			continue
		}
		break
	}

	p.skipWS()
	p.dotAfterTriples = false
	if p.pos < len(p.input) && p.input[p.pos] == '.' {
		p.pos++
		p.dotAfterTriples = true
	}
	return triples, nil
}

// skipOptionalDot consumes the '.'? that may follow a GraphPatternNotTriples
// (SPARQL 1.1 grammar [54]: GraphPatternNotTriples '.'? TriplesBlock?).
func (p *sparqlParser) skipOptionalDot() {
	p.skipWS()
	if p.pos < len(p.input) && p.input[p.pos] == '.' {
		p.pos++
	}
}

// atGroupKeyword reports whether the parser sits at a keyword that starts a
// GraphPatternNotTriples or a subquery, as opposed to a verb.
func (p *sparqlParser) atGroupKeyword() bool {
	for _, kw := range []string{"OPTIONAL", "MINUS", "FILTER", "BIND", "VALUES", "GRAPH", "SERVICE", "SELECT"} {
		if p.matchKeywordCI(kw) {
			return true
		}
	}
	return false
}

// parseAnnotationsAndReifiers parses ~ reifier and {| annotation |} syntax after an object.
// Returns additional triples generated by desugaring.
func (p *sparqlParser) parseAnnotationsAndReifiers(subj, pred, obj string, predPath paths.Path) ([]Triple, error) {
	var extra []Triple
	rdfReifies := "<http://www.w3.org/1999/02/22-rdf-syntax-ns#reifies>"
	tripleTermStr := "<<( " + subj + " " + pred + " " + obj + " )>>"

	for {
		p.skipWS()
		if p.pos >= len(p.input) {
			break
		}

		// ~ reifier
		if p.input[p.pos] == '~' {
			if predPath != nil {
				break
			}
			p.pos++
			p.skipWS()
			reifierID := p.readTermOrVar()
			extra = append(extra, Triple{
				Subject:   reifierID,
				Predicate: rdfReifies,
				Object:    tripleTermStr,
			})

			p.skipWS()
			if p.pos+1 < len(p.input) && p.input[p.pos] == '{' && p.input[p.pos+1] == '|' {
				p.pos += 2
				annTriples, err := p.parseAnnotationBlock(reifierID)
				if err != nil {
					return nil, err
				}
				extra = append(extra, annTriples...)
			}
			continue
		}

		// {| annotation |} (anonymous reifier)
		if p.pos+1 < len(p.input) && p.input[p.pos] == '{' && p.input[p.pos+1] == '|' {
			if predPath != nil {
				break
			}
			p.pos += 2
			p.bnodeCount++
			reifierID := fmt.Sprintf("?.reifier%d", p.bnodeCount)
			extra = append(extra, Triple{
				Subject:   reifierID,
				Predicate: rdfReifies,
				Object:    tripleTermStr,
			})
			annTriples, err := p.parseAnnotationBlock(reifierID)
			if err != nil {
				return nil, err
			}
			extra = append(extra, annTriples...)
			continue
		}

		break
	}
	return extra, nil
}

// parseAnnotationBlock parses the contents of {| pred obj [; pred obj]* |} and returns triples with reifierID as subject.
func (p *sparqlParser) parseAnnotationBlock(reifierID string) ([]Triple, error) {
	if !p.enter() {
		return nil, p.tooDeep
	}
	defer p.leave()
	var triples []Triple
	for {
		p.skipWS()
		if p.pos >= len(p.input) {
			break
		}
		// Check for |}
		if p.pos+1 < len(p.input) && p.input[p.pos] == '|' && p.input[p.pos+1] == '}' {
			p.pos += 2
			break
		}

		pred, predPath, err := p.parsePredicateOrPath()
		if err != nil {
			return triples, err
		}
		if pred == "" && predPath == nil {
			break
		}
		p.skipWS()

		// Object list
		for {
			p.skipWS()
			var obj string
			if p.pos < len(p.input) && p.input[p.pos] == '[' {
				bnode, extraTriples, err := p.parseBnodePropertyListTriples()
				if err != nil {
					return triples, err
				}
				obj = bnode
				triples = append(triples, extraTriples...)
			} else if p.pos < len(p.input) && p.input[p.pos] == '(' {
				head, extraTriples, err := p.parseCollectionTriples()
				if err != nil {
					return triples, err
				}
				obj = head
				triples = append(triples, extraTriples...)
			} else {
				obj = p.readTermOrVar()
				if len(p.reifierTriples) > 0 {
					triples = append(triples, p.reifierTriples...)
					p.reifierTriples = nil
				}
			}
			if obj == "" {
				break
			}
			t := Triple{Subject: reifierID, Predicate: pred, Object: obj}
			if predPath != nil {
				t.PredicatePath = predPath
			}
			triples = append(triples, t)
			p.skipWS()
			if p.pos < len(p.input) && p.input[p.pos] == ',' {
				p.pos++
				continue
			}
			break
		}
		p.skipWS()
		if p.pos < len(p.input) && p.input[p.pos] == ';' {
			p.pos++
			continue
		}
	}
	return triples, nil
}

func (p *sparqlParser) parseValues() (*ValuesPattern, error) {
	p.skipWS()
	var vars []string

	// Single var or ( var1 var2 )
	if p.pos < len(p.input) && p.input[p.pos] == '(' {
		p.pos++
		for {
			p.skipWS()
			if p.pos >= len(p.input) {
				return nil, p.errorf("unexpected end of input in VALUES variable list")
			}
			if p.input[p.pos] == ')' {
				p.pos++
				break
			}
			if p.input[p.pos] != '?' && p.input[p.pos] != '$' {
				return nil, p.errorf("expected variable in VALUES, got %c", p.input[p.pos])
			}
			vars = append(vars, p.readVar())
		}
	} else {
		vars = append(vars, p.readVar())
	}

	p.skipWS()
	if !p.expect('{') {
		return nil, p.errorf("expected '{' in VALUES")
	}

	var values [][]rdflibgo.Term
	for {
		p.skipWS()
		if p.pos >= len(p.input) {
			return nil, p.errorf("unterminated VALUES: expected '}'")
		}
		if p.input[p.pos] == '}' {
			p.pos++
			break
		}
		if p.input[p.pos] == '(' {
			p.pos++
			var row []rdflibgo.Term
			for {
				p.skipWS()
				if p.pos >= len(p.input) {
					return nil, p.errorf("unterminated VALUES row: expected ')'")
				}
				if p.input[p.pos] == ')' {
					p.pos++
					break
				}
				if p.matchKeywordCI("UNDEF") {
					p.pos += 5
					row = append(row, nil)
				} else {
					before := p.pos
					val := p.readTermValue()
					if p.tripleTermError != nil {
						return nil, p.tripleTermError
					}
					if p.pos == before {
						return nil, p.errorf("unexpected token in VALUES row")
					}
					row = append(row, val)
				}
			}
			values = append(values, row)
		} else {
			if p.matchKeywordCI("UNDEF") {
				p.pos += 5
				values = append(values, []rdflibgo.Term{nil})
			} else {
				before := p.pos
				val := p.readTermValue()
				if p.tripleTermError != nil {
					return nil, p.tripleTermError
				}
				if p.pos == before {
					return nil, p.errorf("unexpected token in VALUES")
				}
				values = append(values, []rdflibgo.Term{val})
			}
		}
	}

	// Validate: no duplicate variable names
	varSeen := make(map[string]bool, len(vars))
	for _, v := range vars {
		if varSeen[v] {
			return nil, p.errorf("duplicate variable ?%s in VALUES clause", v)
		}
		varSeen[v] = true
	}

	// Validate: each row must have the same number of values as variables
	for _, row := range values {
		if len(row) != len(vars) {
			return nil, p.errorf("wrong number of values in VALUES clause: expected %d, got %d", len(vars), len(row))
		}
	}

	return &ValuesPattern{Vars: vars, Values: values}, nil
}

func isFilter(p Pattern) bool {
	_, ok := p.(*FilterPattern)
	return ok
}
