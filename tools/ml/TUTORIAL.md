# Model training tutorial

In this tutorial you train the model that `sq` uses to detect a header row, starting from a fresh
clone and public data. At the end you have a model that's as good as the one in `sq`, and you know how
to measure it. You don't need to know anything about machine learning.

It takes about 10 minutes, most of it waiting. The times and output here are from an Apple Silicon
Mac. To learn what happens inside the model, read [How the header model works](ARCHITECTURE.md). For
the details of each tool, see the [README](README.md).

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

This takes about 2 and a half minutes, plus the download. A progress bar or a spinner shows what it's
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
   ✔  Trained 9 models  46s

   Errors on publishers that a model didn't train on
   104,469 copies with a header, and 104,469 without

   Words             Headers missed           Data read as header
   ─────────────────────────────────────────────────────────────────────
   Real words                   554   0.5%                    557   0.5%
   Made-up Latin              1,771   1.7%                    439   0.4%
   Made-up Arabic             1,131   1.1%                  1,809   1.7%
   Made-up Chinese            2,380   2.3%                  2,053   2.0%

   ✔  sq computes the same scores  14,886 copies, within 4e-07
   ✔  Wrote internal/headerdetect/model.json
   ✔  Wrote tools/ml/header/model-record.json

 ✔  The model is trained
    Compare it with the committed one: make header-eval
```

With real words, the models miss 554 of 104,469 headers, which is 0.5%. Made-up Chinese words are the
hardest, with 2.3% missed.

## Step 4: see whether the model changed

```bash
git diff --stat ../../internal/headerdetect/model.json
```

On an Apple Silicon Mac, this prints nothing: you trained the same model as the one in the repository,
byte for byte. The same code and data give the same model every time.

If it lists the file, your machine may have rounded the last digits differently. The next step shows
whether the difference matters.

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
   Whole files                     70       70    same     35       35    same     35       35    same
   Cut to 2 rows                  104      104    same     35       35    same     69       69    same
```

To read it:

- **Errors** is the sum of the two kinds of mistakes. Fewer is better.
- **Change** compares your model with the committed one, for each kind. Fewer errors or the same
  number is green, and more is red.
- **Headers missed** is out of the tables with a header, and **Data read as header** is out of those
  without. Here, both models miss 35 of 2,007 headers.
- **Cut to 2 rows** is harder than **Whole files**, because there's only one row to compare the
  first one with.

For whole files, expect 70 errors in `gittables-test` and 27 in `wiki-test`, and no change anywhere,
because the two models are the same. The table is useful once you change something, which you do at
the end of this tutorial.

## Step 6: run the tests

Test the code in `sq` that uses the model, and the tools:

```bash
go -C ../.. test ./internal/headerdetect/ ./libsq/driver/ ./drivers/csv/
make test
```

Each line of the first should start with `ok`, and each test of the second with `✔`. One of them
checks the exact scores of the committed model, so it fails if your model differs.

## Clean up

Close the terminal, or run `unset SQ_CONFIG`, to use your own `sq` settings again. Then you can
delete the `sq-header-test` directory. To keep it but free 500 MB, run `make clean`, which deletes the
files that training makes and keeps the download.

## Where to go next

You can now change the model and see what that does. The settings are at the top of
[`header/train.py`](header/train.py). Repeat steps 3 and 5 after a change: the **change** column shows
whether the model got better or worse.

What the model looks at is in [`features.go`](../../internal/headerdetect/features.go). Before you
change that, save the numbers of errors, as [Evaluate a model](README.md#evaluate-a-model) explains.
The model in the last commit can't be measured with other features than those that it learned.

For example, the model is made of 400 small decision trees. Set `max_iter` to 30 in `train.py`, and
it has only 30. That makes it worse: the errors on whole files go from 70 to 107 in `gittables-test`,
and from 27 to 207 in `wiki-test`. To undo it, run this from `tools/ml`:

```bash
git restore header/train.py ../../internal/headerdetect/model.json header/model-record.json
```

Before you open a pull request with a new model, read
[Train the model](README.md#train-the-model) and [Evaluate a model](README.md#evaluate-a-model).
They say which test to update and which results to include.
