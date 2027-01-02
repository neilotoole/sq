// =============================================================================
// SLQ.g4 -- the ANTLR4 grammar for SLQ, the sq query language.
// =============================================================================
//
// SLQ is the query language used by `sq` (https://sq.io). It is a
// pipeline-oriented language strongly inspired by `jq`, but with semantics
// that map cleanly onto SQL. A simple SLQ query looks like this:
//
//     @sakila | .actor | .first_name, .last_name | .[0:10]
//
// which, when run against a Postgres source, is rendered as approximately:
//
//     SELECT "first_name", "last_name" FROM "actor" LIMIT 10 OFFSET 0
//
// The grammar is NOT stable: it is subject to change in any new sq release.
// Companion documentation lives in `README.md` next to this file, and the
// `testdata/` directory has a corpus of sample queries that exercise the
// grammar.
//
// -----------------------------------------------------------------------------
// Language tour (for grammar readers)
// -----------------------------------------------------------------------------
//
// A query is a sequence of *segments* separated by the pipe operator `|`.
// Each segment contains one or more *elements* separated by commas.
//
//     @sakila    |    .actor    |    .first_name, .last_name    |    .[0:10]
//     └────────┘    └──────┘    └─────────────────────────┘    └─────┘
//      handle      table-sel      column selectors             row-range
//      segment     segment        segment                       segment
//
// Most segments map directly to a clause of the eventual SQL statement:
//
//     element kind         purpose                            SQL analogue
//     ─────────────────    ────────────────────────────────   ──────────────
//     handle               choose the data source             (source pick)
//     handleTable          handle + table in one token        FROM <table>
//     selectorElement      pick a table or column             FROM / SELECT
//     join                 join two tables                    JOIN ... ON ...
//     where                filter predicate                   WHERE
//     groupBy              grouping                           GROUP BY
//     having               group filter                       HAVING
//     orderBy              sort                               ORDER BY
//     rowRange             limit/offset                       LIMIT / OFFSET
//     uniqueFunc           dedupe                             DISTINCT
//     countFunc            count rows                         COUNT(...)
//     funcElement          generic function call              <fn>(...)
//     exprElement          expression as a result column      <expr> AS <a>
//
// -----------------------------------------------------------------------------
// Where this file fits
// -----------------------------------------------------------------------------
//
// 1. `antlr4` (Java) reads this `.g4` file and generates Go sources for the
//    lexer, parser, listener, and visitor. Generation is wired through
//    `generate.sh` / `generate.go` (`go generate ./...`). The output lands
//    in `libsq/ast/internal/slq/`; those files MUST NOT be hand-edited.
//
// 2. `libsq/ast.Parse` is the public entry point. It wraps the generated
//    lexer/parser, walks the resulting parse tree with `parseTreeVisitor`,
//    and produces an `*ast.AST` (in package `libsq/ast`).
//
// 3. A SQL renderer (`libsq/ast/render`) then walks the AST and emits a
//    dialect-specific SQL statement.
//
// See `README.md` for diagrams of these stages.
// =============================================================================

grammar SLQ;

// -----------------------------------------------------------------------------
// PARSER RULES
// -----------------------------------------------------------------------------
//
// ANTLR convention: rule names that start with a lower-case letter are
// PARSER rules; ALL_CAPS names are LEXER (token) rules. The parser rules
// below define the tree structure; the lexer rules at the bottom of the
// file define the alphabet of tokens that the parser sees.

// statement is the top-level entry point: one or more queries separated
// by semicolons, with optional trailing semicolons. The rule is anchored to
// EOF, so the parser must consume the whole input. Without the anchor, ANTLR
// matches the longest valid prefix and silently drops the rest:
// `@sakila.actor garbage` would run `@sakila.actor`. See #1497.
//
//     @sakila | .actor ;
//
// libsq/ast currently accepts only a single query, and reports a second one
// as an error. The grammar admits several so that the parser can name the
// problem, rather than report an unexpected token.
statement: query (';'+ query)* ';'* EOF;

// query is a sequence of segments joined by the pipe operator. The pipe
// is the defining feature of SLQ: each segment receives "what the previous
// segment produced" and transforms it further, mirroring `jq` and Unix
// shell pipelines. The pipe has no associativity issue because segments
// are simply concatenated left-to-right.
//
//     @sakila | .actor | .first_name
//     └──┬──┘   └──┬──┘   └────┬───┘
//       seg0      seg1        seg2
query: segment ('|' segment)*;

// segment is a comma-separated list of elements. Most segments contain a
// single element (e.g. a `where(...)` or an `order_by(...)`). The comma
// is used for projections, as in `.first_name, .last_name`, and for
// listing tables before a join, as in `.actor, .film | join(...)`. The
// grammar allows any elements in a segment, but libsq/ast accepts only
// those two lists: see verifySegments.
segment: (element) (',' element)*;

// element is the heart of the parser: each alternative names one kind of
// thing that can appear inside a segment. Order matters here only when
// alternatives would otherwise be ambiguous; ANTLR uses the first match.
//
// Note that `handleTable` MUST come before `handle`: an input like
// `@sakila.actor` is a `handleTable` (handle + table), but the prefix
// `@sakila` on its own is a `handle`. Listing `handleTable` first ensures
// the longer match wins.
element
  : handleTable
	| handle
	| selectorElement
	| join
	| groupBy
	| having
	| orderBy
	| rowRange
	| uniqueFunc
	| countFunc
	| where
	| funcElement
	| exprElement;



// -----------------------------------------------------------------------------
// Function calls (generic)
// -----------------------------------------------------------------------------

// funcElement wraps a function call so that it can be used as a result
// column with an optional alias:
//
//     .payment | sum(.amount):total
//
// `sum(.amount)` is the `func`; `:total` is the `alias`.
funcElement: func (alias)?;

// func is the syntactic form `name(arg, arg, ...)`. Empty parens are
// permitted: `name()`. The form `name(*)` parses, but libsq/ast accepts it
// only for a proprietary function, such as `_count(*)`: `*` isn't a valid
// argument to `sum`, `max` and the like. `count(*)` is `countFunc`.
func: funcName '(' ( expr ( ',' expr)* | '*')? ')';

// funcName is the closed set of "portable" function names known to SLQ,
// plus the open-ended `PROPRIETARY_FUNC_NAME` for DB-native escapes.
// Adding a new portable function requires (a) adding the literal here and
// (b) implementing/handling it in `libsq/ast` and the SQL renderer.
funcName
  : 'sum'
	| 'avg'
	| 'max'
	| 'min'
	| 'schema'
	| 'catalog'
	| 'rownum'
	| 'contains'
	| 'startswith'
	| 'endswith'
	| 'icontains'
	| 'istartswith'
	| 'iendswith'
	| 'like'
	| 'ilike'
	| PROPRIETARY_FUNC_NAME
  ;

// PROPRIETARY_FUNC_NAME is the escape hatch for invoking a function that
// is specific to a particular database, e.g. SQLite's `strftime`. The
// convention is to prefix the underscore: `_strftime(...)`. The renderer
// passes proprietary calls through verbatim (minus the leading `_`) and
// it is the user's responsibility to ensure the function exists on the
// active source. See `ast.FuncNode.IsProprietary`.
PROPRIETARY_FUNC_NAME: '_' ID;


// -----------------------------------------------------------------------------
// join
// -----------------------------------------------------------------------------
//
// `join` implements SQL's JOIN. The shape is `<join-kind>(table, predicate)`,
// optionally with cross-source handles and aliases.
//
//     @sakila_pg | .actor | join(.film_actor, .actor_id)
//     @sakila_pg | .actor | join(@sakila_my.film_actor, .actor_id)
//     @sakila_pg | .actor | join(.film_actor, .actor.actor_id == .film_actor.actor_id)
//     @sakila_pg | .actor:a | join(.film_actor:fa, .a.actor_id == .fa.actor_id)
//     @sakila_pg.actor:a | join(@sakila_my.film_actor:fa, .a.actor_id == .fa.actor_id)
//
// The second-argument expression may be omitted for the few join types
// (e.g. `cross_join`) that don't require a predicate.
//
// See:
// - https://www.sqlite.org/syntax/join-clause.html
// - https://www.sqlite.org/syntax/join-operator.html
join: JOIN_TYPE '(' joinTable (',' expr)? ')';

// joinTable is the table being joined to. The optional leading `HANDLE`
// supports cross-source joins (e.g. `@sakila_my.film_actor`). The trailing
// `alias` provides a short name for use in the join predicate.
joinTable: (HANDLE)? NAME (alias)?;

// JOIN_TYPE is the closed set of join keywords plus short aliases.
// `NATURAL JOIN` is intentionally absent: its implementation differs
// across DBs and it is widely considered an anti-pattern. Not every
// listed kind is supported by every backing database, but that is the
// renderer/driver's problem to detect, not the grammar's.
JOIN_TYPE
 : 'join'
 | 'inner_join'
 | 'left_join'
 | 'ljoin'
 | 'left_outer_join'
 | 'lojoin'
 | 'right_join'
 | 'rjoin'
 | 'right_outer_join'
 | 'rojoin'
 | 'full_outer_join'
 | 'fojoin'
 | 'cross_join'
 | 'xjoin'
 ;


// -----------------------------------------------------------------------------
// uniqueFunc -- DISTINCT
// -----------------------------------------------------------------------------
//
// `unique` (or its short alias `uniq`) implements SQL's `DISTINCT`. It
// takes zero arguments and applies to the current projection:
//
//     .actor | .first_name | unique     -- SELECT DISTINCT first_name FROM actor
//     .actor | unique                   -- SELECT DISTINCT * FROM actor
//
// Note that `unique` is a *segment-level* element (sibling to `where`,
// `group_by`, etc.), not a function call. It takes no arguments, but an
// empty pair of parentheses is accepted, as for `count`:
//
//     .actor | unique()                 -- same as .actor | unique
uniqueFunc: ('unique' | 'uniq') (LPAR RPAR)?;


// -----------------------------------------------------------------------------
// countFunc -- COUNT
// -----------------------------------------------------------------------------
//
// `count` has bespoke grammar because it accepts several distinct shapes,
// some of which would conflict with the generic `func` rule:
//
//     .actor | count                          -- bare keyword form
//     .actor | count:quantity                 -- bare form with alias
//     .actor | count()                        -- empty-paren form
//     .actor | count(*)                       -- COUNT(*), as in SQL
//     .actor | count(.first_name):quantity    -- COUNT(<col>) with alias
//
// In particular, the bare form `count` (no parens) is the reason this
// can't just live under `funcName`/`func`. The first three forms and
// `count(*)` all render COUNT(*).
//
// `count_unique` counts the distinct non-null values of exactly one column,
// as COUNT(DISTINCT <col>):
//
//     .actor | count_unique(.first_name)      -- COUNT(DISTINCT first_name)
//
// The forms with parentheses (`countCall`) are also expression operands, as
// `sum(...)` is, as in `having(count(.id) > 3)`. The bare `count` is only a
// result column.
countFunc
  : countCall (alias)?
  | 'count' (alias)?
  ;

countCall
  : 'count' LPAR (selector | '*')? RPAR
  | 'count_unique' LPAR selector RPAR
  ;


// -----------------------------------------------------------------------------
// where -- WHERE
// -----------------------------------------------------------------------------
//
// `where` filters rows, exactly like SQL's `WHERE` clause:
//
//     .actor | where(.actor_id > 10 && .first_name == "TOM")
//
// Naming note: this construct is called both `where` (the SQL term) and
// `select` (the `jq` term -- see `jq`'s `select(boolean_expression)`).
// `sq`'s design principle is to mirror `jq` syntax where possible, but
// for SQL audiences "select" means "pick these columns", which conflicts.
// For now BOTH spellings are accepted; one is expected to be deprecated
// after user feedback settles the question.

// WHERE is the lexer rule that captures whichever spelling the user used.
// The parser rule below sees a single `WHERE` token either way.
WHERE: 'where' | 'select';
where: WHERE LPAR (expr)? RPAR;


// -----------------------------------------------------------------------------
// group_by -- GROUP BY
// -----------------------------------------------------------------------------
//
// `group_by` implements SQL `GROUP BY`. It is typically paired with
// aggregate functions in the preceding projection:
//
//     .payment | .customer_id, sum(.amount) | group_by(.customer_id)
//
// Spellings:
// - `group_by` (the `jq` form; see
//   https://jqlang.github.io/jq/manual/v1.6/#group_by(path_expression))
// - `gb`        (brevity alias)

GROUP_BY: 'group_by' | 'gb';

// groupByTerm is what may appear inside `group_by(...)`: either a column
// selector or a function call (so that you can group by an expression).
groupByTerm: selector | func;

groupBy: GROUP_BY '(' groupByTerm (',' groupByTerm)* ')';


// -----------------------------------------------------------------------------
// having -- HAVING
// -----------------------------------------------------------------------------
//
// `having` filters grouped results -- SQL's `HAVING`. It is a top-level
// segment element, and (per SQL semantics) must follow a `group_by`:
//
//     .payment | .customer_id, sum(.amount) |
//       group_by(.customer_id) | having(sum(.amount) > 100)
//
// The grammar does not enforce the "must follow group_by" rule -- that
// constraint is checked by AST verification in `libsq/ast`.

HAVING: 'having';
having: HAVING '(' expr ')';


// -----------------------------------------------------------------------------
// order_by -- ORDER BY
// -----------------------------------------------------------------------------
//
// `order_by` implements SQL `ORDER BY`. Trailing `+` and `-` on a term
// select ASC / DESC respectively (default is ASC).
//
//     .actor | order_by(.first_name, .last_name)
//     .actor | order_by(.first_name+)
//     .actor | order_by(.actor.first_name-)
//
// Spellings:
// - `order_by` (canonical)
// - `sort_by`  (the `jq` form; see
//   https://jqlang.github.io/jq/manual/v1.6/#sort,sort_by(path_expression))
// - `ob`       (brevity alias)
//
// Note: there is NO `sort` synonym for `jq`'s `sort`. SQL results are
// inherently ordered when an ORDER BY is present, so a bare `sort` with
// no key has no obvious mapping. It could conceivably be added as a
// no-op, but that has not been done.

ORDER_BY: 'order_by' | 'sort_by' | 'ob';

// orderByTerm is a selector with an optional direction suffix.
orderByTerm: selector ('+' | '-')?;

orderBy: ORDER_BY '(' orderByTerm (',' orderByTerm)* ')';


// -----------------------------------------------------------------------------
// Selectors -- pick a table/column
// -----------------------------------------------------------------------------
//
// A "selector" is a dotted path that names either a table, a column, or
// a table-qualified column:
//
//     .first_name              -- column
//     ."first name"            -- column (quoted, allows spaces/keywords)
//     .actor                   -- table
//     ."actor"                 -- table (quoted)
//     .actor.first_name        -- table-qualified column
//
// The grammar permits ONE or TWO name parts. Whether a single-part
// selector resolves to a column or a table is decided by `libsq/ast`
// based on position in the query (see `narrowTblSel`, `narrowColSel`,
// `narrowTblColSel` in `libsq/ast`).
//
// The parts of a two-part selector must be adjacent. The lexer discards
// whitespace, so the grammar alone would read `.actor .first_name` as
// `.actor.first_name`; `libsq/ast` rejects the whitespace after parsing.
selector: NAME (NAME)?;

// selectorElement wraps a selector so it can carry an alias when used as
// a projection result column:
//
//     .first_name:given_name
//     ."first name":given_name
//     .actor.first_name:given_name
//     ."actor".first_name
//
// `:given_name` is the alias part (see `alias` rule).
selectorElement: (selector) (alias)?;


// -----------------------------------------------------------------------------
// Aliases
// -----------------------------------------------------------------------------
//
// An alias attaches a name to a column/expression/table -- the SQL `AS`.
// The canonical form is a colon followed by an identifier, argument, or
// quoted string:
//
//     .first_name:given_name        -- alias = "given_name"
//     .actor:a                      -- table alias
//     (1+2):total                   -- expression alias
//     .first_name:"given name"      -- alias with spaces
//
// A keyword can also be the name, as in `.a:sum` or `.a:where`: see
// `keyword` below.
//
// The lexer skips whitespace, so the grammar also accepts whitespace around
// the colon, as in `.first_name : given_name`. libsq/ast rejects it: an alias
// must touch its column, and its name must touch the colon.
alias: ':' (ARG | ID | STRING | keyword);

// keyword is every reserved word of SLQ, which the lexer reads as its own
// token rather than as an ID. It lets a keyword be an alias name, as in
// `sum(.a):sum`. A new keyword must be added here, or it can't be an alias
// without quotes; libsq/ast tests every word in this grammar that doesn't
// lex as an ID in every alias position, so they catch a missed one.
keyword
  : 'sum'
  | 'avg'
  | 'max'
  | 'min'
  | 'schema'
  | 'catalog'
  | 'rownum'
  | 'contains'
  | 'startswith'
  | 'endswith'
  | 'icontains'
  | 'istartswith'
  | 'iendswith'
  | 'like'
  | 'ilike'
  | 'count'
  | 'count_unique'
  | 'unique'
  | 'uniq'
  | JOIN_TYPE
  | WHERE
  | GROUP_BY
  | HAVING
  | ORDER_BY
  | BOOL
  | NULL
  ;

// ARG is a `$`-prefixed argument reference. Arguments are bound from
// outside the query (e.g. CLI flags) and substituted at evaluation time.
ARG: '$' ID;

arg : ARG;


// -----------------------------------------------------------------------------
// Source handles & handle-table pairs
// -----------------------------------------------------------------------------
//
// A "handle" identifies a data source registered in `sq`'s configuration.
// Handles begin with `@` and may use `/` separators for hierarchical
// organization:
//
//     @sakila
//     @work/acme/sakila
//     @home/csv/actor
//
// A "handle-table" jams a handle and a table into one element, allowing
// the source segment to be elided:
//
//     @sakila.actor             -- equivalent to: @sakila | .actor
//     @sakila.actor:a           -- with alias on the table (the trailing
//                                   `(alias)?` on the handleTable rule)

// handleTable is `@source.table`, with an optional trailing alias.
handleTable: HANDLE NAME (alias)?;

// handle is a bare source handle: `@source`.
handle: HANDLE;


// -----------------------------------------------------------------------------
// rowRange -- LIMIT / OFFSET
// -----------------------------------------------------------------------------
//
// Row ranges use `jq`-style bracket slicing. The forms are:
//
//     .[]         no range -- select all rows (no LIMIT, no OFFSET)
//     .[10]       single row at index 10 -- LIMIT 1 OFFSET 10
//     .[10:15]    rows 10 through 14 -- LIMIT (15-10) OFFSET 10
//     .[0:15]     first 15 rows -- LIMIT 15 OFFSET 0
//     .[:15]      same as .[0:15]
//     .[10:]      from row 10 onwards -- OFFSET 10, no LIMIT
//     .[0:$n]     a variable can be any of the numbers
//
// The translation from slice form to {offset, limit} happens in
// `libsq/ast.RowRangeNode`. A variable's value isn't known until after
// parsing: see `RowRangeNode.Resolve`.
rowRange:
	'.[' (
		rowRangeBound COLON rowRangeBound // [10:15]
		| rowRangeBound COLON // [10:]
		| COLON rowRangeBound // [:15]
		| rowRangeBound // [10]
	)? ']';

// rowRangeBound is a number in a row range, or a variable that holds one.
rowRangeBound: NN | arg;


// -----------------------------------------------------------------------------
// Expressions
// -----------------------------------------------------------------------------
//
// exprElement is an expression used as a result column (with optional
// alias):
//
//     .actor | (1+2):total
//
// See `ast.ExprElementNode`.
exprElement: expr (alias)?;

// expr is the expression grammar. ANTLR resolves operator precedence by
// the *order* in which alternatives are listed: earlier rules bind
// tighter. The order below runs from tightest to loosest. Comparisons bind
// tighter than && and && tighter than ||, as in SQL. Databases disagree on
// much of the rest, such as the bitwise operators and how comparisons
// chain, so the renderer parenthesizes those operands (see docs/GRAMMAR.md):
//
//     1.  '(' expr ')'         -- parenthesized
//     2.  selector             -- column reference
//     3.  literal              -- number / string / bool / null
//     4.  arg                  -- $param reference
//     5.  unary  -x  +x  ~x  !x
//     6.  *  /  %
//     7.  +  -
//     8.  <<  >>  &            -- bitwise
//     9.  <  <=  >  >=
//     10. ==  !=
//     11. &&                   -- logical AND
//     12. ||                   -- logical OR
//     13. func, countCall      -- function call: an operand, like selector,
//                                 so its position doesn't matter
//
// `||` is logical OR, not SQL string concatenation, and binds loosest of
// the binary operators, as OR does in SQL: `.a == 1 || .b == 2 && .c == 3`
// parses as `(.a == 1) || ((.b == 2) && (.c == 3))`. The renderer emits the
// expression flat, without parentheses of its own except in a few special
// cases, so the rendered SQL (`"a" = 1 OR "b" = 2 AND "c" = 3`) groups the
// same way. The grouping still matters to the renderer: it renders `== null`
// as `IS NULL` only when an operand in the AST unwraps to the `null`
// literal, as `null` and `(null)` do.
// See docs/GRAMMAR.md, "Operator precedence".
expr:
	'(' expr ')'
	| selector
	| literal
	| arg
	| unaryOperator expr
	| expr ( '*' | '/' | '%') expr
	| expr ( '+' | '-') expr
	| expr ( '<<' | '>>' | '&') expr
	| expr ( '<' | '<=' | '>' | '>=') expr
	| expr ( '==' | '!=') expr
	| expr '&&' expr
	| expr '||' expr
	| func
	| countCall
	;

// literal is the set of scalar literals admitted by an expression.
literal: NN | NUMBER | BOOL | STRING | NULL;

// unaryOperator -- standard set, including bitwise-not (`~`) and
// logical-not (`!`). Each applies to any expression (`-.amount`, `-(1+2)`,
// `-sum(.amount)`, `!(.a == 1)`). `~` and `!` render differently from one
// database to another: see docs/GRAMMAR.md. Unary minus applied directly to a
// number, as in `-3`, is folded into a literal.
unaryOperator: '-' | '+' | '~' | '!';


// =============================================================================
// LEXER RULES
// =============================================================================
//
// Lexer rules (ALL_CAPS) match raw character sequences and produce tokens
// for the parser. Order MATTERS when two rules can match the same input:
// ANTLR prefers (1) the longer match, and (2) on a tie, the rule defined
// earlier. Several rules below comment on that ordering explicitly.
// =============================================================================

// BOOL captures `true`/`false`. Note that this matches before `ID`
// because lexer rules are tried in definition order on equal-length
// matches and `ID` is defined later.
BOOL: 'true' | 'false';

// NULL captures `null`. Same ordering note as BOOL.
NULL: 'null';

// ID -- standard identifier. Letters, digits, underscores; cannot start
// with a digit. Examples: `actor`, `first_name`, `_private`.
ID: [a-zA-Z_][a-zA-Z0-9_]*;

// WS -- whitespace is skipped. SLQ is mostly not whitespace-sensitive. The
// exceptions are quoted strings, and the parts of a compound selector, a
// handle and its table, and an order_by term and its direction suffix,
// which must be adjacent (`.actor.first_name`, `@sakila.actor`,
// `order_by(.actor_id-)`): libsq/ast checks this after parsing.
WS: [ \t\r\n]+ -> skip;

// Punctuation tokens. Naming these explicitly lets parser rules
// reference them by name in addition to literal form, and helps when
// inspecting generated parse trees.
LPAR: '(';
RPAR: ')';
LBRA: '[';
RBRA: ']';
COMMA: ',';
PIPE: '|';
COLON: ':';


// NN -- natural number {0, 1, 2, ...}. Used for row-range indices and
// other non-negative-integer-only contexts. Defined BEFORE `DIGITS` so
// that on equal-length matches `NN` wins for plain integers without
// leading zeros.
NN: INTF;

// NUMBER -- unsigned numeric literal, possibly fractional and possibly
// with exponent. Examples:
//
//     45         1e10       3e4
//     1.35       0.3        1.35E-9
//
// A leading minus is NOT part of the token: it's always lexed as the `-`
// operator, and the parser sees `-3` as unary minus applied to `3` (which
// libsq/ast folds back into a negative literal). If the lexer took the
// sign, `rownum()-1` would lex as `rownum()` followed by the literal `-1`,
// with no operator between them.
NUMBER:
	NN
	| INTF '.' [0-9]+ EXP? // 1.35, 1.35E-9, 0.3
	| INTF EXP // 1e10, 3e4
	| INTF ; // 45

// INTF is a fragment used by NN and NUMBER: an integer literal with no
// leading zeros. (`fragment` means it does not produce a token by
// itself; it only contributes to other rules.)
fragment INTF: '0' | [1-9] [0-9]*;

// DIGITS matches pure digit sequences INCLUDING those with leading
// zeros. Examples: `007`, `00123`, `42`. Used inside the `NAME` rule
// for numeric schema/catalog names (issue #470). This is separate from
// `INTF`, which disallows leading zeros so that numeric literals don't
// accidentally accept `007` and the like.
//
// IMPORTANT: `DIGITS` must be defined AFTER `NN` so that for inputs
// without leading zeros (e.g. `42`) the lexer picks `NN`. ANTLR breaks
// equal-length ties by definition order, earliest wins.
DIGITS: [0-9]+;

// IDNUM matches numeric-prefixed identifiers: digits followed by at
// least one letter or underscore. Examples: `123abc`, `007bond`,
// `456_schema`. Added for issue #470 (numeric schema/catalog names).
//
// IMPORTANT: `IDNUM` must be defined AFTER `NUMBER`. An exponent literal
// such as `3e4` matches both at the same length, and ANTLR breaks the tie
// by definition order, so `3e4` must lex as a `NUMBER`. After a dot, as in
// `.3e4`, the longer `NAME` match wins, so names are unaffected.
IDNUM: [0-9]+ [a-zA-Z_] [a-zA-Z0-9_]*;

// EXP is the exponent fragment used by NUMBER. `\-` inside the bracket
// class is needed because `-` denotes a range otherwise.
fragment EXP:
	[Ee] [+\-]? INTF;

// Comparison operators. Defined as named tokens so parser rules can
// reference them symbolically. Note that the parser rule `expr` above
// happens to use the literal forms (`'<'`, `'=='`, etc.) directly; both
// styles are interchangeable in ANTLR.
LT_EQ: '<=';
LT: '<';
GT_EQ: '>=';
GT: '>';
NEQ: '!=';
EQ: '==';


// NAME matches a leading dot plus an identifier-like payload, modeling
// the `.thing` syntax used throughout SLQ. Alternatives, in priority
// order (ANTLR's maximal munch chooses the longest match):
//
//   - ARG:    argument reference, e.g. `.$var`
//   - ID:     standard identifier, e.g. `.actor`, `._private`
//   - STRING: quoted identifier, e.g. `."my table"`
//   - DIGITS: pure digit sequence including leading zeros, e.g. `.007`
//             (issue #470 -- numeric schema/catalog names)
//   - IDNUM:  numeric-prefixed identifier, e.g. `.123abc`, `.007bond`
//             (issue #470)
//
// Maximal-munch matters here: for input `.007bond`, the lexer must
// produce a single `NAME` whose payload matches `IDNUM` (`007bond`),
// NOT a `NAME` containing only `DIGITS` (`007`) followed by stray
// `bond`. ANTLR's longest-match rule handles this automatically.
NAME: '.' (ARG | ID | STRING | DIGITS | IDNUM);

// (Old SEL idea kept for reference -- a fully-dotted multi-segment
// selector matched in the lexer rather than the parser. Not used today
// because two-part selectors are handled in the parser `selector` rule
// instead.)
//SEL: '.' (ID | STRING) ('.' (ID | STRING))*;


// HANDLE matches a source handle: `@` plus identifier, optionally with
// `/`-separated path segments. Examples:
//
//     @mydb1
//     @postgres_db2
//     @work/acme/sakila
HANDLE: '@' ID ('/' ID)*;

// STRING is a JSON-style double-quoted string with backslash escapes.
// SLQ uses `STRING` both for string LITERALS in expressions and for
// QUOTED IDENTIFIERS inside `NAME` (e.g. `."my table"`). In both uses the
// surrounding quotes are removed and the escapes are decoded
// (`stringz.DecodeStringLiteralBody`), so `."a\"b"` names the column `a"b`.
STRING: '"' (ESC | ~["\\])* '"';

// Escape sequences supported inside STRING: standard JSON-style plus a
// `\uXXXX` Unicode escape.
fragment ESC: '\\' (["\\/bfnrt] | UNICODE);
fragment UNICODE: 'u' HEX HEX HEX HEX;
fragment HEX: [0-9a-fA-F];

//NUMERIC_LITERAL
// : DIGIT+ ( '.' DIGIT* )? ( E [-+]? DIGIT+ )? | '.' DIGIT+ ( E [-+]? DIGIT+ )? ;

// DIGIT -- single decimal digit fragment, used by various number rules.
fragment DIGIT: [0-9];

// Case-insensitive letter fragments. These are kept around for use by
// any future rule that wants to match keywords case-insensitively
// (`A B C ...` -> `[aA][bB][cC]...`). They are not currently referenced,
// but are preserved both for convenience and because they appear in the
// grammar's upstream lineage (see the SQLite grammar reference at the
// bottom of this file).
fragment A: [aA];
fragment B: [bB];
fragment C: [cC];
fragment D: [dD];
fragment E: [eE];
fragment F: [fF];
fragment G: [gG];
fragment H: [hH];
fragment I: [iI];
fragment J: [jJ];
fragment K: [kK];
fragment L: [lL];
fragment M: [mM];
fragment N: [nN];
fragment O: [oO];
fragment P: [pP];
fragment Q: [qQ];
fragment R: [rR];
fragment S: [sS];
fragment T: [tT];
fragment U: [uU];
fragment V: [vV];
fragment W: [wW];
fragment X: [xX];
fragment Y: [yY];
fragment Z: [zZ];

// LINECOMMENT -- `#` to the end of the line or of the input, whichever
// comes first. Only `\n` ends the line: a lone `\r` doesn't, so it can't
// bring text that follows it on the same line out of the comment. The `\r`
// of a CRLF line ending is part of the comment, and `WS` skips the `\n`.
//
// Comments go to the hidden channel, so the parser doesn't see them, but
// libsq/ast can: it rejects a `#` that isn't at the start of a line or after
// whitespace, so that `.v#2024` is a syntax error rather than `.v` followed
// by a comment. In `--src.schema`, any comment is an error.
LINECOMMENT: '#' ~[\n]* -> channel(HIDDEN);

//// From https://github.com/antlr/grammars-v4/blob/master/sql/sqlite/SQLiteLexer.g4
//IDENTIFIER:
//    '"' (~'"' | '""')* '"'
//    | '`' (~'`' | '``')* '`'
//    | '[' ~']'* ']'
//    | [A-Z_] [A-Z_0-9]*
//; // TODO check: needs more chars in set
