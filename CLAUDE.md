# rdflibgo — Project Rules

## Go Coding Standards

### Concurrency Safety
- NEVER use `math/rand` global functions — use `math/rand/v2` or a mutex-protected source
- Functions that must return the same value within a logical scope (like SPARQL `NOW()`) must receive the value from the caller, not compute it themselves
- Document thread-safety on every exported type: "safe for concurrent use" or "not safe for concurrent use"
- When shallow-copying structs that contain maps/slices, deep-copy the mutable fields to prevent shared-state mutation

### Performance
- Always pre-allocate maps with capacity when the size is known or estimable: `make(map[K]V, expectedSize)`
- Never concatenate strings with `+` or `+=` in loops — use `strings.Builder`
- Never call `regexp.Compile` in a hot path — cache compiled patterns (use `sync.Map` or package-level `var`)
- Avoid creating maps/slices inside functions called per-row (iterators, matchers). Use `sync.Pool` if reuse is possible

### Error Handling
- Use sentinel errors (`var ErrFoo = errors.New(...)`) and wrap with `fmt.Errorf("%w", err)` consistently
- Parser errors must include position information (offset, line, or context snippet)
- Numeric casts (`int64(floatVal)`) must check for overflow/NaN/Inf before casting
- Silent error suppression (returning a default instead of nil/error) must have a comment citing the spec section that justifies it

### Debuggability (don't forget)
- Errors must be **actionable**: never surface a raw stdlib/third-party error (e.g. `bufio.Scanner: token too long`) to callers. Wrap it in a package sentinel and state the remediation — name the option/limit that resolves it (e.g. `ErrLineTooLong` → "raise it with WithMaxLineLength or remove it with WithUnboundedLines").
- Re-export internal sentinels from the public package (`var ErrX = internalpkg.ErrX`) so downstream callers can `errors.Is` against them — `internal/` packages are not importable outside the module.
- When a parser/loader wraps a sub-parser, **forward its options** (`...Option`) end to end; a size/error knob that can't be reached is a debugging dead end (see jsonld→nq, shacl loaders, rdfloader).
- Prefer a verbose/trace escape hatch on parsing, loading, and batch ops: an error/event handler callback (`WithErrorHandler(func(lineNum int, line string, err error) ...)`) or a `WithVerbose`-style option, so users can trace progress and pinpoint the failing input rather than getting one terminal error.

### API Design
- Long-running or I/O functions must accept `context.Context` as the first parameter
- Follow Go naming: `MustX` for panic-on-error constructors (not `XUnsafe`)
- Validate inputs at public API boundaries (language tags per RFC 5646, IRI syntax, prefix names as NCName)
- Plugin/registry patterns must panic or return error on duplicate registration

### File Organization
- No single .go file should exceed 1000 lines. Split by concern (lexer, parser, evaluator, etc.)
- Keep one exported type per file where practical

### Format Detection (plugin/)
- Trim UTF-8 BOM and leading whitespace before content sniffing
- Document heuristic limitations in comments

### Dependencies
- Run `go mod tidy` after adding/removing imports
- Direct dependencies must not be marked `// indirect`

## Testing
- All W3C test suites must stay at 100% pass rate
- Add benchmarks (`_bench_test.go`) for performance-critical packages
- Isomorphism checks: avoid O(n²) algorithms — use reverse indexes for signature matching
- Every PR runs `scripts/check-pr-tests.sh` (workflow `pr-tests.yml`): a test
  in each package whose code changed, a seeded random differential test
  (`math/rand/v2` + `rand.NewPCG`) for every evaluation shortcut (BGP
  planning, pushdown, caches, snapshots, path probes, reachability, a store's
  optional interfaces), no test function removed, no new skip or `*Known`
  entry. Run it before opening a PR: `scripts/check-pr-tests.sh origin/main HEAD`.
  The label `tests-not-needed` waives it; only a maintainer can set labels.
  It is a check, not a gate: `main` is unprotected, so a red check does not
  block a merge.
- The W3C step in `ci.yml` runs with `pipefail`: the `| tail -1` used to hide
  go test's exit status, so a failing suite passed CI.

## Key Packages

### Storage Backends
The `store.Store` interface (13 methods) has four in-repo implementations plus one external:

| Store | Package | Backend | Plugin name | Persistence |
|-------|---------|---------|-------------|-------------|
| MemoryStore | `store/` | In-memory maps | (default) | No |
| BadgerStore | `store/badgerstore/` | Badger v4 LSM-tree KV | `"badger"` | Yes |
| SQLiteStore | `store/sqlitestore/` | modernc.org/sqlite (pure Go) | `"sqlite"` | Yes |
| SPARQLStore | `store/sparqlstore/` | HTTP SPARQL Protocol | `"sparql"` | Remote |
| MongoStore | **external**: `github.com/tggo/rdflibgo-mongostore` | MongoDB | `"mongo"` | Yes |

- All stores use `term.TermKey()` for serialization; `term.TermFromKey()` for deserialization
- BadgerStore: 3 KV indexes (SPO/POS/OSP) via prefix scans, MVCC concurrency
- SQLiteStore: relational schema with 3 SQL indexes, WAL mode, inspectable with sqlite3 CLI
- SPARQLStore: translates Store methods to SPARQL queries/updates over HTTP
- The default graph is `store.DefaultGraph`; a BNode context is a named graph in every store except sparqlstore (see the conventions below)
- Every Store method takes `ctx` and returns an error (v0.9, issue #52); a store never swallows a backend error and refuses a done context

### store/storetest (shared conformance suite)
- `storetest.Run(t, Config{New: ...})` is the executable half of the
  `store.Store` contract, run by all four in-repo backends. An out-of-tree
  backend (the MongoDB store lives in its own repo) proves conformance with it.
- Optional-interface sections are **detected, not declared**: implement
  `QueryableStore` or `ReachabilityStore` and the section turns itself on.
  Persistence is the exception — it cannot be detected, so it is `Config.Reopen`.
- `Config.Known` maps a subtest path to a **reason** and skips it. Use it only
  for what a backend genuinely cannot do (sparqlstore: a BNode context as a
  named graph, BNode terms). An empty reason is a
  hard error — an unexplained exemption is how a bug becomes a feature.
- Adding a case here changes the bar for every backend including the external
  ones, which is what the `satellite-stores` CI job exists to catch. The one
  satellite today is `github.com/tggo/rdflibgo-mongostore`; the job builds and
  vets it (integration tag included) against every commit here, via a
  `replace`. Its integration suite is **not** run in CI: mongod in Docker
  stopped starting on GitHub's runners (Nov 2026, refused on both ::1 and
  127.0.0.1). Run it locally before a release; the suite now prints the
  container's state and log when mongod does not come up.

### store.QuadStore and UnionGraph (issue #97)
- One `tripleIndex` (`all`) over every triple of every graph, each once;
  per graph a set of pointers into it (`members`), per triple the graphs
  holding it (`held`). The pointer **is** the triple's identity.
  `tripleIndex.eachRef` is a copy of `each` yielding pointers (a wrapping
  closure would cost MemoryStore 25%): keep their switches alike.
- `store.UnionGraph` (`<urn:x-rdflib:union>`) reads `all`: default + named,
  each triple once. Writes to it are `ErrReadOnly`. To any other store it is
  an ordinary graph name.
- A graph lookup takes the cheaper of its members or `all`'s matches
  filtered by membership, so at most the graph's size. So `Cardinality`
  answers only for UnionGraph (index sizes) and returns
  `store.ErrCardinalityUnknown` for any other graph (the contract forbids
  cost growing with matches). Every caller of `Cardinality` (planner, graph
  probe, graph join, paths `backwardFrom`, shacl `disjointUnion`) treats
  that as "count another way"; any other error still fails the query.
  `disjointUnion.Count` falls back to the UnionStore's count, because
  `Count` must answer (`TestOverlayStoreOverQuadStoreConformance`). Without union counts a badly written BGP over the union kept its
  order (every pattern over the probe limit): 6 ms -> 449 ms in the
  reporter's catalog. Guard: `TestUnionGraphPlansFromCounts`.
- Every graph shares one lock (MemoryStore too), but a loop over `Triples`
  does **not** hold it while its body runs (RDFLIB-1): a read copies pointers
  to up to 128 matches out under the lock (`chunker`, `store/memory_chunk.go`),
  releases it, yields them, and re-locks to continue the same walk. So the
  body may read from or write to the store, and a queued writer waits for one
  batch, not for the consumer. The price: **a loop is not a snapshot**. A
  triple no write touched is yielded exactly once; one added or removed
  meanwhile may or may not be seen. That rests on three invariants: the
  `*Triple`s are never written after insertion; `smallMap.delete` copies the
  slice instead of swap-removing; every walk reads a slice or map header once
  (`sl := l.s`). A new index walk must keep all three. Guards:
  `TestMemoryStoreStableTriplesSurviveChurn` (and Quad), the repro
  `TestMemoryStoreNestedReadWithWaitingWriter`, `TestChunkedAndAtomicReadsAgree`.
  `store.WithAtomicReads()` (`NewMemoryStore`/`NewQuadStore`) restores the
  per-call snapshot by holding the read lock across the loop, and with it the
  old deadlock: a nested read behind a queued writer, or a write from the
  loop, hangs. Documented on `Store.Triples` and on the option. Measured
  (500k triples): writer wait p50 8-10 ms (one scan) -> ~30 us; raw store
  scans with an empty consumer +15..35%, SPARQL benchmarks within noise.
- `store.GraphIndexStore.GraphsWith` answers which named graphs hold a match,
  or declines past `limit`. `graphProbe.indexFor` (sparql) intersects the
  answered patterns and still looks the declined ones up per graph; a probe
  may only ever skip too little, never too much. Toggle `offGraphIndex`.
  Guards: `TestQuadStoreAgreesWithMemoryStore` (every pattern, graph,
  GraphsWith vs MemoryStore), `TestUnionGraphAnswersAsACopy`,
  `TestGraphIndexKeepsEveryAnswer` (declined patterns included),
  storetest section `GraphIndex`.
- `BenchmarkUnionGraph` (sparql): 15,200 graphs x 52, heap 506 -> 349 MB.

### store.Store context conventions (were undocumented, now pinned)
- **nil context means the default graph, not "all graphs".** The interface doc
  used to say `nil = all` for `Len` and "removes from all contexts" for
  `Remove`; all three persistent backends did the opposite. The doc was wrong,
  not the code.
- **The default graph has an identifier: `store.DefaultGraph`
  (`<urn:x-rdflib:default>`).** A nil context and `DefaultGraph` both address
  it; test with `store.IsDefaultGraph`, never `ctx == nil`. `graph.NewGraph()`
  and a Dataset's default context carry it, which is what keeps `sparql`/`paths`
  (they pass `g.Identifier()` to the store) on the default graph.
- **A BNode context is a named graph** (TriG `_:g { }`, rdflib #2445). It used
  to be folded into the default graph in every store, because unnamed graphs
  had BNode identifiers. Old Badger/SQLite data is unaffected (it was stored
  under the empty key). sparqlstore cannot express it (SPARQL `GRAPH` takes
  VarOrIri) and declares that in `Known`. The Mongo satellite had to switch its
  `graphKey` to `store.IsDefaultGraph`.
- **MemoryStore is context-aware:** one index set per graph; the default graph
  is a fixed field so single-graph reads don't pay a map lookup. `Triples` must
  not capture the context in the default-graph closure (keeps its allocation
  size class). Cardinality is exact per pattern AND context.
- **`ConjunctiveGraph` is a real union:** `Triples`/`Len` dedup across the
  default and named graphs. It only looked like one before because MemoryStore
  ignored contexts.
- `Contexts` reports named graphs only.
- Iteration order is unspecified and need not be stable between calls.
  MemoryStore's genuinely is not (Go randomizes map iteration), so
  `TriplesWithLimit` cannot be required to page consistently across calls — only
  the window arithmetic is conformance-tested.
- `TriplesWithLimit` with `limit <= 0` means **no limit**. SQLite spells that as
  a negative LIMIT; passing 0 through returned nothing, which is the opposite.

### errors and context.Context on every store call (issues #35, #52, v0.9)
- Every `store.Store`/`graph.Graph` method that reads or writes takes `ctx`
  first and returns an error; iterators are `iter.Seq2[T, error]` and fail with
  one `(zero, err)` pair. Contract table: MIGRATION.md "v0.8.x → v0.9.0".
  `ContextBinder`/`BindContext` (the #35 workaround) are gone.
- A store refuses a call made with a done context (`ctx.Err()` first, no side
  effects): storetest `DoneContext`. Badger polls ctx every 1024 scanned
  entries, since a Badger iteration cannot be interrupted otherwise.
- `storetest.FailingStore` (`Fail`, `FailReadsAfter`) is how every layer proves
  a store error reaches its caller. Each package has such a test; a new layer
  needs one.
- Engines have no error results internally, so a store error travels like a
  cancellation: sparql `ec.fail(err)`, paths/reasoning `stopper.fail`. Every
  loop unwinds through `stop()`, the entry point returns it, never a partial
  result. sparql `failure()` wraps only the context's own error in
  `ErrQueryCancelled`; a store error is returned as it is.
- `NewGraph` binds the default prefixes only over a MemoryStore (a constructor
  has no error to report a failed write); other stores call `BindDefaults`.
- Serializers read everything from the store before writing; a store error
  writes nothing. `nq.Writer.WriteGraph` streams, so on error the output must
  be discarded.
- A test spy implementing an **optional** interface with the old signature
  still compiles and is silently no longer detected. When a store interface
  changes, grep for the old method shapes.
- `TestUpdateContextReachesStore` / `TestQueryContextReachesStore` /
  `TestDatasetClauseContextReachesStore` (`sparql/context_store_test.go`)
  check that the caller's ctx reaches every store call.
- A query stopped by its context is never reported through `WithErrorHandler`
  (`config.report` filters it): it is not a malformed target or rule.
- SHACL carries the context on `recursionGuard.ctx`, because the guard is the
  one object every derived evalContext/nodeExprContext already shares. SHACL
  functions do not use the afContext's context: they are `ContextFunction`s
  and run with the context of the query that calls them.
- Extension functions: `Function` stays; `ContextFunction` sits beside it in
  one registry. `FuncExpr.Fn`/`FnCtx`: at most one is set. Do not wrap `Fn` in
  a closure per call (it allocates per row).
- Reasoning: an OWL RL rule pass can be long (prp-trp is quadratic in a chain),
  so `emit` ticks the stopper. A pass cut short adds nothing: the dedup set
  already counts its unemitted triples as known.

### store.ReachabilityStore + paths pushdown
- **A path can start at a literal or pass through one** (`?x p/^p ?y`, `"x" ^p
  ?s`, `"x" p* ?o`, §18.4), so `eval` takes any term as its subject. Only
  `stopper.triples` narrows it, and a literal there matches nothing: as a nil
  subject it would match everything (#21). `startsAtLiteral` only skips
  useless work. Guard: `TestPathsOverLiteralsMatchTheDefinition`.
- `Reachable(ctx, q) ([]term.Term, error)` returns every node reachable in **>= 1**
  steps. Start is in the result only if a cycle leads back to it. Literals count
  as reachable nodes. Cycles must terminate.
- The result is **fully materialized on purpose**: a backend that cannot finish
  must return an error and no partial result, because `paths.MulPath` falls back
  to a local traversal and a partially yielded stream cannot be un-yielded. Any
  error means "compute this yourself" — except the context's own error, which
  ends the traversal; `ErrReachabilityUnsupported` is the expected way to
  decline.
- `paths/reachability.go:flatten` decides what is pushable: `URIRefPath`,
  `InvPath`, `NegatedPath`, and an `AlternativePath` whose arms agree on
  direction and polarity. Sequences and nested repetitions stay local. `?` is
  never pushed — it is not transitive.
- Pushdown needs **one endpoint bound**. With both unbound it would be one round
  trip per node, so it stays local.
- `Reachable` answers are cached per (store, graph, start, query) for one read-only
  evaluation (`paths/reach_cache.go`): per `Eval` call on the stopper, and per
  SPARQL query via `paths.WithReachabilityCache`, which `EvalQueryContext`
  installs. `rdf:type/rdfs:subClassOf*` otherwise asks once per typed node
  (mongostore#3: 340 round trips for 20 classes). Updates must not install
  it: a later operation reads what an earlier one wrote. Errors are never
  cached. The store is part of the key (`reachSource`) because graphs in
  separate stores usually have the same identifier, `store.DefaultGraph`:
  without it a `GRAPH` answered from another graph's data. Guards:
  `TestReachableAskedOncePerStartNode`, `TestQuerySharesReachabilityAnswers`,
  `TestReachabilityCacheKeepsStoresApart`,
  `TestReachabilityCacheDoesNotChangeAnswers`.
- MemoryStore implements `Reachable` even though it has no network to save. That
  is deliberate: it makes every property path in the W3C suite exercise the
  pushdown path, which is the only thing keeping it honest.

### bugs the conformance suite found on its first run (do not regress)
- `TermKey(TripleTerm)` emits `"T:"` + NUL-joined component keys, but
  `TermFromKey` parsed the `"T:"` body as N3. Every triple term therefore failed
  to decode, and stores skip rows they cannot decode — so RDF 1.2 triple terms
  vanished silently on read from sqlite and badger. `tripleTermFromKey` splits
  on NUL with `SplitN(…, 3)`: only the object may nest, and it is last.
- `sparql/parser_term.go:parseLiteralString` found the closing quote with
  `strings.Index`, ignoring escapes. `"he said \"hi\""` was truncated to
  `he said \`. Guard: `sparql/literal_escape_test.go`. No W3C test covers it.
- `sparql/parser_path.go:parsePathEltOrInverse` returned from the `^` branch
  before looking for a modifier, so `^ex:p+` (legal SPARQL) failed to parse and
  only `(^ex:p)+` worked. The fix normalises `^p+` to `(^p)+` — inverting a
  closure and closing an inverse are the same relation — which also keeps the
  path in the flat shape `flatten` can push down. Guard:
  `sparql/inverse_path_test.go`. Found by the MongoDB backend's tests.
- sqlitestore ran its pragmas with `db.Exec` after opening. `database/sql` pools
  connections and a PRAGMA applies only to the connection that ran it, so every
  connection after the first had no `busy_timeout` and concurrent writes died
  with SQLITE_BUSY — silently, since `Store` cannot report a write error. The
  pragmas now travel in the DSN (`dsnWithPragmas`).

### store/sparqlstore (details)
- Every HTTP call uses the method's ctx; remote/HTTP errors are returned.
  A write without an update URL is `ErrNoUpdateEndpoint` (it used to be a
  silent no-op).
- `Server` is deprecated and delegates to `endpoint`; it answers updates with 204
  and serves named graphs and triple terms (the conformance exemptions for both
  are gone).
- Files: `doc.go`, `store.go`, `http.go`, `server.go`, `register.go`

### store.SnapshotStore (Badger)
- A query opens one read snapshot per store (`sparql/snapshot.go`, from
  `EvalQueryContext`) instead of one Badger transaction per lookup. Opening and
  discarding a transaction goes through Badger's watermark channel, and under
  16 concurrent queries that bookkeeping was most of the CPU.
- Badger iterators run with `PrefetchValues = false` (`iteratePrefix`): the
  default prefetches values in goroutines, which costs more than short index
  lookups of small values save.
- Measured: `BenchmarkStoreBackendQuery/badger` (`endpoint/store_query_bench_test.go`) 212 µs → 66 µs; sparql-server
  throughput on Badger ~4.8k → ~14.6k req/s (median of 6 alternating runs).
- Badger throughput runs right after a bulk load are bimodal (background
  compaction). Compare builds by alternating processes.
- SQLite is still ~250 req/s on the same test: it has no snapshot or
  cardinality support yet.

### endpoint/ (SPARQL 1.1 Protocol + Graph Store HTTP Protocol)
- `New(*sparql.Dataset)`, `NewForGraph`, `NewForStore(*graph.Dataset)` (copies
  graphs an update creates into the store, because `getOrCreateGraph` makes
  in-memory graphs). Auth, metrics, limits are options; CORS, gzip, TLS and the
  listener belong to the binary (tggo/sparql-server).
- Newer rdf-tests pins: `graph-store-protocol` (14/14) and `protocol` (34/34) are driven by the manifests' own `ht:requests`
  (`w3c_gsp_suite_test.go`, `w3c_protocol_suite_test.go`): a property the
  runner does not understand, an unknown status or a test missing from
  `mf:entries` fails the run (upstream's `head_non_existing_direct` is defined
  but never listed). There are no exemptions.
- Older pins: `protocol` (34/34) and `http-rdf-update` (19/19) run from
  hand transcriptions (`w3c_protocol_test.go`, `w3c_gsp_test.go`; four GSP
  manifest defects are worked around and commented). `http-rdf-update` is
  deprecated upstream and keeps those defects at the newer pin.
- `WithMaxResultRows`: SELECT gets `LIMIT n+1`; CONSTRUCT/DESCRIBE cannot
  (many solutions give one triple, PR #99), so without `WithMaxSolutions`
  they get a budget of `graphSolutionsPerTriple` (64) x n solutions, 422 over
  it. Guard: `TestMaxResultRowsBoundsGraphWork`.
- Status decisions: 500 when the store fails (query, update, GSP; GSP GET
  serializes into a buffer first, so never a truncated 200); 400 for
  `sparql.ErrUpdateRejected`; 422 for `WithMaxResultRows` (fail, never truncate), 503
  without Retry-After for timeouts (incl. waiting for the lock), DESCRIBE answers an RDF graph negotiated like CONSTRUCT,
  499 in the hook on client disconnect.
- SELECT/ASK are evaluated fully, then `results.Write` pre-checks every value
  before the first byte; a failure after the header aborts the connection
  (`http.ErrAbortHandler`) rather than sending a complete-looking document.
- Lock: readers-writer, cancellable, writer-preferring. Queries share it while
  evaluating (not while writing the response); updates and GSP writes hold it
  exclusively. Multi-operation updates are not atomic.
- Security defaults: LOAD disabled unless `WithLoader` (rdfloader would read
  local files: SSRF); JSON-LD payloads never fetch remote contexts; body limits
  on every request; panics recovered.
- FROM/FROM NAMED come from `ParsedQuery.DatasetClause` (issue #37); the
  endpoint resolves a relative one against the service base and lets protocol
  parameters win (§2.1.4). `scan.go` is left with `scanForm`, the one thing
  that must happen before parsing: DESCRIBE and updates get their own status
  instead of a syntax error.

### sparql/ cancellation and results
- `sparql/cancel.go`: every evaluation loop calls `ec.stop()` (polls ctx every
  1024 calls, counts matched triples not rows) and passes `ec` down, never nil.
  An update builds its changes first and calls `ec.poll()` before the first
  write. New path types implement `eval(st, …)`; a recursive traversal must stop
  when a deeper level returns false.
- Cancellation test pattern: cancel after 20 ms, allow 250 ms, and prove the test
  fails with the check removed. A triple term with variables in the BGP stops the
  planner from reordering a deliberately slow query.
- `sparql/results`: `check.go` must reject exactly what the encoders reject
  (`FuzzWriters` enforces it). A Writer writes nothing before the first row, and
  blank nodes are relabelled per document. One-column CSV writes `""` for empty
  values because CSV readers skip blank lines. `TestW3CCSVTSV` is the
  conformance suite.

### provenance/ + shacl source lines
- `provenance.Index` collects the `WithProvenance` callback the nt/nq/turtle/trig
  parsers already emit; `idx.Triple` and `idx.Quad` are written to match those
  handler signatures exactly, so they are passed as method values.
- `shacl.WithSourceLines(idx)` fills `ValidationResult.SourceLine`. Annotation
  happens **once over the finished report** (`annotateSourceLines` at the end of
  `Validate`), never at the eight places a result is constructed — a new
  constraint gets line reporting for free and never learns provenance exists.
- Two precisions, and they must stay distinguishable via `SourceLineKind`:
  a **triple** line (focus + IRI path + value all bound → the exact triple) and
  a **focus node** line (everything else). A `sh:minCount` violation has no
  offending triple — the triple is what is missing — so reporting a triple line
  there would be a lie.
- `ResultPath` must be an **IRI** for the triple lookup. A sequence/alternative/
  inverse path is a blank node in the shapes graph and the value is several hops
  away, so no single triple is the offender.
- The key separator in `provenance` is **NUL** on purpose: a literal's lexical
  form goes into `term.TermKey` verbatim, so a printable separator would let a
  crafted literal forge another triple's key. Guard:
  `TestKeySeparatorCannotCollide`.
- All six parsers report provenance. Precision differs by format and that is
  not a bug: nt/nq/turtle/trig/rdfxml are **per triple**, JSON-LD is **per node
  object**.
- `rdfxml`: every triple goes through `p.add`, never `p.g.Add` — a new
  production that calls `g.Add` directly would silently skip provenance. Guard:
  `TestProvenanceEveryTripleIsReported` compares index size to graph size.
- `jsonld`: json-gold discards positions (piprate/json-gold#96), so the source
  is scanned separately for `@id` positions and those are expanded through the
  document's **own** context via `ld.Context.ExpandIri` — not a hand-rolled
  prefix table. That is what makes it exact: a failed expansion yields no line
  rather than a wrong one. Only the **top-level** `@context` is used; scoped and
  remote contexts are not seen. `@id` aliases are collected in a separate pass
  because a context may be written after the nodes that use it.
- Requires json-gold >= v0.9.1: it carries piprate/json-gold#108 (IRI
  validity remembered per ToRDF graph; `IsURL` was ~80% of parse CPU) and #109
  (`IsKeyword` as a switch). Downgrading brings JSON-LD parsing back to ~5x
  slower on schema.org documents with no test failing.
- `jsonld.CachingDocumentLoader` (issue #39) exists because json-gold's
  `ld.CachingDocumentLoader` is an unguarded map. Cached `RemoteDocument`s are
  shared across goroutines, so json-gold must not mutate them — the -race test
  `TestCachingDocumentLoaderConcurrent` is what would notice. Failures are not
  cached. It is opt-in, never the default: a default cache would change what a
  long-running process sees when a remote context changes.
- `jsonld.WithExpandContext` (issue #29) sets json-gold's `ExpandContext`. The
  processor parses it into the active context **before** the document's own
  `@context`, so the document wins term by term — it is for defaults and
  pre-declared terms, not for overriding a document. `iriExpander` must apply
  the two in the same order or provenance would expand an `@id` differently
  from the triples. `scanIDAliases` also reads `@id` aliases from an inline
  expand context; an IRI-valued one is not fetched for that.
- The JSON-LD position scan reads `dec.InputOffset()` **after** `Token()`.
  Before it, the decoder still sits where the previous token ended — on the far
  side of the whitespace, so usually on the previous line. That was an
  off-by-one in every case with indentation.
- `shacl/rdf.go:toTerm` must be the **exact inverse** of `fromRDFLib`. It was
  not: `fromRDFLib` folds a base direction into the language as `lang--dir` and
  `toTerm` left it folded, producing a literal whose `TermKey` differed from the
  original — so every provenance lookup on a directional literal silently missed
  and degraded to the focus-node line. Anything keyed by `TermKey` across that
  boundary has the same exposure.
- Fuzzing: `make test-fuzz` (`FUZZTIME=5m` to hunt). Targets live in
  `provenance/fuzz_test.go`, `jsonld/fuzz_test.go`, `rdfxml/fuzz_test.go`,
  `shacl/sourceline_fuzz_test.go`. Seed corpora run as ordinary tests on every
  `go test`, which is where the regression value is.
- The JSON-LD fuzz target found that **json-gold panics** rather than erroring
  on some malformed input (`{"@id":"%"}` with a base: `url.Parse` fails,
  json-gold dereferences the nil result). `jsonld.guard` catches it and returns
  `ErrProcessorPanic` with the stack. A parser is routinely aimed at untrusted
  bytes; taking the process down is not an acceptable failure mode. Wrap any new
  json-gold entry point the same way.
- Two `if err != nil` branches in `jsonld/provenance.go` are unreachable with
  current json-gold and stay uncovered on purpose — they guard error returns
  that exist in the API.
- Context for why any of this exists: oxigraph/oxigraph#1526,
  RDFLib/pySHACL#321 (closed as impossible on RDFLib).

### jsonld/ direct dataset conversion (`dataset.go`)
- `Parse` asks json-gold for its `*ld.RDFDataset` and builds terms from it
  (`datasetStatements`) instead of serializing to N-Quads text and parsing that
  back: -12..19% time, -18..21% bytes on schema.org Place/Dataset documents.
- **Fallback rule: the fast path takes only what the N-Quads parser would
  accept unchanged.** Any relative or ill-formed IRI, non-simple blank-node
  label, invalid or directional language tag, language on a typed literal,
  bad datatype, or a statement that could exceed the 64 KiB line cap (unless
  `WithUnboundedLines`) sends the **whole document** down the text path
  (`NQuadRDFSerializer` -> `parseNQuadsInto`). That path alone owns the
  `WithSkipHandler` lines, `WithStrictIRIs` errors and `ErrLineTooLong`, so
  the fast path never has to reproduce them. A new check that the text path
  makes must become an eligibility rule, not a second implementation.
- Guards: `TestDatasetFastPathEligibility` (one case per rule, hand-built
  datasets because json-gold drops most of them itself),
  `TestDatasetPathsAgreeOnParse` / `...OnCorpus` (both paths, compared on
  graph, skip calls, errors and provenance; `config.forceTextPath` forces the
  text path). The error/skip line numbers are masked in the comparison: they
  depend on json-gold's statement order, which varies between expansions.
- Blank nodes go through the same `bnodes.Scope` as the text path.

### streaming parse (issue #45, `internal/stream`)
- nt, nq, turtle, trig and rdfxml have `ParseStream(r, h, opts...)` and
  `ParseStreamContext(ctx, r, h, opts...)`; every parser option applies. JSON-LD
  has none for a document (the algorithm needs all of it); see the node
  streaming section below for NDJSON.
- The parsers emit through a **sink**, never a graph: `Parse` is a sink that
  calls `g.Add`, prefix declarations go through an optional `bind` hook, and
  TriG's `openGraph` hook keeps an empty `GRAPH` block creating its graph in
  `ParseDataset`. A new production must call `emit`/`add`, as before.
- A handler error or a done context is recorded on the `stream.Stopper`; after
  that nothing is emitted, the statement loop returns it, and rdfxml's reader
  wrapper fails the decoder's next read so the rest of the input is not read.
  Contexts are polled every 1024 statements and once at the start.
- Memory: nt/nq/rdfxml are bounded by parser state; turtle/trig still
  `io.ReadAll` the input (bounded by input size, not triple count).
  `BenchmarkStreamPeakHeap`: 100k RDF/XML triples, graph 144 MB live, stream
  under 1 MB.
- Guard: `TestStreamMatchesParseOnW3CCorpus` (every W3C file of the five
  formats: same statements, same success/failure as Parse).

### jsonld/ W3C toRdf suite (`w3c_test.go`, submodule `testdata/w3c/json-ld-api`)
- 411 pass; 19 are JSON-LD 1.0 only; 37 are json-gold limitations in
  `w3cKnown`, grouped with reasons (net/url IRI resolution, JSON literal
  canonicalisation, no rdfDirection, missing context errors). None is in our
  conversion. A known test that starts passing **fails the run** — remove it.
- Parse flattens named graphs, so the expected N-Quads are flattened too;
  `checkW3CQuads` then checks graph names through `ParseQuadStream`.
  A local loader maps the suite's base URL to
  the checkout; nothing is fetched.
- json-gold writes "JSON Canonicalization error …" *as the value* of an
  rdf:JSON literal it cannot canonicalise (anything but an object).
  `checkJSONLiterals` turns that into `ErrUnsupportedJSONLiteral`.
- `testutil.Isomorphic` exists for probing a test expected to fail without
  failing the run (AssertGraphEqual marks the T).

### jsonld/ graph names (issue #92, `quads.go`)
- `statement` carries the graph name (`g`, nil = default); the triple entry
  points ignore it, which is how they flatten. `ParseQuadStream`,
  `ParseDataset`, `ParseNodesQuadStream`, `NewNodeQuadParser` keep it.
- **Graph order is ours, statement order is json-gold's.** `graphNames`
  (default first, then sorted) drives both paths: the fast path loops it and
  the text path serializes one graph at a time in it, because
  `NQuadRDFSerializer` ranges over its map. Within a graph json-gold's order
  varies between expansions, so the path agreement test
  (`TestQuadPathsAgree`, seeded random docs) runs both paths on **one**
  expansion.
- A graph name follows the subject rules: a blank name goes through
  `conv.bnode` on both paths (one node with that label elsewhere), an
  ill-formed or relative IRI sends the document to the text path, which drops
  those statements like any other ill-formed IRI. The name counts toward the
  fast path's line-length bound.
- `TestW3CToRDF` also compares quads (`checkW3CQuads`: graph IRI folded into
  the predicate, a blank graph name gets a membership edge); 43 tests fail if
  graph names are dropped.

### jsonld/ node streaming (issue #53, `nodes.go`, `nodes_ndjson.go`)
- `NodeParser`/`ParseNodes`: one shared context, processed once; each node
  is expanded and flattened into **its own** node map (GenerateNodeMap can
  fail after writing part of a node, so a failed node must not touch the
  batch), then merged into a batch; `GraphToRDF` runs once per 256 nodes.
  Per node it was 5x slower: json-gold memoises IRI validity per
  `GraphToRDF` call only, so `IsURL`'s regexp ran per predicate per node.
- One `ld.IdentifierIssuer` for the stream: that is what keeps `_:x` one node
  across lines and anonymous labels unique. Blank labels are mapped with a
  per-parser prefix + json-gold's counter (`streamLabeler`), never a table —
  `bnodes.Scope` would remember every anonymous node of the stream.
- The converter (`dataset.go`) takes the labeller; the text path parses with
  preserved labels and remaps through it, so both paths agree on identity.
- Provenance: the position of the first node of the batch that *describes*
  the subject (`lineOf`, keyed by the TermKey the converter will produce).
- Guards: `TestParseNodesMatchesParse` (== one `@graph` document),
  `...AcrossBatches`, `...BothPathsAgree`, `...ProcessesContextOnce`
  (remote context loaded once). `BenchmarkParseNodes` compares with one
  document and with hand-made batches.

### blank node scoping (internal/bnodes, PR #28)
- Every parser gives blank node labels a **fresh scope per Parse call** (RDF 1.1
  §3.4: a label identifies a node within one document). `_:b1` in two documents
  parsed into one graph are two nodes. This is what rdflib, Jena and RDF4J do;
  `WithPreserveBlankNodeIDs` (named after RDF4J's `PRESERVE_BNODE_IDS`) is the
  opt-out for callers that manage identity themselves. Never make preserve the
  default again — merging unrelated documents through `_:b1` is silent data
  corruption.
- The scope **replaces** a label with a fresh `NewBNode()` via a per-parse map.
  It must not *prefix* it: the first version did (`N<uuid>_b1`), and every
  parse → serialize → parse hop then grew the label by another 33 bytes without
  bound. Guard: `nt/roundtrip_bnode_test.go`, `TestScopeLabelDoesNotGrow`.
- A `Scope` owns a map and is **not** safe for concurrent use; a parse runs on
  one goroutine. Anonymous nodes (`[]`, missing `@id`) never go through the
  scope and are always fresh.
- JSON-LD: json-gold relabels source blank nodes before the N-Quads stage, so
  even preserve mode keeps json-gold's labels, not the source ones, and
  provenance reports no line for an explicit `_:` `@id`.
- Splitting one document into several Parse calls (the SPARQL 1.2 test runner's
  TriG splitter does) needs preserve, or cross-fragment labels come apart.

### shacl/ SHACL-AF layer (af_*.go)
- SHACL-AF is a W3C **Note**, SHACL 1.2 is a **draft** respecifying the same
  ground. Both are supported and must stay **separate**: AF is opt-in via
  `WithAdvancedFeatures()`, keys off `sh:`-vocabulary; SHACL 1.2 node
  expressions key off `shnex:`. Never make AF vocabulary active by default —
  a 1.2 graph must not acquire AF semantics by accident.
- `sh:expression` is the one genuinely ambiguous property. `parseExpressionFor`
  decides: a blank node with any `shnex:` property is 1.2; otherwise AF is tried
  first with 1.2 as fallback.
- **Rules run in `sh:order`, once per focus node** — that is the spec's model,
  not a fixed point. `WithRuleIteration()` is the opt-in fixpoint. Don't make
  iteration the default: it changes results for rule sets that rely on ordering
  and can diverge.
- `Validate` must never mutate the caller's data graph. Rules infer into a copy
  (`prepareAdvanced`); `ApplyRules` is the explicit mutating entry point.
- `sh:condition` and `sh:filterShape` may be **anonymous** shapes, which are not
  in `shapesMap`. Always resolve through `resolveShape`, never a bare map lookup.
- SHACL functions are bound **per query** (`sparql.ParsedQuery.BindFunctions`),
  never via the global `sparql.RegisterFunction`: definitions come from the
  shapes graph, and two graphs may define the same IRI differently.
- Function parameter order: by `sh:order` when **all** parameters have one,
  otherwise alphabetically by the local name of `sh:path`. Argument values bind
  to initial bindings keyed by that local name.
- `sh:construct` gets `$this` as an **initial binding** for every focus node
  kind (`preBindThis`), never spliced into the text: an IRI written into a
  sub-SELECT's projection or GROUP BY is not SPARQL, so every IRI focus node
  made the rule malformed (#55). Guard: `TestAF_SPARQLRule_ThisInSubSelect`.
  SPARQL constraints and components do the same (`preBindTerm` binds every
  kind; only `$PATH` is still textual, it sits in path position). The engine
  passes pre-bound values into a sub-SELECT for the variables it projects
  (`projectedBindings`), or a FILTER in it never sees them (W3C
  `pre-binding-007`). Guard: `TestSPARQLConstraint_ThisInSubSelect`.
- Initial bindings are constants in **every** scope: `evalCtx.pre` is the
  fallback for a variable an expression's row does not bind. Rows reach
  EXISTS, GRAPH, OPTIONAL's right side and subqueries without them, so
  without it `FILTER NOT EXISTS { FILTER($this = ...) }` saw `$this` unbound
  — invisible while SHACL spliced values into the text, a false violation
  per focus node once it bound them. Every SHACL pre-binding is a binding
  now (`$this`, `$value`, `$currentShape`, `$shapesGraph`, parameters,
  `sh:values`, AF target parameters via `Target.Bindings`); only `$PATH` is
  text. Guards: `TestPreBoundVisibleInEveryScope`,
  `TestSPARQLConstraint_ThisInNestedScopes`, `..._BlankCurrentShape`.
- A **subquery** sees only the initial bindings of variables it projects
  (`ec.subqueryPre`; `SELECT *` = its in-scope variables), since any other is
  a different variable of the same name (§18.2.1). SHACL sets
  `ParsedQuery.PreBindSubqueries` to substitute into every subquery, which is
  its definition of pre-binding and what shapes relying on the old textual
  splice need. Guards: `TestPreBoundDoesNotReachUnprojectedSubquery`,
  `TestSPARQLConstraint_ThisInUnprojectedSubSelect`.
- **EXISTS substitutes the row** (§18.6): its pattern runs through
  `evalPatternPreBound`, so `NOT EXISTS { ?r ex:at ?t FILTER (?t = ?f) }`
  sees an outer `?f` (#57). Not `evalPatternWithBindings`, which hides the
  row from expressions (right for a join's right side, `bind10`). Also ~500x
  faster for a FILTER inside EXISTS: the inner pattern is bound, not scanned.
- **A FILTER at the top level of an OPTIONAL is the LeftJoin condition**
  (§18.2.2): `optionalMatches` peels the group's own FilterPatterns and
  evaluates them over left+right, so they see the left side (#58). All three
  OPTIONAL paths use it. The parser makes a group's own FILTERs its
  outermost FilterPatterns, so a lone nested `{ … FILTER }` is joined to `{}`
  (`isFilter`) — returned bare, its local FILTER would be lifted. Guard:
  `TestOptionalFilterSeesLeftSide` (incl. `nested group`).
- The COUNT store pushdown is skipped under initial bindings and for
  `COUNT(?v)` with `?v` not in the pattern; both counted the bare pattern.
  It is skipped with HAVING, LIMIT 0 never reaches `TriplesWithLimit` (0 is
  "no limit" there), and no shortcut takes a literal subject, which a store
  pattern cannot hold. Guard: `TestSinglePatternShortcutAnswers`.
- A SPARQL constraint whose query does not parse still yields a violation per
  focus node (fail closed) and reports `ErrMalformedConstraint` through
  `WithErrorHandler` once per constraint per run (`guard.malformed`), so a
  broken shape is distinguishable from bad data (#54). Guard:
  `TestSPARQLConstraint_ParseErrorIsReported`.
- Recursion is bounded in three places (`maxFunctionDepth`, `afExprMaxDepth`,
  `ruleIterationLimit`) — all three are reachable with legal input.
- Reference suite: `testdata/dash-af/` (DASH), run by `shacl/af_dash_test.go`.
  It is the only cross-implementation check we have; keep it at 13/13.

### shacl/ SPARQL result messages (issue #31, `sparql_message.go`)
- Precedence per SHACL §5.3.2: `?message` binding → `sh:message` of the
  constraint / validator → the **shape's** `sh:message` (set by `makeResult`,
  copied verbatim, §2.1.5) → `sh:message` of the component. The component's
  message is shared by every shape using it, so it must not overwrite a
  shape's own; the first version did.
- `{?var}`/`{$var}` are expanded in **one left-to-right pass**. Sequential
  per-variable replacement (what pySHACL does) re-expands a data value that
  itself contains `{?other}`. Guard: `FuzzExpandTemplate`.
- The `?message` binding is used **verbatim**, never as a template — it comes
  from the data. Unbound placeholders stay as written so a typo is visible.
- `sh:detail`: `sh:node` keeps the nested results in `Details` (PR #30).
- `WithDefaultMessages` (issue #47, `default_message.go`) fills only results
  whose `ResultMessages` is still empty, so every message above still wins.
  It runs once over the finished report **after `orderResults`** (messages
  are an ordering tie-breaker, so filling them first would reorder reports
  between option on and off) and recurses into `Details`. Parameters are read
  from the shapes graph by `SourceShape`, never from the constraint, so a
  new component needs one `case`, not plumbing. Off by default: it changes
  every report.

### shacl/ result annotations (`result_annotation.go`)
- `sh:resultAnnotation` on a `sh:sparql` constraint or a component validator
  (SHACL-SPARQL 1.2 "Annotation Properties", same text as SHACL-AF). Always
  on, not behind `WithAdvancedFeatures`: it is an optional 1.2 feature and
  its `sh:` terms mean the same in both specs.
- Variable: `sh:annotationVarName`, else `localName` of the property — the
  function parameter names use, so both map alike. Only a **solution**
  binding counts: an ASK validator has none and gets only the
  `sh:annotationValue` defaults; a pre-bound `$value` is not one. A query
  that failed (the fail-closed result) gets **no** annotations: a default
  would disguise a processing failure as an ordinary violation.
- `sh:annotationVarName` must be a SPARQL VARNAME (`validVarName`); `"?team"`
  is ill-formed, since it could never bind and would silently fall back to
  the defaults. A property local name that is no VARNAME (`urn:x:a-b`)
  just names no variable, as the spec says.
- Cost is bounded by the shapes graph: defaults are deduplicated at parse,
  and `annotationsOf` sorts and compacts (it once scanned per append,
  quadratic: 2.6 s for 40k values). Guard: `TestManyAnnotationDefaultsStayCheap`.
- `ValidationResult.Annotations` is sorted by property and value with each
  pair once, and is part of the `orderResults` key: two results differing
  only in `?team` would otherwise follow query row order.
- An ill-formed declaration is left out and reported by `illFormedShapes`
  (`ErrIllFormedShape`); `parseResultAnnotation` decides both. A component
  validator is shared by its shapes and reported once. **Every** validator of
  a component is checked, not only the one a shape selected
  (`TestIllFormedAnnotationOnUnselectedValidator`).
- The library writes no RDF report; a caller that does emits
  (result, Property, Value) per annotation.

### shacl/ CompiledShapes (issue #39)
- `CompileShapes` parses the shapes graph once; `CompiledShapes.Validate` is
  safe for concurrent use. It works because parsed `*Shape`s are read-only
  during validation — the one write, `parseAdHocShape` adding an anonymous
  `sh:filterShape`/`sh:condition` shape to the map, lands in the per-run
  `maps.Clone` in `Prepared.evaluation`. Never write to a `*Shape` or to the
  compiled map during a run. Guard: `TestCompiledShapesDoNotGrow` (-race).
- AF `sh:target`s depend on the shapes graph only, so they are attached at
  compile time. A per-call option that flips advanced features reparses.
- Every W3C test also validates through one `CompiledShapes` from 8
  goroutines and must equal `Validate` (`checkCompiledShapesAgree`).

### shacl/ invariants that bit us once
- `Graph.All` must handle the **fully bound** (s,p,o) pattern explicitly. It
  once fell through to the wildcard branch, so `Has(&s,&p,&o)` returned true for
  every triple in any non-empty graph — which silently made existence checks and
  two DASH tests pass for the wrong reason.
- `Graph` is safe for concurrent **reads** only. Indexes are built lazily, so
  construction is serialised and published atomically (`idx atomic.Pointer`).
  Reading while another goroutine calls `Add`/`Merge` is not safe.
- SPARQL queries from a shapes graph get that graph's own `@prefix` declarations
  as a fallback (`writeGraphPrefixes`), because shapes files routinely rely on
  them instead of `sh:declare`. An unresolved prefix is
  `sparql.ErrUndeclaredPrefix` (issue #49); a SPARQL constraint whose query
  fails to parse produces a violation. It used to match like a wildcard, so a
  missing declaration showed up as wildly too many results.
- `parseShapes` reads Core targets only. Every AF pass must follow it with
  `addAFTargets` (`afContext.evalCtx` and `Validate` both do), or a shape whose
  only target is `sh:target` gets an empty focus node set. It once did that for
  rules only: the rule ran zero times, `applyRule` returned `(0, nil)`, and the
  same shape validated correctly — so the shape looked right and derived
  nothing. Guard: `shacl/af_target_test.go`.
- Ill-formed shapes (issue #46, `shape_wellformed.go`): a property shape
  without exactly one non-literal `sh:path` is `ErrIllFormedShape`, reported
  through `WithErrorHandler` on **every run** (handlers are often per-call, so
  `CompiledShapes` keeps the list and re-reports it) and returned as an error
  under `WithStrictShapes`. `Validate`, `Prepare` and `CompiledShapes.Validate`
  have no error result, so there strict degrades to reporting — never a nil
  `*Prepared` or an empty report. The W3C suites contain no such shape.
- A target that cannot be run reports `ErrMalformedTarget` through
  `WithErrorHandler` rather than selecting nothing. Selecting nothing is a legal
  outcome, so a discarded error here is invisible by construction.

- `Prepared.Conforms(ctx, node, shape)` (issue #44) is `nodeConforms` with a
  fresh `evaluation` per call — that clone is what makes concurrent calls safe
  (`resolveShape` may add an anonymous shape). Any result fails, whatever its
  severity: that is sh:node's notion, not report-level sh:conforms. Guard:
  `TestConformsAgreesWithValidate` (every node × shape against a wrapper
  `sh:targetNode`/`sh:node` shape run through Validate).
- `validateShapeOnNode` returns nothing for a **deactivated** shape (§2.1.5).
  It used to check only at the top level, so `sh:node ex:Off` still failed.
  Guard: `TestNodeToDeactivatedShapeConforms`.

### shacl/ validation hot path (perf invariants)
- `shacl.LoadJsonLD` (issue #48) keeps the triples from `jsonld.ParseStream`
  in `Graph.src` and builds the indexes from them; the rdflib graph is built
  only by `rdf()` — SPARQL, Add, Merge, AF copies, reifier lookups. Never
  read `rg` directly: it is nil for a streamed graph. `All(s, nil, …)` answers
  from the SPO index for that reason (predicate keys are IRIs, so the key
  rebuilds the term). `src` may repeat a triple; the index build dedups it
  only on that path. -19.7% parse+validate on the #39 benchmarks. Guards:
  `streamed_graph_test.go` (every `All` pattern and every report equal to a
  `NewGraphFromRDF` graph; no rdflib graph built without SPARQL; -race).
- The `Graph` indexes are keyed by `ikey` (`indexKey`), not `TermKey`: an IRI or
  blank node is `{kind, value}`, a literal is `{literal, TermKey}`. The key must
  identify exactly what `TermKey` identifies — the kind is part of it, so
  `<x>`, `_:x` and `"x"` never meet, and a language-tagged literal ignores its
  datatype. A plain `Term` as key was 10% slower (it hashes three strings).
  Guards: `TestGraphIndexKeepsLookalikesApart`, `TestGraphIndexAgreesWithScan`.
- **Quick mode** (`recursionGuard.quick`, set by `nodeConforms`) is how
  `sh:or`/`sh:and`/`sh:not` ask "does this node conform?": validation stops at
  the first violation and a constraint may return the shared `quickFailure`
  instead of building a result. Its results must **never reach a report** —
  only emptiness is read, so anything that needs the results (`sh:node`'s
  `Details`, the top-level run) calls `validateNodeAgainstShape`. The flag lives
  on the guard because every derived context shares it; `nodeConforms` restores
  it. A new constraint that builds results may return `quickFailure` only under
  `ctx.guard.quick`. Guards: `quick_mode_test.go` (verdict == full mode for
  every nesting; reports carry no sentinel and keep complete Details).
- There is no per-run class index: `sh:targetClass` reads instances from the
  data graph's POS index (`evalContext.instancesOf`, `subClasses` via
  `Subjects`). Building a class -> instances map of the whole graph per
  document was the cost, to read a few entries. Guard: `class_targets_test.go`
  (subclass targets, `rdfs:subClassOf` cycles, a class that is also a node).
- `shapesMap` is keyed by `Term.String()`, which allocates. The parser stores
  the key of each `sh:and/or/xone/not/node` reference on the constraint
  (`keys`/`key`); `refKey`/`refKey1` fall back to `String()` when it is empty, so
  a constraint built from its exported fields still resolves. The cached key is
  an optimisation, never a dependency. Guard: `shape_ref_key_test.go`.
- `CompiledShapes.ordered` is `shapesInOrder(shapes)` sorted once; a run with
  it visits shapes in key order exactly as `Validate` does (error-handler output
  depends on it). A per-call option that flips advanced features reparses and
  drops it (`Prepared.ordered == nil` means sort per run). Guard:
  `compiled_order_test.go`.
- `resolveTargets` allocates its dedup set on the first target (most shapes
  select nothing) and keys it by `ikey`, so a literal, an IRI and a language
  tag with one lexical form stay separate focus nodes. Guard:
  `target_dedup_test.go`.

### sparql/ LIMIT pushdown and the solution budget (issue #51)
- `evalPatternUpTo` collects from `eachSolution`, which **streams** BGP, join,
  OPTIONAL, UNION and FILTER through callbacks, so a consumer that has enough
  stops the loops at every depth. The BGP nested loops live in
  `eachBGPSolution` (callback core); `evalBGPInOrder` is a collector over it.
  A BGP right side of a join/OPTIONAL is streamed with the left row as
  bindings; other right sides are evaluated per left row, as `evalPattern` does.
- `pushdownLimit`: SELECT/CONSTRUCT with LIMIT > 0 and no ORDER BY, DISTINCT,
  GROUP BY, aggregates or HAVING want OFFSET+LIMIT solutions; ASK wants one.
  Initial bindings take the `evalPatternPreBound` path and are not pushed down.
- `sparql.WithMaxSolutions(ctx, n)` puts a budget on `evalCtx`; `produced(1)`
  is called wherever a solution is built (BGP leaf, join/OPTIONAL merge,
  `GRAPH ?g` row). Over budget sets `ec.err` to `ErrTooManySolutions`, so every
  loop unwinds through `stop()` like a cancellation, but `failure()` returns it
  unwrapped — it is not `ErrQueryCancelled`. `stop`/`poll` must check `e.err`
  before the `done == nil` shortcut, or a budget without a context never stops.
- endpoint: `WithMaxSolutions(n)` → 422. A sort over a cross product is the
  case LIMIT pushdown cannot help and only the budget bounds.
- Guards: `TestLimitStopsCrossProduct` (allocation bound, not timing),
  `TestLimitPushdownRowsAreSolutions`, `TestMaxSolutions` (sparql and endpoint).

### sparql/ hash joins, graph probes, GROUP BY keys (PRs #93-#95)
- `rowIndex` (`row_index.go`) buckets a side evaluated once by the
  variables **every** row binds; other shared variables are still checked
  per candidate. A set of key variables is bucketed on its **second** ask
  (one left row pays nothing) and at most `rowIndexMaxMasks` (8) sets are
  bucketed, so memory stays a small multiple of the side. Toggle
  `offRowIndex`; the differential test sets `rowIndexMin = 1`.
- `graphProbe` (`graph_probe.go`) skips a named graph missing a triple
  pattern every solution needs (`requiredTriples`: BGP, both join sides,
  FILTER/BIND inner, OPTIONAL/MINUS left; never UNION, paths, triple terms
  with variables). A store error or a done context fails the query
  (`ec.fail`), never "no match". On a store without cardinalities each
  lookup costs `graphLookupSteps` against `probeAllowance`, the path probes'
  budget. Guards: `TestGraphProbeKeepsEveryAnswer`,
  `TestGraphProbePassesStoreErrors`, `TestGraphProbeLookupsAreBounded`.
- The GROUP BY key is length-prefixed TermKeys; unbound and an expression
  error are one value (`"0:"`). Guard: `TestGroupByMatchesReferenceGrouping`
  (seeded, against a reference keyed by TermKeys).
- `graphJoin` (`graph_join.go`, #96): a free `GRAPH ?g` join/OPTIONAL side
  substitutes rows while rows x graphs <= the estimated once-size (sum over
  graphs of the most selective required pattern's count), then switches to
  evaluated-once for good. Needs a CardinalityStore; otherwise substitution
  stays. Toggle `offGraphJoinOnce`; the differential test sets
  `graphOnceSlack = 0` (switch at the first row).
- On the **pre-bound** path a join side evaluated once or per row must be
  evaluated with the initial bindings (`joinSide.pre`), never evaluated bare
  and filtered: a nested OPTIONAL/MINUS over `$this` dropped left rows (in
  every release up to v0.10.10). Guard:
  `TestOptionalKeepsRowsUnderPreBoundNestedOptional`.
- `GRAPH ?g` returns a row unchanged when it already binds `?g`: rows are
  never written after they are produced. A new place that writes into a row
  must copy it first.

### sparql/ DESCRIBE and SERVICE
- DESCRIBE (`describe.go`): `Result{Type: "DESCRIBE", Graph}`, the union of the
  Concise Bounded Description of each resource (subject triples, followed
  through blank-node objects with a visited set, plus `rdf:reifies` reifiers of
  every emitted triple, probed only when the graph has any). Literals describe
  nothing. Every triple is `ec.produced(1)` and `ec.stop()`: a huge bnode tree
  ends with `ErrTooManySolutions` or the context error, never a partial graph.
  `WithDescriber` replaces the CBD. Endpoint: RDF response negotiated like
  CONSTRUCT; protocol 34/34.
- SERVICE (`service.go`): parsed into `ServicePattern`, **never** evaluated
  over the network by the library (SSRF; same reason LOAD is off). No
  `ServiceHandler` in the context -> `ErrServiceUnsupported` naming
  `WithServiceHandler`; `SERVICE SILENT` -> the one empty solution (Federated
  Query §4), but never for cancellation or a spent budget. A handler error is
  `ErrServiceFailed`; an unbound or non-IRI `SERVICE ?e` is `ErrServiceEndpoint`.
  A variable endpoint is resolved per left row, which is why the join paths
  in `evalPatternWithBindings` / `evalPatternPreBound` have a `ServicePattern`
  case: a new pattern walker must handle the node (grep `*ServicePattern`).
  The service sees no initial bindings (it is another endpoint), so
  `PreBindRestrictions` rejects SERVICE (SHACL-SPARQL forbids it too).
  Endpoint: 501 without `WithServiceHandler` (SILENT still answers 200), 400
  unbound endpoint, 502 handler failure; queries and updates alike.
- W3C: `TestW3CFederated` runs syntax-fed (3) and service (7); the handler
  serves each manifest `qt:serviceData` endpoint from its local data file,
  which is how other implementations run them. The differential generator has
  a SERVICE kind served from the same graph; its group never mentions `?this`.

### sparql/ FROM and FROM NAMED (issues #37, #38)
- `ParsedQuery.DatasetClause` records what the query declared; `EvalQuery`
  builds that dataset out of `NamedGraphs` (§13.2): default = merge of the
  FROM graphs (**not** the graph passed in), `FROM NAMED` alone leaves the
  default graph empty, `GRAPH` ranges over the FROM NAMED graphs only.
- The clause **restricts the dataset the caller supplied**; the engine never
  fetches a graph. An IRI with no graph behind it contributes an empty graph
  and, for `FROM NAMED`, is not a named graph at all (`GRAPH ?g` does not bind
  it) — Jena's dynamic dataset, RDF4J and rdflib all behave this way, and an
  error here would be the outlier. What it must never do is answer from the
  graph the clause excluded, which is the bug that stood for years.
- `applyDatasetClause` runs **after `snapshotQueryGraphs`**.
  The merge is a read like any other: before them it reached the store with a
  context the caller never gave (a `sparqlstore` FROM graph would fetch on
  `context.Background()`, ignoring the query deadline) and outside the read
  snapshot, so two `FROM` graphs on one Badger store could tear against a
  concurrent write. Guard: `TestDatasetClauseContextReachesStore`.
- A caller that builds the dataset itself **clears `DatasetClause`** — the
  documented opt-out, and what `endpoint` does (protocol parameters outrank
  the clause, §2.1.4, and a graph the service lacks is empty there, not an
  error). `applyDatasetClause` also clears it on the copy it evaluates, so a
  nested evaluation cannot rebuild the dataset from the graphs it replaced.
- `shacl` clears it too (`useDataGraphAsDataset`, all three bridge entry
  points): SHACL evaluates `sh:select`/`sh:ask`/`sh:construct` against the data
  graph, and a shapes graph cannot supply a FROM graph. Without it a shape
  query carrying a FROM validates against an empty dataset — a wrong
  validation report, not a visible failure. Guards in
  `shacl/sparql_dataset_test.go` must read the data graph, or they pass from
  any dataset and prove nothing.
- Guard: `TestW3CDataset` (DAWG `sparql10/dataset`, 12/12). Those tests carry
  no `qt:data` — the dataset is only what the query names — so 8 of them fail
  the moment the clause stops being applied. The runner loads the named files
  from disk and resolves the IRIs exactly as the engine does; resolve them
  differently and every lookup misses.

### sparql/ initial bindings
- `evalPatternPreBound` (used only for caller-supplied `initBindings`) pushes
  values down so `BIND`/`FILTER` expressions see them — they are constants
  substituted into the query, in scope everywhere.
- `evalPatternWithBindings` (used for join/optional inner sides) must **not**
  expose its bindings to expressions: SPARQL 1.1 §18.2.1 puts a variable bound
  in one group out of scope in a sibling group. The `bind10` W3C test is the
  guard; conflating the two functions breaks it.

### sparql/ BGP join ordering (`bgp_order.go`)
- `evalBGP` plans, `evalBGPInOrder` runs the nested loops. Recursion must stay
  in `evalBGPInOrder`, or every partial solution re-plans the rest of the BGP.
- A `store.CardinalityStore` (MemoryStore) gives exact counts from index sizes
  and is never probed (`TestOrderBGP_CardinalityStoreIsNotProbed`), except for a pattern it declines with `store.ErrCardinalityUnknown`. Its
  conformance section checks Cardinality against Triples after
  Remove/Set/duplicates; MemoryStore keeps a per-predicate counter for `(?, p, ?)`.
  Planner tests run on both paths via `forEachPlannerStore`.
- Other stores are probed, and probing IS the planner's cost: a counted match
  costs about what an evaluated one does. The probe limit starts at 64, shrinks to the smallest exact count,
  and only goes to 1000 when everything was capped.
  `TestOrderBGP_ProbesStopAtSmallestCount` guards the shrink.
- Capped counts are lower bounds: exact counts rank first, and capped counts
  are evened out to one limit, so probe order never decides the plan.
- Result order without ORDER BY now follows the plan, not the written order.
- Every rule has a test that fails when the rule is removed (checked by
  mutation). `TestOrderBGP_SameSolutionsForEveryPermutation` is the
  correctness guard.
- Paths with a known endpoint are probed (PR #62), after the triple patterns,
  up to the smallest exact count, and not at all once a triple pattern is
  below `bgpProbeStart`. Each probe is bounded in **work** by
  `paths.WithStepLimit` (`bgpPathProbeSteps`; out of steps = capped, never
  an error). A BGP is re-planned per OPTIONAL/EXISTS row and SHACL focus
  node, so the probes of one evaluation are bounded in total **steps**
  (`probeAllowance`: `bgpProbeFloor` plus half of `evalCtx.n`, the
  evaluation's own work), never in number. A count of 64 made every row past
  the 64th plan blind and turned a per-row EXISTS quadratic (40x at 2,000
  rows, `BenchmarkPathProbeCliff`); work funds the probe that fixes the next
  plan. `evalCtx.n` therefore counts on every `stop()`, cancellable or not.
  A path from a literal is probed like any other (`bgpCandidate.start`). `offPathProbes` and `probeFloor` are
  the differential-test switches (`TestProbeBudgetDoesNotChangeAnswers`);
  `pathProbeHook` lets tests prove probes ran. A pushed-down `Reachable`
  is one step: its cost is the store's, and its answers are cached per
  query, so it is asked at most once per start node.
- `benchmarks/bench_bgp_order_test.go` has written-well vs badly-written
  queries. A 4-pattern chain from a constant costs ~1µs more for planning; the
  badly-written queries went from seconds to µs.

### MemoryStore lookups
- `triplesLocked` must index straight on every bound key pair (`spo[s][p]`,
  `pos[p][o]`, `osp[o][s]`). It used to iterate the outer map and filter the
  second key, so `(?, p, o)` scanned every object of `p`. That cost 10µs on
  `StoreLookup_FilmsByDirector_100k`, down to 77ns after the fix.

- The innermost index maps hold `*term.Triple`, one copy shared by SPO, POS
  and OSP. Most inner maps have a single entry and Go still allocates a group
  of 8 slots for it, so a 48-byte `Triple` value per slot tripled the cost of
  every insert: -45% memory and -13..31% time on loads. Lookups yield `*t`;
  never hand out the pointer, the three indexes share it.

- The two inner index levels are `smallMap`s (`store/memory_smallmap.go`): a
  slice up to 8 entries, a Go map beyond. Nested Go maps cost ~1400 B/triple
  on unique-literal data because a singleton map still allocates an 8-slot
  group; now ~400 (issue #53). Guard: `TestMemoryStoreFootprint` (budget 250).
  Bound lookups pay ~5 ns for it; loads are ~20% faster.
- A singleton level is not a level: `top`/`node` (`memory_index.go`) hold
  the triple itself until a second one arrives, and `delete` folds a level
  back when one is left. The second/third keys come from the triple via
  `keyAt` (every TermKey is cached, so no allocation). Index ~385 -> ~160
  B/triple; the #53 1M repro 610 -> 423 MB, below the reporter's
  dictionary+postings store (506 MB) while keeping direct bound-key lookups.
  Guard: `TestMemoryIndexAgreesWithSet` (random add/remove vs a set, every
  pattern shape and Cardinality, through promotion and folding).
- `URIRef`/`BNode` store only their key; the value is `key[2:]`. One string
  per term, 16-byte struct. Never build one as a struct literal without the
  key — `Defrag` did, and its result had `TermKey == ""` (a store wildcard).
- `NewTransientLiteral` (#98) builds a literal without the cached key; SPARQL
  string functions return one (`newStringLiteral`, toggle
  `offTransientLiterals`), -19% allocations on a string FILTER. It is
  `Equal`/`TermKey`-identical to `NewLiteral`'s but **not `==`**: never
  compare terms with `==` or key a map by `Term`. MemoryStore keys it on
  insert (`Literal.Keyed`). Guard: `FuzzTransientLiteralMatchesNewLiteral`.
- BGP rows are **borrowed** (#98, `sparql/borrowed_row.go`): one working map
  per nesting level, overwritten per matched triple. A consumer of
  `eachBGPSolution`/`eachSolution` that keeps a row copies it (`keepRow`);
  one that only reads it during the call does not. A FILTER over a BGP is
  streamed, so a rejected row is never copied. Toggle `offBorrowedRows`.
  A new consumer that stores a yielded row without `keepRow` corrupts
  results silently (the differential test fails in hundreds of places).
- A consumer that keeps **every** row (`collectBGPSolutions`) sets
  `ec.ownRows`: the last pattern then builds each row in its own map
  (`levelRow`) instead of the working map plus `keepRow`'s copy, which wrote
  every variable twice (-20% on `BenchmarkKeptRows`). Toggle `offOwnedRows`.
- Built-in function arguments go into a stack on `evalCtx`
  (`sparql/arg_slots.go`, toggle `offArgSlots`); a built-in must not keep
  its argument slice. Boolean results are `boolTerm`, never `NewLiteral(bool)`.
  String FILTER over 100k literals after #98: 72 -> 51 ms, 2.1M -> 0.8M
  allocations. What is left per row is boxing a `Literal` into a `Term`.
- `Literal` caches its key (`literalKey`, one allocation, held to `"L:"+N3`
  by `FuzzLiteralKey`); an unescaped lexical form is a substring of it, so a
  large WKT literal is held once. A multi-line one is still held twice (the
  `"""` form escapes `\n`; changing that changes the Badger/SQLite key
  format). `NewLiteral` now pays for the key: never build a literal per row
  when a shared one will do (`sparql.boolTerm` returns two package vars).

### store stress numbers (README "Store Stress Test")
- Ingest and heap delta come from `TestStress3M` (one run). Reads come from
  `BenchmarkStress3M`, which loads each backend once per process and repeats
  every read. The old one-shot timings after an 8 GB ingest measured GC:
  `Len()` differed 47x between identical runs.
- Compare versions by alternating processes AND reversing the order. A version
  that always runs last after 8 GB processes looked 26% slower on
  SubjectLookup; with the order reversed there was no difference.
- modernc SQLite allocates outside the Go heap: heap delta cannot measure it.

### term/ literals and IRIs
- Numeric N3 shorthand (writer and `TermFromKey` decoder) follows the Turtle
  INTEGER/DECIMAL/DOUBLE productions in `term/turtle_numeric.go`. They are
  disjoint, which keeps `TermKey` injective — every store indexes on it. A
  looser check once merged "1.5e3"^^xsd:decimal with the double in the store.
- `testutil.AssertGraphEqual` compares term identity (lexical, datatype, lang,
  dir), never `N3()`. It is exponential on long blank-node chains (every link
  has the same signature): walk such chains link by link in tests.
- `Literal.ValueEqual` (`literal_value.go`) is exact: math/big for integers and
  decimals, XSD lexical spaces only, timezoned and untimezoned dateTimes never
  equal, NaN != NaN, an ill-typed literal equals only an identical one.
- `valueEqual` has two fast paths in front of the exact parse: identical
  lexical forms of one datatype are equal (except language strings and
  `NaN`), and an integer of at most 18 digits compares as int64 against
  bounds clamped once in `init` (`integerRange.lo/hi`). Without them
  `Literal.Eq` on `"1"` vs `"01"` cost 112 ns and two big.Ints; now 22 ns, no
  allocation. Guard: `FuzzValueEqualFastPaths` checks both against
  `refValueEqual`, the big.Int-only reference.
- `NewURIRef` rejects #x00-#x20; `ValidIRI`, `ValidLanguageTag` are exported
  (and re-exported from the root package).

### parsers and serializers
- Relative IRIs go through `internal/iri.Resolve` (RFC 3986 §5.2 on strings).
  Never use net/url for IRIs (it percent-encodes, breaks opaque bases, drops an
  empty `#`), and never unescape a resolved IRI.
- Turtle/TriG parsing is bounded by `WithMaxParseDepth` (default 10000, also on
  rdfloader); serializers flatten nesting beyond 64 (TriG) / `WithMaxNestDepth`
  capped at 1024 (Turtle). A Go stack overflow is fatal and cannot be recovered.
- With `WithBase`, the Turtle and TriG serializers write IRIs relative to the
  base (issue #34) through `internal/iri.Relativize`, which keeps a candidate
  only if `Resolve(base, candidate) == target`. Never shorten an IRI without
  that check: resolution normalises dot segments, so a hand-built relative
  form can name a different resource. A prefixed name still wins over a
  relative IRI. Guard: `FuzzRelativize`.
- A list is written as `( ... )` only under the rule in
  `turtle/serializer_lists.go`; TriG has a copy — keep them in sync. TriG counts
  blank-node references across the whole dataset (`bnodeUsage`); blank nodes
  inside triple terms are never inlined.
- Round-trip tests for multi-graph datasets: use a Badger store and flatten by
  putting the graph name into the predicate; encoding quads as triple terms
  makes the isomorphism check hang.
- RDF/XML parser builds every IRI through `rdfxmlParser.iri`, which holds it
  to `NewURIRef` and keeps the first failure as Parse's error. Never call
  `NewURIRefUnsafe` on attribute or namespace text there: XML accepts
  `urn:a|b`, IRIs do not, and the serializer refuses what the parser let in.
  Guard: `TestParseRejectsIllegalIRIs`.
- RDF/XML serializer renders the body before writing anything (a failed
  Serialize writes nothing) and decides prefixes while rendering; unwritable
  names are `ErrNoQName` / `ErrReservedPropertyName` / `ErrUnrepresentableChar`.
- N-Triples/N-Quads serializers refuse any term their own parser would reject.
  The converse holds too: a datatype IRI goes through `NewURIRef` like every
  other IRI position. `ReadIRI` alone rejects only spaces and controls, so
  `<urn:x|y>` as a datatype used to parse and then fail to serialize. The
  JSON-LD fast path checks datatypes the same way, or the two paths diverge.
- JSON-LD input that is not JSON is `jsonld.ErrInvalidJSON` with line and
  column (`decodeDocument`, which counts newlines as it reads instead of
  buffering the document). It used to be encoding/json's bare message. A read
  failure is not this error; it wraps the reader's error.
- Predicate and datatype IRIs go through a per-parse `internal/iricache`
  (nt/nq/turtle/trig; rdfxml also typed-node names), so a repeated IRI is one
  URIRef (issue #53). Subjects/objects are not cached on purpose: mostly
  distinct, they would fill the bounded cache (4096) and keep predicates out.
  A hit skips validation, so only `Put` what passed it. The JSON-LD fast path
  has its own unbounded per-document map. Guards: `TestParseSharesRepeatedIRIs`
  in each parser package.
- JSON-LD parsing adds to the graph only on success and drops ill-formed IRIs by
  default (`WithStrictIRIs` to fail). `resolveEmptyFragmentVocab` works around
  json-gold dropping an empty `#` in `@vocab`; remove it once upstream fixes it.

### sparql/ every evaluator change is differential-tested (rule)
- **100% on W3C is not evidence of correctness.** `?x ex:p ?x` matched every
  triple of `ex:p` from the first version (March 2026) until 778afcb: the BGP
  loop skipped a variable already in the row without comparing it, which is
  right for a variable an earlier pattern bound (the lookup used it) and wrong
  for one the same pattern bound one position earlier. The W3C suites barely
  contain the shape, and the BGP planner usually hid it by running another
  pattern first. A randomized differential test found it on its first run.
- So: any change to evaluation, planning, pushdown, caching or pre-binding
  must pass a **seeded random differential test** that runs the same queries
  with the change on and off (and pre-bound vs written into the text) and
  requires equal multisets, in addition to W3C and the reference corpus.
  An optimisation with no off switch for that test does not land.
- Generators must cover the shapes implementations get wrong: a variable
  repeated within one pattern (`?x p ?x`, `?s ?s ?o`, `?x path ?x`), shared
  blank-node labels, variables inside triple terms, variables bound only on
  one side of OPTIONAL/MINUS/EXISTS/subqueries, empty groups, duplicates.
- A difference the test finds is a bug to fix or a spec citation to write
  down, never a logged warning left in place.

### sparql/ differential corpus (`testdata/sparql-diff`)
- `generate.py` builds queries from real constructs (OPTIONAL+FILTER, EXISTS,
  MINUS, subqueries, aggregates, paths, arithmetic) over an awkward
  `data.ttl`, runs each in **Oxigraph and rdflib**, and keeps a query only
  when both agree (`queries.json`); disagreements go to
  `disagreements.json`. `TestDifferentialAgainstReferences` compares terms
  **exactly** (lexical form, datatype, language), unlike the W3C runner,
  which matches numbers by value. Fixed seed; Python only to regenerate.
- No xsd:double in `data.ttl`: both engines rewrite a double's lexical form
  ("4.0e0" → "4" / "4.0"), so its results cannot be compared exactly.
- First run found that xsd:decimal was float64 cut to ten digits
  (`12345678901234567.5 + 1` → `…68.0`). Decimal is now exact: `numeric.r`
  (`big.Rat`), canonical XSD 1.1 form (`formatRat`: "178", not "178.0"),
  18 fractional digits for a non-terminating quotient (Oxigraph's choice).
  Guard: `TestDecimalArithmeticIsExact`.
- Exact decimals have three costs a review caught, each guarded:
  - **Growth**: computed decimals over `maxDecimalBits` (4096) are an error;
    nested `?v*?v` grew without bound (20 s). `finiteDigits` gets the power
    of 5 from the bit length plus one `Exp` — dividing out 2s/5s one by one
    was quadratic (3 s on a 200k-digit literal). `TestDecimalGrowthIsBounded`.
  - **Speed**: decimals parse lazily (`numeric.lex`); `fexact` lets two
    values of <= 15 significant digits **within float64's normal range**
    compare as floats (a 1e-400 decimal underflows to 0); `scaledArithmetic`
    does + - * on int64 mantissas, held to big.Rat by
    `FuzzScaledMatchesRat`; `compareShortNumbers` only for well-formed
    xsd:integer/xsd:decimal. `BenchmarkDecimal`: filter +7%, sum +20%,
    orderby +17% against float64.
  - **Every path**: ORDER BY/MIN/MAX, `xsd:string` and casts are exact too;
    NaN/INF/"1_0" do not cast to decimal. `TestDecimalEdges`.

### sparql/ expression semantics
- A nil term means "error" throughout the evaluator. Built-ins get arguments
  already checked for unbound; only FILTER turns an error into false.
- `=` and `<` use `rdfTermEqual`/`valueCompare`; ORDER BY, MIN, MAX use the
  total order in `compareTermValues`. Don't mix them.
- The W3C result comparison matches numbers by value only (`srx.go`), so the
  datatype and lexical form of numeric results need our own tests.
- An ill-typed xsd:boolean used as a boolean is an error (follows SPARQL 1.2
  test `expression/not-not`, which contradicts 1.1).
- Parser-generated variables start with `.` (`isInternalVar`); never hide user
  variables by a `_` prefix again.
- Template blank nodes need one `bnodes.New(false)` per instantiation; don't
  write generated nodes into solution maps, rows can share them.
- A blank-node label in a query pattern is a variable (§4.1.4): the parser
  rewrites `_:b` to `?.bnode:b` (`bnode_vars.go`) in WHERE, EXISTS,
  subqueries and update WHERE, never in templates. It used to be an
  independent wildcard per occurrence. SELECT * and DISTINCT ignore internal
  variables (`solutionKey`). A label in two BGPs is a parse error
  (`claimBlankLabels`; a FILTER does not end a BGP, every other element does). The COUNT/ASK store shortcuts refuse a pattern
  with a repeated variable: a store pattern has only wildcards.
- Known gaps: `BNODE("x")` is not fresh per solution; aggregates inside
  function calls stay unbound in SELECT and HAVING (ORDER BY replaces them
  first, `orderAggregates`). HAVING without groups is a filter
  (`havingAsFilter`).
- GROUP BY, HAVING and aggregate ORDER BY apply to every query form
  (`isGrouped`; `applyModifiers` for CONSTRUCT/DESCRIBE): a template or
  `DESCRIBE ?v` sees grouped rows. A grouped ASK skips the `Exists` shortcut
  and the one-solution LIMIT pushdown. Guards: `TestGroupingInEveryQueryForm`,
  `TestGroupedFormsAgreeWithSelect`.

### shacl/ recursion, datatypes, order
- Any new place that creates an `evalContext` or `nodeExprContext` must pass on
  `guard` (`sharedGuard()`); a fresh guard lets a cycle through that boundary
  overflow the stack. Recursive (shape, node) pairs are assumed to conform
  (§3.4.3); the guard is a per-path set, not a cache.
- Shape definitions in node expressions come from
  `nodeExprContext.shapeDefinitions()`, never `ctx.dataGraph` (the W3C tests
  keep shapes and data in one graph and cannot catch this).
- `Validate` sorts the report (`orderResults`); blank-node labels only break
  ties. `ResultMessages` is shared with the graph index — copy before sorting.
- `sh:datatype` lexical checks live in `xsd_lexical.go` (XSD 1.1 grammars, no
  whitespace trimming; "1."^^xsd:decimal is valid).
- Processor failures that don't change conforms go through `cfg.report` /
  `WithErrorHandler`: unsupported `sh:entailment` (`ErrUnsupportedEntailment`)
  and declared `sh:SPARQLFunction` with advanced features off.

### reasoning/ (RDFS + OWL 2 RL)
- Entry: `Expand(g, RDFS|OWLRL)` → `ExpandCheck` (also returns `[]Inconsistency`)
- **A class may be a blank node.** An anonymous class expression (`owl:Restriction`)
  has no IRI, so class-valued indexes (`domains`, `ranges`, `subClassOf`,
  `equivClass`) are typed `[]term.Subject`, never `[]term.URIRef`. Never
  type-assert a class to `term.URIRef` before an index lookup — key it with
  `term.TermKey()` directly. `term.Subject` admits `URIRef`/`BNode` and excludes
  `Literal`, which is what keeps a literal from being treated as a class.
- **Property**-valued indexes (`subPropOf`, `inverseOf`, `equivProp`) stay
  `term.URIRef` — RDFS and OWL 2 RL both require a property to be named.
- `ExpandCheck` must alternate RDFS and OWL RL closures **to a joint fixpoint**:
  each closure only reaches its own fixed point and does not see the other's
  output (an OWL rule derives an `rdf:type` triple that rdfs9 must then act on,
  and vice versa). Neither regime mints new terms, so the loop terminates.
- Each closure's dedup set is seeded from the graph, so re-running `Expand` on a
  closed graph adds 0 triples — that invariant is the fixpoint test.
- Regression tests for both of the above: `reasoning/bnodeclass_test.go`
