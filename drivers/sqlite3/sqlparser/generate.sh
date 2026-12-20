#!/bin/sh

set -e

dest_dir="./sqlite"
mkdir -p $dest_dir

echo "Generating parser code from grammar..."
../../../tools/antlr4.sh -Dlanguage=Go -listener -visitor -o "$dest_dir" -package sqlite \
  SQLiteLexer.g4 SQLiteParser.g4

# ANTLR's Go target ends each rule function with a "goto errorExit" after the
# return, which go vet reports as unreachable code. fixgoto moves it before the
# return.
go run ../../../libsq/ast/antlrz/internal/fixgoto "$dest_dir/sqlite_parser.go"

# sqlparser parses with the lexer and parser that galop generates from the same grammar:
# sqlite_galop_lexer.go and sqlite_galop_parser.go. They build ANTLR's parse trees, so ANTLR's
# generated contexts, listener and visitor above are still used.
../../../tools/galop.sh -Dlanguage=Go -Dflavor=antlr -o "$dest_dir" -package sqlite \
  SQLiteLexer.g4 SQLiteParser.g4

echo "Verifying that generated files can build and pass go vet..."
go build -v $dest_dir
go vet $dest_dir
echo "Generated files are OK."
