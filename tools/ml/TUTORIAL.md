# Model training tutorial

In this tutorial you train the model that `sq` uses to detect a header row, starting from a fresh
clone and public data. At the end you have the same model as the one in `sq`, and you know how to
measure it. You don't need to know anything about machine learning.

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
- about 2 GB of free disk space, and a connection that can download 410 MB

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

Run the rest of the tutorial in this terminal and this directory.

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

```bash
make ml-header-train
```

This took a little over 2 minutes, including the download. A progress bar or a spinner shows each
step:

1. It installs Python and the packages, and downloads the data from a
   [release of sq-bench](https://github.com/neilotoole/sq-bench/releases/tag/ml-header-data-v1). It
   checks each file against a checksum in [`header/data.json`](header/data.json).
2. It makes two copies of each of the 7,514 training files: one as it is, and one without its first
   three rows. The first has a header and the second doesn't, so the right answer is always known.
3. It makes more copies in which every word is a made-up one, in Latin, Arabic and Chinese
   characters. They teach the model not to depend on English words.
4. It trains nine models. Eight are only for measuring: each leaves out some publishers, and is
   tested on those. The ninth trains on everything, and is the one that `sq` gets.

It ends with the errors of the eight:

```text
Errors on publishers that a model wasn't trained on, of 104,469 copies with a header and as many without:

Words                   Headers missed     Data read as header
real words                         597                     776
made-up, latin                   1,699                     641
made-up, arabic                  1,160                   1,508
made-up, han                     3,921                   1,633

sq computes the same scores on 14995 copies, within 2e-07
Wrote internal/headerdetect/model.json and tools/ml/header/model-record.json
Next: run `make ml-header-eval` to compare it with the committed model.
```

With real words, the models missed 597 of 104,469 headers, which is 0.6%. Made-up Chinese words
(`han`) are the hardest, with 3.8% missed.

## Step 4: check that you got the same model

```bash
git diff --stat internal/headerdetect/model.json
```

If this prints nothing, your model is the same as the one in the repository, byte for byte.

If it lists the file, your model differs. On another kind of machine, the last digits may. The next
step shows whether that matters.

## Step 5: measure the model

```bash
make ml-header-eval
```

This took about a minute and a half. It compares the model in the last commit (`HEAD`) with the one
that you just trained (`working`), on files that were never used for training. It prints a table for
each of the two test sets. This is the start of the first:

```text
gittables-test

                                     Errors                    Headers missed           Data read as header
Test                                 HEAD  working  change     HEAD  working     of     HEAD  working     of
Whole files                            80       80    same       39       39  2,007       41       41  2,935
Cut to 2 rows                         159      159    same       62       62  1,989       97       97  2,915
```

To read it:

- **Errors** is the sum of the two kinds of mistakes, and **change** compares the two models. Fewer
  is better.
- **Of** is how many tables the model could have made that mistake on. Here, it missed 39 of 2,007
  headers.
- **Cut to 2 rows** is harder than **Whole files**, because there's only one row to compare the
  first one with.

Every row should say `same`. For whole files, expect 80 errors in `gittables-test` and 45 in
`wiki-test`. If your model differs, it's about as good as long as neither is more than 25% higher.

## Step 6: run the tests

```bash
go test ./internal/headerdetect/ ./libsq/driver/ ./drivers/csv/
make ml-test
```

Each line should start with `ok`. One of these tests, `TestScore`, checks the exact scores of the
model in the repository, so it can fail if your model differs.

## Clean up

To put back the committed model, if yours differs:

```bash
git restore internal/headerdetect/model.json tools/ml/header/model-record.json
```

Close the terminal, or run `unset SQ_CONFIG`, to use your own `sq` settings again. Then you can
delete the `sq-header-test` directory.

## Where to go next

You can now change the model and see what that does. The settings are at the top of
[`header/train.py`](header/train.py), and what the model looks at is in
[`features.go`](../../internal/headerdetect/features.go). Repeat steps 3 and 5 after a change: the
**change** column shows whether the model got better or worse.

For example, the model is made of 100 small decision trees. Set `max_iter` to 30 in `train.py`, and
it has only 30. That makes it worse: the errors on whole files go from 80 to 98 in `gittables-test`,
and from 45 to 166 in `wiki-test`. To undo it, run:

```bash
git restore tools/ml/header/train.py internal/headerdetect/model.json tools/ml/header/model-record.json
```

Before you open a pull request with a new model, read
[Train the model](README.md#train-the-model) and [Evaluate a model](README.md#evaluate-a-model).
They say which test to update and which results to include.
