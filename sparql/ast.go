package sparql

import (
	rdflibgo "github.com/tggo/goRDFlib"
	"github.com/tggo/goRDFlib/paths"
)

// ParsedQuery is the parsed representation of a SPARQL query.
// Ported from: rdflib.plugins.sparql.parserutils.CompValue
type ParsedQuery struct {
	Type         string // "SELECT", "ASK", "CONSTRUCT", "DESCRIBE"
	Distinct     bool
	Variables    []string // projection vars (nil = *)
	ProjectExprs []ProjectExpr
	Where        Pattern
	OrderBy      []OrderExpr
	Limit        int // -1 = no limit
	Offset       int
	Prefixes     map[string]string // prefix → namespace
	Construct    []TripleTemplate  // CONSTRUCT template
	// Describe lists the DESCRIBE targets: a variable as "?name", an IRI as
	// "<iri>". Empty for DESCRIBE *. EvalQuery answers with the Concise
	// Bounded Description of each resource (describe.go), or with the
	// Describer installed by WithDescriber.
	Describe       []string
	GroupBy        []Expr
	GroupByAliases []string // parallel to GroupBy: variable name if (expr AS ?var), else ""
	// Having is the HAVING condition of a query with a GROUP BY or an
	// aggregate (hasAggregates). The parser makes any other HAVING a filter in
	// Where.
	Having Expr
	// TrailingValues is the VALUES clause that follows the solution modifiers
	// of a grouped query (SPARQL 1.2 §18.2.4.1: it is joined with the grouped
	// solutions, before the SELECT expressions). Set only for a query that
	// groups; on any other query the clause is joined into Where, which gives
	// the same answers and keeps LIMIT pushdown possible.
	TrailingValues *ValuesPattern
	BaseURI        string
	NamedGraphs    map[string]*rdflibgo.Graph // graph IRI → graph data (for GRAPH clause)

	// DatasetClause records the FROM and FROM NAMED declarations, in query
	// order. Empty when the query declares no dataset. The evaluator does not
	// act on it: it is what the query asked for, so that a caller can build
	// the dataset itself, translate the query, or reject a clause it cannot
	// honor. NamedGraphs, by contrast, is data the caller supplies.
	DatasetClause []DatasetClause

	// PreBindSubqueries makes the initial bindings of EvalQuery visible in
	// every subquery, whether it projects the variable or not: a textual
	// substitution of the values into the whole query, which is how SHACL
	// defines pre-binding (§5.3.1). Off, a subquery sees only the initial
	// bindings of the variables it projects (SPARQL 1.1 §18.2.1).
	PreBindSubqueries bool
}

// DatasetClause is a FROM [NAMED] <iri> clause of a query. Prefixed names are
// stored expanded, and a relative IRI is resolved against the query's own BASE
// when it declares one; without a BASE it is stored as written, for the caller
// to resolve against whatever base it considers the query's.
type DatasetClause struct {
	IRI   string
	Named bool
}

// ProjectExpr is a (expr AS ?var) in SELECT.
type ProjectExpr struct {
	Expr Expr
	Var  string
}

// TripleTemplate is a triple pattern used in CONSTRUCT.
type TripleTemplate struct {
	Subject, Predicate, Object string // variable names or N3 terms
}

// OrderExpr is an ORDER BY expression.
type OrderExpr struct {
	Expr Expr
	Desc bool
}

// Pattern represents a WHERE clause pattern.
type Pattern interface {
	isPattern()
}

// BGP is a Basic Graph Pattern.
type BGP struct {
	Triples []Triple
}

func (*BGP) isPattern() {}

// Triple is a triple pattern with possible variables.
type Triple struct {
	Subject, Predicate, Object string // "?var" or N3 term
	PredicatePath              paths.Path
}

// JoinPattern joins two patterns.
type JoinPattern struct {
	Left, Right Pattern
}

func (*JoinPattern) isPattern() {}

// OptionalPattern is a LEFT JOIN.
type OptionalPattern struct {
	Main, Optional Pattern
}

func (*OptionalPattern) isPattern() {}

// UnionPattern is a UNION of two patterns.
type UnionPattern struct {
	Left, Right Pattern
}

func (*UnionPattern) isPattern() {}

// FilterPattern wraps a pattern with a FILTER expression.
type FilterPattern struct {
	Pattern Pattern
	Expr    Expr
}

func (*FilterPattern) isPattern() {}

// BindPattern introduces a new variable binding.
type BindPattern struct {
	Pattern Pattern
	Expr    Expr
	Var     string
	pos     int // byte offset of the BIND keyword, for scope errors found after parsing
}

func (*BindPattern) isPattern() {}

// ValuesPattern provides inline data.
type ValuesPattern struct {
	Vars   []string
	Values [][]rdflibgo.Term
}

func (*ValuesPattern) isPattern() {}

// GraphPattern wraps a pattern inside a GRAPH clause.
type GraphPattern struct {
	Name    string // graph name (variable or IRI)
	Pattern Pattern
}

func (*GraphPattern) isPattern() {}

// ServicePattern is SERVICE [SILENT] VarOrIri { pattern } (SPARQL 1.1 Federated
// Query §2). The engine never contacts the endpoint itself: evaluation goes
// through the ServiceHandler installed with WithServiceHandler, and fails with
// ErrServiceUnsupported when there is none (see service.go).
type ServicePattern struct {
	// Endpoint is "?var" or the endpoint IRI as "<iri>" (or a prefixed name,
	// resolved against the query's prefixes at evaluation).
	Endpoint string
	Silent   bool
	Pattern  Pattern
	// Text is the group graph pattern as written in the query, braces
	// included: what a handler sends to a remote endpoint.
	Text string
}

func (*ServicePattern) isPattern() {}

// MinusPattern removes solutions from left that are compatible with right.
type MinusPattern struct {
	Left, Right Pattern
}

func (*MinusPattern) isPattern() {}

// SubqueryPattern wraps a sub-SELECT query as a pattern.
type SubqueryPattern struct {
	Query *ParsedQuery
}

func (*SubqueryPattern) isPattern() {}

// Expr is a filter/bind expression.
type Expr interface {
	isExpr()
}

type VarExpr struct{ Name string }

func (*VarExpr) isExpr() {}

type LiteralExpr struct{ Value rdflibgo.Term }

func (*LiteralExpr) isExpr() {}

type IRIExpr struct{ Value string }

func (*IRIExpr) isExpr() {}

type BinaryExpr struct {
	Op          string // "=", "!=", "<", ">", "<=", ">=", "&&", "||", "+", "-", "*", "/"
	Left, Right Expr
}

func (*BinaryExpr) isExpr() {}

type UnaryExpr struct {
	Op  string // "!", "-"
	Arg Expr
}

func (*UnaryExpr) isExpr() {}

type FuncExpr struct {
	Name      string
	Args      []Expr
	Distinct  bool   // COUNT(DISTINCT ?x)
	Separator string // GROUP_CONCAT(... ; SEPARATOR=",")
	Star      bool   // COUNT(*)
	IRI       string // full IRI, verbatim, when the call was written as <iri>(...) or prefix:local(...)

	// Fn is a query-scoped extension function bound by ParsedQuery.BindFunctions.
	// When set it is called instead of consulting the global registry. It is
	// written before evaluation starts and only read thereafter.
	Fn Function

	// FnCtx is Fn for a function bound by ParsedQuery.BindContextFunctions,
	// which receives the evaluation's context. At most one of Fn and FnCtx is
	// set: the binding made last wins.
	FnCtx ContextFunction
}

func (*FuncExpr) isExpr() {}

// ExistsExpr evaluates EXISTS { pattern } or NOT EXISTS { pattern }.
type ExistsExpr struct {
	Pattern Pattern
	Not     bool
}

func (*ExistsExpr) isExpr() {}

// --- SPARQL 1.1 Update AST types ---

// ParsedUpdate is the parsed representation of a SPARQL Update request.
type ParsedUpdate struct {
	Operations []UpdateOperation
	Prefixes   map[string]string
	BaseURI    string

	// scopes[i] is the prologue (PREFIX and BASE declarations) in force for
	// Operations[i]: each operation of a request may redeclare them. Set by
	// the parser; a ParsedUpdate built by hand has none and every operation
	// then uses Prefixes and BaseURI. Never written after parsing, so one
	// ParsedUpdate may be evaluated from several goroutines.
	scopes []updateScope
}

// updateScope is the prologue of one update operation.
type updateScope struct {
	prefixes map[string]string
	base     string
}

// UpdateOperation is a single SPARQL Update operation.
type UpdateOperation interface{ isUpdateOp() }

// InsertDataOp represents INSERT DATA { quads }.
type InsertDataOp struct{ Quads []QuadPattern }

func (*InsertDataOp) isUpdateOp() {}

// DeleteDataOp represents DELETE DATA { quads }.
type DeleteDataOp struct{ Quads []QuadPattern }

func (*DeleteDataOp) isUpdateOp() {}

// DeleteWhereOp represents DELETE WHERE { quads }. The grammar has no USING
// for it; Using is set by a caller that supplies the dataset another way
// (SPARQL 1.1 Protocol using-graph-uri / using-named-graph-uri, §2.2.3) and
// restricts what the WHERE part matches, as USING does for ModifyOp.
type DeleteWhereOp struct {
	Quads []QuadPattern
	Using []UsingClause
	// With is the IRI of a WITH clause. The parser has already applied it to
	// the default-graph quads; it is kept so a caller can see that the update
	// named a graph (the Protocol's using-graph-uri must not meet it, §2.2.3).
	With string
}

func (*DeleteWhereOp) isUpdateOp() {}

// ModifyOp represents DELETE { } INSERT { } WHERE { } with optional WITH/USING.
type ModifyOp struct {
	With   string        // WITH <graph>
	Delete []QuadPattern // DELETE template
	Insert []QuadPattern // INSERT template
	Using  []UsingClause // USING clauses
	Where  Pattern       // WHERE clause
}

func (*ModifyOp) isUpdateOp() {}

// GraphMgmtOp represents CLEAR, DROP, CREATE, LOAD, ADD, MOVE, COPY.
type GraphMgmtOp struct {
	Op     string // CLEAR, DROP, CREATE, LOAD, ADD, MOVE, COPY
	Silent bool
	Target string // graph IRI, DEFAULT, NAMED, ALL
	Source string // for ADD/MOVE/COPY source
	Into   string // for LOAD INTO GRAPH <g>
}

func (*GraphMgmtOp) isUpdateOp() {}

// QuadPattern groups triples under a graph name ("" = default graph).
type QuadPattern struct {
	Graph   string // "" = default graph
	Triples []Triple
}

// UsingClause is a USING [NAMED] <iri> clause.
type UsingClause struct {
	IRI   string
	Named bool
}
