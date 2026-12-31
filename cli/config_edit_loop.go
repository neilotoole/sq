package cli

import (
	"bytes"
	"context"
	"os"
	"strings"

	"github.com/neilotoole/shelleditor"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/termz"
)

// configEditIsTerminal is a seam for testing.
var configEditIsTerminal = termz.IsTerminal

// configEdit is an edit of config text in the user's editor.
type configEdit struct {
	// apply validates the edited text, and applies it to the config in memory.
	// If it returns an error, it must leave the config as it was, because
	// it's called again with the text of the next try.
	apply func(after []byte) error

	// desc starts the error messages, as in "edit config @sakila".
	desc string

	// fname starts the name of the temporary file.
	fname string

	// before is the text that the editor opens with.
	before []byte
}

// run opens the editor, applies the edited text, and saves the config. If
// the text isn't valid and stdin is a terminal, run opens the editor again
// with the user's text and the error in a comment at the top, until the text
// is valid, or the user closes the reopened file unchanged. Without a
// terminal, the editor is likely to be a script that would do the same again,
// so run doesn't reopen it.
//
// If the edit fails, the temporary file is kept, and the error has its path,
// so that the user's changes aren't lost. The file is deleted if the edit is
// saved, or if there are no changes.
func (e configEdit) run(ctx context.Context, ru *run.Run) error {
	log := lg.FromContext(ctx)

	// CreateTemp makes a file that only the user can read. The text can have
	// a source's password.
	f, err := os.CreateTemp("", e.fname+"*.yml")
	if err != nil {
		return errz.Wrap(err, e.desc)
	}
	path := f.Name()
	keep := false
	defer func() {
		if !keep {
			lg.WarnIfError(log, "Delete editor temp file", errz.Err(os.Remove(path)))
		}
	}()
	if err = f.Close(); err != nil {
		return errz.Wrap(err, e.desc)
	}

	fail := func(err error) error {
		keep = true
		return errz.Wrapf(err, "%s: not saved: edited text is in %s", e.desc, path)
	}

	ed := shelleditor.NewDefaultEditor(editorEnvs...)
	opened, notice := e.before, ""
	for {
		if err = os.WriteFile(path, opened, 0o600); err != nil { //nolint:gosec // path is from os.CreateTemp
			return errz.Wrap(err, e.desc)
		}

		launchErr := ed.Launch(path)
		var after []byte
		if after, err = os.ReadFile(path); err != nil {
			if launchErr != nil {
				err = launchErr
			}
			return errz.Wrap(err, e.desc)
		}

		text := bytes.Replace(after, []byte(notice), nil, 1)
		changed := !bytes.Equal(configEditBody(e.before), configEditBody(text))
		switch {
		case launchErr != nil && changed:
			return fail(launchErr)
		case launchErr != nil:
			return errz.Wrap(launchErr, e.desc)
		case !changed:
			log.Debug("Edit config: no changes made")
			return nil
		}

		// Apply the text with the notice, so that a line number in an error
		// is that of the file.
		err = e.apply(after)
		if err == nil {
			break
		}

		if !configEditIsTerminal(ru.Stdin) || (notice != "" && bytes.Equal(after, opened)) {
			return fail(err)
		}
		log.Debug("Edit config: invalid, reopening editor", lga.Err, err)
		opened, notice = e.addNotice(text, err)
	}

	// TODO: if --verbose, show diff
	if err = ru.ConfigStore.Save(ctx, ru.Config); err != nil {
		return fail(err)
	}

	log.Debug("Edit config: changes saved", lga.Path, ru.ConfigStore.Location())
	return nil
}

// addNotice returns text with a comment about err, the error from applying
// text, and the comment itself. The comment goes after the schema directive,
// which editors look for on the first line.
//
// The comment moves the lines below it, so a line number in err would be
// wrong. Thus addNotice applies the text again with the comment in place, to
// get the error with the right line number.
func (e configEdit) addNotice(text []byte, err error) (withNotice []byte, notice string) {
	body := configEditBody(text)
	directive := string(text[:len(text)-len(body)])

	// The second pass has the right line number, unless the comment's own
	// length changes, which the third is for.
	for range 3 {
		prev := notice
		notice = configEditNotice(err)
		withNotice = []byte(directive + notice + string(body))
		if notice == prev {
			break
		}
		if err2 := e.apply(withNotice); err2 != nil {
			err = err2
		}
	}
	return withNotice, notice
}

// configEditNotice returns the comment about err for the reopened file.
func configEditNotice(err error) string {
	msg := strings.ReplaceAll(strings.TrimSpace(err.Error()), "\r", "")
	return "# NOT SAVED: " + strings.ReplaceAll(msg, "\n", "\n# ") +
		"\n# Fix the problem and save, or close this file unchanged to stop.\n#\n"
}

// configEditBody skips the schema directive when checking for a config change.
func configEditBody(text []byte) []byte {
	if bytes.HasPrefix(text, []byte(config.SchemaDirectivePrefix)) {
		_, text, _ = bytes.Cut(text, []byte("\n"))
	}
	return text
}
