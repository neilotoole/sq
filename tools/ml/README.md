# Training and evaluating the models in `sq`

These tools train the models that `sq` uses and measure them. Nothing here ships in `sq`, and
building or testing `sq` needs none of it. This directory is a Go module of its own, which uses the
`sq` code of this checkout.

There's one model so far: the one that detects a header row in CSV, TSV and Excel files. The rules,
features and model are in [`internal/headerdetect`](../../internal/headerdetect), and `sq` calls it
through `driver.DetectHeaderRow`. The tools call the same package, so they can't differ from what
`sq` does.

To learn how the model works, read [How the header model works](ARCHITECTURE.md). To train it for the
first time, follow the [tutorial](TUTORIAL.md).

## What you need

- Go, as for `sq` itself.
- Git and Make.
- [uv](https://docs.astral.sh/uv/), which installs Python and the pinned packages.
- About 410 MB to download, and 1.1 GB of disk space: 410 MB for [the data](#the-data), 500 MB for the
  files that training makes, and 160 MB for the packages.

Run `make check` to see what's missing.

## Commands

The [`Makefile`](Makefile) here has every command. Run them from `tools/ml`:

```bash
cd tools/ml
make help
```

| Command             | What it does                                                                     |
| ------------------- | -------------------------------------------------------------------------------- |
| `make check`        | Checks that everything needed is installed. It changes nothing.                  |
| `make deps`         | Installs the Python packages and the Go modules. Training does this too.         |
| `make header-data`  | Downloads the data and checks it. Training and evaluating do this too.           |
| `make header-train` | Trains the header model. See [Train the model](#train-the-model).                |
| `make header-eval`  | Compares it with the committed model. See [Evaluate a model](#evaluate-a-model). |
| `make test`         | Runs the tests of the tools. It needs no data.                                   |
| `make lint`         | Checks the Go code and its module.                                               |
| `make clean`        | Deletes the files that training makes, and keeps the downloads.                  |

[`Common.make`](Common.make) has what every model shares, and the `Makefile` adds the targets of each
model. To add a model, give its targets a prefix of their own, as `header-` is for this one.

## Train the model

```bash
make header-train
```

This installs the packages, downloads the data and checks it against the checksums in
[`header/data.json`](header/data.json), trains, and writes
`internal/headerdetect/model.json`. It also writes [`header/model-record.json`](header/model-record.json),
which records the data, the settings, and the errors on publishers that a model didn't train on.
It takes about 2 and a half minutes, plus the download the first time.

Before you commit a new model:

- Update the expected scores in `TestScore` in `internal/headerdetect/model_test.go`.
- If the last release has another model, give the ingest cache a new version: raise the number in
  `cacheDBName` and `cacheChecksumsName` in `libsq/files/cache.go`. Otherwise, files that are already
  cached keep the old answer. The same goes for a change to the rules or the features.

On an Apple Silicon Mac, the same data and settings give the same `model.json`, byte for byte.
Other machines may differ in the last digits. A change to the data moves the errors more: on whole
files, the model in `sq` has 70 errors on the GitTables test files and 27 on the Wiki ones. Four models
trained without a random 1% of the training files have 70 to 77, and 21 to 32.

Count a retrained model as about as good if it has no more than 25% above 70 and 27 on either, and look
into it if it does.

## Evaluate a model

```bash
make header-eval                          # the working model.json against the one in HEAD
make header-eval MODEL_BASE=origin/master # or against the one at another commit
```

It prints a table per test set, with the errors on whole files, on files cut to a few rows, on only
the text columns, and with every word replaced by a made-up one in Latin letters, Arabic letters and
Chinese characters. Some words aren't replaced: those that mean something to `sq`, such as `true` and
`Jan`, those with a letter outside A to Z, URLs and email addresses. The text columns are those of the
file with its header, and the copy without its first three rows has the same ones.

Put these tables in the description of any pull request that changes header detection or the model. To
get them in Markdown, pipe the output: `make header-eval | pbcopy` copies only the tables. They also say
how many files each number is out of.

Both models run with the rules of your checkout. To measure a change to the rules or the features,
save the counts before the change and add them after it:

```bash
mkdir -p .data/work
go run ./header eval -model before=../../internal/headerdetect/model.json -save .data/work/before.json .data/*-test.jsonl.gz
# ... make the change, then:
go run ./header eval -model after=../../internal/headerdetect/model.json -with before=.data/work/before.json .data/*-test.jsonl.gz
```

If a test then covers other tables than before, its change says `n/a`, because the two numbers of errors
can't be compared.

## The data

The snapshot is a set of files that doesn't change, published as the files of a release of
[sq-bench](https://github.com/neilotoole/sq-bench). Each test and training file has one line of JSON
per CSV file, with its first 260 rows. `make header-train` and `make header-eval` download
them to `.data/`, and check them against the checksums in `header/data.json`. To use copies that you
already have, set `SQ_ML_DATA` to their directory.

| File                      | What it is                                                              |
| ------------------------- | ----------------------------------------------------------------------- |
| `datagov-train.jsonl.gz`  | Training: 7,514 CSV files from [Data.gov](https://catalog.data.gov).    |
| `datagov-train-files.csv` | The publisher, URL and license of each training file.                   |
| `wiki-test.jsonl.gz`      | Test: [WikiDBs-10k](https://zenodo.org/records/8227452), CC BY 4.0.     |
| `gittables-test.jsonl.gz` | Test: a sample of [GitTables](https://zenodo.org/records/6515973), CC0. |

Never train on a test file.

The training files are those with these licenses. The other 812 of the 8,326 files in the sample have
the publisher's own terms, a share-alike, non-commercial or no-derivatives license, aren't marked as
public, or are from a portal whose terms restrict redistribution.

| License                                  | Files |
| ---------------------------------------- | ----- |
| Public domain, including CC0 and PDDL    | 3,360 |
| Attribution only, such as CC BY          | 954   |
| None stated, state and local governments | 2,682 |
| None stated, federal agencies            | 518   |

Training assumes that every Data.gov file has a header row. A few don't, such as some from
`archive.podaac.earthdata.nasa.gov`.

The labels that say which GitTables files have no header row are from an AI, not from a person. For a
file that nobody has looked at, the label is the answer that `sq`'s old rule and the first model agree on.

To make a new snapshot, collect the samples and the list of files to publish, then run
[`header/snapshot.py`](header/snapshot.py), publish what it writes as a new release, and put the
release's address and the checksums that it prints in `header/data.json`. Data.gov files change and
disappear, so publish the new snapshot instead of downloading the files again at training time.

## Check these tools

```bash
make test
make lint
```
