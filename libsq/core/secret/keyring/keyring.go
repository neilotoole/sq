// Package keyring is the OS-keyring backend for libsq/core/secret.
// It wraps github.com/zalando/go-keyring, which supports macOS Keychain,
// Windows Credential Manager, and freedesktop Secret Service on Linux.
package keyring

import (
	"context"
	"errors"
	"slices"

	gokeyring "github.com/zalando/go-keyring"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/secret"
)

// Service is the fixed keyring service name used for all sq secrets.
const Service = "sq"

// Store is a client for the OS keyring, scoped to the sq service. It
// supports the full read/write/delete lifecycle plus opaque-ID minting
// (NewID, in id.go). Store also satisfies secret.Resolver, so it can
// be registered under the "keyring" scheme on a secret.Registry.
type Store struct{}

// NewStore returns a Store. Callers register the result with a
// secret.Registry under the "keyring" scheme.
func NewStore() *Store {
	return &Store{}
}

// Resolve returns the secret stored at path. Returns secret.ErrNotFound
// when no entry exists.
//
// Each call is an OS-keychain IPC roundtrip. Store deliberately has no
// cache of its own (unlike the op resolver): per-run memoization and
// concurrent-call coalescing happen in secret.Registry, above this
// layer, and the keyring write commands (create, update, rm, migrate)
// use Store directly and must always read through to the backend.
func (s *Store) Resolve(_ context.Context, path string) (string, error) {
	v, err := gokeyring.Get(Service, path)
	if errors.Is(err, gokeyring.ErrNotFound) {
		return "", secret.ErrNotFound
	}
	if err != nil {
		return "", errz.Err(err)
	}
	return v, nil
}

// Set writes value to the keyring at path, overwriting any existing entry.
func (s *Store) Set(_ context.Context, path, value string) error {
	return errz.Err(gokeyring.Set(Service, path, value))
}

// List returns the account names ("users") of every entry stored under
// the sq keyring service. The result is the raw set reported by the OS
// keyring; callers reconcile it against config to classify entries as
// referenced or orphaned.
//
// Each call is an OS-keyring roundtrip. On macOS this enumerates via the
// security(1) tool's attribute-only dump, which does not raise an auth
// prompt.
func (s *Store) List(_ context.Context) ([]string, error) {
	users, err := gokeyring.ListUsers(Service)
	if err != nil {
		return nil, errz.Err(err)
	}
	return users, nil
}

// Exists reports whether there's an entry at path. It looks for the entry in
// List first, because on macOS that doesn't raise an auth prompt. List can
// miss an entry, such as one that isn't in the default keychain on macOS, so an
// entry that isn't listed is reported as missing only if Resolve can't find it
// either.
func (s *Store) Exists(ctx context.Context, path string) (bool, error) {
	return exists(ctx, path, s.List, s.Resolve)
}

// exists implements Store.Exists. The list and resolve args let tests make the
// two disagree, which the go-keyring mock can't do.
func exists(ctx context.Context, path string,
	list func(context.Context) ([]string, error),
	resolve func(context.Context, string) (string, error),
) (bool, error) {
	if paths, err := list(ctx); err == nil && slices.Contains(paths, path) {
		return true, nil
	}

	_, err := resolve(ctx, path)
	if errors.Is(err, secret.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Delete removes the keyring entry at path. Deleting a non-existent
// entry is not an error.
//
// The order here matters subtly: errz.Err wraps before the errors.Is
// check, but errz wrappers expose Unwrap so the gokeyring.ErrNotFound
// sentinel is still matched through the chain. Don't invert this
// without confirming the wrapper preserves the comparison.
func (s *Store) Delete(_ context.Context, path string) error {
	err := errz.Err(gokeyring.Delete(Service, path))
	if errors.Is(err, gokeyring.ErrNotFound) {
		return nil
	}
	return err
}
