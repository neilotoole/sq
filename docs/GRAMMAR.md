# SLQ Grammar

The query language used by [`sq`](https://sq.io) is formally known as **SLQ**.
The [`grammar/`](../grammar/) directory contains the formal grammar
(`SLQ.g4`, written in [ANTLR4](https://www.antlr.org/) syntax) and the tooling
that turns it into a Go parser. This document is the high-level companion to
[`SLQ.g4`](../grammar/SLQ.g4): read this first, then dive into the grammar file
for the rule-by-rule detail.

The grammar is **not yet stable**: it may change in any new `sq` release.

## SLQ at a glance

SLQ is a pipeline language. A query is a chain of _segments_ separated by `|`,
each transforming the previous one, the same mental model as Unix pipelines
or `jq`. The renderer maps each segment to (part of) a SQL clause.

```text
@sakila | .actor | .first_name, .last_name | .[0:10]
└──────┘   └────┘   └─────────────────────┘   └────┘
 source     table     projection              row range

≈   SELECT "first_name", "last_name"
    FROM   "actor"
    LIMIT  10 OFFSET 0
```

Three things to internalize before reading the grammar:

1. **Segments are pipes.** `|` separates segments; `,` separates elements
   _inside_ a segment.
2. **Selectors are dotted.** `.actor`, `.first_name`, `.actor.first_name`:
   the leading dot is part of the token.
3. **Handles are sources.** `@sakila` (or `@work/acme/sakila`) names a
   registered data source. `@sakila.actor` is shorthand for
   `@sakila | .actor`.

## How SLQ becomes SQL

The path from query text to executed SQL spans three packages. The generated
parser lives in `libsq/ast/internal/slq`, the AST lives in `libsq/ast`, and
the dialect-specific renderer lives in `libsq/ast/render`.

```mermaid
flowchart LR
    Q["SLQ query text<br/>(e.g. @sakila | .actor)"]
    L["ANTLR Lexer<br/>(slq_lexer.go)"]
    P["ANTLR Parser<br/>(slq_parser.go)"]
    C["Post-parse checks<br/>(parsecheck.go)"]
    V["parseTreeVisitor<br/>(libsq/ast)"]
    N["Narrowing passes<br/>(narrowTblSel,<br/>narrowColSel, ...)"]
    A["*ast.AST"]
    R["SQL Renderer<br/>(libsq/ast/render)"]
    S["Dialect SQL<br/>(Postgres, SQLite, ...)"]

    Q --> L --> P --> C --> V --> N --> A --> R --> S
```

| Stage  | Input       | Output        | Where it lives                      |
| ------ | ----------- | ------------- | ----------------------------------- |
| Lex    | text        | token stream  | `slq.SLQLexer` (generated)          |
| Parse  | tokens      | parse tree    | `slq.SLQParser` (generated)         |
| Check  | parse tree  | syntax errors | `parsecheck.go` (`libsq/ast`)       |
| Build  | parse tree  | initial AST   | `parseTreeVisitor` (`libsq/ast`)    |
| Narrow | initial AST | typed AST     | `narrow*` passes (see `process.go`) |
| Verify | typed AST   | typed AST     | `verify`                            |
| Render | typed AST   | SQL string    | `libsq/ast/render` (per-dialect)    |

The grammar is the _contract_ between lex/parse and everything downstream.
Changing it is a downstream-ripple operation: the parser must be regenerated
**and** the AST builder usually needs adjusting to match.

### Public entry points

- [`libsq/ast.Parse(log, input)`](../libsq/ast/ast.go): turn SLQ text
  into an `*ast.AST`. This is what consumers of the language should call.
- [`libsq.ExecSLQ`](../libsq/libsq.go): the top-level "run a query"
  entry. It calls `ast.Parse` internally.

## Query structure

The parser's view of a query is a small tree:

```mermaid
flowchart TD
    statement --> query1[query]
    statement --> query2[query ...]
    statement --> EOF
    query1 --> seg1[segment]
    query1 --> seg2[segment]
    query1 --> segN[...]
    seg1 --> elem1[element]
    seg1 --> elem2[element ...]
    elem1 --> kind{{kind?}}
    kind --> handle
    kind --> handleTable
    kind --> selectorElement
    kind --> join
    kind --> where
    kind --> groupBy
    kind --> having
    kind --> orderBy
    kind --> rowRange
    kind --> uniqueFunc
    kind --> countFunc
    kind --> funcElement
    kind --> exprElement
```

Concretely: a `statement` is one or more `query`s separated by `;`, with
optional trailing semicolons, and then the end of input. sq currently runs
only one query, so `libsq/ast` rejects a second one with "multiple statements
are not supported". A `query`
is one or more `segment`s separated by `|`. A `segment` is one or more
`element`s separated by `,`. An `element` is one of the thirteen kinds in
the diagram above. The thirteen-way fan-out is where the grammar's
expressive power lives.

### Where each element legally appears

Most elements can appear in any segment, but a few have positional rules
that the AST builder enforces:

```mermaid
stateDiagram-v2
    direction LR
    [*] --> Source: handle / handleTable
    Source --> Table: selectorElement (table)
    Table --> Table: join
    Table --> Filtered: where
    Filtered --> Grouped: group_by
    Grouped --> HavingFiltered: having
    Filtered --> Projected: projection
    Table --> Projected: projection
    HavingFiltered --> Projected: projection
    Projected --> Ordered: order_by
    Ordered --> Ranged: rowRange
    Projected --> Ranged: rowRange
    Ranged --> [*]
    Projected --> [*]
```

These rules are enforced after parsing, so a grammatically valid query can still fail there.
Grep `libsq/ast` for `verify*` and `narrow*` when a query parses but fails downstream:

- **`having()` must be directly after `group_by()`**: checked when the AST is built
  (`verifySegments` in `libsq/ast/segment.go`), not by the grammar. The query model
  (`libsq/query_model.go`) also checks that there is a `group_by()`.
- **At most one `rowRange`** per query (`verifyRowRange`).
- A selector in the first segment or just after a bare handle names a table
  (`narrowTblSel`). Use one name for the table and put columns in a later segment:
  `@q | .a | .a.v`, not `@q | .a.v`. Each additional table in a table segment
  must be the target of a subsequent join, as in `.a, .b | join(.b, .v)`. The join check needs
  to know the sources, so it's in `libsq` (`checkListedTables`), not `libsq/ast`.
- **A comma separates only tables or columns** (`verifySegments`). Any other element, such as
  `where(...)`, `order_by(...)` or a row range, must be its segment's only one: `.a | unique`, not
  `.a, unique`.
- **A source or table is named only at the start, or in a join** (`verifySegments`): `.a | @other.b`
  is an error. If tables follow a bare handle, one of them, or a join's table, must be from
  that source, so `@q | @other.b` is an error too. That check is in `libsq` (`checkStartSource`),
  because two handles can name the same source, as in `@active | @q.a`.

## Element catalog

Quick reference for every element kind. See [`SLQ.g4`](../grammar/SLQ.g4) for the
exact grammar and the sample queries in `testdata/` for live examples.

**`handle`**: `@sakila`. Names a registered data source. Aliasing is not
allowed at the handle level.

**`handleTable`**: `@sakila.actor`. Source + table in one element.
Shorthand for `@sakila | .actor`.

**`selectorElement`**: `.first_name:given_name`. A dotted selector with
optional alias. Role (table vs. column vs. table-column) is decided by
position via the narrowing passes.

**`join`**: `join(.film, .actor.id == .film.id)`. Maps to `JOIN ... ON
...`. If the condition is only a column, such as `.film_id` or `.film.film_id`, the column is
compared in two tables: `expandJoinCol` rewrites the form with a table name. Seven join types, each with a short alias (`left_join` / `ljoin`),
including `cross_join`; `NATURAL JOIN` is excluded by design.

**`where`**: `where(.id > 10)`. Maps to `WHERE`. Also spelled
`select(...)` (the `jq` form); the two are equivalent at the parser
level. Don't confuse `select(...)` with a SQL `SELECT` list: the projection in SLQ is just a
comma-separated selector list.

**`groupBy`**: `group_by(.customer_id)`. Maps to `GROUP BY`. Aliases:
`group_by`, `gb`.

**`having`**: `having(sum(.amount) > 100)`. Maps to `HAVING`. Must follow
a `group_by` (enforced when the AST is built, not at parse).

**`orderBy`**: `order_by(.last_name-)`. Maps to `ORDER BY ... ASC/DESC`;
`+` / `-` suffix per term selects direction. Aliases: `order_by`,
`sort_by`, `ob`.

**`rowRange`**: `.[10:15]`. Maps to `LIMIT` / `OFFSET`. `jq`-style slice
syntax; see [Row ranges](#row-ranges).

**`uniqueFunc`**: `unique`. Maps to `DISTINCT`. Bare keyword; empty parens
(`unique()`) are also accepted. Alias: `uniq`.

**`countFunc`**: `count`, `count()`, `count(*)`, `count(.id):n`, and
`count_unique(.id)`. Maps to `COUNT(...)`, or `COUNT(DISTINCT ...)` for
`count_unique`, which takes exactly one selector. Special-cased because of the
bare form (no parens). The forms with parentheses can also be used in an
expression, as in `having(count(.id) > 3)`; the bare form can't. `*` is accepted only here and in proprietary `_fn(*)`
calls; `libsq/ast` rejects it for other functions.

**`funcElement`**: `sum(.amount):total`. Generic `<fn>(...) AS <alias>`.
For portable functions listed in `funcName` and proprietary `_fn` calls.

**`exprElement`**: `(1+2):total`. Arbitrary expression as a result
column with an optional alias.

### Selector resolution

A `selector` in the grammar is just `.name` or `.name1.name2`. Whether it
refers to a table, a column, or a `table.column` pair is decided after
parsing by the _narrowing_ passes:

```mermaid
flowchart TD
    A[SelectorNode] --> Q{Position in query?}
    Q -->|first segment| T[TblSelectorNode]
    Q -->|after handle| T
    Q -->|after final table segment<br/>and has two name parts| TC[TblColSelectorNode]
    Q -->|otherwise, inside func/expr<br/>and has two name parts| TC
    Q -->|otherwise, single part| C[ColSelectorNode]
```

This two-step approach (keep the grammar deliberately ambiguous, then
disambiguate using context) keeps the grammar small. The trade-off is
that some "obvious" errors are caught at AST-build time, not parse time.

### Row ranges

`jq`-style slice forms map to SQL `LIMIT`/`OFFSET` as follows:

| SLQ                  | Meaning        | SQL                 |
| -------------------- | -------------- | ------------------- |
| `.[]`                | all rows       | _(no LIMIT/OFFSET)_ |
| `.[10]`              | row index 10   | `LIMIT 1 OFFSET 10` |
| `.[10:15]`           | rows 10 to 14  | `LIMIT 5 OFFSET 10` |
| `.[0:15]` / `.[:15]` | first 15 rows  | `LIMIT 15 OFFSET 0` |
| `.[10:]`             | from row 10 on | `OFFSET 10`[^1]     |
| `.[5:2]`             | no rows        | `LIMIT 0 OFFSET 5`  |

[^1]: Rendered with `LIMIT 9223372036854775807` before the `OFFSET`, because MySQL requires a
    `LIMIT` with an `OFFSET`. Databricks rejects a `LIMIT` that large, so it gets only the `OFFSET`.

The grammar admits all of these forms in a single rule; the conversion to
`{offset, limit}` happens in [`RowRangeNode`](../libsq/ast/range.go).

Any number in a range can be a variable, as in `.[0:$n]`. The query plan depends on the offset and
limit, so [`parseQuery`](../libsq/parse.go) sets them from the variables' values (see
`RowRangeNode.Resolve`) before planning. The planner and the renderers see only numbers.

## Lexical layer

A few tokens deserve special attention because they cross-cut the grammar.

```mermaid
flowchart LR
    subgraph Identifiers
        ID["ID<br/>actor, first_name, _x"]
        IDNUM["IDNUM<br/>007bond, 123abc"]
        DIGITS["DIGITS<br/>007, 00123"]
    end
    subgraph Selectors_and_handles[Selectors & handles]
        NAME[".name<br/>.actor, .#quot;my col#quot;"]
        HANDLE["@source<br/>@work/acme/sakila"]
        ARG["$var<br/>argument reference"]
    end
    subgraph Literals
        NN["NN<br/>natural ints"]
        NUMBER["NUMBER<br/>unsigned / float / exp"]
        STRING["STRING<br/>\"...\""]
        BOOL["BOOL: true / false"]
        NULL["NULL: null"]
    end
    NAME --> ID
    NAME --> IDNUM
    NAME --> DIGITS
    NAME --> STRING
    NAME --> ARG
    HANDLE --> ID
```

### Identifier rules and the issue-470 trio

For numeric-prefixed schema/catalog names (issue
[#470](https://github.com/neilotoole/sq/issues/470)), the lexer distinguishes three identifier-like
token families:

- **`ID`**: `[a-zA-Z_][a-zA-Z0-9_]*`. The classic identifier; cannot start
  with a digit.
- **`IDNUM`**: `[0-9]+[a-zA-Z_][a-zA-Z0-9_]*`. Digits followed by at least
  one letter or underscore. Matches `007bond`.
- **`DIGITS`**: `[0-9]+`. Pure digit runs, including leading zeros.
  Matches `007`.

These all feed into `NAME`. The interaction with `NN` (natural number,
no leading zeros) is subtle:

- For `42`, the lexer must choose `NN` over `DIGITS` so that numeric
  literals don't become identifiers. **Definition order** breaks the tie:
  `NN` is defined before `DIGITS`.
- For `007bond`, ANTLR's **maximal munch** rule prefers `IDNUM` (the
  longest match) over `DIGITS` followed by stray `bond`.

If you reorder these lexer rules, expect numeric-literal regressions.

### Keywords as aliases

`alias` allows `:` + identifier/string. But what if the alias _text_ is a
SLQ keyword? For example:

```text
.actor | count:count
.data | sum(.a):sum
```

The bare `count` after the colon is lexed as the `count` keyword, not as an
`ID`. So the `alias` rule also accepts a `keyword`, a parser rule that lists
every reserved word: the funcName literals, `count` and `count_unique`,
`unique` and `uniq`, and the `JOIN_TYPE`, `WHERE`, `GROUP_BY`, `HAVING`,
`ORDER_BY`, `BOOL` and `NULL` tokens. The AST builder takes the keyword's text
as the alias name (see [`alias.go`](../libsq/ast/alias.go)), so `.a:select`
names the column `select`, not `where`.

A new keyword must be added to `keyword`, or it can't be used bare as an alias
(quoting still works: `.a:"sum"`). `TestAlias_EveryKeyword` in
[`alias_test.go`](../libsq/ast/alias_test.go) reads every quoted word in
`SLQ.g4` that doesn't lex as an `ID`, and parses it as an alias in every alias
position, so it fails for a keyword that's missing from the rule.

### Comments and whitespace

- Whitespace (`\t`, `\r`, `\n`, space) is skipped.
- `#` starts a comment that runs to the end of the line (`\n`; a lone `\r`
  doesn't end it) or of the input, but only at the start of a line or
  after whitespace: `.v # note` is a comment, `.v#2024` is a syntax error.
  The lexer sends comments to the hidden channel, and `libsq/ast` checks
  the character before each one (`checkComments` in `parsecheck.go`).
  `ParseCatalogSchema`, which parses `--src.schema` values as SLQ, rejects
  any comment, and also a `;`, an alias or a second element after a `,`
  (`checkCatalogSchema`).
- Whitespace is not allowed between the parts of a compound selector
  (`.actor.first_name`), between a handle and its table (`@sakila.actor`),
  between an `order_by` term and its direction suffix
  (`order_by(.actor_id-)`), or around an alias's colon
  (`.first_name:given`). The lexer can't enforce this, since it skips
  whitespace, so `libsq/ast` checks the token positions after parsing
  (`parsecheck.go`). `.actor .first_name` is an error, not
  `.actor.first_name`.

### Characters the lexer rejects

Bare names are ASCII-only, so `.日本` is a syntax error, reported as one issue,
`unexpected '日本'`. The lexer's error listener (`lexerError` in `parser.go`) names a
character that can't begin any token, and merges a run of adjacent such characters (and a
combining mark with the character it's drawn on) into one issue. When the failed-on character can
begin a token, as the `<` of `.<=` can, the issue names the start of the failed token instead
(`unexpected '.'`), and the lexer resumes at the failed-on character, so that `<=` still lexes
as written (`resumeAtFailedOnChar`);
`Tokenize` does the same, so colorized error output matches what the parser saw. The parser
can then report an error that's only a consequence of the dropped text, which
`independentParserIssues` filters out.

`canBeginToken` answers from a table of the ASCII characters, and assumes that no token can
begin with any other. `TestCanBeginToken_FirstCharSet` fails if a lexer rule lets one.

## Operator precedence

`expr` is a left-recursive rule. ANTLR resolves precedence by alternative
order; earlier alternatives bind tighter. The full ladder, tight → loose:

```text
(expr)                     -- parens (tightest)
selector / literal / arg / func(...) / count(...)
unary  -x  +x  ~x  !x      -- ~ is bitwise not, ! is logical not (see below)
*  /  %
+  -
<<  >>  &                   -- bitwise
<  <=  >  >=
==  !=
&&                          -- logical AND
||                          -- logical OR (see note below)
```

`func` is the last alternative in `SLQ.g4`, but like `selector` it's an
operand, not an operator, so its position doesn't affect precedence.

**Watch out:** in SLQ, `||` means logical OR, **not** SQL string
concatenation. It binds loosest of the binary operators, as OR does in SQL,
so `.a == 1 || .b == 2 && .c == 3` parses as
`(.a == 1) || ((.b == 2) && (.c == 3))`.

Keep `&&` and `||` the loosest of the binary operators, in that order, so that the AST groups
them as SQL does. `TestParse_LogicalOperatorPrecedence` fails if they move. The renderer reads
the AST's grouping: `== null` renders as `IS NULL` only when an operand of `==` is the `null`
literal. When `||` bound tighter than `==`, `.a == null || .b == 1` had `null || .b` as the
right operand of `==`, so it rendered as `"a" = NULL OR "b" = 1`, where `"a" = NULL` is never
true.

The renderer otherwise emits an expression flat, keeping the parentheses the user wrote, so the
target database's precedence decides how the SQL groups: `"a" = 1 OR "b" = 2 AND "c" = 3`.
It adds parentheses of its own only where databases disagree on the grouping, plus a few cases
where a database rejects the flat form or where the flat form is a common trap. MySQL binds `<<`
tighter than `&`. SQL Server puts `<<`, `>>` and `&` at the level of `+` and `-`, and binds a
sign looser than `*`, `/` and `%`. Every engine but SQLite and rqlite grouped a flat comparison
chain such as `"a" = 1 < 2` differently or rejected it
([#1659](https://github.com/neilotoole/sq/issues/1659)). So the renderer parenthesizes:

- A comparison that is an operand of a comparison: `.a == 1 < 2` renders as
  `"a" = (1 < 2)`.
- An arithmetic or bitwise expression that is an operand of a bitwise operator:
  `.a & 6 << 1` renders as `("a" & 6) << 1`, and `.a & 1 + 2` as
  `"a" & (1+2)`.
- A bitwise expression that is an operand of a comparison: `.a & 4 == 4`
  renders as `("a" & 4) = 4`. The databases that have the bitwise operators
  agree on this one, but C binds `==` tighter than `&`, so it's a common trap
  and gets parentheses too.
- An operand of `*`, `/` or `%` that starts with a sign: `.a % -100 * 10`
  renders as `"a" % (-100)*10`, and `-.a * 2` as `(-"a")*2`. SQL Server reads
  the flat `"a" % -100*10` as `"a" % -(100*10)`, a different value, and
  `-"a"*2` as `-("a"*2)`, which can overflow where `(-"a")*2` doesn't.

- A `~x` or `!x` that is an operand of any operator other than `&&` and `||`:
  `~.a + 1` renders as `(~"a")+1`, and `!.a == .b` as `(NOT ("a")) = "b"`.
  SLQ binds both operators tightest, but Postgres and DuckDB bind `~` looser
  than `+`, and SQL binds `NOT` looser than `=`.

Operands the user parenthesized get no more. When a new operator or pairing could group
differently in some database, add parentheses. ClickHouse and Oracle have no bitwise operators at
all ([#1683](https://github.com/neilotoole/sq/issues/1683)). The `null` handling (dropping
parentheses around `null`, swapping `null == .a` to `"a" IS NULL`) is in
[`libsq/ast/render`](../libsq/ast/render).

## Working with the grammar

### Regenerating the parser

`make gen` runs `go generate ./...`, which runs ANTLR through
[`tools/antlr4.sh`](../tools/antlr4.sh) and writes Go sources to `libsq/ast/internal/slq/`, and
then reorders the generated structs' fields with betteralign. Use `make gen` rather than
`go generate` or `grammar/generate.sh` alone: the committed structs are betteraligned, so skipping
that step leaves a spurious diff.

```shell
make gen
```

You need Java, because ANTLR is Java-based, but no separate ANTLR install. On the first run,
`tools/antlr4.sh` downloads the pinned ANTLR 4.13.0 JAR from Maven Central with `curl` and caches
it under `cache/antlr/`. Every run verifies the cached JAR's SHA-256 with `sha256sum` or `shasum`
and downloads it again if it doesn't match.

The generated files **must not be hand-edited**: they are wholly derived from `SLQ.g4` and are
overwritten on the next regeneration.

### Recommended local tooling

For grammar authoring you'll want:

- The [antlr4 tools](https://github.com/antlr/antlr4-tools) for testing
  grammars from the command line:

  ```shell
  pip install antlr4-tools
  ```

- The
  [VS Code ANTLR4 extension](https://github.com/mike-lischke/vscode-antlr4)
  for in-editor diagnostics, railroad diagrams, and parse-tree previews.

### Sample inputs

`testdata/` contains valid SLQ snippets, one query per non-empty line. `all-valid.slq` is a
broad smoke test; the `*.test.slq` files exercise specific element kinds (`join-*`, `range-*`,
`column-alias`, `select-*`) and the string-matching functions (`contains-*`, `like-*` and
others). `TestParse_GrammarTestdata` in `libsq/ast` fails if any of them
doesn't parse. When evolving the grammar, extend these alongside your changes.

### Editing checklist

Before sending a grammar change:

1. Update [`SLQ.g4`](../grammar/SLQ.g4): keep comments adjacent to the rules they
   describe.
2. Regenerate: `make gen`.
3. Build: `go build ./libsq/ast/internal/slq` (the `generate.sh` script
   does this automatically as a sanity check).
4. Update [`libsq/ast`](../libsq/ast) visitors / narrowing passes if you
   touched any rule that produces a new shape of parse tree.
5. Add or extend sample inputs under [`grammar/testdata/`](../grammar/testdata), one
   query per line. `TestParse_GrammarTestdata` fails if any doesn't parse.
6. Regenerate the parse corpus and review the diff:
   `go test ./libsq/ast/ -run TestParse_Corpus -update`.
   [`libsq/ast/testdata/slq_corpus.json`](../libsq/ast/testdata/slq_corpus.json)
   records whether each SLQ query found in the repo's Go tests, the markdown under
   `site/content` and `plugins`, `README.md` and `grammar/testdata` parses, and if
   not, the error, so the diff shows the queries whose result the change alters.
   The search is heuristic and misses some queries, such as those built at
   runtime: see `extractCorpus`. `TestParse_Corpus` fails when a result differs
   from the file.
7. Run `make test` (or `make test-short` to skip Docker-backed tests).

## Common pitfalls

Things that have bitten contributors, beyond those covered above:

- **Element-order ambiguity.** `handleTable` must come before `handle`
  in the `element` alternative list, or `@sakila.actor` would be parsed
  as `@sakila` followed by mystery input.
- **The `EOF` anchor.** `libsq/ast` parses from the `statement` rule, which ends in `EOF`. Parse
  from any other rule and ANTLR stops at the longest valid prefix, silently dropping the rest of the
  input ([#1497](https://github.com/neilotoole/sq/issues/1497)).
- **`IDNUM` vs `NUMBER` order.** `3e4` matches both at the same length, so
  `IDNUM` must be defined after `NUMBER`, or `3e4` isn't a number.
- **Rendering adjacent minus signs.** The renderer joins an expression's parts without whitespace,
  so `.v - -1` would render `"v"--1`, and `--` starts a SQL comment. `libsq/ast/render` separates
  them ([#1530](https://github.com/neilotoole/sq/issues/1530)).
- **Unary operators.** `-x`, `+x`, `~x` and `!x` work on any expression.
  `!x` renders as `NOT (x)`, since only some databases have `!` (MySQL does,
  as a synonym for `NOT`; Postgres doesn't). SQL Server, and Oracle before
  23ai, apply `NOT` only to a predicate, so `!.bit_col` renders as
  `("bit_col") = 0` on both (`Renderer.LogicalNot`). Similarly, SQL Server
  accepts only a predicate as a condition, so `.bit_col && .a > 1` renders as
  `"bit_col" <> 0 AND "a" > 1` there (`Renderer.ValueCondition`). ClickHouse and Oracle have
  no `~` operator, so `~x` renders as `bitNot(x)` and `-(x)-1` there
  (`Renderer.BitwiseNot`). MySQL's `~` returns an unsigned integer, so `~x`
  renders as `CAST(~(x) AS SIGNED)`, to match the other databases. The
  renderer parenthesizes a unary operand that starts with a sign (`- -x`
  renders `-(-x)`), because Oracle rejects consecutive signs, and `~-x` and
  `-~x` render as `~(-x)` and `-(~x)`, because Postgres reads `~-` and `-~`
  as single operators.
- **Number tokens are unsigned.** `NUMBER` must not absorb a leading `-`,
  or `rownum()-1` lexes as `rownum()` followed by the literal `-1`. A
  negative literal is parsed as unary minus, and `libsq/ast` folds it back
  into a literal.
- **An arg reference means the same as a literal.** The renderer treats `$x` as the literal that's
  equivalent to its value: a string for `--arg`, or a number, a boolean, `null` or a string for
  `--argjson`. So `.a == $x` renders as `IS NULL` if `$x` is null.
- **Arg references aren't aliases.** `:$x` is grammatically accepted (the
  `alias` rule's `ARG` branch) but rejected at AST-build time; an argument
  reference is a value placeholder, not a name. Use a plain or quoted alias
  instead.

## Further reading

- [`SLQ.g4`](../grammar/SLQ.g4): the grammar itself, extensively commented.
- [`libsq/ast`](../libsq/ast): AST types, the parse-tree visitor, and
  narrowing/verification passes.
- [`libsq/ast/render`](../libsq/ast/render): dialect-specific SQL
  rendering.
- [sq.io](https://sq.io): end-user docs (query syntax, command
  reference).
- [ANTLR4 reference](https://github.com/antlr/antlr4/blob/master/doc/index.md):
  definitive guide to the grammar metalanguage used in `SLQ.g4`.
- [`jq` manual](https://jqlang.github.io/jq/manual/): SLQ's primary
  syntactic inspiration.
