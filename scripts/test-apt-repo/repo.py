#!/usr/bin/env python3
"""A local stand-in for our apt repo, for scripts/test-install-sh.sh.

It answers as https://pkg.sq.io/apt/, and as https://apt.fury.io/neilotoole/, the
address that install.sh used before v0.62.0. It's signed with its own key. So an
unmodified install.sh, old or new, installs from it. Nothing is uploaded.

The sqio package gets its name, Conflicts and Replaces from .goreleaser.yml, and
the empty sq package is built by scripts/build-apt-sq.sh, so the tests use the
fields that we publish. sqio's files come from OLD_DEB, except that the sq binary
is a stub that prints its version.

Usage: repo.py [STATE]

The repo has these states. It starts in STATE, or else old, and GET /state/NAME
switches to another:

  old    sq OLD_VERSION, our last .deb with that name, and sqio 0.0.1, the empty
         package that reserved the new name
  gap    plus sqio 0.63.0, before we publish the empty sq
  new    plus the empty sq, and without sqio 0.0.1
  later  plus sqio 0.64.0
"""

import datetime
import gzip
import hashlib
import http.server
import os
import pathlib
import shutil
import ssl
import subprocess
import sys
import urllib.parse

import yaml

HOSTS = ["pkg.sq.io", "apt.fury.io"]
ROOT = pathlib.Path("/srv")
SQ = pathlib.Path("/sq")
OUT = pathlib.Path("/out")
OLD_DEB = pathlib.Path("/old.deb")
NEW_VERSION, LATER_VERSION = "0.63.0", "0.64.0"

current = sys.argv[1] if len(sys.argv) > 1 else "old"


def run(*args, **kwargs):
    return subprocess.run(args, check=True, stdout=subprocess.PIPE, text=True, **kwargs).stdout


def build_sqio(version):
    """Build the .deb for version, as GoReleaser would name it."""
    with open(SQ / ".goreleaser.yml") as f:
        fields = yaml.safe_load(f)["nfpms"][0]["overrides"]["deb"]
    tree = pathlib.Path("/tmp/tree")
    shutil.rmtree(tree, ignore_errors=True)
    run("dpkg-deb", "-R", str(OLD_DEB), str(tree))
    (tree / "usr/bin/sq").write_text(f"#!/bin/sh\necho sq v{version}\n")

    control = tree / "DEBIAN/control"
    lines = []
    for line in control.read_text().splitlines():
        if line.startswith("Package:"):
            line = f"Package: {fields['package_name']}"
        elif line.startswith("Version:"):
            line = f"Version: {version}"
        elif line.startswith("Installed-Size:"):
            continue
        elif line.startswith("Description:"):
            lines.append("Conflicts: " + ", ".join(fields["conflicts"]))
            lines.append("Replaces: " + ", ".join(fields["replaces"]))
        lines.append(line)
    control.write_text("\n".join(lines) + "\n")
    (tree / "DEBIAN/md5sums").unlink(missing_ok=True)

    deb = ROOT / f"{fields['package_name']}_{version}.deb"
    run("dpkg-deb", "--root-owner-group", "-Zgzip", "-b", str(tree), str(deb))
    return deb


def build_placeholder():
    """Build sqio 0.0.1, like the package that reserved the name on Gemfury."""
    tree = pathlib.Path("/tmp/placeholder")
    (tree / "DEBIAN").mkdir(parents=True)
    (tree / "DEBIAN/control").write_text(
        "Package: sqio\nVersion: 0.0.1\nArchitecture: all\n"
        "Maintainer: Test <test@example.com>\nHomepage: https://sq.io\nDescription: placeholder\n")
    deb = ROOT / "sqio_0.0.1.deb"
    run("dpkg-deb", "--root-owner-group", "-Zgzip", "-b", str(tree), str(deb))
    return deb


def build_state(name, debs, age_minutes):
    """Write the index for a state, with the layout that Gemfury uses."""
    arch = run("dpkg", "--print-architecture").strip()
    root = ROOT / name / "neilotoole"
    dist = root / "dists/*"
    index = dist / f"*/binary-{arch}"
    index.mkdir(parents=True)
    (root / "files").mkdir()

    stanzas = []
    for deb in debs:
        (root / "files" / deb.name).symlink_to(deb)
        stanzas.append(
            run("dpkg-deb", "-f", str(deb))
            + f"Size: {deb.stat().st_size}\n"
            + f"SHA256: {hashlib.sha256(deb.read_bytes()).hexdigest()}\n"
            + f"Filename: files/{deb.name}\n"
        )
    packages = "\n".join(stanzas).encode()
    (index / "Packages").write_bytes(packages)
    (index / "Packages.gz").write_bytes(gzip.compress(packages))

    # Each state is newer than the one before it. apt ignores an older index.
    date = datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(minutes=age_minutes)
    release = [
        "Origin: neilotoole_apt_fury_io",
        "Label: neilotoole_apt_fury_io",
        f"Architectures: {arch} all",
        "Components: *",
        "Codename: *",
        date.strftime("Date: %a, %d %b %Y %H:%M:%S +0000"),
        "SHA256:",
    ]
    for f in ("Packages", "Packages.gz"):
        data = (index / f).read_bytes()
        release.append(f" {hashlib.sha256(data).hexdigest()} {len(data)} */binary-{arch}/{f}")
    run("gpg", "--batch", "--clearsign", "-o", str(dist / "InRelease"), input="\n".join(release) + "\n")
    shutil.copy(ROOT / "gpg.key", root / "gpg.key")


def make_certs():
    """Make a CA, which the test container trusts, and a certificate for HOSTS."""
    os.chdir("/tmp")
    run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2", "-subj", "/CN=sq test CA",
        "-keyout", "ca.key", "-out", "ca.crt", stderr=subprocess.DEVNULL)
    run("openssl", "req", "-newkey", "rsa:2048", "-nodes", "-subj", f"/CN={HOSTS[0]}",
        "-keyout", "tls.key", "-out", "tls.csr", stderr=subprocess.DEVNULL)
    pathlib.Path("ext").write_text("subjectAltName=" + ",".join(f"DNS:{h}" for h in HOSTS) + "\n")
    run("openssl", "x509", "-req", "-in", "tls.csr", "-CA", "ca.crt", "-CAkey", "ca.key", "-CAcreateserial",
        "-days", "2", "-extfile", "ext", "-out", "tls.crt", stderr=subprocess.DEVNULL)


class Handler(http.server.SimpleHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_GET(self):
        global current
        if self.path.startswith("/state/"):
            name = self.path.removeprefix("/state/")
            if not (ROOT / name / "neilotoole").is_dir():
                self.send_error(404)
                return
            current = name
            self.send_response(200)
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        # Files that change with the state can have the same modification time.
        del self.headers["If-Modified-Since"]
        super().do_GET()

    def translate_path(self, path):
        path = urllib.parse.unquote(urllib.parse.urlsplit(path).path)
        if path.startswith("/apt/"):
            path = "/neilotoole/" + path.removeprefix("/apt/")
        return str(ROOT / current / os.path.normpath("/" + path).lstrip("/"))


def main():
    make_certs()
    run("gpg", "--batch", "--passphrase", "", "--quick-gen-key", "sq test repo <test@example.com>",
        "default", "default", "never", stderr=subprocess.DEVNULL)
    (ROOT / "gpg.key").write_text(run("gpg", "--armor", "--export"))

    transition = pathlib.Path(
        run("bash", str(SQ / "scripts/build-apt-sq.sh"), str(ROOT)).split()[-1])
    placeholder = build_placeholder()
    states = [("old", [OLD_DEB, placeholder]), ("gap", [build_sqio(NEW_VERSION)]),
              ("new", [ROOT / transition]), ("later", [build_sqio(LATER_VERSION)])]
    debs = []
    for i, (name, added) in enumerate(states):
        debs = debs + added
        if name == "new":
            debs.remove(placeholder)
        build_state(name, debs, 10 * (len(states) - i))

    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain("/tmp/tls.crt", "/tmp/tls.key")
    server = http.server.ThreadingHTTPServer(("", 443), Handler)
    server.socket = context.wrap_socket(server.socket, server_side=True)
    # The test script waits for this file.
    shutil.copy("/tmp/ca.crt", OUT / "ca.tmp")
    (OUT / "ca.tmp").rename(OUT / "ca.crt")
    server.serve_forever()


if __name__ == "__main__":
    main()
