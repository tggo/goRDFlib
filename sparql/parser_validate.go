package sparql

import (
	"fmt"
	"strings"
)

func (p *sparqlParser) validate(q *ParsedQuery) error {
	// Validate nested aggregates in project expressions
	for _, pe := range q.ProjectExprs {
		if err := validateNoNestedAggregates(pe.Expr); err != nil {
			return err
		}
	}

	if q.Type == "SELECT" {
		// SELECT * with GROUP BY is invalid
		if q.Variables == nil && len(q.GroupBy) > 0 {
			return fmt.Errorf("sparql parse error: SELECT * not allowed with GROUP BY")
		}

		// With GROUP BY, all selected variables must be grouped or aggregated
		if len(q.GroupBy) > 0 && q.Variables != nil {
			grouped := make(map[string]bool)
			for _, g := range q.GroupBy {
				if ve, ok := g.(*VarExpr); ok {
					grouped[ve.Name] = true
				}
			}
			for _, alias := range q.GroupByAliases {
				if alias != "" {
					grouped[alias] = true
				}
			}
			// Variables from project expressions (aggregates) are ok
			for _, pe := range q.ProjectExprs {
				grouped[pe.Var] = true
			}
			if q.TrailingValues != nil {
				for _, tv := range q.TrailingValues.Vars {
					grouped[tv] = true
				}
			}
			for _, v := range q.Variables {
				if !grouped[v] {
					return fmt.Errorf("sparql parse error: variable ?%s not in GROUP BY or aggregate", v)
				}
			}
		}

		if err := validateImplicitGroup(q); err != nil {
			return err
		}

		// Duplicate AS variables
		seen := make(map[string]bool)
		for _, pe := range q.ProjectExprs {
			if seen[pe.Var] {
				return fmt.Errorf("sparql parse error: duplicate variable ?%s in SELECT", pe.Var)
			}
			seen[pe.Var] = true
		}

		// Validate that project expressions only reference grouped variables or aggregates
		if len(q.GroupBy) > 0 {
			grouped := make(map[string]bool)
			for _, g := range q.GroupBy {
				if ve, ok := g.(*VarExpr); ok {
					grouped[ve.Name] = true
				}
			}
			for _, alias := range q.GroupByAliases {
				if alias != "" {
					grouped[alias] = true
				}
			}
			if q.TrailingValues != nil {
				// The trailing VALUES is joined after grouping.
				for _, tv := range q.TrailingValues.Vars {
					grouped[tv] = true
				}
			}
			for _, pe := range q.ProjectExprs {
				if !containsAggregate(pe.Expr) {
					// Check that all variable references are grouped
					refs := collectExprVars(pe.Expr)
					for v := range refs {
						if !grouped[v] {
							return fmt.Errorf("sparql parse error: variable ?%s in expression not in GROUP BY", v)
						}
					}
				}
			}
		}

		// Scope conflict: a SELECT expression may not assign a variable that is
		// already in scope. After GROUP BY the scope is only what the group
		// keys expose (SPARQL 1.2 §18.2.4.1; syntax tests group-by-scope-*):
		// `SELECT (1 AS ?z) {?s :p ?z} GROUP BY ?s` is legal because ?z is
		// not a key, `GROUP BY ?z` or `GROUP BY (1 AS ?z)` is not.
		inScope := map[string]bool{}
		if len(q.GroupBy) > 0 {
			for _, g := range q.GroupBy {
				if ve, ok := g.(*VarExpr); ok {
					inScope[ve.Name] = true
				}
			}
			for _, alias := range q.GroupByAliases {
				if alias != "" {
					inScope[alias] = true
				}
			}
		} else if q.Where != nil {
			inScope = collectPatternVars(q.Where)
		}
		if q.TrailingValues != nil {
			for _, tv := range q.TrailingValues.Vars {
				inScope[tv] = true
			}
		}
		for _, pe := range q.ProjectExprs {
			if inScope[pe.Var] {
				return fmt.Errorf("sparql parse error: variable ?%s already defined in inner scope", pe.Var)
			}
		}
	}
	return nil
}

// validateImplicitGroup checks what a SELECT without GROUP BY projects when an
// aggregate, in HAVING and ORDER BY too, makes its solutions one group: not a
// plain variable (§11.4). A trailing VALUES is joined after grouping, so its
// variables are not plain ones.
func validateImplicitGroup(q *ParsedQuery) error {
	if len(q.GroupBy) > 0 || !hasAggregates(q) {
		return nil
	}
	if q.Variables == nil {
		return fmt.Errorf("sparql parse error: SELECT * not allowed with an aggregate in HAVING or ORDER BY")
	}
	projected := make(map[string]bool)
	for _, pe := range q.ProjectExprs {
		projected[pe.Var] = true
	}
	if q.TrailingValues != nil {
		for _, tv := range q.TrailingValues.Vars {
			projected[tv] = true
		}
	}
	for _, v := range q.Variables {
		if !projected[v] {
			return fmt.Errorf("sparql parse error: variable ?%s must be aggregated (no GROUP BY)", v)
		}
	}
	return nil
}

// validateBindScope checks that BIND variables don't conflict with variables already in scope.
func validateBindScope(p Pattern) error {
	if p == nil {
		return nil
	}
	switch pat := p.(type) {
	case *BindPattern:
		// Check if BIND variable is already used in the inner pattern
		vars := collectPatternVars(pat.Pattern)
		if vars[pat.Var] {
			return fmt.Errorf("sparql parse error at pos %d: BIND variable ?%s already in scope (SPARQL 1.1 section 18.2.1)", pat.pos, pat.Var)
		}
		return validateBindScope(pat.Pattern)
	case *JoinPattern:
		if err := validateBindScope(pat.Left); err != nil {
			return err
		}
		return validateBindScope(pat.Right)
	case *OptionalPattern:
		if err := validateBindScope(pat.Main); err != nil {
			return err
		}
		return validateBindScope(pat.Optional)
	case *UnionPattern:
		if err := validateBindScope(pat.Left); err != nil {
			return err
		}
		return validateBindScope(pat.Right)
	case *FilterPattern:
		return validateBindScope(pat.Pattern)
	case *MinusPattern:
		if err := validateBindScope(pat.Left); err != nil {
			return err
		}
		return validateBindScope(pat.Right)
	case *ServicePattern:
		return validateBindScope(pat.Pattern)
	case *SubqueryPattern:
		return validateBindScope(pat.Query.Where)
	}
	return nil
}

func collectPatternVars(p Pattern) map[string]bool {
	vars := make(map[string]bool)
	collectVarsInto(p, vars)
	return vars
}

func collectVarsInto(p Pattern, vars map[string]bool) {
	if p == nil {
		return
	}
	switch pat := p.(type) {
	case *BGP:
		for _, t := range pat.Triples {
			for _, term := range [3]string{t.Subject, t.Predicate, t.Object} {
				if strings.HasPrefix(term, "<<( ") {
					collectTripleTermVars(term, vars)
				} else if strings.HasPrefix(term, "?") {
					vars[term[1:]] = true
				}
			}
		}
	case *GraphPattern:
		// §18.2.1: GRAPH ?g { P } has the variables of P and ?g.
		collectVarsInto(pat.Pattern, vars)
		if strings.HasPrefix(pat.Name, "?") {
			vars[pat.Name[1:]] = true
		}
	case *ValuesPattern:
		for _, v := range pat.Vars {
			vars[v] = true
		}
	case *MinusPattern:
		// The right side of MINUS never contributes variables (§18.2.1).
		collectVarsInto(pat.Left, vars)
	case *JoinPattern:
		collectVarsInto(pat.Left, vars)
		collectVarsInto(pat.Right, vars)
	case *OptionalPattern:
		collectVarsInto(pat.Main, vars)
		collectVarsInto(pat.Optional, vars)
	case *UnionPattern:
		collectVarsInto(pat.Left, vars)
		collectVarsInto(pat.Right, vars)
	case *FilterPattern:
		collectVarsInto(pat.Pattern, vars)
	case *BindPattern:
		collectVarsInto(pat.Pattern, vars)
		vars[pat.Var] = true
	case *ServicePattern:
		collectVarsInto(pat.Pattern, vars)
		if strings.HasPrefix(pat.Endpoint, "?") {
			vars[pat.Endpoint[1:]] = true
		}
	case *SubqueryPattern:
		for _, v := range pat.Query.Variables {
			vars[v] = true
		}
	}
}

// collectTripleTermVars adds the variables of a "<<( s p o )>>" pattern string.
// Quoted strings and IRIs are skipped, so "a ?b" is no variable.
func collectTripleTermVars(s string, vars map[string]bool) {
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"' || c == '\'':
			for i++; i < len(s) && s[i] != c; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case c == '<' && i+1 < len(s) && s[i+1] != '<' && s[i+1] != '(' && s[i+1] != ' ' && s[i+1] != '=':
			for i++; i < len(s) && s[i] != '>'; i++ {
			}
		case c == '?' || c == '$':
			j := i + 1
			for j < len(s) && isNameByte(s[j]) {
				j++
			}
			if j > i+1 {
				vars[s[i+1:j]] = true
			}
			i = j - 1
		}
	}
}

func collectExprVars(expr Expr) map[string]bool {
	vars := make(map[string]bool)
	collectExprVarsInto(expr, vars)
	return vars
}

func collectExprVarsInto(expr Expr, vars map[string]bool) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *VarExpr:
		vars[e.Name] = true
	case *BinaryExpr:
		collectExprVarsInto(e.Left, vars)
		collectExprVarsInto(e.Right, vars)
	case *UnaryExpr:
		collectExprVarsInto(e.Arg, vars)
	case *FuncExpr:
		if !isAggregateFuncName(e.Name) {
			for _, a := range e.Args {
				collectExprVarsInto(a, vars)
			}
		}
		// Don't descend into aggregate function args
	}
}

func validateConstructWhere(p Pattern) error {
	if p == nil {
		return nil
	}
	switch pat := p.(type) {
	case *BGP:
		return nil // simple BGP is fine
	case *JoinPattern:
		if err := validateConstructWhere(pat.Left); err != nil {
			return err
		}
		return validateConstructWhere(pat.Right)
	case *FilterPattern:
		return fmt.Errorf("sparql parse error: FILTER not allowed in CONSTRUCT WHERE")
	default:
		return fmt.Errorf("sparql parse error: complex pattern not allowed in CONSTRUCT WHERE")
	}
}

// validateNoNestedAggregates checks that aggregate expressions don't contain nested aggregates.
func validateNoNestedAggregates(expr Expr) error {
	switch e := expr.(type) {
	case *FuncExpr:
		if isAggregateFuncName(e.Name) {
			// Check that arguments don't contain aggregates
			for _, a := range e.Args {
				if containsAggregate(a) {
					return fmt.Errorf("sparql parse error: nested aggregate functions not allowed")
				}
			}
		}
		for _, a := range e.Args {
			if err := validateNoNestedAggregates(a); err != nil {
				return err
			}
		}
	case *BinaryExpr:
		if err := validateNoNestedAggregates(e.Left); err != nil {
			return err
		}
		return validateNoNestedAggregates(e.Right)
	case *UnaryExpr:
		return validateNoNestedAggregates(e.Arg)
	}
	return nil
}

// validateTripleTerms validates triple term constraints in patterns.
func validateTripleTerms(p Pattern) error {
	if p == nil {
		return nil
	}
	switch pat := p.(type) {
	case *BGP:
		for _, t := range pat.Triples {
			if err := validateTripleTermString(t.Subject, "subject"); err != nil {
				return err
			}
			if err := validateTripleTermString(t.Object, "object"); err != nil {
				return err
			}
		}
	case *JoinPattern:
		if err := validateTripleTerms(pat.Left); err != nil {
			return err
		}
		return validateTripleTerms(pat.Right)
	case *OptionalPattern:
		if err := validateTripleTerms(pat.Main); err != nil {
			return err
		}
		return validateTripleTerms(pat.Optional)
	case *UnionPattern:
		if err := validateTripleTerms(pat.Left); err != nil {
			return err
		}
		return validateTripleTerms(pat.Right)
	case *FilterPattern:
		return validateTripleTerms(pat.Pattern)
	case *BindPattern:
		return validateTripleTerms(pat.Pattern)
	case *ValuesPattern:
		return nil
	case *ServicePattern:
		return validateTripleTerms(pat.Pattern)
	case *SubqueryPattern:
		return validateTripleTerms(pat.Query.Where)
	}
	return nil
}

// validateTripleTermData checks that a triple term in DATA context conforms to
// SPARQL 1.2 rule [122-124]: TripleTermDataSubject must be IRI only.
func validateTripleTermData(s string) error {
	if !strings.HasPrefix(s, "<<( ") {
		return nil
	}
	inner := s[4 : len(s)-4]
	parts := splitTripleTermParts(inner)
	if len(parts) != 3 {
		return nil
	}
	subj := parts[0]
	// TripleTermDataSubject ::= iri (rule [123]) — no bnodes, literals, variables, or nested triple terms
	if strings.HasPrefix(subj, "_:") || strings.HasPrefix(subj, "\"") || strings.HasPrefix(subj, "'") ||
		strings.HasPrefix(subj, "?") || strings.HasPrefix(subj, "$") || strings.HasPrefix(subj, "<<(") {
		return fmt.Errorf("sparql parse error: only IRI allowed as subject in triple term data, got %s", subj)
	}
	// Recursively validate nested triple terms in object position
	obj := parts[2]
	if strings.HasPrefix(obj, "<<( ") {
		return validateTripleTermData(obj)
	}
	return nil
}

// validateTripleTermString checks that a triple term string is valid:
// - No collection syntax inside triple terms
// - Subject of triple term must not be a literal or another triple term
func validateTripleTermString(s, position string) error {
	if !strings.HasPrefix(s, "<<( ") {
		return nil
	}
	inner := s[4 : len(s)-4]
	parts := splitTripleTermParts(inner)
	if len(parts) != 3 {
		return nil
	}
	// Check subject: must not be a literal
	subj := parts[0]
	if strings.HasPrefix(subj, "\"") || strings.HasPrefix(subj, "'") {
		return fmt.Errorf("sparql parse error: literal in subject position of triple term")
	}
	if strings.HasPrefix(subj, "<<( ") {
		return fmt.Errorf("sparql parse error: triple term in subject position of triple term")
	}
	// Check for collection syntax inside
	for _, p := range parts {
		if strings.HasPrefix(p, "?.coll") {
			return fmt.Errorf("sparql parse error: collection syntax not allowed inside triple term")
		}
	}
	// Recursively validate nested triple terms
	for _, p := range parts {
		if strings.HasPrefix(p, "<<( ") {
			if err := validateTripleTermString(p, "nested"); err != nil {
				return err
			}
		}
	}
	return nil
}

// unescapePNLocal removes backslash escapes from PN_LOCAL_ESC sequences.
func unescapePNLocal(s string) string {
	if !strings.ContainsAny(s, `\%`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			b.WriteByte(s[i+1])
			i++
		} else if s[i] == '%' && i+2 < len(s) {
			// Keep percent encoding as-is in the URI
			b.WriteString(s[i : i+3])
			i += 2
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// isPNLocalEscChar returns true if the char can be escaped with \ in PN_LOCAL.
func isPNLocalEscChar(ch byte) bool {
	return strings.ContainsRune(`_~.-!$&'()*+,;=/?#@%`, rune(ch))
}

// collectDataBnodeLabels extracts bnode labels only from DATA operations (INSERT DATA/DELETE DATA).
// Bnode reuse across DATA operations is a syntax error per spec.
func collectDataBnodeLabels(op UpdateOperation) map[string]bool {
	labels := make(map[string]bool)
	var collectFromTriples func(triples []Triple)
	collectFromTriples = func(triples []Triple) {
		for _, t := range triples {
			if strings.HasPrefix(t.Subject, "_:") {
				labels[t.Subject[2:]] = true
			}
			if strings.HasPrefix(t.Object, "_:") {
				labels[t.Object[2:]] = true
			}
		}
	}
	var collectFromQuads func(quads []QuadPattern)
	collectFromQuads = func(quads []QuadPattern) {
		for _, qp := range quads {
			collectFromTriples(qp.Triples)
		}
	}
	switch o := op.(type) {
	case *InsertDataOp:
		collectFromQuads(o.Quads)
	case *DeleteDataOp:
		collectFromQuads(o.Quads)
	}
	return labels
}
