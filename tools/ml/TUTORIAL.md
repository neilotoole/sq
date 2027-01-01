# Model training tutorial

In this tutorial you train the model that `sq` uses to detect a header row, starting from a fresh
clone and public data. At the end you have a model that's as good as the one in `sq`, and you know how
to measure it. You don't need to know anything about machine learning.

It takes about 10 minutes, most of it waiting. The times and output here are from an Apple Silicon
Mac. For the details of each tool, see the [README](README.md).

## What the model does

A CSV file doesn't say whether its first row holds column names or data. A few rules in `sq` settle
the clear cases, and a small model decides the rest. It looks at how the first row differs from the
rows below it. The model is one file, `internal/headerdetect/model.json`, and it's built into `sq`.

There are two mistakes that it can make:

- **Headers missed:** the first row has the names, but `sq` reads it as data. The columns are then
  called `A`, `B`, `C`.
- **Data read as header:** there's no header, but `sq` takes the first row of data for the names.
  That row is then missing from the data.

## Before you start

You need:

- what it takes to [build `sq`](../../docs/DEVELOPER.md#build-prerequisites): Go, Git, Make and a C
  compiler
- [uv](https://docs.astral.sh/uv/), which installs Python and its packages for you
- about 2 GB of free disk space, and a connection for a download of 410 MB

On a Mac with [Homebrew](https://brew.sh), this installs what you don't get from Apple:

```bash
xcode-select --install
brew install go make uv
```

## Step 1: get the code and build `sq`

```bash
git clone https://github.com/neilotoole/sq sq-header-test
cd sq-header-test
make build
export SQ_CONFIG="$(mktemp -d)"
unset SQ_ML_DATA
```

The new binary is `dist/sq`. The `SQ_CONFIG` envar gives it an empty config, so that your own
settings don't change the results. Without `SQ_ML_DATA`, the tools download the public data instead
of using a copy on your machine.

Use this terminal for the rest of the tutorial.

## Step 2: see the model at work

Give `sq` a table that has a header:

```bash
printf 'country,2021,2022,2023\nFrance,67.8,68,68.2\nJapan,125.7,125.1,124.5\n' | ./dist/sq .data
```

```text
country  2021   2022   2023
France   67.8   68     68.2
Japan    125.7  125.1  124.5
```

Now give it two that don't. In the first, 2023 and 2024 are counts that only look like years:

```bash
printf 'North,2023,2024\nSouth,1230,670\nEast,876,532\nWest,1232,181\n' | ./dist/sq .data
printf 'Al,N/A\nBo,$5\nCy,$10\n' | ./dist/sq .data
```

```text
A      B     C
North  2023  2024
South  1230  670
East   876   532
West   1232  181
A   B
Al  N/A
Bo  $5
Cy  $10
```

`sq` names the columns `A`, `B` and `C`, and keeps the rows that start with `North` and `Al`.

Try a CSV file of your own too:

```bash
./dist/sq .data < ~/path/to/file.csv
```

## Step 3: train the model

The tools are in `tools/ml`, which has a Makefile of its own. Go there, and check that you have
everything:

```bash
cd tools/ml
make check
```

```text
 Checking dependencies

   ✔  Go 1.27.5
   ✔  Git 2.54.0
   ✔  uv 0.14.0
   ▲  Python packages aren't installed yet. Training installs them, or run: make deps
   ▲  The data isn't downloaded yet (410 MB). Training gets it, or run: make header-data

 ✔  Tooling check passed
```

The two warnings are fine: the next command takes care of both. Train the model:

```bash
make header-train
```

This takes just over 2 minutes, including the download. A progress bar or a spinner shows what it's
doing, and each step leaves a line when it's done:

1. It installs Python and the packages, builds the tools, and downloads the data from a
   [release of sq-bench](https://github.com/neilotoole/sq-bench/releases/tag/ml-header-data-v1). It
   checks each file against a checksum in [`header/data.json`](header/data.json).
2. It makes two copies of each of the 7,514 training files: one as it is, and one without its first
   three rows. The first has a header and the second doesn't, so the right answer is always known.
3. It makes more copies in which every word is a made-up one, in Latin, Arabic and Chinese
   characters. They teach the model not to depend on English words.
4. It trains nine models. Eight are only for measuring: each leaves out some publishers, and is
   tested on those. The ninth trains on everything, and is the one that `sq` gets.

It ends with the errors of the eight, and the files that it writes:

```text
   ✔  Trained 9 models  12s

   Errors on publishers that a model didn't train on
   104,469 copies with a header, and 104,469 without

   Words             Headers missed           Data read as header
   ─────────────────────────────────────────────────────────────────────
   Real words                   589   0.6%                    781   0.7%
   Made-up Latin              1,745   1.7%                    643   0.6%
   Made-up Arabic             1,163   1.1%                  1,564   1.5%
   Made-up Chinese            3,990   3.8%                  1,632   1.6%

   ✔  sq computes the same scores  14,894 copies, within 6e-07
   ✔  Wrote internal/headerdetect/model.json
   ✔  Wrote tools/ml/header/model-record.json

 ✔  The model is trained
    Compare it with the committed one: make header-eval
```

With real words, the models miss 589 of 104,469 headers, which is 0.6%. Made-up Chinese words are the
hardest, with 3.8% missed.

## Step 4: see whether the model changed

```bash
git diff --stat ../../internal/headerdetect/model.json
```

This lists the file, so your model differs from the one in the repository. That's expected: the rules
of `sq` decide a few more files than they did when that model was trained, so the model now learns from
slightly different examples. The next step shows whether the difference matters.

On the same machine, the same code and data give the same model. If you train again, the file doesn't
change.

## Step 5: measure the model

```bash
make header-eval
```

This takes about a minute and a half. It compares the model in the last commit (`HEAD`) with the one
that you have now (`working`), on files that training never uses. It prints a table for each of the
two test sets. This is the start of the first:

```text
   gittables-test  2,007 tables with a header, and 2,935 without

                                 Errors                  Headers missed          Data read as header
   Test                          HEAD  working  change   HEAD  working  change   HEAD  working  change
   ───────────────────────────────────────────────────────────────────────────────────────────────────
   Whole files                     80       85      +5     39       42      +3     41       43      +2
   Cut to 2 rows                  159      146     -13     62       46     -16     97      100      +3
```

To read it:

- **Errors** is the sum of the two kinds of mistakes. Fewer is better.
- **Change** compares your model with the committed one, for each kind. Fewer errors or the same
  number is green, and more is red.
- **Headers missed** is out of the tables with a header, and **Data read as header** is out of those
  without. Here, the committed model misses 39 of 2,007 headers, and yours misses 42.
- **Cut to 2 rows** is harder than **Whole files**, because there's only one row to compare the
  first one with.

For whole files, expect 85 errors against 80 in `gittables-test`, and 41 against 45 in `wiki-test`.
Your model is better on some tests and worse on others, so it's about as good. As a rule of thumb, that
holds as long as neither number is more than 25% higher. The line under the tables counts the tests
that got better and worse.

## Step 6: run the tests

The tests expect the exact scores of the committed model, so put that one back first. Then test the
code in `sq` that uses it, and the tools:

```bash
git restore ../../internal/headerdetect/model.json header/model-record.json
go -C ../.. test ./internal/headerdetect/ ./libsq/driver/ ./drivers/csv/
make test
```

Each line of the first should start with `ok`, and each test of the second with `✔`.

## Clean up

Close the terminal, or run `unset SQ_CONFIG`, to use your own `sq` settings again. Then you can
delete the `sq-header-test` directory. To keep it but free 500 MB, run `make clean`, which deletes the
files that training makes and keeps the download.

## Where to go next

You can now change the model and see what that does. The settings are at the top of
[`header/train.py`](header/train.py), and what the model looks at is in
[`features.go`](../../internal/headerdetect/features.go). Repeat steps 3 and 5 after a change: the
**change** column shows whether the model got better or worse.

For example, the model is made of 100 small decision trees. Set `max_iter` to 30 in `train.py`, and
it has only 30. That makes it worse: the errors on whole files go from 85 to 107 in `gittables-test`,
and from 41 to 215 in `wiki-test`. To undo it, run this from `tools/ml`:

```bash
git restore header/train.py ../../internal/headerdetect/model.json header/model-record.json
```

Before you open a pull request with a new model, read
[Train the model](README.md#train-the-model) and [Evaluate a model](README.md#evaluate-a-model).
They say which test to update and which results to include.
