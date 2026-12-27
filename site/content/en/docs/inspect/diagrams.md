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

To draw one table and the tables it's related to, name the table:

```shell
$ sq inspect @sakila/pg.actor -f png-erd -o actor.png
```

## Choose a format

Use `--format` (`-f`) to choose the format. There are no shorter flags for these:

| Format                    | What you get                           | Good for                                           |
| ------------------------- | -------------------------------------- | -------------------------------------------------- |
| [`svg-erd`](#svg-and-png) | An SVG image                           | Docs and web pages, because it's sharp at any size |
| [`png-erd`](#svg-and-png) | A PNG image                            | A README, ticket or chat message                   |
| [`mermaid-erd`](#mermaid) | [Mermaid](https://mermaid.js.org) code | Markdown files, and diagrams that you want to edit |

If you want a full document instead of just the diagram, use [Markdown](/docs/inspect#markdown) or
[HTML](/docs/inspect#html). Both include a Mermaid diagram.

These formats draw the tables of a source, or one table. They don't work with `--overview`,
`--catalogs`, `--schemata` or `--dbprops`.

## SVG and PNG

`svg-erd` and `png-erd` draw the same image. `sq` has the drawing engine,
[Graphviz](https://graphviz.org), built in. So you don't need to install anything, and it works
offline.

Each box is a table, with its columns, their types, and `PK` or `FK` for keys. Each line is a
foreign key.

```shell
$ sq inspect @sakila/pg -f svg-erd -o sakila.svg
```

`sq` won't print a PNG to the terminal, so use `--output` (`-o`), or redirect the output to a file.

## Mermaid

`mermaid-erd` prints the code for the diagram. You can paste it into a Markdown file, or into the
[Mermaid live editor](https://mermaid.live). The layout is different from the SVG and PNG images,
because Mermaid draws it instead of Graphviz.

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

In a Markdown file, put the code in a `mermaid` code block. GitHub and GitLab then show the diagram:

```mermaid
%% sq inspect @sakila/pg.actor -f mermaid-erd
erDiagram
    actor {
        int actor_id PK
        text first_name
        text last_name
        datetime last_update
    }
    actor ||--o{ film_actor : "film_actor_actor_id_fkey"
```
