# Training and evaluating the models in `sq`

These tools train the models that `sq` uses and measure them. Nothing here ships in `sq`, and
building or testing `sq` needs none of it. This directory is a Go module of its own, which uses the
`sq` code of this checkout.

There's one model so far: the one that detects a header row in CSV, TSV and Excel files. The rules,
features and model are in [`internal/headerdetect`](../../internal/headerdetect), and `sq` calls it
through `driver.DetectHeaderRow`. The tools call the same package, so they can't differ from what
`sq` does.

## What you need

- Go, as for `sq` itself.
- [uv](https://docs.astral.sh/uv/), which installs the pinned Python and packages.
- The data snapshot; see [The data](#the-data).

## Train the model

```bash
make ml-header-train
```

This installs the packages, downloads the data and checks it against the checksums in
[`header/data.json`](header/data.json), trains, and writes
`internal/headerdetect/model.json`. It also writes [`header/model-record.json`](header/model-record.json),
which records the data, the settings, and the errors on publishers that a model didn't train on.
It takes a few minutes.

Then update the expected scores in `TestScore` in `internal/headerdetect/model_test.go`.

The same data and settings give about the same accuracy, not always the same bytes. A model is as
good as the one in the record if, on each test set, its errors on whole files are within 15% of the
recorded ones.

## Evaluate a model

```bash
make ml-header-eval                          # the working model.json against the one in HEAD
make ml-header-eval MODEL_BASE=origin/master # or against the one at another commit
```

It prints a Markdown table per test set, with the errors on whole files, on files cut to a few rows,
on only the text columns, and with every word replaced by a made-up one in Latin letters, Arabic
letters and Chinese characters. Paste it into the description of any pull request that changes header
detection or the model.

Both models run with the rules of your checkout. To measure a change to the rules or the features,
save the counts before the change and add them after it:

```bash
go run ./header eval -model before=../../internal/headerdetect/model.json -save .data/work/before.json .data/*-test.jsonl.gz
# ... make the change, then:
go run ./header eval -model after=../../internal/headerdetect/model.json -with before=.data/work/before.json .data/*-test.jsonl.gz
```

Run these from `tools/ml`.

## The data

The snapshot is a set of files that doesn't change. Each test and training file has one line of JSON
per CSV file, with its first 260 rows. `make ml-header-train` and `make ml-header-eval` download
them to `.data/`. To use copies that you already have, set `SQ_ML_DATA` to their directory.

| File                      | What it is                                                                        |
| ------------------------- | --------------------------------------------------------------------------------- |
| `datagov-train.jsonl.gz`  | Training: CSV files from [Data.gov](https://catalog.data.gov) with open licenses. |
| `datagov-train-files.csv` | The publisher, URL and license of each training file.                             |
| `wiki-test.jsonl.gz`      | Test: [WikiDBs-10k](https://zenodo.org/records/8227452), CC BY 4.0.               |
| `gittables-test.jsonl.gz` | Test: a sample of [GitTables](https://zenodo.org/records/6515973), CC0.           |

Never train on a test file.

Which GitTables files have no header row was labeled by an AI, not by a person. Where `sq`'s old
rule and the first model agreed and nobody looked, the label is their answer.

To make a new snapshot, collect the samples and the list of files whose licenses allow publishing
them, then run [`header/snapshot.py`](header/snapshot.py) and put the checksums that it prints in
`header/data.json`. Data.gov files change and disappear, so publish the new snapshot instead of
downloading the files again at training time.

## Check these tools

```bash
make ml-test
make ml-lint
```
