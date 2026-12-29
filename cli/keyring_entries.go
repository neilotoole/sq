package cli

import (
	"context"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/secret/keyring"
	"github.com/neilotoole/sq/libsq/source/location"
)

// newKeyringEntries has the IDs of the entries that a command added to the OS keyring, so that it
// can delete them if it fails before it saves the locations that refer to them.
type newKeyringEntries struct {
	ids []string
}

// moveSecrets returns loc with each secret replaced by a placeholder for a new keyring entry, which
// holds it. If it returns an error, call rollBack, because some entries could have been added.
func (e *newKeyringEntries) moveSecrets(ctx context.Context, loc location.Loc) (location.Loc, error) {
	kr := keyring.NewStore()
	return loc.MoveSecrets(func(value string) (string, error) {
		id, err := kr.NewID(ctx)
		if err != nil {
			return "", errz.Wrap(err, "mint keyring id")
		}
		if err = kr.Set(ctx, id, value); err != nil {
			return "", errz.Wrap(err, "write to keyring")
		}
		e.ids = append(e.ids, id)
		return "${keyring:" + id + "}", nil
	})
}

// rollBack deletes the entries. It logs any that it can't delete, which "sq config keyring prune"
// then deletes.
func (e *newKeyringEntries) rollBack(ctx context.Context) {
	kr := keyring.NewStore()
	for _, id := range e.ids {
		if err := kr.Delete(ctx, id); err != nil {
			lg.FromContext(ctx).Warn("Failed to roll back keyring entry", lga.Path, id, lga.Err, err)
		}
	}
	e.ids = nil
}

// previewKeyringMove returns loc as newKeyringEntries.moveSecrets does, but with "<new-id>" for each
// ID. It doesn't use the keyring. If loc has no secret, moved is false.
func previewKeyringMove(loc location.Loc) (preview location.Loc, moved bool, err error) {
	preview, err = loc.MoveSecrets(func(string) (string, error) {
		moved = true
		return "${keyring:<new-id>}", nil
	})
	return preview, moved, err
}
