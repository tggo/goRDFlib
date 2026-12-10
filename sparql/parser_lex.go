package sparql

import (
	"fmt"
	"strconv"
	"strings"

	rdflibgo "github.com/tggo/goRDFlib"
)

// --- Helper methods ---

func (p *sparqlParser) readVar() string {
	if p.pos >= len(p.input) {
		return ""
	}
	if c := p.input[p.pos]; c != '?' && c != '$' && p.badSyntax == nil {
		p.badSyntax = fmt.Errorf("sparql parse error at pos %d: expected a variable (?name or $name), got %q", p.pos, c)
	}
	p.pos++ // skip ? or $
	start := p.pos
	for p.pos < len(p.input) && isNameByte(p.input[p.pos]) {
		p.pos++
	}
	if p.pos == start && p.badSyntax == nil {
		// VARNAME needs at least one character (SPARQL 1.1 §19.8); a bare
		// ? or $ named a variable "" that no pattern could tell from another.
		p.badSyntax = fmt.Errorf("sparql parse error at pos %d: a variable needs a name after %q", start-1, p.input[start-1:start])
	}
	return p.input[start:p.pos]
}

func (p *sparqlParser) readTermOrVar() string {
	p.skipWS()
	if p.pos >= len(p.input) {
		return ""
	}
	ch := p.input[p.pos]

	if ch == '?' || ch == '$' {
		v := p.readVar()
		return "?" + v
	}

	if ch == '<' {
		// Check for triple term <<( ... )>> or reified triple << ... >>
		if p.pos+1 < len(p.input) && p.input[p.pos+1] == '<' {
			return p.readTripleTermOrReified()
		}
		return "<" + p.readIRIRef() + ">"
	}

	if ch == '"' || ch == '\'' {
		s := p.readStringLiteral()
		if err := validateStringEscapes(s); err != nil {
			// Returning "" alone is not enough: an expression reads "" as an
			// empty literal. The deferred error is reported by the caller.
			p.tripleTermError = p.errorf("%s", err)
			return ""
		}
		if err := validateLangDir(s); err != nil {
			p.tripleTermError = p.errorf("%s", err)
			return ""
		}
		return s
	}

	// Blank node with property list: [ pred obj ; ... ]
	if ch == '[' {
		return p.readBlankNodePropertyList()
	}

	// Collection syntax: ( term1 term2 ... )
	if ch == '(' {
		return p.readCollectionAsTerm()
	}

	// Blank node: _:label
	if ch == '_' && p.pos+1 < len(p.input) && p.input[p.pos+1] == ':' {
		start := p.pos
		p.pos += 2 // skip "_:"
		for p.pos < len(p.input) && (isNameByte(p.input[p.pos]) || p.input[p.pos] == '.' || p.input[p.pos] == '-') {
			p.pos++
		}
		// Trim trailing dots
		for p.pos > start+2 && p.input[p.pos-1] == '.' {
			p.pos--
		}
		return p.input[start:p.pos]
	}

	// 'a' as rdf:type shorthand
	if ch == 'a' && p.atTypeShorthand() {
		p.pos++
		return "<" + rdflibgo.RDF.Type.Value() + ">"
	}

	// true/false
	if p.matchKeywordCI("true") && (p.pos+4 >= len(p.input) || !isNameByte(p.input[p.pos+4])) {
		p.pos += 4
		return "true"
	}
	if p.matchKeywordCI("false") && (p.pos+5 >= len(p.input) || !isNameByte(p.input[p.pos+5])) {
		p.pos += 5
		return "false"
	}

	// Numeric
	if (ch >= '0' && ch <= '9') || ch == '+' || ch == '-' {
		start := p.pos
		if ch == '+' || ch == '-' {
			p.pos++
		}
		for p.pos < len(p.input) && (p.input[p.pos] >= '0' && p.input[p.pos] <= '9') {
			p.pos++
		}
		if p.pos < len(p.input) && p.input[p.pos] == '.' && numericDotContinues(p.input, p.pos) {
			p.pos++
			for p.pos < len(p.input) && (p.input[p.pos] >= '0' && p.input[p.pos] <= '9') {
				p.pos++
			}
		}
		if p.pos < len(p.input) && (p.input[p.pos] == 'e' || p.input[p.pos] == 'E') {
			p.pos++
			if p.pos < len(p.input) && (p.input[p.pos] == '+' || p.input[p.pos] == '-') {
				p.pos++
			}
			for p.pos < len(p.input) && (p.input[p.pos] >= '0' && p.input[p.pos] <= '9') {
				p.pos++
			}
		}
		return p.input[start:p.pos]
	}

	// Prefixed name (may start with digit for local part like :123)
	start := p.pos
	if _, ok := p.readPNameNS(); ok {
		p.readPNLocal()
	} else if p.pos > start && p.badSyntax == nil {
		// A bare word is no term: an IRI is <...>, a prefixed name has its
		// colon, and the only keyword-like terms (a, true, false) were
		// handled above (SPARQL 1.1 grammar [136]-[137], [145]-[147]).
		p.badSyntax = fmt.Errorf("sparql parse error at pos %d: %q is not a term (expected <iri>, prefix:name, literal, variable or blank node)", start, p.input[start:p.pos])
	}
	return p.input[start:p.pos]
}

func (p *sparqlParser) readStringLiteral() string {
	start := p.pos
	quote := p.input[p.pos]
	p.pos++

	// Triple-quoted?
	long := false
	if p.pos+1 < len(p.input) && p.input[p.pos] == quote && p.input[p.pos+1] == quote {
		p.pos += 2
		long = true
	}

	for p.pos < len(p.input) {
		ch := p.input[p.pos]
		if ch == '\\' {
			if p.pos+1 < len(p.input) {
				p.pos += 2
			} else {
				p.pos++
			}
			continue
		}
		if long {
			if ch == quote && p.pos+2 < len(p.input) && p.input[p.pos+1] == quote && p.input[p.pos+2] == quote {
				p.pos += 3
				goto afterString
			}
		} else if ch == quote {
			p.pos++
			goto afterString
		}
		p.pos++
	}
afterString:
	// Check for @lang or ^^type
	if p.pos < len(p.input) && p.input[p.pos] == '@' {
		p.pos++
		p.scanLangTag()
	} else if p.pos+1 < len(p.input) && p.input[p.pos] == '^' && p.input[p.pos+1] == '^' {
		p.pos += 2
		if p.pos < len(p.input) && p.input[p.pos] == '<' {
			p.pos++
			for p.pos < len(p.input) && p.input[p.pos] != '>' {
				p.pos++
			}
			if p.pos < len(p.input) {
				p.pos++
			}
		} else if _, ok := p.readPNameNS(); ok {
			p.readPNLocal()
		}
	}
	return p.input[start:p.pos]
}

// readBlankNodePropertyList handles [ pred obj ; ... ] syntax.
// Returns a fresh blank node variable name. The caller should use
// parseBnodePropertyList to get the additional triples.
func (p *sparqlParser) readBlankNodePropertyList() string {
	if !p.enter() {
		return ""
	}
	defer p.leave()
	p.bnodeCount++
	bnode := fmt.Sprintf("?.bnode%d", p.bnodeCount)
	p.pos++ // skip [
	p.skipWS()
	if p.pos < len(p.input) && p.input[p.pos] == ']' {
		p.pos++
		return bnode
	}
	// Skip to matching ] — triples will be handled by parseBnodeTriples
	depth := 1
	for p.pos < len(p.input) && depth > 0 {
		if p.input[p.pos] == '[' {
			depth++
		} else if p.input[p.pos] == ']' {
			depth--
		}
		p.pos++
	}
	return bnode
}

// parseBnodePropertyListTriples parses [ pred obj ; ... ] and returns the bnode var and extra triples.
func (p *sparqlParser) parseBnodePropertyListTriples() (string, []Triple, error) {
	if !p.enter() {
		return "", nil, p.tooDeep
	}
	defer p.leave()
	p.bnodeCount++
	bnode := fmt.Sprintf("?.bnode%d", p.bnodeCount)
	p.pos++ // skip [
	p.skipWS()
	if p.pos < len(p.input) && p.input[p.pos] == ']' {
		p.pos++
		return bnode, nil, nil
	}

	var triples []Triple
	for {
		p.skipWS()
		if p.pos >= len(p.input) || p.input[p.pos] == ']' {
			if p.pos < len(p.input) {
				p.pos++
			}
			break
		}
		pred, predPath, err := p.parsePredicateOrPath()
		if err != nil {
			return bnode, nil, err
		}
		if pred == "" && predPath == nil {
			break
		}
		p.skipWS()
		for {
			p.skipWS()
			var obj string
			if p.pos < len(p.input) && p.input[p.pos] == '[' {
				nestedBnode, extraTriples, err := p.parseBnodePropertyListTriples()
				if err != nil {
					return bnode, nil, err
				}
				obj = nestedBnode
				triples = append(triples, extraTriples...)
			} else if p.pos < len(p.input) && p.input[p.pos] == '(' {
				head, extraTriples, err := p.parseCollectionTriples()
				if err != nil {
					return bnode, nil, err
				}
				obj = head
				triples = append(triples, extraTriples...)
			} else {
				obj = p.readTermOrVar()
			}
			if obj == "" {
				break
			}
			t := Triple{Subject: bnode, Predicate: pred, Object: obj}
			if predPath != nil {
				t.PredicatePath = predPath
			}
			triples = append(triples, t)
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
			p.pos++
			continue
		}
		if p.pos < len(p.input) && p.input[p.pos] == ']' {
			p.pos++
			break
		}
	}
	return bnode, triples, nil
}

// readPNameNS reads a PNAME_NS (SPARQL 1.1 grammar [164], [168]): an optional
// PN_PREFIX followed by ':'. PN_PREFIX may contain '-' and '.', but not end
// with '.'. It returns the prefix and true with the parser after the colon;
// otherwise it leaves the parser after the leading name characters, as
// callers that read a keyword or function name expect.
func (p *sparqlParser) readPNameNS() (string, bool) {
	start := p.pos
	for p.pos < len(p.input) && isNameByte(p.input[p.pos]) {
		p.pos++
	}
	nameEnd := p.pos
	if p.pos > start {
		for p.pos < len(p.input) && (isNameByte(p.input[p.pos]) || p.input[p.pos] == '-' || p.input[p.pos] == '.') {
			p.pos++
		}
	}
	if p.pos < len(p.input) && p.input[p.pos] == ':' && p.input[p.pos-1] != '.' {
		prefix := p.input[start:p.pos]
		if !validPNRunes(prefix) && p.badSyntax == nil {
			p.badSyntax = fmt.Errorf("sparql parse error at pos %d: %q is not a valid prefix (PN_PREFIX, SPARQL 1.1 grammar [167])", start, prefix)
		}
		if _, ok := p.prefixes[prefix]; !ok && p.undeclaredPrefix == nil {
			p.undeclaredPrefix = fmt.Errorf("sparql parse error at pos %d: %w %q", start, ErrUndeclaredPrefix, prefix)
		}
		p.pos++
		return prefix, true
	}
	p.pos = nameEnd
	return "", false
}

// readPNLocal reads the local part of a prefixed name (after the colon), per
// SPARQL 1.1 grammar [169]-[173] PN_LOCAL: name characters, digits and ':'
// anywhere, '.' and '-' after the first character but not as the last one,
// PERCENT ('%' HEX HEX) and PN_LOCAL_ESC ('\' followed by one of
// _~.-!$&'()*+,;=/?#@%).
func (p *sparqlParser) readPNLocal() string {
	start := p.pos
	for p.pos < len(p.input) {
		ch := p.input[p.pos]
		if isNameByte(ch) || ch == ':' || ((ch == '.' || ch == '-') && p.pos > start) {
			p.pos++
		} else if ch == '%' && p.pos+2 < len(p.input) && isHexDigit(p.input[p.pos+1]) && isHexDigit(p.input[p.pos+2]) {
			// Percent-encoded char: %HH
			p.pos += 3
		} else if ch == '\\' && p.pos+1 < len(p.input) && isPNLocalEscChar(p.input[p.pos+1]) {
			// PN_LOCAL_ESC: backslash-escaped char
			p.pos += 2
		} else {
			break
		}
	}
	// Trim trailing dots (not part of the name), but not if escaped (\.)
	for p.pos > start && p.input[p.pos-1] == '.' {
		if p.pos >= start+2 && p.input[p.pos-2] == '\\' {
			break // escaped dot, keep it
		}
		p.pos--
	}
	if !validPNRunes(p.input[start:p.pos]) && p.badSyntax == nil {
		p.badSyntax = fmt.Errorf("sparql parse error at pos %d: %q is not a valid local name (PN_LOCAL, SPARQL 1.1 grammar [169])", start, p.input[start:p.pos])
	}
	return p.input[start:p.pos]
}

// readCollectionAsTerm skips a collection ( ... ) and returns a bnode placeholder.
// The actual triples are generated by parseCollectionTriples.
func (p *sparqlParser) readCollectionAsTerm() string {
	if !p.enter() {
		return ""
	}
	defer p.leave()
	p.bnodeCount++
	bnode := fmt.Sprintf("?.coll%d", p.bnodeCount)
	// Skip to matching )
	p.pos++ // skip (
	depth := 1
	for p.pos < len(p.input) && depth > 0 {
		if p.input[p.pos] == '(' {
			depth++
		} else if p.input[p.pos] == ')' {
			depth--
		}
		p.pos++
	}
	return bnode
}

// parseCollectionTriples parses ( term1 term2 ... ) and returns the head bnode and rdf:first/rest triples.
func (p *sparqlParser) parseCollectionTriples() (string, []Triple, error) {
	if !p.enter() {
		return "", nil, p.tooDeep
	}
	defer p.leave()
	p.pos++ // skip (
	rdfFirst := "<" + rdflibgo.RDF.First.Value() + ">"
	rdfRest := "<" + rdflibgo.RDF.Rest.Value() + ">"
	rdfNil := "<" + rdflibgo.RDF.Nil.Value() + ">"

	var triples []Triple
	var head string
	var prevBnode string

	for {
		p.skipWS()
		if p.pos >= len(p.input) {
			return "", nil, p.errorf("unterminated collection: expected ')'")
		}
		if p.input[p.pos] == ')' {
			p.pos++
			break
		}

		p.bnodeCount++
		bnode := fmt.Sprintf("?.coll%d", p.bnodeCount)

		if head == "" {
			head = bnode
		}

		// Link previous node to this one via rdf:rest
		if prevBnode != "" {
			triples = append(triples, Triple{Subject: prevBnode, Predicate: rdfRest, Object: bnode})
		}

		// Read the element (may be a blank node property list, nested collection, or regular term)
		var elem string
		if p.pos < len(p.input) && p.input[p.pos] == '[' {
			bn, extraTriples, err := p.parseBnodePropertyListTriples()
			if err != nil {
				return "", nil, err
			}
			elem = bn
			triples = append(triples, extraTriples...)
		} else if p.pos < len(p.input) && p.input[p.pos] == '(' {
			// A nested collection is an element like any other, and its
			// rdf:first/rdf:rest triples belong to the pattern (grammar [102]
			// CollectionPath: GraphNodePath may itself be a collection).
			head, extraTriples, err := p.parseCollectionTriples()
			if err != nil {
				return "", nil, err
			}
			elem = head
			triples = append(triples, extraTriples...)
		} else {
			before := p.pos
			elem = p.readTermOrVar()
			if elem == "" && p.pos == before {
				return "", nil, p.errorf("unexpected token in collection")
			}
		}

		triples = append(triples, Triple{Subject: bnode, Predicate: rdfFirst, Object: elem})
		prevBnode = bnode
	}

	// Terminate with rdf:nil
	if prevBnode != "" {
		triples = append(triples, Triple{Subject: prevBnode, Predicate: rdfRest, Object: rdfNil})
	}
	if head == "" {
		head = rdfNil
	}

	return head, triples, nil
}

// readTripleTermOrReified handles <<( s p o )>> (triple term) and << s p o [~ id] >> (reified triple).
// For triple terms, returns "<<( s p o )>>".
// For reified triples, returns a reifier id and stores pending triples in p.reifierTriples.
func (p *sparqlParser) readTripleTermOrReified() string {
	if !p.enter() {
		return ""
	}
	defer p.leave()
	p.pos += 2 // skip <<
	p.skipWS()

	if p.pos < len(p.input) && p.input[p.pos] == '(' {
		// Triple term: <<( s p o )>>
		p.pos++ // skip (
		p.skipWS()
		s := p.readTermOrVar()
		p.skipWS()
		pred := p.readTermOrVar()
		p.skipWS()
		o := p.readTermOrVar()
		p.skipWS()
		if p.pos < len(p.input) && p.input[p.pos] == ')' {
			p.pos++
		}
		p.skipWS()
		if p.pos+1 < len(p.input) && p.input[p.pos] == '>' && p.input[p.pos+1] == '>' {
			p.pos += 2
		}
		// Validate: no collections inside triple terms
		for _, part := range []string{s, pred, o} {
			if strings.HasPrefix(part, "?.coll") {
				p.tripleTermError = fmt.Errorf("sparql parse error: collection syntax not allowed inside triple term")
				return ""
			}
		}
		// Validate: predicate must not be a bnode
		if strings.HasPrefix(pred, "?.bnode") {
			p.tripleTermError = fmt.Errorf("sparql parse error: bnode not allowed as predicate in triple term")
			return ""
		}
		return "<<( " + s + " " + pred + " " + o + " )>>"
	}

	// Reified triple: << s p o [~ id] >>
	s := p.readTermOrVar()
	p.skipWS()
	pred := p.readTermOrVar()
	p.skipWS()
	o := p.readTermOrVar()
	p.skipWS()

	// Validate: no collections inside reified triples
	for _, part := range []string{s, pred, o} {
		if strings.HasPrefix(part, "?.coll") {
			p.tripleTermError = fmt.Errorf("sparql parse error: collection syntax not allowed inside reified triple")
			return ""
		}
	}
	// Validate: predicate must not be a bnode
	if strings.HasPrefix(pred, "?.bnode") {
		p.tripleTermError = fmt.Errorf("sparql parse error: bnode not allowed as predicate in reified triple")
		return ""
	}

	// Optional ~ reifier
	var reifierID string
	if p.pos < len(p.input) && p.input[p.pos] == '~' {
		p.pos++ // skip ~
		p.skipWS()
		reifierID = p.readTermOrVar()
	}

	// Expect >>
	p.skipWS()
	if p.pos+1 < len(p.input) && p.input[p.pos] == '>' && p.input[p.pos+1] == '>' {
		p.pos += 2
	}

	// Generate reifier variable if none specified
	if reifierID == "" {
		p.bnodeCount++
		reifierID = fmt.Sprintf("?.reifier%d", p.bnodeCount)
	}

	// Build the triple term string for the rdf:reifies triple
	tripleTermStr := "<<( " + s + " " + pred + " " + o + " )>>"
	rdfReifies := "<http://www.w3.org/1999/02/22-rdf-syntax-ns#reifies>"

	// Store the reifier triple: reifierID rdf:reifies <<( s p o )>>
	p.reifierTriples = append(p.reifierTriples, Triple{
		Subject:   reifierID,
		Predicate: rdfReifies,
		Object:    tripleTermStr,
	})

	return reifierID
}

func (p *sparqlParser) readIRIRef() string {
	if p.pos >= len(p.input) || p.input[p.pos] != '<' {
		return ""
	}
	p.pos++
	start := p.pos
	for p.pos < len(p.input) && p.input[p.pos] != '>' {
		p.pos++
	}
	iri := p.input[start:p.pos]
	if p.pos < len(p.input) {
		p.pos++ // skip '>'
	}
	// IRIREF is one of the two tokens that take codepoint escapes (SPARQL
	// 1.2 §19.2). Everything downstream sees the decoded IRI.
	dec, err := decodeIRIRef(iri)
	if err != nil {
		if p.badSyntax == nil {
			p.badSyntax = fmt.Errorf("sparql parse error at pos %d: %w", start, err)
		}
		return iri
	}
	return dec
}

// readFuncName reads a built-in function name or a prefixed name. A prefixed
// name is read with the full PN_LOCAL rules, so ex:a-b, ex:a.b and ex:a\/b are
// one token in an expression just as in a triple pattern.
func (p *sparqlParser) readFuncName() string {
	start := p.pos
	if _, ok := p.readPNameNS(); ok {
		p.readPNLocal()
	}
	return p.input[start:p.pos]
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func (p *sparqlParser) readUntil(ch byte) string {
	start := p.pos
	for p.pos < len(p.input) && p.input[p.pos] != ch {
		p.pos++
	}
	return strings.TrimSpace(p.input[start:p.pos])
}

func (p *sparqlParser) readInt() (int, error) {
	start := p.pos
	for p.pos < len(p.input) && p.input[p.pos] >= '0' && p.input[p.pos] <= '9' {
		p.pos++
	}
	return strconv.Atoi(p.input[start:p.pos])
}

func (p *sparqlParser) readTermValue() rdflibgo.Term {
	tv := p.readTermOrVar()
	return p.resolveTermValue(tv)
}

// atTypeShorthand reports whether the 'a' at p.pos is the keyword for rdf:type
// (Verb ::= VarOrIri | 'a') and not the start of a name. A prefix may be
// called "a" (`a:`, `a:b`) or begin with it (`ab:c`, `a-b:c`); it is a prefixed
// name when the name characters run into a ':' (SPARQL 1.1 grammar [140]).
func (p *sparqlParser) atTypeShorthand() bool {
	i := p.pos + 1
	if i >= len(p.input) || !(isNameByte(p.input[i]) || p.input[i] == ':' || p.input[i] == '-' || p.input[i] == '.') {
		return true
	}
	for i < len(p.input) && (isNameByte(p.input[i]) || p.input[i] == '-' || p.input[i] == '.') {
		i++
	}
	if i < len(p.input) && p.input[i] == ':' && p.input[i-1] != '.' {
		return false
	}
	// No colon: the name characters are not a prefix. An 'a' directly before
	// a name character is a bare word, which is no verb either; only a lone
	// 'a' is the shorthand.
	return !isNameByte(p.input[p.pos+1])
}

// readVarOrIRI reads a VarOrIri (SPARQL 1.1 grammar [106]): a variable, an
// <iri> or a prefixed name. what names the position for the error. Anything
// else -- a blank node, [], a collection, a literal, a bare word -- is a
// syntax error there, though readTermOrVar reads it happily as a term.
func (p *sparqlParser) readVarOrIRI(what string) (string, error) {
	p.skipWS()
	if p.pos >= len(p.input) {
		return "", p.errorf("expected %s", what)
	}
	start := p.pos
	ch := p.input[start]
	t := p.readTermOrVar()
	ok := false
	switch {
	case t == "", ch == '[', ch == '(', ch == '"', ch == '\'', ch == '_':
	case ch == '?' || ch == '$':
		ok = true
	case ch == '<':
		ok = !strings.HasPrefix(t, "<<")
	default:
		// A prefixed name always has its colon; true, false, numbers and bare
		// words do not.
		ok = strings.Contains(t, ":") && ch != '+' && ch != '-' && ch != '.'
	}
	if !ok {
		return "", fmt.Errorf("sparql parse error at pos %d: expected %s (a variable, <iri> or prefixed name): %q is not a term there", start, what, p.input[start:p.pos])
	}
	return t, nil
}

// atIRIRef reports whether the '<' at p.pos opens an IRIREF token: it runs to
// a '>' without a character IRIREF excludes (SPARQL 1.1 grammar [139]:
// no <>"{}|^` or backslash, nothing up to U+0020). Tokens are matched
// greedily, so such text is an IRI even where a comparison was meant.
func (p *sparqlParser) atIRIRef() bool {
	if p.pos >= len(p.input) || p.input[p.pos] != '<' {
		return false
	}
	for i := p.pos + 1; i < len(p.input); i++ {
		switch c := p.input[i]; {
		case c == '>':
			return true
		case c <= ' ' || c == '<' || c == '"' || c == '{' || c == '}' || c == '|' || c == '^' || c == '`' || c == '\\':
			return false
		}
	}
	return false
}

// A decimal dot needs a following digit; a double may instead have an exponent.
func numericDotContinues(input string, dot int) bool {
	i := dot + 1
	if i >= len(input) {
		return false
	}
	if input[i] >= '0' && input[i] <= '9' {
		return true
	}
	if input[i] != 'e' && input[i] != 'E' {
		return false
	}
	i++
	if i < len(input) && (input[i] == '+' || input[i] == '-') {
		i++
	}
	return i < len(input) && input[i] >= '0' && input[i] <= '9'
}

// scanLangTag consumes the rest of a LANG_DIR token after '@' (SPARQL 1.2
// grammar): [a-zA-Z]+ ('-' [a-zA-Z0-9]+)* ('--' [a-zA-Z]+)?. A subtag may hold
// digits ("es-419"); "--" starts the base direction, which is letters only.
func (p *sparqlParser) scanLangTag() {
	alpha := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
	alnum := func(c byte) bool { return alpha(c) || c >= '0' && c <= '9' }
	in := p.input
	for p.pos < len(in) && alpha(in[p.pos]) {
		p.pos++
	}
	for p.pos+1 < len(in) && in[p.pos] == '-' {
		if in[p.pos+1] == '-' {
			p.pos += 2
			for p.pos < len(in) && alpha(in[p.pos]) {
				p.pos++
			}
			return
		}
		if !alnum(in[p.pos+1]) {
			return
		}
		p.pos++
		for p.pos < len(in) && alnum(in[p.pos]) {
			p.pos++
		}
	}
}
