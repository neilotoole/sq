---
title: Inspect diagrams
linkTitle: Diagrams
description: Draw an entity-relationship diagram of a source or table
lead: ""
draft: false
images: []
weight: 1221
toc: true
url: /docs/inspect/diagrams
---

[`sq inspect`](/docs/cmd/inspect) can draw an entity-relationship diagram (ERD) of a source. It
shows the tables, their columns, and the foreign keys that connect them.

```shell
$ sq inspect @sakila/pg -f png-erd -o sakila.png
```

![sq inspect schema ERD image](/images/sq_inspect_erd.png)

To draw one table, add its name. The diagram shows that table's columns, and just the names of the
tables that it's related to:

```shell
$ sq inspect @sakila/pg.actor -f png-erd -o actor.png
```

## Choose a format

Use `--format` (`-f`) to choose the format. There are no shorter flags for these:

| Format                    | What you get                           | Good for                                           |
| ------------------------- | -------------------------------------- | -------------------------------------------------- |
| [`svg-erd`](#svg-and-png) | An SVG image                           | Docs and web pages, because it's sharp at any size |
| [`png-erd`](#svg-and-png) | A PNG image                            | A README, ticket or chat message                   |
| [`mermaid-erd`](#mermaid) | [Mermaid](https://mermaid.js.org) text | Markdown files, and diagrams that you want to edit |

If you want a full document instead of just the diagram, use [Markdown](/docs/inspect#markdown) or
[HTML](/docs/inspect#html). Both include a Mermaid diagram.

These formats draw a whole source or one table. They don't work with `--overview`, `--catalogs`,
`--schemata` or `--dbprops`.

If a foreign key points to a table in another schema, the diagram leaves it out. The
[JSON and YAML output](/docs/inspect/table#foreign-keys) includes it.

## SVG and PNG

`svg-erd` and `png-erd` draw the same diagram. `sq` has the drawing engine,
[zuzu](https://github.com/xo/zuzu), built in. So you don't need to install anything, and it works
offline.

Each box is a table or a view, with its columns, their types, and `PK` or `FK` for keys. Each line is
a foreign key, and joins the key columns of the two tables. If the key has more than one column, the
line joins one column of each table. A foreign key to the same table is a loop above it. Views don't
have foreign keys, so nothing connects to them.

```shell
$ sq inspect @sakila/pg -f svg-erd -o sakila.svg
```

`sq` won't print a PNG to the terminal, so use `--output` (`-o`), or redirect the output to a file.

`sq` has a font built in too. If a name has characters that the font lacks, such as Chinese or
Japanese, `sq` uses your machine's fonts for them. If those fonts lack them too, `sq` leaves the
characters out of the image, and prints a warning.

An SVG doesn't include any fonts, so its text can look a little different from the PNG's, depending on
the fonts of the machine that shows it. If a name has characters that the machine may not have a font
for, share a PNG instead.

If a name or type is longer than 1,000 characters, the diagram shows the start of it, followed by `…`.

## Mermaid

[Mermaid](https://mermaid.js.org) is a text format for diagrams. With `mermaid-erd`, you can paste
the output into a Markdown file, or into the [Mermaid live editor](https://mermaid.live). The layout
is different from the SVG and PNG images, because Mermaid draws it instead of `sq`.

```shell
$ sq inspect @sakila/pg.actor -f mermaid-erd
erDiagram
    actor {
        int actor_id PK
        text first_name
        text last_name
        datetime last_update
    }
    actor ||--o{ film_actor : "film_actor_actor_id_fkey"
```

In a Markdown file, put the text in a `mermaid` code block:

````markdown
```mermaid
erDiagram
    actor {
        int actor_id PK
        ...
```
````

Many tools, such as GitHub and Notion, can render Mermaid diagrams natively. Here's the `actor`
diagram:

```mermaid
erDiagram
    accDescr: A diagram of the actor table and its columns, with a line to film_actor
    actor {
        int actor_id PK
        text first_name
        text last_name
        datetime last_update
    }
    actor ||--o{ film_actor : "film_actor_actor_id_fkey"
```
