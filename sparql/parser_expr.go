package sparql

import (
	"errors"
	"fmt"
	"strings"

	rdflibgo "github.com/tggo/goRDFlib"
	iri_ "github.com/tggo/goRDFlib/internal/iri"
)

// parseExpr parses a SPARQL Expression ([110]). A bracketed one is a
// primary expression of parseOrExpr, so (1+2)*3 is one expression; reading
// the brackets here first stopped at the ')' and lost the '*3'.
func (p *sparqlParser) parseExpr() (Expr, error) {
	p.skipWS()
	return p.parseOrExpr()
}

// parseConstraint parses a FILTER or HAVING constraint: a bracketed
// expression, a built-in call (including EXISTS and NOT EXISTS) or a function
// call (SPARQL 1.1 grammar [68] Constraint, used by [22] HavingCondition and
// [69] Filter). Anything else is an error: FILTER ?x, FILTER 1, FILTER A00000,
// and also FILTER !bound(?x), because ! starts a UnaryExpression, which is
// reached only through brackets. Write FILTER (!bound(?x)).
// errBareWord marks a name that is no variable, literal, IRI or built-in call.
var errBareWord = errors.New("not a variable, literal, IRI or built-in call")

func (p *sparqlParser) parseConstraint() (Expr, error) {
	p.skipWS()
	start := p.pos
	e, err := p.parseUnaryExpr()
	if errors.Is(err, errBareWord) && p.input[start] != '(' {
		// FILTER A00000: report the constraint rule rather than the word.
		return nil, fmt.Errorf("sparql parse error at pos %d: a constraint is ( expression ), a built-in call or a function call, got %q (write it in brackets)", start, strings.TrimSpace(p.input[start:min(p.pos, start+20)]))
	}
	if err != nil {
		return nil, err
	}
	if start < len(p.input) && p.input[start] == '(' {
		return e, nil
	}
	switch e.(type) {
	case *FuncExpr, *ExistsExpr:
		if p.input[start] != '!' && p.input[start] != '+' && p.input[start] != '-' {
			return e, nil
		}
	}
	return nil, fmt.Errorf("sparql parse error at pos %d: a constraint is ( expression ), a built-in call or a function call, got %q (write it in brackets)", start, strings.TrimSpace(p.input[start:min(p.pos, start+20)]))
}

func (p *sparqlParser) parseOrExpr() (Expr, error) {
	left, err := p.parseAndExpr()
	if err != nil {
		return nil, err
	}
	for {
		p.skipWS()
		if p.pos+1 < len(p.input) && p.input[p.pos:p.pos+2] == "||" {
			p.pos += 2
			right, err := p.parseAndExpr()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: "||", Left: left, Right: right}
		} else {
			break
		}
	}
	return left, nil
}

func (p *sparqlParser) parseAndExpr() (Expr, error) {
	left, err := p.parseCompareExpr()
	if err != nil {
		return nil, err
	}
	for {
		p.skipWS()
		if p.pos+1 < len(p.input) && p.input[p.pos:p.pos+2] == "&&" {
			p.pos += 2
			right, err := p.parseCompareExpr()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: "&&", Left: left, Right: right}
		} else {
			break
		}
	}
	return left, nil
}

func (p *sparqlParser) parseCompareExpr() (Expr, error) {
	left, err := p.parseAddExpr()
	if err != nil {
		return nil, err
	}
	p.skipWS()
	for _, op := range []string{"!=", "<=", ">=", "=", "<", ">"} {
		if p.startsWith(op) {
			if op[0] == '<' && p.atIRIRef() {
				// The lexer is greedy: "<?a&&?b>" is one IRIREF token, not a
				// less-than sign followed by an expression (DAWG syn-bad-26).
				break
			}
			p.pos += len(op)
			right, err := p.parseAddExpr()
			if err != nil {
				return nil, err
			}
			return &BinaryExpr{Op: op, Left: left, Right: right}, nil
		}
	}

	// IN / NOT IN
	if p.matchKeywordCI("IN") {
		p.pos += 2
		p.skipWS()
		list, err := p.parseExprList()
		if err != nil {
			return nil, err
		}
		// Convert to OR chain of equality
		if len(list) == 0 {
			return &LiteralExpr{Value: rdflibgo.NewLiteral(false)}, nil
		}
		var result Expr = &BinaryExpr{Op: "=", Left: left, Right: list[0]}
		for _, item := range list[1:] {
			result = &BinaryExpr{Op: "||", Left: result, Right: &BinaryExpr{Op: "=", Left: left, Right: item}}
		}
		return result, nil
	}
	if p.matchKeywordCI("NOT") {
		saved := p.pos
		p.pos += 3
		p.skipWS()
		if p.matchKeywordCI("IN") {
			p.pos += 2
			p.skipWS()
			list, err := p.parseExprList()
			if err != nil {
				return nil, err
			}
			if len(list) == 0 {
				return &LiteralExpr{Value: rdflibgo.NewLiteral(true)}, nil
			}
			var result Expr = &BinaryExpr{Op: "!=", Left: left, Right: list[0]}
			for _, item := range list[1:] {
				result = &BinaryExpr{Op: "&&", Left: result, Right: &BinaryExpr{Op: "!=", Left: left, Right: item}}
			}
			return result, nil
		}
		p.pos = saved
	}

	return left, nil
}

func (p *sparqlParser) parseExprList() ([]Expr, error) {
	if !p.expect('(') {
		return nil, p.errorf("expected '('")
	}
	var list []Expr
	for {
		p.skipWS()
		if p.pos < len(p.input) && p.input[p.pos] == ')' {
			p.pos++
			return list, nil
		}
		if len(list) > 0 {
			p.expect(',')
			p.skipWS()
		}
		before := p.pos
		expr, err := p.parseOrExpr()
		if err != nil {
			return nil, err
		}
		if p.pos == before {
			return nil, p.errorf("unexpected token in expression list")
		}
		list = append(list, expr)
	}
}

func (p *sparqlParser) parseAddExpr() (Expr, error) {
	left, err := p.parseMulExpr()
	if err != nil {
		return nil, err
	}
	for {
		p.skipWS()
		if p.pos < len(p.input) && (p.input[p.pos] == '+' || p.input[p.pos] == '-') {
			op := string(p.input[p.pos])
			p.pos++
			right, err := p.parseMulExpr()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: op, Left: left, Right: right}
		} else {
			break
		}
	}
	return left, nil
}

func (p *sparqlParser) parseMulExpr() (Expr, error) {
	left, err := p.parseUnaryExpr()
	if err != nil {
		return nil, err
	}
	for {
		p.skipWS()
		if p.pos < len(p.input) && (p.input[p.pos] == '*' || p.input[p.pos] == '/') {
			op := string(p.input[p.pos])
			p.pos++
			right, err := p.parseUnaryExpr()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: op, Left: left, Right: right}
		} else {
			break
		}
	}
	return left, nil
}

func (p *sparqlParser) parseUnaryExpr() (Expr, error) {
	if !p.enter() {
		return nil, p.tooDeep
	}
	defer p.leave()
	p.skipWS()
	if p.pos < len(p.input) && p.input[p.pos] == '!' {
		// Check for ! EXISTS (same as NOT EXISTS)
		saved := p.pos
		p.pos++
		p.skipWS()
		if p.matchKeywordCI("EXISTS") {
			p.pos += 6
			p.skipWS()
			pat, err := p.parseGroupGraphPattern()
			if err != nil {
				return nil, err
			}
			return &ExistsExpr{Pattern: pat, Not: true}, nil
		}
		p.pos = saved + 1
		arg, err := p.parseUnaryExpr()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: "!", Arg: arg}, nil
	}
	// UnaryExpression ::= '!' PrimaryExpression | '+' PrimaryExpression |
	// '-' PrimaryExpression (SPARQL 1.1 grammar [118]).
	if p.pos < len(p.input) && (p.input[p.pos] == '-' || p.input[p.pos] == '+') {
		op := string(p.input[p.pos])
		p.pos++
		arg, err := p.parseUnaryExpr()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: op, Arg: arg}, nil
	}
	return p.parsePrimaryExpr()
}

func (p *sparqlParser) parsePrimaryExpr() (Expr, error) {
	if !p.enter() {
		return nil, p.tooDeep
	}
	defer p.leave()
	p.skipWS()
	if p.pos >= len(p.input) {
		return nil, p.errorf("unexpected end of expression")
	}

	ch := p.input[p.pos]

	// Parenthesized
	if ch == '(' {
		p.pos++
		expr, err := p.parseOrExpr()
		if err != nil {
			return nil, err
		}
		p.skipWS()
		if !p.expect(')') {
			return nil, p.errorf("expected ')' to close the parenthesised expression")
		}
		return expr, nil
	}

	// Variable
	if ch == '?' || ch == '$' {
		v := p.readVar()
		return &VarExpr{Name: v}, nil
	}

	// String literal
	if ch == '"' || ch == '\'' {
		t := p.readTermOrVar()
		if p.tripleTermError != nil {
			return nil, p.tripleTermError
		}
		if err := validateStringEscapes(t); err != nil {
			return nil, p.errorf("%s", err)
		}
		return &LiteralExpr{Value: p.resolveTermValue(t)}, nil
	}

	// Numeric
	if ch >= '0' && ch <= '9' || ch == '.' {
		t := p.readTermOrVar()
		return &LiteralExpr{Value: p.resolveTermValue(t)}, nil
	}

	// IRI or triple term
	if ch == '<' {
		if p.pos+1 < len(p.input) && p.input[p.pos+1] == '<' {
			saved := p.pos
			p.pos += 2
			p.skipWS()
			// Check if it's a triple term <<( or a reified triple <<
			if p.pos < len(p.input) && p.input[p.pos] == '(' {
				p.pos++ // skip (
				p.skipWS()
				// Parse inner S, P, O as expressions
				sExpr, err := p.parseExprOrTermInTriple()
				if err != nil {
					return nil, err
				}
				// ExprTripleTermSubject ::= iri | Var (SPARQL 1.2 rule [138])
				switch se := sExpr.(type) {
				case *VarExpr:
					// ok
				case *IRIExpr:
					// ok
				case *LiteralExpr:
					// resolveTermValue may return URIRef wrapped in LiteralExpr
					if se.Value != nil {
						if _, isURI := se.Value.(rdflibgo.URIRef); !isURI {
							return nil, p.errorf("only IRI or variable allowed in subject of triple term expression")
						}
					}
				default:
					return nil, p.errorf("only IRI or variable allowed in subject of triple term expression")
				}
				p.skipWS()
				pExpr, err := p.parseExprOrTermInTriple()
				if err != nil {
					return nil, err
				}
				p.skipWS()
				oExpr, err := p.parseExprOrTermInTriple()
				if err != nil {
					return nil, err
				}
				p.skipWS()
				if p.pos < len(p.input) && p.input[p.pos] == ')' {
					p.pos++
				}
				p.skipWS()
				if p.pos+1 < len(p.input) && p.input[p.pos] == '>' && p.input[p.pos+1] == '>' {
					p.pos += 2
				}
				return &FuncExpr{Name: "TRIPLE", Args: []Expr{sExpr, pExpr, oExpr}}, nil
			}
			// Reified triple << s p o >> in expression context — not allowed
			p.pos = saved
			return nil, p.errorf("reified triple syntax << ... >> not allowed in expressions, use <<( ... )>> for triple terms")
		}
		iri := p.readIRIRef()
		// iriOrFunction ::= iri ArgList? — a following argument list makes this
		// an extension-function call (SPARQL 1.1 §17.6), dispatched at
		// evaluation time through the registry in extfunc.go.
		savedIRI := p.pos
		p.skipWS()
		if p.pos < len(p.input) && p.input[p.pos] == '(' {
			args, err := p.parseFuncArgs()
			if err != nil {
				return nil, err
			}
			// A relative function IRI is resolved against BASE like any
			// other IRIREF (grammar [136] iri, §4.1.1.1), before the name
			// is matched against the xsd casts and the registry.
			if p.base != "" && !iri_.IsAbsolute(iri) {
				iri = iri_.Resolve(p.base, iri)
			}
			return &FuncExpr{Name: strings.ToUpper(iri), IRI: iri, Args: args}, nil
		}
		p.pos = savedIRI
		return &IRIExpr{Value: iri}, nil
	}

	// Boolean or function call
	if p.matchKeywordCI("true") && (p.pos+4 >= len(p.input) || !isNameByte(p.input[p.pos+4])) {
		p.pos += 4
		return &LiteralExpr{Value: rdflibgo.NewLiteral(true)}, nil
	}
	if p.matchKeywordCI("false") && (p.pos+5 >= len(p.input) || !isNameByte(p.input[p.pos+5])) {
		p.pos += 5
		return &LiteralExpr{Value: rdflibgo.NewLiteral(false)}, nil
	}

	// EXISTS / NOT EXISTS
	if p.matchKeywordCI("EXISTS") {
		p.pos += 6
		p.skipWS()
		pat, err := p.parseGroupGraphPattern()
		if err != nil {
			return nil, err
		}
		return &ExistsExpr{Pattern: pat, Not: false}, nil
	}
	if p.matchKeywordCI("NOT") {
		saved := p.pos
		p.pos += 3
		p.skipWS()
		if p.matchKeywordCI("EXISTS") {
			p.pos += 6
			p.skipWS()
			pat, err := p.parseGroupGraphPattern()
			if err != nil {
				return nil, err
			}
			return &ExistsExpr{Pattern: pat, Not: true}, nil
		}
		p.pos = saved
	}

	// Built-in function or prefixed name
	name := p.readFuncName()
	if name == "" {
		return nil, p.errorf("unexpected character in expression: %c", ch)
	}

	p.skipWS()
	if p.pos < len(p.input) && p.input[p.pos] == '(' {
		upperName := strings.ToUpper(name)
		// Resolve prefixed function names (e.g. xsd:integer -> full IRI)
		var fullIRI string
		if idx := strings.Index(name, ":"); idx >= 0 {
			prefix := name[:idx]
			local := unescapePNLocal(name[idx+1:])
			if ns, ok := p.prefixes[prefix]; ok {
				fullIRI = ns + local
				upperName = strings.ToUpper(fullIRI)
			}
		}
		if isAggregateName(upperName) {
			return p.parseAggregateCall(upperName)
		}
		args, err := p.parseFuncArgs()
		if err != nil {
			return nil, err
		}
		return &FuncExpr{Name: upperName, IRI: fullIRI, Args: args}, nil
	}

	// It's a prefixed name used as a value. A bare word is neither that nor a
	// built-in call (those were handled above): grammar [121] PrimaryExpression
	// has no such production, so FILTER(notavar) is a syntax error.
	if !strings.Contains(name, ":") {
		return nil, fmt.Errorf("sparql parse error at pos %d: unexpected %q in expression: %w", p.pos, name, errBareWord)
	}
	resolved := p.resolveTermValue(name)
	if u, ok := resolved.(rdflibgo.URIRef); ok {
		return &IRIExpr{Value: u.Value()}, nil
	}
	return &LiteralExpr{Value: resolved}, nil
}

// parseFuncArgs parses an ArgList — the parser must be positioned on the
// opening '('. It consumes through the matching ')'.
func (p *sparqlParser) parseFuncArgs() ([]Expr, error) {
	p.pos++ // skip '('
	var args []Expr
	for {
		p.skipWS()
		if p.pos < len(p.input) && p.input[p.pos] == ')' {
			p.pos++
			break
		}
		if len(args) > 0 {
			if !p.expect(',') {
				return nil, p.errorf("expected ',' or ')' in function arguments")
			}
		}
		before := p.pos
		arg, err := p.parseOrExpr()
		if err != nil {
			return nil, err
		}
		if p.pos == before {
			return nil, p.errorf("unexpected token in function arguments")
		}
		args = append(args, arg)
	}
	return args, nil
}

func isAggregateName(name string) bool {
	switch name {
	case "COUNT", "SUM", "AVG", "MIN", "MAX", "GROUP_CONCAT", "SAMPLE":
		return true
	}
	return false
}

func (p *sparqlParser) parseAggregateCall(name string) (Expr, error) {
	p.pos++ // skip '('
	p.skipWS()

	fe := &FuncExpr{Name: name}

	// COUNT(*)
	if name == "COUNT" && p.pos < len(p.input) && p.input[p.pos] == '*' {
		p.pos++
		fe.Star = true
		p.skipWS()
		p.expect(')')
		return fe, nil
	}

	// DISTINCT
	if p.matchKeywordCI("DISTINCT") {
		p.pos += 8
		p.skipWS()
		fe.Distinct = true
	}

	// COUNT(DISTINCT *)
	if name == "COUNT" && p.pos < len(p.input) && p.input[p.pos] == '*' {
		p.pos++
		fe.Star = true
		p.skipWS()
		p.expect(')')
		return fe, nil
	}

	// Parse argument
	if p.pos < len(p.input) && p.input[p.pos] != ')' {
		arg, err := p.parseOrExpr()
		if err != nil {
			return nil, err
		}
		fe.Args = append(fe.Args, arg)
	}

	// GROUP_CONCAT separator
	if name == "GROUP_CONCAT" {
		p.skipWS()
		if p.pos < len(p.input) && p.input[p.pos] == ';' {
			p.pos++
			p.skipWS()
			if p.matchKeywordCI("SEPARATOR") {
				p.pos += 9
				p.skipWS()
				p.expect('=')
				p.skipWS()
				sep := p.readTermOrVar()
				lit, ok := p.resolveTermValue(sep).(rdflibgo.Literal)
				if !ok {
					// SEPARATOR takes a string literal (SPARQL 1.1 section 18.2.4.4);
					// a bare word, an IRI or a variable here used to panic.
					return nil, p.errorf("GROUP_CONCAT SEPARATOR needs a string literal, got %q", sep)
				}
				fe.Separator = string(lit.Lexical())
			}
		} else {
			fe.Separator = " " // default separator
		}
	}

	p.skipWS()
	p.expect(')')
	return fe, nil
}

// parseExprOrTermInTriple parses a single term inside a triple term in expression context.
// Handles variables, IRIs, literals, prefixed names, and nested triple terms.
func (p *sparqlParser) parseExprOrTermInTriple() (Expr, error) {
	p.skipWS()
	if p.pos >= len(p.input) {
		return nil, p.errorf("unexpected end in triple term expression")
	}
	ch := p.input[p.pos]
	if ch == '?' || ch == '$' {
		v := p.readVar()
		return &VarExpr{Name: v}, nil
	}
	if ch == '<' {
		if p.pos+1 < len(p.input) && p.input[p.pos+1] == '<' {
			// Nested triple term
			return p.parsePrimaryExpr()
		}
		iri := p.readIRIRef()
		return &IRIExpr{Value: iri}, nil
	}
	if ch == '"' || ch == '\'' {
		t := p.readTermOrVar()
		return &LiteralExpr{Value: p.resolveTermValue(t)}, nil
	}
	// Bnode property lists and collections not allowed in triple term expressions
	if ch == '[' || ch == '(' {
		return nil, p.errorf("bnode property list or collection not allowed in triple term expression")
	}
	// Blank node _:label
	if ch == '_' && p.pos+1 < len(p.input) && p.input[p.pos+1] == ':' {
		t := p.readTermOrVar()
		return &LiteralExpr{Value: p.resolveTermValue(t)}, nil
	}
	// Numeric, boolean, prefixed name
	t := p.readTermOrVar()
	if t == "" {
		return nil, p.errorf("unexpected token in triple term")
	}
	val := p.resolveTermValue(t)
	if val == nil {
		return &LiteralExpr{Value: rdflibgo.NewLiteral(t)}, nil
	}
	if u, ok := val.(rdflibgo.URIRef); ok {
		return &IRIExpr{Value: u.Value()}, nil
	}
	return &LiteralExpr{Value: val}, nil
}
