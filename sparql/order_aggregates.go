package sparql

import "strconv"

// orderAggregates returns the ORDER BY conditions of q with each aggregate
// replaced by an internal variable, and the aggregates, those of variable
// orderAggregateVar(i) at index i. Solutions are sorted after grouping, when
// the members of a group are gone, so evalAggregation binds the variables
// (SPARQL 1.1 §18.2.4.1 replaces aggregates in the same way). q is not
// changed: it may be evaluated concurrently.
func orderAggregates(q *ParsedQuery) ([]OrderExpr, []*FuncExpr) {
	var aggs []*FuncExpr
	order := make([]OrderExpr, len(q.OrderBy))
	for i, ob := range q.OrderBy {
		order[i] = OrderExpr{Expr: replaceAggregates(ob.Expr, &aggs), Desc: ob.Desc}
	}
	return order, aggs
}

func orderAggregateVar(i int) string { return internalVarMark + "order:" + strconv.Itoa(i) }

// replaceAggregates returns expr with its aggregates replaced, and appends
// them to aggs. It copies the nodes it changes.
func replaceAggregates(expr Expr, aggs *[]*FuncExpr) Expr {
	if !containsAggregate(expr) {
		return expr
	}
	switch e := expr.(type) {
	case *FuncExpr:
		if isAggregateFuncName(e.Name) {
			*aggs = append(*aggs, e)
			return &VarExpr{Name: orderAggregateVar(len(*aggs) - 1)}
		}
		f := *e
		f.Args = make([]Expr, len(e.Args))
		for i, a := range e.Args {
			f.Args[i] = replaceAggregates(a, aggs)
		}
		return &f
	case *BinaryExpr:
		return &BinaryExpr{Op: e.Op, Left: replaceAggregates(e.Left, aggs), Right: replaceAggregates(e.Right, aggs)}
	case *UnaryExpr:
		return &UnaryExpr{Op: e.Op, Arg: replaceAggregates(e.Arg, aggs)}
	}
	return expr
}
