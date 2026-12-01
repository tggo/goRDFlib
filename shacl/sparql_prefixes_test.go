package shacl

import (
	"errors"
	"testing"
)

// prefixDecls declares two prefixes for the ex: namespace, one per node. No
// Turtle @prefix declares them.
const prefixDecls = `
ex:decl1 sh:declare [ sh:prefix "p1" ; sh:namespace "http://example.org/"^^xsd:anyURI ] .
ex:decl2 sh:declare [ sh:prefix "p2" ; sh:namespace "http://example.org/"^^xsd:anyURI ] .
`

const prefixData = `ex:a a ex:Thing ; ex:size 1 . ex:b a ex:Thing ; ex:size 2 .`

// prefixReport validates prefixData with SHACL-AF on. It returns the report
// and what reached the error handler.
func prefixReport(t *testing.T, shapesTTL string) (ValidationReport, []error) {
	t.Helper()
	var reported []error
	report, err := ValidateContext(t.Context(), afGraph(t, prefixData), afGraph(t, shapesTTL), WithAdvancedFeatures(),
		WithErrorHandler(func(e error) { reported = append(reported, e) }))
	if err != nil {
		t.Fatalf("ValidateContext: %v", err)
	}
	return report, reported
}

// wantOnlyA checks for exactly one result, for ex:a, and no reported error.
func wantOnlyA(t *testing.T, shapesTTL string) {
	t.Helper()
	report, reported := prefixReport(t, shapesTTL)
	if len(reported) != 0 {
		t.Errorf("reported %v, want nothing", reported)
	}
	if len(report.Results) != 1 || !report.Results[0].FocusNode.Equal(exIRI("a")) {
		t.Errorf("got results %v, want one result for ex:a", report.Results)
	}
}

// A SPARQL rule reads its prefixes through sh:prefixes (SHACL-AF §8.6).
func TestAF_SPARQLRule_DeclaredPrefixes(t *testing.T) {
	data := afGraph(t, prefixData)
	shapes := afGraph(t, prefixDecls+`
ex:S a sh:NodeShape ; sh:targetNode ex:a ;
    sh:rule [ a sh:SPARQLRule ; sh:prefixes ex:decl1 ;
        sh:construct "CONSTRUCT { $this p1:copy ?v } WHERE { $this p1:size ?v }" ] .
`)
	if n := applyRules(t, data, shapes); n != 1 {
		t.Errorf("added %d triples, want 1", n)
	}
	if !hasTriple(data, exIRI("a"), exIRI("copy"), Literal("1", XSD+"integer", "")) {
		t.Error("the rule did not infer ex:a ex:copy 1")
	}
}

// So does a SHACL-AF function (SHACL-AF §5.4), for sh:select and for sh:ask.
func TestAF_SPARQLFunction_DeclaredPrefixes(t *testing.T) {
	for name, tc := range map[string]struct{ body, filter string }{
		"sh:select": {`sh:select "SELECT ?v WHERE { $node p1:size ?v }"`, `ex:fn($this) = 1`},
		"sh:ask":    {`sh:ask "ASK { $node p1:size ?v FILTER (?v = 1) }"`, `ex:fn($this)`},
	} {
		t.Run(name, func(t *testing.T) {
			wantOnlyA(t, prefixDecls+`
ex:fn a sh:SPARQLFunction ; sh:prefixes ex:decl1 ;
    sh:parameter [ sh:path ex:node ] ; `+tc.body+` .
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ;
    sh:sparql [ sh:select "SELECT $this WHERE { FILTER (`+tc.filter+`) }" ] .
`)
		})
	}
}

// A prefix that sh:prefixes does not declare is still an error for a rule.
func TestAF_SPARQLRule_UndeclaredPrefixIsReported(t *testing.T) {
	shapes := afGraph(t, prefixDecls+`
ex:S a sh:NodeShape ; sh:targetNode ex:a ;
    sh:rule [ a sh:SPARQLRule ; sh:prefixes ex:decl1 ;
        sh:construct "CONSTRUCT { $this p2:copy ?v } WHERE { $this p2:size ?v }" ] .
`)
	n, err := ApplyRules(afGraph(t, prefixData), shapes)
	if n != 0 || !errors.Is(err, ErrMalformedRule) {
		t.Errorf("ApplyRules = (%d, %v), want (0, ErrMalformedRule)", n, err)
	}
}

// The prefixes of a query come from all the values of sh:prefixes (SHACL
// §5.2.1). Each query here needs a prefix from each of two values, so reading
// only one of them fails.
func TestSPARQLPrefixes_TwoValues(t *testing.T) {
	const where = `{ $this p1:size ?v . $this p2:size 1 }`
	// The query of a computed property: its value nodes must be empty.
	const computed = `
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ; sh:property ex:P .
ex:P a sh:PropertyShape ; sh:path ex:computed ; sh:maxCount 0 ; `
	// A SHACL 1.2 function with one argument.
	const function12 = `
ex:fn a sh:ListParameterExpressionFunction ;
    sh:parameter [ sh:path <http://www.w3.org/ns/shacl-node-expr#arg0> ] ; sh:bodyExpression `
	const named = ` ; sh:property [ sh:path ex:name ; sh:minCount 1 ] `

	for name, shapesTTL := range map[string]string{
		"sh:sparql": `
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ;
    sh:sparql [ sh:prefixes ex:decl1, ex:decl2 ; sh:select "SELECT $this WHERE ` + where + `" ] .`,
		"constraint component": `
ex:Component a sh:ConstraintComponent ;
    sh:parameter [ sh:path ex:flag ] ;
    sh:nodeValidator [ a sh:SPARQLSelectValidator ; sh:prefixes ex:decl1, ex:decl2 ;
        sh:select "SELECT $this WHERE ` + where + `" ] .
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ; ex:flag true .`,
		"sh:values, sh:select": computed +
			`sh:values [ sh:prefixes ex:decl1, ex:decl2 ; sh:select "SELECT ?v WHERE ` + where + `" ] .`,
		"sh:values, sh:sparqlExpr": computed +
			`sh:values [ sh:prefixes ex:decl1, ex:decl2 ; sh:sparqlExpr "IF($this = p1:a && $this = p2:a, 1, ?none)" ] .`,
		"sh:defaultValue": computed +
			`sh:defaultValue [ sh:prefixes ex:decl1, ex:decl2 ; sh:select "SELECT ?v WHERE ` + where + `" ] .`,
		"sh:deactivated": `
ex:S a sh:NodeShape ; sh:targetClass ex:Thing` + named + `;
    sh:deactivated [ sh:prefixes ex:decl1, ex:decl2 ; sh:select "SELECT (true AS ?off) WHERE { $this p1:size ?v . $this p2:size 2 }" ] .`,
		"SHACL 1.2 function, sh:select": function12 +
			`[ sh:prefixes ex:decl1, ex:decl2 ; sh:select "SELECT ?v WHERE { $arg0 p1:size ?v . $arg0 p2:size 1 }" ] .
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ;
    sh:sparql [ sh:select "SELECT $this WHERE { FILTER (ex:fn($this) = 1) }" ] .`,
		"SHACL 1.2 function, sh:sparqlExpr": function12 +
			`[ sh:prefixes ex:decl1, ex:decl2 ; sh:sparqlExpr "$arg0 = p1:a && $arg0 = p2:a" ] .
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ;
    sh:sparql [ sh:select "SELECT $this WHERE { FILTER (ex:fn($this)) }" ] .`,
		"sh:targetNode": `
ex:S a sh:NodeShape` + named + `;
    sh:targetNode [ sh:prefixes ex:decl1, ex:decl2 ; sh:select "SELECT ?this WHERE { ?this p1:size 1 ; p2:size 1 }" ] .`,
		"sh:SPARQLTarget": `
ex:S a sh:NodeShape` + named + `;
    sh:target [ a sh:SPARQLTarget ; sh:prefixes ex:decl1, ex:decl2 ;
        sh:select "SELECT ?this WHERE { ?this p1:size 1 ; p2:size 1 }" ] .`,
		"sh:SPARQLTargetType": `
ex:Type a sh:SPARQLTargetType ; sh:prefixes ex:decl1, ex:decl2 ;
    sh:select "SELECT ?this WHERE { ?this p1:size 1 ; p2:size 1 }" .
ex:S a sh:NodeShape` + named + `; sh:target [ a ex:Type ] .`,
		"sh:SPARQLRule": `
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ; sh:property [ sh:path ex:derived ; sh:maxCount 0 ] ;
    sh:rule [ a sh:SPARQLRule ; sh:prefixes ex:decl1, ex:decl2 ;
        sh:construct "CONSTRUCT { $this p1:derived ?v } WHERE ` + where + `" ] .`,
		"sh:SPARQLFunction": `
ex:fn a sh:SPARQLFunction ; sh:prefixes ex:decl1, ex:decl2 ; sh:parameter [ sh:path ex:node ] ;
    sh:select "SELECT ?v WHERE { $node p1:size ?v . $node p2:size 1 }" .
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ;
    sh:sparql [ sh:select "SELECT $this WHERE { FILTER (ex:fn($this) = 1) }" ] .`,
	} {
		t.Run(name, func(t *testing.T) { wantOnlyA(t, prefixDecls+shapesTTL) })
	}
}

// Two values that give one prefix different namespaces make the shapes graph
// ill-formed (SHACL §5.2.1). Which one is used is not specified, but loading
// the same Turtle again into an in-memory graph must not change the result:
// the blank node labels, which differ on every load, must not decide it.
func TestSPARQLPrefixes_ConflictDoesNotDependOnBlankNodeLabels(t *testing.T) {
	const shapesTTL = `
ex:S a sh:NodeShape ; sh:targetNode ex:a ;
    sh:sparql [ sh:select "SELECT $this WHERE { $this p:size 1 }" ;
        sh:prefixes [ sh:declare [ sh:prefix "p" ; sh:namespace "http://example.org/"^^xsd:anyURI ] ] ,
                    [ sh:declare [ sh:prefix "p" ; sh:namespace "http://example.com/"^^xsd:anyURI ] ] ] .
`
	first, _ := prefixReport(t, shapesTTL)
	for i := range 100 {
		if report, _ := prefixReport(t, shapesTTL); report.Conforms != first.Conforms {
			t.Fatalf("load %d: conforms = %v, but %v on the first load", i+2, report.Conforms, first.Conforms)
		}
	}
}

// ruleAndFunction returns a shape with a rule, and one with a constraint that
// calls a function. Each has one result, for ex:a, when prefix is the
// namespace of ex:. extra is added to the rule and to the function.
func ruleAndFunction(prefix, extra string) map[string]string {
	return map[string]string{
		"rule": `
ex:rule a sh:SPARQLRule ; ` + extra + `
    sh:construct "CONSTRUCT { $this ex:derived ?v } WHERE { $this ` + prefix + `:size ?v FILTER (?v = 1) }" .
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ; sh:rule ex:rule ;
    sh:property [ sh:path ex:derived ; sh:maxCount 0 ] .`,
		"function": `
ex:fn a sh:SPARQLFunction ; ` + extra + ` sh:parameter [ sh:path ex:node ] ;
    sh:select "SELECT ?v WHERE { $node ` + prefix + `:size ?v }" .
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ;
    sh:sparql [ sh:select "SELECT $this WHERE { FILTER (ex:fn($this) = 1) }" ] .`,
	}
}

// Without sh:prefixes, rules and functions use the default declarations, here
// those of an owl:Ontology.
func TestAF_RuleAndFunction_DefaultDeclarations(t *testing.T) {
	for name, shapesTTL := range ruleAndFunction("p1", "") {
		t.Run(name, func(t *testing.T) {
			wantOnlyA(t, prefixDecls+`ex:decl1 a <http://www.w3.org/2002/07/owl#Ontology> .`+shapesTTL)
		})
	}
}

// Declarations found through a single value of sh:prefixes or through the
// second of two, and the default ones, win over the @prefix of the file.
func TestSPARQLPrefixes_DeclarationsWinOverFilePrefixes(t *testing.T) {
	const declare = `sh:declare [ sh:prefix "q" ; sh:namespace "http://example.com/"^^xsd:anyURI ] .`
	for name, tc := range map[string]struct{ decl, extra string }{
		"sh:prefixes":               {"@prefix q: <http://example.org/> .\nex:other " + declare, "sh:prefixes ex:other ;"},
		"sh:prefixes, second value": {prefixDecls + "@prefix q: <http://example.org/> .\nex:other " + declare, "sh:prefixes ex:decl1, ex:other ;"},
		"default":                   {"@prefix q: <http://example.org/> .\nex:other a <http://www.w3.org/2002/07/owl#Ontology> ; " + declare, ""},
	} {
		queries := ruleAndFunction("q", tc.extra)
		queries["sh:sparql"] = `
ex:S a sh:NodeShape ; sh:targetClass ex:Thing ;
    sh:sparql [ ` + tc.extra + ` sh:select "SELECT $this WHERE { $this q:size 1 }" ] .`
		for kind, shapesTTL := range queries {
			t.Run(name+"/"+kind, func(t *testing.T) {
				report, reported := prefixReport(t, tc.decl+shapesTTL)
				// No node has http://example.com/size, and nothing is wrong.
				if len(report.Results) != 0 || len(reported) != 0 {
					t.Errorf("got results %v and reported %v, want neither", report.Results, reported)
				}
			})
		}
	}
}

// The sh:declare and owl:imports of a rule or function are not read just
// because they are on it.
func TestAF_RuleAndFunction_OwnDeclarationsAreNotRead(t *testing.T) {
	for name, extra := range map[string]string{
		"sh:declare":  `sh:declare [ sh:prefix "own" ; sh:namespace "http://example.org/"^^xsd:anyURI ] ;`,
		"owl:imports": `<http://www.w3.org/2002/07/owl#imports> ex:imported ;`,
	} {
		for kind, shapesTTL := range ruleAndFunction("own", extra) {
			t.Run(name+"/"+kind, func(t *testing.T) {
				report, _ := prefixReport(t, shapesTTL+`
ex:imported sh:declare [ sh:prefix "own" ; sh:namespace "http://example.org/"^^xsd:anyURI ] .`)
				if len(report.Results) != 0 {
					t.Errorf("got results %v, want none: the prefix is not declared", report.Results)
				}
			})
		}
	}
}
