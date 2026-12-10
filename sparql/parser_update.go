package sparql

import (
	"maps"
	"strings"

	"github.com/tggo/goRDFlib/term"
)

// convertInternalVarsToBnodes replaces internal parser-generated variables (?.reifier*, ?.bnode*, ?.coll*)
// with blank node labels (_:reifier*, etc.) for use in DATA operations where variables aren't allowed.
func convertInternalVarsToBnodes(triples []Triple) {
	mapping := make(map[string]string)
	convert := func(s string) string {
		if !strings.HasPrefix(s, "?"+internalVarMark) {
			return s
		}
		name := s[1:] // strip ?
		if strings.HasPrefix(name, ".reifier") || strings.HasPrefix(name, ".bnode") || strings.HasPrefix(name, ".coll") {
			if bn, ok := mapping[s]; ok {
				return bn
			}
			bn := "_:" + name[1:] // strip leading _
			mapping[s] = bn
			return bn
		}
		return s
	}
	for i := range triples {
		triples[i].Subject = convert(triples[i].Subject)
		triples[i].Predicate = convert(triples[i].Predicate)
		triples[i].Object = convert(triples[i].Object)
	}
}

// --- SPARQL Update parsing ---

func (p *sparqlParser) parseUpdate() (*ParsedUpdate, error) {
	u := &ParsedUpdate{
		Prefixes: p.prefixes,
	}

	var allBnodeLabels map[string]int // label → operation index

	for {
		opIndex := len(u.Operations)
		_ = opIndex

		// Prologue: PREFIX, BASE, VERSION (can appear before each operation)
		for {
			p.skipWS()
			if p.matchKeywordCI("VERSION") {
				if err := p.parseVersion(); err != nil {
					return nil, err
				}
				continue
			}
			if p.matchKeywordCI("PREFIX") {
				p.pos += 6
				p.skipWS()
				prefix := p.readUntil(':')
				if prefix != "" && !((prefix[0] >= 'a' && prefix[0] <= 'z') || (prefix[0] >= 'A' && prefix[0] <= 'Z') || (prefix[0] >= 0x80 && validPNRunes(prefix))) {
					return nil, p.errorf("invalid prefix name: %q", prefix)
				}
				p.pos++ // skip ':'
				p.skipWS()
				p.prefixes[prefix] = resolveNamespace(u.BaseURI, p.readIRIRef())
				continue
			}
			if p.matchKeywordCI("BASE") {
				p.pos += 4
				p.skipWS()
				u.BaseURI = p.readIRIRef()
				p.base = u.BaseURI
				continue
			}
			break
		}

		p.skipWS()
		if p.pos >= len(p.input) {
			break
		}

		op, err := p.parseUpdateOperation()
		if err != nil {
			return nil, err
		}
		if op != nil {
			// Check for bnode label reuse across DATA operations
			labels := collectDataBnodeLabels(op)
			if len(labels) > 0 {
				if allBnodeLabels == nil {
					allBnodeLabels = make(map[string]int)
				}
				for l := range labels {
					if prevOp, exists := allBnodeLabels[l]; exists && prevOp != opIndex {
						return nil, p.errorf("blank node label _:%s reused across operations", l)
					}
					allBnodeLabels[l] = opIndex
				}
			}
			u.Operations = append(u.Operations, op)
			u.scopes = append(u.scopes, updateScope{prefixes: maps.Clone(p.prefixes), base: p.base})
		}

		p.skipWS()
		if p.pos >= len(p.input) {
			break
		}
		if p.input[p.pos] == ';' {
			p.pos++
			// Skip consecutive semicolons (but two in a row is a syntax error per spec - we'll be lenient)
			continue
		}
		// If no semicolon and there's more input, that's an error
		if p.pos < len(p.input) {
			return nil, p.errorf("expected ';' between update operations, got %q", string(p.input[p.pos]))
		}
	}

	return u, nil
}

func (p *sparqlParser) parseUpdateOperation() (UpdateOperation, error) {
	p.skipWS()
	if p.pos >= len(p.input) {
		return nil, nil
	}

	if p.matchKeywordCI("INSERT") {
		p.pos += 6
		p.skipWS()
		if p.matchKeywordCI("DATA") {
			p.pos += 4
			return p.parseInsertData()
		}
		// INSERT { } WHERE { } (no WITH prefix)
		return p.parseModifyOp("", false, true)
	}

	if p.matchKeywordCI("DELETE") {
		p.pos += 6
		p.skipWS()
		if p.matchKeywordCI("DATA") {
			p.pos += 4
			return p.parseDeleteData()
		}
		if p.matchKeywordCI("WHERE") {
			p.pos += 5
			return p.parseDeleteWhere()
		}
		// DELETE { } [INSERT { }] WHERE { }
		return p.parseModifyOp("", true, false)
	}

	if p.matchKeywordCI("WITH") {
		p.pos += 4
		p.skipWS()
		graphIRI := p.readTermOrVar()
		// Resolve to full IRI
		if t := p.resolveTermValue(graphIRI); t != nil {
			if u, ok := t.(term.URIRef); ok {
				graphIRI = u.Value()
			}
		}
		p.skipWS()

		hasDelete := false
		hasInsert := false
		if p.matchKeywordCI("DELETE") {
			p.pos += 6
			hasDelete = true
			p.skipWS()
			if p.matchKeywordCI("WHERE") {
				// WITH <g> DELETE WHERE { }
				p.pos += 5
				return p.parseDeleteWhereWith(graphIRI)
			}
		} else if p.matchKeywordCI("INSERT") {
			p.pos += 6
			hasInsert = true
		}
		return p.parseModifyOp(graphIRI, hasDelete, hasInsert)
	}

	if p.matchKeywordCI("LOAD") {
		p.pos += 4
		return p.parseLoad()
	}
	if p.matchKeywordCI("CLEAR") {
		p.pos += 5
		return p.parseGraphMgmt("CLEAR")
	}
	if p.matchKeywordCI("DROP") {
		p.pos += 4
		return p.parseGraphMgmt("DROP")
	}
	if p.matchKeywordCI("CREATE") {
		p.pos += 6
		return p.parseCreate()
	}
	if p.matchKeywordCI("ADD") {
		p.pos += 3
		return p.parseTransfer("ADD")
	}
	if p.matchKeywordCI("MOVE") {
		p.pos += 4
		return p.parseTransfer("MOVE")
	}
	if p.matchKeywordCI("COPY") {
		p.pos += 4
		return p.parseTransfer("COPY")
	}

	return nil, p.errorf("expected UPDATE operation keyword")
}

func (p *sparqlParser) parseInsertData() (*InsertDataOp, error) {
	quads, err := p.parseQuadData(false)
	if err != nil {
		return nil, err
	}
	return &InsertDataOp{Quads: quads}, nil
}

func (p *sparqlParser) parseDeleteData() (*DeleteDataOp, error) {
	quads, err := p.parseQuadData(true)
	if err != nil {
		return nil, err
	}
	return &DeleteDataOp{Quads: quads}, nil
}

func (p *sparqlParser) parseDeleteWhere() (*DeleteWhereOp, error) {
	quads, err := p.parseQuadPattern()
	if err != nil {
		return nil, err
	}
	if err := p.rejectBlankInDeleteWhere(quads); err != nil {
		return nil, err
	}
	return &DeleteWhereOp{Quads: quads}, nil
}

// rejectBlankInDeleteWhere: blank nodes are not allowed in DELETE WHERE, with
// or without WITH (§19.8 note 8).
func (p *sparqlParser) rejectBlankInDeleteWhere(quads []QuadPattern) error {
	for _, qp := range quads {
		for _, t := range qp.Triples {
			if isTemplateBlank(t.Subject) || isTemplateBlank(t.Object) {
				return p.errorf("blank node not allowed in DELETE WHERE")
			}
		}
	}
	return nil
}

func (p *sparqlParser) parseDeleteWhereWith(graphIRI string) (*DeleteWhereOp, error) {
	quads, err := p.parseQuadPattern()
	if err != nil {
		return nil, err
	}
	if err := p.rejectBlankInDeleteWhere(quads); err != nil {
		return nil, err
	}
	// Apply WITH graph to default-graph quads
	for i := range quads {
		if quads[i].Graph == "" {
			quads[i].Graph = graphIRI
		}
	}
	return &DeleteWhereOp{Quads: quads, With: graphIRI}, nil
}

// checkDataTriples applies the rules of INSERT DATA and DELETE DATA to the
// triples of one block, inside GRAPH or not: no variable, not even inside a
// triple term; no blank node in DELETE DATA (§19.8 notes 8 and 9), and a
// triple term's subject is an IRI (SPARQL 1.2 rule [123]). Internal variables
// of [ ] and ( ) must already be blank node labels.
func (p *sparqlParser) checkDataTriples(triples []Triple, isDelete bool) error {
	which := map[bool]string{true: "DELETE", false: "INSERT"}[isDelete]
	for _, t := range triples {
		for _, term := range [3]string{t.Subject, t.Predicate, t.Object} {
			if strings.HasPrefix(term, "?") || strings.HasPrefix(term, "$") {
				return p.errorf("variable not allowed in %s DATA", which)
			}
			if strings.HasPrefix(term, "<<( ") {
				vars := map[string]bool{}
				collectTripleTermVars(term, vars)
				if len(vars) > 0 {
					return p.errorf("variable not allowed in %s DATA", which)
				}
			}
		}
		if isDelete && (isTemplateBlank(t.Subject) || isTemplateBlank(t.Object)) {
			return p.errorf("blank node not allowed in DELETE DATA")
		}
		if err := validateTripleTermData(t.Subject); err != nil {
			return err
		}
		if err := validateTripleTermData(t.Object); err != nil {
			return err
		}
	}
	return nil
}

// parseQuadData parses { triple . GRAPH <g> { triple } } for INSERT DATA / DELETE DATA.
// isDelete=true means variables and bnodes in DELETE DATA are checked.
func (p *sparqlParser) parseQuadData(isDelete bool) ([]QuadPattern, error) {
	p.skipWS()
	if !p.expect('{') {
		return nil, p.errorf("expected '{' in quad data")
	}

	var quads []QuadPattern
	var defaultTriples []Triple

	for {
		p.skipWS()
		if p.pos >= len(p.input) {
			return nil, p.errorf("unexpected end of input in quad data")
		}
		if p.input[p.pos] == '}' {
			p.pos++
			break
		}

		if p.matchKeywordCI("GRAPH") {
			// Flush default triples
			if len(defaultTriples) > 0 {
				quads = append(quads, QuadPattern{Triples: defaultTriples})
				defaultTriples = nil
			}
			p.pos += 5
			p.skipWS()
			graphTerm := p.readTermOrVar()
			if strings.HasPrefix(graphTerm, "?") {
				return nil, p.errorf("variable not allowed in %s DATA GRAPH", map[bool]string{true: "DELETE", false: "INSERT"}[isDelete])
			}
			// Resolve graph IRI
			graphIRI := graphTerm
			if t := p.resolveTermValue(graphTerm); t != nil {
				if u, ok := t.(term.URIRef); ok {
					graphIRI = u.Value()
				}
			}
			p.skipWS()
			if !p.expect('{') {
				return nil, p.errorf("expected '{' after GRAPH <iri>")
			}
			var triples []Triple
			for {
				p.skipWS()
				if p.pos >= len(p.input) || p.input[p.pos] == '}' {
					break
				}
				// Check for nested GRAPH (not allowed)
				if p.matchKeywordCI("GRAPH") {
					return nil, p.errorf("nested GRAPH not allowed in DATA block")
				}
				before := p.pos
				ts, err := p.parseTriplePatterns()
				if err != nil {
					return nil, err
				}
				if p.pos == before {
					return nil, p.errorf("unexpected token in quad data")
				}
				triples = append(triples, ts...)
			}
			p.skipWS()
			if !p.expect('}') {
				return nil, p.errorf("expected '}' after GRAPH triples")
			}
			// The same rules as outside GRAPH: [ ... ] is a blank node here
			// too, and a triple term is data.
			convertInternalVarsToBnodes(triples)
			if err := p.checkDataTriples(triples, isDelete); err != nil {
				return nil, err
			}
			quads = append(quads, QuadPattern{Graph: graphIRI, Triples: triples})
			continue
		}

		// Parse default graph triples
		before := p.pos
		triples, err := p.parseTriplePatterns()
		if err != nil {
			return nil, err
		}
		if p.pos == before {
			return nil, p.errorf("unexpected token in quad data")
		}
		// Convert internal reifier/bnode variables to fresh blank node labels in DATA context
		convertInternalVarsToBnodes(triples)
		if err := p.checkDataTriples(triples, isDelete); err != nil {
			return nil, err
		}
		defaultTriples = append(defaultTriples, triples...)
	}

	if len(defaultTriples) > 0 {
		quads = append(quads, QuadPattern{Triples: defaultTriples})
	}

	return quads, nil
}

// parseQuadPattern parses { triples . GRAPH <g> { triples } } for DELETE WHERE / templates.
func (p *sparqlParser) parseQuadPattern() ([]QuadPattern, error) {
	p.skipWS()
	if !p.expect('{') {
		return nil, p.errorf("expected '{'")
	}

	var quads []QuadPattern
	var defaultTriples []Triple

	for {
		p.skipWS()
		if p.pos >= len(p.input) {
			return nil, p.errorf("unexpected end of input")
		}
		if p.input[p.pos] == '}' {
			p.pos++
			break
		}

		if p.matchKeywordCI("GRAPH") {
			if len(defaultTriples) > 0 {
				quads = append(quads, QuadPattern{Triples: defaultTriples})
				defaultTriples = nil
			}
			p.pos += 5
			p.skipWS()
			graphTerm := p.readTermOrVar()
			graphIRI := graphTerm
			if !strings.HasPrefix(graphTerm, "?") {
				if t := p.resolveTermValue(graphTerm); t != nil {
					if u, ok := t.(term.URIRef); ok {
						graphIRI = u.Value()
					}
				}
			}
			p.skipWS()
			if !p.expect('{') {
				return nil, p.errorf("expected '{' after GRAPH")
			}
			var triples []Triple
			for {
				p.skipWS()
				if p.pos >= len(p.input) || p.input[p.pos] == '}' {
					break
				}
				before := p.pos
				ts, err := p.parseTriplePatterns()
				if err != nil {
					return nil, err
				}
				if p.pos == before {
					return nil, p.errorf("unexpected token in quad template")
				}
				triples = append(triples, ts...)
			}
			p.skipWS()
			if !p.expect('}') {
				return nil, p.errorf("expected '}' after GRAPH triples")
			}
			quads = append(quads, QuadPattern{Graph: graphIRI, Triples: triples})
			continue
		}

		before := p.pos
		triples, err := p.parseTriplePatterns()
		if err != nil {
			return nil, err
		}
		if p.pos == before {
			return nil, p.errorf("unexpected token in quad template")
		}
		defaultTriples = append(defaultTriples, triples...)
	}

	if len(defaultTriples) > 0 {
		quads = append(quads, QuadPattern{Triples: defaultTriples})
	}

	return quads, nil
}

// parseModifyOp parses [DELETE { }] [INSERT { }] [USING ...] WHERE { }
// Called after WITH/DELETE/INSERT keyword has already been consumed.
func (p *sparqlParser) parseModifyOp(with string, hasDelete, hasInsert bool) (*ModifyOp, error) {
	op := &ModifyOp{With: with}

	if hasDelete {
		quads, err := p.parseQuadPattern()
		if err != nil {
			return nil, err
		}
		// Check for bnodes in DELETE template
		for _, qp := range quads {
			for _, t := range qp.Triples {
				if isTemplateBlank(t.Subject) || isTemplateBlank(t.Object) {
					return nil, p.errorf("blank node not allowed in DELETE template")
				}
			}
		}
		op.Delete = quads
		p.skipWS()
		if p.matchKeywordCI("INSERT") {
			p.pos += 6
			hasInsert = true
		}
	}

	if hasInsert {
		quads, err := p.parseQuadPattern()
		if err != nil {
			return nil, err
		}
		op.Insert = quads
	}

	// USING clauses
	for {
		p.skipWS()
		if !p.matchKeywordCI("USING") {
			break
		}
		p.pos += 5
		p.skipWS()
		named := false
		if p.matchKeywordCI("NAMED") {
			p.pos += 5
			named = true
			p.skipWS()
		}
		iriTerm := p.readTermOrVar()
		iri := iriTerm
		if t := p.resolveTermValue(iriTerm); t != nil {
			if u, ok := t.(term.URIRef); ok {
				iri = u.Value()
			}
		}
		op.Using = append(op.Using, UsingClause{IRI: iri, Named: named})
	}

	// WHERE clause
	p.skipWS()
	if !p.matchKeywordCI("WHERE") {
		return nil, p.errorf("expected WHERE in update operation")
	}
	p.pos += 5
	p.skipWS()

	pattern, err := p.parseGroupGraphPattern()
	if err != nil {
		return nil, err
	}
	op.Where = pattern

	return op, nil
}

func (p *sparqlParser) parseLoad() (*GraphMgmtOp, error) {
	p.skipWS()
	op := &GraphMgmtOp{Op: "LOAD"}
	if p.matchKeywordCI("SILENT") {
		p.pos += 6
		op.Silent = true
		p.skipWS()
	}
	// Source IRI
	src := p.readTermOrVar()
	if src == "" {
		return nil, p.errorf("expected IRI after LOAD")
	}
	if t := p.resolveTermValue(src); t != nil {
		if u, ok := t.(term.URIRef); ok {
			src = u.Value()
		}
	}
	op.Source = src

	p.skipWS()
	if p.matchKeywordCI("INTO") {
		p.pos += 4
		p.skipWS()
		if p.matchKeywordCI("GRAPH") {
			p.pos += 5
			p.skipWS()
		}
		dst := p.readTermOrVar()
		if t := p.resolveTermValue(dst); t != nil {
			if u, ok := t.(term.URIRef); ok {
				dst = u.Value()
			}
		}
		op.Into = dst
	}

	return op, nil
}

func (p *sparqlParser) parseGraphMgmt(opName string) (*GraphMgmtOp, error) {
	p.skipWS()
	op := &GraphMgmtOp{Op: opName}
	if p.matchKeywordCI("SILENT") {
		p.pos += 6
		op.Silent = true
		p.skipWS()
	}
	target, err := p.parseGraphRef()
	if err != nil {
		return nil, err
	}
	op.Target = target
	return op, nil
}

func (p *sparqlParser) parseCreate() (*GraphMgmtOp, error) {
	p.skipWS()
	op := &GraphMgmtOp{Op: "CREATE"}
	if p.matchKeywordCI("SILENT") {
		p.pos += 6
		op.Silent = true
		p.skipWS()
	}
	if !p.matchKeywordCI("GRAPH") {
		return nil, p.errorf("expected GRAPH after CREATE")
	}
	p.pos += 5
	p.skipWS()
	iri, err := p.readGraphIRI("CREATE GRAPH")
	if err != nil {
		return nil, err
	}
	op.Target = iri
	return op, nil
}

func (p *sparqlParser) parseTransfer(opName string) (*GraphMgmtOp, error) {
	p.skipWS()
	op := &GraphMgmtOp{Op: opName}
	if p.matchKeywordCI("SILENT") {
		p.pos += 6
		op.Silent = true
		p.skipWS()
	}
	src, err := p.parseGraphRefAll()
	if err != nil {
		return nil, err
	}
	op.Source = src
	p.skipWS()
	if p.matchKeywordCI("TO") {
		p.pos += 2
		p.skipWS()
	}
	if op.Target, err = p.parseGraphRefAll(); err != nil {
		return nil, err
	}
	return op, nil
}

// parseGraphRef parses DEFAULT | NAMED | ALL | GRAPH <iri> | <iri>
func (p *sparqlParser) parseGraphRef() (string, error) {
	return p.parseGraphRefAll()
}

// readGraphIRI reads the IRI of a graph reference: an IRIREF or a prefixed
// name that resolves to an IRI (grammar [46] GraphRef ::= 'GRAPH' iri). Any
// other term used to parse and name a graph nobody has, so CLEAR XYZ cleared
// nothing and reported success.
func (p *sparqlParser) readGraphIRI(context string) (string, error) {
	start := p.pos
	tok := p.readTermOrVar()
	if t := p.resolveTermValue(tok); t != nil {
		if u, ok := t.(term.URIRef); ok {
			return u.Value(), nil
		}
	}
	p.pos = start
	if tok == "" {
		return "", p.errorf("%s: expected a graph IRI", context)
	}
	return "", p.errorf("%s: expected a graph IRI, DEFAULT, NAMED or ALL, got %q", context, tok)
}

// parseGraphRefAll parses DEFAULT | NAMED | ALL | GRAPH <iri> | <iri>
func (p *sparqlParser) parseGraphRefAll() (string, error) {
	if p.matchKeywordCI("DEFAULT") {
		p.pos += 7
		return "DEFAULT", nil
	}
	if p.matchKeywordCI("NAMED") {
		p.pos += 5
		return "NAMED", nil
	}
	if p.matchKeywordCI("ALL") {
		p.pos += 3
		return "ALL", nil
	}
	if p.matchKeywordCI("GRAPH") {
		p.pos += 5
		p.skipWS()
	}
	return p.readGraphIRI("graph reference")
}

// isTemplateBlank reports whether a template position is a blank node: a
// label, or what the parser generates for [], a collection or an anonymous
// reifier ({| |}, << >> without ~). A DELETE template and DELETE WHERE may
// not hold one (SPARQL 1.1 Update §3.1.3; SPARQL 1.2 syntax-update-anonreifier-01).
// A triple term is searched too: its components are template positions.
func isTemplateBlank(s string) bool {
	switch {
	case strings.HasPrefix(s, "_:"), strings.HasPrefix(s, "?.bnode"),
		strings.HasPrefix(s, "?.reifier"), strings.HasPrefix(s, "?.coll"):
		return true
	case strings.HasPrefix(s, "<<( ") && strings.HasSuffix(s, " )>>"):
		for _, part := range splitTripleTermParts(s[4 : len(s)-4]) {
			if isTemplateBlank(part) {
				return true
			}
		}
	}
	return false
}
