package endpoint

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/tggo/goRDFlib/internal/iri"
	"github.com/tggo/goRDFlib/sparql"
	"github.com/tggo/goRDFlib/store"
)

// update evaluates an update request.
func (x *exchange) update(req *protocolRequest) error {
	h := x.h
	u, err := sparql.ParseUpdate(req.text)
	if err != nil {
		return httpErrf(http.StatusBadRequest, "%s", withLineColumn(err.Error(), req.text))
	}
	if u.BaseURI == "" {
		u.BaseURI = h.baseIRI(x.r)
	}
	if err := checkGraphRefs(u); err != nil {
		return err
	}
	if err := normalizeGraphNames(u, u.BaseURI); err != nil {
		return err
	}

	if len(req.defaultGraphs) > 0 || len(req.namedGraphs) > 0 {
		// SPARQL 1.1 Protocol §2.2.3: the parameters define the dataset of every
		// operation with a WHERE clause, and must not meet USING or WITH.
		using := make([]sparql.UsingClause, 0, len(req.defaultGraphs)+len(req.namedGraphs))
		for _, g := range req.defaultGraphs {
			using = append(using, sparql.UsingClause{IRI: g})
		}
		for _, g := range req.namedGraphs {
			using = append(using, sparql.UsingClause{IRI: g, Named: true})
		}
		for _, op := range u.Operations {
			if m, ok := op.(*sparql.ModifyOp); ok && (m.With != "" || len(m.Using) > 0) {
				return httpErrf(http.StatusBadRequest,
					"using-graph-uri and using-named-graph-uri must not be combined with USING, USING NAMED or WITH in the update (SPARQL 1.1 Protocol §2.2.3)")
			}
		}
		for _, op := range u.Operations {
			switch m := op.(type) {
			case *sparql.ModifyOp:
				m.Using = using
			case *sparql.DeleteWhereOp:
				m.Using = using
			}
		}
	}

	if h.cfg.loader == nil {
		for _, op := range u.Operations {
			if g, ok := op.(*sparql.GraphMgmtOp); ok && g.Op == "LOAD" && !g.Silent {
				// Refused before anything runs, so the request is not left
				// half applied.
				return httpErr(http.StatusForbidden, ErrLoadDisabled)
			}
		}
	}

	ctx, cancel := h.cfg.evalContext(x.r.Context(), h.cfg.updateTimeout)
	defer cancel()
	if err := h.lock.lock(ctx); err != nil {
		return evalError(ctx, err)
	}
	err = func() error {
		// Deferred, so that a panic in the engine does not leave the lock held.
		defer h.lock.unlock()
		base, err := h.backend.updateDataset(ctx)
		if err != nil {
			return storeFailure{err}
		}
		ds := *base
		ds.Loader = h.cfg.loader
		// USING <default> must read the default graph, which the engine only
		// finds as a map entry. The entry is visible for this update alone.
		removeAlias := aliasDefaultGraph(&ds, u)
		uerr := sparql.EvalUpdateContext(ctx, &ds, u)
		removeAlias()
		// Committed whether the update failed or not, and not under the
		// update's deadline: graphs it created must not be left half saved.
		cerr := h.backend.commit(context.WithoutCancel(ctx), &ds)
		if uerr != nil {
			return uerr
		}
		if cerr != nil {
			return storeFailure{cerr}
		}
		return nil
	}()
	if err != nil {
		var sf storeFailure
		if errors.As(err, &sf) {
			return httpErrf(http.StatusInternalServerError, "update failed: the store failed: %w", sf.err)
		}
		if errors.Is(err, sparql.ErrQueryCancelled) {
			return evalError(ctx, err)
		}
		if errors.Is(err, sparql.ErrTooManySolutions) {
			return tooManySolutions(err)
		}
		if serr := serviceError(err); serr != nil {
			return serr
		}
		if isRejectedUpdate(err) {
			return httpErrf(http.StatusBadRequest, "update failed: %w", err)
		}
		// The engine returns store errors as they come, so anything it did
		// not reject by itself is the store's.
		return httpErrf(http.StatusInternalServerError, "update failed: %w", err)
	}
	x.w.Header().Set("Cache-Control", "no-store")
	x.w.WriteHeader(http.StatusNoContent)
	return nil
}

// storeFailure marks an error of the backing store that happened outside the
// update engine (listing graphs, committing created graphs).
type storeFailure struct{ err error }

func (e storeFailure) Error() string { return e.err.Error() }
func (e storeFailure) Unwrap() error { return e.err }

// isRejectedUpdate reports whether err is the engine refusing the request
// itself (a MOVE from a graph that does not exist, a LOAD that fails or has
// no Loader) rather than a store failing under it. The engine has no sentinel
// for these, so they are recognised by the messages it gives them.
func isRejectedUpdate(err error) bool {
	return errors.Is(err, sparql.ErrUpdateRejected)
}

// checkGraphRefs rejects graph management operations whose graph is neither
// DEFAULT, NAMED, ALL nor an absolute IRI. The update parser already rejects
// terms that are not IRIs (CLEAR XYZ); this also refuses relative IRIs, which
// would name a graph that depends on the request's base.
func checkGraphRefs(u *sparql.ParsedUpdate) error {
	for _, op := range u.Operations {
		g, ok := op.(*sparql.GraphMgmtOp)
		if !ok {
			continue
		}
		refs := []string{g.Target, g.Into}
		if g.Op != "LOAD" {
			refs = append(refs, g.Source)
		}
		for _, ref := range refs {
			switch ref {
			case "", "DEFAULT", "NAMED", "ALL":
				continue
			}
			if !iri.IsAbsolute(ref) || !validIRIChars(ref) {
				return httpErrf(http.StatusBadRequest,
					"%s: %q is not a graph (expected DEFAULT, NAMED, ALL or GRAPH <absolute IRI>)", g.Op, ref)
			}
		}
	}
	return nil
}

// normalizeGraphNames makes every graph name in the update an absolute IRI the
// store can hold. A relative name is resolved against base (the parser leaves
// it bare when the request has no BASE, and the graph was then named "g1"),
// and store.DefaultGraphIRI, the default graph's own name, becomes the default
// graph, so INSERT DATA, DELETE DATA, WITH and the graph management operations
// agree on what <urn:x-rdflib:default> means. A name that cannot be an IRI is a 400.
func normalizeGraphNames(u *sparql.ParsedUpdate, base string) error {
	var firstErr error
	resolve := func(g string) string {
		if !iri.IsAbsolute(g) {
			g = iri.Resolve(base, g)
		}
		if !iri.IsAbsolute(g) || !validIRIChars(g) {
			if firstErr == nil {
				firstErr = httpErrf(http.StatusBadRequest, "graph name <%s> is not an absolute IRI and the base %q cannot resolve it", g, base)
			}
		}
		return g
	}
	name := func(g string) string {
		if g == "" || strings.HasPrefix(g, "?") {
			return g
		}
		if g = resolve(g); g == store.DefaultGraphIRI {
			return ""
		}
		return g
	}
	quads := func(qs []sparql.QuadPattern) {
		for i := range qs {
			qs[i].Graph = name(qs[i].Graph)
		}
	}
	using := func(us []sparql.UsingClause) {
		for i := range us {
			// A USING graph keeps the default graph's IRI: it is resolved
			// through the dataset (see aliasDefaultGraph), not dropped.
			us[i].IRI = resolve(us[i].IRI)
		}
	}
	for _, op := range u.Operations {
		switch o := op.(type) {
		case *sparql.InsertDataOp:
			quads(o.Quads)
		case *sparql.DeleteDataOp:
			quads(o.Quads)
		case *sparql.DeleteWhereOp:
			quads(o.Quads)
			using(o.Using)
		case *sparql.ModifyOp:
			quads(o.Delete)
			quads(o.Insert)
			using(o.Using)
			o.With = name(o.With)
		case *sparql.GraphMgmtOp:
			o.Target = mgmtName(o.Target, name)
			if o.Op != "LOAD" { // a LOAD source is a document, not a graph
				o.Source = mgmtName(o.Source, name)
			}
			o.Into = mgmtName(o.Into, name)
		}
	}
	return firstErr
}

// mgmtName is name for a graph management operand, where "" and the keywords
// stay as they are and the default graph is spelled DEFAULT.
func mgmtName(ref string, name func(string) string) string {
	switch ref {
	case "", "DEFAULT", "NAMED", "ALL":
		return ref
	}
	if n := name(ref); n != "" {
		return n
	}
	return "DEFAULT"
}

// aliasDefaultGraph makes ds.NamedGraphs[store.DefaultGraphIRI] the default
// graph when a USING clause names it, and returns the function that removes
// the entry again. The engine builds a USING dataset from named graph entries
// only, so without the entry the clause named a graph that did not exist and
// the update matched nothing. The caller holds the write lock.
func aliasDefaultGraph(ds *sparql.Dataset, u *sparql.ParsedUpdate) (remove func()) {
	var used bool
	for _, op := range u.Operations {
		var us []sparql.UsingClause
		switch o := op.(type) {
		case *sparql.DeleteWhereOp:
			us = o.Using
		case *sparql.ModifyOp:
			us = o.Using
		}
		for _, c := range us {
			used = used || c.IRI == store.DefaultGraphIRI
		}
	}
	if !used || ds.NamedGraphs == nil {
		return func() {}
	}
	if _, taken := ds.NamedGraphs[store.DefaultGraphIRI]; taken {
		return func() {}
	}
	ds.NamedGraphs[store.DefaultGraphIRI] = ds.Default
	return func() { delete(ds.NamedGraphs, store.DefaultGraphIRI) }
}
