---
format: https://specscore.org/feature-specification
status: Approved
---

# Feature: TugQL — YAML serialization of dal.StructuredQuery

> [SpecsCore.**Studio**](https://specscore.studio): | [Explore](https://specscore.studio/app/github.com/dal-go/dalgo/spec/features/tugql?op=explore) | [Edit](https://specscore.studio/app/github.com/dal-go/dalgo/spec/features/tugql?op=edit) | [Ask question](https://specscore.studio/app/github.com/dal-go/dalgo/spec/features/tugql?op=ask) | [Request change](https://specscore.studio/app/github.com/dal-go/dalgo/spec/features/tugql?op=request-change) |
**Status:** Approved
**Date:** 2026-06-05
**Owner:** alex
**Source Ideas:** —
**Supersedes:** —
**Grade:** A

## Summary

TugQL is a 1:1, lossless, human-readable **YAML serialization of dalgo's `dal.StructuredQuery`**. This Feature adds a top-level `tugql` package that (de)serializes between `dal.StructuredQuery` and a TugQL YAML document for the core relational read-only subset, documents the YAML shape, and proves a lossless round-trip in both directions. It also **publishes TugQL** as a public artifact: a JSON Schema (generated from the Go types) and a set of example documents, served as a documented site at **https://dal-go.github.io/tugql/** so TugQL files can be validated by any tool and read by humans. It serves any dalgo consumer that needs to save, hand-edit, diff, and reload a structured query as text — first among them DataTug's serve-brokered query builder. Realizes the cross-repo Idea `specscore:idea/tugql-datatug-query-language@github.com/datatug/datatug`.

## Problem

dalgo models structured queries (`dal.StructuredQuery` — `From`/`Where`/`OrderBy`/`Columns`/`Limit`/`Offset` over `Expression`, `Condition`, `Column`, `FromSource` nodes) but has **no textual, human-readable, round-trippable form** for them. A consumer that wants to persist a query, edit it by hand, diff it in version control, or move it across a wire must reach into Go structs or invent an ad-hoc encoding. DataTug's serve-brokered query builder already assumes such a form ("TugQL YAML") exists and is lossless (`REQ:tugql-yaml-form`), but nothing defines it. This Feature defines TugQL for the core relational subset so the serialization is one canonical thing in dalgo rather than per-consumer reinvention.

## Behavior

### Representation

TugQL is plain YAML over the existing `dal` query model — no bespoke grammar, no new AST.

#### REQ: serialize-structuredquery

The `tugql` package MUST provide serialization from an in-scope `dal.StructuredQuery` to a TugQL YAML document, and deserialization from a TugQL YAML document back to a `dal.StructuredQuery`. TugQL YAML MUST be plain YAML produced and consumed by a standard YAML library — no bespoke grammar or hand-written parser.

#### REQ: covered-subset

TugQL MUST represent the core relational read-only subset of `dal.StructuredQuery`: a single `From` whose `Joins()` is empty, over a **root** `dal.CollectionRef` base (a flat named recordset, `Parent() == nil`); the selected `Columns`; the `Where` `Condition` (both `Comparison` nodes and And/Or `GroupCondition` trees); `OrderBy` expressions; and `Limit`/`Offset`. The expression nodes in scope are field references (`FieldRef`), constants (`Constant`), and constant arrays (`Array`, for `In` membership). The comparison operators in scope are `==`, `In`, `>`, `>=`, `<`, `<=`; the group operators are `And`/`Or`. Literal values are carried **inline** as `Constant`/`Array` expressions — `dal.StructuredQuery` has no separate parameter list (`QueryArg` belongs to `dal.TextQuery`, which is out of scope). Each in-scope `dal` node MUST have a defined YAML representation.

#### REQ: null-tests

TugQL MUST represent `dal.IsNullCondition` as a condition form of its own: `isNull: <expression>` for `x IS NULL` and `isNotNull: <expression>` for `x IS NOT NULL`, each holding exactly one expression. A condition mapping contains exactly one of comparison (`op`/`left`/`right`), `and`, `or`, `exists`, `notExists`, `isNull` or `isNotNull`; a document that sets two of them MUST be rejected with an error that names the forms. A null test is valid wherever a condition is (`where`, `having`, inside `and`/`or`, inside a nested query) and MUST be rejected in a join's `on` list, which stays equality-only. Its operand is a field, a literal, arithmetic over those, or a scalar subquery; an aggregate is valid only in `having`, and a `values` list, `star` and `param` MUST be rejected at parse, with the path of the null test in the error, in both the Go and the TypeScript engine. Serialization and deserialization of a null test MUST round-trip structurally and canonically, and the generated schema MUST accept it.

#### REQ: reject-out-of-scope

Serialization MUST reject (with a clear, descriptive error) any `dal.StructuredQuery` outside the covered subset — a `From` with a non-empty `Joins()` (joins), a base that is a `CollectionGroupRef` or a parented `CollectionRef` (`Parent() != nil`), a `GroupBy`, an aggregate or scalar function, a cursor/`StartFrom`, or a comparison/group operator outside the in-scope set — rather than silently dropping it. TugQL MUST NOT emit a document that loses query semantics.

### Round-trip fidelity

A TugQL document and the `StructuredQuery` it encodes must be interconvertible without loss, and serialization must be stable enough to diff.

#### REQ: round-trip-structural

For any in-scope `dal.StructuredQuery` `q`, `deserialize(serialize(q))` MUST reconstruct a `StructuredQuery` that is structurally equal to `q` — identical `From`, `Columns`, `Where` condition tree (including inline `Constant`/`Array` values), `OrderBy`, `Limit`, and `Offset`.

#### REQ: round-trip-canonical

Serialization MUST be canonical: for any valid in-scope TugQL YAML document `d`, `serialize(deserialize(d))` MUST produce byte-identical YAML (stable key ordering and formatting), so saved queries diff cleanly across edits.

### Errors and validation

#### REQ: invalid-input-errors

Deserializing malformed or schema-invalid TugQL YAML — unknown keys, wrong value types, missing required fields, or an unknown operator — MUST return a descriptive error identifying the problem and MUST NOT return a partially-populated `StructuredQuery`.

### Package and documentation

#### REQ: package-location

TugQL MUST live in a new top-level package `github.com/dal-go/dalgo/tugql` that imports `dal`. It MUST NOT add a YAML dependency to the `dal` package.

#### REQ: documented-shape

The package MUST document the TugQL YAML shape — the mapping from each in-scope `dal` node (`From` / root `CollectionRef`, `Column`, `Comparison`, `GroupCondition`, `IsNullCondition`, `OrderExpression`, `FieldRef`, `Constant`, `Array`, `Operator`) to its YAML representation — versioned in-repo alongside the code.

### Published schema and examples

TugQL is published as a public, tool-validatable artifact so consumers in any language can validate a `.tugql.yaml` and humans can read the shape.

#### REQ: machine-checkable-schema

The package MUST provide a **JSON Schema (draft 2020-12)** describing the in-scope TugQL YAML, **generated from the `tugql` Go types** (the types are the single source of truth). It MUST be emitted in both serializations — `schema.json` (the canonical `$id`, `https://dal-go.github.io/tugql/schema.json`) and `schema.yaml` (identical content) — and CI MUST fail if the committed schema is stale relative to the Go types (regenerate-and-diff).

#### REQ: schema-accepts-serializer-output

Every TugQL document produced by `serialize` for an in-scope `dal.StructuredQuery` MUST validate against the generated schema. A test MUST assert this over a representative set of in-scope queries, so the schema (generated from the types) and the serializer's actual output cannot drift.

#### REQ: example-documents

The package MUST provide a set of example TugQL documents that together exercise the in-scope subset (source, columns, comparison + And/Or group filters, ordering, limit/offset). Each example MUST be a valid TugQL document (it deserializes to a `dal.StructuredQuery`) **and** MUST validate against the schema; CI MUST enforce both.

#### REQ: published-site

The schema (both serializations), the example documents, and a human-readable, styled index page documenting the node→YAML mapping MUST be published at **https://dal-go.github.io/tugql/** (served from the `dal-go.github.io` repository) and MUST be kept in sync with the `tugql` package — the publish MUST be driven from the generated artifacts, not hand-maintained separately.

### Additive TugQL authoring adapter

TugQL has two forms of one language: the structured **TugQL YAML** form, whose `Serialize` and `Deserialize` APIs stay plain YAML over `dal.StructuredQuery`, and the **TugQL text** form, an additive authoring adapter that parses into a versioned TugQTree and resolves supported authoring constructs into that same existing query model. A query saved by a tool has one type, `TugQL`; the text body is `<id>.query.tugql` and the structured YAML body is `<id>.query.tugql.yaml`.

#### REQ:tugql-authoring-adapter

The `tugql` package MUST expose additive `ParseTugQL`, `ResolveTugQL`, and `FormatTugQL` APIs with supporting document, tree, context, option, result, and diagnostic types. Every executable `TugQLDocument` MUST carry `sourceMetadata: {format: "tugql", version: 1}`; parsing source happens before missing-tree checks so malformed source diagnostics are not masked. Human approval was recorded verbatim: **Alex (2026-10-10): “Approve these additive APIs for TugQL parsing, resolution, and formatting”.** The text profile MUST preserve parameters, ordered `WITH` CTE/import definitions, select-list blocks, scalar subqueries, joins, and source-positioned diagnostics in a versioned TugQTree document; syntax parsing MUST remain independent of schema authorization. Resolution MUST bind declared parameters, require caller-authorized schemas and revision-pinned imports, validate exact relationship metadata before expanding omitted `ON`, and lower supported constructs through the existing TugQL deserializer into `dal.StructuredQuery`. Import `USING` maps support typed scalar literals and parameters declared by the importing query; row-field or arbitrary expression mappings MUST fail closed until lateral/evaluated import semantics are specified. An omitted projection MUST merge joined key fields only for complete authorized exact-typed equality relationships on INNER joins; LEFT joins preserve distinct keys because null extension can distinguish them. Scalar subqueries MUST retain existing engine cardinality behavior. It MUST NOT add a second executor, perform ambient filesystem or network reads, return an executable partial query, or change existing TugQL YAML behavior. Unsupported execution semantics MUST fail closed with a diagnostic.

The version 1 parameter catalog is exactly `integer`, `decimal`, `string`, `boolean`, `date`, `datetime`, and `timestamp` (case-insensitive type spelling, with no abbreviated aliases). Decimal defaults and bindings use finite exact decimal text; date literals use real `YYYY-MM-DD` dates; datetime and timestamp literals use RFC3339 text. Resolution MUST fail closed for decimal and datetime/timestamp execution until the existing engine can prove numerically exact decimal and instant-aware timestamp comparison semantics.

For output type inference, the version 1 adapter accepts the existing schema type spellings `integer`, `int`, `int32`, `int64`, `decimal`, `numeric`, `float`, `float32`, `float64`, and `number`; `real` and unknown types fail closed for computed numeric outputs. Supported binary arithmetic and `SUM`/`AVG` report the adapter's generic `number` metadata type, matching float64-based evaluation on the generic non-money executor path. TugQL does not enforce a non-money execution mode; this metadata is not a width-preserving or exact-arithmetic promise, and money-configured behavior remains outside this authoring profile. `SUM`/`AVG` require numeric operands. Exact `decimal`/`numeric` arithmetic, comparison, ordering, grouping, distinct, and `SUM`/`AVG`/`MIN`/`MAX` operations fail closed until exact executor semantics are available, though raw projection and `COUNT` remain supported. `date` values use canonical ISO dates and may be compared/ordered; `datetime` and `timestamp` operations requiring comparison or ordering fail closed. Ordered comparisons require compatible operand types; cross-family string/numeric ordering is rejected. Computed `ORDER BY` expressions fail closed until supported by the existing query model.

Formatting MUST preserve comments and normalize reserved keyword casing and structural indentation according to the configured precedence. The shared versioned corpus MUST pin equivalent TugQTree semantic objects, diagnostic codes/spans, and execution outcomes across Go and TypeScript; YAML emitters MUST preserve equivalent YAML semantics, while ordering and quoting may differ by language. Shared fixture files themselves MUST be byte-identical and protected by `manifest.sha256`. Resolution MUST enforce a 128-level structural-depth limit and a 5,000-node semantic budget before recursive validation or lowering. The aggregate semantic-node charge is the authored root document plus each parsed pinned import occurrence once (repeated imports count once per occurrence), plus any positive difference between the final expanded root query and the authored root query. Independently, every expanded CTE, import, and scalar-query body MUST remain within 5,000 canonical semantic nodes and 128 levels before another recursive walk or copy; this also applies to unused definitions because version 1 eagerly validates and expands every declared definition. Import expansion is capped at 128 documents. These per-body checks do not replace the aggregate budget.

The version 1 text grammar does not include multiline `EXISTS` condition blocks. Such source is rejected as invalid condition syntax; exact diagnostic parity for this unsupported form is not part of the shared-language contract. A caller-created TugQTree may use the supported canonical EXISTS condition shape, which is validated and resolved through the ordinary authorization and resource-limit paths.

### Cross-database sources

#### REQ:tugql-cross-database

The TugQL text form MUST let one query read sources from several databases. A document MAY open with a top-level `databases (` block, before `parameters`, that declares each database alias once per line as `alias` or `alias = '<target>'`. An alias is an unquoted word that is not a reserved keyword; aliases are unique case-insensitively. A target is a non-empty single-quoted string, opaque to DALgo: a reference such as `'datatug://chinook/sales?env=prod'` or a connection string. It MUST be quoted because `//` starts a comment. A target that carries a password MUST be rejected with `database_credentials`, whose message names only the alias; credentials come from the caller, never from query text. The check is textual, never URL parsing, so a malformed URL cannot hide a password: (1) at the start of the target and right after every `://`, take the text that follows; when it contains `@` and the part before its first `@` contains no `/`, that part is user information and MUST NOT contain `:`; (2) `password`, `pwd` or `passwd`, case-insensitively, followed by optional spaces or tabs and `=`, MUST NOT appear at the start of the target or right after `;`, `&`, `?`, `,`, a space or a tab. An alias declared without a target is bound by the caller.

A `from` or `join` source, in the main query, a CTE or a scalar subquery, MAY be qualified as `alias::path`, where `::` touches the alias and the dotted or slash path that follows. An unqualified source reads the caller's default database, so a document with no `databases` block keeps its existing meaning; in a document that declares databases, an unqualified source matches only authorized schemas whose `Database` is empty. A qualifier with spaces around `::` or a quoted alias is `invalid_database_qualifier`. A qualifier naming an undeclared alias is `undeclared_database`, a declared alias no source uses is `unused_database`, a duplicate alias is `duplicate_database`, and a `databases` block anywhere but the start of the root document (a nested query or an imported saved query) is `nested_databases`. Imported saved queries do not carry databases in version 1.

The TugQTree carries the declarations as `databases: [{name, target?}]` (exported as `TugQLTree.Databases` of `TugQLDatabase`), and a qualified source carries `database: <alias>` exactly as TugQL YAML already does, so resolution lowers it to `dal.NewDatabaseCollectionRef` and `dal.ExecuteFederatedQuery` routes it by alias through the caller's `DatabaseResolver`. Resolution MUST match a qualified source only against authorized schemas of that `Database`. A join between sources of different databases MUST state its `on` explicitly; an omitted `on` there is `cross_database_relationship`, because relationship metadata names no database. Printing and YAML conversion MUST round-trip the block and the qualifiers; a target is printed single-quoted. `dal.ExecuteFederatedQuery` requires every source to be qualified: an unqualified source has no database to route to and fails closed, so a caller that wants a default database in a federated query binds it as an alias. Binding aliases to executors, and any policy about which target forms a saved query may hold, belong to the caller.

Human approval was recorded verbatim: **Alexander Trakhimenok (2026-11-07): “I like the `databases` section and the `::` separator”** and **“Proceed.”** The shared Go/TypeScript conformance vectors are `tugql/testdata/tugql/v1/cross-database.json`, listed in `manifest.sha256`.

### Comments

#### REQ:tugql-comments

The TugQL text form MUST support two end-of-line comment markers, `--` and `//`. Each starts a comment that runs to the end of the line, and each is recognised only outside string literals (`'…'`) and quoted identifiers (`"…"`, `` `…` ``), so `'https://example.com/x'` and `"a//b"` contain no comment. `#` is NOT a comment in the text form. The formatter MUST keep each comment and the author's marker (`//` stays `//`, `--` stays `--`). Comments live on the parsed TugQTree (`TugQLTree.Comments`), never on `dal.StructuredQuery`, and MUST NOT influence resolution, authorization or generated SQL: no `//` (or any comment text) may reach emitted SQL outside a literal or quoted identifier, and an emitter that carries a comment writes it as `--`.

The structured TugQL YAML form carries comments as YAML `#` comments. Text to YAML turns both markers into `#`: comment lines above a clause become the head comment above that clause key, and a comment after code on a clause's line becomes its same-line comment. YAML to text turns `#` into `--`. A text, YAML, text round trip therefore keeps every comment and its placement, with one documented and accepted loss: a `//` comment returns as `--`. A comment with no clean anchor (inside a multi-line `PARAMETERS`, `WITH` or `SELECT` block, or on a YAML node that is not a clause) becomes a leading comment of the nearest following clause; a comment after the last clause becomes a document-end comment. A comment is never dropped. The exported conversion surface is `TugQLToYAML`, `YAMLToTugQL` and `PrintTugQL` plus the `TugQLComments`, `TugQLCommentGroup` and `TugQLComment` types and the `TugQLTree.Comments` field. Constructs that have no text spelling fail `YAMLToTugQL`/`PrintTugQL` closed with a diagnostic.

Human approval was recorded verbatim: **Alexander Trakhimenok (2026-10-23): “let's support -- in text form and translate this comments to # in yaml form”** and **“I think we should support // form as well - this is what a lot of developers know and use instinctevely. I always missed // form in SQL”**. The shared Go/TypeScript conformance vectors are `tugql/testdata/tugql/v1/comments.json`, listed in `manifest.sha256`; for those vectors both implementations MUST emit byte-identical YAML.

### Pipes extension (MVP, pending approval)

<!-- BEGIN pipes-extension: founder-requested MVP awaiting formal approval. Not covered by the "Approved" status of this document. -->

> **Status of this section: PENDING APPROVAL.** The founder asked in chat on 2026-12-03 for an MVP of pipes as the extension mechanism of TugQL, to be delivered as a draft pull request. No approval of the grammar or of the exported Go API below has been recorded. Until one is recorded here verbatim, with the person and the date, everything between the BEGIN and END markers of this section is a proposal: it may change or be removed without a compatibility period, and it MUST NOT be released.

#### REQ:tugql-pipes

**Purpose.** A pipe is an external, typed transformation of rows (an OpenFlange pipe). TugQL can send the rows of a complete query through a chain of pipes and read the result as a table. DALgo knows nothing about how a pipe is found, verified or run: the caller supplies a catalog that describes pipes and a runner that executes them. DALgo MUST NOT import an OpenFlange module.

**Declaration.** A document MAY open with a top-level `pipes (` block, before `parameters`; `databases (` and `pipes (` may come in either order, once each. The block follows the lexical rules of `databases (`: one declaration per line, `alias` or `alias = '<reference>'`. An alias is an unquoted word that is not a reserved keyword or an aggregate function name; aliases are unique case-insensitively and MUST differ, case-insensitively, from every database alias. A reference is a non-empty single-quoted string, opaque to DALgo. A reference that carries a password is rejected with `pipe_credentials` (user information with `:` right after `://`, or a `password`/`pwd`/`passwd` key, as for database targets). An alias without a reference is bound by the caller. A pipe is used only through a declared alias, matched exactly: an alias that is not declared is `undeclared_pipe`, a declared alias no chain uses is `unused_pipe`, an alias that is also a database alias is `pipe_alias_conflict`, a duplicate is `duplicate_pipe`, a malformed declaration is `invalid_pipe`, a malformed block is `invalid_pipes` or `unclosed_pipes`, and a `pipes` block anywhere but the start of the root document, including an imported saved query, is `nested_pipes`. Imported saved queries cannot use pipes in this version.

**Chain.** A pipe chain follows a complete, closed query, in exactly two places: (1) after the closing parenthesis of a CTE body, on the same line: `) | lower | stats(digits = 2)`; (2) after the last clause of the root query, on its own final unindented line starting with `|`, in which case the document's result is the chain's output. A chain is one line. A `|` anywhere else (inside a clause, between clauses, on a second chain line) is `misplaced_pipe`; a chain inside a CTE body or a scalar subquery is `nested_pipe`. Text has no derived-table source, so there is no third place.

```
chain    = stage { stage } ;
stage    = "|" alias [ "(" [ argument { "," argument } ] ")" ] [ "." port ] ;
argument = name "=" ( string | [ "+" | "-" ] integer | "true" | "false" | "@" parameter ) ;
alias    = word that is declared in the pipes block ;
name     = word ;        port = word ;
```

Arguments are named scalars only; each name appears once. A word here is an unquoted identifier and may be a keyword of the query grammar (`limit = 1`) because a chain line is not a clause. Decimal literals, `null`, field references and expressions are not arguments. A malformed chain is `invalid_pipe_chain`. `||` remains one token and is never two bars. The scalar form `alias(expr, name = value) as Name` is NOT part of this MVP: calling a declared alias as a function is `pipe_scalar_unsupported`.

Every parse diagnostic carries the source position of the offending token or line. `PrintTugQL` and `FormatTugQL` MUST round-trip the block and the chains canonically: the block prints after `databases` and before `parameters`, a chain prints as `| alias(name = value, ...).port` with single spaces, an empty `()` is dropped, and the formatter's keyword-case option never changes a chain line's words.

**Tree.** The TugQTree carries `pipes: [{name, target?}]` after `databases`, `pipeline: [{pipe, arguments?: [{name, expression}], output?}]` on a CTE definition, and a root `pipeline` after `query`. A tree with none of them is unchanged, byte for byte, in every form. A caller-built tree is held to the same rules as text.

**Resolution.** `TugQLResolveContext.Pipes` is the caller's catalog: `LookupPipe(alias, reference)` returns the pipe's contract (resolved reference, input and output ports with their typed columns, parameters). Resolution MUST fail closed, with one diagnostic and no query, when: the document uses pipes and no catalog was supplied (`pipes_unsupported`, "pipe extensions are not available in this host"); the catalog does not know the alias (`unknown_pipe`); the pipe does not have exactly one required input (`pipe_input_arity`); a column the input port declares is missing from the rows it is fed or has another type family, or an input port marked `SingleValue` is fed anything but exactly one column or a value of another type family (`pipe_input_schema`; the single column's name is not compared); an argument names no parameter, has the wrong type, or a required parameter without a default is not given (`pipe_parameter`); the selected output does not exist, or no port was selected and the pipe has several outputs none of which is named `out` (`pipe_output`); another output is required and would be discarded (`pipe_required_output`); the output read declares no columns (`pipe_untyped_output`) or declares a column that is unnamed, duplicated, or not `string`, `integer`, `number`, `boolean` or `date` (`pipe_output_type`). Without a port suffix a stage reads, in this order: the pipe's only output, whatever its name; else its only required output, the others being optional and simply not consumed; else the output named `out` (the OpenFlange standard-library convention); else resolution fails with `pipe_output`. `pipe_required_output` is for any OTHER required output left unread, including when an optional port is selected explicitly. A query parameter bound to null is an argument that was not given.

The columns of the last stage's output become the columns of the CTE (or of the document), so everything the document composes on them resolves and type-checks as for any table. Without finer information from the pipe, the lineage of every output column is the union of the lineage of all columns the chain was fed. The chain's input query is resolved and lowered exactly like a root query, with the same authorization, and nothing about a pipe-free document changes: `TugQLResolved.Pipes` is nil for it and its `dal.StructuredQuery` is the one produced before this extension.

**Known limitations of resolution.** Lineage stays "all inputs"; finer lineage declared by a pipe is future work. The columns a pipe produces are treated as authorized because the columns it was fed were: DALgo applies no field-level policy to derived values, so a host with field-level policy MUST enforce it in its catalog or runner. `ExecuteTugQL` on a document without pipes uses `Databases` when it is set and `Default` otherwise.

**Host mapping of single-value ports (convention, implemented by the host, not by DALgo).** An OpenFlange port of kind `values` carries bare items. The host's catalog presents it as a one-column port whose column is named after the port and marks the input `TugQLPipePort.SingleValue`. For an input, the host unwraps the single input column's value to the item; for an output, it wraps the item as `{<port name>: value}`. Thus `select c.Email`, `| lower` (port `text`, output column `text`), `| mask` (one column in, output column `email`) resolves without renaming.

**Execution.** Pipes add a row source, not a second query executor. `ResolveTugQL` lowers a chain to a source of the reserved database `tugql$pipes` (`TugQLPipeDatabase`), read by a plain projection of the declared columns, and records the chain in `TugQLResolved.Pipes`: the input query, the pinned calls and the output columns. `ExecuteTugQL` runs the resolved query through `dal.ExecuteFederatedQuery` and serves that database itself: on first read of a chain's output it runs the input query through the existing executors, streams its rows (exactly the projected columns, as JSON-object records keyed by column name) through the caller's `TugQLPipeRunner`, stage by stage, and checks every produced row against the declared columns (a missing column is null; an undeclared column or a value of the wrong type fails the query). Whatever a document composes on a pipe-backed CTE (filters, joins, grouping, ordering, limits) is evaluated by the engine-independent executor and MUST NOT be pushed down past the pipe. In a query that reads a pipe's output, unqualified sources are lowered under the reserved database `tugql$default` (`TugQLDefaultDatabase`) and served by the caller's default executor. A document cannot name a `tugql$` database. `ExecuteTugQL` MUST fail before any engine is contacted when the document uses pipes and no runner was supplied, MUST honour context cancellation between rows, MUST close every iterator it opened on every path, and starts no goroutines. A chain runs at most once per execution; its output is held in memory, bounded by `MaxPipeRows` (default 100000), and exceeding the bound fails the query rather than truncating it.

**Exported Go surface** (package `tugql`, all additive): `TugQLPipe`, `TugQLPipeStage`, `TugQLPipeArgument`, the fields `TugQLTree.Pipes`, `TugQLTree.Pipeline`, `TugQLDefinition.Pipeline`; `TugQLPipeCatalog`, `TugQLPipeContract`, `TugQLPipePort`, `TugQLPipeColumn`, `TugQLPipeParameter`, the field `TugQLResolveContext.Pipes`; `TugQLPipeCall`, `TugQLPipeSource`, `TugQLPipePlan`, the field `TugQLResolved.Pipes`; `TugQLRowIterator`, `TugQLPipeRunner`, `TugQLExecuteOptions`, `ExecuteTugQL`; the constants `TugQLPipeDatabase`, `TugQLDefaultDatabase`, `DefaultTugQLMaxPipeRows`. No existing exported signature changes. The `dal` package is unchanged.

Parser conformance vectors are `tugql/testdata/pipes/cases.json`, protected by `manifest.sha256` in that directory. No other implementation vendors them yet.

**Approval.** Requested by the founder in chat on 2026-12-03 as an MVP. Formal approval of the grammar and of the exported API: not yet recorded.

<!-- END pipes-extension -->

## Acceptance Criteria

### AC: serialize-and-back (verifies REQ:serialize-structuredquery)

**Given** an in-scope `dal.StructuredQuery` built in Go
**When** it is serialized with the `tugql` package and the resulting document is deserialized
**Then** a `dal.StructuredQuery` is returned and the document is plain YAML parseable by a standard YAML library.

### AC: subset-nodes-represented (verifies REQ:covered-subset)

**Given** a `StructuredQuery` with a single `From` (no joins) over a root `CollectionRef`, selected `Columns`, a `Where` combining `Comparison` (with inline `Constant`/`Array` values) and And/Or `GroupCondition`, `OrderBy`, `Limit`, and `Offset`
**When** it is serialized to TugQL YAML
**Then** the YAML contains a defined representation for each of those nodes (source, columns, where tree with inline constants, order, limit, offset) with no node omitted.

### AC: null-tests-round-trip (verifies REQ:null-tests, REQ:round-trip-canonical, REQ:schema-accepts-serializer-output)

**Given** TugQL documents that use `isNull` and `isNotNull` in `where`, in `having`, inside `and`/`or` groups, over a field, an arithmetic expression and (in `having`) an aggregate
**When** each is deserialized, serialized, and validated against the generated schema
**Then** the output is byte-identical to the input, the schema accepts it, and the same document read as JSON gives a structurally equal query.

### AC: null-test-operands-and-forms-rejected (verifies REQ:null-tests, REQ:invalid-input-errors)

**Given** a null test whose operand is a `values` list, `star`, a `param`, or an aggregate in `where`, a null test inside a join's `on`, and a condition that sets `isNull` together with `isNotNull`, `op`, `and`, `or`, `exists` or `notExists`
**When** each document is deserialized
**Then** a descriptive error is returned (naming the null test's path, or the forms that were mixed) and no `StructuredQuery` is produced.

### AC: out-of-scope-rejected (verifies REQ:reject-out-of-scope)

**Given** a `StructuredQuery` whose `From` has a non-empty `Joins()` (or a `CollectionGroupRef` / parented `CollectionRef` base, a `GroupBy`, a function, or a cursor)
**When** it is passed to serialization
**Then** serialization returns a descriptive error naming the unsupported construct and produces no TugQL document.

### AC: structural-round-trip (verifies REQ:round-trip-structural)

**Given** an in-scope `StructuredQuery` `q`
**When** `deserialize(serialize(q))` is computed
**Then** the resulting query is structurally equal to `q` across `From`, `Columns`, `Where` (including inline `Constant`/`Array` values), `OrderBy`, `Limit`, and `Offset`.

### AC: canonical-round-trip (verifies REQ:round-trip-canonical)

**Given** a valid in-scope TugQL YAML document `d`
**When** `serialize(deserialize(d))` is computed
**Then** the output is byte-identical to `d` (stable key ordering and formatting).

### AC: invalid-yaml-rejected (verifies REQ:invalid-input-errors)

**Given** a TugQL YAML document with an unknown key, a wrong value type, or an unknown operator
**When** it is deserialized
**Then** a descriptive error is returned and no partially-populated `StructuredQuery` is produced.

### AC: lives-in-tugql-package (verifies REQ:package-location)

**Given** the dalgo module
**When** the TugQL code is located
**Then** it resides in package `github.com/dal-go/dalgo/tugql`, imports `dal`, and the `dal` package has gained no YAML dependency.

### AC: shape-documented (verifies REQ:documented-shape)

**Given** the `tugql` package
**When** a reader looks for the TugQL YAML shape
**Then** in-repo documentation maps each in-scope `dal` node to its YAML representation.

### AC: schema-generated-and-fresh (verifies REQ:machine-checkable-schema)

**Given** the `tugql` Go types and the committed `schema.json` / `schema.yaml`
**When** the schema is regenerated from the types in CI
**Then** a JSON Schema (draft 2020-12) is produced in both serializations with a canonical `$id` of `https://dal-go.github.io/tugql/schema.json`, and CI fails if the regenerated schema differs from the committed one.

### AC: serialized-validates-against-schema (verifies REQ:schema-accepts-serializer-output)

**Given** a representative set of in-scope `dal.StructuredQuery` values
**When** each is serialized to TugQL YAML and the output is validated against the generated schema
**Then** every serialized document passes schema validation (the serializer and schema agree).

### AC: examples-valid (verifies REQ:example-documents)

**Given** the set of example TugQL documents
**When** CI runs
**Then** each example deserializes to a `dal.StructuredQuery` and validates against the schema, and together they exercise source, columns, comparison + And/Or group filters, ordering, and limit/offset.

### AC: site-published (verifies REQ:published-site)

**Given** the generated schema, examples, and index page
**When** the publish runs
**Then** `https://dal-go.github.io/tugql/` serves `schema.json`, `schema.yaml`, the example documents, and a styled index page documenting the node→YAML mapping, sourced from the generated artifacts (not hand-maintained).

### AC: tugql-authoring-adapter (verifies REQ:tugql-authoring-adapter)

**Given** a valid TugQL document using parameters, ordered CTE/import definitions, select-list blocks, scalar subqueries, or joins, plus an explicitly supplied authorized schema and pinned import contents where resolution needs them
**When** it is parsed, formatted, and resolved
**Then** parsing returns one complete versioned TugQTree whose semantic JSON model matches the shared Go/TypeScript corpus. The shared corpus files and expected source/YAML fixtures are byte-identical; language YAML emitters may differ in key order and quoting while decoding to the same TugQTree semantics. Resolution returns a `dal.StructuredQuery` with ordered typed output lineage and dependency/relationship receipts or a positioned diagnostic with no query. For scalar outputs, Go's legacy query representation places the alias on the containing column (`as` beside `query`), while TypeScript's recursive query model places it inside the nested query (`query.as`); both retain the same scalar result name and cardinality. Formatting preserves comments and applies effective style. The legacy TugQL YAML API and format remain unchanged.

### AC: tugql-comments (verifies REQ:tugql-comments)

**Given** TugQL text containing `--` and `//` comments (leading, trailing, blank-line separated, consecutive, mixed markers, with no clean anchor, and document-trailing) and the same markers inside string literals and quoted identifiers
**When** it is lexed, formatted, converted to TugQL YAML, converted back to text, and resolved
**Then** only the real comments are recognised, the formatter keeps each marker, the YAML carries them as `#` head and same-line comments, the round-trip text carries them as `--`, and the resolved query is identical to the one resolved without comments, with no `//` outside literals.

### AC: tugql-cross-database (verifies REQ:tugql-cross-database)

**Given** a TugQL document whose `databases` block declares `sales = 'datatug://chinook/sales'` and `geo`, a main query joining `sales::Invoice` to `geo::Country` with an explicit `on`, a CTE over `sales::Invoice` and a scalar subquery over `sales::Invoice`, plus authorized schemas for databases `sales` and `geo`
**When** it is parsed, printed, converted to YAML and back, resolved, and executed through `dal.ExecuteFederatedQuery` with a resolver mapping `sales` and `geo` to two in-memory databases
**Then** the tree carries both declarations and `database` on every qualified source, printing and YAML round-trip are lossless, the resolved query routes each source to its own database and returns the joined, aggregated and subquery values; and an undeclared, unused or duplicate alias, a password in a target, a nested `databases` block, a qualified source absent from its database's authorized schema, and a cross-database join without `on` each fail with their own diagnostic and no query.

### AC: tugql-pipes (verifies REQ:tugql-pipes)

**Given** a TugQL document whose `pipes` block declares `stats = 'openflange/r-summary@^0.1'` and `lower`, a CTE over `sales::Invoice` closed by `) | lower | stats(digits = 1)`, and a main query that filters and projects that CTE; a second document whose root query ends with `| mask(character = '#', keep = @Keep)`; a caller catalog and a pure-Go runner for those pipes; and the malformed, misplaced, undeclared and scalar-call forms of the conformance vectors
**When** the documents are parsed, printed, formatted, converted to YAML and back, resolved, and executed with `ExecuteTugQL`
**Then** the tree carries the declarations and chains and every form round-trips; the resolved columns are the last stage's declared output with the lineage of all input columns; the input query keeps its own filter and the query on top is evaluated above the pipe; the rows are the pipes' output; every vector that must fail reports its diagnostic code at its line and column; resolution without a catalog and execution without a runner fail closed, the latter before any engine is contacted; a cancelled context stops the run and every iterator is closed; and a document without pipes resolves to the same query as before. Status: pending approval, as REQ:tugql-pipes.

## Rehearse Integration

Most ACs have a concrete, pure-function Go surface (`serialize`, `deserialize`, round-trip composition, error returns, package import graph) and are directly unit-testable with table tests. The schema, examples, and publish ACs (`schema-generated-and-fresh`, `examples-valid`, `site-published`) are CI-enforced checks (regenerate-and-diff, schema validation, publish output). Stub scaffolding under `_tests/` is deferred to the Plan phase so the stub set tracks the final task/test breakdown rather than being authored twice — consistent with the approach used by the serve-brokered query-builder Features that consume TugQL.

## Architecture and Components

- **`tugql` package (new, module root).** Depends on `dal`. Exposes (de)serialization entry points between `dal.StructuredQuery` and TugQL YAML, plus the canonicalization used by `round-trip-canonical`.
- **YAML encoding.** Uses a standard Go YAML library, isolated to the `tugql` package so `dal` stays dependency-free.
- **Subset gate.** A single place that classifies a `StructuredQuery` as in-scope or rejects it (`reject-out-of-scope`), so the lossless guarantee is enforced in one spot.
- **Shape doc.** An in-repo document (e.g. `tugql/README.md` or a doc comment) describing the node→YAML mapping (`documented-shape`).
- **Schema generator.** A tool that emits the JSON Schema (`schema.json` + `schema.yaml`) from the `tugql` Go types; run in CI with a regenerate-and-diff staleness check (`machine-checkable-schema`).
- **Examples.** A directory of example `.tugql.yaml` documents, validated in CI against the schema and against the deserializer (`example-documents`).
- **Publish step.** CI that copies the generated schema, examples, and a styled `index.html` into the `dal-go.github.io` repo under `/tugql/` (`published-site`). Cross-repo: `dalgo` is the source of truth; `dal-go.github.io` is the serving surface.

## Data Flow

`dal.StructuredQuery` → subset gate → TugQL YAML (serialize). TugQL YAML → validate → `dal.StructuredQuery` (deserialize). Round-trip tests compose the two in both directions. Separately, the `tugql` Go types → schema generator → `schema.json` / `schema.yaml`; the schema + example documents + a styled `index.html` are published by CI to `dal-go.github.io/tugql/`, and examples are validated against the schema before publish.

## Not Doing / Out of Scope

- Joins (a non-empty `From.Joins()`), `GroupBy`/aggregates, scalar functions, cursor/`StartFrom`, and `CollectionGroupRef` / parented `CollectionRef` sources — deferred to follow-ons; serialization rejects them (`REQ:reject-out-of-scope`).
- The native-text form (`dal.TextQuery`) and its `QueryArg` parameters — TugQL serializes the *structured* side only; `dal.StructuredQuery` carries literal values inline as `Constant`/`Array` and has no parameter list.
- A bespoke grammar for TugQL YAML, and adopting an existing text language (PRQL/Malloy) — TugQL YAML remains plain YAML over the existing AST. The separately approved TugQL text adapter is additive and does not alter the `Serialize`/`Deserialize` API or the YAML document format; the only YAML-side addition is comment conversion (`REQ:tugql-comments`), which leaves comment-free documents byte-identical.
- Per-driver rendering of the AST to a native SQL dialect or document query — owned by dalgo drivers and the serve-brokered daemon, not this package.
- The saved-`.tugql.yaml` project-file UX — a DataTug consumer concern, not dalgo's.
- A general docs/site framework for the `dal-go.github.io` site — TugQL publishes a `/tugql/` subtree into the existing static site; restyling or re-platforming that site is out of scope.

## Assumption Carryover

From the cross-repo Idea `tugql-datatug-query-language`:

- **dalgo owns a query AST for TugQL to serialize (Must-be-true, confirmed)** — satisfied by the existing `dal.StructuredQuery`; encoded as `REQ:serialize-structuredquery` + `REQ:covered-subset`.
- **A 1:1 lossless AST↔YAML round-trip is achievable with off-the-shelf YAML (Must-be-true)** — encoded as `REQ:round-trip-structural` + `REQ:round-trip-canonical`, validated by their ACs.
- **TugQL YAML is human-readable / hand-editable (Should-be-true)** — supported by `REQ:documented-shape` and canonical formatting; full confirmation needs dogfooding, deferred.
- **One AST renders to multiple native dialects (Should-be-true)** — out of scope here (rendering is not TugQL's job); carried by the dalgo drivers / serve-brokered daemon.

## Open Questions

- The acronym TugQL expands to "DataTug Query Language", but the format now lives in the general-purpose dalgo library. Keep the established TugQL name (used across the serve-brokered specs) or adopt a neutral gloss in dalgo? Kept as-is for cross-repo consistency this cycle.
- The publish target is the `dal-go.github.io` repo (cross-repo). Does the `/tugql/` site warrant its own small Feature in `dal-go.github.io`, or is owning the publish from `dalgo` CI sufficient? Treated as a `dalgo`-owned publish this cycle.
- Mechanism for the cross-repo publish (CI push with a deploy token vs. a `dal-go.github.io` workflow that pulls generated artifacts from a `dalgo` release) — a Plan/CI detail.
- Should the cross-repo source link to the datatug Idea be formalized in `**Source Ideas:**` once tooling resolves cross-repo idea references, instead of being stated in prose?
- Exact structural-equality mechanism for `round-trip-structural` (a `dal`-provided equality helper vs. a `tugql`-local comparator) — a Plan/implementation detail.
- How far the relational subset later extends (`GroupBy`, joins, functions) before nested/document shapes — tracked for the next TugQL cycle.

## Sidekick Seeds Generated

- [dalgo-needs-first-class-join-support-in-its-query-model](../../ideas/seeds/dalgo-needs-first-class-join-support-in-its-query-model.md) — captured 2026-06-05 by user

---
*This document follows the https://specscore.org/feature-specification*
