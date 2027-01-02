# How the header model works

`sq` reads the first rows of a CSV, TSV or Excel file and decides whether the first one holds column
names or data. This page follows one small file through that decision, and then shows how the model
learned to make it. You don't need to know anything about machine learning.

To train the model yourself, follow the [tutorial](TUTORIAL.md). For the commands and the data, see
the [README](README.md).

## The problem

Here are two files. The second is the first one without its first row:

```text
name,city,age          Alice,Paris,34
Alice,Paris,34         Bob,Oslo,27
Bob,Oslo,27            Carol,Rome,45
Carol,Rome,45          Dan,Lima,51
Dan,Lima,51
```

You see at once that `name,city,age` are column names, because you know what the words mean. A
program only sees text. If it guesses wrong, either the names end up as a row of data, or the first
row of data is lost to the column names.

Hand-written rules get most files right, but not the ones where nothing stands out. So `sq` uses
rules for the cases that are clear, and a **model** for the rest. A model is a calculation whose
numbers weren't picked by a person. They were worked out from examples.

## The five steps

Every file goes through the same steps:

1. [Read](#step-1-read-the-first-rows) the first rows.
2. [Rules](#step-2-let-the-rules-settle-the-clear-cases) settle the clear cases.
3. [Measure](#step-3-measure-the-table) the table, which gives 47 numbers.
4. [Trees](#step-4-ask-the-trees) turn those into 400 small votes.
5. [Score](#step-5-add-up-the-votes) the votes, and decide.

It all happens in plain Go inside `sq`. Loading the model takes about a millisecond, and a typical
file well under one. Nothing is sent over the network, and nothing is random: the same rows always
get the same answer.

### Step 1: read the first rows

![Step 1. The file people.csv goes in, and a table of text values comes out. The first row, name, city, age, is highlighted.](images/header-1-read.svg)

`sq` reads up to 256 rows, which you can change with `ingest.sample-size`. At this point every value
is text, even `34`.

### Step 2: let the rules settle the clear cases

![Step 2. Rules answer header, data, or not sure. Row numbers under a blank name, three or more years in a row, two or more percentages or dates over numbers, and numbers such as 1, 2, 3 next to a name that's clear mean a header. Nothing below the first row, a date, email or URL in a table of text, and a null marker mean data. Everything else goes to the model.](images/header-2-rules.svg)

Some first rows leave no doubt. An email address is hardly ever a column name, and a blank name
above `0, 1, 2, 3` is how pandas and R write row numbers. A rule answers those, and the model is
never asked.

No rule applies to `people.csv`, so it goes on to the model. The rules do pass on a hint: `age` is a
word above a column of numbers, so the first row has a value that doesn't fit its column.

The rules are in [`rules.go`](../../internal/headerdetect/rules.go).

### Step 3: measure the table

![Step 3. The table goes in, and 47 numbers come out, in five groups: 12 about the first row, 12 about how it differs from the rows below, 14 about how each value fits its column, 5 about what the rules noticed, and 4 about known words.](images/header-3-measure.svg)

The model can't read a table. It works on numbers, so `sq` asks 47 fixed questions about the table
and writes down each answer as a number. In machine learning, such a number is called a **feature**.

These are a few of the 47, for the two files above:

| Question                                              | `people.csv` | Without its first row |
| ----------------------------------------------------- | ------------ | --------------------- |
| How many of its values start with a lowercase letter? | 1.00         | 0.00                  |
| How many of its characters are digits?                | 0.00         | 0.33                  |
| How many values have the same pattern as those below? | 0.00         | 1.00                  |
| How many are words that column names often have?      | 1.00         | 0.00                  |

Each is about the first row, and most are a share from 0 (none) to 1 (all). A **pattern** is the
shape of a value: both `Alice` and `Carol` are a capital followed by small letters, and `name`
isn't.

The last question uses a list of 1,000 words, such as `name`, `id` and `date`, that come from the
column names of the training files.

The model never sees the values themselves, or how many rows there are. All it can go by is how the
first row differs from the rest. The measurements are in
[`features.go`](../../internal/headerdetect/features.go).

### Step 4: ask the trees

![Step 4. The first tree of 400. It asks whether the first row has the same pattern as the values below: no. Whether it has the same words: no. Whether the rules saw an odd name: no. That ends at plus 0.14, a small vote for a header.](images/header-4-trees.svg)

A **decision tree** is a short list of yes-or-no questions, where each answer leads to the next
question. It's like a flowchart. Each question compares one of the 47 numbers with a limit. At the
end of every path is a number: above zero is a vote for a header, and below zero is a vote for data.

The picture is the first tree in `sq`, drawn from the model file. The blue line is the way that
`people.csv` goes through it:

1. Do the values in the first row have the same pattern as the values below them? `name`, `city` and
   `age` don't: **no**.
2. Do they have words that also appear below them? **No**.
3. Did the rules see something odd for a name, such as a blank or a number, above a table of text?
   **No**.

It ends at +0.14, a small vote for a header. Without its first row, the file goes the other way at
the first question, because `Alice` looks like `Bob`. It ends at -0.18, a small vote for data.

One tree asks at most a few questions, so it's often wrong. That's why there are 400. Each has 8
ends, and each looks at the table in its own way. Their votes are small, so that no single tree can
decide.

### Step 5: add up the votes

![Step 5. A line from 0, surely data, to 1, surely a header, with the cutoff at 0.5. The file people.csv scores 0.999, so it has a header. Without its first row it scores 0.002, so it's data.](images/header-5-score.svg)

`sq` adds up the 400 votes. This is how the sum grows for the two files:

| Trees counted | `people.csv`: sum | Score | Without its first row: sum | Score |
| ------------- | ----------------- | ----- | -------------------------- | ----- |
| 1             | 0.36              | 0.59  | 0.05                       | 0.51  |
| 10            | 1.28              | 0.78  | -1.08                      | 0.25  |
| 50            | 3.70              | 0.98  | -3.43                      | 0.03  |
| 100           | 5.59              | 0.996 | -4.95                      | 0.007 |
| 200           | 6.45              | 0.998 | -5.49                      | 0.004 |
| 400           | 7.35              | 0.999 | -6.07                      | 0.002 |

The sum can be any number, so the last step squeezes it into a **score** between 0 and 1. A sum of
zero becomes 0.5, a large sum gets close to 1, and a very negative one gets close to 0. Read the
score as how sure the model is that there's a header. At 0.5 or more, `sq` says header.

The sum starts at 0.22, not at zero. That number belongs to the model too: it's the answer before
any tree has voted.

## Where the model can go wrong

The hard case is a table where every column is text, with only a few rows. Then no value stands out,
and there's little to compare the first row with. This file has a header, but `sq` reads it as data:

```text
Vorname,Stadt,Beruf
Hans,Berlin,Lehrer
Eva,Bonn,Ärztin
Karl,Hamburg,Koch
```

The names start with a capital like everything below them, and the model's 1,000 words are English.
Its score is 0.08, so the model is quite sure, and wrong. To overrule `sq`, set `--ingest.header` or
`--ingest.header=false`.

## How the model learned

No one wrote the questions in the trees. A program found them, from examples where the right answer
is known. That's what **training** means.

![How the model learns, in five stages: collect 7,514 public CSV files, copy each with and without its header, disguise the words, grow 400 trees in turn, and test on unseen files. The bars show the mistakes going down as trees are added: 2,764 with 10 trees, 1,906 with 30, 1,271 with 100, 1,223 with 200 and 1,111 with 400.](images/header-training.svg)

1. **Collect.** The examples are 7,514 CSV files from [Data.gov](https://catalog.data.gov), where US
   federal, state and local governments publish their data.
2. **Copy.** Each file is used twice: as it is, and without its first three rows. The first copy has
   a header and the second doesn't, so the right answer is always known, and nobody has to label the
   files. Both copies are then cut to the same length, from 2 rows to 256. Otherwise the model could
   cheat, and learn that the shorter copy is the one without a header.
3. **Disguise.** The files are nearly all in English. So the model also trains on copies in which
   every word is replaced by a made-up one, in Latin, Arabic or Chinese characters. They teach it to
   look at the shape of a table, and not only at words that it knows. They count for less than the
   real files.
4. **Grow.** The trees are made one after the other. The first one finds the questions that best
   separate headers from data. It still gets many copies wrong, so the second tree is made to
   correct the first, the third to correct the first two, and so on. This is called **gradient
   boosting**. Each tree may correct only a small part of what's left, which makes the result
   steadier.
5. **Test.** A model can learn its examples by heart and still fail on new files. That's called
   **overfitting**. So the model is always tested on files that it didn't learn from.

### How it's tested

There are two tests, and neither uses a file that the tested model has seen:

- **While training.** The publishers are split into 8 groups. Eight extra models are trained, each
  without one of the groups, and each is tested on the group that it missed. This is
  **cross-validation**. Files from one publisher look alike, so a whole publisher is kept out, not
  single files.
- **After training.** `make header-eval` runs the model on two other collections, Wiki and
  GitTables, which are never used for training.

Both count the two mistakes: **headers missed**, and **data read as header**.

### The settings

A few numbers are picked by a person, by trying several and comparing the mistakes on publishers
that a model didn't train on. They're at the top of [`header/train.py`](header/train.py).

| Setting            | Value        | What it does                                                               |
| ------------------ | ------------ | -------------------------------------------------------------------------- |
| `max_iter`         | 400          | How many trees there are. More trees can learn more, and take more space.  |
| `max_leaf_nodes`   | 8            | How many ends a tree can have, which limits its questions.                 |
| `learning_rate`    | 0.08         | How much of the remaining mistakes one tree may correct.                   |
| `min_samples_leaf` | 400          | The fewest examples that an end must have, so that none is about one file. |
| `LANGUAGES`        | 0.04 to 0.07 | How much a copy with made-up words counts, next to 1 for the real one.     |

The settings also have to keep the header tests of `sq` passing. Those have tiny tables with an
obvious answer, which are rare among the examples.

## What ends up in `sq`

Training writes one file, [`model.json`](../../internal/headerdetect/model.json). It's 184 KB, and
it's built into the `sq` binary. It has:

- `names`: the 1,000 words that column names often have
- `bias`: where the sum starts
- `trees`: the 400 trees, with the question or the number at each point
- `threshold`: the score from which `sq` says header, 0.5

[`model.go`](../../internal/headerdetect/model.go) reads that file and walks through the trees. It's
about 100 lines, and it's all that `sq` needs to use the model. Python is only needed for training.

## Words used on this page

| Word              | What it means                                                                           |
| ----------------- | --------------------------------------------------------------------------------------- |
| Model             | A calculation whose numbers were worked out from examples.                              |
| Feature           | One of the 47 numbers that describe a table.                                            |
| Decision tree     | A few yes-or-no questions that lead to a number.                                        |
| Gradient boosting | Making trees one after the other, each to correct the ones before it.                   |
| Score             | How sure the model is that there's a header, from 0 to 1.                               |
| Threshold         | The score from which the answer is "header".                                            |
| Training          | Working out the model's numbers from examples.                                          |
| Overfitting       | Learning the examples by heart, and failing on new files.                               |
| Cross-validation  | Testing on a part of the examples that was left out of training, for each part in turn. |
