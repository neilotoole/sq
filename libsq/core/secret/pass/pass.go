// Package pass is the "pass" password-store backend for
// libsq/core/secret. A ${pass://<store-path>} placeholder resolves to the
// first line of what "pass show <store-path>" prints, which by pass
// convention is the secret.
//
// The store format and the "show" command are shared by three CLIs: pass
// (https://www.passwordstore.org), gopass (https://www.gopass.pw) and
// passage (https://github.com/FiloSottile/passage). Envar
// SQ_SECRET_PASS_BINARY selects the one to run; the default is "pass".
//
// Auth is the CLI's problem: gpg-agent, age identities and hardware keys
// are set up outside sq. sq surfaces the CLI's stderr in the returned
// error when decryption fails. Read-only: sq never writes to the store.
package pass

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/secret"
)

const (
	// EnvarBinary is the envar that names the CLI to run: a name to find on
	// PATH, or a path to the executable.
	EnvarBinary = "SQ_SECRET_PASS_BINARY"

	// defaultBinary is the CLI to run when EnvarBinary is unset or empty.
	defaultBinary = "pass"

	// waitDelay bounds the wait for the CLI's output to close once the CLI
	// has exited or been killed. pass and passage are shell scripts, so
	// killing one can leave a child, such as gpg waiting for a passphrase,
	// that still holds the output open.
	waitDelay = time.Second
)

// Resolver implements secret.Resolver by shelling out to pass, gopass or
// passage. It doesn't cache: secret.Registry already memoizes values and
// coalesces concurrent calls, so a passphrase prompt isn't repeated.
type Resolver struct {
	bin string
}

// NewResolver returns a Resolver that runs the CLI named by EnvarBinary.
// Callers register the result with a secret.Registry under the "pass" scheme.
func NewResolver() *Resolver {
	bin := os.Getenv(EnvarBinary)
	if bin == "" {
		bin = defaultBinary
	}
	return &Resolver{bin: bin}
}

// Resolve returns the first line of the store entry named by body, which is
// the placeholder body including the leading "//", e.g. "//db/sakila/dsn".
// The rest is passed to the CLI verbatim. Only the line ending is trimmed,
// because other whitespace could be part of the secret.
//
// It returns secret.ErrNotFound if the store has no such entry.
func (r *Resolver) Resolve(ctx context.Context, body string) (string, error) {
	storePath := strings.TrimPrefix(body, "//")
	if storePath == "" {
		// The CLI would list the whole store instead of failing.
		return "", errz.New("pass: placeholder has no store path; use ${pass://path/to/entry}")
	}

	binPath, err := exec.LookPath(r.bin)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return "", errz.Wrapf(err, "%s: command not found; install it, or set %s to pass, gopass or passage",
				r.bin, EnvarBinary)
		}
		return "", errz.Wrapf(err, "%s: can't run command", r.bin)
	}

	// storePath is a separate argv entry, not part of a shell command, so a
	// hostile placeholder body can't inject a command.
	cmd := exec.CommandContext(ctx, binPath, showArgs(r.bin, storePath)...)
	cmd.WaitDelay = waitDelay
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err = cmd.Run(); err != nil {
		// Check for cancellation first: a killed CLI typically leaves stderr empty.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", errz.Wrapf(ctxErr, "%s show %s", r.bin, storePath)
		}
		msg := strings.TrimRight(stderr.String(), "\r\n")
		// All three CLIs use this text for a missing entry.
		if strings.Contains(msg, "is not in the password store") {
			return "", secret.ErrNotFound
		}
		if msg == "" {
			return "", errz.Wrapf(err, "%s show %s", r.bin, storePath)
		}
		return "", errz.Wrapf(err, "%s show %s: %s", r.bin, storePath, msg)
	}

	first, rest, _ := strings.Cut(stdout.String(), "\n")
	if isFolderListing(storePath, first, rest) {
		return "", errz.Errorf("%s show %s: that is a folder in the password store, not an entry", r.bin, storePath)
	}
	return strings.TrimSuffix(first, "\r"), nil
}

// showArgs returns the arguments that make bin print the entry at storePath.
// By default gopass can decorate its output, so it gets "-o", which prints
// only the secret. pass and passage have no such flag. The "--" keeps a
// storePath that starts with "-" from being read as an option.
func showArgs(bin, storePath string) []string {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(bin)), ".exe")
	if name == "gopass" {
		return []string{"show", "-o", "--", storePath}
	}
	return []string{"show", "--", storePath}
}

// treeBranches are the prefixes that a folder listing's second line can have.
// The ASCII forms are what the "tree" command prints in a non-UTF-8 locale.
var treeBranches = []string{"├──", "└──", "|--", "`--"}

// isFolderListing reports whether a CLI's output is a folder listing. Given a
// folder, all three CLIs exit 0 and print the folder's name, then a tree of
// its entries. Without this check, the name would be used as the secret. The
// name alone isn't enough: entry "postgres" may well hold "postgres".
func isFolderListing(storePath, first, rest string) bool {
	return strings.HasPrefix(path.Clean(first), path.Clean(storePath)) &&
		slices.ContainsFunc(treeBranches, func(b string) bool { return strings.HasPrefix(rest, b) })
}
