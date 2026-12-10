package shacl

import (
	"errors"
	"testing"
)

// A user variable named like the translation's own must not be the same
// variable as the first body blank node.
func TestSRLUserVariableDoesNotCollideWithGeneratedOne(t *testing.T) {
	t.Parallel()
	got := srlRun(t, srlP+`RULE { ?s :ok :yes } WHERE { ?s :p _:b . ?s :q ?srl_bnode_0 }`,
		srlD+`:a :p :x ; :q :y .`)
	srlWant(t, got, `:a :ok :yes`)

	got = srlRun(t, srlP+`RULE { :stats :n ?n } WHERE { ?srl_group_1 :v ?v GROUP { ?x :v ?w } [ ?n := COUNT(*) ] }`,
		srlD+`:a :v 1 . :b :v 2 .`)
	srlWant(t, got, `:stats :n "2"^^integer`)
}

// ?k is bound outside the group, but the group pattern is a subquery that does
// not bind it: the group has an unbound key and infers nothing. It is now
// refused instead of accepted.
func TestSRLGroupKeyMustBeBoundByTheGroupPattern(t *testing.T) {
	t.Parallel()
	rs, err := ParseSRL(srlP + `RULE { ?k :n ?n } WHERE { ?k a :K GROUP BY ?k { ?x :p ?v } [ ?n := COUNT(*) ] }`)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckWellformed(rs); !errors.Is(err, ErrSRLNotWellFormed) {
		t.Errorf("CheckWellformed = %v, want ErrSRLNotWellFormed", err)
	}
}

func TestSRLCommentInsideSet(t *testing.T) {
	t.Parallel()
	got := srlRun(t, srlP+"RULE { ?s :double ?d } WHERE { ?s :v ?v SET ( ?d := ?v * 2 # twice\n ) }",
		srlD+`:a :v 3 .`)
	srlWant(t, got, `:a :double "6"^^integer`)
	got = srlRun(t, srlP+"RULE { ?s :big :yes } WHERE { ?s :v ?v FILTER ( ?v > 1 # at least two\n ) }",
		srlD+`:a :v 3 .`)
	srlWant(t, got, `:a :big :yes`)
}

func TestSRLMalformedNumbersAreSyntaxErrors(t *testing.T) {
	t.Parallel()
	for name, obj := range map[string]string{
		"sign without digits": "-.",
		"plus alone":          "+ ",
		"exponent no digits":  "1e",
		"exponent sign only":  "1e+",
	} {
		_, err := ParseSRL(srlP + `RULE { ?s :p ` + obj + ` } WHERE { ?s ?q ?o }`)
		if !errors.Is(err, ErrSRLSyntax) {
			t.Errorf("%s (%q): got %v, want ErrSRLSyntax", name, obj, err)
		}
	}
	for _, ok := range []string{"1", "-1", "+1.5", ".5", "1e5", "1.5E-3", "-0.25"} {
		if _, err := ParseSRL(srlP + `RULE { ?s :p ` + ok + ` } WHERE { ?s ?q ?o }`); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
}
