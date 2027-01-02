"""Train the model that sq uses to detect a header row, and write internal/headerdetect/model.json.

Run it through `make header-train`, which installs the packages, builds the tool and downloads the data first.

Both copies of every file, with its header row and without its first three rows, are cut to the same
length, from 2 rows to 256, so that the model can't learn from the number of rows. The model also gets a
list of words that column names often have. Those words are English, as nearly all of the data is, so it
also trains on copies with every word replaced by a made-up one, in Latin letters, Arabic letters or
Chinese characters.

Go computes the rules and features (see main.go), so this only finds the weights.
"""
import gzip
import hashlib
import itertools
import json
import os
import shutil
import subprocess
import sys
import threading
import time
from collections import Counter, defaultdict
from concurrent.futures import ThreadPoolExecutor, as_completed
from contextlib import contextmanager
from dataclasses import dataclass
from pathlib import Path

import numpy as np
import sklearn
from sklearn.ensemble import HistGradientBoostingClassifier
from sklearn.model_selection import GroupKFold
from threadpoolctl import threadpool_limits

HERE = Path(__file__).resolve().parent
ML = HERE.parent
DATA = ML / ".data"
WORK = DATA / "work"
TOOL = WORK / "header"
TRAIN_FILE = DATA / "datagov-train.jsonl.gz"
MODEL = ML.parent.parent / "internal/headerdetect/model.json"
RECORD = HERE / "model-record.json"

LENGTHS = [2, 3, 4, 6, 11, 21, 51, 256]
FOLDS = 8
THRESHOLD = 0.5
# How much a copy with made-up words counts, when a copy with the real words counts for 1.
LANGUAGES = {"": 1, "latin": 0.07, "arabic": 0.04, "han": 0.04}
LANGUAGE_NAMES = {"latin": "Latin", "arabic": "Arabic", "han": "Chinese"}
MAX_NAMES, MIN_PUBLISHERS = 1000, 5
# The features that don't depend on the list of names, and those that do. See headerdetect.Features.
SHARED_FEATURES, NAME_FEATURES = 43, 4
TREES = dict(max_iter=400, max_leaf_nodes=8, learning_rate=0.08, min_samples_leaf=400, l2_regularization=1,
             early_stopping=False, random_state=0)


# The colors and the spinner of scripts/log.bash, so that this looks like the make target that runs it.
RED, GREEN, BLUE, WHITE, DIM, RESET = ("\033[%sm" % c for c in ("91", "92", "94", "97", "2", "0"))
COLOR = sys.stdout.isatty() and not os.environ.get("NO_COLOR") and os.environ.get("TERM") != "dumb"
INDENT = "   "


def paint(color, text):
    return color + text + RESET if COLOR else text


def success(message, detail=""):
    """Prints a line as log_indent log_success of log.bash does."""
    print("%s%s  %s%s" % (INDENT, paint(GREEN, "✔"), paint(DIM + GREEN, message),
                          detail and "  " + paint(DIM, detail)), flush=True)


@contextmanager
def step(doing, done, start=None):
    """Shows a spinner while the code inside runs, and then a line that says it's done, with the time it took.

    It gives the code a function that changes the message next to the spinner.
    """
    start = start or time.monotonic()
    message, finished = [doing], threading.Event()

    def spin():
        for frame in itertools.cycle("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"):
            print("\r\033[K%s%s  %s" % (INDENT, paint(BLUE, frame), paint(DIM, message[0])),
                  end="", file=sys.stderr, flush=True)
            if finished.wait(0.1):
                break
        print("\r\033[K", end="", file=sys.stderr, flush=True)

    thread = threading.Thread(target=spin, daemon=True)
    if sys.stderr.isatty():
        thread.start()
    try:
        yield lambda text: message.__setitem__(0, text)
    finally:
        finished.set()
        if thread.is_alive():
            thread.join()
    success(done, "%.0fs" % (time.monotonic() - start))


def print_errors(crossval):
    """Prints the errors of the models that each left out some publishers."""
    headers = crossval["real words"][0]
    print("\n%s%s" % (INDENT, paint(BLUE, "Errors on publishers that a model didn't train on")))
    print("%s%s\n" % (INDENT, paint(DIM, "{0:,} copies with a header, and {0:,} without".format(headers))))
    line = "%-18s%14s%7s%23s%7s"
    print(INDENT + paint(WHITE, line % ("Words", "Headers missed", "", "Data read as header", "")))
    print(INDENT + paint(DIM, "─" * len(line % ("", "", "", "", ""))))
    for language, (with_header, missed, without, read) in crossval.items():
        label = "Real words" if language == "real words" else "Made-up " + LANGUAGE_NAMES[language]
        row = line % (label, format(missed, ","), "{:.1%}".format(missed / with_header),
                      format(read, ","), "{:.1%}".format(read / without))
        print(INDENT + row)
    print(flush=True)


def tool(*args):
    subprocess.run([TOOL, *map(str, args)], check=True)


def read_jsonl(path):
    with open(path, encoding="utf-8") as fh:
        return [json.loads(line) for line in fh]


def name_words(samples, skip=()):
    """The words that most publishers have in their column names, and that at most as many have below them."""
    names, values = defaultdict(set), defaultdict(set)
    for s in samples:
        if s["group"] not in skip:
            for w in s["header"] or []:
                names[w].add(s["group"])
            for w in s["below"] or []:
                values[w].add(s["group"])
    score = {w: len(g) ** 2 / (len(g) + len(values[w])) for w, g in names.items()
             if len(w) > 1 and len(g) >= max(MIN_PUBLISHERS, len(values[w]))}
    return sorted(score, key=lambda w: (-score[w], w))[:MAX_NAMES]


def pairs(rows):
    """Which rows are of a file whose two copies both have all the rows that they were cut to."""
    titles = {r["id"] for r in rows if r.get("title")}
    full = Counter((r["id"], r["view"], r["limit"]) for r in rows
                   if r["rows"] == r["limit"] and r["id"] not in titles)
    return np.array([full[r["id"], r["view"], r["limit"]] == 2 and r["rows"] == r["limit"] for r in rows])


def columns(names):
    """The features of a model that uses list number `names`."""
    first = SHARED_FEATURES + NAME_FEATURES * names
    return [*range(SHARED_FEATURES), *range(first, first + NAME_FEATURES)]


class Trees:
    def fit(self, x, y, weight):
        self.model = HistGradientBoostingClassifier(**TREES).fit(x, y, sample_weight=weight)
        return self

    def predict(self, x):
        return self.model.predict_proba(x)[:, 1]

    def export(self):
        trees = []
        for (tree,) in self.model._predictors:
            trees.append([dict(v=float("%.6g" % n["value"])) if n["is_leaf"] else
                          dict(f=int(n["feature_idx"]), t=float(n["num_threshold"]), l=int(n["left"]),
                               r=int(n["right"])) for n in tree.nodes])
        return dict(bias=float(self.model._baseline_prediction.item()), trees=trees)


@dataclass
class Copies:
    cases: list
    x: np.ndarray
    truth: np.ndarray
    weight: np.ndarray
    asks: np.ndarray    # the model decides

    def publisher_in(self, groups):
        return np.array([r["group"] in groups for r in self.cases])


def load(language, lists):
    """Every copy of the files to train on, with the features for every list of names."""
    out = WORK / ("cases%s.jsonl" % (language and "-" + language))
    start = time.monotonic()
    tool("features", "-names", ",".join(map(str, lists)), "-limits", ",".join(map(str, LENGTHS)),
         *(["-disguise", language] if language else []), TRAIN_FILE, out)
    words = "made-up %s words" % LANGUAGE_NAMES[language] if language else "real words"
    with step("Loading the features", "Computed the features of copies with " + words, start):
        return read_copies(out, lists)


def read_copies(path, lists):
    """What the command features wrote to path."""
    rows = read_jsonl(path)
    table = np.memmap(str(path) + ".f32", np.float32, "r").reshape(
        len(rows), SHARED_FEATURES + NAME_FEATURES * len(lists))
    use = pairs(rows)
    cases = [r for r, u in zip(rows, use, strict=True) if u]
    files = defaultdict(set)
    for r in cases:
        files[r["group"]].add(r["id"])
    # A few publishers have most of the files, often much alike, so each file of theirs counts for less.
    return Copies(cases, np.array(table[use]), np.array([r["header"] for r in cases]),
                  np.array([len(files[r["group"]]) ** -0.5 for r in cases]),
                  np.array([r["rule"] == "model" for r in cases]))


def errors(copies, answers):
    """[headers, headers missed, data, data read as a header]"""
    truth = copies.truth
    return [int(truth.sum()), int((truth & ~answers).sum()), int((~truth).sum()), int((~truth & answers).sum())]


def check_scores(model, final, copies, lists):
    """sq must compute the same scores with the model file as the code that trained it."""
    out = WORK / "scores.jsonl"
    tool("scores", "-model", model, "-limits", ",".join(map(str, LENGTHS)), TRAIN_FILE, out)
    keys = [(r["id"], r["view"], r["copy"], r["limit"]) for r, a in zip(copies.cases, copies.asks, strict=True) if a]
    want = dict(zip(keys, final.predict(copies.x[copies.asks][:, columns(lists - 1)]), strict=True))
    off = [abs(want[k] - r["score"]) for r in read_jsonl(out)
           if (k := (r["id"], r["view"], r["copy"], r["limit"])) in want]
    if not off or max(off) > 1e-3:
        raise SystemExit("%s%s  %s" % (INDENT, paint(RED, "🅇"), paint(
            DIM + RED, "The scores that sq computes differ from those in training")))
    success("sq computes the same scores", "{:,} copies, within {:.1g}".format(len(off), max(off)))


def main():
    WORK.mkdir(parents=True, exist_ok=True)
    start = time.monotonic()
    tool("words", TRAIN_FILE, WORK / "words.jsonl")
    samples = read_jsonl(WORK / "words.jsonl")
    groups = np.array([s["group"] for s in samples])
    folds = [set(groups[test]) for _, test in
             GroupKFold(FOLDS, shuffle=True, random_state=1).split(samples, groups=groups)]
    # A model is measured on publishers that it knows nothing about, so its words can't come from them either.
    with step("Choosing the column name words", "Chose the column name words", start):
        names = [name_words(samples, skip=fold) for fold in folds] + [name_words(samples)]
    lists = [WORK / ("names-%d.txt" % i) for i in range(len(names))]
    for path, words in zip(lists, names, strict=True):
        path.write_text("\n".join(words) + "\n", encoding="utf-8")

    sets = {language: load(language, lists) for language in LANGUAGES}
    if untested := {r["group"] for d in sets.values() for r in d.cases}.difference(*folds):
        raise SystemExit("No model is tested on these publishers: %s" % ", ".join(sorted(untested)))

    def fit(names_list, skip=None):
        """Trains on all publishers, except for those in the fold to skip."""
        x, truth, weight = [], [], []
        for language, d in sets.items():
            use = d.asks if skip is None else d.asks & ~d.publisher_in(folds[skip])
            x.append(d.x[use][:, columns(names_list)])
            truth.append(d.truth[use])
            weight.append(d.weight[use] * LANGUAGES[language])
        weight = np.concatenate(weight)
        return Trees().fit(np.concatenate(x), np.concatenate(truth), weight / weight.mean())

    def fit_fold(i):
        """Trains a model to measure, which skips fold i, or the one for sq, which is number FOLDS."""
        # A few threads per model is much faster than all of them for one model at a time.
        with threadpool_limits(max(1, (os.cpu_count() or 1) // (FOLDS + 1)), "openmp"):
            return fit(i, skip=i if i < FOLDS else None)

    with (step("Training %d models" % (FOLDS + 1), "Trained %d models" % (FOLDS + 1)) as say,
          ThreadPoolExecutor(FOLDS + 1) as pool):
        jobs = [pool.submit(fit_fold, i) for i in range(FOLDS + 1)]
        for n, _ in enumerate(as_completed(jobs), 1):
            say("Training %d models, %d done" % (FOLDS + 1, n))
        *models, final = [job.result() for job in jobs]

    crossval = {}
    for language, d in sets.items():
        p = np.array([r["rules"] for r in d.cases], float)
        for i, fold in enumerate(folds):
            test = d.asks & d.publisher_in(fold)
            p[test] = models[i].predict(d.x[test][:, columns(i)])
        crossval[language or "real words"] = errors(d, p >= THRESHOLD)
    print_errors(crossval)

    # The model in sq stays as it is until the new one passes the check.
    new_model, new_record = WORK / MODEL.name, WORK / RECORD.name
    new_model.write_text(json.dumps(dict(threshold=THRESHOLD, names=names[-1], **final.export()),
                                    separators=(",", ":")) + "\n", encoding="utf-8")
    check_scores(new_model, final, sets[""], len(lists))
    with gzip.open(TRAIN_FILE) as fh:
        files = sum(1 for _ in fh)
    new_record.write_text(json.dumps(dict(
        data={TRAIN_FILE.name: hashlib.sha256(TRAIN_FILE.read_bytes()).hexdigest()},
        files=files, publishers=len(set(groups)),
        settings=dict(lengths=LENGTHS, folds=FOLDS, threshold=THRESHOLD, languages=LANGUAGES,
                      max_names=MAX_NAMES, min_publishers=MIN_PUBLISHERS, trees=TREES),
        packages={"numpy": np.__version__, "scikit-learn": sklearn.__version__},
        crossval_columns=["headers", "headers missed", "data", "data read as a header"],
        crossval=crossval), indent=2) + "\n", encoding="utf-8")
    root = ML.parent.parent
    for new, path in ((new_model, MODEL), (new_record, RECORD)):
        shutil.move(new, path)
        success("Wrote %s" % path.relative_to(root))


if __name__ == "__main__":
    main()
