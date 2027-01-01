# Training and evaluating the models in `sq`

These tools train the models that `sq` uses and measure them. Nothing here ships in `sq`, and
building or testing `sq` needs none of it. This directory is a Go module of its own, which uses the
`sq` code of this checkout.

There's one model so far: the one that detects a header row in CSV, TSV and Excel files. The rules,
features and model are in [`internal/headerdetect`](../../internal/headerdetect), and `sq` calls it
through `driver.DetectHeaderRow`. The tools call the same package, so they can't differ from what
`sq` does.

To train the model for the first time, follow the [tutorial](TUTORIAL.md).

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

The same data and settings gave the same `model.json`, byte for byte, when trained twice on an Apple
Silicon Mac. Other machines may differ in the last digits. A change to the data moves the errors more:
on whole files, training sets that differ in about 1% of their files gave models with 77 to 82 errors
on the GitTables test files, and 38 to 46 on the Wiki ones.

The model in `sq` has 80 and 45. Count a retrained model as about as good if it has no more than 25%
above that on either, and look into it if it does.

## Evaluate a model

```bash
make ml-header-eval                          # the working model.json against the one in HEAD
make ml-header-eval MODEL_BASE=origin/master # or against the one at another commit
```

It prints a table per test set, with the errors on whole files, on files cut to a few rows,
on only the text columns, and with every word replaced by a made-up one in Latin letters, Arabic
letters and Chinese characters. Put these tables in the description of any pull request that changes header
detection or the model. To get them in Markdown, pipe the output, as in `make ml-header-eval | pbcopy`.

Both models run with the rules of your checkout. To measure a change to the rules or the features,
save the counts before the change and add them after it:

```bash
go run ./header eval -model before=../../internal/headerdetect/model.json -save .data/work/before.json .data/*-test.jsonl.gz
# ... make the change, then:
go run ./header eval -model after=../../internal/headerdetect/model.json -with before=.data/work/before.json .data/*-test.jsonl.gz
```

Run these from `tools/ml`.

## The data

The snapshot is a set of files that doesn't change, published as the files of a release of
[sq-bench](https://github.com/neilotoole/sq-bench). Each test and training file has one line of JSON
per CSV file, with its first 260 rows. `make ml-header-train` and `make ml-header-eval` download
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

Which GitTables files have no header row was labeled by an AI, not by a person. Where `sq`'s old
rule and the first model agreed and nobody looked, the label is their answer.

To make a new snapshot, collect the samples and the list of files to publish, then run
[`header/snapshot.py`](header/snapshot.py), publish what it writes as a new release, and put the
release's address and the checksums that it prints in `header/data.json`. Data.gov files change and disappear, so publish the new snapshot instead of
downloading the files again at training time.

## Check these tools

```bash
make ml-test
make ml-lint
```
