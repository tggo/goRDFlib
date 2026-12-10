package endpoint

import "github.com/tggo/goRDFlib/sparql"

// The engine gives a sub-SELECT a prologue of its own: it resolves a relative
// IRI in the sub-SELECT (GRAPH <g>, FROM-less IRIs in patterns) against the
// sub-SELECT's BaseURI, which the parser fills from the request's BASE
// declaration only. A request without BASE gets the service base from this
// package after parsing, so every sub-SELECT of the request has to be given
// it too, or GRAPH <g> inside a subquery names "g" while the same pattern one
// level up names <base/g>.

// inheritBaseQuery gives every sub-SELECT of q without a base the base.
func inheritBaseQuery(q *sparql.ParsedQuery, base string) {
	if q == nil {
		return
	}
	inheritBase(q.Where, base)
	for _, pe := range q.ProjectExprs {
		inheritBaseExpr(pe.Expr, base)
	}
	for _, e := range q.GroupBy {
		inheritBaseExpr(e, base)
	}
	inheritBaseExpr(q.Having, base)
	for _, o := range q.OrderBy {
		inheritBaseExpr(o.Expr, base)
	}
}

// inheritBase walks the pattern tree. Every place a pattern can hide is
// covered: the group patterns (join, OPTIONAL, UNION, MINUS, FILTER, BIND,
// GRAPH, SERVICE, sub-SELECT) and, through inheritBaseExpr, every expression
// kind that holds an expression or a pattern (binary, unary, function call and
// EXISTS; the remaining kinds are leaves: variable, literal, IRI). Expressions
// are reached from FILTER, BIND, projections, GROUP BY, HAVING and ORDER BY.
// IN, NOT IN, COALESCE and the aggregates are FuncExpr or BinaryExpr, so
// their arguments are covered. A new Pattern or Expr type must be added here.
func inheritBase(p sparql.Pattern, base string) {
	switch x := p.(type) {
	case *sparql.JoinPattern:
		inheritBase(x.Left, base)
		inheritBase(x.Right, base)
	case *sparql.OptionalPattern:
		inheritBase(x.Main, base)
		inheritBase(x.Optional, base)
	case *sparql.UnionPattern:
		inheritBase(x.Left, base)
		inheritBase(x.Right, base)
	case *sparql.MinusPattern:
		inheritBase(x.Left, base)
		inheritBase(x.Right, base)
	case *sparql.FilterPattern:
		inheritBase(x.Pattern, base)
		inheritBaseExpr(x.Expr, base)
	case *sparql.BindPattern:
		inheritBase(x.Pattern, base)
		inheritBaseExpr(x.Expr, base)
	case *sparql.GraphPattern:
		inheritBase(x.Pattern, base)
	case *sparql.ServicePattern:
		inheritBase(x.Pattern, base)
	case *sparql.SubqueryPattern:
		if x.Query != nil && x.Query.BaseURI == "" {
			x.Query.BaseURI = base
		}
		inheritBaseQuery(x.Query, base)
	}
}

func inheritBaseExpr(e sparql.Expr, base string) {
	switch x := e.(type) {
	case *sparql.BinaryExpr:
		inheritBaseExpr(x.Left, base)
		inheritBaseExpr(x.Right, base)
	case *sparql.UnaryExpr:
		inheritBaseExpr(x.Arg, base)
	case *sparql.FuncExpr:
		for _, a := range x.Args {
			inheritBaseExpr(a, base)
		}
	case *sparql.ExistsExpr:
		inheritBase(x.Pattern, base)
	}
}
