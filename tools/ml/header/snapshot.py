"""Build a new snapshot of the training data from samples and a list of the files that may be published.

    uv run python header/snapshot.py SAMPLES.jsonl.gz FILES.csv OUT_DIR

SAMPLES has one line of JSON per CSV file, with its first 260 rows: id, group (the publisher), text, and cut,
the byte offset after the first three rows. FILES.csv is the data list: id, publisher, url and license of
every file that may be published. Only those files are kept. Put their names and checksums, which this
prints, in data.json.
"""
import csv
import gzip
import hashlib
import json
import sys
from pathlib import Path


def main():
    if len(sys.argv) != 4:
        sys.exit(__doc__)
    samples, files, out = Path(sys.argv[1]), Path(sys.argv[2]), Path(sys.argv[3])
    with open(files, newline="", encoding="utf-8") as fh:
        columns, *rows = csv.reader(fh)
    id_column, license_column = columns.index("id"), columns.index("license")
    listed = {r[id_column] for r in rows if r[license_column]}
    out.mkdir(parents=True, exist_ok=True)
    train, data_list = out / "datagov-train.jsonl.gz", out / "datagov-train-files.csv"

    kept = set()
    # No name and no time in the gzip header, so that the same files give the same checksum.
    with gzip.open(samples, "rt", encoding="utf-8") as src, open(train, "wb") as raw, \
            gzip.GzipFile("", "wb", 9, raw, mtime=0) as dst:
        for line in src:
            sample_id = json.loads(line)["id"]
            if sample_id in listed:
                dst.write(line.encode())
                kept.add(sample_id)
    if listed - kept:
        print("%d files in the list have no sample" % len(listed - kept))
    # Only the files that are in the snapshot.
    with open(data_list, "w", newline="", encoding="utf-8") as fh:
        csv.writer(fh, lineterminator="\n").writerows([columns, *(r for r in rows if r[id_column] in kept)])

    print("%d files" % len(kept))
    for path in (train, data_list):
        print("%s  %s" % (hashlib.sha256(path.read_bytes()).hexdigest(), path.name))


if __name__ == "__main__":
    main()
