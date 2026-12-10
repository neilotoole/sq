# SLQ Grammar

The query language used by [`sq`](https://sq.io) is formally known as **SLQ**.
The [`grammar/`](../grammar/) directory contains the formal grammar
(`SLQ.g4`, written in [ANTLR4](https://www.antlr.org/) syntax) and the tooling
that turns it into a Go parser. This document is the high-level companion to
[`SLQ.g4`](../grammar/SLQ.g4): read this first, then dive into the grammar file
for the rule-by-rule detail.

The grammar is **not yet stable**: it may change in any new `sq` release.

## Contents

- [SLQ at a glance](#slq-at-a-glance)
- [How SLQ becomes SQL](#how-slq-becomes-sql)
- [Query structure](#query-structure)
- [Element catalog](#element-catalog)
- [Lexical layer](#lexical-layer)
- [Operator precedence](#operator-precedence)
- [Working with the grammar](#working-with-the-grammar)
- [Common pitfalls](#common-pitfalls)
- [Further reading](#further-reading)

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

The generated Go sources land in `libsq/ast/internal/slq/` and **must not be
hand-edited**: they will be overwritten the next time the grammar is
regenerated.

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

A few enforced rules:

- **`having` requires `group_by`**: checked by AST verification, not the
  grammar.
- **At most one `rowRange`** per query (`verifyRowRange`).
- The first segment's selector is interpreted as a table selector, not a
  column selector (`narrowTblSel`).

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
...`. Thirteen kinds including `cross_join`; `NATURAL JOIN` is excluded
by design.

**`where`**: `where(.id > 10)`. Maps to `WHERE`. Also spelled
`select(...)` (the `jq` form); the two are equivalent at the parser
level.

**`groupBy`**: `group_by(.customer_id)`. Maps to `GROUP BY`. Aliases:
`group_by`, `gb`.

**`having`**: `having(sum(.amount) > 100)`. Maps to `HAVING`. Must follow
a `group_by` (enforced at AST verification, not parse).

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
bare form (no parens). `*` is accepted only here and in proprietary `_fn(*)`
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

| SLQ                  | Meaning             | SQL                 |
| -------------------- | ------------------- | ------------------- |
| `.[]`                | all rows            | _(no LIMIT/OFFSET)_ |
| `.[10]`              | row index 10        | `LIMIT 1 OFFSET 10` |
| `.[10:15]`           | rows 10-15          | `LIMIT 5 OFFSET 10` |
| `.[0:15]` / `.[:15]` | first 15 rows       | `LIMIT 15 OFFSET 0` |
| `.[10:]`             | from row 10 onwards | `OFFSET 10`         |

The grammar admits all five forms in a single rule; the conversion to
`{offset, limit}` happens in [`VisitRowRange`](../libsq/ast/range.go).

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
        NAME[".name<br/>.actor, .'my col'"]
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

For numeric-prefixed schema/catalog names (issue #470), the lexer
distinguishes three identifier-like token families:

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

### The `ALIAS_RESERVED` hack

`alias` allows `:` + identifier/string. But what if the alias _text_ is a
SLQ keyword? For example:

```text
.actor | count:count
```

The bare `count` after the colon would be lexed as the `count` keyword,
not as an alias name, and parsing fails. `ALIAS_RESERVED` is the
workaround: for each problematic keyword, the literal `:keyword` is
pre-baked as a single token. The AST builder then strips the leading
colon (see [`alias.go`](../libsq/ast/alias.go)). The list is small
(`:count`, `:avg`, `:min`, `:max`, `:group_by`, `:order_by`, `:unique`,
`:count_unique`) and needs to be kept in sync as new keywords are added.

This is acknowledged as a wart and could likely be refactored away with
a redesigned `alias` rule.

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
`unexpected '日本'`. The lexer's error listener (`lexerError` in `parser.go`)
names the character the lexer failed on when no token can begin with it
(`canBeginToken`), and merges a run of such characters into one issue. A
combining mark is reported with the character it's drawn on, as one
user-perceived character (`graphemeStart`). When
the failed-on character can begin a token, as the `<` of `.<=`, the issue names
the start of the failed token, and the lexer resumes at the failed-on
character, so that `<=` still lexes as written (`resumeAtFailedOnChar`).
`Tokenize` does the same, so that colorized error output matches what the
parser saw. The lexer drops rejected text, so the parser can then report an
error that's only a consequence of the gap. `independentParserIssues` drops
such an error, after parsing again with a placeholder name in place of the
rejected text.

## Operator precedence

`expr` is a left-recursive rule. ANTLR resolves precedence by alternative
order; earlier alternatives bind tighter. The full ladder, tight → loose:

```text
(expr)                     -- parens (tightest)
selector / literal / arg / func(...)
unary  -x  +x  ~x  !x      -- only -x and +x are supported (see below)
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

The renderer emits an expression flat. It keeps the parentheses the user
wrote around expressions (except around a lone `null`), and adds none of its
own except in a few special cases, such as `- -1`, which renders as `-(-1)`,
and operands whose grouping databases disagree on (see below). So the target
database's precedence decides how the SQL groups:
`"a" = 1 OR "b" = 2 AND "c" = 3`. The AST's grouping still matters where the
renderer reads it. `== null` renders as `IS NULL` only when one of the
operator's operands in the AST is the `null` literal, bare or inside any number
of parentheses. The renderer drops those parentheses wherever they appear, so
that `== (null)` renders as `IS NULL`: most databases reject `IS (NULL)`. With
`null` on the left, it swaps the operands, so `null == .a` renders as
`"a" IS NULL`: most databases accept `IS NULL` only after its operand. A
function of null, such as `_abs(null)`, doesn't count. When `||` bound tighter
than `==`, `.a == null || .b == 1` had `null || .b` as the right operand, and
rendered as `"a" = NULL OR "b" = 1`, where `"a" = NULL` is never true.

Keep `&&` and `||` the loosest of the binary operators, in that order, so that
the AST groups them as SQL does. `TestParse_LogicalOperatorPrecedence` fails
if they move.

Databases disagree on how some other operators group. MySQL binds `<<` tighter
than `&`. SQL Server puts `<<`, `>>` and `&` at the level of `+` and `-`, and
binds a sign looser than `*`, `/` and `%`. Every engine but SQLite
and rqlite grouped a flat comparison chain such as `"a" = 1 < 2` differently or
rejected it ([#1659](https://github.com/neilotoole/sq/issues/1659)). So where
the grouping is in question, the renderer parenthesizes the operand:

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

Operands the user parenthesized keep their parentheses and get no more. When a
new operator or pairing could group differently in some database, add
parentheses. ClickHouse and Oracle have no bitwise operators at all
([#1683](https://github.com/neilotoole/sq/issues/1683)).

## Working with the grammar

### Regenerating the parser

Regeneration runs the bundled `antlr4` JAR (under `tools/`) and writes Go
sources to `libsq/ast/internal/slq/`:

```shell
# either:
go generate ./...

# or, directly:
cd grammar && ./generate.sh
```

You need Java to be available, because `antlr4` is Java-based. The exact
JAR is committed in `tools/antlr-4.13.0-complete.jar`, so no separate
ANTLR install is required.

The generated files MUST NOT be hand-edited; they are wholly derived
from `SLQ.g4` and will be overwritten on the next regeneration.

### Recommended local tooling

For grammar authoring you'll want:

- The [antlr4 tools](https://github.com/antlr/antlr4-tools) for testing
  grammars from the command line:

  ```shell
  pip install antlr4-tools
  ```

- Optionally, [antlr4ts](https://github.com/tunnelvisionlabs/antlr4ts):

  ```shell
  npm install antlr4ts
  ```

- The
  [VS Code ANTLR4 extension](https://github.com/mike-lischke/vscode-antlr4)
  for in-editor diagnostics, railroad diagrams, and parse-tree previews.

### Sample inputs

`testdata/` contains valid SLQ snippets, one query per non-empty line. `all-valid.slq` is a
broad smoke test; the `*.test.slq` files exercise specific element kinds (`join-*`, `range-*`,
`column-alias`, `select-*`). `TestParse_GrammarTestdata` in `libsq/ast` fails if any of them
doesn't parse. When evolving the grammar, extend these alongside your changes.

### Editing checklist

Before sending a grammar change:

1. Update [`SLQ.g4`](../grammar/SLQ.g4): keep comments adjacent to the rules they
   describe.
2. Regenerate: `go generate ./...`.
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
   `site/content` and `skills`, `README.md` and `grammar/testdata` parses, and if
   not, the error, so the diff shows the queries whose result the change alters.
   The search is heuristic and misses some queries, such as those built at
   runtime: see `extractCorpus`. `TestParse_Corpus` fails when a result differs
   from the file.
7. Run `make test` (or `make test-short` to skip Docker-backed tests).

## Common pitfalls

A non-exhaustive list of things that have bitten contributors:

- **Element-order ambiguity.** `handleTable` must come before `handle`
  in the `element` alternative list, or `@sakila.actor` would be parsed
  as `@sakila` followed by mystery input.
- **The `EOF` anchor.** `libsq/ast` parses from the `statement` rule,
  which ends in `EOF`. Parse from any other rule and ANTLR stops at the
  longest valid prefix, silently dropping the rest of the input (#1497).
- **Whitespace inside a selector.** `WS` is skipped, so the grammar reads
  `.actor .first_name` as `.actor.first_name`, `@sakila .actor` as
  `@sakila.actor`, `order_by(.v -)` as `order_by(.v-)`, and `.v : x` as
  `.v:x`. `libsq/ast` checks the parse tree for this, and for a second
  statement, in `parsecheck.go`.
- **`IDNUM` vs `NUMBER` order.** `3e4` matches both at the same length, so
  `IDNUM` must be defined after `NUMBER`, or `3e4` isn't a number.
- **Rendering adjacent minus signs.** The renderer joins an expression's
  parts without whitespace, so `.v - -1` would render `"v"--1`, and `--`
  starts a SQL comment. `libsq/ast/render` separates them (#1530).
- **Tokens begin with ASCII.** `canBeginToken` answers from a table of the
  ASCII characters, and assumes that no token can begin with any other.
  `TestCanBeginToken_FirstCharSet` fails if a lexer rule lets one.
- **Unary operators.** `-x` and `+x` work on any expression. `~x` and `!x`
  parse, but `libsq/ast` rejects them ("unsupported operator"), since
  ClickHouse and Oracle have no `~` operator, and only some databases have
  `!` (MySQL does, as a synonym for `NOT`; Postgres doesn't). The renderer
  parenthesizes a unary operand that starts with a sign (`- -x` renders
  `-(-x)`), because Oracle rejects consecutive signs.
- **Number tokens are unsigned.** `NUMBER` must not absorb a leading `-`,
  or `rownum()-1` lexes as `rownum()` followed by the literal `-1`. A
  negative literal is parsed as unary minus, and `libsq/ast` folds it back
  into a literal.
- **`NN` vs `DIGITS` order.** Reordering these lexer rules silently
  changes how integer literals tokenize.
- **`select` vs `where`.** Both spellings work for filtering. Don't
  confuse `select(...)` (a `WHERE`) with a SQL `SELECT` list; the
  projection in SLQ is just a comma-separated selector list.
- **`||` is logical OR, not concat.** See [Operator precedence](#operator-precedence).
- **Aliasing a keyword.** Always works via the `:keyword` form thanks to
  `ALIAS_RESERVED`, but only for the keywords listed there. New
  keywords need to be added.
- **Arg references aren't aliases.** `:$x` is grammatically accepted (the
  `alias` rule's `ARG` branch) but rejected at AST-build time; an argument
  reference is a value placeholder, not a name. Use a plain or quoted alias
  instead.
- **`narrowing` passes can reject grammatically-valid input.** Some
  errors only surface at AST-build time (e.g. `having` without
  `group_by`, multiple row ranges). Grep `libsq/ast` for `verify*` /
  `narrow*` if a query parses but fails downstream.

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
